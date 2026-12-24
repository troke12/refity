package database

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A database created by an older version (users table without token_version) is upgraded in place.
func TestTokenVersionMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "refity.db")
	old, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL, role TEXT DEFAULT 'user', created_at DATETIME DEFAULT CURRENT_TIMESTAMP);
		INSERT INTO users (username, password_hash, role) VALUES ('admin', 'x', 'admin');`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	db, err := NewDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	u, err := db.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	if u.TokenVersion != 0 {
		t.Fatalf("token_version = %d, want 0", u.TokenVersion)
	}
	if _, err := os.Stat(filepath.Join(dir, InitialAdminPasswordFile)); !os.IsNotExist(err) {
		t.Fatal("an existing database got a new initial admin password file")
	}
}

func TestPasswordChangeAndLogoutRevokeTokens(t *testing.T) {
	db, err := NewDatabase(filepath.Join(t.TempDir(), "refity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	u, _ := db.GetUserByUsername("admin")
	if err := db.UpdateUserPassword(u.ID, "new-hash"); err != nil {
		t.Fatal(err)
	}
	if err := db.RevokeTokens(u.ID); err != nil {
		t.Fatal(err)
	}
	after, _ := db.GetUserByID(u.ID)
	if after.TokenVersion != u.TokenVersion+2 {
		t.Fatalf("token_version %d -> %d, want +2", u.TokenVersion, after.TokenVersion)
	}
}

// The generated admin password goes to a 0600 file, never to the log.
func TestInitialAdminPasswordWrittenToPrivateFile(t *testing.T) {
	dir := t.TempDir()
	db, err := NewDatabase(filepath.Join(dir, "refity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := filepath.Join(dir, InitialAdminPasswordFile)
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", st.Mode().Perm())
	}
	b, _ := os.ReadFile(p)
	pw := strings.TrimSpace(string(b))
	u, _ := db.GetUserByUsername("admin")
	if len(pw) < 20 || u == nil {
		t.Fatalf("unexpected password file content length %d", len(pw))
	}
}

func count(t *testing.T, db *Database, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Pushing an existing tag again used to file the new layers under whichever image was inserted last.
func TestSaveImageReplacesTheRightImage(t *testing.T) {
	db, err := NewDatabase(filepath.Join(t.TempDir(), "refity.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.db.SetMaxOpenConns(1) // one connection, so a stale last_insert_rowid() would be visible
	save := func(tag, digest string) {
		t.Helper()
		if err := db.SaveImage(ImageRecord{Name: "g/a", Tag: tag, Digest: digest, Content: "content-" + digest,
			Layers: []ImageLayer{{Digest: "layer-" + digest, MediaType: "m", Size: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	save("one", "d1")
	save("two", "d2")
	save("one", "d3")
	for tag, digest := range map[string]string{"one": "d3", "two": "d2"} {
		img, err := db.GetImage("g/a", tag)
		if err != nil || img.Digest != digest {
			t.Fatalf("%s: %+v %v", tag, img, err)
		}
		layers, err := db.GetLayersByImageID(img.ID)
		if err != nil || len(layers) != 1 || layers[0].Digest != "layer-"+digest {
			t.Fatalf("%s layers: %+v %v", tag, layers, err)
		}
	}
	if err := db.DeleteImage("g/a", "one"); err != nil {
		t.Fatal(err)
	}
	if l, m := count(t, db, `SELECT COUNT(*) FROM layers`), count(t, db, `SELECT COUNT(*) FROM manifests`); l != 1 || m != 1 {
		t.Fatalf("after deleting a tag: %d layers, %d manifests, want 1 and 1", l, m)
	}
	if err := db.DeleteRepository("g/a"); err != nil {
		t.Fatal(err)
	}
	if l, m := count(t, db, `SELECT COUNT(*) FROM layers`), count(t, db, `SELECT COUNT(*) FROM manifests`); l+m != 0 {
		t.Fatalf("after deleting the repository: %d layers, %d manifests left", l, m)
	}
}

// Rows left behind by older versions are removed at startup, but not a manifest that is still in use.
func TestOrphanRowsRemovedAtStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "refity.db")
	db, err := NewDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveImage(ImageRecord{Name: "g/a", Tag: "t", Digest: "used", Content: "c", Layers: []ImageLayer{{Digest: "l", MediaType: "m"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`INSERT INTO layers (image_id, digest, size, media_type) VALUES (999, 'x', 1, 'm');
		INSERT INTO manifests (image_id, digest, content) VALUES (999, 'unused', 'c'), (999, 'used', 'c')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = NewDatabase(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n := count(t, db, `SELECT COUNT(*) FROM layers`); n != 1 {
		t.Fatalf("%d layers, want 1", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM manifests WHERE digest = 'unused'`); n != 0 {
		t.Fatal("orphaned manifest survived")
	}
	if n := count(t, db, `SELECT COUNT(*) FROM manifests WHERE digest = 'used'`); n != 2 {
		t.Fatalf("%d copies of a manifest in use, want 2", n)
	}
}
