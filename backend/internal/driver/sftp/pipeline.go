package sftp

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"

	"github.com/pkg/sftp"
)

// PipelineDepth is how many small calls a pipeline keeps in flight on its one connection.
const PipelineDepth = 32

// Small calls (list, read a manifest, delete a file) cost a few round trips and next to no bandwidth, so
// over a 0.2-0.5 s path a job with thousands of them spends all its time waiting. More connections do not
// help much, there are only a few; but one SFTP session answers any number of requests that are under way
// at the same time. A pipeline is a pooled connection reserved for that: calls made with its context share
// it instead of each checking out (and health-checking) one of their own.
type pipeline struct {
	pool   *DriverPool
	client *sftp.Client
	broken atomic.Bool // the connection died or was given back: calls use the pool again
}

type pipelineKey struct{}

// Pipeline reserves a connection for many small concurrent calls and returns the context that makes
// GetContent, Stat, List, ListInfo and Delete use it. depth is how many calls to run at once. release
// must be called after the last of them has returned.
//
// It counts against the long-operation budget. When that would leave no connection for downloads (a pool
// of one or two), or none is available, ctx comes back unchanged with a small depth.
func (d *PoolStorageDriver) Pipeline(ctx context.Context) (pctx context.Context, depth int, release func()) {
	const pooled = 2
	none := func() {}
	if cap(d.Pool.long) < 2 {
		return ctx, pooled, none
	}
	select {
	case d.Pool.long <- struct{}{}:
	case <-ctx.Done():
		return ctx, pooled, none
	}
	c := d.Pool.getClientCtx(ctx)
	if c == nil {
		<-d.Pool.long
		return ctx, pooled, none
	}
	d.Pool.end(c) // idle between calls, which must not look like a stall
	pl := &pipeline{pool: d.Pool, client: c}
	var once sync.Once
	return context.WithValue(ctx, pipelineKey{}, pl), PipelineDepth, func() {
		once.Do(func() {
			pl.broken.Store(true)
			d.Pool.begin(c)
			d.Pool.putClient(c) // discards it if it is dead
			<-d.Pool.long
		})
	}
}

// answered reports that err is the server's reply to a request and not a failure of the connection.
func answered(err error) bool {
	var status *sftp.StatusError
	return err == nil || errors.As(err, &status) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission)
}

// small runs one short, repeatable call: on the pipeline of ctx if there is one, else on a pooled
// connection. When the pipeline's connection fails the call is repeated on a pooled one; retry then tells
// fn that an earlier attempt may have reached the server.
func (d *PoolStorageDriver) small(ctx context.Context, fn func(c *sftp.Client, retry bool) error) error {
	retry := false
	if pl, ok := ctx.Value(pipelineKey{}).(*pipeline); ok && pl.pool == d.Pool && !pl.broken.Load() {
		pl.pool.begin(pl.client)
		err := fn(pl.client, false)
		pl.pool.end(pl.client)
		if answered(err) {
			return err
		}
		pl.broken.Store(true)
		retry = true
	}
	c := d.Pool.getClientCtx(ctx)
	if c == nil {
		return ErrUnavailable
	}
	defer d.Pool.putClient(c)
	return fn(c, retry)
}

// readSmall reads a whole file. Unlike io.ReadAll, whose first reads are a few hundred bytes and one round
// trip each, it asks for a full packet at once.
func readSmall(f *sftp.File) ([]byte, error) {
	buf := make([]byte, 32<<10)
	n, err := f.ReadAt(buf, 0)
	if err == io.EOF {
		return buf[:n], nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(int64(n), io.SeekStart); err != nil {
		return nil, err
	}
	rest, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	return append(buf[:n], rest...), nil
}

// removeFiles deletes files over one connection, PipelineDepth at a time. A missing file is fine.
func removeFiles(c *sftp.Client, paths []string) error {
	var (
		wg    sync.WaitGroup
		next  atomic.Int64
		mu    sync.Mutex
		first error
	)
	for range min(PipelineDepth, len(paths)) {
		wg.Go(func() {
			for {
				mu.Lock()
				stop := first != nil
				mu.Unlock()
				i := int(next.Add(1)) - 1
				if stop || i >= len(paths) {
					return
				}
				if err := c.Remove(paths[i]); err != nil && !isNotExist(err) {
					mu.Lock()
					if first == nil {
						first = err
					}
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	return first
}
