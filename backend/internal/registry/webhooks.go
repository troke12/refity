package registry

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"refity/backend/internal/auth"
	"refity/backend/internal/database"
)

// webhookEvents are what a webhook can subscribe to.
var webhookEvents = map[string][]string{
	"push":          {ActionPush},
	"move":          {ActionMoveTag},
	"delete":        {ActionDeleteTag, ActionDeleteImage, ActionDeleteRepo, ActionDeleteGroup},
	"problem":       {ActionProblem, ActionRecovered},
	"vulnerability": {ActionVulnerable},
}

// ValidWebhookEvent reports whether name is something a webhook can subscribe to.
func ValidWebhookEvent(name string) bool { return webhookEvents[name] != nil }

const (
	webhookTimeout    = 10 * time.Second
	webhookMaxPending = 1000
)

var (
	// webhookRetries are the pauses before each further attempt. Replaceable in tests.
	webhookRetries = []time.Duration{2 * time.Second, 15 * time.Second}
	webhookPending atomic.Int64

	// webhookClient reaches addresses in the local network on purpose: deploy hooks live there. The
	// link-local range is refused, since that is where cloud servers hand out their credentials. Redirects
	// are not followed, because a POST would arrive as a GET without a body.
	webhookClient = &http.Client{
		Timeout:       webhookTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext: (&net.Dialer{Timeout: webhookTimeout, Control: refuseLinkLocal}).DialContext,
		},
	}
)

func refuseLinkLocal(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	if ip := net.ParseIP(host); ip == nil || ip.IsLinkLocalUnicast() {
		return errors.New("link-local addresses are not allowed")
	}
	return nil
}

// ValidateWebhookURL checks a URL before it is stored.
func ValidateWebhookURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(raw) > 2048 {
		return errors.New("the URL must start with http:// or https://")
	}
	return nil
}

// WebhookBody is what the json format sends.
type WebhookBody struct {
	Event      string    `json:"event"`
	At         time.Time `json:"at"`
	Actor      string    `json:"actor"`
	Repository string    `json:"repository,omitempty"`
	Tag        string    `json:"tag,omitempty"`
	Digest     string    `json:"digest,omitempty"`
	Size       int64     `json:"size,omitempty"`
	Message    string    `json:"message"`
}

func describe(a auth.Actor, e Event) string {
	image := e.Repository
	if e.Target != "" {
		sep := ":"
		if strings.HasPrefix(e.Target, "sha256:") {
			sep = "@"
		}
		image += sep + e.Target
	}
	switch e.Action {
	case ActionPush:
		return fmt.Sprintf("%s pushed %s", a.Name, image)
	case ActionMoveTag:
		return fmt.Sprintf("%s moved %s (%s)", a.Name, image, e.Detail)
	case ActionDeleteTag, ActionDeleteImage, ActionDeleteRepo:
		return fmt.Sprintf("%s deleted %s", a.Name, image)
	case ActionDeleteGroup:
		return fmt.Sprintf("%s deleted the group %s", a.Name, e.Target)
	case ActionVulnerable:
		return fmt.Sprintf("%s has %s", image, e.Detail)
	case ActionProblem:
		return "Problem: " + e.Detail
	case ActionRecovered:
		return "Recovered: " + e.Detail
	}
	return e.Detail
}

func webhookPayload(format string, a auth.Actor, e Event, at time.Time) ([]byte, error) {
	text := describe(a, e)
	switch format {
	case "discord":
		// Names in the text must not ping anybody.
		return json.Marshal(map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}})
	case "slack":
		text = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text)
		return json.Marshal(map[string]any{"text": text})
	}
	body := WebhookBody{Event: e.Action, At: at.UTC(), Actor: a.Name, Repository: e.Repository, Digest: e.Digest, Size: e.Size, Message: text}
	if e.Repository != "" && ValidateTag(e.Target) {
		body.Tag = e.Target
	}
	return json.Marshal(body)
}

func wantsEvent(h database.Webhook, e Event) bool {
	if !h.Enabled {
		return false
	}
	// A problem is not about one repository, so the repository filter does not hide it.
	if e.Repository != "" && !MatchesRepository(h.Repositories, e.Repository) {
		return false
	}
	for _, name := range h.Events {
		if slices.Contains(webhookEvents[name], e.Action) {
			return true
		}
	}
	return false
}

func sendWebhooks(d *database.Database, a auth.Actor, e Event, at time.Time) {
	hooks, err := d.Webhooks()
	if err != nil {
		log.Printf("[WEBHOOK] reading webhooks: %v", err)
		return
	}
	for _, h := range hooks {
		if !wantsEvent(h, e) {
			continue
		}
		if webhookPending.Load() >= webhookMaxPending {
			log.Printf("[WEBHOOK] %s: too many deliveries waiting, %s dropped", h.Name, e.Action)
			continue
		}
		webhookPending.Add(1)
		if !goBackground(func(ctx context.Context) {
			defer webhookPending.Add(-1)
			_ = DeliverWebhook(ctx, d, h, a, e, at, webhookRetries)
		}) {
			webhookPending.Add(-1)
		}
	}
}

// DeliverWebhook calls h, again after each of the pauses in retries while it fails, and notes the outcome.
func DeliverWebhook(ctx context.Context, d *database.Database, h database.Webhook, a auth.Actor, e Event, at time.Time, retries []time.Duration) error {
	body, err := webhookPayload(h.Format, a, e, at)
	if err != nil {
		return err
	}
	for i := 0; ; i++ {
		if err = postWebhook(ctx, h, e.Action, body); err == nil || i >= len(retries) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retries[i]):
		}
	}
	problem := ""
	if err != nil {
		problem = err.Error()
		log.Printf("[WEBHOOK] %s: %s not delivered: %v", h.Name, e.Action, err)
	}
	if err := d.WebhookSent(h.ID, time.Now(), problem); err != nil {
		log.Printf("[WEBHOOK] %s: %v", h.Name, err)
	}
	return err
}

func postWebhook(ctx context.Context, h database.Webhook, event string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Refity")
	req.Header.Set("X-Refity-Event", event)
	if h.Secret != "" {
		mac := hmac.New(sha256.New, []byte(h.Secret))
		mac.Write(body)
		req.Header.Set("X-Refity-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := webhookClient.Do(req)
	if err != nil {
		// The error of the client repeats the URL, which often contains a secret.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the server answered %d", resp.StatusCode)
	}
	return nil
}
