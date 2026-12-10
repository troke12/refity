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
