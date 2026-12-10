package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type fakeUsers map[int64]CurrentUser

func (f fakeUsers) lookup(id int64) (CurrentUser, error) {
	u, ok := f[id]
	if !ok {
		return CurrentUser{}, errors.New("no such user")
	}
	return u, nil
}

func setup(t *testing.T, users fakeUsers) {
	t.Helper()
	InitSecret("test-secret-test-secret-test-secret")
	SetUserLookup(users.lookup)
	t.Cleanup(func() { SetUserLookup(nil); InitSecret("") })
}

func callMe(t *testing.T, token string, extra map[string]string) (int, string) {
	t.Helper()
	var gotRole string
	h := JWTMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _, gotRole = GetUserFromRequest(r)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, gotRole
}

func TestTokenRevokedWhenVersionChanges(t *testing.T) {
	users := fakeUsers{1: {ID: 1, Username: "admin", Role: "admin", TokenVersion: 0}}
	setup(t, users)
	tok, err := GenerateToken(1, "admin", "admin", 0)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := callMe(t, tok, nil); code != http.StatusOK {
		t.Fatalf("valid token: %d", code)
	}
	users[1] = CurrentUser{ID: 1, Username: "admin", Role: "admin", TokenVersion: 1} // password changed / logout
	if code, _ := callMe(t, tok, nil); code != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d, want 401", code)
	}
	delete(users, 1) // user deleted
	if code, _ := callMe(t, tok, nil); code != http.StatusUnauthorized {
		t.Fatalf("token of deleted user: %d, want 401", code)
	}
}

// The role comes from the database, not from the token: a demoted admin loses admin rights at once.
func TestRoleComesFromDatabase(t *testing.T) {
	users := fakeUsers{1: {ID: 1, Username: "admin", Role: "user"}}
	setup(t, users)
	tok, _ := GenerateToken(1, "admin", "admin", 0) // issued while still admin
	if code, role := callMe(t, tok, nil); code != http.StatusOK || role != "user" {
		t.Fatalf("got %d role=%q, want 200 role=user", code, role)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	AdminMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("demoted user reached an admin handler")
	})).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("admin route for demoted user: %d, want 403", rec.Code)
	}
}

func TestClientHeadersAreNotTrusted(t *testing.T) {
	setup(t, fakeUsers{1: {ID: 1, Username: "dev", Role: "user"}})
	tok, _ := GenerateToken(1, "dev", "user", 0)
	if _, role := callMe(t, tok, map[string]string{"X-Role": "admin", "X-User-ID": "99"}); role != "user" {
		t.Fatalf("role = %q, want user", role)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Role", "admin")
	req.Header.Set("X-User-ID", "1")
	if id, _, role := GetUserFromRequest(req); id != 0 || role != "" {
		t.Fatalf("GetUserFromRequest read headers: id=%d role=%q", id, role)
	}
}

func TestMiddlewareFailsClosedWithoutLookup(t *testing.T) {
	InitSecret("test-secret-test-secret-test-secret")
	SetUserLookup(nil)
	t.Cleanup(func() { InitSecret("") })
	tok, _ := GenerateToken(1, "admin", "admin", 0)
	if code, _ := callMe(t, tok, nil); code != http.StatusUnauthorized {
		t.Fatalf("no lookup configured: %d, want 401", code)
	}
}

func TestRejectsForgedAndMalformedTokens(t *testing.T) {
	setup(t, fakeUsers{1: {ID: 1, Username: "admin", Role: "admin"}})
	none := jwt.NewWithClaims(jwt.SigningMethodNone, Claims{UserID: 1, Role: "admin",
		RegisteredClaims: jwt.RegisteredClaims{Issuer: "refity", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}})
	noneTok, _ := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	other := jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{UserID: 1, Role: "admin",
		RegisteredClaims: jwt.RegisteredClaims{Issuer: "refity", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}})
	otherTok, _ := other.SignedString([]byte("some-other-secret"))
	noExp := jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{UserID: 1, Role: "admin",
		RegisteredClaims: jwt.RegisteredClaims{Issuer: "refity"}})
	noExpTok, _ := noExp.SignedString([]byte("test-secret-test-secret-test-secret"))
	for name, tok := range map[string]string{
		"alg none": noneTok, "wrong key": otherTok, "no expiry": noExpTok,
		"many dots": strings.Repeat(".", 10000), "empty": "",
	} {
		if code, _ := callMe(t, tok, nil); code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, code)
		}
	}
}

func TestValidateNewPassword(t *testing.T) {
	if ValidateNewPassword("short") == nil {
		t.Error("short password accepted")
	}
	if ValidateNewPassword(strings.Repeat("x", MaxPasswordBytes+1)) == nil {
		t.Error("password over bcrypt's 72-byte limit accepted")
	}
	if err := ValidateNewPassword("correct horse battery"); err != nil {
		t.Errorf("good password refused: %v", err)
	}
}

func TestCheckPasswordUnknownUser(t *testing.T) {
	if CheckPassword("", false, "anything") {
		t.Fatal("unknown user authenticated")
	}
}
