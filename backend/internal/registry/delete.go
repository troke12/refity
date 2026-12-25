package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp"
)

// Deleting works on two levels, the way Harbor does it:
//
//	tag:      only the name goes. The image stays and can still be pulled by digest.
//	artifact: the image goes, together with every tag that points at it.
//
// Neither frees space: layers are shared between images, so only a garbage collection that has looked at
// every manifest of the repository can tell which ones are unused.

var (
	// ErrManifestNotFound: neither storage nor the database knows the tag or digest.
	ErrManifestNotFound = errors.New("manifest not found")
	// ErrManifestInUse: the manifest is one platform of a multi-arch image that is still tagged.
	ErrManifestInUse = errors.New("manifest is part of a tagged multi-arch image")
)

// deleteTimeout bounds one delete. It runs detached from the request, so a client that hangs up cannot
// leave an artifact half deleted.
const deleteTimeout = 90 * time.Second

// repoDeletes counts deletions per repository. Work that reads a manifest and stores something derived
// from it later (cache fills, OCI copies, database rows) compares the counter to notice an overlap.
var repoDeletes sync.Map // repository -> *atomic.Int64

func deleteCounter(repo string) *atomic.Int64 {
	c, _ := repoDeletes.LoadOrStore(repo, new(atomic.Int64))
	return c.(*atomic.Int64)
}

func deleteCount(repo string) int64 { return deleteCounter(repo).Load() }

func manifestPathOf(repo, ref string) string { return "registry/" + repo + "/manifests/" + ref }

type descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

type manifestDoc struct {
	Layers    []descriptor `json:"layers"`
	Manifests []descriptor `json:"manifests"`
}

func parseManifest(data []byte) (manifestDoc, error) {
	var m manifestDoc
	err := json.Unmarshal(data, &m)
	return m, err
}

// childManifests returns the digests of the manifests an index consists of.
func childManifests(data []byte) []string {
	m, err := parseManifest(data)
	if err != nil {
		return nil
	}
	var out []string
	for _, c := range m.Manifests {
		if validDigest.MatchString(c.Digest) {
			out = append(out, c.Digest)
		}
	}
	return out
}

// manifestDigests returns the digests a stored manifest is known by: its own, and the one clients see
// after the Docker-to-OCI rewrite on read.
func manifestDigests(data []byte) [2]string {
	return [2]string{godigest.FromBytes(data).String(), godigest.FromBytes(rewriteManifestToOCI(data)).String()}
}

func manifestHasDigest(data []byte, digest string) bool {
	d := manifestDigests(data)
	return d[0] == digest || d[1] == digest
}

// removeManifestFile deletes the manifest at remotePath from storage, upload spool and read cache.
//
// match, if set, sees the current bytes first and may veto. commit, if set, runs once the file is gone
// and no newer push of the path is waiting. Everything happens under the path lock the uploaders use, so
// an upload cannot land in between. The remote goes first: when it is unreachable nothing has changed,
// and an acknowledged push still in the spool is not lost to a delete that failed.
func removeManifestFile(ctx context.Context, remotePath string, match func([]byte) bool, commit func() error) (removed bool, err error) {
	l := pathLock(remotePath)
	l.Lock()
	defer l.Unlock()
	sp := blobSpool()
	var jobID string
	if sp != nil {
		if job, ok := sp.Lookup(remotePath); ok {
			jobID = job.ID
		}
	}
	if match != nil {
		data, err := readManifest(ctx, remotePath)
		if isNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !match(data) {
			return false, nil
		}
	}
	// Counted before the delete, so nothing derived from the old bytes is stored from here on, and again
	// after it, so a reader that still fetched them in between drops what it cached.
	deletes := deleteCounter(repoOf(remotePath))
	deletes.Add(1)
	err = sftpDriver.Delete(ctx, remotePath)
	if err != nil && !isNotFound(err) {
		return false, err
	}
	removed = err == nil
	deletes.Add(1)
	if jobID != "" {
		sp.ForgetID(remotePath, jobID)
		removed = true
	}
	if rc := blobCache(); rc != nil {
		if _, ok := rc.Has(remotePath); ok {
			rc.Delete(remotePath)
			removed = true
		}
	}
	if commit != nil {
		if sp != nil {
			if _, newer := sp.Lookup(remotePath); newer {
				return removed, nil
			}
		}
		return removed, commit()
	}
	return removed, nil
}

func deleteContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), deleteTimeout)
}

// DeleteTag removes one tag from storage and from the database. The image it pointed at stays.
func DeleteTag(ctx context.Context, d *database.Database, repo, tag string) error {
	if !ValidateRepoName(repo) || !ValidateTag(tag) {
		return ErrManifestNotFound
	}
	if sftpDriver == nil {
		return errors.New("registry storage is not initialised")
	}
	if err := checkDeletable(d, tag); err != nil {
		return err
	}
	ctx, cancel := deleteContext(ctx)
	defer cancel()
	known := false
	if d != nil {
		if _, err := d.GetImage(repo, tag); err == nil {
			known = true
		}
	}
	item, err := newTrashItem(ctx, d, database.TrashTag, repo)
	if err != nil {
		return err
	}
	forget := func() error { return forgetTag(d, repo, tag) }
	removed := false
	if item != nil {
		// Into the trash first, with the bytes seen under the lock: that is what the tag is when it goes.
		var trashErr error
		removed, err = removeManifestFile(ctx, manifestPathOf(repo, tag), func(data []byte) bool {
			item.Tags, item.Digest, item.Content = []string{tag}, manifestDigests(data)[0], string(data)
			if img, err := d.GetImage(repo, tag); err == nil {
				item.Size = img.Size
			}
			item.ID, trashErr = d.AddTrash(*item)
			return trashErr == nil
		}, forget)
		if trashErr != nil {
			return trashErr
		}
		if err != nil && item.ID != 0 {
			return errors.Join(err, d.DeleteTrash(item.ID))
		}
	}
	if err == nil && !removed { // no trash, or only the database still has the tag
		removed, err = removeManifestFile(ctx, manifestPathOf(repo, tag), nil, forget)
	}
	if err != nil {
		return err
	}
	if !removed && !known {
		return ErrManifestNotFound
	}
	log.Printf("[DELETE] Tag %s:%s removed", repo, tag)
	Record(ctx, d, Event{Action: ActionDeleteTag, Repository: repo, Target: tag})
	return nil
}

func forgetTag(d *database.Database, repo, tag string) error {
	if d == nil {
		return nil
	}
	return d.DeleteImage(repo, tag)
}

// DeleteArtifact removes the image with this digest and every tag of the repository that points at it.
// It returns the removed tags. The digest files go last, so a delete that failed half way can be repeated.
//
// The platform manifests of a multi-arch image are released to the garbage collection: whether another
// (possibly untagged) image shares them takes a look at every manifest in the repository. Images built
// with a current Docker are of this kind too, because they carry a build attestation.
func DeleteArtifact(ctx context.Context, d *database.Database, repo, digest string) (deleted []string, err error) {
	if !ValidateRepoName(repo) || !validDigest.MatchString(digest) {
		return nil, ErrManifestNotFound
	}
	if sftpDriver == nil {
		return nil, errors.New("registry storage is not initialised")
	}
	ctx, cancel := deleteContext(ctx)
	defer cancel()

	tags, err := repoTags(ctx, d, repo)
	if err != nil {
		return nil, err
	}
	digests := map[string]bool{digest: true}
	data, err := readManifest(ctx, manifestPathOf(repo, digest))
	if err != nil && !isNotFound(err) {
		return nil, err
	}
	found := err == nil
	if found {
		for _, v := range manifestDigests(data) {
			digests[v] = true
		}
	}
	matches := func(b []byte) bool {
		v := manifestDigests(b)
		return digests[v[0]] || digests[v[1]]
	}
	var targets []string
	for tag, content := range tags {
		if matches(content) {
			targets = append(targets, tag)
			for _, v := range manifestDigests(content) {
				digests[v] = true
			}
		}
	}
	if !found && len(targets) == 0 {
		return nil, ErrManifestNotFound
	}
	if err := checkDeletable(d, targets...); err != nil {
		return nil, err
	}
	for tag, content := range tags {
		m, err := parseManifest(content)
		if err != nil || matches(content) {
			continue
		}
		for _, child := range m.Manifests {
			if digests[child.Digest] {
				return nil, fmt.Errorf("%w: %s", ErrManifestInUse, tag)
			}
		}
	}
	sort.Strings(targets)
	if d != nil {
		released := childManifests(data)
		for _, tag := range targets {
			released = append(released, childManifests(tags[tag])...)
		}
		if err := d.MarkReleased(repo, released); err != nil {
			return nil, err
		}
	}
	item, err := newTrashItem(ctx, d, database.TrashImage, repo)
	if err != nil {
		return nil, err
	}
	deleted = []string{}
	if item != nil {
		content := data
		if !found {
			content = tags[targets[0]]
		}
		item.Tags, item.Digest, item.Content = targets, digest, string(content)
		if rec, err := imageRecord(ctx, repo, "", content); err == nil {
			item.Size = rec.Size
		}
		if item.ID, err = d.AddTrash(*item); err != nil {
			return nil, err
		}
		defer func() {
			// Only the tags that really went; a delete that failed before any did is none.
			if err != nil && len(deleted) == 0 {
				err = errors.Join(err, d.DeleteTrash(item.ID))
			} else if len(deleted) != len(targets) {
				err = errors.Join(err, d.SetTrashTags(item.ID, deleted))
			}
		}()
	}
	for _, tag := range targets {
		// The tag may have been pushed again since it was listed, so its bytes are checked once more.
		ok, err := removeManifestFile(ctx, manifestPathOf(repo, tag), matches, func() error { return forgetTag(d, repo, tag) })
		if err != nil {
			return deleted, err
		}
		if ok {
			deleted = append(deleted, tag)
		}
	}
	for v := range digests {
		if _, err := removeManifestFile(ctx, manifestPathOf(repo, v), nil, nil); err != nil {
			return deleted, err
		}
	}
	log.Printf("[DELETE] Artifact %s@%s removed with %d tag(s) %v", repo, digest, len(deleted), deleted)
	detail := ""
	if len(deleted) > 0 {
		detail = "with " + strings.Join(deleted, ", ")
	}
	Record(ctx, d, Event{Action: ActionDeleteImage, Repository: repo, Target: digest, Digest: digest, Detail: detail})
	return deleted, nil
}

// storedTags lists the tags of repo that exist in storage or are waiting to be uploaded.
func storedTags(ctx context.Context, repo string) ([]string, error) {
	dir := "registry/" + repo + "/manifests"
	// The spool first: a tag whose upload finishes in between is then seen twice, not missed twice.
	var names []string
	if sp := blobSpool(); sp != nil {
		for _, job := range sp.Pending(dir + "/") {
			names = append(names, remoteBase(job.Remote))
		}
	}
	remote, err := sftpDriver.List(ctx, dir)
	if err != nil && !isNotFound(err) {
		return nil, err
	}
	names = append(names, remote...)
	var tags []string
	seen := map[string]bool{}
	for _, n := range names {
		if ValidateTag(n) && !strings.Contains(n, ".uploading-") && !seen[n] {
			seen[n] = true
			tags = append(tags, n)
		}
	}
	return tags, nil
}

// repoTags returns every stored tag of repo with its manifest. Manifests the database has are taken from
// there (after checking that they hash to the recorded digest), because one round trip per tag adds up to
// minutes for a repository with hundreds of them; only the rest is read from storage.
func repoTags(ctx context.Context, d *database.Database, repo string) (map[string][]byte, error) {
	stored, err := storedTags(ctx, repo)
	if err != nil {
		return nil, err
	}
	digestOf := map[string]string{}
	contents := map[string]string{}
	if d != nil {
		images, err := d.GetImagesByRepository(repo)
		if err != nil {
			return nil, err
		}
		for _, img := range images {
			digestOf[img.Tag] = img.Digest
		}
		if contents, err = d.GetManifestContents(repo); err != nil {
			return nil, err
		}
	}
	out := map[string][]byte{}
	var missing []string
	for _, tag := range stored {
		if c, ok := contents[digestOf[tag]]; ok && godigest.FromString(c).String() == digestOf[tag] {
			out[tag] = []byte(c)
		} else {
			missing = append(missing, tag)
		}
	}
	var mu sync.Mutex
	err = forEach(ctx, missing, func(tag string) error {
		data, err := readManifest(ctx, manifestPathOf(repo, tag))
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		mu.Lock()
		out[tag] = data
		mu.Unlock()
		return nil
	})
	return out, err
}

type parallelKey struct{}

// manySmallCalls prepares ctx for a job of many small storage calls: they share one connection and forEach
// runs more of them at once. release must be called when the job is done.
func manySmallCalls(ctx context.Context) (context.Context, func()) {
	return smallCallsOn(ctx, sftpDriver)
}

// smallCallsOn is manySmallCalls for any storage. The context must only be used with that one.
func smallCallsOn(ctx context.Context, drv sftp.StorageDriver) (context.Context, func()) {
	p, ok := drv.(interface {
		Pipeline(context.Context) (context.Context, int, func())
	})
	if !ok {
		return ctx, func() {}
	}
	ctx, depth, release := p.Pipeline(ctx)
	return context.WithValue(ctx, parallelKey{}, depth), release
}

// forEach runs fn for every item: two at a time so pulls and pushes keep connections, or as many as
// manySmallCalls allows. It stops handing out items after the first error and returns that once the calls
// under way have ended.
func forEach[T any](ctx context.Context, items []T, fn func(item T) error) error {
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first error
		next  int
	)
	workers, ok := ctx.Value(parallelKey{}).(int)
	if !ok {
		workers = 2
	}
	for range min(workers, len(items)) {
		wg.Go(func() {
			for {
				mu.Lock()
				if first != nil || next >= len(items) {
					mu.Unlock()
					return
				}
				item := items[next]
				next++
				mu.Unlock()
				if err := fn(item); err != nil {
					mu.Lock()
					if first == nil {
						first = err
					}
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	return first
}

// TagSync is what SyncTags found (and, with apply, repaired) in one repository.
type TagSync struct {
	Repository string `json:"repository"`
	// StorageOnly tags can be pulled but are not in the database, so the web UI does not show them.
	StorageOnly []string `json:"storage_only"`
	// DatabaseOnly tags are shown by the web UI but have no manifest in storage. They are only reported.
	DatabaseOnly []string `json:"database_only"`
	Added        int      `json:"added"`
}

// SyncTags compares the tags in storage with those in the database. With apply it adds the missing rows;
// it never deletes anything.
func SyncTags(ctx context.Context, d *database.Database, repo string, apply bool) (*TagSync, error) {
	if sftpDriver == nil {
		return nil, errors.New("registry storage is not initialised")
	}
	ctx, release := manySmallCalls(ctx)
	defer release()
	// The database is read first: a tag pushed in between then shows up as storage-only, which is
	// re-checked before a row is added, and not as a false database-only.
	images, err := d.GetImagesByRepository(repo)
	if err != nil {
		return nil, err
	}
	stored, err := storedTags(ctx, repo)
	if err != nil {
		return nil, err
	}
	inDB, inStorage := map[string]bool{}, map[string]bool{}
	for _, img := range images {
		inDB[img.Tag] = true
	}
	res := &TagSync{Repository: repo, StorageOnly: []string{}, DatabaseOnly: []string{}}
	for _, tag := range stored {
		inStorage[tag] = true
		if !inDB[tag] {
			res.StorageOnly = append(res.StorageOnly, tag)
		}
	}
	for _, img := range images {
		if ValidateTag(img.Tag) && !inStorage[img.Tag] {
			res.DatabaseOnly = append(res.DatabaseOnly, img.Tag)
		}
	}
	sort.Strings(res.StorageOnly)
	sort.Strings(res.DatabaseOnly)
	if !apply {
		return res, nil
	}
	var added atomic.Int64
	err = forEach(ctx, res.StorageOnly, func(tag string) error {
		ok, err := adoptTag(ctx, d, repo, tag)
		if ok {
			added.Add(1)
		}
		return err
	})
	res.Added = int(added.Load())
	return res, err
}

// adoptTag adds the database row of a stored tag, under the lock a delete of that tag takes.
func adoptTag(ctx context.Context, d *database.Database, repo, tag string) (bool, error) {
	p := manifestPathOf(repo, tag)
	l := pathLock(p)
	l.Lock()
	defer l.Unlock()
	data, err := readManifest(ctx, p)
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rec, err := imageRecord(ctx, repo, tag, data)
	if err != nil {
		log.Printf("[SYNC] %s:%s is not a readable manifest, skipped: %v", repo, tag, err)
		return false, nil
	}
	if fi, err := sftpDriver.Stat(ctx, p); err == nil {
		if st, ok := fi.(os.FileInfo); ok {
			rec.CreatedAt = st.ModTime()
		}
	}
	return d.AddImageIfMissing(rec)
}

// WriteDeleteError answers a failed delete in the registry's error format.
func WriteDeleteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrManifestNotFound):
		registryError(w, "MANIFEST_UNKNOWN", "manifest not found", http.StatusNotFound)
	case errors.Is(err, ErrManifestInUse), errors.Is(err, ErrTagImmutable):
		registryError(w, "DENIED", err.Error(), http.StatusConflict)
	default:
		log.Printf("[DELETE] failed: %v", err)
		registryError(w, "UNAVAILABLE", "delete did not complete, try again", http.StatusServiceUnavailable)
	}
}

// deleteManifest is DELETE /v2/<name>/manifests/<ref>: a tag is untagged, a digest removes the image.
func deleteManifest(w http.ResponseWriter, r *http.Request, name, ref string) {
	var err error
	if validDigest.MatchString(ref) {
		_, err = DeleteArtifact(r.Context(), db, name, ref)
	} else {
		err = DeleteTag(r.Context(), db, name, ref)
	}
	// Also after an error: an artifact delete that failed half way has removed tags.
	if onImageSaved != nil {
		onImageSaved()
	}
	if err != nil {
		WriteDeleteError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// SyncTagsHandler is POST /api/maintenance/sync-tags: it reports where storage and database disagree about
// which tags exist. ?repository=group/repo limits it to one repository; ?apply=true adds the missing rows.
func SyncTagsHandler(d *database.Database, onChange func()) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		repos := []string{r.URL.Query().Get("repository")}
		if repos[0] == "" {
			var err error
			if repos, err = d.GetRepositories(); err != nil {
				log.Printf("[SYNC] listing repositories: %v", err)
				registryError(w, "UNKNOWN", "failed to list repositories", http.StatusInternalServerError)
				return
			}
		} else if !ValidateRepoName(repos[0]) {
			registryError(w, "NAME_INVALID", "invalid repository name", http.StatusBadRequest)
			return
		}
		apply := r.URL.Query().Get("apply") == "true"
		results := []*TagSync{}
		for _, repo := range repos {
			if !ValidateRepoName(repo) {
				continue // legacy names cannot be mapped to a path safely
			}
			res, err := SyncTags(r.Context(), d, repo, apply)
			if res != nil && res.Added > 0 {
				log.Printf("[SYNC] %s: added %d tag(s) missing from the database", repo, res.Added)
				onChange()
			}
			if err != nil {
				log.Printf("[SYNC] %s: %v", repo, err)
				registryError(w, "UNAVAILABLE", "sync did not complete, try again", http.StatusServiceUnavailable)
				return
			}
			if len(res.StorageOnly)+len(res.DatabaseOnly) > 0 {
				results = append(results, res)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"applied": apply, "checked": len(repos), "repositories": results})
	}
}
