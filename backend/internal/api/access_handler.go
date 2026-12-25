package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"refity/backend/internal/auth"
	"refity/backend/internal/database"
	"refity/backend/internal/registry"
)

// A name is also a docker login user name, which cannot contain a colon.
var accountName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._@-]{0,63}$`)

const (
	accountNameHelp = "use letters, digits, '.', '_', '@' or '-', at most 64"
	maxTokenDays    = 3650
	maxPatterns     = 100
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"success": false, "message": message})
}

// failWith maps the errors of the lower layers to an answer.
func failWith(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, database.ErrNotFound), errors.Is(err, registry.ErrManifestNotFound):
		fail(w, http.StatusNotFound, "Not found")
	case errors.Is(err, database.ErrNameTaken), errors.Is(err, database.ErrLastAdmin), errors.Is(err, registry.ErrTagImmutable),
		errors.Is(err, registry.ErrUploadsPending), errors.Is(err, registry.ErrTrashGone), errors.Is(err, registry.ErrIncomplete),
		errors.Is(err, registry.ErrTagTaken), errors.Is(err, registry.ErrBackupRunning), errors.Is(err, registry.ErrManifestInUse), errors.Is(err, registry.ErrMirrorReadOnly),
		errors.Is(err, registry.ErrCopyRunning), errors.Is(err, registry.ErrCopyOff),
		errors.Is(err, registry.ErrNoScanner), errors.Is(err, registry.ErrScanUnknown):
		fail(w, http.StatusConflict, sentence(err.Error()))
	case errors.Is(err, registry.ErrStorage):
		log.Printf("[API] %s: %v", what, err)
		fail(w, http.StatusServiceUnavailable, sentence(registry.ErrStorage.Error()))
	default:
		log.Printf("[API] %s failed: %v", what, err)
		fail(w, http.StatusInternalServerError, "Something went wrong, the server log has the details")
	}
}

func sentence(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// readJSON decodes a request body, or answers 400.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		fail(w, http.StatusBadRequest, "Invalid JSON")
		return false
	}
	return true
}

// pathID returns the number after prefix, or answers 404.
func pathID(w http.ResponseWriter, r *http.Request, prefix, suffix string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix), suffix), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusNotFound, "Not found")
		return 0, false
	}
	return id, true
}

// cleanPatterns checks a list of repository patterns.
func cleanPatterns(list []string) ([]string, error) {
	out := []string{}
	for _, p := range list {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if !registry.ValidPattern(p) {
			return nil, fmt.Errorf("Invalid pattern %q", p)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("Name at least one repository, or * for all of them")
	}
	if len(out) > maxPatterns {
		return nil, fmt.Errorf("At most %d patterns", maxPatterns)
	}
	return out, nil
}

func validRole(role string) bool { return role == "admin" || role == "user" }

func (h *APIHandler) record(r *http.Request, e registry.Event) { registry.Record(r.Context(), h.db, e) }

// UsersHandler serves /api/users: GET lists the accounts, POST creates one.
func (h *APIHandler) UsersHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		users, err := h.db.GetAllUsers()
		if err != nil {
			failWith(w, "listing users", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": users})
	case http.MethodPost:
		var req struct{ Username, Password, Role string }
		if !readJSON(w, r, &req) {
			return
		}
		if !accountName.MatchString(req.Username) {
			fail(w, http.StatusBadRequest, "Invalid user name: "+accountNameHelp)
			return
		}
		if !validRole(req.Role) {
			fail(w, http.StatusBadRequest, "Role must be admin or user")
			return
		}
		if err := auth.ValidateNewPassword(req.Password); err != nil {
			fail(w, http.StatusBadRequest, sentence(err.Error()))
			return
		}
		if _, err := h.db.GetUserByUsername(req.Username); err == nil {
			failWith(w, "", database.ErrNameTaken)
			return
		}
		user, err := h.db.CreateUser(req.Username, req.Password, req.Role)
		if err != nil {
			failWith(w, "creating a user", err)
			return
		}
		h.record(r, registry.Event{Action: registry.ActionCreateUser, Target: req.Username, Detail: "role " + req.Role})
		writeJSON(w, http.StatusCreated, user)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// UserHandler serves /api/users/{id}: PUT sets the role or a new password, DELETE removes the account.
func (h *APIHandler) UserHandler(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "/api/users/", "")
	if !ok {
		return
	}
	user, err := h.db.GetUserByID(id)
	if err != nil {
		fail(w, http.StatusNotFound, "Not found")
		return
	}
	self, _, _ := auth.GetUserFromRequest(r)
	switch r.Method {
	case http.MethodPut:
		var req struct{ Role, Password string }
		if !readJSON(w, r, &req) {
			return
		}
		// Everything is checked before anything is changed.
		if req.Role != "" && !validRole(req.Role) {
			fail(w, http.StatusBadRequest, "Role must be admin or user")
			return
		}
		if req.Password != "" {
			if id == self {
				fail(w, http.StatusConflict, "Change your own password on the Account page")
				return
			}
			if err := auth.ValidateNewPassword(req.Password); err != nil {
				fail(w, http.StatusBadRequest, sentence(err.Error()))
				return
			}
		}
		if req.Role != "" && req.Role != user.Role {
			if err := h.db.SetUserRole(id, req.Role); err != nil {
				failWith(w, "changing a role", err)
				return
			}
			h.record(r, registry.Event{Action: registry.ActionChangeUser, Target: user.Username, Detail: "role " + req.Role})
		}
		if req.Password != "" {
			hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
			if err == nil {
				err = h.db.UpdateUserPassword(id, string(hash))
			}
			if err != nil {
				failWith(w, "setting a password", err)
				return
			}
			h.record(r, registry.Event{Action: registry.ActionChangeUser, Target: user.Username, Detail: "new password"})
		}
	case http.MethodDelete:
		if id == self {
			fail(w, http.StatusConflict, "You cannot delete your own account")
			return
		}
		if err := h.db.RemoveUser(id); err != nil {
			failWith(w, "deleting a user", err)
			return
		}
		h.record(r, registry.Event{Action: registry.ActionDeleteUser, Target: user.Username})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// TokensHandler serves /api/tokens: GET lists the access tokens, POST creates one and returns its secret,
// which cannot be read again.
func (h *APIHandler) TokensHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		tokens, err := h.db.AccessTokens()
		if err != nil {
			failWith(w, "listing tokens", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
	case http.MethodPost:
		var req struct {
			Name         string   `json:"name"`
			CanPush      bool     `json:"can_push"`
			Repositories []string `json:"repositories"`
			ExpiresDays  int      `json:"expires_days"`
		}
		if !readJSON(w, r, &req) {
			return
		}
		if !accountName.MatchString(req.Name) {
			fail(w, http.StatusBadRequest, "Invalid name: "+accountNameHelp)
			return
		}
		patterns, err := cleanPatterns(req.Repositories)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.ExpiresDays < 0 || req.ExpiresDays > maxTokenDays {
			fail(w, http.StatusBadRequest, fmt.Sprintf("Validity must be between 0 (no end) and %d days", maxTokenDays))
			return
		}
		_, username, _ := auth.GetUserFromRequest(r)
		t := database.AccessToken{Name: req.Name, CanPush: req.CanPush, Repositories: patterns, CreatedBy: username}
		if req.ExpiresDays > 0 {
			end := time.Now().AddDate(0, 0, req.ExpiresDays)
			t.ExpiresAt = &end
		}
		secret := registry.NewTokenSecret()
		if t, err = h.db.CreateAccessToken(t, secret); err != nil {
			failWith(w, "creating a token", err)
			return
		}
		rights := "pull"
		if t.CanPush {
			rights = "push and pull"
		}
		h.record(r, registry.Event{Action: registry.ActionCreateToken, Target: t.Name, Detail: rights + " in " + strings.Join(patterns, ", ")})
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, map[string]any{"token": t, "secret": secret})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// TokenHandler serves DELETE /api/tokens/{id}, which revokes a token at once.
func (h *APIHandler) TokenHandler(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "/api/tokens/", "")
	if !ok {
		return
	}
	if r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name, err := h.db.DeleteAccessToken(id)
	if err != nil {
		failWith(w, "revoking a token", err)
		return
	}
	h.record(r, registry.Event{Action: registry.ActionRevokeToken, Target: name})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
