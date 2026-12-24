package registry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/database"
)

func newDeleteEnv(t *testing.T, o envOpts) (*testEnv, *database.Database) {
	t.Helper()
	e := newEnv(t, o)
	d, err := database.NewDatabase(filepath.Join(t.TempDir(), "refity.db"))
	if err != nil {
		t.Fatal(err)
	}
	db = d
	t.Cleanup(func() { Shutdown(); db = nil; d.Close() })
	return e, d
}

// seed gives each manifest its own content, so different seeds never share a digest.
func testManifest(seed string) []byte {
	return manifestFor(godigest.FromString(seed+"-cfg").String(), 10, godigest.FromString(seed+"-layer").String(), 100)
}

const ociManifestType = "application/vnd.oci.image.manifest.v1+json"
const ociIndexType = "application/vnd.oci.image.index.v1+json"

// push stores a manifest the way docker does (by digest, then by tag) and waits for the database row.
func (e *testEnv) pushManifest(repo, tag, contentType string, m []byte) string {
	e.t.Helper()
	digest := godigest.FromBytes(m).String()
	for _, ref := range []string{digest, tag} {
		if ref == "" {
			continue
		}
		resp := e.do(http.MethodPut, "/v2/"+repo+"/manifests/"+ref, m, map[string]string{"Content-Type": contentType})
		b := readAll(e.t, resp)
		if resp.StatusCode != http.StatusCreated {
			e.t.Fatalf("push %s:%s: %d %s", repo, ref, resp.StatusCode, b)
		}
	}
	if tag != "" {
		eventually(e.t, "database row of "+tag, func() bool {
			img, err := db.GetImage(repo, tag)
			return err == nil && img.Digest == digest
		})
	}
	return digest
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (e *testEnv) manifestStatus(repo, ref string) int {
	e.t.Helper()
	resp := e.do(http.MethodGet, "/v2/"+repo+"/manifests/"+ref, nil, nil)
	readAll(e.t, resp)
	return resp.StatusCode
}

func (e *testEnv) del(repo, ref string) int {
	e.t.Helper()
	resp := e.do(http.MethodDelete, "/v2/"+repo+"/manifests/"+ref, nil, nil)
	readAll(e.t, resp)
	return resp.StatusCode
}

func (e *testEnv) want(repo, ref string, status int) {
	e.t.Helper()
	if got := e.manifestStatus(repo, ref); got != status {
		e.t.Fatalf("GET %s %s: %d, want %d", repo, ref, got, status)
	}
}

func hasRow(d *database.Database, repo, tag string) bool {
	_, err := d.GetImage(repo, tag)
	return err == nil
}

// The bug this replaces: deleting a tag removed only the database row, and the tag stayed pullable.
func TestDeleteTagRemovesTagButKeepsImage(t *testing.T) {
	e, d := newDeleteEnv(t, envOpts{readCacheBytes: 1 << 20})
	m := testManifest("a")
	digest := e.pushManifest("grp/app", "v1", ociManifestType, m)
	e.pushManifest("grp/app", "v2", ociManifestType, m)
	e.waitDrained(10 * time.Second)

	if got := e.del("grp/app", "v1"); got != http.StatusAccepted {
		t.Fatalf("delete: %d", got)
	}
	if _, err := os.Stat(e.srv.File("registry/grp/app/manifests/v1")); !os.IsNotExist(err) {
		t.Fatalf("tag file still in storage: %v", err)
	}
	if hasRow(d, "grp/app", "v1") {
		t.Fatal("database row survived")
	}
	e.want("grp/app", "v1", http.StatusNotFound)
	e.want("grp/app", "v2", http.StatusOK)
	e.want("grp/app", digest, http.StatusOK)
	if got := e.del("grp/app", "v1"); got != http.StatusNotFound {
		t.Fatalf("second delete: %d, want 404", got)
	}
}

func TestDeleteArtifactRemovesAllItsTags(t *testing.T) {
	e, d := newDeleteEnv(t, envOpts{readCacheBytes: 1 << 20})
	m := testManifest("a")
	digest := e.pushManifest("grp/app", "v1", ociManifestType, m)
	e.pushManifest("grp/app", "latest", ociManifestType, m)
	other := e.pushManifest("grp/app", "v2", ociManifestType, testManifest("b"))
	e.waitDrained(10 * time.Second)
	// A tag older versions "deleted": in storage, not in the database. It must go as well.
	if err := d.DeleteImage("grp/app", "latest"); err != nil {
		t.Fatal(err)
	}
	e.want("grp/app", digest, http.StatusOK) // in the read cache now

	tags, err := DeleteArtifact(context.Background(), d, "grp/app", digest)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tags, []string{"latest", "v1"}) {
		t.Fatalf("deleted tags %v", tags)
	}
	for _, ref := range []string{"v1", "latest", digest} {
		e.want("grp/app", ref, http.StatusNotFound)
	}
	e.want("grp/app", "v2", http.StatusOK)
	e.want("grp/app", other, http.StatusOK)
	if hasRow(d, "grp/app", "v1") || !hasRow(d, "grp/app", "v2") {
		t.Fatal("wrong database rows after delete")
	}
	if _, err := DeleteArtifact(context.Background(), d, "grp/app", digest); !errors.Is(err, ErrManifestNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

// A Docker v2 manifest is stored under one digest and served under another; deleting either removes both.
func TestDeleteArtifactByServedDigest(t *testing.T) {
	e, _ := newDeleteEnv(t, envOpts{})
	m := []byte(strings.ReplaceAll(string(testManifest("a")), ociManifestType, "application/vnd.docker.distribution.manifest.v2+json"))
	stored := e.pushManifest("grp/app", "v1", "application/vnd.docker.distribution.manifest.v2+json", m)
	resp := e.do(http.MethodGet, "/v2/grp/app/manifests/v1", nil, nil)
	readAll(t, resp)
	served := resp.Header.Get("Docker-Content-Digest")
	if served == stored {
		t.Fatal("precondition: digests should differ")
	}
	eventually(t, "OCI copy", func() bool { return e.manifestStatus("grp/app", served) == http.StatusOK })
	e.waitDrained(10 * time.Second)
	if got := e.del("grp/app", served); got != http.StatusAccepted {
		t.Fatalf("delete: %d", got)
	}
	for _, ref := range []string{"v1", stored, served} {
		e.want("grp/app", ref, http.StatusNotFound)
	}
}

func TestDeleteArtifactRefusesPartOfTaggedIndex(t *testing.T) {
	e, d := newDeleteEnv(t, envOpts{})
	child := e.pushManifest("grp/app", "", ociManifestType, testManifest("a"))
	index, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": ociIndexType,
		"manifests": []any{map[string]any{"mediaType": ociManifestType, "digest": child, "size": 1}}})
	e.pushManifest("grp/app", "multi", ociIndexType, index)
	if got := e.del("grp/app", child); got != http.StatusConflict {
		t.Fatalf("delete child: %d, want 409", got)
	}
	e.want("grp/app", child, http.StatusOK)
	// Also when only storage knows the index.
	if err := d.DeleteImage("grp/app", "multi"); err != nil {
		t.Fatal(err)
	}
	if got := e.del("grp/app", child); got != http.StatusConflict {
		t.Fatalf("delete child, index not in database: %d, want 409", got)
	}
}

// A tag whose upload is still queued is dropped from the queue and never reaches storage.
func TestDeleteTagStillInSpool(t *testing.T) {
	e, d := newDeleteEnv(t, envOpts{})
	var blocked atomic.Bool
	blocked.Store(true)
	e.srv.FailOpen = func(path string, flags int) error {
		if blocked.Load() && strings.Contains(path, ".uploading-") {
			return errors.New("injected: uploads blocked")
		}
		return nil
	}
	e.pushManifest("grp/app", "v1", ociManifestType, testManifest("a"))
	if got := e.del("grp/app", "v1"); got != http.StatusAccepted {
		t.Fatalf("delete: %d", got)
	}
	blocked.Store(false)
	e.waitDrained(15 * time.Second)
	if _, err := os.Stat(e.srv.File("registry/grp/app/manifests/v1")); !os.IsNotExist(err) {
		t.Fatalf("deleted tag was uploaded afterwards: %v", err)
	}
	e.want("grp/app", "v1", http.StatusNotFound)
	if hasRow(d, "grp/app", "v1") {
		t.Fatal("database row survived")
	}
}

// With storage unreachable the delete fails as a whole: retryable, and the tag still exists everywhere.
func TestDeleteDuringOutageChangesNothing(t *testing.T) {
	e, d := newDeleteEnv(t, envOpts{acquire: 300 * time.Millisecond})
	digest := e.pushManifest("grp/app", "v1", ociManifestType, testManifest("a"))
	e.waitDrained(10 * time.Second)
	e.srv.SetRefuse(true)
	e.srv.DropAll()
	for _, ref := range []string{"v1", digest} {
		if got := e.del("grp/app", ref); got != http.StatusServiceUnavailable {
			t.Fatalf("delete %s during outage: %d, want 503", ref, got)
		}
	}
	if !hasRow(d, "grp/app", "v1") {
		t.Fatal("failed delete removed the database row")
	}
	e.srv.SetRefuse(false)
	eventually(t, "storage to come back", func() bool { return e.manifestStatus("grp/app", "v1") == http.StatusOK })
}

// A digest is looked up in its own repository only. The old fallback took any repository's row and
// answered with whatever this repository had under the same tag name.
func TestDigestLookupStaysInRepository(t *testing.T) {
	e, _ := newDeleteEnv(t, envOpts{})
	e.pushManifest("grp/one", "latest", ociManifestType, testManifest("a"))
	foreign := e.pushManifest("grp/two", "latest", ociManifestType, testManifest("b"))
	e.want("grp/one", foreign, http.StatusNotFound)
	e.want("grp/two", foreign, http.StatusOK)
}

func TestRepushAfterDelete(t *testing.T) {
	e, _ := newDeleteEnv(t, envOpts{readCacheBytes: 1 << 20})
	m := testManifest("a")
	digest := e.pushManifest("grp/app", "v1", ociManifestType, m)
	e.waitDrained(10 * time.Second)
	if got := e.del("grp/app", digest); got != http.StatusAccepted {
		t.Fatalf("delete: %d", got)
	}
	e.pushManifest("grp/app", "v1", ociManifestType, m)
	e.waitDrained(10 * time.Second)
	e.want("grp/app", "v1", http.StatusOK)
	e.want("grp/app", digest, http.StatusOK)
	e.assertRemoteContent(e.srv.File("registry/grp/app/manifests/"+digest), m)
}

func TestSyncTags(t *testing.T) {
	e, d := newDeleteEnv(t, envOpts{})
	digest := e.pushManifest("grp/app", "old", ociManifestType, testManifest("a"))
	e.pushManifest("grp/app", "new", ociManifestType, testManifest("b"))
	e.waitDrained(10 * time.Second)
	if err := d.DeleteImage("grp/app", "old"); err != nil { // what the old tag delete did
		t.Fatal(err)
	}
	pushed := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(e.srv.File("registry/grp/app/manifests/old"), pushed, pushed); err != nil {
		t.Fatal(err)
	}
	if err := d.SaveImage(database.ImageRecord{Name: "grp/app", Tag: "ghost", Digest: digest}); err != nil {
		t.Fatal(err)
	}
	var changes int
	h := SyncTagsHandler(d, func() { changes++ })
	call := func(query string) TagSync {
		t.Helper()
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodPost, "/api/maintenance/sync-tags"+query, nil))
		var out struct{ Repositories []TagSync }
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Repositories) != 1 {
			t.Fatalf("sync%s: %d %s", query, rec.Code, rec.Body)
		}
		return out.Repositories[0]
	}
	dry := call("")
	if !reflect.DeepEqual(dry.StorageOnly, []string{"old"}) || !reflect.DeepEqual(dry.DatabaseOnly, []string{"ghost"}) || dry.Added != 0 {
		t.Fatalf("report: %+v", dry)
	}
	if hasRow(d, "grp/app", "old") || changes != 0 {
		t.Fatal("a report must not change anything")
	}
	if got := call("?repository=grp/app&apply=true"); got.Added != 1 || changes != 1 {
		t.Fatalf("apply: %+v, %d change(s)", got, changes)
	}
	img, err := d.GetImage("grp/app", "old")
	if err != nil || img.Digest != digest || img.Size != 100 || !img.CreatedAt.Equal(pushed) {
		t.Fatalf("restored row: %+v %v", img, err)
	}
	if !hasRow(d, "grp/app", "ghost") {
		t.Fatal("sync must not delete rows")
	}
	if again := call("?apply=true"); again.Added != 0 || len(again.StorageOnly) != 0 {
		t.Fatalf("second apply: %+v", again)
	}
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/api/maintenance/sync-tags?repository=../x", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("traversal: %d", rec.Code)
	}
}

func TestCatalogListsFullNames(t *testing.T) {
	e, d := newDeleteEnv(t, envOpts{})
	for _, r := range []string{"b/two", "a/one", "b/three"} {
		if _, err := d.CreateRepository(r); err != nil {
			t.Fatal(err)
		}
	}
	get := func(query string) (int, string, string) {
		resp := e.do(http.MethodGet, "/v2/_catalog"+query, nil, nil)
		return resp.StatusCode, strings.TrimSpace(string(readAll(t, resp))), resp.Header.Get("Link")
	}
	if code, body, link := get(""); code != 200 || body != `{"repositories":["a/one","b/three","b/two"]}` || link != "" {
		t.Fatalf("%d %s %q", code, body, link)
	}
	if _, body, link := get("?n=2"); body != `{"repositories":["a/one","b/three"]}` || link != `</v2/_catalog?last=b%2Fthree&n=2>; rel="next"` {
		t.Fatalf("first page: %s %q", body, link)
	}
	if _, body, link := get("?n=2&last=b%2Fthree"); body != `{"repositories":["b/two"]}` || link != "" {
		t.Fatalf("last page: %s %q", body, link)
	}
	if code, _, _ := get("?n=x"); code != http.StatusBadRequest {
		t.Fatalf("n=x: %d", code)
	}
}
