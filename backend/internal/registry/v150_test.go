package registry

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/auth"
	"refity/backend/internal/database"
)

func newToken(t *testing.T, d *database.Database, name string, push bool, repos ...string) string {
	t.Helper()
	secret := NewTokenSecret()
	if _, err := d.CreateAccessToken(database.AccessToken{Name: name, CanPush: push, Repositories: repos}, secret); err != nil {
		t.Fatal(err)
	}
	return secret
}

func TestAccessTokenRights(t *testing.T) {
	e, d := newAuthEnv(t)
	t.Cleanup(func() { Shutdown(); db = nil })
	push := newToken(t, d, "jenkins", true, "ochi/*")
	pull := newToken(t, d, "server", false, "ochi/app")
	all := newToken(t, d, "everything", false, "*")
	m := testManifest("x")
	put := "/v2/ochi/app/manifests/v1"
	for _, c := range []struct {
		who, secret, method, path string
		body                      []byte
		want                      int
	}{
		{"push", push, "PUT", put, m, 201},
		{"push elsewhere", push, "PUT", "/v2/other/app/manifests/v1", m, 403},
		{"start upload elsewhere", push, "POST", "/v2/other/app/blobs/uploads/", nil, 403},
		{"delete", push, "DELETE", put, nil, 403},
		{"pull own", pull, "GET", put, nil, 200},
		{"push with a pull token", pull, "PUT", put, m, 403},
		{"commit by GET with a pull token", pull, "GET", "/v2/ochi/app/blobs/uploads/1?digest=sha256:x", nil, 403},
		{"tags elsewhere", pull, "GET", "/v2/other/app/tags/list", nil, 403},
		{"neighbour", pull, "GET", "/v2/ochi/app2/manifests/v1", nil, 403},
		{"name read two ways", pull, "GET", "/v2/ochi/manifests/blobs/sha256:" + strings.Repeat("a", 64), nil, 403},
		{"everything", all, "GET", put, nil, 200},
		{"login", pull, "GET", "/v2/", nil, 200},
		{"unknown token", TokenPrefix + "nope", "GET", "/v2/", nil, 401},
	} {
		if got := e.doAs("ignored", c.secret, c.method, c.path, c.body).StatusCode; got != c.want {
			t.Errorf("%s: %d, want %d", c.who, got, c.want)
		}
	}

	// The catalog shows a token only what it may use.
	if _, err := d.CreateRepository("other/app"); err != nil {
		t.Fatal(err)
	}
	catalog := func(secret string) string {
		req, _ := http.NewRequest("GET", e.url+"/v2/_catalog", nil)
		req.SetBasicAuth("x", secret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return string(readAll(t, resp))
	}
	if got := catalog(pull); strings.Contains(got, "other") || !strings.Contains(got, "ochi/app") {
		t.Errorf("catalog of a limited token: %s", got)
	}
	if got := catalog(all); !strings.Contains(got, "other/app") {
		t.Errorf("catalog of a full token: %s", got)
	}

	// The push is in the history under the name of the token, and its use is noted.
	eventually(t, "the push in the history", func() bool {
		l, _ := d.ListActivity(database.ActivityFilter{Limit: 10, Actions: []string{ActionPush}})
		return len(l) == 1 && l[0].Actor == "jenkins" && l[0].ActorKind == auth.ActorToken && l[0].Target == "v1" && l[0].IP != ""
	})
	tokens, _ := d.AccessTokens()
	for _, tok := range tokens {
		if tok.LastUsedAt == nil {
			t.Errorf("use of %s not noted", tok.Name)
		}
		if _, err := d.DeleteAccessToken(tok.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.doAs("x", pull, "GET", "/v2/", nil).StatusCode; got != 401 {
		t.Errorf("revoked token: %d", got)
	}
	past := time.Now().Add(-time.Minute)
	secret := NewTokenSecret()
	if _, err := d.CreateAccessToken(database.AccessToken{Name: "old", Repositories: []string{"*"}, ExpiresAt: &past}, secret); err != nil {
		t.Fatal(err)
	}
	if got := e.doAs("x", secret, "GET", "/v2/", nil).StatusCode; got != 401 {
		t.Errorf("expired token: %d", got)
	}
}

func TestWebhookDelivery(t *testing.T) {
	e, d := newDeleteEnv(t, envOpts{})
	webhookRetries = []time.Duration{time.Millisecond, time.Millisecond}
	type got struct {
		body []byte
		sig  string
	}
	calls := make(chan got, 10)
	var fail atomic.Int32
	fail.Store(2) // the first two attempts
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if fail.Add(-1) >= 0 {
			w.WriteHeader(500)
			return
		}
		calls <- got{b, r.Header.Get("X-Refity-Signature-256")}
	}))
	defer srv.Close()
	id, err := d.SaveWebhook(database.Webhook{Name: "deploy", URL: srv.URL + "/very-secret", Format: "json", Secret: "s3cret",
		Events: []string{"push"}, Repositories: []string{"grp/*"}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	e.pushManifest("other/app", "v1", ociManifestType, testManifest("a"))
	digest := e.pushManifest("grp/app", "v2", ociManifestType, testManifest("b"))
	select {
	case c := <-calls:
		var b WebhookBody
		if err := json.Unmarshal(c.body, &b); err != nil {
			t.Fatal(err)
		}
		if b.Event != "push" || b.Repository != "grp/app" || b.Tag != "v2" || b.Digest != digest || b.Size != 100 {
			t.Errorf("payload %+v", b)
		}
		mac := hmac.New(sha256.New, []byte("s3cret"))
		mac.Write(c.body)
		if c.sig != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Error("wrong signature")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no delivery")
	}
	if len(calls) != 0 {
		t.Error("one push of one matching repository, more than one delivery")
	}

	// A failure is noted without the URL, which can be a credential.
	srv.Close()
	h, _ := d.GetWebhook(id)
	if err := DeliverWebhook(context.Background(), d, h, auth.Actor{}, Event{Action: "test"}, time.Now(), nil); err == nil {
		t.Fatal("delivery to a closed server succeeded")
	}
	if h, _ = d.GetWebhook(id); h.LastError == "" || strings.Contains(h.LastError, "secret") {
		t.Errorf("noted error %q", h.LastError)
	}
	h.URL = "http://169.254.169.254/latest/meta-data"
	if err := DeliverWebhook(context.Background(), d, h, auth.Actor{}, Event{Action: "test"}, time.Now(), nil); err == nil || !strings.Contains(err.Error(), "link-local") {
		t.Errorf("link-local address: %v", err)
	}
	text, _ := webhookPayload("discord", auth.Actor{Name: "@everyone"}, Event{Action: ActionPush, Repository: "a/b", Target: "c"}, time.Now())
	if !strings.Contains(string(text), `"parse":[]`) || !strings.Contains(string(text), "pushed a/b:c") {
		t.Errorf("discord payload %s", text)
	}
}

func onlyTrash(t *testing.T, d *database.Database) database.TrashItem {
	t.Helper()
	items, err := d.ListTrash()
	if err != nil || len(items) != 1 {
		t.Fatalf("trash: %d items, %v", len(items), err)
	}
	return items[0]
}

func restore(t *testing.T, d *database.Database, id int64) RestoreResult {
	t.Helper()
	res, err := RestoreTrash(context.Background(), d, id)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestTrashKeepsLayersUntilPurged(t *testing.T) {
	e, d := newGCEnv(t, envOpts{readCacheBytes: 1 << 20})
	trashOn(t, d)
	e.pushImage(gcRepo, "other")
	im := e.pushImage(gcRepo, "v1")
	e.pushManifest(gcRepo, "stable", ociManifestType, im.manifest)
	e.waitDrained(10 * time.Second)
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, im.digest); err != nil {
		t.Fatal(err)
	}
	e.want(gcRepo, "v1", 404)
	e.want(gcRepo, im.digest, 404)
	e.age(gcRepo)
	if res := collect(t, d, GCOptions{Remove: true, Untagged: true}); res.RemovedBlobs != 0 {
		t.Fatalf("a cleanup removed %d layers of a trashed image", res.RemovedBlobs)
	}
	// One of the tags is in use again by something else.
	e.pushManifest(gcRepo, "stable", ociManifestType, testManifest("new"))
	res := restore(t, d, onlyTrash(t, d).ID)
	if len(res.Skipped) != 1 || res.Skipped[0] != "stable" {
		t.Errorf("skipped %v", res.Skipped)
	}
	e.want(gcRepo, "v1", 200)
	e.want(gcRepo, im.digest, 200)
	if !hasRow(d, gcRepo, "v1") {
		t.Error("restored tag has no row")
	}
	if items, _ := d.ListTrash(); len(items) != 0 {
		t.Error("restored item is still in the trash")
	}

	// Deleted for good, the layers are free to go.
	e.waitDrained(10 * time.Second)
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, im.digest); err != nil {
		t.Fatal(err)
	}
	item := onlyTrash(t, d)
	if err := PurgeTrash(d, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreTrash(context.Background(), d, item.ID); !errors.Is(err, ErrTrashGone) && !errors.Is(err, database.ErrNotFound) {
		t.Errorf("restoring a purged item: %v", err)
	}
	eventually(t, "the purge", func() bool { items, _ := d.ListTrash(); return len(items) == 0 })
	e.age(gcRepo)
	collect(t, d, GCOptions{Remove: true})
	e.wantStored("purged image", im, false)
}

// The platforms of an index are released when it is deleted; the trash has to hold on to them.
func TestTrashKeepsPlatforms(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	trashOn(t, d)
	child := e.pushImage(gcRepo, "")
	index := indexOf(child.digest)
	digest := e.pushManifest(gcRepo, "multi", ociIndexType, index)
	e.waitDrained(10 * time.Second)
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, digest); err != nil {
		t.Fatal(err)
	}
	e.pushImage(gcRepo, "other")
	e.age(gcRepo)
	collect(t, d, GCOptions{Remove: true})
	e.wantStored("platform of a trashed index", child, true)
	restore(t, d, onlyTrash(t, d).ID)
	e.want(gcRepo, "multi", 200)
	e.want(gcRepo, child.digest, 200)
}

func TestTrashTag(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	trashOn(t, d)
	im := e.pushImage(gcRepo, "v1")
	if err := DeleteTag(context.Background(), d, gcRepo, "v1"); err != nil {
		t.Fatal(err)
	}
	item := onlyTrash(t, d)
	e.want(gcRepo, "v1", 404)
	e.want(gcRepo, im.digest, 200)
	e.pushManifest(gcRepo, "v1", ociManifestType, testManifest("newer"))
	if _, err := RestoreTrash(context.Background(), d, item.ID); !errors.Is(err, ErrTagTaken) {
		t.Fatalf("restoring over a newer tag: %v", err)
	}
	if err := SaveTrashSettings(d, TrashSettings{}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteTag(context.Background(), d, gcRepo, "v1"); err != nil {
		t.Fatal(err)
	}
	restore(t, d, onlyTrash(t, d).ID) // still only the first: the trash was off for the second
	if img, err := d.GetImage(gcRepo, "v1"); err != nil || img.Digest != im.digest {
		t.Fatalf("restored tag: %v %v", img, err)
	}
	// Without its layers an image is not brought back half.
	if err := SaveTrashSettings(d, TrashSettings{Days: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteArtifact(context.Background(), d, gcRepo, im.digest); err != nil {
		t.Fatal(err)
	}
	e.waitDrained(10 * time.Second)
	if err := os.Remove(e.srv.File(blobPathOf(gcRepo, im.layer))); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreTrash(context.Background(), d, onlyTrash(t, d).ID); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("restoring without a layer: %v", err)
	}
}

func TestTrashRepository(t *testing.T) {
	e, d := newGCEnv(t, envOpts{readCacheBytes: 1 << 20})
	trashOn(t, d)
	ctx := auth.WithActor(context.Background(), auth.Actor{Name: "boss", Kind: auth.ActorUser})
	im, gone := e.pushImage(gcRepo, "v1"), e.pushImage(gcRepo, "v0")
	e.want(gcRepo, "v1", 200)
	eventually(t, "the pull", func() bool { p, _ := d.GetPulls(gcRepo); return p[im.digest].Count == 1 })
	release := blockSpoolUploads(e)
	e.pushManifest(gcRepo, "slow", ociManifestType, testManifest("slow"))
	if _, err := DeleteRepository(ctx, sftpDriver, d, gcRepo, false); !errors.Is(err, ErrUploadsPending) {
		t.Fatalf("with uploads pending: %v", err)
	}
	release()
	e.waitDrained(20 * time.Second)
	if err := DeleteTag(ctx, d, gcRepo, "slow"); err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteArtifact(ctx, d, gcRepo, gone.digest); err != nil {
		t.Fatal(err)
	}
	before, _ := d.GetImage(gcRepo, "v1")

	trashed, err := DeleteRepository(ctx, sftpDriver, d, gcRepo, false)
	if err != nil || !trashed {
		t.Fatal(trashed, err)
	}
	e.want(gcRepo, "v1", 404)
	item := onlyTrash(t, d) // the tag and the image from before went with it
	if item.DeletedBy != "boss" || item.Kind != database.TrashRepository || len(item.Tags) != 1 {
		t.Errorf("item %+v", item)
	}
	if _, err := os.Stat(e.srv.File("registry/" + trashFolder(item) + "/blobs/" + im.layer)); err != nil {
		t.Error("the folder is not in the trash")
	}

	// The name is taken again: nothing may be mixed.
	e.pushImage(gcRepo, "fresh")
	if _, err := RestoreTrash(ctx, d, item.ID); !errors.Is(err, database.ErrNameTaken) {
		t.Fatalf("restoring over a new repository: %v", err)
	}
	if _, err := DeleteRepository(ctx, sftpDriver, d, gcRepo, true); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the permanent delete", func() bool { l, _ := d.ListTrash(); return len(l) == 1 })

	restore(t, d, item.ID)
	e.want(gcRepo, "v1", 200)
	after, err := d.GetImage(gcRepo, "v1")
	if err != nil || !after.CreatedAt.Equal(before.CreatedAt) || after.Digest != before.Digest {
		t.Errorf("row %+v, want %+v", after, before)
	}
	if p, _ := d.GetPulls(gcRepo); p[im.digest].Count == 0 {
		t.Error("pulls are lost")
	}
	if items, _ := d.ListTrash(); len(items) != 2 {
		t.Errorf("%d items, want the tag and the image deleted before the repository", len(items))
	}
	e.age(gcRepo)
	collect(t, d, GCOptions{Remove: true, Untagged: true})
	e.wantStored("restored repository", im, true)
	e.wantStored("image trashed before", gone, true)
}

// The storage fails while the folder is moved: the repository must still be there, whole.
func TestTrashRepositoryStorageFails(t *testing.T) {
	e, d := newGCEnv(t, envOpts{acquire: 300 * time.Millisecond})
	trashOn(t, d)
	im := e.pushImage(gcRepo, "v1")
	e.waitDrained(10 * time.Second)
	// A file where the folder should go makes the rename fail.
	if err := os.WriteFile(e.srv.File("registry/.trash"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteRepository(context.Background(), sftpDriver, d, gcRepo, false); !errors.Is(err, ErrStorage) {
		t.Fatalf("%v, want ErrStorage", err)
	}
	if items, _ := d.ListTrash(); len(items) != 0 {
		t.Error("a failed delete left a trash item")
	}
	e.want(gcRepo, "v1", 200)
	if !hasRow(d, gcRepo, "v1") {
		t.Error("the row is gone")
	}
	e.wantStored("after a failed delete", im, true)
}

func TestPullsAreCountedAndProtect(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	used, unused := e.pushAged(d, "v1", 40), e.pushAged(d, "v2", 30)
	e.pushAged(d, "v3", 1)
	resp := e.do(http.MethodHead, "/v2/"+gcRepo+"/manifests/v2", nil, nil)
	readAll(t, resp)
	e.want(gcRepo, used.digest, 200)
	e.want(gcRepo, "v1", 200)
	eventually(t, "two pulls", func() bool { p, _ := d.GetPulls(gcRepo); return p[used.digest].Count == 2 })
	if p, _ := d.GetPulls(gcRepo); len(p) != 1 {
		t.Errorf("a HEAD was counted: %v", p)
	}
	e.age(gcRepo)
	setPolicy(t, d, `{"keep_last":1,"keep_pulled_days":7}`)
	policy, err := loadTagPolicy(d)
	if err != nil {
		t.Fatal(err)
	}
	res := collect(t, d, GCOptions{Remove: true, Untagged: true, Policy: policy})
	if res.RemovedTags != 1 {
		t.Errorf("removed %v", res.ExpiredTags)
	}
	e.wantStored("pulled image", used, true)
	e.wantStored("image nobody pulled", unused, false)
}

func TestMoveTag(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	v1, v2 := e.pushImage(gcRepo, "v1"), e.pushImage(gcRepo, "v2")
	ctx := context.Background()
	point := func(source string, want gcImage) {
		t.Helper()
		if _, err := TagImage(ctx, d, gcRepo, source, "prod"); err != nil {
			t.Fatal(err)
		}
		if img, err := d.GetImage(gcRepo, "prod"); err != nil || img.Digest != want.digest {
			t.Fatalf("prod: %v %v", img, err)
		}
		if got := e.getManifest(gcRepo, "prod"); string(got) != string(want.manifest) {
			t.Fatal("prod serves another manifest")
		}
	}
	point("v2", v2)
	point(v1.digest, v1)
	if l, _ := d.ListActivity(database.ActivityFilter{Actions: []string{ActionMoveTag}, Limit: 5}); len(l) != 2 || !strings.Contains(l[0].Detail, shortDigest(v2.digest)) {
		t.Errorf("history %+v", l)
	}
	if _, err := TagImage(ctx, d, gcRepo, "v9", "prod"); !errors.Is(err, ErrManifestNotFound) {
		t.Errorf("unknown source: %v", err)
	}
	setPolicy(t, d, `{"immutable_tags":["prod"]}`)
	if _, err := TagImage(ctx, d, gcRepo, "v2", "prod"); !errors.Is(err, ErrTagImmutable) {
		t.Errorf("immutable tag: %v", err)
	}
}

func TestInspectImage(t *testing.T) {
	e, d := newGCEnv(t, envOpts{readCacheBytes: 1 << 20})
	layer, ld := randomBlob(t, 500)
	conf := []byte(`{"os":"linux","architecture":"arm64","created":"2026-01-02T03:04:05Z","config":{"Env":["A=1"],"Cmd":["run"],
		"ExposedPorts":{"80/tcp":{}},"Labels":{"org.opencontainers.image.revision":"abc"}},
		"history":[{"created_by":"COPY x"},{"created_by":"ENV A=1","empty_layer":true}]}`)
	cd := godigest.FromBytes(conf).String()
	e.pushBlob(gcRepo, layer, ld)
	e.pushBlob(gcRepo, conf, cd)
	m := manifestFor(cd, len(conf), ld, len(layer))
	digest := e.pushManifest(gcRepo, "", ociManifestType, m)
	index := e.pushManifest(gcRepo, "multi", ociIndexType, indexOf(digest))
	e.waitDrained(10 * time.Second)
	info, err := InspectImage(context.Background(), d, gcRepo, "multi")
	if err != nil {
		t.Fatal(err)
	}
	if info.Digest != index || len(info.Tags) != 1 || len(info.Platforms) != 1 {
		t.Fatalf("%+v", info)
	}
	p := info.Platforms[0]
	if p.Architecture != "arm64" || p.Env[0] != "A=1" || p.Ports[0] != "80/tcp" || p.Labels["org.opencontainers.image.revision"] != "abc" || p.Error != "" {
		t.Errorf("%+v", p)
	}
	if len(p.Layers) != 2 || p.Layers[0].Digest != ld || p.Layers[0].CreatedBy != "COPY x" || p.Layers[1].Digest != "" {
		t.Errorf("layers %+v", p.Layers)
	}
	if err := os.Remove(e.srv.File(blobPathOf(gcRepo, cd))); err != nil {
		t.Fatal(err)
	}
	blobCache().Delete(blobPathOf(gcRepo, cd))
	if info, err = InspectImage(context.Background(), d, gcRepo, digest); err != nil || info.Platforms[0].Error == "" || len(info.Platforms[0].Layers) != 1 {
		t.Errorf("without a config: %+v %v", info, err)
	}
}

func TestBackupRotationAndRetry(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	next := time.Now().Add(time.Hour)
	if err := SaveBackupSettings(d, BackupSettings{Enabled: true, Keep: 2, NextRunAt: &next}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 4 {
		if _, err := makeBackup(ctx, d, day.AddDate(0, 0, i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(e.srv.File(BackupDir+"/mine.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := StoredBackups(ctx)
	if err != nil || len(files) != 2 || files[0].Name != "refity-20260104-000000.db.gz" {
		t.Fatalf("%v %v", files, err)
	}
	if _, err := StoredBackup(ctx, "../grp/app/manifests/v1"); err == nil {
		t.Error("opened a file that is no backup")
	}

	// Due: it runs once, and the next one is a day later.
	if err := checkBackup(d, next.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the scheduled backup", func() bool { st, _ := LoadBackupStatus(d); return st.Name != "" && !BackupRunning() })
	s, _ := loadBackupSettings(d)
	if !s.NextRunAt.Equal(next.Add(24 * time.Hour)) {
		t.Errorf("next run %v", s.NextRunAt)
	}
}

// After an older database was restored, ids are given out again while the folders of the lost items are
// still in the trash.
func TestTrashFolderOfLostItem(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	trashOn(t, d)
	im := e.pushImage(gcRepo, "v1")
	e.waitDrained(10 * time.Second)
	lost := database.TrashItem{ID: 1, DeletedAt: time.Now().Add(-time.Hour)}
	if err := os.MkdirAll(e.srv.File("registry/"+trashFolder(lost)+"/blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteRepository(context.Background(), sftpDriver, d, gcRepo, false); err != nil {
		t.Fatal(err)
	}
	restore(t, d, onlyTrash(t, d).ID)
	e.want(gcRepo, "v1", 200)
	e.wantStored("restored", im, true)
}
