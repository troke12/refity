package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"refity/backend/internal/database"
)

// TagPolicy holds the rules an admin sets for tags. Patterns are shell-style: prod-*, v?.0, latest.
type TagPolicy struct {
	// KeepLast: a cleanup keeps this many most recently pushed images per repository and removes older
	// ones with their tags. 0 keeps everything.
	KeepLast int `json:"keep_last"`
	// ProtectedTags are never removed by a cleanup.
	ProtectedTags []string `json:"protected_tags"`
	// ExcludedRepositories (group/repo) are not subject to KeepLast.
	ExcludedRepositories []string `json:"excluded_repositories"`
	// ImmutableTags cannot be pushed again with other content, nor deleted.
	ImmutableTags []string `json:"immutable_tags"`
	// KeepPulledDays: a cleanup leaves images alone that were pulled within this many days. 0 ignores pulls.
	KeepPulledDays int `json:"keep_pulled_days"`
	// unusedOnly: age and pulls alone decide, see policyFor.
	unusedOnly bool
}

const (
	tagPolicyKey     = "tag_policy"
	maxKeepLast      = 10000
	maxPolicyEntries = 100
	maxPulledDays    = 3650
)

// ErrTagImmutable: the tag rules forbid changing or deleting this tag.
var ErrTagImmutable = errors.New("tag is immutable")

func defaultTagPolicy() TagPolicy {
	return TagPolicy{ProtectedTags: []string{"latest"}, ExcludedRepositories: []string{}, ImmutableTags: []string{}}
}

// loadTagPolicy never falls back to defaults on an error: that would silently drop a protection.
func loadTagPolicy(d *database.Database) (TagPolicy, error) {
	p := defaultTagPolicy()
	if d == nil {
		return p, nil
	}
	v, ok, err := d.GetSetting(tagPolicyKey)
	if err != nil || !ok {
		return p, err
	}
	p = TagPolicy{}
	if err := json.Unmarshal([]byte(v), &p); err != nil {
		return p, fmt.Errorf("stored tag policy: %w", err)
	}
	return p, p.normalize()
}

// normalize trims and checks the policy.
func (p *TagPolicy) normalize() error {
	if p.KeepLast < 0 || p.KeepLast > maxKeepLast {
		return fmt.Errorf("keep_last must be between 0 (keep everything) and %d", maxKeepLast)
	}
	if p.KeepPulledDays < 0 || p.KeepPulledDays > maxPulledDays {
		return fmt.Errorf("keep_pulled_days must be between 0 (off) and %d", maxPulledDays)
	}
	for _, list := range []*[]string{&p.ProtectedTags, &p.ExcludedRepositories, &p.ImmutableTags} {
		out := []string{}
		for _, s := range *list {
			if s = strings.TrimSpace(s); s == "" {
				continue
			}
			if _, err := path.Match(s, "x"); err != nil || len(s) > 255 {
				return fmt.Errorf("invalid pattern %q", s)
			}
			out = append(out, s)
		}
		if len(out) > maxPolicyEntries {
			return fmt.Errorf("at most %d patterns per list", maxPolicyEntries)
		}
		*list = out
	}
	return nil
}

func matchesAny(patterns []string, name string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

// recentlyPulled reports whether one of the digests was pulled within the last KeepPulledDays.
func (p TagPolicy) recentlyPulled(pulls map[string]database.Pull, digests ...string) bool {
	if p.KeepPulledDays <= 0 {
		return false
	}
	last := PullsOf(pulls, digests...).LastAt
	return time.Since(last) < time.Duration(p.KeepPulledDays)*24*time.Hour
}

func (p TagPolicy) immutable(tag string) bool { return matchesAny(p.ImmutableTags, tag) }

// checkDeletable refuses a delete that would remove an immutable tag.
func checkDeletable(d *database.Database, tags ...string) error {
	p, err := loadTagPolicy(d)
	if err != nil {
		return err
	}
	for _, tag := range tags {
		if p.immutable(tag) {
			return fmt.Errorf("%w: %s", ErrTagImmutable, tag)
		}
	}
	return nil
}

// lockImmutableTag guards a push. For an immutable tag it returns with a lock held, so that of two
// first pushes only one wins, and fails with ErrTagImmutable if the tag already has other content.
func lockImmutableTag(ctx context.Context, d *database.Database, repo, tag, digest string) (unlock func(), err error) {
	p, err := loadTagPolicy(d)
	if err != nil {
		return nil, err
	}
	if !p.immutable(tag) {
		return func() {}, nil
	}
	remotePath := manifestPathOf(repo, tag)
	l := pathLock(remotePath + "#push") // not the path lock itself: storing the manifest takes that one
	l.Lock()
	data, err := readManifest(ctx, remotePath)
	if err == nil && !manifestHasDigest(data, digest) {
		err = fmt.Errorf("%w: %s already exists with other content", ErrTagImmutable, tag)
	}
	if err != nil && !isNotFound(err) {
		l.Unlock()
		return nil, err
	}
	return l.Unlock, nil
}

// expiredImage is an image KeepLast no longer covers, with the tags that lead to it.
type expiredImage struct {
	digests [2]string
	tags    []string
	content []byte
}

// releases returns every manifest that goes with the image unless something else needs it.
func (im *expiredImage) releases() []string {
	return append(childManifests(im.content), im.digests[:]...)
}

// expired applies KeepLast to one repository. tags is what storage has. The database only contributes
// push times: an image with a tag whose time is not known for sure is kept and does not count.
// Images that pulled says are still in use stay too, but take one of the KeepLast places like any other.
func (p TagPolicy) expired(repo string, tags map[string][]byte, rows []*database.Image, now time.Time, pulled func(digests ...string) bool) []*expiredImage {
	minAge := gcMinAge
	if p.unusedOnly {
		if p.KeepPulledDays <= 0 {
			return nil
		}
		minAge = max(minAge, time.Duration(p.KeepPulledDays)*24*time.Hour)
	} else if p.KeepLast <= 0 || matchesAny(p.ExcludedRepositories, repo) {
		return nil
	}
	rowOf := map[string]*database.Image{}
	unsure := map[string]bool{} // digests the database still has a tag for that storage lacks
	for _, r := range rows {
		rowOf[r.Tag] = r
		if _, ok := tags[r.Tag]; !ok {
			unsure[r.Digest] = true
		}
	}
	type image struct {
		expiredImage
		pushed        time.Time
		kept, unknown bool
	}
	byDigest := map[string]*image{}
	for tag, data := range tags {
		v := manifestDigests(data)
		im := byDigest[v[1]]
		if im == nil {
			im = &image{expiredImage: expiredImage{digests: v, content: data}}
			byDigest[v[1]] = im
		}
		im.tags = append(im.tags, tag)
		if v[0] != v[1] { // the original form, when another tag holds the rewritten one
			im.digests, im.content = v, data
		}
		if matchesAny(p.ProtectedTags, tag) || p.immutable(tag) {
			im.kept = true
		}
		row := rowOf[tag]
		if row == nil || (row.Digest != v[0] && row.Digest != v[1]) || unsure[v[0]] || unsure[v[1]] {
			im.unknown = true
			continue
		}
		if row.CreatedAt.After(im.pushed) {
			im.pushed = row.CreatedAt
		}
	}
	var ranked []*image
	for _, im := range byDigest {
		if !im.unknown {
			sort.Strings(im.tags)
			ranked = append(ranked, im)
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if !ranked[i].pushed.Equal(ranked[j].pushed) {
			return ranked[i].pushed.After(ranked[j].pushed)
		}
		return ranked[i].tags[0] > ranked[j].tags[0]
	})
	var out []*expiredImage
	for i, im := range ranked {
		if i >= p.KeepLast && !im.kept && now.Sub(im.pushed) >= minAge && !pulled(im.releases()...) {
			out = append(out, &im.expiredImage)
		}
	}
	return out
}

// removeExpired deletes the tags of an expired image. It reports false, and leaves the rest, when
// somebody pushed the image again in the meantime.
func removeExpired(ctx context.Context, d *database.Database, repo string, im *expiredImage) (removed []string, gone bool, err error) {
	unchanged := func(data []byte) bool {
		for _, v := range im.digests {
			if recentlyTouched(manifestPathOf(repo, v)) {
				return false
			}
		}
		v := manifestDigests(data)
		return v[1] == im.digests[1]
	}
	// Before the tags go: interrupted half way, the rest is still collected by a later run.
	if err := d.MarkReleased(repo, im.releases()); err != nil {
		return nil, false, err
	}
	gone = true
	for _, tag := range im.tags {
		p := manifestPathOf(repo, tag)
		ok, err := removeManifestFile(ctx, p, unchanged, func() error { return forgetTag(d, repo, tag) })
		if err != nil {
			return removed, false, err
		}
		if ok {
			removed = append(removed, tag)
		} else {
			gone = false
		}
	}
	if !gone {
		return removed, false, d.ClearReleased(repo, im.releases())
	}
	return removed, true, nil
}

// TagPolicyHandler serves /api/maintenance/tag-policy: GET reads the rules, PUT replaces them.
func TagPolicyHandler(d *database.Database) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var p TagPolicy
		var err error
		switch r.Method {
		case http.MethodGet:
			p, err = loadTagPolicy(d)
		case http.MethodPut:
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&p) != nil {
				registryError(w, "UNSUPPORTED", "invalid JSON", http.StatusBadRequest)
				return
			}
			if verr := p.normalize(); verr != nil {
				registryError(w, "UNSUPPORTED", verr.Error(), http.StatusBadRequest)
				return
			}
			var b []byte
			if b, err = json.Marshal(p); err == nil {
				err = d.SetSetting(tagPolicyKey, string(b))
			}
			if err == nil {
				log.Printf("[POLICY] Tag rules changed: %s", b)
				Record(r.Context(), d, Event{Action: ActionChangeSetting, Target: "tag rules"})
			}
		default:
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err != nil {
			log.Printf("[POLICY] %v", err)
			registryError(w, "UNKNOWN", "the tag rules could not be read or saved", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(p)
	}
}
