package registry

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"refity/backend/internal/database"
	"refity/backend/internal/driver/local"
	"refity/backend/internal/ratelimit"
)

func TestValidateManifestRef(t *testing.T) {
	ok := []string{"latest", "v1.2.5", "1.0", "_x", "prod-117", strings.Repeat("a", 128),
		"sha256:" + strings.Repeat("ab", 32)}
	bad := []string{"", ".", "..", "../x", "a/b", `a\b`, ".hidden", "-x", "a\x00b", strings.Repeat("a", 129),
		"sha256:short", "sha256:" + strings.Repeat("AB", 32)}
	for _, ref := range ok {
		if !validateManifestRef(ref) {
			t.Errorf("validateManifestRef(%q) = false, want true", ref)
		}
	}
	for _, ref := range bad {
		if validateManifestRef(ref) {
			t.Errorf("validateManifestRef(%q) = true, want false", ref)
		}
	}
}

func TestValidateGroupName(t *testing.T) {
	for _, name := range []string{"ochi", "my-group", "a.b", "g_1"} {
		if !ValidateGroupName(name) {
			t.Errorf("ValidateGroupName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", ".", "..", "a/b", "a..b", ".x", "-x", "%2e%2e", "a b", "a%"} {
		if ValidateGroupName(name) {
			t.Errorf("ValidateGroupName(%q) = true, want false", name)
		}
	}
}

// newAuthEnv starts the full /v2/ router (basicAuth included) with a real user database holding an
// admin ("boss") and a non-admin ("viewer").
func newAuthEnv(t *testing.T) (*testEnv, *database.Database) {
	t.Helper()
	e := newEnv(t, envOpts{})
	registryAuthLimiter = ratelimit.New(20, 5*time.Minute)
	db, err := database.NewDatabase(filepath.Join(t.TempDir(), "refity.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.CreateUser("boss", "boss-password-123", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateUser("viewer", "viewer-password-123", "user"); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewRouterWithDeps(local.NewDriver(t.TempDir()), e.drv, e.cfg, db, nil))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { registryAuthLimiter = ratelimit.New(20, 5*time.Minute) })
	e.url = ts.URL
	return e, db
}

func (e *testEnv) doAs(user, pass, method, path string, body []byte) *http.Response {
	e.t.Helper()
	req, err := http.NewRequest(method, e.url+path, bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	readAll(e.t, resp)
	return resp
}

func TestRegistryPushRequiresAdmin(t *testing.T) {
	e, _ := newAuthEnv(t)

	if resp := e.doAs("", "", http.MethodGet, "/v2/", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous /v2/: %d, want 401", resp.StatusCode)
	}
	if resp := e.doAs("viewer", "wrong-password", http.MethodGet, "/v2/", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d, want 401", resp.StatusCode)
	}
	// A non-admin may read...
	if resp := e.doAs("viewer", "viewer-password-123", http.MethodGet, "/v2/", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer GET /v2/: %d, want 200", resp.StatusCode)
	}
	// ...but every way of writing is refused, including the GET that commits an upload.
	writes := []struct{ method, path string }{
		{http.MethodPost, "/v2/grp/app/blobs/uploads/"},
		{http.MethodPatch, "/v2/grp/app/blobs/uploads/123"},
		{http.MethodPut, "/v2/grp/app/blobs/uploads/123?digest=sha256:" + strings.Repeat("0", 64)},
		{http.MethodGet, "/v2/grp/app/blobs/uploads/123?digest=sha256:" + strings.Repeat("0", 64)},
		{http.MethodPut, "/v2/grp/app/manifests/latest"},
		{http.MethodDelete, "/v2/grp/app/manifests/latest"},
	}
	for _, w := range writes {
		if resp := e.doAs("viewer", "viewer-password-123", w.method, w.path, nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("viewer %s %s: %d, want 403", w.method, w.path, resp.StatusCode)
		}
	}
	// An admin may push.
	if resp := e.doAs("boss", "boss-password-123", http.MethodPost, "/v2/grp/app/blobs/uploads/", nil); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("admin POST upload: %d, want 202", resp.StatusCode)
	}
}

// A spoofed X-Forwarded-For from a client that is not a trusted proxy must not give it a fresh
// rate-limit bucket per request.
func TestRegistryAuthRateLimitIgnoresSpoofedForwardedFor(t *testing.T) {
	e, _ := newAuthEnv(t)
	limited := false
	for i := 0; i < 25 && !limited; i++ {
		req, _ := http.NewRequest(http.MethodGet, e.url+"/v2/", nil)
		req.SetBasicAuth("boss", "wrong")
		// httptest listens on 127.0.0.1, a trusted proxy by default, so the header is consulted: the
		// rightmost entry is what our own proxy would have appended. Vary only the client-written part.
		req.Header.Set("X-Forwarded-For", "10.9.9."+string(rune('0'+i%10))+", 203.0.113.7")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		readAll(t, resp)
		limited = resp.StatusCode == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("25 failed logins from one client were never rate limited")
	}
}

func TestManifestPutIsSizeLimited(t *testing.T) {
	e := newEnv(t, envOpts{})
	big := bytes.Repeat([]byte("a"), maxManifestBytes+1)
	resp := e.do(http.MethodPut, "/v2/grp/app/manifests/latest", big,
		map[string]string{"Content-Type": "application/vnd.oci.image.manifest.v1+json"})
	body := readAll(t, resp)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized manifest: %d %s, want 413", resp.StatusCode, body)
	}
}
