package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/database"
)

// fakeHub is Docker Hub: token login, manifests by tag and digest, and blobs behind a redirect.
type fakeHub struct {
	*httptest.Server
	mu        sync.Mutex
	manifests map[string][]byte // "library/node/22" or "library/node/sha256:..."
	blobs     map[string][]byte
	gets      atomic.Int64 // manifest GETs, which count against the limit
	blobGets  atomic.Int64
	fail      atomic.Int64 // status for everything
	badBlobs  atomic.Bool
}

func newHub(t *testing.T) *fakeHub {
	h := &fakeHub{manifests: map[string][]byte{}, blobs: map[string][]byte{}}
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token was sent to another host")
		}
		h.blobGets.Add(1)
		h.mu.Lock()
		b := h.blobs[strings.TrimPrefix(r.URL.Path, "/")]
		h.mu.Unlock()
		if h.badBlobs.Load() {
			b = append([]byte("x"), b[1:]...)
		}
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(string(b)))
	}))
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s := h.fail.Load(); s != 0 {
			w.WriteHeader(int(s))
			return
		}
		if r.URL.Path == "/token" {
			if user, pass, ok := r.BasicAuth(); ok && (user != "me" || pass != "right") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprintf(w, `{"token":"t:%s","expires_in":300}`, r.URL.Query().Get("scope"))
			return
		}
		name, rest, manifest := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v2/"), "/manifests/")
		if !manifest {
			name, rest, _ = strings.Cut(name, "/blobs/")
		}
		if r.Header.Get("Authorization") != "Bearer t:repository:"+name+":pull" {
			w.Header().Set("Www-Authenticate", `Bearer realm="`+h.URL+`/token",service="hub"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if !manifest {
			if _, ok := h.blobs[rest]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			http.Redirect(w, r, "http://localhost:"+strings.Split(cdn.URL, ":")[2]+"/"+rest, http.StatusTemporaryRedirect)
			return
		}
		m, ok := h.manifests[name+"/"+rest]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Docker-Content-Digest", godigest.FromBytes(m).String())
		if r.Method == http.MethodGet {
			h.gets.Add(1)
			_, _ = w.Write(m)
		}
	}))
	old, oldEvery, oldDelay := mirrorUpstream, mirrorCheckEvery, mirrorFinishDelay
	mirrorUpstream, mirrorCheckEvery, mirrorFinishDelay = h.URL, 0, 50*time.Millisecond
	t.Cleanup(func() {
		mirrorUpstream, mirrorCheckEvery, mirrorFinishDelay = old, oldEvery, oldDelay
		mirror.Store(nil)
		h.Close()
		cdn.Close()
	})
	mirrorTokens.Range(func(k, _ any) bool { mirrorTokens.Delete(k); return true })
	mirrorNoted.Range(func(k, _ any) bool { mirrorNoted.Delete(k); return true })
	mirrorChecked.Range(func(k, _ any) bool { mirrorChecked.Delete(k); return true })
	return h
}

type hubImage struct {
	index, child        []byte
	indexDigest, digest string
	layerDigest, cfg    string
	layer               []byte
	missingChild        string
}

// publish puts a two-platform image in Docker's older format on the hub.
func (h *fakeHub) publish(t *testing.T, name, tag string) hubImage {
	t.Helper()
	layer, layerDigest := randomBlob(t, 700<<10)
	cfg, cfgDigest := randomBlob(t, 100)
	child := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json",
"config":{"mediaType":"application/vnd.docker.container.image.v1+json","size":100,"digest":%q},
"layers":[{"mediaType":"application/vnd.docker.image.rootfs.diff.tar.gzip","size":%d,"digest":%q}]}`, cfgDigest, len(layer), layerDigest))
	im := hubImage{child: child, digest: godigest.FromBytes(child).String(), layer: layer, layerDigest: layerDigest, cfg: cfgDigest,
		missingChild: godigest.FromString(name + tag + layerDigest).String()}
	im.index = []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.list.v2+json","manifests":[
{"mediaType":"application/vnd.docker.distribution.manifest.v2+json","size":%d,"digest":%q,"platform":{"os":"linux","architecture":"`+runtime.GOARCH+`"}},
{"mediaType":"application/vnd.docker.distribution.manifest.v2+json","size":1,"digest":%q,"platform":{"os":"linux","architecture":"s390x"}}]}`,
		len(child), im.digest, im.missingChild))
	im.indexDigest = godigest.FromBytes(im.index).String()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.manifests[name+"/"+tag], h.manifests[name+"/"+im.indexDigest], h.manifests[name+"/"+im.digest] = im.index, im.index, child
	h.blobs[layerDigest], h.blobs[cfgDigest] = layer, cfg
	return im
}

func newMirrorEnv(t *testing.T) (*testEnv, *database.Database, *fakeHub) {
	t.Helper()
	h := newHub(t)
	e, d := newGCEnv(t, envOpts{readCacheBytes: 1 << 30})
	if err := SaveMirrorSettings(context.Background(), d, MirrorSettings{Enabled: true, Group: "hub", UnusedDays: 30}); err != nil {
		t.Fatal(err)
	}
	return e, d, h
}

func (e *testEnv) fetch(path string, status int) ([]byte, *http.Response) {
	e.t.Helper()
	res := e.do(http.MethodGet, path, nil, nil)
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status {
		e.t.Fatalf("GET %s: %d (want %d) %v %.200s", path, res.StatusCode, status, err, b)
	}
	return b, res
}

func (e *testEnv) dockerPull(repo, tag string, im hubImage) {
	e.t.Helper()
	b, res := e.fetch("/v2/"+repo+"/manifests/"+tag, 200)
	// Byte for byte, in Docker's older format too: docker asks for the children by the hub's digests.
	if string(b) != string(im.index) || res.Header.Get("Docker-Content-Digest") != im.indexDigest ||
		res.Header.Get("Content-Type") != "application/vnd.docker.distribution.manifest.list.v2+json" {
		e.t.Fatalf("index of %s:%s: %v %s", repo, tag, res.Header, b)
	}
	if b, _ := e.fetch("/v2/"+repo+"/manifests/"+im.digest, 200); string(b) != string(im.child) {
		e.t.Fatalf("child: %s", b)
	}
	if b, _ := e.fetch("/v2/"+repo+"/blobs/"+im.layerDigest, 200); string(b) != string(im.layer) {
		e.t.Fatal("wrong layer")
	}
	e.fetch("/v2/"+repo+"/blobs/"+im.cfg, 200)
}

func hubEventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out: " + what)
}

func TestMirrorStoresAndSurvivesOutage(t *testing.T) {
	e, d, h := newMirrorEnv(t)
	im := h.publish(t, "library/node", "22")
	e.dockerPull("hub/node", "22", im)
	hubEventually(t, "the layers are stored", func() bool {
		_, _, ok := openLocalBlob(blobPathOf("hub/node", im.layerDigest))
		return ok
	})
	e.waitDrained(15 * time.Second)
	e.assertRemoteContent(e.remoteBlob("hub/node", im.layerDigest), im.layer)
	hubEventually(t, "the size counts the pulled platform", func() bool {
		img, err := d.GetImage("hub/node", "22")
		return err == nil && img.Size == int64(len(im.layer))
	})

	gets, blobs := h.gets.Load(), h.blobGets.Load()
	h.fail.Store(503)
	e.dockerPull("hub/node", "22", im)
	h.fail.Store(429)
	e.dockerPull("hub/node", "22", im)
	h.fail.Store(0)
	e.dockerPull("hub/node", "22", im)
	if h.gets.Load() != gets || h.blobGets.Load() != blobs {
		t.Errorf("an unchanged image was downloaded again: %d manifests, %d layers", h.gets.Load()-gets, h.blobGets.Load()-blobs)
	}

	info, err := InspectImage(context.Background(), d, "hub/node", "22")
	if err != nil || !info.Mirrored || len(info.Platforms) != 1 || info.NotPulled != 1 {
		t.Errorf("image page: %+v %v", info, err)
	}
}

func TestMirrorFollowsTag(t *testing.T) {
	e, d, h := newMirrorEnv(t)
	old := h.publish(t, "library/node", "22")
	e.dockerPull("hub/node", "22", old)
	now := h.publish(t, "library/node", "22")
	e.dockerPull("hub/node", "22", now)
	hubEventually(t, "the row follows", func() bool {
		img, err := d.GetImage("hub/node", "22")
		return err == nil && img.Digest == now.indexDigest
	})
	e.waitDrained(15 * time.Second)
	time.Sleep(200 * time.Millisecond)
	e.age("hub/node")
	res, err := collectRepo(context.Background(), d, "hub/node", GCOptions{Remove: true, Policy: defaultTagPolicy()})
	if err != nil || res.RemovedManifests != 2 || res.RemovedBlobs != 2 || res.RemovedTags != 0 {
		t.Fatalf("the replaced version goes with the next cleanup: %+v %v", res, err)
	}
	h.fail.Store(503)
	e.dockerPull("hub/node", "22", now)
}

func TestMirrorUnusedImages(t *testing.T) {
	e, d, h := newMirrorEnv(t)
	repo := "hub/node"
	for _, tag := range []string{"used", "unused"} {
		im := h.publish(t, "library/node", tag)
		e.dockerPull(repo, tag, im)
		hubEventually(t, "row", func() bool { _, err := d.GetImage(repo, tag); return err == nil })
		if err := d.SaveImage(database.ImageRecord{Name: repo, Tag: tag, Digest: im.indexDigest, Content: string(im.index), CreatedAt: time.Now().AddDate(0, 0, -40)}); err != nil {
			t.Fatal(err)
		}
		if tag == "unused" {
			if err := d.DeletePulls(repo, []string{im.indexDigest, im.digest}); err != nil {
				t.Fatal(err)
			}
		}
	}
	time.Sleep(200 * time.Millisecond)
	e.age(repo)
	// keep_last would remove one of them whatever its use; it does not apply here.
	res, err := collectRepo(context.Background(), d, repo, GCOptions{Policy: TagPolicy{KeepLast: 1}})
	if err != nil || len(res.ExpiredTags) != 1 || res.ExpiredTags[0] != "unused" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestMirrorNamespacesAndErrors(t *testing.T) {
	e, _, h := newMirrorEnv(t)
	im := h.publish(t, "grafana/grafana", "11")
	ts := httptest.NewServer(mirrorPath(RegistryHandler))
	defer ts.Close()
	direct := e.url
	e.url = ts.URL
	e.dockerPull("hub/grafana/grafana", "11", im)
	node := h.publish(t, "library/node", "22")
	e.dockerPull("hub/library/node", "22", node)
	e.url = direct
	e.dockerPull("hub/grafana__grafana", "11", im)
	e.dockerPull("hub/node", "22", node)

	e.fetch("/v2/hub/node/manifests/none", 404)
	e.fetch("/v2/hub/nothing/manifests/1", 404)
	e.fetch("/v2/hub/Bad-/manifests/1", 400)
	e.fetch("/v2/hub/node/blobs/"+godigest.FromString("no").String(), 404)
	h.fail.Store(429)
	if b, _ := e.fetch("/v2/hub/redis/manifests/7", 429); !strings.Contains(string(b), "pull limit") {
		t.Errorf("%s", b)
	}
	h.fail.Store(500)
	e.fetch("/v2/hub/redis/manifests/7", 503)
	e.fetch("/v2/hub/node/manifests/"+strings.Replace(node.indexDigest, ":", "-", 1), 404)
	h.fail.Store(0)

	for _, c := range [][2]string{{http.MethodPost, "/v2/hub/node/blobs/uploads/"}, {http.MethodPut, "/v2/hub/node/manifests/22"}} {
		res := e.do(c[0], c[1], []byte("{}"), nil)
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s: %d", c[0], c[1], res.StatusCode)
		}
	}
	if _, err := TagImage(context.Background(), db, "hub/node", "22", "x"); !errors.Is(err, ErrMirrorReadOnly) {
		t.Errorf("moving a tag: %v", err)
	}
	// Other groups are not affected.
	e.fetch("/v2/other/node/manifests/22", 404)
}

func TestMirrorDamagedDownloadIsNotStored(t *testing.T) {
	e, _, h := newMirrorEnv(t)
	im := h.publish(t, "library/node", "22")
	h.badBlobs.Store(true)
	e.fetch("/v2/hub/node/blobs/"+im.layerDigest, 200) // docker checks the digest itself
	h.badBlobs.Store(false)
	time.Sleep(100 * time.Millisecond)
	if b, _ := e.fetch("/v2/hub/node/blobs/"+im.layerDigest, 200); string(b) != string(im.layer) {
		t.Fatal("the damaged layer was kept")
	}
	// A part of a layer comes through as asked for.
	res := e.do(http.MethodGet, "/v2/hub/node/blobs/"+im.cfg, nil, map[string]string{"Range": "bytes=10-19"})
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); res.StatusCode != http.StatusPartialContent || len(b) != 10 {
		t.Errorf("range: %d, %d bytes", res.StatusCode, len(b))
	}
}

func TestMirrorSettings(t *testing.T) {
	h := newHub(t)
	_, d := newGCEnv(t, envOpts{})
	ctx := context.Background()
	if err := d.SaveImage(database.ImageRecord{Name: "team/app", Tag: "1", Digest: "sha256:x", Content: "{}"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []MirrorSettings{
		{Enabled: true, Group: "team"}, {Group: "team"}, {Group: "Bad"}, {Group: "a/b"}, {Group: ""}, {Group: "hub", UnusedDays: -1}, {Group: "hub", Username: "me"},
	} {
		var invalid *InvalidError
		if err := SaveMirrorSettings(ctx, d, s); !errors.As(err, &invalid) {
			t.Errorf("%+v: %v", s, err)
		}
	}
	if err := SaveMirrorSettings(ctx, d, MirrorSettings{Enabled: true, Group: "hub", Username: "me", Password: "wrong"}); !errors.Is(err, ErrMirrorLogin) {
		t.Errorf("wrong token: %v", err)
	}
	if err := SaveMirrorSettings(ctx, d, MirrorSettings{Enabled: true, Group: "hub", Username: "me", Password: "right"}); err != nil {
		t.Error(err)
	}
	h.fail.Store(503)
	initMirror(d) // a restart needs no Docker Hub
	if !IsMirrorGroup("hub") || IsMirrorGroup("team") {
		t.Error("settings were not loaded")
	}
	b, _ := json.Marshal(mirror.Load())
	if !strings.Contains(string(b), "right") {
		t.Error("the token was not kept")
	}
}

func TestHubLoginOnlyAtDocker(t *testing.T) {
	if _, err := hubLogin(context.Background(), `Bearer realm="https://evil.example/token",service="x"`, "", MirrorSettings{Username: "a", Password: "b"}); err == nil {
		t.Fatal("the account was sent to another host")
	}
}

// A client that has the layers already asks for the tag only. The copy is completed all the same.
func TestMirrorCompletesImage(t *testing.T) {
	e, d, h := newMirrorEnv(t)
	im := h.publish(t, "library/node", "22")
	e.do(http.MethodHead, "/v2/hub/node/manifests/22", nil, nil).Body.Close()
	e.fetch("/v2/hub/node/manifests/"+im.indexDigest, 200)
	hubEventually(t, "one pull", func() bool {
		p, err := d.GetPulls("hub/node")
		return err == nil && p[im.indexDigest].Count == 1
	})
	hubEventually(t, "size", func() bool {
		img, err := d.GetImage("hub/node", "22")
		return err == nil && img.Size == int64(len(im.layer))
	})
	for _, digest := range []string{im.layerDigest, im.cfg} {
		hubEventually(t, "blob", func() bool {
			ok, _ := objectExistsErr(context.Background(), blobPathOf("hub/node", digest))
			return ok
		})
	}
	h.fail.Store(503)
	e.dockerPull("hub/node", "22", im)

	// The row comes back when only the files are left.
	if err := d.DeleteImage("hub/node", "22"); err != nil {
		t.Fatal(err)
	}
	e.fetch("/v2/hub/node/manifests/22", 200)
	hubEventually(t, "row", func() bool { _, err := d.GetImage("hub/node", "22"); return err == nil })
}
