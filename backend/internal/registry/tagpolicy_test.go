package registry

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"refity/backend/internal/database"
)

// pushAged pushes an image and dates its row daysAgo back, as if it had been pushed then.
func (e *testEnv) pushAged(d *database.Database, tag string, daysAgo int) gcImage {
	e.t.Helper()
	im := e.pushImage(gcRepo, tag)
	e.date(d, tag, im, daysAgo)
	return im
}

func (e *testEnv) date(d *database.Database, tag string, im gcImage, daysAgo int) {
	e.t.Helper()
	if err := d.SaveImage(database.ImageRecord{Name: gcRepo, Tag: tag, Digest: im.digest, Content: string(im.manifest),
		CreatedAt: time.Now().Add(-time.Duration(daysAgo) * gcDay)}); err != nil {
		e.t.Fatal(err)
	}
}

func setPolicy(t *testing.T, d *database.Database, body string) {
	t.Helper()
	rec := httptest.NewRecorder()
	TagPolicyHandler(d)(rec, httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("policy %s: %d %s", body, rec.Code, rec.Body)
	}
}

func TestRetentionKeepsNewestAndProtected(t *testing.T) {
	e, d := newGCEnv(t, envOpts{readCacheBytes: 1 << 20})
	prod := e.pushAged(d, "prod-1", 50)
	old := e.pushAged(d, "v1", 40)
	e.pushManifest(gcRepo, "v1-alias", ociManifestType, old.manifest)
	e.date(d, "v1-alias", old, 40)
	mid, newest := e.pushAged(d, "v2", 30), e.pushAged(d, "v3", 20)
	// Known to storage only: its age is unknown, so it stays.
	ghost := e.pushAged(d, "ghost", 60)
	if err := d.DeleteImage(gcRepo, "ghost"); err != nil {
		t.Fatal(err)
	}
	e.age(gcRepo)
	policy := TagPolicy{KeepLast: 2, ProtectedTags: []string{"prod-*"}}

	dry := collect(t, d, GCOptions{Policy: policy})
	if dry.ExpiredImages != 1 || !reflect.DeepEqual(dry.ExpiredTags, []string{"v1", "v1-alias"}) || dry.UnusedBlobs != 2 || dry.UnusedBytes != 2100 || dry.RemovedTags != 0 {
		t.Fatalf("preview: %+v", dry)
	}
	e.want(gcRepo, "v1", http.StatusOK)

	res := collect(t, d, GCOptions{Policy: policy, Remove: true})
	if res.RemovedTags != 2 || res.RemovedManifests != 1 || res.RemovedBlobs != 2 || res.RemovedBytes != 2100 {
		t.Fatalf("remove: %+v", res)
	}
	for _, ref := range []string{"v1", "v1-alias", old.digest} {
		e.want(gcRepo, ref, http.StatusNotFound)
	}
	if hasRow(d, gcRepo, "v1") || hasRow(d, gcRepo, "v1-alias") {
		t.Fatal("rows of removed tags are still there")
	}
	e.wantStored("expired image", old, false)
	for name, im := range map[string]gcImage{"prod-1": prod, "v2": mid, "v3": newest, "ghost": ghost} {
		e.wantStored(name, im, true)
		e.want(gcRepo, name, http.StatusOK)
	}
	if again := collect(t, d, GCOptions{Policy: policy, Remove: true}); again.ExpiredImages+again.UnusedBlobs+again.UnusedManifests != 0 {
		t.Fatalf("second run: %+v", again)
	}
}

func TestRetentionLeavesAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		policy TagPolicy
		days   int
	}{
		"rule off":            {TagPolicy{}, 40},
		"excluded repository": {TagPolicy{KeepLast: 1, ExcludedRepositories: []string{"grp/*"}}, 40},
		"immutable tag":       {TagPolicy{KeepLast: 1, ImmutableTags: []string{"old"}}, 40},
		"pushed today":        {TagPolicy{KeepLast: 1}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			e, d := newGCEnv(t, envOpts{})
			im := e.pushAged(d, "old", tc.days)
			e.pushAged(d, "new", 0)
			e.age(gcRepo)
			if tc.days == 0 {
				e.date(d, "old", im, 0)
			}
			if res := collect(t, d, GCOptions{Remove: true, Policy: tc.policy}); res.ExpiredImages != 0 || res.RemovedTags != 0 {
				t.Fatalf("%+v", res)
			}
			e.want(gcRepo, "old", http.StatusOK)
			e.wantStored("old", im, true)
		})
	}
}

// Old images can be platforms of an index that stays, or have a tag that moved on.
func TestRetentionFollowsStorage(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	platform := e.pushAged(d, "v1-amd64", 40)
	index := e.pushManifest(gcRepo, "v1", ociIndexType, indexOf(platform.digest))
	if index == "" {
		t.Fatal("no digest")
	}
	// The database says "moved" is an old image, storage has a newer one: age unknown.
	stale, current := e.pushImage(gcRepo, "moved"), e.pushImage(gcRepo, "moved")
	e.date(d, "moved", stale, 40)
	e.age(gcRepo)
	if res := collect(t, d, GCOptions{Remove: true, Policy: TagPolicy{KeepLast: 1}}); res.ExpiredImages != 0 || res.RemovedTags != 0 {
		t.Fatalf("%+v", res)
	}
	e.want(gcRepo, "v1-amd64", http.StatusOK)
	e.wantStored("platform", platform, true)
	e.wantStored("image the tag points at", current, true)
}

// Somebody pushes an old image again while the cleanup is about to delete it.
func TestRetentionLosesToPush(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	im := e.pushAged(d, "v1", 40)
	e.pushAged(d, "v2", 1)
	e.age(gcRepo)
	plan := TagPolicy{KeepLast: 1}.expired(gcRepo, map[string][]byte{"v1": im.manifest}, nil, time.Now(), func(...string) bool { return false })
	if len(plan) != 0 {
		t.Fatal("an image without a row was planned for deletion")
	}
	e.pushManifest(gcRepo, "release", ociManifestType, im.manifest)
	removed, gone, err := removeExpired(context.Background(), d, gcRepo, &expiredImage{digests: manifestDigests(im.manifest), tags: []string{"v1"}, content: im.manifest})
	if err != nil || gone || len(removed) != 0 {
		t.Fatalf("removed %v gone=%v err=%v", removed, gone, err)
	}
	e.want(gcRepo, "v1", http.StatusOK)
}

func TestRetentionStopsOnStorageError(t *testing.T) {
	e, d := newGCEnv(t, envOpts{acquire: time.Second})
	im := e.pushAged(d, "v1", 40)
	e.pushAged(d, "v2", 1)
	e.age(gcRepo)
	e.srv.FailRead = func(p string) error {
		if strings.HasSuffix(p, "/manifests/v2") {
			return errors.New("injected")
		}
		return nil
	}
	if _, err := collectRepo(context.Background(), d, gcRepo, GCOptions{Remove: true, Policy: TagPolicy{KeepLast: 1}}); err == nil {
		t.Fatal("no error")
	}
	e.srv.FailRead = nil
	e.want(gcRepo, "v1", http.StatusOK)
	e.wantStored("v1", im, true)
}

func TestImmutableTags(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	setPolicy(t, d, `{"immutable_tags":["v*"]}`)
	first, other := testManifest("a"), testManifest("b")
	digest := e.pushManifest(gcRepo, "v1", ociManifestType, first)
	e.pushManifest(gcRepo, "v1", ociManifestType, first) // the same content again is fine
	put := func(tag string, m []byte) int {
		resp := e.do(http.MethodPut, "/v2/"+gcRepo+"/manifests/"+tag, m, map[string]string{"Content-Type": ociManifestType})
		readAll(t, resp)
		return resp.StatusCode
	}
	if got := put("v1", other); got != http.StatusConflict {
		t.Fatalf("overwriting: %d, want 409", got)
	}
	e.waitDrained(10 * time.Second)
	if got := put("v1", other); got != http.StatusConflict {
		t.Fatalf("overwriting once uploaded: %d, want 409", got)
	}
	if err := DeleteTag(context.Background(), d, gcRepo, "v1"); !errors.Is(err, ErrTagImmutable) {
		t.Fatalf("delete tag: %v", err)
	}
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, digest); !errors.Is(err, ErrTagImmutable) {
		t.Fatalf("delete image: %v", err)
	}
	e.want(gcRepo, "v1", http.StatusOK)
	e.pushManifest(gcRepo, "latest", ociManifestType, first)
	e.pushManifest(gcRepo, "latest", ociManifestType, other)

	// Two first pushes at the same time: exactly one wins.
	codes := make(chan int, 2)
	for _, m := range [][]byte{first, other} {
		go func() { codes <- put("v2", m) }()
	}
	if a, b := <-codes, <-codes; a+b != http.StatusCreated+http.StatusConflict {
		t.Fatalf("concurrent first pushes: %d and %d", a, b)
	}
}

func TestTagPolicyHandler(t *testing.T) {
	_, d := newGCEnv(t, envOpts{})
	if p, err := loadTagPolicy(d); err != nil || !reflect.DeepEqual(p, defaultTagPolicy()) {
		t.Fatalf("default %+v %v", p, err)
	}
	setPolicy(t, d, `{"keep_last":10,"protected_tags":[" latest ","","prod-*"]}`)
	want := TagPolicy{KeepLast: 10, ProtectedTags: []string{"latest", "prod-*"}, ExcludedRepositories: []string{}, ImmutableTags: []string{}}
	if p, err := loadTagPolicy(d); err != nil || !reflect.DeepEqual(p, want) {
		t.Fatalf("saved %+v %v", p, err)
	}
	for _, body := range []string{`x`, `{"keep_last":-1}`, `{"immutable_tags":["[a"]}`} {
		rec := httptest.NewRecorder()
		TagPolicyHandler(d)(rec, httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", body, rec.Code)
		}
	}
	// A damaged setting must not read as "nothing is protected".
	if err := d.SetSetting(tagPolicyKey, "{"); err != nil {
		t.Fatal(err)
	}
	if err := StartGC(d, GCOptions{Remove: true}); err == nil {
		t.Fatal("a cleanup started without readable rules")
	}
}

// A current docker pushes every image as an index with a platform manifest and an attestation. Their
// layers go with the image, whether a cleanup or a person deleted it, but not while something shares them.
func TestIndexedImagesFreeTheirLayers(t *testing.T) {
	setup := func(t *testing.T) (e *testEnv, d *database.Database, own, shared, plain gcImage, old string) {
		e, d = newGCEnv(t, envOpts{})
		own, shared = e.pushImage(gcRepo, ""), e.pushImage(gcRepo, "")
		oldIndex, newIndex := indexOf(own.digest, shared.digest), indexOf(shared.digest)
		old = e.pushManifest(gcRepo, "v1", ociIndexType, oldIndex)
		e.pushManifest(gcRepo, "v2", ociIndexType, newIndex)
		e.date(d, "v1", gcImage{manifest: oldIndex, digest: old}, 40)
		// Untagged by hand: stays, as nobody asked to delete the image.
		plain = e.pushImage(gcRepo, "plain")
		if err := DeleteTag(context.Background(), d, gcRepo, "plain"); err != nil {
			t.Fatal(err)
		}
		return
	}
	check := func(t *testing.T, e *testEnv, d *database.Database, own, shared, plain gcImage, o GCOptions) {
		t.Helper()
		if dry := collect(t, d, o); dry.UnusedBlobs != 2 || dry.UnusedBytes != 2100 {
			t.Fatalf("preview: %+v", dry)
		}
		o.Remove = true
		if res := collect(t, d, o); res.RemovedBlobs != 2 {
			t.Fatalf("remove: %+v", res)
		}
		e.wantStored("platform of the old image", own, false)
		e.wantStored("shared platform", shared, true)
		e.wantStored("image untagged by hand", plain, true)
		if left, err := d.GetReleased(gcRepo); err != nil || len(left) != 1 || left[0] != shared.digest {
			t.Fatalf("still released: %v %v", left, err)
		}
	}
	t.Run("retention", func(t *testing.T) {
		e, d, own, shared, plain, _ := setup(t)
		e.age(gcRepo)
		check(t, e, d, own, shared, plain, GCOptions{Policy: TagPolicy{KeepLast: 1}})
	})
	t.Run("deleted by hand", func(t *testing.T) {
		e, d, own, shared, plain, old := setup(t)
		e.waitDrained(10 * time.Second)
		if _, err := DeleteArtifact(context.Background(), d, gcRepo, old); err != nil {
			t.Fatal(err)
		}
		e.age(gcRepo)
		check(t, e, d, own, shared, plain, GCOptions{})
	})
	t.Run("pushed again", func(t *testing.T) {
		e, d, own, _, _, old := setup(t)
		e.waitDrained(10 * time.Second)
		if _, err := DeleteArtifact(context.Background(), d, gcRepo, old); err != nil {
			t.Fatal(err)
		}
		e.pushManifest(gcRepo, "", ociManifestType, own.manifest)
		e.age(gcRepo)
		if res := collect(t, d, GCOptions{Remove: true}); res.RemovedBlobs != 0 {
			t.Fatalf("%+v", res)
		}
		e.wantStored("image pushed on its own again", own, true)
	})
}
