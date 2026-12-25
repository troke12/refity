package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func login(t *testing.T, r http.Handler, user, password string) string {
	t.Helper()
	code, out := call(t, r, http.MethodPost, "/api/auth/login", "", fmt.Sprintf(`{"username":%q,"password":%q}`, user, password))
	if code != http.StatusOK {
		t.Fatalf("login %s: %d", user, code)
	}
	return out["token"].(string)
}

func TestUserManagement(t *testing.T) {
	r := newSessionRouter(t)
	db := r.apiHandler.db
	alice := login(t, r, "alice", "alice-password-1")
	do := func(token, method, path, body string, want int) map[string]any {
		t.Helper()
		code, out := call(t, r, method, path, token, body)
		if code != want {
			t.Fatalf("%s %s %s: %d %v, want %d", method, path, body, code, out, want)
		}
		return out
	}
	do(alice, "POST", "/api/users", `{"username":"bob","password":"short","role":"user"}`, 400)
	do(alice, "POST", "/api/users", `{"username":"b:ob","password":"bob-password-12","role":"user"}`, 400)
	do(alice, "POST", "/api/users", `{"username":"bob","password":"bob-password-12","role":"root"}`, 400)
	do(alice, "POST", "/api/users", `{"username":"bob","password":"bob-password-12","role":"user"}`, 201)
	do(alice, "POST", "/api/users", `{"username":"bob","password":"bob-password-12","role":"user"}`, 409)
	bob := login(t, r, "bob", "bob-password-12")

	// Everything here is for admins.
	for _, p := range []string{"/api/users", "/api/tokens", "/api/activity", "/api/webhooks", "/api/trash", "/api/maintenance/backups"} {
		do(bob, "GET", p, "", 403)
		do("", "GET", p, "", 401)
	}

	u, _ := db.GetUserByUsername("bob")
	a, _ := db.GetUserByUsername("alice")
	admin, _ := db.GetUserByUsername("admin")
	path := func(id int64) string { return fmt.Sprintf("/api/users/%d", id) }
	do(alice, "DELETE", path(a.ID), "", 409) // herself
	do(alice, "DELETE", path(admin.ID), "", 200)
	do(alice, "PUT", path(a.ID), `{"role":"user"}`, 409) // the last admin
	do(alice, "PUT", path(u.ID), `{"role":"admin"}`, 200)
	do(bob, "GET", "/api/users", "", 200) // takes effect without a new login
	do(alice, "PUT", path(u.ID), `{"password":"another-password-1"}`, 200)
	do(bob, "GET", "/api/users", "", 401) // the old session is over
	do(alice, "DELETE", path(u.ID), "", 200)
	do(alice, "DELETE", path(u.ID), "", 404)
	if err := db.RemoveUser(a.ID); err == nil {
		t.Fatal("the last admin was deleted")
	}
	out := do(alice, "GET", "/api/activity?q=bob", "", 200)
	if n := len(out["activity"].([]any)); n != 4 {
		t.Errorf("%d lines about bob, want 4", n)
	}
}

func TestSecretsAreShownOnce(t *testing.T) {
	r := newSessionRouter(t)
	alice := login(t, r, "alice", "alice-password-1")
	code, out := call(t, r, "POST", "/api/tokens", alice, `{"name":"ci","can_push":true,"repositories":["ochi/*"]}`)
	secret, _ := out["secret"].(string)
	if code != 201 || !strings.HasPrefix(secret, "rft_") || len(secret) < 40 {
		t.Fatalf("%d %v", code, out)
	}
	for _, body := range []string{`{"name":"ci","repositories":["*"]}`, `{"name":"x","repositories":[]}`, `{"name":"x","repositories":["[a"]}`} {
		if code, _ := call(t, r, "POST", "/api/tokens", alice, body); code != 409 && code != 400 {
			t.Errorf("%s: %d", body, code)
		}
	}
	code, out = call(t, r, "POST", "/api/webhooks", alice, `{"name":"d","url":"https://example.com/hook/very-secret","format":"discord","secret":"hush","events":["push"],"repositories":["*"],"enabled":true}`)
	if code != 200 {
		t.Fatalf("webhook: %d %v", code, out)
	}
	id := int(out["id"].(float64))
	// Changing the name keeps the credentials.
	if code, out = call(t, r, "PUT", fmt.Sprintf("/api/webhooks/%d", id), alice, `{"name":"e","format":"discord","events":["push"],"repositories":["*"],"enabled":false}`); code != 200 {
		t.Fatalf("change: %d %v", code, out)
	}
	if h, _ := r.apiHandler.db.GetWebhook(int64(id)); h.URL != "https://example.com/hook/very-secret" || h.Secret != "hush" || h.Name != "e" {
		t.Errorf("%+v", h)
	}
	for _, p := range []string{"/api/tokens", "/api/webhooks", "/api/activity"} {
		req := httptest.NewRequest("GET", p, nil)
		req.Header.Set("Authorization", "Bearer "+alice)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		for _, s := range []string{secret, "very-secret", "hush"} {
			if strings.Contains(rec.Body.String(), s) {
				t.Errorf("%s shows a secret", p)
			}
		}
	}
	if code, _ := call(t, r, "POST", "/api/webhooks", alice, `{"name":"d","url":"file:///etc/passwd","format":"json","events":["push"],"repositories":["*"]}`); code != 400 {
		t.Errorf("file URL: %d", code)
	}
}
