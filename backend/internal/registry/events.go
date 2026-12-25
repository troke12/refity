package registry

import (
	"context"
	"log"
	"time"

	"refity/backend/internal/auth"
	"refity/backend/internal/database"
)

// What the history records. The webhook events are groups of these, see webhookEvents.
const (
	ActionPush          = "push"
	ActionMoveTag       = "tag.move"
	ActionDeleteTag     = "tag.delete"
	ActionDeleteImage   = "image.delete"
	ActionDeleteRepo    = "repository.delete"
	ActionCreateRepo    = "repository.create"
	ActionCreateGroup   = "group.create"
	ActionDeleteGroup   = "group.delete"
	ActionRestore       = "trash.restore"
	ActionPurge         = "trash.purge"
	ActionCreateUser    = "user.create"
	ActionChangeUser    = "user.change"
	ActionDeleteUser    = "user.delete"
	ActionCreateToken   = "token.create"
	ActionRevokeToken   = "token.revoke"
	ActionChangeSetting = "settings.change"
	ActionCleanup       = "cleanup.run"
	ActionBackup        = "backup.run"
	ActionCopy          = "copy.run"
	ActionVulnerable    = "vulnerability.found"
	ActionProblem       = "problem"
	ActionRecovered     = "recovered"
)

// Event is something worth remembering, and perhaps worth telling others about.
type Event struct {
	Action     string
	Repository string
	Target     string // tag, digest, user, token or setting
	Digest     string
	Size       int64
	Detail     string
}

// Record writes an event to the history and hands it to the webhooks. Neither can fail the action it is
// about, which has already happened.
func Record(ctx context.Context, d *database.Database, e Event) {
	if d == nil {
		return
	}
	a := auth.ActorFrom(ctx)
	now := time.Now()
	err := d.AddActivity(database.Activity{At: now, Actor: a.Name, ActorKind: a.Kind, IP: a.IP,
		Action: e.Action, Repository: e.Repository, Target: e.Target, Detail: e.Detail})
	if err != nil {
		log.Printf("[ACTIVITY] %s %s %s not recorded: %v", e.Action, e.Repository, e.Target, err)
	}
	sendWebhooks(d, a, e, now)
}

// notePull counts a pull of the image with these stored bytes.
func notePull(d *database.Database, repo, digest string) {
	if d == nil {
		return
	}
	goBackground(func(context.Context) {
		if err := d.AddPull(repo, digest, time.Now()); err != nil {
			log.Printf("[ACTIVITY] pull of %s@%s not counted: %v", repo, digest, err)
		}
	})
}

// PullsOf adds up the pulls of an image under the digest it is stored as and the one clients see.
func PullsOf(pulls map[string]database.Pull, digests ...string) (p database.Pull) {
	seen := map[string]bool{}
	for _, v := range digests {
		if q, ok := pulls[v]; ok && !seen[v] {
			seen[v] = true
			p.Count += q.Count
			if q.LastAt.After(p.LastAt) {
				p.LastAt = q.LastAt
			}
		}
	}
	return p
}

// ManifestDigests returns the digest a manifest is stored as and the one clients see.
func ManifestDigests(content string) [2]string { return manifestDigests([]byte(content)) }
