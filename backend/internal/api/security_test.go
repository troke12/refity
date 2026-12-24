package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"refity/backend/internal/config"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp/sftptest"
)

// newDeleteEnv returns a handler over a fake Storage Box holding two repositories and a file outside
// registry/, plus the database with grp/app registered.
func newDeleteEnv(t *testing.T) (*APIHandler, *sftptest.Server) {
	t.Helper()
	srv := sftptest.New(t)
	for _, f := range []string{"registry/grp/app/manifests/latest", "registry/other/svc/manifests/latest", "unrelated-data.txt"} {
		p := srv.File(f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := database.NewDatabase(filepath.Join(t.TempDir(), "refity.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.CreateRepository("grp/app"); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{JWTSecret: "x", SpoolDir: t.TempDir(), UploadWorkers: 1}
	return NewAPIHandler(srv.Pool(t, 2, 0, 0), db, cfg), srv
}

func exists(t *testing.T, srv *sftptest.Server, path string) bool {
	t.Helper()
	_, err := os.Stat(srv.File(path))
	return err == nil
}

// The double decode that turned "%252e%252e" into ".." made DELETE /api/repositories/... a recursive
// delete of the whole storage root. Every traversal spelling must be refused and delete nothing.
func TestDeleteRepositoryRejectsTraversal(t *testing.T) {
	h, srv := newDeleteEnv(t)
	for _, target := range []string{
		"/api/repositories/%2e%2e",
		"/api/repositories/%252e%252e",
		"/api/repositories/%252e%252e%252f%252e%252e",
		"/api/repositories/grp%2F..%2F..",
		"/api/repositories/grp/%252e%252e",
		"/api/repositories/.",
	} {
		rec := httptest.NewRecorder()
		h.DeleteRepositoryHandler(rec, httptest.NewRequest(http.MethodDelete, target, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE %s: %d, want 400", target, rec.Code)
		}
	}
	for _, f := range []string{"unrelated-data.txt", "registry/grp/app/manifests/latest", "registry/other/svc/manifests/latest"} {
		if !exists(t, srv, f) {
			t.Fatalf("%s was deleted", f)
		}
	}
}

// A valid name that is not a repository in the database (a whole group, for instance) must not reach
// the recursive remote delete.
func TestDeleteRepositoryRequiresKnownRepository(t *testing.T) {
	h, srv := newDeleteEnv(t)
	for _, target := range []string{"/api/repositories/other", "/api/repositories/other%2Fsvc", "/api/repositories/grp"} {
		rec := httptest.NewRecorder()
		h.DeleteRepositoryHandler(rec, httptest.NewRequest(http.MethodDelete, target, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("DELETE %s: %d, want 404", target, rec.Code)
		}
	}
	if !exists(t, srv, "registry/other/svc/manifests/latest") || !exists(t, srv, "registry/grp/app/manifests/latest") {
		t.Fatal("an unknown repository name deleted remote data")
	}

	// The real repository, encoded the way the web UI sends it, is still deleted.
	rec := httptest.NewRecorder()
	h.DeleteRepositoryHandler(rec, httptest.NewRequest(http.MethodDelete, "/api/repositories/grp%2Fapp", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE grp/app: %d %s", rec.Code, rec.Body)
	}
	if exists(t, srv, "registry/grp/app") {
		t.Fatal("grp/app folder still exists")
	}
	if !exists(t, srv, "registry/other/svc/manifests/latest") {
		t.Fatal("deleting grp/app touched another repository")
	}
}

func TestCreateRejectsUnsafeNames(t *testing.T) {
	h, srv := newDeleteEnv(t)
	for _, name := range []string{"..", "../escape", "grp/../../escape", "a/b/c", ".hidden", "-x", "grp/", "grp"} {
		rec := httptest.NewRecorder()
		h.CreateRepositoryHandler(rec, httptest.NewRequest(http.MethodPost, "/api/repositories",
			bytes.NewBufferString(`{"name":"`+name+`"}`)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("create repository %q: %d, want 400", name, rec.Code)
		}
	}
	for _, name := range []string{"..", ".", "a/b", "a..b", "%2e%2e"} {
		rec := httptest.NewRecorder()
		h.CreateGroupHandler(rec, httptest.NewRequest(http.MethodPost, "/api/groups",
			bytes.NewBufferString(`{"name":"`+name+`"}`)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("create group %q: %d, want 400", name, rec.Code)
		}
	}
	if exists(t, srv, "escape") {
		t.Fatal("a directory was created outside registry/")
	}
}

func TestDeleteTagValidatesNames(t *testing.T) {
	h, _ := newDeleteEnv(t)
	for _, target := range []string{"/api/repositories/%252e%252e/tags/latest", "/api/repositories/grp%2Fapp/tags/..%2F.."} {
		rec := httptest.NewRecorder()
		h.DeleteTagHandler(rec, httptest.NewRequest(http.MethodDelete, target, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE %s: %d, want 400", target, rec.Code)
		}
	}
}

// A one-word repository left over from older versions shares its folder with a group of the same
// name; deleting it must not take the group's repositories with it.
func TestDeleteOneWordRepositoryThatIsAlsoAGroup(t *testing.T) {
	h, srv := newDeleteEnv(t)
	if _, err := h.db.CreateRepository("other"); err != nil { // legacy one-word repo
		t.Fatal(err)
	}
	if _, err := h.db.CreateRepository("other/svc"); err != nil { // makes "other" a group
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.DeleteRepositoryHandler(rec, httptest.NewRequest(http.MethodDelete, "/api/repositories/other", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("DELETE other: %d, want 409", rec.Code)
	}
	if !exists(t, srv, "registry/other/svc/manifests/latest") {
		t.Fatal("deleting a one-word repository wiped the group of the same name")
	}
}

// A legacy one-word repository that is not a group is deleted, but only its own blobs/ and manifests/.
func TestDeleteOneWordRepositoryRemovesOnlyItsOwnFolders(t *testing.T) {
	h, srv := newDeleteEnv(t)
	for _, f := range []string{"registry/solo/manifests/latest", "registry/solo/blobs/sha256:aa", "registry/solo/unrelated"} {
		p := srv.File(f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.db.CreateRepository("solo"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.DeleteRepositoryHandler(rec, httptest.NewRequest(http.MethodDelete, "/api/repositories/solo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE solo: %d %s", rec.Code, rec.Body)
	}
	if exists(t, srv, "registry/solo/manifests") || exists(t, srv, "registry/solo/blobs") {
		t.Fatal("solo's manifests/blobs survived")
	}
	if !exists(t, srv, "registry/solo/unrelated") {
		t.Fatal("deleting a one-word repository removed more than its own folders")
	}
}

func TestDeleteArtifactValidatesInput(t *testing.T) {
	h, _ := newDeleteEnv(t)
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, target := range []string{
		"/api/repositories/%252e%252e/artifacts/" + digest,
		"/api/repositories/grp%2Fapp/artifacts/latest",
		"/api/repositories/grp%2Fapp/artifacts/" + digest + "%2F..",
	} {
		rec := httptest.NewRecorder()
		h.DeleteArtifactHandler(rec, httptest.NewRequest(http.MethodDelete, target, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE %s: %d, want 400", target, rec.Code)
		}
	}
}
