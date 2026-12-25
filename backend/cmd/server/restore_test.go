package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp/sftptest"
	"refity/backend/internal/registry"
)

func TestRestoreDatabase(t *testing.T) {
	srv := sftptest.New(t)
	drv := srv.Pool(t, 1, 0, 0)
	put := func(name string, raw []byte) {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		_, _ = z.Write(raw)
		_ = z.Close()
		p := srv.File(registry.BackupDir + "/" + name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, err := database.NewDatabase(filepath.Join(t.TempDir(), "refity.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.CreateUser("saved", "saved-password-1", "admin"); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if err := old.Snapshot(snap); err != nil {
		t.Fatal(err)
	}
	old.Close()
	raw, _ := os.ReadFile(snap)
	put("refity-20260101-000000.db.gz", raw)
	put("refity-20260102-000000.db.gz", []byte("this is no database"))

	dir := t.TempDir()
	target := filepath.Join(dir, "refity.db")
	if err := os.WriteFile(target, []byte("current"), 0o640); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := restoreDatabase(context.Background(), drv, "refity-20260102-000000.db.gz", dir, now); err == nil {
		t.Fatal("a damaged backup was accepted")
	}
	if b, _ := os.ReadFile(target); string(b) != "current" {
		t.Fatal("a damaged backup replaced the database")
	}
	if err := restoreDatabase(context.Background(), drv, "refity-20260101-000000.db.gz", dir, now); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(target + ".before-restore-*"); len(m) != 1 {
		t.Error("the old database was not kept")
	}
	d, err := database.NewDatabase(target)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.GetUserByUsername("saved"); err != nil {
		t.Error("the restored database lacks the saved user")
	}
}
