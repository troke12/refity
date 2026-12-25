package registry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/database"
)

// The Docker Hub cache. One group stands for Docker Hub: pulling <group>/node:22 or <group>/grafana/grafana:11
// fetches the image from there the first time, stores it like any other image, and serves it from storage
// after that. A tag is compared with Docker Hub at most every mirrorCheckEvery; that check is a HEAD, which
// does not count against Docker Hub's pull limit. When Docker Hub cannot be reached, the stored copy is used.
//
// Repositories here have one or two name parts, Docker Hub's have two of their own. So grafana/grafana is
// stored as <group>/grafana__grafana, and library/node as <group>/node (see mirrorPath).
//
// Unlike pushed images these are served byte for byte, without the rewrite to OCI: children of an index are
// requested by the digest Docker Hub gave them.

const (
	mirrorKey          = "docker_hub"
	mirrorSeparator    = "__"
	mirrorIdleTimeout  = time.Minute
	mirrorCheckTimeout = 10 * time.Second
)

// Replaceable in tests.
var (
	mirrorUpstream    = "https://registry-1.docker.io"
	mirrorCheckEvery  = 10 * time.Minute
	mirrorFinishDelay = time.Minute
)

type MirrorSettings struct {
	Enabled bool `json:"enabled"`
	// Group is the group that stands for Docker Hub.
	Group string `json:"group"`
	// Username and Password are optional. With an account Docker Hub allows more pulls.
	Username string `json:"username"`
	Password string `json:"password"`
	// UnusedDays: a cleanup deletes images nobody pulled for this many days. 0 keeps them.
	UnusedDays int `json:"unused_days"`
}

var (
	mirror        atomic.Pointer[MirrorSettings]
	mirrorChecked sync.Map // manifest path of a tag -> time.Time of the last comparison
	mirrorLocks   sync.Map // manifest path -> *sync.Mutex
	mirrorTokens  sync.Map // Docker Hub repository -> hubToken
	mirrorNoted   sync.Map // repo@digest -> time.Time of the last counted pull
	mirrorLoading sync.Map // path of a blob that is being downloaded

	// signatureTag is where clients look for signatures of the image with that digest.
	signatureTag = regexp.MustCompile(`^sha256-[a-f0-9]{64}`)

	validHubName = regexp.MustCompile(`^[a-z0-9]+(?:[._-]+[a-z0-9]+)*$`)

	// ErrMirrorReadOnly: the group only holds what Docker Hub has.
	ErrMirrorReadOnly = errors.New("this group mirrors Docker Hub and cannot be pushed to")
	// ErrMirrorLogin: Docker Hub does not accept the account.
	ErrMirrorLogin = errors.New("Docker Hub refused this user name and token")

	errHubMissing = errors.New("not on Docker Hub, or private")
	errHubLimit   = errors.New("Docker Hub's pull limit is reached; try again later or add an account under Storage > Docker Hub")
)

var mirrorClient = &http.Client{Transport: &http.Transport{
	DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
	Proxy:                 http.ProxyFromEnvironment,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 30 * time.Second,
	IdleConnTimeout:       90 * time.Second,
	MaxIdleConnsPerHost:   8,
	ForceAttemptHTTP2:     true,
}}

func LoadMirrorSettings(d *database.Database) (MirrorSettings, error) {
	s := MirrorSettings{Group: "hub", UnusedDays: 90}
	v, ok, err := d.GetSetting(mirrorKey)
	if err != nil || !ok {
		return s, err
	}
	return s, json.Unmarshal([]byte(v), &s)
}

func initMirror(d *database.Database) {
	mirror.Store(nil)
	if d == nil {
		return
	}
	s, err := LoadMirrorSettings(d)
	if err != nil {
		log.Printf("[MIRROR] The settings could not be read, the Docker Hub cache is off: %v", err)
		return
	}
	mirror.Store(&s)
}

// SaveMirrorSettings checks and applies s. A changed account is tried first.
func SaveMirrorSettings(ctx context.Context, d *database.Database, s MirrorSettings) error {
	old, err := LoadMirrorSettings(d)
	if err != nil {
		return err
	}
	if !ValidateGroupName(s.Group) || !validHubName.MatchString(s.Group) {
		return &InvalidError{"The group needs a name of lowercase letters, digits, dots and dashes"}
	}
	if s.UnusedDays < 0 || s.UnusedDays > maxPulledDays {
		return &InvalidError{fmt.Sprintf("The days must be between 0 and %d", maxPulledDays)}
	}
	if s.Username == "" {
		s.Password = ""
	} else if s.Password == "" {
		return &InvalidError{"An account needs an access token"}
	}
	// The group used so far may be switched on again. Any other must not hold images of its own.
	_, stored, err := d.GetSetting(mirrorKey)
	if err != nil {
		return err
	}
	if s.Group != old.Group || s.Enabled && !stored {
		repos, err := d.GetRepositoriesByGroup(s.Group)
		if err != nil {
			return err
		}
		own, err := d.GetImagesByRepository(s.Group)
		if err != nil {
			return err
		}
		if len(repos)+len(own) > 0 {
			return &InvalidError{fmt.Sprintf("The group %s has images already. Choose a name that is not in use", s.Group)}
		}
	}
	if s.Username != "" && (s.Username != old.Username || s.Password != old.Password) {
		if err := checkHubLogin(ctx, s); err != nil {
			return err
		}
	}
	if err := saveJSONSetting(d, mirrorKey, s); err != nil {
		return err
	}
	if s.Enabled {
		if err := d.EnsureGroup(s.Group); err != nil {
			return err
		}
	}
	mirror.Store(&s)
	mirrorTokens.Range(func(k, _ any) bool { mirrorTokens.Delete(k); return true })
	return nil
}

// InvalidError is a mistake in what the user entered.
type InvalidError struct{ Message string }

func (e *InvalidError) Error() string { return e.Message }

// IsMirrorGroup reports whether group stands for Docker Hub.
func IsMirrorGroup(group string) bool {
	s := mirror.Load()
	return s != nil && s.Enabled && s.Group == group
}

// policyFor adapts the tag rules to repo. What is in the mirror group can be fetched again, so its images
// go when nobody has pulled them for a while, whatever their number and tags.
func policyFor(p TagPolicy, repo string) TagPolicy {
	if !isMirrored(repo) {
		return p
	}
	return TagPolicy{ImmutableTags: p.ImmutableTags, KeepPulledDays: mirror.Load().UnusedDays, unusedOnly: true}
}

func isMirrored(repo string) bool {
	group, _, ok := strings.Cut(repo, "/")
	return ok && IsMirrorGroup(group)
}

// hubName is the name on Docker Hub of a repository in the mirror group.
func hubName(repo string) (string, bool) {
	_, name, _ := strings.Cut(repo, "/")
	namespace, name, ok := strings.Cut(name, mirrorSeparator)
	if !ok {
		namespace, name = "library", namespace
	}
	return namespace + "/" + name, validHubName.MatchString(namespace) && validHubName.MatchString(name)
}

// mirrorPath turns /v2/<group>/grafana/grafana/... into /v2/<group>/grafana__grafana/... It runs before the
// authentication, so an access token is checked against the name that is really used.
func mirrorPath(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s := mirror.Load(); s != nil && s.Enabled {
			if rest, ok := strings.CutPrefix(r.URL.Path, "/v2/"+s.Group+"/"); ok {
				p := strings.SplitN(rest, "/", 4)
				if len(p) == 4 && (p[2] == "manifests" || p[2] == "blobs" || p[2] == "tags") && p[0] != "" && p[1] != "" {
					name := p[0] + mirrorSeparator + p[1]
					if p[0] == "library" {
						name = p[1]
					}
					r = r.Clone(r.Context())
					r.URL.Path = "/v2/" + s.Group + "/" + name + "/" + p[2] + "/" + p[3]
					r.URL.RawPath = ""
				}
			}
		}
		next(w, r)
	}
}

// serveMirrored answers requests for the mirror group. It returns false for those that are handled like for
// any other repository.
func serveMirrored(w http.ResponseWriter, r *http.Request) bool {
	names := requestRepositories(r.URL.Path)
	if len(names) == 0 || !isMirrored(names[0]) {
		return false
	}
	if isWriteRequest(r) {
		if r.Method == http.MethodDelete {
			return false
		}
		registryError(w, "DENIED", ErrMirrorReadOnly.Error(), http.StatusForbidden)
		return true
	}
	repo := names[0]
	_, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v2/"), "/")
	_, rest, _ = strings.Cut(rest, "/")
	kind, ref, _ := strings.Cut(rest, "/")
	hub, ok := hubName(repo)
	if !ok || !validateRepoName(repo) {
		if kind == "tags" {
			return false
		}
		registryError(w, "NAME_INVALID", "this is not a name Docker Hub can have", http.StatusBadRequest)
		return true
	}
	switch {
	case kind == "manifests" && validateManifestRef(ref):
		serveMirroredManifest(w, r, repo, hub, ref)
	case kind == "blobs" && validateBlobDigest(ref):
		return serveMirroredBlob(w, r, repo, hub, ref)
	default:
		return false
	}
	return true
}

func serveMirroredManifest(w http.ResponseWriter, r *http.Request, repo, hub, ref string) {
	data, err := mirroredManifest(r.Context(), repo, hub, ref)
	if err != nil {
		hubFailed(w, r, err, "MANIFEST_UNKNOWN")
		return
	}
	digest := godigest.FromBytes(data).String()
	w.Header().Set("Content-Type", manifestType(data))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Docker-Content-Digest", digest)
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	w.WriteHeader(http.StatusOK)
	// Docker sends a HEAD for the tag, then a GET by digest if it does not have the image. Both are one pull,
	// and the HEAD alone shows that the image is in use.
	key := repo + "@" + digest
	noted, _ := mirrorNoted.Load(key)
	last, _ := noted.(time.Time)
	if !isScanner(r.Context()) && (!validDigest.MatchString(ref) || r.Method == http.MethodGet && time.Since(last) > time.Minute) {
		if time.Since(last) > time.Second {
			notePull(db, repo, digest)
		}
		mirrorNoted.Store(key, time.Now())
	}
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func manifestType(data []byte) string {
	var m struct {
		MediaType string            `json:"mediaType"`
		Manifests []json.RawMessage `json:"manifests"`
	}
	_ = json.Unmarshal(data, &m)
	switch {
	case m.MediaType != "":
		return m.MediaType
	case m.Manifests != nil:
		return "application/vnd.oci.image.index.v1+json"
	}
	return "application/vnd.oci.image.manifest.v1+json"
}

func mirroredManifest(ctx context.Context, repo, hub, ref string) ([]byte, error) {
	p := manifestPathOf(repo, ref)
	v, _ := mirrorLocks.LoadOrStore(p, &sync.Mutex{})
	l := v.(*sync.Mutex)
	l.Lock() // several pulls of the same tag ask Docker Hub once
	defer l.Unlock()

	touchObject(p)
	stored, err := readManifest(ctx, p)
	have := err == nil
	if err != nil && !isNotFound(err) {
		log.Printf("[MIRROR] %s:%s cannot be read from storage, asking Docker Hub: %v", repo, ref, err)
	}
	isTag := !validDigest.MatchString(ref)
	if have && !isTag {
		return stored, nil
	}
	if have {
		if db != nil {
			// The files can be there without the row, after an older database was restored.
			if _, err := db.GetImage(repo, ref); errors.Is(err, sql.ErrNoRows) {
				if err := storeMirrored(context.WithoutCancel(ctx), repo, hub, ref, stored, nil); err != nil {
					log.Printf("[MIRROR] %s:%s: %v", repo, ref, err)
				}
			}
		}
		t, checked := mirrorChecked.Load(p)
		if checked && time.Since(t.(time.Time)) < mirrorCheckEvery {
			return stored, nil
		}
		if !checked {
			finishMirrored(repo, hub, ref, stored) // a restart may have cut it off
		}
		current, err := hubDigest(ctx, hub, ref)
		if err != nil {
			// Also when the tag is gone from Docker Hub: builds that use it keep working.
			log.Printf("[MIRROR] %s:%s: using the stored copy: %v", repo, ref, err)
			mirrorChecked.Store(p, time.Now().Add(time.Minute-mirrorCheckEvery)) // ask again in a minute
			return stored, nil
		}
		if current == godigest.FromBytes(stored).String() {
			mirrorChecked.Store(p, time.Now())
			return stored, nil
		}
	}
	data, err := hubManifest(ctx, hub, ref)
	if err != nil {
		if have {
			log.Printf("[MIRROR] %s:%s: using the stored copy: %v", repo, ref, err)
			return stored, nil
		}
		if signatureTag.MatchString(ref) {
			// Docker looks for a signature with every pull and gives up on any answer but 404. Most images
			// have none, so one that cannot be looked up must not stop the pull of a stored image.
			return nil, errHubMissing
		}
		return nil, err
	}
	if err := storeMirrored(context.WithoutCancel(ctx), repo, hub, ref, data, stored); errors.Is(err, ErrTagImmutable) && have {
		return stored, nil
	} else if err != nil {
		log.Printf("[MIRROR] %s:%s was not stored: %v", repo, ref, err) // the pull works all the same
	} else if isTag {
		mirrorChecked.Store(p, time.Now())
	}
	return data, nil
}

// storeMirrored stores a manifest from Docker Hub. previous is what the tag pointed at until now.
func storeMirrored(ctx context.Context, repo, hub, ref string, data, previous []byte) error {
	if db != nil {
		group, _, _ := strings.Cut(repo, "/")
		if err := db.EnsureGroup(group); err != nil {
			return err
		}
		if _, err := db.GetRepository(repo); err != nil {
			if _, err := db.CreateRepository(repo); err != nil {
				return err
			}
		}
	}
	if _, err := protectReferences(ctx, repo, data); err != nil {
		return err
	}
	if err := storeManifest(ctx, db, repo, ref, data, false, nil); err != nil || db == nil {
		return err
	}
	if previous != nil {
		// The next cleanup may collect the old version, unless another tag still needs it.
		v := manifestDigests(previous)
		if err := db.MarkReleased(repo, append(childManifests(previous), v[:]...)); err != nil {
			return err
		}
	}
	finishMirrored(repo, hub, ref, data)
	return nil
}

// finishMirrored completes a stored image in the background.
func finishMirrored(repo, hub, ref string, data []byte) {
	goBackground(func(ctx context.Context) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(mirrorFinishDelay): // the client that started this fetches most of it itself
		}
		if err := completeMirrored(ctx, repo, hub, data); err != nil {
			log.Printf("[MIRROR] %s:%s is not stored completely: %v", repo, ref, err)
		}
		if db != nil {
			updateMirroredSizes(ctx, repo, godigest.FromBytes(data).String())
		}
	})
}

// completeMirrored fetches what the client did not ask for because it had it already. Otherwise the stored
// copy would be of no use to anybody else once Docker Hub is away. Of a multi-platform image it is enough
// to have the platforms somebody pulled, or the one Refity runs on.
func completeMirrored(ctx context.Context, repo, hub string, manifest []byte) error {
	var m imageManifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return err
	}
	own, stored := "", false
	for _, c := range m.Manifests {
		if !validDigest.MatchString(c.Digest) || c.Platform.OS == "unknown" {
			continue
		}
		child, err := readManifest(ctx, manifestPathOf(repo, c.Digest))
		if err == nil {
			stored = true
			err = completeMirrored(ctx, repo, hub, child)
		}
		if err != nil && !isNotFound(err) {
			return err
		}
		if own == "" && c.Platform.OS == "linux" && c.Platform.Architecture == runtime.GOARCH {
			own = c.Digest
		}
	}
	if own != "" && !stored {
		child, err := mirroredManifest(ctx, repo, hub, own)
		if err != nil {
			return err
		}
		return completeMirrored(ctx, repo, hub, child)
	}
	for _, l := range append(m.Layers, m.Config) {
		p := blobPathOf(repo, l.Digest)
		if _, loading := mirrorLoading.Load(p); loading || !validDigest.MatchString(l.Digest) {
			continue
		}
		if ok, err := objectExistsErr(ctx, p); err != nil {
			return err
		} else if ok {
			continue
		}
		ctx, cancel := context.WithCancel(ctx)
		res, err := hubRequest(ctx, http.MethodGet, hub, "/blobs/"+l.Digest, "")
		if err == nil {
			err = passBlob(cancel, res, p, l.Digest, &clientWriter{w: io.Discard})
			res.Body.Close()
		}
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

// updateMirroredSizes corrects the size of the tags that are, or whose index mentions, digest.
// Only platforms that were pulled are stored, and only those count.
func updateMirroredSizes(ctx context.Context, repo, digest string) {
	contents, err := db.GetManifestContents(repo)
	if err != nil {
		return
	}
	images, err := db.GetImagesByRepository(repo)
	if err != nil {
		return
	}
	for _, img := range images {
		c, ok := contents[img.Digest]
		if !ok || img.Digest != digest && !strings.Contains(c, digest) {
			continue
		}
		rec, err := imageRecord(ctx, repo, img.Tag, []byte(c))
		if err == nil && rec.Size != img.Size {
			if err := db.SetImageSize(repo, img.Tag, img.Digest, rec.Size); err != nil {
				log.Printf("[MIRROR] Size of %s:%s: %v", repo, img.Tag, err)
			}
		}
	}
	if onImageSaved != nil {
		onImageSaved()
	}
}

// serveMirroredBlob passes a blob on from Docker Hub while storing it. It returns false when the blob is
// stored already.
func serveMirroredBlob(w http.ResponseWriter, r *http.Request, repo, hub, digest string) bool {
	remotePath := blobPathOf(repo, digest)
	touchObject(remotePath)
	if f, _, ok := openLocalBlob(remotePath); ok {
		f.Close()
		return false
	}
	if ok, err := objectExistsErr(r.Context(), remotePath); ok && err == nil {
		return false
	}
	// Not tied to the client: a download it gives up on is finished, and there for its next try.
	parent := context.WithoutCancel(r.Context())
	if r.Header.Get("Range") != "" || r.Method == http.MethodHead {
		parent = r.Context()
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	res, err := hubRequest(ctx, r.Method, hub, "/blobs/"+digest, r.Header.Get("Range"))
	if err != nil {
		hubFailed(w, r, err, "BLOB_UNKNOWN")
		return true
	}
	defer res.Body.Close()
	setBlobHeaders(w, digest)
	if res.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	if v := res.Header.Get("Content-Range"); v != "" {
		w.Header().Set("Content-Range", v)
	}
	w.WriteHeader(res.StatusCode)
	if r.Method == http.MethodHead {
		return true
	}
	rc := http.NewResponseController(w)
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	if err := passBlob(cancel, res, remotePath, digest, &clientWriter{w: deadlineWriter{w: w, rc: rc, timeout: streamWriteTimeout()}}); err != nil {
		log.Printf("[MIRROR] %s: the download from Docker Hub ended early: %v", remotePath, err)
		// Ends the connection, so the client sees a broken download and not a short file.
		panic(http.ErrAbortHandler)
	}
	return true
}

// passBlob copies a blob from Docker Hub to out and stores it if it is whole and right. cancel ends the
// download when nothing arrives any more.
func passBlob(cancel func(), res *http.Response, remotePath, digest string, out *clientWriter) error {
	mirrorLoading.Store(remotePath, true)
	defer mirrorLoading.Delete(remotePath)
	var err error
	var file *os.File
	if res.StatusCode == http.StatusOK && res.ContentLength >= 0 {
		if !spoolHasRoom(res.ContentLength) {
			log.Printf("[MIRROR] Not storing %s: too little free disk space", remotePath)
		} else if file, err = os.CreateTemp(spoolDir, "mirror-*.direct.tmp"); err != nil {
			log.Printf("[MIRROR] Not storing %s: %v", remotePath, err)
			file = nil
		}
	}
	hash := godigest.SHA256.Digester()
	idle := time.AfterFunc(mirrorIdleTimeout, cancel)
	defer idle.Stop()
	buf := make([]byte, 256<<10)
	var size int64
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			size += int64(n)
			hash.Hash().Write(buf[:n])
			if file != nil {
				if _, werr := file.Write(buf[:n]); werr != nil {
					log.Printf("[MIRROR] Not storing %s: %v", remotePath, werr)
					dropTemp(file)
					file = nil
				}
			}
			idle.Stop() // waiting for a slow client is not a stalled download
			_, _ = out.Write(buf[:n])
			idle.Reset(mirrorIdleTimeout)
			if out.failed && file == nil {
				return nil
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			if file != nil {
				dropTemp(file)
			}
			return rerr
		}
	}
	if file == nil {
		return nil
	}
	if got := hash.Digest().String(); got != digest || size != res.ContentLength {
		log.Printf("[MIRROR] Not storing %s: Docker Hub sent %d bytes with digest %s", remotePath, size, got)
		dropTemp(file)
		return nil
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return nil
	}
	store := func(context.Context) {
		if _, err := persistBlob(file.Name(), remotePath, size, digest); err != nil {
			log.Printf("[MIRROR] Storing %s: %v", remotePath, err)
			_ = os.Remove(file.Name())
		}
	}
	// Spooling moves the file; without room for that the upload takes a while, and the client has it all.
	if !goBackground(store) {
		_ = os.Remove(file.Name())
	}
	return nil
}

func dropTemp(f *os.File) {
	f.Close()
	_ = os.Remove(f.Name())
}

// clientWriter drops everything after the first error.
type clientWriter struct {
	w      io.Writer
	failed bool
}

func (c *clientWriter) Write(p []byte) (int, error) {
	if !c.failed {
		if _, err := c.w.Write(p); err != nil {
			c.failed = true
		}
	}
	return len(p), nil
}

func hubFailed(w http.ResponseWriter, r *http.Request, err error, unknown string) {
	switch {
	case errors.Is(err, errHubMissing):
		registryError(w, unknown, err.Error(), http.StatusNotFound)
	case errors.Is(err, errHubLimit):
		w.Header().Set("Retry-After", "600")
		registryError(w, "TOOMANYREQUESTS", err.Error(), http.StatusTooManyRequests)
	default:
		log.Printf("[MIRROR] %s %s: %v", r.Method, r.URL.Path, err)
		registryError(w, "UNAVAILABLE", "Docker Hub cannot be reached and this image is not stored yet", http.StatusServiceUnavailable)
	}
}

// ---- Docker Hub ----

type hubToken struct {
	value string
	until time.Time
}

const manifestAccept = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
	"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

func hubDigest(ctx context.Context, hub, tag string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, mirrorCheckTimeout)
	defer cancel()
	res, err := hubRequest(ctx, http.MethodHead, hub, "/manifests/"+tag, "")
	if err != nil {
		return "", err
	}
	res.Body.Close()
	digest := res.Header.Get("Docker-Content-Digest")
	if !validDigest.MatchString(digest) {
		return "", errors.New("Docker Hub sent no digest")
	}
	return digest, nil
}

func hubManifest(ctx context.Context, hub, ref string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	res, err := hubRequest(ctx, http.MethodGet, hub, "/manifests/"+ref, "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	want := ref
	if !validDigest.MatchString(ref) {
		want = res.Header.Get("Docker-Content-Digest")
	}
	if len(data) > maxManifestBytes || !json.Valid(data) || want != "" && godigest.FromBytes(data).String() != want {
		return nil, errors.New("Docker Hub sent a manifest that is not valid")
	}
	return data, nil
}

// hubRequest sends a request for a repository to Docker Hub and logs in when asked to. The caller closes
// the body of the answer, which is a success.
func hubRequest(ctx context.Context, method, hub, path, byteRange string) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, mirrorUpstream+"/v2/"+hub+path, nil)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(path, "/manifests/") {
			req.Header.Set("Accept", manifestAccept)
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		if t, ok := mirrorTokens.Load(hub); ok && time.Now().Before(t.(hubToken).until) {
			req.Header.Set("Authorization", "Bearer "+t.(hubToken).value)
		}
		res, err := mirrorClient.Do(req) // drops the token when redirected to another host
		if err != nil {
			return nil, err
		}
		if res.StatusCode == http.StatusOK || res.StatusCode == http.StatusPartialContent {
			return res, nil
		}
		res.Body.Close()
		switch {
		case res.StatusCode == http.StatusUnauthorized && attempt == 0:
			s := mirror.Load()
			if s == nil {
				s = &MirrorSettings{}
			}
			t, err := hubLogin(ctx, res.Header.Get("Www-Authenticate"), "repository:"+hub+":pull", *s)
			if err != nil {
				return nil, err
			}
			mirrorTokens.Store(hub, t)
		case res.StatusCode == http.StatusUnauthorized, res.StatusCode == http.StatusForbidden, res.StatusCode == http.StatusNotFound:
			return nil, errHubMissing // Docker Hub answers 401 for repositories that do not exist
		case res.StatusCode == http.StatusTooManyRequests:
			return nil, errHubLimit
		default:
			return nil, fmt.Errorf("Docker Hub answered %s", res.Status)
		}
	}
}

var challengeField = regexp.MustCompile(`(\w+)="([^"]*)"`)

// hubLogin gets a token from the address named in a Www-Authenticate header.
func hubLogin(ctx context.Context, challenge, scope string, s MirrorSettings) (hubToken, error) {
	fields := map[string]string{}
	for _, m := range challengeField.FindAllStringSubmatch(challenge, -1) {
		fields[m[1]] = m[2]
	}
	realm, err := url.Parse(fields["realm"])
	upstream, _ := url.Parse(mirrorUpstream)
	// The account goes to this address, so it has to be Docker's.
	if err != nil || !(realm.Host == upstream.Host || realm.Scheme == "https" && strings.HasSuffix(realm.Host, ".docker.io")) {
		return hubToken{}, errors.New("Docker Hub named an unknown address to log in at")
	}
	q := url.Values{"service": {fields["service"]}}
	if scope != "" {
		q.Set("scope", scope)
	}
	realm.RawQuery = q.Encode()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return hubToken{}, err
	}
	if s.Username != "" {
		req.SetBasicAuth(s.Username, s.Password)
	}
	res, err := mirrorClient.Do(req)
	if err != nil {
		return hubToken{}, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusTooManyRequests:
		return hubToken{}, errHubLimit
	case res.StatusCode == http.StatusUnauthorized && s.Username != "":
		return hubToken{}, ErrMirrorLogin
	case res.StatusCode != http.StatusOK:
		return hubToken{}, fmt.Errorf("Docker Hub's login answered %s", res.Status)
	}
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&t); err != nil {
		return hubToken{}, err
	}
	if t.Token == "" {
		t.Token = t.AccessToken
	}
	if t.Token == "" {
		return hubToken{}, errors.New("Docker Hub's login sent no token")
	}
	return hubToken{t.Token, time.Now().Add(time.Duration(max(t.ExpiresIn, 60))*time.Second - 15*time.Second)}, nil
}

func checkHubLogin(ctx context.Context, s MirrorSettings) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mirrorUpstream+"/v2/", nil)
	if err != nil {
		return err
	}
	res, err := mirrorClient.Do(req)
	if err == nil {
		res.Body.Close()
		_, err = hubLogin(ctx, res.Header.Get("Www-Authenticate"), "", s)
	}
	if err != nil && !errors.Is(err, ErrMirrorLogin) {
		log.Printf("[MIRROR] Checking the account: %v", err)
		return &InvalidError{"Docker Hub could not be reached to check the account. Try again"}
	}
	return err
}
