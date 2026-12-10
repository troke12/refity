package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"refity/backend/internal/auth"
	"refity/backend/internal/config"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp/sftptest"
)

func newSessionRouter(t *testing.T) *APIRouter {
	t.Helper()
	db, err := database.NewDatabase(filepath.Join(t.TempDir(), "refity.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.CreateUser("alice", "alice-password-1", "admin"); err != nil {
		t.Fatal(err)
	}
	auth.InitSecret("session-test-secret-session-test-secret")
	auth.SetUserLookup(func(id int64) (auth.CurrentUser, error) {
		u, err := db.GetUserByID(id)
		if err != nil {
			return auth.CurrentUser{}, err
		}
		return auth.CurrentUser{ID: u.ID, Username: u.Username, Role: u.Role, TokenVersion: u.TokenVersion}, nil
	})
	t.Cleanup(func() { auth.SetUserLookup(nil); auth.InitSecret("") })
	loginLimiter = loginLimiterFresh()
	cfg := &config.Config{JWTSecret: "x", SpoolDir: t.TempDir(), UploadWorkers: 1}
	return NewAPIRouter(sftptest.New(t).Pool(t, 1, 0, 0), db, cfg)
}

func call(t *testing.T, r http.Handler, method, path, token, body string) (int, map[string]interface{}) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.RemoteAddr = "198.51.100.20:1234"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	out := map[string]interface{}{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestSessionRevocation(t *testing.T) {
	r := newSessionRouter(t)

	code, out := call(t, r, http.MethodPost, "/api/auth/login", "", `{"username":"alice","password":"alice-password-1"}`)
	if code != http.StatusOK {
		t.Fatalf("login: %d", code)
	}
	first, _ := out["token"].(string)
	if code, _ := call(t, r, http.MethodGet, "/api/auth/me", first, ""); code != http.StatusOK {
		t.Fatalf("me: %d", code)
	}

	// Too-short new password is refused.
	if code, _ := call(t, r, http.MethodPut, "/api/auth/password", first,
		`{"current_password":"alice-password-1","new_password":"short"}`); code != http.StatusBadRequest {
		t.Fatalf("short password: %d, want 400", code)
	}

	// Changing the password revokes the old token and hands back a working new one.
	code, out = call(t, r, http.MethodPut, "/api/auth/password", first,
		`{"current_password":"alice-password-1","new_password":"alice-password-2"}`)
	if code != http.StatusOK {
		t.Fatalf("change password: %d", code)
	}
	second, _ := out["token"].(string)
	if second == "" {
		t.Fatal("password change returned no token")
	}
	if code, _ := call(t, r, http.MethodGet, "/api/auth/me", first, ""); code != http.StatusUnauthorized {
		t.Fatalf("old token after password change: %d, want 401", code)
	}
	if code, _ := call(t, r, http.MethodGet, "/api/auth/me", second, ""); code != http.StatusOK {
		t.Fatalf("new token: %d", code)
	}

	// Logout revokes it too.
	if code, _ := call(t, r, http.MethodPost, "/api/auth/logout", second, ""); code != http.StatusOK {
		t.Fatalf("logout: %d", code)
	}
	if code, _ := call(t, r, http.MethodGet, "/api/auth/me", second, ""); code != http.StatusUnauthorized {
		t.Fatalf("token after logout: %d, want 401", code)
	}
	// Logout itself needs a valid token.
	if code, _ := call(t, r, http.MethodPost, "/api/auth/logout", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("anonymous logout: %d, want 401", code)
	}
}

func TestLoginUnknownUserAndWrongPasswordLookTheSame(t *testing.T) {
	r := newSessionRouter(t)
	c1, o1 := call(t, r, http.MethodPost, "/api/auth/login", "", `{"username":"nobody","password":"x"}`)
	c2, o2 := call(t, r, http.MethodPost, "/api/auth/login", "", `{"username":"alice","password":"x"}`)
	if c1 != http.StatusUnauthorized || c2 != http.StatusUnauthorized || o1["message"] != o2["message"] {
		t.Fatalf("unknown user %d %v vs wrong password %d %v", c1, o1, c2, o2)
	}
}
