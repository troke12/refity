package registry

import (
	"context"
	"log"
	"net/http"
	"refity/backend/internal/auth"
	"refity/backend/internal/config"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/local"
	"refity/backend/internal/driver/sftp"
	"refity/backend/internal/netutil"
	"refity/backend/internal/ratelimit"
	"strings"
	"time"
)

var (
	localDriver  local.StorageDriver
	sftpDriver   sftp.StorageDriver
	db           *database.Database
	cfg          *config.Config
	onImageSaved func() // optional callback to e.g. invalidate dashboard cache

	// registryAuthLimiter counts failed registry logins per client address.
	registryAuthLimiter = ratelimit.New(20, 5*time.Minute)
)

func unauthorized(w http.ResponseWriter, message string) {
	w.Header().Set("Www-Authenticate", `Basic realm="Refity Registry"`)
	registryError(w, "UNAUTHORIZED", message, http.StatusUnauthorized)
}

// isWriteRequest reports whether r can change what the registry stores. Besides the non-GET/HEAD
// methods this includes a GET on an upload URL, which commits the upload when it carries ?digest=.
func isWriteRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return true
	}
	return strings.Contains(r.URL.Path, "/blobs/uploads/")
}

// basicAuth authenticates every /v2/ request and authorizes it: any user may pull, only admins may
// push. Without the role check every account could push or overwrite any tag of any repository and
// create groups, which the web API reserves for admins. An access token takes the place of the
// password and has its own rights (see authorizeToken).
func basicAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := netutil.ClientIP(r)
		if !registryAuthLimiter.Allow(ip) {
			log.Printf("Registry auth rate limited for IP: %s", ip)
			w.Header().Set("Retry-After", "60")
			registryError(w, "TOOMANYREQUESTS", "too many failed auth attempts", http.StatusTooManyRequests)
			return
		}
		username, password, ok := r.BasicAuth()
		if !ok || db == nil {
			unauthorized(w, "authentication required")
			return
		}
		if t, ok := findToken(password); ok {
			if message := authorizeToken(t, r); message != "" {
				registryError(w, "DENIED", message, http.StatusForbidden)
				return
			}
			noteTokenUse(t, ip)
			ctx := auth.WithActor(r.Context(), auth.Actor{Name: t.Name, Kind: auth.ActorToken, IP: ip})
			ctx = context.WithValue(ctx, scannerKey{}, t.ID == scannerToken.Load())
			next(w, r.WithContext(context.WithValue(ctx, tokenScopeKey{}, []string(t.Repositories))))
			return
		}
		user, err := db.GetUserByUsername(username)
		found := err == nil
		hash := ""
		if found {
			hash = user.PasswordHash
		}
		if !auth.CheckPassword(hash, found, password) {
			registryAuthLimiter.Record(ip)
			unauthorized(w, "invalid credentials")
			return
		}
		if isWriteRequest(r) && user.Role != "admin" {
			registryError(w, "DENIED", "push requires an admin account", http.StatusForbidden)
			return
		}
		next(w, r.WithContext(auth.WithActor(r.Context(), auth.Actor{Name: user.Username, Kind: auth.ActorUser, IP: ip})))
	}
}

func NewRouterWithDeps(localD local.StorageDriver, sftpD sftp.StorageDriver, c *config.Config, database *database.Database, onSaved func()) http.Handler {
	localDriver = localD
	cfg = c
	onImageSaved = onSaved
	if sftpD != nil {
		sftpDriver = sftpD
	} else {
		pool, err := sftp.NewDriverPool(c, 4)
		if err != nil {
			panic("failed to init SFTP pool: " + err.Error())
		}
		sftpDriver = &sftp.PoolStorageDriver{Pool: pool}
	}
	if err := initStorage(c); err != nil {
		panic("failed to init upload spool / read cache: " + err.Error())
	}
	db = database
	tokenUsed.Clear() // keyed by id, which belongs to a database
	initMirror(database)
	initScan(database)
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/", mirrorPath(basicAuth(RegistryHandler)))
	return mux
}
