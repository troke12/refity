package registry

import (
	"context"
	"crypto/rand"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"refity/backend/internal/database"
)

// Access tokens are passwords for machines: docker login with any user name and the token as password.
// They are not accounts. A token may pull, or pull and push, in the repositories its patterns match; it
// can never delete and never opens the web UI.

// TokenPrefix starts every access token, so that secret scanners and people recognise one.
const TokenPrefix = "rft_"

// tokenUseInterval is how exact last_used_at is; writing it on every request would be a write per layer.
const tokenUseInterval = time.Minute

var tokenUsed sync.Map // token id -> time.Time of the last note

// NewTokenSecret returns a new random token.
func NewTokenSecret() string { return TokenPrefix + rand.Text() + rand.Text() }

// MatchesRepository reports whether one of the patterns covers repo. "*" is everything; in any other
// pattern a star stays within its part of the name, so ochi/* is every repository of the group ochi.
func MatchesRepository(patterns []string, repo string) bool {
	for _, p := range patterns {
		if p == "*" {
			return true
		}
		if ok, _ := path.Match(p, repo); ok {
			return true
		}
	}
	return false
}

// ValidPattern reports whether p can be used with MatchesRepository.
func ValidPattern(p string) bool {
	_, err := path.Match(p, "")
	return err == nil && p != "" && len(p) <= 256 && !strings.ContainsAny(p, " \t\r\n")
}

func findToken(secret string) (database.AccessToken, bool) {
	if !strings.HasPrefix(secret, TokenPrefix) {
		return database.AccessToken{}, false
	}
	t, err := db.FindAccessToken(secret)
	if err != nil || (t.ExpiresAt != nil && !t.ExpiresAt.After(time.Now())) {
		return database.AccessToken{}, false
	}
	return t, true
}

func noteTokenUse(t database.AccessToken, ip string) {
	now := time.Now()
	last, seen := tokenUsed.Load(t.ID)
	if seen && now.Sub(last.(time.Time)) < tokenUseInterval {
		return
	}
	tokenUsed.Store(t.ID, now)
	if err := db.TokenUsed(t.ID, ip, now); err != nil {
		log.Printf("[AUTH] Noting the use of token %s: %v", t.Name, err)
	}
}

// requestRepositories returns every repository name a /v2/ path can be read as. The handlers cut the name
// off at different markers depending on method and path, so a token needs access to all of them.
func requestRepositories(urlPath string) []string {
	p := strings.TrimPrefix(urlPath, "/v2/")
	var names []string
	for _, marker := range []string{"/blobs/", "/manifests/", "/signatures/", "/tags/list"} {
		for i := strings.Index(p, marker); i >= 0; {
			names = append(names, strings.Trim(p[:i], "/"))
			next := strings.Index(p[i+1:], marker)
			if next < 0 {
				break
			}
			i += 1 + next
		}
	}
	return names
}

// authorizeToken returns why t may not make this request, or "".
func authorizeToken(t database.AccessToken, r *http.Request) string {
	if r.Method == http.MethodDelete {
		return "access tokens cannot delete"
	}
	if isWriteRequest(r) && !t.CanPush {
		return "this access token may only pull"
	}
	for _, name := range requestRepositories(r.URL.Path) {
		if !MatchesRepository(t.Repositories, name) {
			return "this access token has no access to " + name
		}
	}
	return ""
}

type tokenScopeKey struct{}

// visible reports whether the caller of ctx may know that repo exists.
func visible(ctx context.Context, repo string) bool {
	patterns, limited := ctx.Value(tokenScopeKey{}).([]string)
	return !limited || MatchesRepository(patterns, repo)
}
