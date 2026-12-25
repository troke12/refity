package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"refity/backend/internal/auth"
	"refity/backend/internal/database"
)

// Garbage collection, one repository at a time (blobs are stored per repository, so nothing outside it
// can need them):
//
//	mark:  read every manifest of the repository; whatever digest a kept manifest mentions is in use
//	sweep: delete what is not in use and has been left alone for gcMinAge
//
// It reads manifests from storage and never decides from the layers table, which is incomplete. If any
// manifest cannot be read or parsed the repository is skipped: guessing could delete a layer in use.
//
// A push that runs at the same time is the hard part. Docker asks whether a layer exists and, when it
// does, does not send it; the manifest that needs it arrives later. So every blob or manifest a client
// asks about, uploads or references is noted (touchObject), and the sweep leaves noted objects alone. The
// sweep marks an object before it looks at the note, and a client writes the note before it looks at the
// mark, so at least one of the two always sees the other.

// gcMinAge protects recent objects: neither uploaded nor touched for this long. Replaceable in tests.
var gcMinAge = 24 * time.Hour

var (
	gcTouched sync.Map // remote path -> time.Time of the last use by a client
	gcSwept   sync.Map // remote path -> time.Time; the sweep is deleting, or has deleted, this object
)

// touchObject notes that a client is using remotePath. When the sweep is deleting that very object, it
// waits for the outcome, so an existence check that follows is right.
func touchObject(remotePath string) {
	gcTouched.Store(remotePath, time.Now())
	if _, ok := gcSwept.Load(remotePath); ok {
		l := pathLock(remotePath)
		l.Lock()
		//lint:ignore SA2001 only waiting for a delete in progress
		l.Unlock()
	}
}

func recentlyTouched(remotePath string) bool {
	t, ok := gcTouched.Load(remotePath)
	return ok && time.Since(t.(time.Time)) < gcMinAge
}

// pruneGCNotes forgets notes too old to matter.
func pruneGCNotes() {
	for _, m := range []*sync.Map{&gcTouched, &gcSwept} {
		m.Range(func(k, v any) bool {
			if time.Since(v.(time.Time)) >= gcMinAge {
				m.CompareAndDelete(k, v)
			}
			return true
		})
	}
}

var digestInText = regexp.MustCompile(`sha256:[a-f0-9]{64}`)

// mentionedDigests returns every digest that occurs anywhere in a manifest: config, layers, child
// manifests, subject, but also annotations and fields this code does not know. Too many is safe.
func mentionedDigests(data []byte) []string { return digestInText.FindAllString(string(data), -1) }

func blobPathOf(repo, digest string) string { return "registry/" + repo + "/blobs/" + digest }

// protectReferences is called for a manifest that is about to be stored. It notes everything the manifest
// needs and returns the layers and configs that a garbage collection removed in the meantime; the client
// has to upload those again.
func protectReferences(ctx context.Context, repo string, data []byte) (missing []string, err error) {
	for _, v := range manifestDigests(data) {
		touchObject(manifestPathOf(repo, v))
	}
	for _, v := range mentionedDigests(data) {
		touchObject(blobPathOf(repo, v))
		touchObject(manifestPathOf(repo, v))
	}
	var m struct {
		Config descriptor   `json:"config"`
		Layers []descriptor `json:"layers"`
	}
	if json.Unmarshal(data, &m) != nil {
		return nil, nil
	}
	for _, d := range append(m.Layers, m.Config) {
		p := blobPathOf(repo, d.Digest)
		if _, swept := gcSwept.Load(p); !swept {
			continue // the usual case, without a round trip per layer
		}
		ok, err := objectExistsErr(ctx, p)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, d.Digest)
		}
	}
	return missing, nil
}

// GCOptions selects what a run does.
type GCOptions struct {
	// Remove deletes; without it the run only reports.
	Remove bool `json:"remove"`
	// Untagged also collects images no tag leads to. Off, they count as in use, like in Harbor.
	Untagged bool `json:"untagged"`
	// Repository limits the run to one repository.
	Repository string `json:"repository,omitempty"`
	// Policy is the tag rules this run applies, as they were when it started.
	Policy TagPolicy `json:"policy"`
	// actor started the run; Refity itself when nobody did.
	actor auth.Actor
}

// GCRepo is the result for one repository. Without Remove, the Unused numbers are what would be deleted.
type GCRepo struct {
	Repository string `json:"repository"`
	Manifests  int    `json:"manifests"`
	Untagged   int    `json:"untagged_manifests"`
	Blobs      int    `json:"blobs"`
	BlobBytes  int64  `json:"blob_bytes"`
	// ExpiredTags belong to images beyond the policy's KeepLast. The unused numbers include them.
	ExpiredImages   int      `json:"expired_images"`
	ExpiredTags     []string `json:"expired_tags,omitempty"`
	UnusedManifests int      `json:"unused_manifests"`
	UnusedBlobs     int      `json:"unused_blobs"`
	UnusedBytes     int64    `json:"unused_bytes"`
	// Recent counts blobs that nothing references yet but that are too new to delete.
	Recent           int    `json:"recent_blobs"`
	RemovedTags      int    `json:"removed_tags"`
	RemovedManifests int    `json:"removed_manifests"`
	RemovedBlobs     int    `json:"removed_blobs"`
	RemovedBytes     int64  `json:"removed_bytes"`
	Error            string `json:"error,omitempty"`
}

// GCStatus describes the running or the last run.
type GCStatus struct {
	Running    bool       `json:"running"`
	Options    GCOptions  `json:"options"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Total      int        `json:"repositories_total"`
	Done       int        `json:"repositories_done"`
	// Current is the repository being worked on. It is only being checked while Deleting is false.
	Current  string `json:"current,omitempty"`
	Deleting bool   `json:"deleting,omitempty"`
	// ObjectsDone of ObjectsTotal files are deleted from Current.
	ObjectsDone  int `json:"objects_done,omitempty"`
	ObjectsTotal int `json:"objects_total,omitempty"`
	// Interrupted: the server stopped before every repository was done.
	Interrupted bool `json:"interrupted,omitempty"`
	// Failed counts repositories that were skipped or left unfinished because of an error.
	Failed           int      `json:"failed"`
	ExpiredImages    int      `json:"expired_images"`
	ExpiredTags      int      `json:"expired_tags"`
	RemovedTags      int      `json:"removed_tags"`
	UnusedManifests  int      `json:"unused_manifests"`
	UnusedBlobs      int      `json:"unused_blobs"`
	UnusedBytes      int64    `json:"unused_bytes"`
	RemovedManifests int      `json:"removed_manifests"`
	RemovedBlobs     int      `json:"removed_blobs"`
	RemovedBytes     int64    `json:"removed_bytes"`
	Repositories     []GCRepo `json:"repositories"`
	// Log says what happened, oldest first. Only the last gcLogMax lines are kept.
	Log []GCLogLine `json:"log"`
}

// GCLogLine is one step of a run. In a run that only reports, tags, manifests and layers are what would
// be deleted.
type GCLogLine struct {
	N          int       `json:"n"`
	At         time.Time `json:"at"`
	Repository string    `json:"repository"`
	// Kind is found, tag, manifest, layer, clean (nothing to delete), done or failed.
	Kind string `json:"kind"`
	// Name is the tag or digest, or the error.
	Name  string `json:"name,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
}

const (
	gcLogMax  = 5000
	gcLastKey = "gc_last"
)

func gcLog(repo, kind, name string, bytes int64) {
	gcMu.Lock()
	defer gcMu.Unlock()
	s := &gcStatus
	n := 1
	if len(s.Log) > 0 {
		n = s.Log[len(s.Log)-1].N + 1
	}
	if len(s.Log) >= gcLogMax {
		s.Log = s.Log[1:]
	}
	s.Log = append(s.Log, GCLogLine{N: n, At: time.Now(), Repository: repo, Kind: kind, Name: name, Bytes: bytes})
}

// gcCounts writes "2 tags, 1 layer" and leaves out what there is none of.
func gcCounts(tags, manifests, layers int) string {
	var parts []string
	for _, c := range []struct {
		n    int
		what string
	}{{tags, "tag"}, {manifests, "manifest"}, {layers, "layer"}} {
		switch {
		case c.n == 1:
			parts = append(parts, "1 "+c.what)
		case c.n > 1:
			parts = append(parts, fmt.Sprintf("%d %ss", c.n, c.what))
		}
	}
	return strings.Join(parts, ", ")
}

// gcProgress says that n more of the files to delete are dealt with.
func gcProgress(n int) {
	gcMu.Lock()
	gcStatus.ObjectsDone += n
	gcMu.Unlock()
}

type infoLister interface {
	ListInfo(ctx context.Context, path string) ([]os.FileInfo, error)
}

// storedObjects lists the digest-named files of a directory. A directory that does not exist is empty.
func storedObjects(ctx context.Context, dir string) (map[string]os.FileInfo, error) {
	ls, ok := sftpDriver.(infoLister)
	if !ok {
		return nil, errors.New("the storage driver cannot list file details")
	}
	fis, err := ls.ListInfo(ctx, dir)
	if err != nil && !isNotFound(err) {
		return nil, err
	}
	out := map[string]os.FileInfo{}
	for _, fi := range fis {
		if fi.Mode().IsRegular() && validDigest.MatchString(fi.Name()) {
			out[fi.Name()] = fi
		}
	}
	return out, nil
}

func isRecent(fi os.FileInfo) bool { return time.Since(fi.ModTime()) < gcMinAge }

// repoManifests is everything the mark phase knows about a repository.
type repoManifests struct {
	byDigest map[string][]byte // content of every digest-named manifest
	roots    [][]byte          // manifests that count as in use because of a tag
	tags     map[string][]byte // as stored
	images   []*database.Image
	contents map[string]string // manifests in the database, by digest
	trashed  [][]byte          // manifests that can still be restored
}

// spooledDigests lists digest-named manifests of repo that are still waiting to be uploaded.
func spooledDigests(repo string) []string {
	sp := blobSpool()
	if sp == nil {
		return nil
	}
	var out []string
	for _, job := range sp.Pending(manifestPathOf(repo, "")) {
		if n := remoteBase(job.Remote); validDigest.MatchString(n) {
			out = append(out, n)
		}
	}
	return out
}

func loadManifests(ctx context.Context, d *database.Database, repo string, files map[string]os.FileInfo, spooled []string) (*repoManifests, error) {
	images, err := d.GetImagesByRepository(repo)
	if err != nil {
		return nil, err
	}
	contents, err := d.GetManifestContents(repo)
	if err != nil {
		return nil, err
	}
	// Without the database: if its row for a tag were out of date, the image the tag really points at
	// would look untagged. That costs a read per tag, which a background job can afford.
	tags, err := repoTags(ctx, nil, repo)
	if err != nil {
		return nil, fmt.Errorf("reading tags: %w", err)
	}
	// An empty listing would make every layer look unused. The database remembers better.
	if len(tags) == 0 && len(images) > 0 {
		return nil, fmt.Errorf("the database has %d tag(s) but storage lists none", len(images))
	}
	// After the tags: a delete writes its trash item before it removes the tag, so one of the two shows it.
	// A restore the other way round is covered by its notes (see checkComplete).
	trashed, err := d.TrashedManifests(repo)
	if err != nil {
		return nil, err
	}
	m := &repoManifests{byDigest: map[string][]byte{}, tags: tags, images: images, contents: contents, trashed: trashed}
	for tag, data := range tags {
		if !json.Valid(data) {
			return nil, fmt.Errorf("manifest of tag %s is not valid JSON", tag)
		}
	}
	m.setRoots(nil)

	digests := map[string]bool{}
	for _, digest := range spooled {
		digests[digest] = true
	}
	for digest := range files {
		digests[digest] = true
	}
	var names []string
	for digest := range digests {
		// Content that hashes to the name is right wherever it comes from.
		if c, ok := contents[digest]; ok && manifestHasDigest([]byte(c), digest) {
			m.byDigest[digest] = []byte(c)
		} else {
			names = append(names, digest)
		}
	}
	var mu sync.Mutex
	err = forEach(ctx, names, func(digest string) error {
		data, err := readManifest(ctx, manifestPathOf(repo, digest))
		if isNotFound(err) {
			return nil // deleted since it was listed
		}
		if err != nil {
			return fmt.Errorf("reading manifest %s: %w", digest, err)
		}
		if !json.Valid(data) {
			return fmt.Errorf("manifest %s is not valid JSON", digest)
		}
		mu.Lock()
		m.byDigest[digest] = data
		mu.Unlock()
		return nil
	})
	return m, err
}

// setRoots makes the tags the roots, except those of the expired images.
func (m *repoManifests) setRoots(expired []*expiredImage) {
	skipTag, skipDigest := map[string]bool{}, map[string]bool{}
	for _, im := range expired {
		for _, tag := range im.tags {
			skipTag[tag] = true
		}
		for _, v := range im.digests {
			skipDigest[v] = true
		}
	}
	m.roots = append([][]byte{}, m.trashed...)
	for tag, data := range m.tags {
		if !skipTag[tag] {
			m.roots = append(m.roots, data)
		}
	}
	// Tags the database has and storage lacks keep their layers too: something is off, so do not add to it.
	for digest, c := range m.contents {
		if !skipDigest[digest] {
			m.roots = append(m.roots, []byte(c))
		}
	}
}

// dropHalfRemoved takes out the tags whose removal by an earlier run was cut off between storage and
// database, and returns them. Left in, such a row would keep the image's layers forever: a tag that only
// the database knows normally counts as in use (see setRoots). The released note, which removeExpired
// writes first and a new push clears, tells the two apart.
func (m *repoManifests) dropHalfRemoved(released []string) (tags []string) {
	note := map[string]bool{}
	for _, digest := range released {
		note[digest] = true
	}
	var rest []*database.Image
	for _, img := range m.images {
		if _, stored := m.tags[img.Tag]; !stored && note[img.Digest] {
			tags = append(tags, img.Tag)
			delete(m.contents, img.Digest) // another stored tag of the image is a root of its own
		} else {
			rest = append(rest, img)
		}
	}
	m.images = rest
	m.setRoots(nil)
	return tags
}

// forgetMissingTag deletes the database row of a tag unless its manifest is there after all.
func forgetMissingTag(ctx context.Context, d *database.Database, repo, tag string) error {
	p := manifestPathOf(repo, tag)
	l := pathLock(p)
	l.Lock()
	defer l.Unlock()
	if _, err := readManifest(ctx, p); !isNotFound(err) {
		return err // nil: pushed again
	}
	return forgetTag(d, repo, tag)
}

// reachable returns every digest that is in use when the roots, and the manifests keep says so for, stay.
func (m *repoManifests) reachable(keep func(digest string) bool) map[string]bool {
	used := map[string]bool{}
	var queue [][]byte
	queue = append(queue, m.roots...)
	visited := map[string]bool{}
	visit := func(digest string) {
		if data, ok := m.byDigest[digest]; ok && !visited[digest] {
			visited[digest] = true
			queue = append(queue, data)
		}
	}
	for digest := range m.byDigest {
		if keep(digest) {
			used[digest] = true
			visit(digest)
		}
	}
	for {
		for len(queue) > 0 {
			data := queue[0]
			queue = queue[1:]
			for _, v := range manifestDigests(data) {
				used[v] = true
				visit(v)
			}
			for _, v := range mentionedDigests(data) {
				used[v] = true
				visit(v)
			}
		}
		// Signatures and attestations point at the image they belong to, not the other way round.
		for digest, data := range m.byDigest {
			var s struct {
				Subject descriptor `json:"subject"`
			}
			if !visited[digest] && json.Unmarshal(data, &s) == nil && s.Subject.Digest != "" && used[s.Subject.Digest] {
				used[digest] = true
				visit(digest)
			}
		}
		if len(queue) == 0 {
			return used
		}
	}
}

// sweepObject deletes one unused object unless a client started using it.
func sweepObject(ctx context.Context, remotePath string) (bool, error) {
	l := pathLock(remotePath)
	l.Lock()
	defer l.Unlock()
	gcSwept.Store(remotePath, time.Now()) // before looking at the note, see the top of the file
	if recentlyTouched(remotePath) {
		return false, nil
	}
	if sp := blobSpool(); sp != nil {
		if _, pending := sp.Lookup(remotePath); pending {
			return false, nil
		}
	}
	deletes := deleteCounter(repoOf(remotePath))
	deletes.Add(1)
	if err := sftpDriver.Delete(ctx, remotePath); err != nil && !isNotFound(err) {
		return false, err
	}
	deletes.Add(1)
	if rc := blobCache(); rc != nil {
		rc.Delete(remotePath)
	}
	return true, nil
}

func collectRepo(ctx context.Context, d *database.Database, repo string, o GCOptions) (res GCRepo, err error) {
	res.Repository = repo
	ctx, release := manySmallCalls(ctx)
	defer release()
	dir := "registry/" + repo
	// Blobs before manifests, and spooled manifests before stored ones: whatever moves on in between is
	// then seen by the later listing.
	blobs, err := storedObjects(ctx, dir+"/blobs")
	if err != nil {
		return res, fmt.Errorf("listing blobs: %w", err)
	}
	spooled := spooledDigests(repo)
	files, err := storedObjects(ctx, dir+"/manifests")
	if err != nil {
		return res, fmt.Errorf("listing manifests: %w", err)
	}
	m, err := loadManifests(ctx, d, repo, files, spooled)
	if err != nil {
		return res, err
	}
	res.Manifests, res.Blobs = len(files), len(blobs)
	for _, fi := range blobs {
		res.BlobBytes += fi.Size()
	}

	released, err := d.GetReleased(repo)
	if err != nil {
		return res, err
	}
	halfRemoved := m.dropHalfRemoved(released)
	fromTags := m.reachable(func(string) bool { return false })
	for digest := range files {
		if !fromTags[digest] {
			res.Untagged++
		}
	}
	// Images beyond KeepLast stop counting as in use. One that a kept manifest still needs, such as a
	// platform of a multi-arch image, stays with its tags.
	pulls, err := d.GetPulls(repo)
	if err != nil {
		return res, err
	}
	policy := policyFor(o.Policy, repo)
	pulled := func(digests ...string) bool { return policy.recentlyPulled(pulls, digests...) }
	expired := policy.expired(repo, m.tags, m.images, time.Now(), pulled)
	isExpired := map[string]bool{} // in use only if something else that is in use needs it
	keep := func(digest string) bool {
		fi, listed := files[digest]
		if recentlyTouched(manifestPathOf(repo, digest)) {
			return true
		}
		if isExpired[digest] {
			return false
		}
		return !o.Untagged || !listed || isRecent(fi) || pulled(digest)
	}
	var used map[string]bool
	for {
		clear(isExpired)
		for _, digest := range released {
			isExpired[digest] = true
		}
		for _, im := range expired {
			for _, digest := range im.releases() {
				isExpired[digest] = true
			}
		}
		m.setRoots(expired)
		used = m.reachable(keep)
		var still []*expiredImage
		for _, im := range expired {
			if !used[im.digests[0]] && !used[im.digests[1]] {
				still = append(still, im)
			}
		}
		if len(still) == len(expired) {
			break
		}
		expired = still
	}
	for _, im := range expired {
		res.ExpiredImages++
		res.ExpiredTags = append(res.ExpiredTags, im.tags...)
	}
	dead := map[string]bool{}
	for digest := range m.byDigest {
		if !used[digest] {
			dead[digest] = true
		}
	}
	res.UnusedManifests = len(dead)
	unusedBlobs := func() (unused []string, recent int) {
		for digest, fi := range blobs {
			if used[digest] {
				continue
			}
			if isRecent(fi) || recentlyTouched(blobPathOf(repo, digest)) {
				recent++
				continue
			}
			unused = append(unused, digest)
		}
		sort.Strings(unused)
		return unused, recent
	}
	plan, _ := unusedBlobs()
	if len(plan)+len(dead)+len(expired) == 0 {
		gcLog(repo, "clean", "", 0)
	} else {
		var size int64
		for _, digest := range plan {
			size += blobs[digest].Size()
		}
		gcLog(repo, "found", gcCounts(len(res.ExpiredTags), len(dead), len(plan)), size)
		if o.Remove {
			gcMu.Lock()
			gcStatus.Deleting, gcStatus.ObjectsDone, gcStatus.ObjectsTotal = true, 0, len(dead)+len(plan)
			gcMu.Unlock()
		} else {
			for _, tag := range res.ExpiredTags {
				gcLog(repo, "tag", tag, 0)
			}
			for _, digest := range sortedKeys(dead) {
				gcLog(repo, "manifest", digest, 0)
			}
			for _, digest := range plan {
				gcLog(repo, "layer", digest, blobs[digest].Size())
			}
		}
	}

	if o.Remove {
		for _, tag := range halfRemoved {
			if err := forgetMissingTag(ctx, d, repo, tag); err != nil {
				return res, fmt.Errorf("finishing an interrupted delete: %w", err)
			}
			gcLog(repo, "tag", tag, 0)
		}
	}
	if o.Remove && len(expired)+len(dead) > 0 {
		var mu sync.Mutex
		survived := map[string]bool{} // still there, whatever the reason: keeps its layers
		for digest := range dead {
			survived[digest] = true
		}
		sweep := func(digest string) error {
			ok, err := sweepObject(ctx, manifestPathOf(repo, digest))
			if ok {
				mu.Lock()
				delete(survived, digest)
				res.RemovedManifests++
				mu.Unlock()
				gcLog(repo, "manifest", digest, 0)
			}
			gcProgress(1)
			return err
		}
		// An image loses its tags and then right away its manifest. Interrupted in between, it would be
		// just another untagged image, which later runs leave alone by default.
		err := forEach(ctx, expired, func(im *expiredImage) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			removed, gone, err := removeExpired(ctx, d, repo, im)
			if len(removed) > 0 {
				log.Printf("[GC] %s: removed old image %s with tag(s) %v", repo, im.digests[0], removed)
				for _, tag := range removed {
					gcLog(repo, "tag", tag, 0)
				}
			}
			var own []string // its manifests, decided here: the sweep below leaves them alone
			mu.Lock()
			res.RemovedTags += len(removed)
			if err == nil {
				for _, v := range im.digests {
					if dead[v] {
						delete(dead, v)
						own = append(own, v)
					}
				}
				if !gone {
					m.roots = append(m.roots, im.content)
				}
			}
			mu.Unlock()
			if err != nil {
				return fmt.Errorf("deleting old tags: %w", err)
			}
			if !gone {
				return nil
			}
			for _, v := range own {
				if err := sweep(v); err != nil {
					return fmt.Errorf("deleting manifests: %w", err)
				}
			}
			return nil
		})
		if err != nil {
			return res, err
		}
		var names []string
		for digest := range dead {
			names = append(names, digest)
		}
		if err := forEach(ctx, names, sweep); err != nil {
			return res, fmt.Errorf("deleting manifests: %w", err)
		}
		var gone []string
		for digest := range files {
			if _, known := m.byDigest[digest]; known && !used[digest] && !survived[digest] {
				gone = append(gone, digest)
			}
		}
		if err := d.DeletePulls(repo, gone); err != nil {
			return res, err
		}
		var done []string
		for digest := range isExpired {
			if _, stored := m.byDigest[digest]; !stored || !survived[digest] && !used[digest] {
				done = append(done, digest)
			}
		}
		if err := d.ClearReleased(repo, done); err != nil {
			return res, err
		}
		used = m.reachable(func(digest string) bool {
			return survived[digest] || keep(digest)
		})
	}

	unused, recent := unusedBlobs()
	res.Recent, res.UnusedBlobs = recent, len(unused)
	for _, digest := range unused {
		res.UnusedBytes += blobs[digest].Size()
	}
	if !o.Remove {
		return res, nil
	}
	var mu sync.Mutex
	err = forEach(ctx, unused, func(digest string) error {
		ok, err := sweepObject(ctx, blobPathOf(repo, digest))
		if ok {
			mu.Lock()
			res.RemovedBlobs++
			res.RemovedBytes += blobs[digest].Size()
			mu.Unlock()
			gcLog(repo, "layer", digest, blobs[digest].Size())
		}
		gcProgress(1)
		return err
	})
	if err != nil {
		err = fmt.Errorf("deleting blobs: %w", err)
	}
	return res, err
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var (
	gcMu     sync.Mutex
	gcStatus = GCStatus{Repositories: []GCRepo{}, Log: []GCLogLine{}}

	// ErrGCRunning: only one garbage collection runs at a time.
	ErrGCRunning = errors.New("a garbage collection is already running")
)

// CurrentGC returns the state of the running or the last garbage collection.
func CurrentGC() GCStatus {
	gcMu.Lock()
	defer gcMu.Unlock()
	st := gcStatus
	st.Repositories = append([]GCRepo{}, gcStatus.Repositories...)
	st.Log = append([]GCLogLine{}, gcStatus.Log...)
	return st
}

// loadLastGC brings back the result of the last run after a restart.
func loadLastGC(d *database.Database) {
	gcMu.Lock()
	defer gcMu.Unlock()
	if gcStatus.StartedAt != nil {
		return
	}
	v, ok, err := d.GetSetting(gcLastKey)
	if err != nil || !ok {
		return
	}
	st := GCStatus{Repositories: []GCRepo{}, Log: []GCLogLine{}}
	if err := json.Unmarshal([]byte(v), &st); err != nil {
		log.Printf("[GC] the stored result of the last run is not readable: %v", err)
		return
	}
	gcStatus = st
}

// StartGC starts a garbage collection in the background.
func StartGC(d *database.Database, o GCOptions) error {
	policy, err := loadTagPolicy(d)
	if err != nil {
		return err
	}
	o.Policy = policy
	if o.actor.Name == "" {
		o.actor = auth.ActorFrom(context.Background())
	}
	repos := []string{o.Repository}
	if o.Repository == "" {
		all, err := d.GetRepositories()
		if err != nil {
			return err
		}
		repos = repos[:0]
		for _, r := range all {
			if ValidateRepoName(r) {
				repos = append(repos, r)
			}
		}
		sort.Strings(repos)
	}
	gcMu.Lock()
	defer gcMu.Unlock()
	if gcStatus.Running {
		return ErrGCRunning
	}
	previous := gcStatus
	now := time.Now()
	gcStatus = GCStatus{Running: true, Options: o, StartedAt: &now, Total: len(repos), Repositories: []GCRepo{}, Log: []GCLogLine{}}
	if !goBackground(func(ctx context.Context) { runGC(ctx, d, repos, o) }) {
		gcStatus = previous
		return errors.New("registry storage is not running")
	}
	return nil
}

func runGC(ctx context.Context, d *database.Database, repos []string, o GCOptions) {
	log.Printf("[GC] Started: %d repositories, remove=%v, untagged=%v, keep_last=%d", len(repos), o.Remove, o.Untagged, o.Policy.KeepLast)
	for _, repo := range repos {
		if ctx.Err() != nil {
			break
		}
		gcMu.Lock()
		gcStatus.Current, gcStatus.Deleting, gcStatus.ObjectsDone, gcStatus.ObjectsTotal = repo, false, 0, 0
		gcMu.Unlock()
		res, err := collectRepo(ctx, d, repo, o)
		if err != nil {
			res.Error = err.Error()
			gcLog(repo, "failed", res.Error, 0)
			log.Printf("[GC] %s: stopped, the rest of it is left alone: %v", repo, err)
		} else if res.ExpiredImages+res.UnusedBlobs+res.UnusedManifests > 0 {
			log.Printf("[GC] %s: %d manifest(s) and %d blob(s) unused (%d bytes); removed %d and %d (%d bytes)", repo,
				res.UnusedManifests, res.UnusedBlobs, res.UnusedBytes, res.RemovedManifests, res.RemovedBlobs, res.RemovedBytes)
		}
		if n := res.RemovedTags + res.RemovedManifests + res.RemovedBlobs; n > 0 {
			gcLog(repo, "done", gcCounts(res.RemovedTags, res.RemovedManifests, res.RemovedBlobs), res.RemovedBytes)
		}
		if res.RemovedTags > 0 && onImageSaved != nil {
			onImageSaved()
		}
		gcMu.Lock()
		s := &gcStatus
		s.Done++
		s.ExpiredImages += res.ExpiredImages
		s.ExpiredTags += len(res.ExpiredTags)
		s.RemovedTags += res.RemovedTags
		if err != nil {
			s.Failed++
		}
		s.UnusedManifests += res.UnusedManifests
		s.UnusedBlobs += res.UnusedBlobs
		s.UnusedBytes += res.UnusedBytes
		s.RemovedManifests += res.RemovedManifests
		s.RemovedBlobs += res.RemovedBlobs
		s.RemovedBytes += res.RemovedBytes
		s.Repositories = append(s.Repositories, res)
		gcMu.Unlock()
	}
	pruneGCNotes()
	interrupted := ctx.Err() != nil
	ctx = context.WithoutCancel(ctx)
	gcMu.Lock()
	now := time.Now()
	gcStatus.Running, gcStatus.Current, gcStatus.Deleting, gcStatus.FinishedAt = false, "", false, &now
	gcStatus.ObjectsDone, gcStatus.ObjectsTotal = 0, 0
	gcStatus.Interrupted = interrupted
	st := gcStatus
	gcMu.Unlock()
	if err := saveJSONSetting(d, gcLastKey, st); err != nil {
		log.Printf("[GC] the result could not be stored: %v", err)
	}
	log.Printf("[GC] Finished in %v: unused %d bytes, removed %d bytes, %d repositories failed",
		now.Sub(*st.StartedAt).Round(time.Second), st.UnusedBytes, st.RemovedBytes, st.Failed)
	if o.Remove {
		Record(auth.WithActor(ctx, o.actor), d, Event{Action: ActionCleanup, Repository: o.Repository,
			Detail: fmt.Sprintf("%d tags, %d manifests and %d layers removed, %.1f MB freed%s", st.RemovedTags, st.RemovedManifests, st.RemovedBlobs, float64(st.RemovedBytes)/(1<<20), cleanedRepos(st.Repositories))})
		setProblem(ctx, d, "cleanup", st.Failed > 0, fmt.Sprintf("The cleanup could not finish %d of %d repositories.", st.Failed, st.Total),
			"The cleanup finished all repositories again.")
	}
}

// cleanedRepos names the repositories something was deleted from.
func cleanedRepos(repos []GCRepo) string {
	var names []string
	for _, r := range repos {
		if r.RemovedTags+r.RemovedManifests+r.RemovedBlobs > 0 {
			names = append(names, r.Repository)
		}
	}
	switch {
	case len(names) == 0:
		return ""
	case len(names) > 10:
		return fmt.Sprintf(", in %s and %d more", strings.Join(names[:10], ", "), len(names)-10)
	}
	return ", in " + strings.Join(names, ", ")
}

// GCHandler serves /api/maintenance/gc. GET returns the running or last run. POST starts one; it only
// reports unless ?remove=true, and leaves untagged images alone unless ?untagged=true. ?log_after=n leaves
// out the log lines up to n, which the caller has already.
func GCHandler(d *database.Database) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		status := http.StatusOK
		switch r.Method {
		case http.MethodGet:
			loadLastGC(d)
		case http.MethodPost:
			q := r.URL.Query()
			o := GCOptions{Remove: q.Get("remove") == "true", Untagged: q.Get("untagged") == "true", Repository: q.Get("repository"), actor: auth.ActorFrom(r.Context())}
			if o.Repository != "" && !ValidateRepoName(o.Repository) {
				registryError(w, "NAME_INVALID", "invalid repository name", http.StatusBadRequest)
				return
			}
			if o.Repository != "" {
				if _, err := d.GetRepository(o.Repository); err != nil {
					registryError(w, "NAME_UNKNOWN", "repository not found", http.StatusNotFound)
					return
				}
			}
			if err := StartGC(d, o); errors.Is(err, ErrGCRunning) {
				registryError(w, "DENIED", err.Error(), http.StatusConflict)
				return
			} else if err != nil {
				log.Printf("[GC] not started: %v", err)
				registryError(w, "UNAVAILABLE", "garbage collection could not be started", http.StatusServiceUnavailable)
				return
			}
			status = http.StatusAccepted
		default:
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		st := CurrentGC()
		if after, err := strconv.Atoi(r.URL.Query().Get("log_after")); err == nil {
			st.Log = st.Log[sort.Search(len(st.Log), func(i int) bool { return st.Log[i].N > after }):]
		}
		_ = json.NewEncoder(w).Encode(st)
	}
}

func missingBlobsMessage(missing []string) string {
	return "blobs were garbage collected, push again: " + strings.Join(missing, ", ")
}
