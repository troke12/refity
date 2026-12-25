package registry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/database"
)

const gcRepo = "grp/app"

// newGCEnv starts with no notes from earlier tests and with the trash off: these tests are about what a
// cleanup does once nothing holds on to an image any more. See trashOn.
func newGCEnv(t *testing.T, o envOpts) (*testEnv, *database.Database) {
	t.Helper()
	forgetGCNotes()
	e, d := newDeleteEnv(t, o)
	if err := SaveTrashSettings(d, TrashSettings{}); err != nil {
		t.Fatal(err)
	}
	return e, d
}

func trashOn(t *testing.T, d *database.Database) {
	t.Helper()
	if err := SaveTrashSettings(d, TrashSettings{Days: 7}); err != nil {
		t.Fatal(err)
	}
}

func forgetGCNotes() {
	gcTouched.Range(func(k, _ any) bool { gcTouched.Delete(k); return true })
	gcSwept.Range(func(k, _ any) bool { gcSwept.Delete(k); return true })
}

// age makes everything pushed so far old: files get an old timestamp and the notes are dropped, as they
// would be two days (or a restart) later.
func (e *testEnv) age(repo string) {
	e.t.Helper()
	e.waitDrained(15 * time.Second)
	old := time.Now().Add(-48 * time.Hour)
	for _, sub := range []string{"blobs", "manifests"} {
		dir := e.srv.File("registry/" + repo + "/" + sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			e.t.Fatal(err)
		}
		for _, en := range entries {
			if err := os.Chtimes(dir+"/"+en.Name(), old, old); err != nil {
				e.t.Fatal(err)
			}
		}
	}
	forgetGCNotes()
}

type gcImage struct {
	manifest     []byte
	digest       string
	layer        string
	layerContent []byte
	config       string
}

// pushImage pushes real layers plus the manifest. An empty tag pushes by digest only.
func (e *testEnv) pushImage(repo, tag string) gcImage {
	e.t.Helper()
	layer, ld := randomBlob(e.t, 2000)
	conf, cd := randomBlob(e.t, 100)
	for d, b := range map[string][]byte{ld: layer, cd: conf} {
		if _, code := e.pushBlob(repo, b, d); code != http.StatusCreated {
			e.t.Fatalf("push blob: %d", code)
		}
	}
	m := manifestFor(cd, len(conf), ld, len(layer))
	return gcImage{m, e.pushManifest(repo, tag, ociManifestType, m), ld, layer, cd}
}

func (e *testEnv) stored(kind, name string) bool {
	_, err := os.Stat(e.srv.File("registry/" + gcRepo + "/" + kind + "/" + name))
	return err == nil
}

func (e *testEnv) wantStored(what string, im gcImage, want bool) {
	e.t.Helper()
	if e.stored("blobs", im.layer) != want || e.stored("blobs", im.config) != want {
		e.t.Fatalf("%s: layer stored=%v config stored=%v, want %v", what, e.stored("blobs", im.layer), e.stored("blobs", im.config), want)
	}
}

func collect(t *testing.T, d *database.Database, o GCOptions) GCRepo {
	t.Helper()
	res, err := collectRepo(context.Background(), d, gcRepo, o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestGCReportsThenRemovesOnlyUnusedLayers(t *testing.T) {
	e, d := newGCEnv(t, envOpts{readCacheBytes: 1 << 20})
	kept, gone := e.pushImage(gcRepo, "keep"), e.pushImage(gcRepo, "gone")
	e.waitDrained(10 * time.Second)
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, gone.digest); err != nil {
		t.Fatal(err)
	}
	e.age(gcRepo)

	dry := collect(t, d, GCOptions{})
	if dry.UnusedBlobs != 2 || dry.UnusedBytes != 2100 || dry.RemovedBlobs != 0 || dry.Blobs != 4 {
		t.Fatalf("report: %+v", dry)
	}
	e.wantStored("after a report", gone, true)

	if res := collect(t, d, GCOptions{Remove: true}); res.RemovedBlobs != 2 || res.RemovedBytes != 2100 {
		t.Fatalf("remove: %+v", res)
	}
	e.wantStored("deleted image", gone, false)
	e.wantStored("tagged image", kept, true)
	// Not served from the read cache either: docker would skip the upload of a layer that is gone.
	resp := e.do(http.MethodHead, "/v2/"+gcRepo+"/blobs/"+gone.layer, nil, nil)
	readAll(t, resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("HEAD of a collected layer: %d", resp.StatusCode)
	}
	e.want(gcRepo, "keep", http.StatusOK)
	if again := collect(t, d, GCOptions{Remove: true}); again.UnusedBlobs != 0 {
		t.Fatalf("second run: %+v", again)
	}
}

func TestGCUntaggedImagesOnlyOnRequest(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	tagged, untagged := e.pushImage(gcRepo, "v1"), e.pushImage(gcRepo, "v2")
	e.waitDrained(10 * time.Second)
	if err := DeleteTag(context.Background(), d, gcRepo, "v2"); err != nil {
		t.Fatal(err)
	}
	e.age(gcRepo)
	if res := collect(t, d, GCOptions{Remove: true}); res.UnusedBlobs != 0 || res.UnusedManifests != 0 || res.Untagged != 1 {
		t.Fatalf("without untagged: %+v", res)
	}
	e.wantStored("untagged image", untagged, true)
	if res := collect(t, d, GCOptions{Remove: true, Untagged: true}); res.RemovedBlobs != 2 || res.RemovedManifests != 1 {
		t.Fatalf("with untagged: %+v", res)
	}
	e.wantStored("untagged image", untagged, false)
	e.wantStored("tagged image", tagged, true)
	e.want(gcRepo, untagged.digest, http.StatusNotFound)
}

func indexOf(digests ...string) []byte {
	var ms []any
	for _, v := range digests {
		ms = append(ms, map[string]any{"mediaType": ociManifestType, "digest": v, "size": 1})
	}
	b, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": ociIndexType, "manifests": ms})
	return b
}

// Platform images and signatures have no tag of their own; they live as long as what they belong to.
func TestGCFollowsIndexesAndSubjects(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	shared, only := e.pushImage(gcRepo, ""), e.pushImage(gcRepo, "")
	e.pushManifest(gcRepo, "multi", ociIndexType, indexOf(shared.digest))
	dead := e.pushManifest(gcRepo, "old", ociIndexType, indexOf(shared.digest, only.digest))
	sigLayer, sigDigest := randomBlob(t, 50)
	e.pushBlob(gcRepo, sigLayer, sigDigest)
	sig, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": ociManifestType,
		"layers": []any{map[string]any{"digest": sigDigest, "size": 50, "mediaType": "x"}}, "subject": map[string]any{"digest": shared.digest}})
	sigManifest := e.pushManifest(gcRepo, "", ociManifestType, sig)
	e.waitDrained(10 * time.Second)
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, dead); err != nil {
		t.Fatal(err)
	}
	e.age(gcRepo)
	if res := collect(t, d, GCOptions{Remove: true, Untagged: true}); res.RemovedManifests != 1 || res.RemovedBlobs != 2 {
		t.Fatalf("%+v", res)
	}
	e.wantStored("platform of the deleted index", only, false)
	e.wantStored("platform shared with a tagged index", shared, true)
	if !e.stored("manifests", shared.digest) || !e.stored("manifests", sigManifest) || !e.stored("blobs", sigDigest) {
		t.Fatal("a platform manifest or a signature of a tagged image was collected")
	}
}

func TestGCLeavesRecentObjects(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	e.pushImage(gcRepo, "v1")
	b, digest := randomBlob(t, 500) // a push whose manifest has not arrived
	e.pushBlob(gcRepo, b, digest)
	e.waitDrained(10 * time.Second)
	forgetGCNotes() // only the timestamp protects it now, as after a restart
	if res := collect(t, d, GCOptions{Remove: true, Untagged: true}); res.Recent != 1 || res.RemovedBlobs != 0 {
		t.Fatalf("%+v", res)
	}
	if !e.stored("blobs", digest) {
		t.Fatal("a fresh blob was collected")
	}
}

// Docker asks for an old, unused layer, is told it exists and does not upload it. A collection that runs
// before the manifest arrives must leave the layer.
func TestGCDuringPushThatReusesAnOldLayer(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	e.pushImage(gcRepo, "v1")
	b, digest := randomBlob(t, 500)
	e.pushBlob(gcRepo, b, digest)
	e.age(gcRepo)
	resp := e.do(http.MethodHead, "/v2/"+gcRepo+"/blobs/"+digest, nil, nil)
	readAll(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD: %d", resp.StatusCode)
	}
	if res := collect(t, d, GCOptions{Remove: true}); res.RemovedBlobs != 0 {
		t.Fatalf("%+v", res)
	}
	if !e.stored("blobs", digest) {
		t.Fatal("a layer docker relies on was collected")
	}
}

// If the layer went anyway, the push fails loudly instead of leaving an image with a hole.
func TestManifestWithCollectedLayerIsRefused(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	im := e.pushImage(gcRepo, "v1")
	e.waitDrained(10 * time.Second)
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, im.digest); err != nil {
		t.Fatal(err)
	}
	e.pushImage(gcRepo, "other")
	e.age(gcRepo)
	if res := collect(t, d, GCOptions{Remove: true}); res.RemovedBlobs != 2 {
		t.Fatalf("%+v", res)
	}
	put := func() int {
		resp := e.do(http.MethodPut, "/v2/"+gcRepo+"/manifests/v1", im.manifest, map[string]string{"Content-Type": ociManifestType})
		body := readAll(t, resp)
		if resp.StatusCode == http.StatusBadRequest && !strings.Contains(string(body), "MANIFEST_BLOB_UNKNOWN") {
			t.Fatalf("body %s", body)
		}
		return resp.StatusCode
	}
	if got := put(); got != http.StatusBadRequest {
		t.Fatalf("manifest without its layers: %d, want 400", got)
	}
	e.pushBlob(gcRepo, im.layerContent, im.layer)
	conf := e.srv.File("registry/" + gcRepo + "/blobs/" + im.config)
	if err := os.WriteFile(conf, make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := put(); got != http.StatusCreated {
		t.Fatalf("manifest after uploading the layers again: %d", got)
	}
}

// Anything the mark phase cannot be sure about stops the collection of that repository.
func TestGCRefusesToGuess(t *testing.T) {
	setup := func(t *testing.T) (*testEnv, *database.Database, gcImage, string) {
		e, d := newGCEnv(t, envOpts{acquire: time.Second})
		im := e.pushImage(gcRepo, "v1")
		b, unused := randomBlob(t, 500)
		e.pushBlob(gcRepo, b, unused)
		e.age(gcRepo)
		return e, d, im, unused
	}
	check := func(t *testing.T, e *testEnv, d *database.Database, unused string) {
		t.Helper()
		res, err := collectRepo(context.Background(), d, gcRepo, GCOptions{Remove: true, Untagged: true})
		if err == nil {
			t.Fatalf("collected anyway: %+v", res)
		}
		if !e.stored("blobs", unused) {
			t.Fatal("deleted something despite the error")
		}
	}
	t.Run("damaged manifest", func(t *testing.T) {
		e, d, _, unused := setup(t)
		if err := os.WriteFile(e.srv.File("registry/"+gcRepo+"/manifests/v1"), []byte(`{"layers":[`), 0o644); err != nil {
			t.Fatal(err)
		}
		check(t, e, d, unused)
	})
	t.Run("unreadable manifest", func(t *testing.T) {
		e, d, _, unused := setup(t)
		e.srv.FailRead = func(p string) error {
			if strings.HasSuffix(p, "/manifests/v1") {
				return errors.New("injected")
			}
			return nil
		}
		check(t, e, d, unused)
	})
	t.Run("tags vanished from storage", func(t *testing.T) {
		e, d, im, unused := setup(t)
		for _, n := range []string{"v1", im.digest} {
			if err := os.Remove(e.srv.File("registry/" + gcRepo + "/manifests/" + n)); err != nil {
				t.Fatal(err)
			}
		}
		check(t, e, d, unused)
	})
}

// The database may be behind what a tag really points at; the tag file decides.
func TestGCTrustsStorageOverDatabase(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	older, newer := e.pushImage(gcRepo, "old"), e.pushImage(gcRepo, "latest")
	e.age(gcRepo)
	if err := d.SaveImage(database.ImageRecord{Name: gcRepo, Tag: "latest", Digest: older.digest, Content: string(older.manifest)}); err != nil {
		t.Fatal(err)
	}
	if res := collect(t, d, GCOptions{Remove: true, Untagged: true}); res.RemovedManifests != 0 || res.RemovedBlobs != 0 {
		t.Fatalf("%+v", res)
	}
	e.wantStored("the image latest points at", newer, true)
}

// Manifests still in the upload queue count, also after a restart has cleared the notes.
func TestGCSeesSpooledManifests(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	e.pushImage(gcRepo, "v1")
	layer, ld := randomBlob(t, 500)
	conf, cd := randomBlob(t, 100)
	e.pushBlob(gcRepo, layer, ld)
	e.pushBlob(gcRepo, conf, cd)
	e.age(gcRepo)
	e.srv.FailOpen = func(p string, _ int) error {
		if strings.Contains(p, ".uploading-") {
			return errors.New("injected: uploads blocked")
		}
		return nil
	}
	child := e.pushManifest(gcRepo, "", ociManifestType, manifestFor(cd, 100, ld, 500))
	e.pushManifest(gcRepo, "multi", ociIndexType, indexOf(child))
	forgetGCNotes()
	if res := collect(t, d, GCOptions{Remove: true, Untagged: true}); res.RemovedBlobs != 0 {
		t.Fatalf("%+v", res)
	}
	if !e.stored("blobs", ld) || !e.stored("blobs", cd) {
		t.Fatal("layers of a spooled image were collected")
	}
}

func TestGCHandler(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	if _, err := d.CreateRepository("grp/broken"); err != nil {
		t.Fatal(err)
	}
	// A repository that fails does not stop the others.
	if err := d.SaveImage(database.ImageRecord{Name: "grp/broken", Tag: "x", Digest: godigest.FromString("x").String(), Content: "x"}); err != nil {
		t.Fatal(err)
	}
	e.pushImage(gcRepo, "v1")
	b, unused := randomBlob(t, 500)
	e.pushBlob(gcRepo, b, unused)
	e.age(gcRepo)
	h := GCHandler(d)
	call := func(method, query string) (int, GCStatus) {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(method, "/api/maintenance/gc"+query, nil))
		var st GCStatus
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		return rec.Code, st
	}
	run := func(query string) GCStatus {
		t.Helper()
		if code, _ := call(http.MethodPost, query); code != http.StatusAccepted {
			t.Fatalf("start %s: %d", query, code)
		}
		var st GCStatus
		eventually(t, "the run to finish", func() bool { _, st = call(http.MethodGet, ""); return !st.Running })
		return st
	}
	for query, want := range map[string]int{"?repository=../x": 400, "?repository=grp/none": 404, "?repository=grp": 404} {
		if code, _ := call(http.MethodPost, query); code != want {
			t.Errorf("POST %s: %d, want %d", query, code, want)
		}
	}
	if st := run(""); st.Done != 2 || st.Failed != 1 || st.UnusedBlobs != 1 || st.RemovedBlobs != 0 || st.FinishedAt == nil {
		t.Fatalf("report: %+v", st)
	}
	if !e.stored("blobs", unused) {
		t.Fatal("the default run deleted something")
	}
	if st := run("?remove=true"); st.RemovedBlobs != 1 || st.RemovedBytes != 500 {
		t.Fatalf("remove: %+v", st)
	}
	gcMu.Lock()
	gcStatus.Running = true
	gcMu.Unlock()
	code, _ := call(http.MethodPost, "")
	gcMu.Lock()
	gcStatus.Running = false
	gcMu.Unlock()
	if code != http.StatusConflict {
		t.Fatalf("second run at the same time: %d, want 409", code)
	}
}

// After its last image is deleted a repository consists of nothing but layers to collect.
func TestGCVisitsRepositoriesWithoutTags(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	im := e.pushImage(gcRepo, "v1")
	e.waitDrained(10 * time.Second)
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, im.digest); err != nil {
		t.Fatal(err)
	}
	e.age(gcRepo)
	if err := StartGC(d, GCOptions{Remove: true}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the run to finish", func() bool { return !CurrentGC().Running })
	if st := CurrentGC(); st.RemovedBlobs != 2 || st.Failed != 0 {
		t.Fatalf("%+v", st)
	}
	e.wantStored("deleted image", im, false)
}

// The log names exactly what a run deletes, and a repository that is only checked is never "deleting".
func TestGCLogNamesWhatIsDeleted(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	e.pushImage(gcRepo, "keep")
	gone := e.pushImage(gcRepo, "gone")
	e.pushImage("grp/clean", "v1")
	e.waitDrained(10 * time.Second)
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, gone.digest); err != nil {
		t.Fatal(err)
	}
	e.age(gcRepo)
	want := map[string]bool{gone.layer: true, gone.config: true}
	run := func(remove bool) GCStatus {
		t.Helper()
		if err := StartGC(d, GCOptions{Remove: remove}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the run to finish", func() bool { return !CurrentGC().Running })
		return CurrentGC()
	}
	for _, remove := range []bool{false, true} {
		st, layers, kinds := run(remove), 0, map[string]int{}
		for i, l := range st.Log {
			if l.N != i+1 {
				t.Fatalf("line %d has number %d", i, l.N)
			}
			kinds[l.Repository+" "+l.Kind]++
			if l.Kind == "layer" {
				if !want[l.Name] || l.Repository != gcRepo || l.Bytes == 0 {
					t.Fatalf("remove=%v: unexpected line %+v", remove, l)
				}
				layers++
			}
		}
		if layers != 2 || kinds["grp/clean clean"] != 1 || kinds["grp/clean found"] != 0 || kinds[gcRepo+" found"] != 1 || (kinds[gcRepo+" done"] == 1) != remove {
			t.Fatalf("remove=%v: %v", remove, kinds)
		}
		if st.Deleting || st.Current != "" || st.ObjectsTotal != 0 {
			t.Fatalf("finished, but still busy: %+v", st)
		}
	}

	// The result survives a restart, and a client only gets the lines it does not have.
	before := CurrentGC()
	gcMu.Lock()
	gcStatus = GCStatus{Repositories: []GCRepo{}, Log: []GCLogLine{}}
	gcMu.Unlock()
	rec := httptest.NewRecorder()
	GCHandler(d)(rec, httptest.NewRequest(http.MethodGet, "/api/maintenance/gc?log_after=1", nil))
	var st GCStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.RemovedBlobs != 2 || len(st.Log) != len(before.Log)-1 || st.Log[0].N != 2 {
		t.Fatalf("after a restart: %+v", st)
	}
}
