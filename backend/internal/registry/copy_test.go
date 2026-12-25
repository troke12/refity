package registry

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"refity/backend/internal/auth"
	"refity/backend/internal/config"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp"
	"refity/backend/internal/driver/sftp/sftptest"
)

func resetCopy() {
	copyMu.Lock()
	copyStatus, copyStatusRead, copyCancel, copyStopped, copyCutOff = CopyStatus{}, false, nil, false, false
	copyMu.Unlock()
	copyRetryAt = time.Time{}
}

func newCopyEnv(t *testing.T, o envOpts) (*testEnv, *database.Database, *sftptest.Server, CopySettings) {
	t.Helper()
	resetCopy()
	e, d := newGCEnv(t, o)
	second := sftptest.New(t)
	oldOpen, oldProbe := openCopyTarget, probeStorage
	openCopyTarget = func(CopySettings) (sftp.StorageDriver, func(), error) {
		return second.PoolWith(t, sftp.PoolOptions{Size: 4, AcquireTimeout: 2 * time.Second}), func() {}, nil
	}
	probeStorage = func(c *config.Config) (string, error) {
		if c.FTPHostKey != "" && c.FTPHostKey != "SHA256:one" {
			return "", sftp.ErrHostKey
		}
		return "SHA256:one", nil
	}
	t.Cleanup(func() { openCopyTarget, probeStorage = oldOpen, oldProbe; resetCopy() })
	next := time.Now().Add(time.Hour)
	s := CopySettings{Enabled: true, Host: "second.example", Port: "22", Username: "u", Password: "p", KeepDays: 30, NextRunAt: &next}
	if err := SaveCopySettings(context.Background(), d, s); err != nil {
		t.Fatal(err)
	}
	return e, d, second, s
}

func copyNow(t *testing.T, d *database.Database) CopyStatus {
	t.Helper()
	if err := StartCopy(auth.Actor{Name: "admin", Kind: auth.ActorUser}, d); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if st, err := LoadCopyStatus(d); err != nil {
			t.Fatal(err)
		} else if !st.Running {
			return st
		}
	}
	t.Fatal("the copy did not end")
	return CopyStatus{}
}

// tree reads all files that belong to a copy.
func tree(t *testing.T, srv *sftptest.Server) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(srv.File("registry"), func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(srv.File("registry"), p)
		if !strings.HasPrefix(rel, ".trash") && rel != ".refity-copy" {
			out[rel] = string(b)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func wantSame(t *testing.T, a, b *sftptest.Server) {
	t.Helper()
	x, y := tree(t, a), tree(t, b)
	for p, c := range x {
		if y[p] != c {
			t.Errorf("%s differs", p)
		}
	}
	if len(x) != len(y) || len(x) == 0 {
		t.Errorf("%d files here, %d there", len(x), len(y))
	}
}

func putStored(t *testing.T, srv *sftptest.Server, name string, data string) {
	t.Helper()
	p := srv.File(name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCopyIsCompleteAndIncremental(t *testing.T) {
	e, d, second, _ := newCopyEnv(t, envOpts{readCacheBytes: 1 << 20})
	e.pushImage(gcRepo, "v1")
	e.pushImage(gcRepo, "v2")
	e.waitDrained(10 * time.Second)
	putStored(t, e.srv, BackupDir+"/refity-20260101-030000.db.gz", "db")
	putStored(t, e.srv, "registry/.trash/1-2/manifests/x", "trash")
	putStored(t, e.srv, "registry/"+gcRepo+"/blobs/sha256:x.uploading-1", "half")
	st := copyNow(t, d)
	if st.Error != "" || st.Failed != 0 || st.FilesDone != st.Files || st.CompleteAt == nil {
		t.Fatalf("%+v", st)
	}
	if err := os.Remove(e.srv.File("registry/" + gcRepo + "/blobs/sha256:x.uploading-1")); err != nil {
		t.Fatal(err)
	}
	wantSame(t, e.srv, second)

	if st = copyNow(t, d); st.Files != 0 || st.Error != "" {
		t.Errorf("nothing changed, but: %+v", st)
	}
	// A moved tag has the same size as before.
	tag := "registry/" + gcRepo + "/manifests/v1"
	b, err := os.ReadFile(e.srv.File("registry/" + gcRepo + "/manifests/v2"))
	if err != nil {
		t.Fatal(err)
	}
	was, _ := os.ReadFile(e.srv.File(tag))
	if len(b) != len(was) || bytes.Equal(b, was) {
		t.Fatal("the test needs two manifests of the same size")
	}
	putStored(t, e.srv, tag, string(b))
	if st = copyNow(t, d); st.FilesDone != 1 || st.Error != "" {
		t.Errorf("moved tag: %+v", st)
	}
	wantSame(t, e.srv, second)
}

func TestCopyKeepsDeletedFilesForAWhile(t *testing.T) {
	e, d, second, _ := newCopyEnv(t, envOpts{})
	im := e.pushImage(gcRepo, "v1")
	e.pushImage(gcRepo, "v2")
	e.waitDrained(10 * time.Second)
	putStored(t, e.srv, BackupDir+"/refity-20260101-030000.db.gz", "old")
	putStored(t, e.srv, BackupDir+"/refity-20260102-030000.db.gz", "new")
	copyNow(t, d)
	tag := "registry/" + gcRepo + "/manifests/v1"
	for _, p := range []string{tag, BackupDir + "/refity-20260101-030000.db.gz"} {
		if err := os.Remove(e.srv.File(p)); err != nil {
			t.Fatal(err)
		}
	}
	st := copyNow(t, d)
	if _, err := os.Stat(second.File(tag)); err != nil || st.Deleted != 1 {
		t.Fatalf("only the old database backup goes at once: %+v %v", st, err)
	}
	missing, err := d.CopyMissing()
	if err != nil || len(missing) != 1 {
		t.Fatal(missing, err)
	}
	if err := d.SetCopyMissing(map[string]time.Time{tag: time.Now().AddDate(0, 0, -31)}); err != nil {
		t.Fatal(err)
	}
	if st = copyNow(t, d); st.Deleted != 1 || st.Error != "" {
		t.Errorf("%+v", st)
	}
	wantSame(t, e.srv, second)

	// A lost main storage must not empty the copy, however long ago that was.
	if err := os.RemoveAll(e.srv.File("registry")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.srv.File("registry"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st = copyNow(t, d); st.Error == "" || st.Deleted != 0 || len(tree(t, second)) == 0 {
		t.Errorf("%+v", st)
	}
	_ = im
}

func TestCopyLeavesDamagedLayersOut(t *testing.T) {
	e, d, second, _ := newCopyEnv(t, envOpts{})
	e.pushImage(gcRepo, "v1")
	e.waitDrained(10 * time.Second)
	var bad string
	for p := range tree(t, e.srv) {
		if strings.Contains(p, "/blobs/") {
			bad = p
		}
	}
	good, _ := os.ReadFile(e.srv.File("registry/" + bad))
	putStored(t, e.srv, "registry/"+bad, strings.Repeat("x", len(good)))
	st := copyNow(t, d)
	if st.Failed != 1 || !strings.Contains(st.Error, "damaged") || st.CompleteAt != nil {
		t.Errorf("%+v", st)
	}
	if _, ok := tree(t, second)[bad]; ok {
		t.Error("the damaged layer was copied")
	}
	if len(tree(t, second)) != len(tree(t, e.srv))-1 {
		t.Error("the rest must be copied all the same")
	}
	putStored(t, e.srv, "registry/"+bad, string(good))
	if st = copyNow(t, d); st.Error != "" || st.FilesDone != 1 {
		t.Errorf("%+v", st)
	}
	wantSame(t, e.srv, second)
}

func TestCopyRefusesForeignStorage(t *testing.T) {
	e, d, second, s := newCopyEnv(t, envOpts{})
	var invalid *InvalidError
	ctx := context.Background()
	marker, err := os.ReadFile(second.File(copyMarker))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(second.File(copyMarker)); err != nil {
		t.Fatal(err)
	}
	putStored(t, second, "registry/other/app/manifests/v1", "{}")
	if err := SaveCopySettings(ctx, d, s); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "already") {
		t.Errorf("another registry's storage: %v", err)
	}
	putStored(t, second, copyMarker, string(marker))
	putStored(t, e.srv, copyMarker, string(marker))
	if err := SaveCopySettings(ctx, d, s); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "another one") {
		t.Errorf("the main storage itself: %v", err)
	}
	if st := copyNow(t, d); st.Error == "" {
		t.Errorf("%+v", st)
	}
	for _, bad := range []CopySettings{{Enabled: true}, func() CopySettings { b := s; b.Host = "sftp://x/"; return b }(), func() CopySettings { b := s; b.Port = "abc"; return b }(), func() CopySettings { b := s; b.KeepDays = 0; return b }()} {
		if err := SaveCopySettings(ctx, d, bad); !errors.As(err, &invalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestCopyOutageAndRestart(t *testing.T) {
	e, d, second, s := newCopyEnv(t, envOpts{})
	e.pushImage(gcRepo, "v1")
	e.waitDrained(10 * time.Second)
	probeStorage = func(*config.Config) (string, error) { return "", errors.New("no route") }
	st := copyNow(t, d)
	if st.Error == "" || copyRetryAt.IsZero() {
		t.Fatalf("%+v", st)
	}
	probeStorage = func(*config.Config) (string, error) { return "SHA256:one", nil }
	if err := checkCopy(d, time.Now()); err != nil {
		t.Fatal(err)
	}
	if st, _ := LoadCopyStatus(d); st.Running {
		t.Fatal("tried again too early")
	}
	// The process ended during a run: the next start goes on.
	if err := saveJSONSetting(d, copyStatusKey, CopyStatus{Running: true}); err != nil {
		t.Fatal(err)
	}
	resetCopy()
	if err := checkCopy(d, time.Now()); err != nil {
		t.Fatal(err)
	}
	hubEventually(t, "copy", func() bool { st, _ := LoadCopyStatus(d); return !st.Running && st.CompleteAt != nil })
	wantSame(t, e.srv, second)

	// The daily run.
	past := time.Now().Add(-time.Minute)
	s.NextRunAt = &past
	if err := saveJSONSetting(d, copyKey, s); err != nil {
		t.Fatal(err)
	}
	e.pushImage(gcRepo, "v2")
	e.waitDrained(10 * time.Second)
	if err := checkCopy(d, time.Now()); err != nil {
		t.Fatal(err)
	}
	hubEventually(t, "daily copy", func() bool { st, _ := LoadCopyStatus(d); return !st.Running && st.FilesDone > 0 })
	wantSame(t, e.srv, second)
	if now, _ := LoadCopySettings(d); now.NextRunAt == nil || !now.NextRunAt.After(time.Now()) {
		t.Error("the next run was not set")
	}

	probeStorage = func(c *config.Config) (string, error) { return "", sftp.ErrHostKey }
	if st := copyNow(t, d); !strings.Contains(st.Error, "another key") {
		t.Errorf("%+v", st)
	}
}
