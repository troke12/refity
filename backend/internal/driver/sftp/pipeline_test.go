package sftp_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	drv "refity/backend/internal/driver/sftp"
	"refity/backend/internal/driver/sftp/sftptest"
)

func putMany(t *testing.T, srv *sftptest.Server, n int) []string {
	t.Helper()
	if err := os.MkdirAll(srv.File("dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i := range n {
		p := fmt.Sprintf("dir/f%d", i)
		if err := os.WriteFile(srv.File(p), []byte(p), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	return paths
}

func runAll(depth int, paths []string, fn func(p string) error) error {
	var wg sync.WaitGroup
	ch, errs := make(chan string), make(chan error, len(paths))
	for range depth {
		wg.Go(func() {
			for p := range ch {
				if err := fn(p); err != nil {
					errs <- fmt.Errorf("%s: %w", p, err)
				}
			}
		})
	}
	for _, p := range paths {
		ch <- p
	}
	close(ch)
	wg.Wait()
	close(errs)
	return <-errs
}

func TestPipelineOverlapsRoundTripsOnOneConnection(t *testing.T) {
	srv := sftptest.New(t)
	d := srv.Pool(t, 4, 5*time.Second, 0)
	paths := putMany(t, srv, 128)
	const rtt = 50 * time.Millisecond
	srv.SetLatency(rtt)

	ctx, depth, release := d.Pipeline(context.Background())
	if depth != drv.PipelineDepth {
		t.Fatalf("depth %d", depth)
	}
	if free := d.Pool.Parked(); free != 3 {
		t.Fatalf("%d connections left for others, want 3", free)
	}
	start := time.Now()
	err := runAll(depth, paths, func(p string) error {
		b, err := d.GetContent(ctx, p)
		if err == nil && string(b) != p {
			err = fmt.Errorf("got %q", b)
		}
		if err != nil {
			return err
		}
		return d.Delete(ctx, p)
	})
	took := time.Since(start)
	release()
	release() // harmless
	if err != nil {
		t.Fatal(err)
	}
	// One at a time this is 128 files x 5 round trips = 32 s; overlapped 4 rounds x 5 = 1 s.
	if took > 6*time.Second {
		t.Fatalf("took %v", took)
	}
	if left, _ := os.ReadDir(srv.File("dir")); len(left) != 0 {
		t.Fatalf("%d files left", len(left))
	}
	if n := srv.Dials(); n != 4 {
		t.Fatalf("%d dials", n)
	}
	waitFor(t, 5*time.Second, "all connections home", func() bool { return d.Pool.Parked() == 4 })
}

func TestPipelineSurvivesALostConnection(t *testing.T) {
	srv := sftptest.New(t)
	d := srv.PoolWith(t, drv.PoolOptions{Size: 4, StallTimeout: time.Second, RefillBackoffBase: 10 * time.Millisecond, AcquireTimeout: 10 * time.Second})
	paths := putMany(t, srv, 200)
	srv.SetLatency(10 * time.Millisecond)
	ctx, depth, release := d.Pipeline(context.Background())
	var once sync.Once
	err := runAll(depth, paths, func(p string) error {
		if p == paths[60] {
			once.Do(srv.DropAll)
		}
		return d.Delete(ctx, p) // a repeated delete must not report a missing file
	})
	release()
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(srv.File("dir")); len(left) != 0 {
		t.Fatalf("%d files left", len(left))
	}
	waitFor(t, 10*time.Second, "pool refilled", func() bool { return d.Pool.Parked() == 4 })
	// The budget slot is back as well: another pipeline can start.
	_, depth, release = d.Pipeline(context.Background())
	release()
	if depth != drv.PipelineDepth {
		t.Fatalf("depth %d after recovery", depth)
	}
}

func TestPipelineReportsServerErrors(t *testing.T) {
	srv := sftptest.New(t)
	d := srv.Pool(t, 4, 0, 0)
	ctx, _, release := d.Pipeline(context.Background())
	defer release()
	if err := d.Delete(ctx, "missing"); !os.IsNotExist(err) {
		t.Fatalf("delete: %v", err)
	}
	if _, err := d.GetContent(ctx, "missing"); !os.IsNotExist(err) {
		t.Fatalf("read: %v", err)
	}
	if free := d.Pool.Parked(); free != 3 {
		t.Fatalf("an ordinary error ended the pipeline: %d parked", free)
	}
}

func TestPipelineLeavesSmallPoolsAlone(t *testing.T) {
	srv := sftptest.New(t)
	d := srv.Pool(t, 2, 0, 0)
	putMany(t, srv, 1)
	ctx, depth, release := d.Pipeline(context.Background())
	defer release()
	if depth != 2 || d.Pool.Parked() != 2 {
		t.Fatalf("depth %d, %d parked", depth, d.Pool.Parked())
	}
	if _, err := d.GetContent(ctx, "dir/f0"); err != nil {
		t.Fatal(err)
	}
}

func TestPipelineIdleIsNotAStall(t *testing.T) {
	srv := sftptest.New(t)
	d := srv.Pool(t, 4, 100*time.Millisecond, 0)
	putMany(t, srv, 1)
	ctx, _, release := d.Pipeline(context.Background())
	defer release()
	time.Sleep(400 * time.Millisecond)
	if _, err := d.GetContent(ctx, "dir/f0"); err != nil {
		t.Fatal(err)
	}
	if n := srv.Dials(); n != 4 {
		t.Fatalf("%d dials: the idle connection was dropped", n)
	}
}

func TestGetContentSizes(t *testing.T) {
	srv := sftptest.New(t)
	d := srv.Pool(t, 1, 0, 0)
	for _, n := range []int{0, 1, 32<<10 - 1, 32 << 10, 32<<10 + 1, 200_000} {
		want := randomBytes(t, n)
		if err := os.WriteFile(srv.File("f"), want, 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := d.GetContent(context.Background(), "f")
		if err != nil || string(got) != string(want) {
			t.Fatalf("%d bytes: got %d, %v", n, len(got), err)
		}
	}
}
