package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"refity/backend/internal/auth"
	"refity/backend/internal/database"
	"refity/backend/internal/registry"
)

// scannerTokenName is what its access token is called in the list of tokens.
const scannerTokenName = "vulnerability-scanner"

// ScannerHandler serves the scanner container. POST next answers "repository reference digest" as text, or
// 204 when nothing is due; POST result and POST failed take ?repository= and ?digest= from that answer.
func (h *APIHandler) ScannerHandler(w http.ResponseWriter, r *http.Request) {
	if !registry.ScannerRequest(r) {
		fail(w, http.StatusUnauthorized, "Not the token of the scanner")
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	repo, digest := r.URL.Query().Get("repository"), r.URL.Query().Get("digest")
	ctx := auth.WithActor(r.Context(), auth.Actor{Name: "Scanner", Kind: auth.ActorSystem})
	var err error
	switch strings.TrimPrefix(r.URL.Path, "/api/scanner/") {
	case "next":
		var job *registry.ScanJob
		if job, err = registry.NextScan(ctx, h.db); err == nil {
			if job == nil {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintf(w, "%s %s %s\n", job.Repository, job.Reference, job.Digest)
			return
		}
	case "result":
		err = registry.SaveScanReport(ctx, h.db, repo, digest, http.MaxBytesReader(w, r.Body, registry.MaxScanReport))
	case "failed":
		var message []byte
		if message, err = io.ReadAll(io.LimitReader(r.Body, 64<<10)); err == nil {
			err = registry.ScanFailed(h.db, repo, digest, string(message))
		}
	default:
		http.NotFound(w, r)
		return
	}
	var invalid *registry.InvalidError
	if errors.As(err, &invalid) {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		failWith(w, "scanning", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// VulnerabilitiesHandler serves /api/vulnerabilities: GET is the settings, the scanner's state and an
// overview, PUT saves the settings.
func (h *APIHandler) VulnerabilitiesHandler(w http.ResponseWriter, r *http.Request) {
	s, err := registry.LoadScanSettings(h.db)
	if err != nil {
		failWith(w, "reading the scan settings", err)
		return
	}
	switch r.Method {
	case http.MethodGet:
		images, err := registry.ScanOverview(h.db)
		if err != nil {
			failWith(w, "listing scans", err)
			return
		}
		tokens, err := h.db.AccessTokens()
		if err != nil {
			failWith(w, "listing tokens", err)
			return
		}
		hasToken := false
		for _, t := range tokens {
			hasToken = hasToken || t.ID == s.TokenID
		}
		writeJSON(w, http.StatusOK, map[string]any{"enabled": s.Enabled, "newest": s.Newest, "has_token": hasToken,
			"scanner_seen_at": registry.ScannerSeen(), "images": images})
	case http.MethodPut:
		next := s
		if !readJSON(w, r, &next) {
			return
		}
		next.TokenID = s.TokenID
		err := registry.SaveScanSettings(h.db, next)
		var invalid *registry.InvalidError
		if errors.As(err, &invalid) {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if err != nil {
			failWith(w, "saving the scan settings", err)
			return
		}
		detail := "off"
		if next.Enabled {
			detail = "on"
		}
		h.record(r, registry.Event{Action: registry.ActionChangeSetting, Target: "vulnerability scan", Detail: detail})
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// ScannerTokenHandler serves POST /api/vulnerabilities/token: a new token for the scanner, which replaces
// the one it had, and switches scanning on.
func (h *APIHandler) ScannerTokenHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s, err := registry.LoadScanSettings(h.db)
	if err != nil {
		failWith(w, "reading the scan settings", err)
		return
	}
	if s.TokenID != 0 {
		if _, err := h.db.DeleteAccessToken(s.TokenID); err != nil && !errors.Is(err, database.ErrNotFound) {
			failWith(w, "replacing the scanner's token", err)
			return
		}
	}
	_, username, _ := auth.GetUserFromRequest(r)
	secret := registry.NewTokenSecret()
	t, err := h.db.CreateAccessToken(database.AccessToken{Name: scannerTokenName, Repositories: []string{"*"}, CreatedBy: username}, secret)
	if err != nil {
		failWith(w, "creating the scanner's token", err)
		return
	}
	s.TokenID, s.Enabled = t.ID, true
	if err := registry.SaveScanSettings(h.db, s); err != nil {
		failWith(w, "saving the scan settings", err)
		return
	}
	h.record(r, registry.Event{Action: registry.ActionCreateToken, Target: t.Name, Detail: "pull everything"})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"secret": secret})
}

// ScanImageHandler serves POST /api/repositories/{repo}/images/{tag or digest}/scan.
func (h *APIHandler) ScanImageHandler(w http.ResponseWriter, r *http.Request) {
	repo, ref, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/repositories/"), "/scan"), "/images/")
	if !registry.ValidateRepoName(repo) || !registry.ValidateTag(ref) && !registry.ValidateDigest(ref) {
		fail(w, http.StatusBadRequest, "Invalid image")
		return
	}
	if err := registry.RequestScan(r.Context(), h.db, repo, ref); err != nil {
		failWith(w, "asking for a scan", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"success": true})
}
