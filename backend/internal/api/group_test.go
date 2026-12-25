package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp/sftptest"
)

func deleteGroup(h *APIHandler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.DeleteGroupHandler(rec, httptest.NewRequest(http.MethodDelete, "/api/groups/"+path, nil))
	return rec
}

func putRemote(t *testing.T, srv *sftptest.Server, path string) {
	t.Helper()
	p := srv.File(path)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteGroup(t *testing.T) {
	h, srv := newDeleteEnv(t)
	if err := h.db.CreateGroup("grp"); err != nil {
		t.Fatal(err)
	}
	if err := h.db.CreateGroup("other"); err != nil {
		t.Fatal(err)
	}

	if rec := deleteGroup(h, "grp"); rec.Code != http.StatusConflict {
		t.Fatalf("group with a repository: %d %s", rec.Code, rec.Body)
	}
	if !exists(t, srv, "registry/grp/app/manifests/latest") {
		t.Fatal("a refused delete removed files")
	}

	if err := h.db.DeleteRepository("grp/app"); err != nil {
		t.Fatal(err)
	}
	// grp/app/manifests/latest is still there, as after a repository delete that lost the connection.
	if rec := deleteGroup(h, "grp"); rec.Code != http.StatusOK {
		t.Fatalf("empty group: %d %s", rec.Code, rec.Body)
	}
	if exists(t, srv, "registry/grp") {
		t.Fatal("the folder is still there")
	}
	groups, err := h.db.GetGroups()
	if err != nil || !slices.Equal(groups, []string{"other"}) {
		t.Fatalf("groups %v, %v", groups, err)
	}
	if !exists(t, srv, "registry/other/svc/manifests/latest") || !exists(t, srv, "unrelated-data.txt") {
		t.Fatal("something else was deleted")
	}
	if rec := deleteGroup(h, "grp"); rec.Code != http.StatusNotFound {
		t.Fatalf("again: %d", rec.Code)
	}
}

func TestDeleteGroupRejectsUnsafeNames(t *testing.T) {
	h, srv := newDeleteEnv(t)
	for _, p := range []string{"", "%2e%2e", "%252e%252e", "grp%2Fapp", "grp/app", "%2e", "a..b", "other"} {
		if rec := deleteGroup(h, p); rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Errorf("%q: %d %s", p, rec.Code, rec.Body)
		}
	}
	for _, f := range []string{"registry/grp/app/manifests/latest", "registry/other/svc/manifests/latest", "unrelated-data.txt"} {
		if !exists(t, srv, f) {
			t.Fatalf("%s is gone", f)
		}
	}
}

func TestDeleteGroupKeepsItWhenStorageIsDown(t *testing.T) {
	h, srv := newDeleteEnv(t)
	if err := h.db.CreateGroup("empty"); err != nil {
		t.Fatal(err)
	}
	putRemote(t, srv, "registry/empty/x")
	srv.SetRefuse(true)
	srv.DropAll()
	if rec := deleteGroup(h, "empty"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if groups, _ := h.db.GetGroups(); !slices.Contains(groups, "empty") {
		t.Fatal("the group is no longer listed, so nobody can repeat the delete")
	}
}

// Images pushed without a group live in the folder of the group with their name.
func TestDeleteGroupTakesTagsPushedWithoutGroup(t *testing.T) {
	h, srv := newDeleteEnv(t)
	if err := h.db.SaveImage(database.ImageRecord{Name: "solo", Tag: "v1", Digest: "sha256:x", Content: "{}"}); err != nil {
		t.Fatal(err)
	}
	putRemote(t, srv, "registry/solo/manifests/v1")

	rec := httptest.NewRecorder()
	h.GetRepositoriesByGroupHandler(rec, httptest.NewRequest(http.MethodGet, "/api/groups/solo/repositories", nil))
	var listed struct {
		OwnTags      int   `json:"own_tags"`
		Repositories []any `json:"repositories"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || listed.OwnTags != 1 || len(listed.Repositories) != 0 {
		t.Fatalf("listing: %s %v", rec.Body, err)
	}
	// The UI shows them under the reserved repository name "_".
	rec = httptest.NewRecorder()
	h.GetTagsByRepositoryHandler(rec, httptest.NewRequest(http.MethodGet, "/api/groups/solo/repositories/_/tags", nil))
	var own struct {
		Tags []Tag `json:"tags"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &own); err != nil || len(own.Tags) != 1 || own.Tags[0].Name != "v1" {
		t.Fatalf("own tags: %d %s %v", rec.Code, rec.Body, err)
	}
	if rec := deleteGroup(h, "solo"); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if groups, _ := h.db.GetGroups(); slices.Contains(groups, "solo") {
		t.Fatal("still listed")
	}
	if exists(t, srv, "registry/solo") {
		t.Fatal("files left")
	}
}

// "_" is a wildcard for LIKE. Deleting the group a_b must not reach the repositories of axb.
func TestGroupsWithUnderscoreOwnOnlyTheirRepositories(t *testing.T) {
	h, _ := newDeleteEnv(t)
	for _, name := range []string{"a_b/one", "axb/two", "A_B/three", "a_bc/four"} {
		if _, err := h.db.CreateRepository(name); err != nil {
			t.Fatal(err)
		}
	}
	repos, err := h.db.GetRepositoriesByGroup("a_b")
	if err != nil || !slices.Equal(repos, []string{"a_b/one"}) {
		t.Fatalf("%v, %v", repos, err)
	}
}

func TestDeleteGroupNeedsAdmin(t *testing.T) {
	r := newSessionRouter(t)
	if code, _ := call(t, r, http.MethodDelete, "/api/groups/x", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("without a login: %d", code)
	}
}
