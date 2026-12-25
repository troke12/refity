package api

import (
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"refity/backend/internal/auth"
	"refity/backend/internal/database"
	"refity/backend/internal/registry"
)

const activityPage = 50

// ActivityHandler serves GET /api/activity, newest first. ?before= continues after a line, ?action= takes
// a comma-separated list and ?q= searches names.
func (h *APIHandler) ActivityHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := database.ActivityFilter{Search: strings.TrimSpace(q.Get("q")), Limit: activityPage + 1}
	if v := q.Get("before"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			fail(w, http.StatusBadRequest, "Invalid position")
			return
		}
		f.Before = id
	}
	if v := q.Get("action"); v != "" {
		if f.Actions = strings.Split(v, ","); len(f.Actions) > 50 {
			fail(w, http.StatusBadRequest, "Too many actions")
			return
		}
	}
	list, err := h.db.ListActivity(f)
	if err != nil {
		failWith(w, "reading the history", err)
		return
	}
	more := len(list) > activityPage
	if more {
		list = list[:activityPage]
	}
	writeJSON(w, http.StatusOK, map[string]any{"activity": list, "more": more})
}

// webhookView is a webhook without its credentials. The path of a URL often is one (Discord, Slack).
type webhookView struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	Host         string     `json:"host"`
	Format       string     `json:"format"`
	HasSecret    bool       `json:"has_secret"`
	Events       []string   `json:"events"`
	Repositories []string   `json:"repositories"`
	Enabled      bool       `json:"enabled"`
	LastAt       *time.Time `json:"last_at"`
	LastError    string     `json:"last_error"`
}

func viewWebhook(h database.Webhook) webhookView {
	host := ""
	if u, err := url.Parse(h.URL); err == nil {
		host = u.Host
	}
	return webhookView{h.ID, h.Name, host, h.Format, h.Secret != "", h.Events, h.Repositories, h.Enabled, h.LastAt, h.LastError}
}

// WebhooksHandler serves /api/webhooks: GET lists them, POST creates one.
func (h *APIHandler) WebhooksHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		hooks, err := h.db.Webhooks()
		if err != nil {
			failWith(w, "listing webhooks", err)
			return
		}
		out := []webhookView{}
		for _, hook := range hooks {
			out = append(out, viewWebhook(hook))
		}
		writeJSON(w, http.StatusOK, map[string]any{"webhooks": out})
	case http.MethodPost:
		h.saveWebhook(w, r, database.Webhook{})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// saveWebhook applies the request to old. Fields for credentials that are left out keep their value.
func (h *APIHandler) saveWebhook(w http.ResponseWriter, r *http.Request, old database.Webhook) {
	var req struct {
		Name         string   `json:"name"`
		URL          string   `json:"url"`
		Format       string   `json:"format"`
		Secret       *string  `json:"secret"`
		Events       []string `json:"events"`
		Repositories []string `json:"repositories"`
		Enabled      bool     `json:"enabled"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	hook := old
	hook.Name, hook.Format, hook.Enabled = strings.TrimSpace(req.Name), req.Format, req.Enabled
	if hook.Name == "" || len(hook.Name) > 64 {
		fail(w, http.StatusBadRequest, "Give the webhook a name of at most 64 characters")
		return
	}
	if req.URL != "" {
		hook.URL = strings.TrimSpace(req.URL)
	}
	if err := registry.ValidateWebhookURL(hook.URL); err != nil {
		fail(w, http.StatusBadRequest, sentence(err.Error()))
		return
	}
	if hook.Format != "json" && hook.Format != "discord" && hook.Format != "slack" {
		fail(w, http.StatusBadRequest, "Format must be json, discord or slack")
		return
	}
	if req.Secret != nil {
		hook.Secret = *req.Secret
	}
	if len(hook.Secret) > 256 {
		fail(w, http.StatusBadRequest, "The secret is too long")
		return
	}
	hook.Events = nil
	for _, e := range req.Events {
		if !registry.ValidWebhookEvent(e) {
			fail(w, http.StatusBadRequest, "Unknown event "+strconv.Quote(e))
			return
		}
		hook.Events = append(hook.Events, e)
	}
	if len(hook.Events) == 0 {
		fail(w, http.StatusBadRequest, "Choose at least one event")
		return
	}
	patterns, err := cleanPatterns(req.Repositories)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	hook.Repositories = patterns
	id, err := h.db.SaveWebhook(hook)
	if err != nil {
		failWith(w, "saving a webhook", err)
		return
	}
	hook.ID = id
	h.record(r, registry.Event{Action: registry.ActionChangeSetting, Target: "webhook " + hook.Name})
	writeJSON(w, http.StatusOK, viewWebhook(hook))
}

// WebhookHandler serves /api/webhooks/{id} (PUT, DELETE) and POST /api/webhooks/{id}/test.
func (h *APIHandler) WebhookHandler(w http.ResponseWriter, r *http.Request) {
	test := strings.HasSuffix(r.URL.Path, "/test")
	id, ok := pathID(w, r, "/api/webhooks/", "/test")
	if !ok {
		return
	}
	hook, err := h.db.GetWebhook(id)
	if err != nil {
		failWith(w, "reading a webhook", err)
		return
	}
	switch {
	case test && r.Method == http.MethodPost:
		e := registry.Event{Action: "test", Detail: "Test message from Refity. This webhook works."}
		if err := registry.DeliverWebhook(r.Context(), h.db, hook, auth.ActorFrom(r.Context()), e, time.Now(), nil); err != nil {
			fail(w, http.StatusBadGateway, "Not delivered: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	case !test && r.Method == http.MethodPut:
		h.saveWebhook(w, r, hook)
	case !test && r.Method == http.MethodDelete:
		if err := h.db.DeleteWebhook(id); err != nil {
			failWith(w, "deleting a webhook", err)
			return
		}
		h.record(r, registry.Event{Action: registry.ActionChangeSetting, Target: "webhook " + hook.Name, Detail: "deleted"})
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// TrashHandler serves /api/trash: GET lists what can be restored, PUT sets how long, DELETE empties it.
func (h *APIHandler) TrashHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := h.db.ListTrash()
		if err != nil {
			failWith(w, "listing the trash", err)
			return
		}
		s, err := registry.LoadTrashSettings(h.db)
		if err != nil {
			failWith(w, "reading the trash settings", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "days": s.Days})
	case http.MethodPut:
		var s registry.TrashSettings
		if !readJSON(w, r, &s) {
			return
		}
		if err := registry.SaveTrashSettings(h.db, s); err != nil {
			fail(w, http.StatusBadRequest, sentence(err.Error()))
			return
		}
		h.record(r, registry.Event{Action: registry.ActionChangeSetting, Target: "trash", Detail: strconv.Itoa(s.Days) + " days"})
		writeJSON(w, http.StatusOK, s)
	case http.MethodDelete:
		if err := registry.PurgeTrash(h.db, 0); err != nil {
			failWith(w, "emptying the trash", err)
			return
		}
		h.record(r, registry.Event{Action: registry.ActionPurge, Detail: "emptied the trash"})
		writeJSON(w, http.StatusAccepted, map[string]any{"success": true})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// TrashItemHandler serves DELETE /api/trash/{id} and POST /api/trash/{id}/restore.
func (h *APIHandler) TrashItemHandler(w http.ResponseWriter, r *http.Request) {
	restore := strings.HasSuffix(r.URL.Path, "/restore")
	id, ok := pathID(w, r, "/api/trash/", "/restore")
	if !ok {
		return
	}
	switch {
	case restore && r.Method == http.MethodPost:
		res, err := registry.RestoreTrash(r.Context(), h.db, id)
		if errors.Is(err, database.ErrNameTaken) {
			fail(w, http.StatusConflict, "A repository with this name exists again. Delete it first.")
			return
		}
		if errors.Is(err, database.ErrNotFound) && res.Item.ID != 0 {
			fail(w, http.StatusConflict, "The repository of this image no longer exists")
			return
		}
		if err != nil {
			failWith(w, "restoring", err)
			return
		}
		h.InvalidateDashboardCache()
		h.record(r, registry.Event{Action: registry.ActionRestore, Repository: res.Item.Repository, Target: trashTarget(res.Item), Detail: res.Item.Kind})
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "skipped_tags": res.Skipped})
	case !restore && r.Method == http.MethodDelete:
		item, err := h.db.GetTrash(id)
		if err == nil {
			err = registry.PurgeTrash(h.db, id)
		}
		if err != nil {
			failWith(w, "deleting from the trash", err)
			return
		}
		h.record(r, registry.Event{Action: registry.ActionPurge, Repository: item.Repository, Target: trashTarget(item), Detail: item.Kind})
		writeJSON(w, http.StatusAccepted, map[string]any{"success": true})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func trashTarget(t database.TrashItem) string {
	switch {
	case t.Kind == database.TrashRepository:
		return ""
	case t.Kind == database.TrashTag && len(t.Tags) > 0:
		return t.Tags[0]
	}
	return t.Digest
}

// BackupsHandler serves /api/maintenance/backups: GET shows settings, last result and files, PUT changes
// the settings, POST makes a backup now. GET /api/maintenance/backups/{name} downloads one.
func (h *APIHandler) BackupsHandler(w http.ResponseWriter, r *http.Request) {
	if name, ok := strings.CutPrefix(r.URL.Path, "/api/maintenance/backups/"); ok {
		h.downloadBackup(w, r, name)
		return
	}
	switch r.Method {
	case http.MethodGet:
		s, err := registry.LoadBackupSettings(h.db)
		if err != nil {
			failWith(w, "reading the backup settings", err)
			return
		}
		last, err := registry.LoadBackupStatus(h.db)
		if err != nil {
			failWith(w, "reading the last backup", err)
			return
		}
		out := map[string]any{"settings": s, "last": last, "running": registry.BackupRunning(), "files": []any{}}
		// The rest is worth showing while the storage is away.
		if files, err := registry.StoredBackups(r.Context()); err != nil {
			log.Printf("[BACKUP] listing: %v", err)
			out["files_error"] = "The storage did not answer"
		} else {
			out["files"] = files
		}
		writeJSON(w, http.StatusOK, out)
	case http.MethodPut:
		var s registry.BackupSettings
		if !readJSON(w, r, &s) {
			return
		}
		if err := registry.SaveBackupSettings(h.db, s); err != nil {
			fail(w, http.StatusBadRequest, sentence(err.Error()))
			return
		}
		detail := "off"
		if s.Enabled {
			detail = "daily, keep " + strconv.Itoa(s.Keep)
		}
		h.record(r, registry.Event{Action: registry.ActionChangeSetting, Target: "backup", Detail: detail})
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	case http.MethodPost:
		if err := registry.StartBackup(auth.ActorFrom(r.Context()), h.db); err != nil {
			failWith(w, "starting a backup", err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"success": true})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *APIHandler) downloadBackup(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	f, err := registry.StoredBackup(r.Context(), name)
	if err != nil {
		fail(w, http.StatusNotFound, "This backup could not be read")
		return
	}
	defer f.Close()
	h.record(r, registry.Event{Action: registry.ActionBackup, Target: name, Detail: "downloaded"})
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	if _, err := io.Copy(w, f); err != nil {
		log.Printf("[BACKUP] download of %s: %v", name, err)
		panic(http.ErrAbortHandler) // the client must not take a part for the whole
	}
}

// ImageHandler serves GET /api/repositories/{repo}/images/{tag or digest}.
func (h *APIHandler) ImageHandler(w http.ResponseWriter, r *http.Request) {
	repo, ref, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/repositories/"), "/images/")
	if !registry.ValidateRepoName(repo) || (!registry.ValidateTag(ref) && !registry.ValidateDigest(ref)) {
		fail(w, http.StatusBadRequest, "Invalid image")
		return
	}
	info, err := registry.InspectImage(r.Context(), h.db, repo, ref)
	if err != nil {
		failWith(w, "reading an image", err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// MoveTagHandler serves PUT /api/repositories/{repo}/tags/{tag} with {"source": "tag or digest"}: the tag
// points at that image from now on.
func (h *APIHandler) MoveTagHandler(w http.ResponseWriter, r *http.Request) {
	repo, tag, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/repositories/"), "/tags/")
	var req struct {
		Source string `json:"source"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !registry.ValidateRepoName(repo) || !registry.ValidateTag(tag) {
		fail(w, http.StatusBadRequest, "Invalid tag name: use letters, digits, '.', '_' or '-', at most 128")
		return
	}
	if !registry.ValidateTag(req.Source) && !registry.ValidateDigest(req.Source) {
		fail(w, http.StatusBadRequest, "Invalid image")
		return
	}
	digest, err := registry.TagImage(r.Context(), h.db, repo, req.Source, tag)
	h.InvalidateDashboardCache()
	if err != nil {
		failWith(w, "moving a tag", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "digest": digest})
}

// DockerHubHandler serves /api/maintenance/docker-hub, the settings of the Docker Hub cache. The token of
// the account is never sent back; a PUT without one keeps it.
func (h *APIHandler) DockerHubHandler(w http.ResponseWriter, r *http.Request) {
	old, err := registry.LoadMirrorSettings(h.db)
	if err != nil {
		failWith(w, "reading the Docker Hub settings", err)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"enabled": old.Enabled, "group": old.Group, "username": old.Username,
			"has_password": old.Password != "", "unused_days": old.UnusedDays})
	case http.MethodPut:
		s := old
		s.Password = ""
		if !readJSON(w, r, &s) {
			return
		}
		s.Group, s.Username = strings.TrimSpace(s.Group), strings.TrimSpace(s.Username)
		if s.Password == "" && s.Username == old.Username {
			s.Password = old.Password
		}
		err := registry.SaveMirrorSettings(r.Context(), h.db, s)
		var invalid *registry.InvalidError
		if errors.As(err, &invalid) || errors.Is(err, registry.ErrMirrorLogin) {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if err != nil {
			failWith(w, "saving the Docker Hub settings", err)
			return
		}
		h.InvalidateDashboardCache()
		detail := "off"
		if s.Enabled {
			detail = "on, as group " + s.Group
		}
		h.record(r, registry.Event{Action: registry.ActionChangeSetting, Target: "Docker Hub cache", Detail: detail})
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// CopyHandler serves /api/maintenance/copy, the copy of everything on a second storage: GET is the settings
// and the progress, PUT saves the settings, POST starts a run and DELETE stops it. The password is never
// sent back; a PUT without one keeps it, unless the server changes.
func (h *APIHandler) CopyHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s, err := registry.LoadCopySettings(h.db)
		if err != nil {
			failWith(w, "reading the settings of the second copy", err)
			return
		}
		st, err := registry.LoadCopyStatus(h.db)
		if err != nil {
			failWith(w, "reading the last copy", err)
			return
		}
		settings := map[string]any{"enabled": s.Enabled, "host": s.Host, "port": s.Port, "username": s.Username, "has_password": s.Password != "",
			"fingerprint": s.Fingerprint, "keep_days": s.KeepDays, "next_run_at": s.NextRunAt}
		writeJSON(w, http.StatusOK, map[string]any{"settings": settings, "status": st})
	case http.MethodPut:
		old, err := registry.LoadCopySettings(h.db)
		if err != nil {
			failWith(w, "reading the settings of the second copy", err)
			return
		}
		s := old
		s.Password = ""
		if !readJSON(w, r, &s) {
			return
		}
		s.Host, s.Port, s.Username, s.Fingerprint = strings.TrimSpace(s.Host), strings.TrimSpace(s.Port), strings.TrimSpace(s.Username), old.Fingerprint
		if s.Password == "" && strings.EqualFold(s.Host, old.Host) && s.Port == old.Port && s.Username == old.Username {
			s.Password = old.Password
		}
		err = registry.SaveCopySettings(r.Context(), h.db, s)
		var invalid *registry.InvalidError
		if errors.As(err, &invalid) {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if err != nil {
			failWith(w, "saving the settings of the second copy", err)
			return
		}
		detail := "off"
		if s.Enabled {
			detail = "daily, to " + s.Host
		}
		h.record(r, registry.Event{Action: registry.ActionChangeSetting, Target: "second copy", Detail: detail})
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	case http.MethodPost:
		if err := registry.StartCopy(auth.ActorFrom(r.Context()), h.db); err != nil {
			failWith(w, "starting the copy", err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"success": true})
	case http.MethodDelete:
		registry.StopCopy()
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}
