package registry

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/auth"
	"refity/backend/internal/config"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp"
)

// The second copy: once a day everything below registry/ is brought to another SFTP server, in the same
// layout. If the main storage is lost, Refity can be pointed at the copy as it is; the database backups in
// registry/.backup are part of it. The trash is not.
//
// Only what is new is transferred. Files with a digest in their name never change, so the size decides.
// Tags are small and are compared. What was deleted here stays in the copy for KeepDays, because a delete
// may have been a mistake, or the loss the copy is there for.
//
// The copy holds a marker with a random name. It shows that the files there are ours to replace and
// delete, and, found in the main storage as well, that both are the same place.

const (
	copyKey        = "second_copy"
	copyStatusKey  = "second_copy_status"
	copyMarker     = "registry/.refity-copy"
	copyHour       = 4
	copyRetryAfter = time.Hour
	copyMaxDays    = 3650
	// copyWorkers leaves a connection of the main storage to pulls and pushes.
	copyWorkers = 2
	// copyMaxFailures in a row: the storage is away, so the rest would fail as well.
	copyMaxFailures = 10
)

var (
	// ErrCopyRunning: only one run at a time.
	ErrCopyRunning = errors.New("the copy is already being made")
	// ErrCopyOff: there is nowhere to copy to.
	ErrCopyOff = errors.New("set up the second storage first")

	errDamaged = errors.New("is damaged in the main storage")

	copyMu         sync.Mutex // guards the variables below
	copyStatus     CopyStatus
	copyStatusRead bool
	copyCancel     context.CancelFunc
	copyStopped    bool // by the user
	copyCutOff     bool // the process ended during a run
	copySettingsMu sync.Mutex
	copyRetryAt    time.Time // after a failure; guarded by copySettingsMu

	// Replaceable in tests.
	openCopyTarget = dialCopyTarget
	probeStorage   = sftp.Probe
)

type CopySettings struct {
	Enabled  bool   `json:"enabled"`
	Host     string `json:"host"`
	Port     string `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	// Fingerprint of the server's key, taken when the settings were saved.
	Fingerprint string `json:"fingerprint"`
	// KeepDays: how long the copy keeps what was deleted here.
	KeepDays int `json:"keep_days"`
	// NextRunAt also fixes the time of day of all later runs.
	NextRunAt *time.Time `json:"next_run_at"`
}

func (s CopySettings) sameServer(o CopySettings) bool {
	return strings.EqualFold(s.Host, o.Host) && s.Port == o.Port && s.Username == o.Username
}

// CopyStatus is the progress of a run, or the result of the last one.
type CopyStatus struct {
	Running    bool       `json:"running"`
	Stage      string     `json:"stage"` // comparing, copying, deleting
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Current    string     `json:"current"`
	Files      int        `json:"files"` // to transfer
	Bytes      int64      `json:"bytes"`
	FilesDone  int        `json:"files_done"`
	BytesDone  int64      `json:"bytes_done"`
	Failed     int        `json:"failed"`
	Deleted    int        `json:"deleted"`
	TotalFiles int        `json:"total_files"` // in the main storage
	TotalBytes int64      `json:"total_bytes"`
	Error      string     `json:"error"`
	// CompleteAt is when the copy last had everything.
	CompleteAt *time.Time `json:"complete_at"`
}

func loadCopySettings(d *database.Database) (CopySettings, error) {
	s := CopySettings{Port: "22", KeepDays: 30}
	_, err := loadJSONSetting(d, copyKey, &s)
	return s, err
}

func LoadCopySettings(d *database.Database) (CopySettings, error) {
	copySettingsMu.Lock()
	defer copySettingsMu.Unlock()
	return loadCopySettings(d)
}

func (s CopySettings) config() *config.Config {
	return &config.Config{FTPHost: s.Host, FTPPort: s.Port, FTPUsername: s.Username, FTPPassword: s.Password, FTPHostKey: s.Fingerprint}
}

func dialCopyTarget(s CopySettings) (sftp.StorageDriver, func(), error) {
	stall := time.Minute
	threshold := int64(8 << 20)
	if cfg != nil {
		stall, threshold = cfg.SFTPStallTimeout, cfg.SFTPParallelThreshold
	}
	pool, err := sftp.NewDriverPoolWithOptions(s.config(), sftp.PoolOptions{Size: 4, StallTimeout: stall, ParallelThreshold: threshold})
	if err != nil {
		return nil, nil, err
	}
	return &sftp.PoolStorageDriver{Pool: pool}, pool.Close, nil
}

// SaveCopySettings checks and stores s. The connection is tried whenever the copy is on.
func SaveCopySettings(ctx context.Context, d *database.Database, s CopySettings) error {
	copySettingsMu.Lock()
	defer copySettingsMu.Unlock()
	old, err := loadCopySettings(d)
	if err != nil {
		return err
	}
	last, err := LoadCopyStatus(d)
	if err != nil {
		return err
	}
	if last.Running {
		return ErrCopyRunning
	}
	now := time.Now()
	if s.KeepDays < 1 || s.KeepDays > copyMaxDays {
		return &InvalidError{fmt.Sprintf("The days must be between 1 and %d", copyMaxDays)}
	}
	if !s.Enabled {
		s.NextRunAt = nil
	} else {
		if s.Host == "" || s.Username == "" || s.Password == "" {
			return &InvalidError{"The server, the user name and the password are needed"}
		}
		if _, err := net.LookupPort("tcp", s.Port); err != nil || strings.ContainsAny(s.Host, "/ @") || strings.Contains(s.Host, ":") && net.ParseIP(s.Host) == nil {
			return &InvalidError{"Enter the server as a name or address, and its port separately"}
		}
		if s.NextRunAt == nil || !s.NextRunAt.After(now) || s.NextRunAt.After(now.Add(48*time.Hour)) {
			return &InvalidError{"The time of the next run must be within the next two days"}
		}
		s.Fingerprint = "" // whoever saves the settings accepts the key
		fp, err := probeStorage(s.config())
		if sftp.IsAuthError(err) {
			return &InvalidError{"The server refused this user name and password"}
		}
		if err != nil {
			log.Printf("[COPY] Trying the second storage: %v", err)
			return &InvalidError{"The server could not be reached over SFTP. Check its name and port"}
		}
		s.Fingerprint = fp
		drv, release, err := openCopyTarget(s)
		if err != nil {
			return err
		}
		defer release()
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		if err := claimTarget(ctx, drv); err != nil {
			return err
		}
	}
	if err := saveJSONSetting(d, copyKey, s); err != nil {
		return err
	}
	copyRetryAt = time.Time{}
	if !s.sameServer(old) {
		copyProgress(func(st *CopyStatus) { *st = CopyStatus{} })
		return errors.Join(saveJSONSetting(d, copyStatusKey, CopyStatus{}), d.SetCopyMissing(nil))
	}
	return nil
}

// claimTarget makes sure that the files at drv may be replaced: they are a copy of ours or there are none.
func claimTarget(ctx context.Context, drv sftp.StorageDriver) error {
	marker, err := drv.GetContent(ctx, copyMarker)
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("reading the second storage: %w", err)
	}
	if err == nil {
		main, err := sftpDriver.GetContent(ctx, copyMarker)
		if err != nil && !isNotFound(err) {
			return ErrStorage
		}
		if err == nil && bytes.Equal(main, marker) {
			return &InvalidError{"This is the storage your images are in. The copy needs another one"}
		}
		return nil
	}
	names, err := drv.List(ctx, "registry")
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("reading the second storage: %w", err)
	}
	if len(names) > 0 {
		return &InvalidError{"This account has a folder registry with files in it already. Use an empty account, so nothing gets overwritten"}
	}
	return putFile(ctx, drv, copyMarker, []byte("This folder is a copy made by Refity. Files in it are replaced and deleted.\n"+randToken()+"\n"))
}

func putFile(ctx context.Context, drv sftp.StorageDriver, remotePath string, data []byte) error {
	f, err := os.CreateTemp(spoolDir, "mcopy-*.direct.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return uploadTo(ctx, drv, f.Name(), remotePath)
}

func uploadTo(ctx context.Context, drv sftp.StorageDriver, localPath, remotePath string) error {
	up, ok := drv.(fileUploader)
	if !ok {
		return errors.New("the storage driver cannot upload files")
	}
	return up.UploadFile(ctx, localPath, remotePath, randToken(), false)
}

// checkCopy starts a run when one is due. A missed one is made up for right away.
func checkCopy(d *database.Database, now time.Time) error {
	copySettingsMu.Lock()
	defer copySettingsMu.Unlock()
	s, err := loadCopySettings(d)
	if err != nil || !s.Enabled || s.NextRunAt == nil {
		return err
	}
	if _, err := LoadCopyStatus(d); err != nil {
		return err
	}
	copyMu.Lock()
	cutOff := copyCutOff
	copyMu.Unlock()
	due := !s.NextRunAt.After(now)
	if !due && !cutOff && (copyRetryAt.IsZero() || copyRetryAt.After(now)) {
		return nil
	}
	if due {
		next := following(*s.NextRunAt, now, 1)
		s.NextRunAt = &next
		if err := saveJSONSetting(d, copyKey, s); err != nil {
			return err
		}
	}
	copyRetryAt = time.Time{}
	if err := StartCopy(auth.ActorFrom(context.Background()), d); !errors.Is(err, ErrCopyRunning) {
		return err
	}
	return nil // a long first run is still busy
}

// StartCopy brings the copy up to date in the background.
func StartCopy(a auth.Actor, d *database.Database) error {
	s, err := loadCopySettings(d)
	if err != nil {
		return err
	}
	if !s.Enabled {
		return ErrCopyOff
	}
	last, err := LoadCopyStatus(d)
	if err != nil {
		return err
	}
	copyMu.Lock()
	defer copyMu.Unlock()
	if copyStatus.Running {
		return ErrCopyRunning
	}
	now := time.Now()
	copyStatus = CopyStatus{Running: true, Stage: "comparing", StartedAt: &now, CompleteAt: last.CompleteAt}
	copyStopped, copyCutOff = false, false
	if err := saveJSONSetting(d, copyStatusKey, copyStatus); err != nil {
		copyStatus = last
		return err
	}
	if !goBackground(func(ctx context.Context) {
		ctx, cancel := context.WithCancel(auth.WithActor(ctx, a))
		defer cancel()
		copyMu.Lock()
		copyCancel = cancel
		copyMu.Unlock()
		runCopy(ctx, d, s)
	}) {
		copyStatus = last
		return ErrStorage
	}
	return nil
}

// StopCopy ends the run under way. The next one continues where it stopped.
func StopCopy() {
	copyMu.Lock()
	defer copyMu.Unlock()
	if copyCancel != nil {
		copyStopped = true
		copyCancel()
	}
}

// LoadCopyStatus returns the progress or, after a restart, the stored result of the last run.
func LoadCopyStatus(d *database.Database) (CopyStatus, error) {
	copyMu.Lock()
	defer copyMu.Unlock()
	if !copyStatusRead && !copyStatus.Running {
		var st CopyStatus
		if _, err := loadJSONSetting(d, copyStatusKey, &st); err != nil {
			return st, err
		}
		if st.Running {
			st.Running, st.Stage, st.Error, copyCutOff = false, "", "cut off by a restart", true
		}
		copyStatus, copyStatusRead = st, true
	}
	return copyStatus, nil
}

func copyProgress(fn func(st *CopyStatus)) {
	copyMu.Lock()
	defer copyMu.Unlock()
	fn(&copyStatus)
}

func runCopy(ctx context.Context, d *database.Database, s CopySettings) {
	started := time.Now()
	err := makeCopy(ctx, d, s)
	stopped := err != nil && ctx.Err() != nil
	now := time.Now()
	copyMu.Lock()
	st, byUser := copyStatus, copyStopped
	copyMu.Unlock()
	st.Running, st.Stage, st.Current, st.FinishedAt = false, "", "", &now
	if stopped {
		st.Error = "stopped"
	} else if err != nil {
		st.Error = err.Error()
	} else {
		st.CompleteAt = &started
	}
	// Last, so whoever sees the end also sees what followed from it.
	defer func() {
		copyMu.Lock()
		copyStatus, copyCancel, copyStatusRead = st, nil, true
		copyMu.Unlock()
	}()
	if stopped && !byUser {
		return // shutting down: the stored status still says running, so the next start goes on with it
	}
	if err := saveJSONSetting(d, copyStatusKey, st); err != nil {
		log.Printf("[COPY] %v", err)
	}
	if stopped {
		log.Printf("[COPY] Stopped after %d of %d files", st.FilesDone, st.Files)
		return
	}
	if err != nil {
		log.Printf("[COPY] failed: %v", err)
		copySettingsMu.Lock()
		copyRetryAt = now.Add(copyRetryAfter)
		copySettingsMu.Unlock()
	} else {
		log.Printf("[COPY] Complete: %d files (%d bytes) transferred, %d deleted, %d files in all", st.FilesDone, st.BytesDone, st.Deleted, st.TotalFiles)
		if st.FilesDone+st.Deleted > 0 {
			Record(ctx, d, Event{Action: ActionCopy, Size: st.BytesDone, Detail: fmt.Sprintf("%d new files, %d deleted", st.FilesDone, st.Deleted)})
		}
	}
	setProblem(ctx, d, "copy", err != nil, "The second copy of the images is not complete: "+st.Error, "The second copy of the images is complete again.")
}

func makeCopy(ctx context.Context, d *database.Database, s CopySettings) error {
	for _, left := range globAll(filepath.Join(spoolDir, "mcopy-*.direct.tmp")) {
		_ = os.Remove(left) // of a run that was cut off
	}
	switch _, err := probeStorage(s.config()); {
	case errors.Is(err, sftp.ErrHostKey):
		return errors.New("the server identifies itself with another key than before. If that is right, save the settings again")
	case sftp.IsAuthError(err):
		return errors.New("the second storage refused the user name and password")
	case err != nil:
		return fmt.Errorf("the second storage did not answer: %w", err)
	}
	target, release, err := openCopyTarget(s)
	if err != nil {
		return fmt.Errorf("the second storage cannot be used: %w", err)
	}
	defer release()
	if err := claimTarget(ctx, target); err != nil {
		return err
	}
	here, err := listTree(ctx, sftpDriver)
	if err != nil {
		return fmt.Errorf("listing the main storage: %w", err)
	}
	if len(here) == 0 {
		return errors.New("the main storage is empty, so the copy was left as it is")
	}
	there, err := listTree(ctx, target)
	if err != nil {
		return fmt.Errorf("listing the second storage: %w", err)
	}
	var todo, tags []string
	var bytesTotal, bytesAll int64
	for p, size := range here {
		bytesAll += size
		have, ok := there[p]
		switch {
		case !ok || have != size:
			todo = append(todo, p)
			bytesTotal += size
		case path.Base(path.Dir(p)) == "manifests" && !isDigestPath(p):
			tags = append(tags, p)
		}
	}
	changed, err := changedTags(ctx, target, tags)
	if err != nil {
		return err
	}
	for _, p := range changed {
		todo = append(todo, p)
		bytesTotal += here[p]
	}
	// Layers, then images, then tags, then the databases: cut off anywhere, what is there works.
	sort.Slice(todo, func(i, j int) bool {
		if a, b := copyRank(todo[i]), copyRank(todo[j]); a != b {
			return a < b
		}
		return todo[i] < todo[j]
	})
	copyProgress(func(st *CopyStatus) {
		st.Stage, st.Files, st.Bytes, st.TotalFiles, st.TotalBytes = "copying", len(todo), bytesTotal, len(here), bytesAll
	})
	if err := copyFiles(ctx, target, todo, here); err != nil {
		return err
	}
	return deleteOld(ctx, d, target, here, there, s.KeepDays)
}

func copyRank(p string) int {
	switch {
	case strings.HasPrefix(p, BackupDir+"/"):
		return 3
	case path.Base(path.Dir(p)) == "blobs":
		return 0
	case isDigestPath(p):
		return 1
	}
	return 2
}

// listTree returns the size of every file below registry/ that belongs to the copy.
func listTree(ctx context.Context, drv sftp.StorageDriver) (map[string]int64, error) {
	ls, ok := drv.(infoLister)
	if !ok {
		return nil, errors.New("the storage driver cannot list file details")
	}
	ctx, release := smallCallsOn(ctx, drv)
	defer release()
	out := map[string]int64{}
	var mu sync.Mutex
	dirs := []string{"registry"}
	for depth := 0; len(dirs) > 0 && depth < 6; depth++ {
		var next []string
		err := forEach(ctx, dirs, func(dir string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			fis, err := ls.ListInfo(ctx, dir)
			if isNotFound(err) && dir != "registry" {
				return nil // deleted in the meantime
			}
			if err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			for _, fi := range fis {
				p := dir + "/" + fi.Name()
				if strings.HasPrefix(fi.Name(), ".") && p != BackupDir || strings.Contains(fi.Name(), ".uploading-") {
					continue
				}
				if fi.IsDir() {
					next = append(next, p)
				} else if fi.Mode().IsRegular() {
					out[p] = fi.Size()
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		dirs = next
	}
	return out, nil
}

// changedTags compares tags that have the same size in both places.
func changedTags(ctx context.Context, target sftp.StorageDriver, tags []string) ([]string, error) {
	read := func(drv sftp.StorageDriver) (map[string][]byte, error) {
		ctx, release := smallCallsOn(ctx, drv)
		defer release()
		out := map[string][]byte{}
		var mu sync.Mutex
		return out, forEach(ctx, tags, func(p string) error {
			data, err := drv.GetContent(ctx, p)
			if isNotFound(err) {
				return nil
			}
			mu.Lock()
			out[p] = data
			mu.Unlock()
			return err
		})
	}
	here, err := read(sftpDriver)
	if err != nil {
		return nil, fmt.Errorf("reading tags from the main storage: %w", err)
	}
	there, err := read(target)
	if err != nil {
		return nil, fmt.Errorf("reading tags from the second storage: %w", err)
	}
	var changed []string
	for p, data := range here {
		if !bytes.Equal(data, there[p]) {
			changed = append(changed, p)
		}
	}
	return changed, nil
}

func copyFiles(ctx context.Context, target sftp.StorageDriver, todo []string, sizes map[string]int64) error {
	var (
		mu       sync.Mutex
		firstErr error
		failed   int
		inARow   int
		next     int
		wg       sync.WaitGroup
	)
	for range min(copyWorkers, len(todo)) {
		wg.Go(func() {
			for {
				mu.Lock()
				if next >= len(todo) || inARow >= copyMaxFailures || ctx.Err() != nil {
					mu.Unlock()
					return
				}
				p := todo[next]
				next++
				mu.Unlock()
				copyProgress(func(st *CopyStatus) { st.Current = strings.TrimPrefix(p, "registry/") })
				err := copyFile(ctx, target, p, sizes[p])
				if isNotFound(err) {
					err = nil // deleted in the meantime
				}
				mu.Lock()
				if err == nil {
					inARow = 0
				} else {
					failed++
					if !errors.Is(err, errDamaged) {
						inARow++
					}
					if firstErr == nil {
						firstErr = fmt.Errorf("%s: %w", strings.TrimPrefix(p, "registry/"), err)
					}
				}
				mu.Unlock()
				copyProgress(func(st *CopyStatus) {
					if err != nil {
						st.Failed++
						return
					}
					st.FilesDone++
					st.BytesDone += sizes[p]
				})
				if err != nil && ctx.Err() == nil {
					log.Printf("[COPY] %s: %v", p, err)
				}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d files could not be copied. The first: %w", failed+len(todo)-next, len(todo), firstErr)
	}
	return nil
}

// copyFile transfers one file through the local disk, so that the upload can use several connections and
// a damaged layer is noticed before it gets into the copy.
func copyFile(ctx context.Context, target sftp.StorageDriver, p string, size int64) error {
	blob := path.Base(path.Dir(p)) == "blobs" && isDigestPath(p)
	if blob {
		if f, n, ok := openLocalBlob(p); ok { // the read cache holds only verified blobs
			name := f.Name()
			defer f.Close()
			if n == size {
				// Fetched below if the file has just been evicted or uploaded.
				if err := uploadTo(ctx, target, name, p); err == nil || ctx.Err() != nil {
					return err
				}
			}
		}
	}
	if !spoolHasRoom(size) {
		return errors.New("too little free disk space on this server")
	}
	f, err := os.CreateTemp(spoolDir, "mcopy-*.direct.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	hash := godigest.SHA256.Digester()
	err = streamRemote(ctx, io.MultiWriter(f, hash.Hash()), p, 0, size)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if blob && hash.Digest().String() != path.Base(p) {
		return errDamaged
	}
	if err := uploadTo(ctx, target, f.Name(), p); err != nil {
		return fmt.Errorf("writing to the second storage: %v", err) // not %w: a missing folder there is an error
	}
	return nil
}

// deleteOld removes from the copy what has been gone here for keepDays. Database backups follow at once:
// they rotate, and the copy would fill up with them.
func deleteOld(ctx context.Context, d *database.Database, target sftp.StorageDriver, here, there map[string]int64, keepDays int) error {
	since, err := d.CopyMissing()
	if err != nil {
		return err
	}
	now := time.Now()
	missing := map[string]time.Time{}
	var old []string
	backups := 0
	for p := range here {
		if strings.HasPrefix(p, BackupDir+"/") {
			backups++
		}
	}
	for p := range there {
		if _, ok := here[p]; ok {
			continue
		}
		at, ok := since[p]
		if !ok {
			at = now
		}
		if now.Sub(at) >= time.Duration(keepDays)*24*time.Hour || backups > 0 && strings.HasPrefix(p, BackupDir+"/") {
			old = append(old, p)
		} else {
			missing[p] = at
		}
	}
	// Tags first, so no tag is left without its image.
	sort.Slice(old, func(i, j int) bool { return copyRank(old[i]) > copyRank(old[j]) })
	if len(old) > 0 {
		copyProgress(func(st *CopyStatus) { st.Stage, st.Current = "deleting", "" })
	}
	for _, p := range old {
		if err = ctx.Err(); err != nil {
			break
		}
		if err = target.Delete(ctx, p); err != nil && !isNotFound(err) {
			err = fmt.Errorf("deleting old files from the second storage: %w", err)
			break
		}
		err = nil
		copyProgress(func(st *CopyStatus) { st.Deleted++ })
	}
	if err != nil {
		for _, p := range old {
			missing[p] = since[p] // once more next time
			if since[p].IsZero() {
				missing[p] = now
			}
		}
	}
	return errors.Join(err, d.SetCopyMissing(missing))
}
