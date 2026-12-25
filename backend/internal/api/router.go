package api

import (
	"net/http"
	"strings"
	"refity/backend/internal/auth"
	"refity/backend/internal/config"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp"
	"refity/backend/internal/registry"
)

type APIRouter struct {
	apiHandler  *APIHandler
	authHandler *AuthHandler
}

func NewAPIRouter(sftpDriver sftp.StorageDriver, db *database.Database, cfg *config.Config) *APIRouter {
	return &APIRouter{
		apiHandler:  NewAPIHandler(sftpDriver, db, cfg),
		authHandler: NewAuthHandler(db),
	}
}

// InvalidateDashboardCache forwards to the API handler so registry can invalidate after push.
func (r *APIRouter) InvalidateDashboardCache() {
	r.apiHandler.InvalidateDashboardCache()
}

func (r *APIRouter) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Path

	// Login is the only route without a token.
	if path == "/api/auth/login" && req.Method == http.MethodPost {
		r.authHandler.LoginHandler(w, req)
		return
	}

	if path == "/api/auth/logout" && req.Method == http.MethodPost {
		auth.JWTMiddleware(http.HandlerFunc(r.authHandler.LogoutHandler)).ServeHTTP(w, req)
		return
	}

	// The scanner is a container with an access token of its own; no other token opens anything in /api/.
	if strings.HasPrefix(path, "/api/scanner/") {
		r.apiHandler.ScannerHandler(w, req)
		return
	}

	// Protected routes (require JWT)
	if path == "/api/auth/me" && req.Method == http.MethodGet {
		auth.JWTMiddleware(http.HandlerFunc(r.authHandler.MeHandler)).ServeHTTP(w, req)
		return
	}

	if path == "/api/auth/password" && req.Method == http.MethodPut {
		auth.JWTMiddleware(http.HandlerFunc(r.authHandler.ChangePasswordHandler)).ServeHTTP(w, req)
		return
	}

	if path == "/api/dashboard" && req.Method == http.MethodGet {
		auth.JWTMiddleware(http.HandlerFunc(r.apiHandler.DashboardHandler)).ServeHTTP(w, req)
		return
	}

	if path == "/api/ftp/usage" && req.Method == http.MethodGet {
		auth.JWTMiddleware(http.HandlerFunc(r.apiHandler.FTPUsageHandler)).ServeHTTP(w, req)
		return
	}

	// Groups routes (require JWT)
	if path == "/api/groups" {
		if req.Method == http.MethodGet {
			auth.JWTMiddleware(http.HandlerFunc(r.apiHandler.GetGroupsHandler)).ServeHTTP(w, req)
			return
		}
		if req.Method == http.MethodPost {
			auth.AdminMiddleware(http.HandlerFunc(r.apiHandler.CreateGroupHandler)).ServeHTTP(w, req)
			return
		}
	}

	if strings.HasPrefix(path, "/api/groups/") && req.Method == http.MethodDelete {
		auth.AdminMiddleware(http.HandlerFunc(r.apiHandler.DeleteGroupHandler)).ServeHTTP(w, req)
		return
	}

	// Group repositories routes (require JWT)
	if strings.HasPrefix(path, "/api/groups/") && strings.HasSuffix(path, "/repositories") && req.Method == http.MethodGet {
		auth.JWTMiddleware(http.HandlerFunc(r.apiHandler.GetRepositoriesByGroupHandler)).ServeHTTP(w, req)
		return
	}

	// Repository tags routes (require JWT)
	if strings.HasPrefix(path, "/api/groups/") && strings.HasSuffix(path, "/tags") && req.Method == http.MethodGet {
		auth.JWTMiddleware(http.HandlerFunc(r.apiHandler.GetTagsByRepositoryHandler)).ServeHTTP(w, req)
		return
	}

	// Repository routes (require JWT) - for backward compatibility and create/delete
	if strings.HasPrefix(path, "/api/repositories") {
		// Check if it's a specific repository endpoint
		repoPath := strings.TrimPrefix(path, "/api/repositories")
		if repoPath == "" {
			// POST /api/repositories (create)
			if req.Method == http.MethodPost {
				auth.AdminMiddleware(http.HandlerFunc(r.apiHandler.CreateRepositoryHandler)).ServeHTTP(w, req)
				return
			}
		} else if strings.Contains(repoPath, "/tags/") && req.Method == http.MethodDelete {
			// DELETE /api/repositories/{repo}/tags/{tag}
			auth.AdminMiddleware(http.HandlerFunc(r.apiHandler.DeleteTagHandler)).ServeHTTP(w, req)
			return
		} else if strings.Contains(repoPath, "/tags/") && req.Method == http.MethodPut {
			// PUT /api/repositories/{repo}/tags/{tag}
			auth.AdminMiddleware(http.HandlerFunc(r.apiHandler.MoveTagHandler)).ServeHTTP(w, req)
			return
		} else if strings.HasSuffix(repoPath, "/scan") && strings.Contains(repoPath, "/images/") && req.Method == http.MethodPost {
			// POST /api/repositories/{repo}/images/{tag or digest}/scan
			auth.AdminMiddleware(http.HandlerFunc(r.apiHandler.ScanImageHandler)).ServeHTTP(w, req)
			return
		} else if strings.Contains(repoPath, "/images/") && req.Method == http.MethodGet {
			// GET /api/repositories/{repo}/images/{tag or digest}
			auth.JWTMiddleware(http.HandlerFunc(r.apiHandler.ImageHandler)).ServeHTTP(w, req)
			return
		} else if strings.Contains(repoPath, "/artifacts/") && req.Method == http.MethodDelete {
			// DELETE /api/repositories/{repo}/artifacts/{digest}
			auth.AdminMiddleware(http.HandlerFunc(r.apiHandler.DeleteArtifactHandler)).ServeHTTP(w, req)
			return
		} else if req.Method == http.MethodDelete {
			// DELETE /api/repositories/{repo}
			auth.AdminMiddleware(http.HandlerFunc(r.apiHandler.DeleteRepositoryHandler)).ServeHTTP(w, req)
			return
		}
	}

	// Storage audit (admin only): verifies remote digest blobs and removes mismatches. Long-running, so
	// it is deliberately not on any push or pull path.
	if path == "/api/maintenance/audit-blobs" {
		auth.AdminMiddleware(http.HandlerFunc(registry.AuditCorruptBlobsHandler)).ServeHTTP(w, req)
		return
	}

	// Tag sync (admin only): reports, and with ?apply=true repairs, tags missing from the database.
	if path == "/api/maintenance/sync-tags" {
		auth.AdminMiddleware(registry.SyncTagsHandler(r.apiHandler.db, r.apiHandler.InvalidateDashboardCache)).ServeHTTP(w, req)
		return
	}

	// Garbage collection (admin only): GET is the status, POST starts a run (report-only by default).
	if path == "/api/maintenance/gc" {
		auth.AdminMiddleware(registry.GCHandler(r.apiHandler.db)).ServeHTTP(w, req)
		return
	}

	if path == "/api/maintenance/gc/schedule" {
		auth.AdminMiddleware(registry.GCScheduleHandler(r.apiHandler.db)).ServeHTTP(w, req)
		return
	}

	if path == "/api/maintenance/tag-policy" {
		auth.AdminMiddleware(registry.TagPolicyHandler(r.apiHandler.db)).ServeHTTP(w, req)
		return
	}

	for _, route := range []struct {
		path    string
		handler http.HandlerFunc
	}{
		{"/api/users", r.apiHandler.UsersHandler},
		{"/api/users/", r.apiHandler.UserHandler},
		{"/api/tokens", r.apiHandler.TokensHandler},
		{"/api/tokens/", r.apiHandler.TokenHandler},
		{"/api/activity", r.apiHandler.ActivityHandler},
		{"/api/webhooks", r.apiHandler.WebhooksHandler},
		{"/api/webhooks/", r.apiHandler.WebhookHandler},
		{"/api/trash", r.apiHandler.TrashHandler},
		{"/api/trash/", r.apiHandler.TrashItemHandler},
		{"/api/vulnerabilities", r.apiHandler.VulnerabilitiesHandler},
		{"/api/vulnerabilities/token", r.apiHandler.ScannerTokenHandler},
		{"/api/maintenance/copy", r.apiHandler.CopyHandler},
		{"/api/maintenance/docker-hub", r.apiHandler.DockerHubHandler},
		{"/api/maintenance/backups", r.apiHandler.BackupsHandler},
		{"/api/maintenance/backups/", r.apiHandler.BackupsHandler},
	} {
		if path == route.path || strings.HasSuffix(route.path, "/") && strings.HasPrefix(path, route.path) {
			auth.AdminMiddleware(route.handler).ServeHTTP(w, req)
			return
		}
	}

	// 404 for unknown routes
	http.NotFound(w, req)
}

