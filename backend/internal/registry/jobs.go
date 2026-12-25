package registry

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp"
)

const (
	jobInterval = time.Minute
	// activityKept is how long the history goes back.
	activityKept = 180 * 24 * time.Hour
	// storageDownAfter: shorter interruptions are normal and repair themselves.
	storageDownAfter = 5 * time.Minute
)

// RunJobs does the small regular work until Shutdown: backups, the trash, the history and the problems
// webhooks are told about.
func RunJobs(d *database.Database) {
	goBackground(func(ctx context.Context) {
		t := time.NewTicker(jobInterval)
		defer t.Stop()
		var pruned, downSince time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			now := time.Now()
			if now.Sub(pruned) > time.Hour {
				pruned = now
				if err := d.PruneScans(); err != nil {
					log.Printf("[SCAN] %v", err)
				}
				if err := d.PruneActivity(now.Add(-activityKept)); err != nil {
					log.Printf("[ACTIVITY] %v", err)
				}
			}
			downSince = checkHealth(ctx, d, now, downSince)
			if err := checkBackup(d, now); err != nil {
				log.Printf("[BACKUP] not started: %v", err)
			}
			if err := checkCopy(d, now); err != nil {
				log.Printf("[COPY] not started: %v", err)
			}
			if !goBackground(func(ctx context.Context) {
				if !purgeMu.TryLock() {
					return // the last one is still busy
				}
				purgeMu.Unlock()
				n, err := purgeExpired(ctx, sftpDriver, d)
				if err != nil {
					log.Printf("[TRASH] %v", err)
				}
				if n > 0 {
					Record(ctx, d, Event{Action: ActionPurge, Detail: fmt.Sprintf("%d deleted for good", n)})
				}
			}) {
				return
			}
		}
	})
}

// checkHealth reports a storage that stays away and uploads that do not move. It returns since when the
// storage has been unreachable.
func checkHealth(ctx context.Context, d *database.Database, now, downSince time.Time) time.Time {
	p, ok := sftpDriver.(*sftp.PoolStorageDriver)
	if !ok || !p.Pool.Unavailable() {
		downSince = time.Time{}
	} else if downSince.IsZero() {
		downSince = now
	}
	setProblem(ctx, d, "storage", !downSince.IsZero() && now.Sub(downSince) >= storageDownAfter,
		"The storage has been unreachable for more than 5 minutes. Pushes are kept locally, pulls of images that are not cached fail.",
		"The storage can be reached again.")
	if st, ok := SpoolStats(); ok {
		stuck := st.Pending > 0 && time.Duration(st.OldestAgeSeconds)*time.Second >= spoolStuckAge
		detail := fmt.Sprintf("%d uploads to the storage are stuck, the oldest for %d minutes.", st.Pending, st.OldestAgeSeconds/60)
		if st.LastError != "" {
			detail += " Last error: " + st.LastError
		}
		setProblem(ctx, d, "spool", stuck, detail, "Uploads to the storage are moving again.")
	}
	return downSince
}

var (
	problemMu sync.Mutex
	problems  = map[string]bool{}
)

// setProblem records the start and the end of a problem, once each.
func setProblem(ctx context.Context, d *database.Database, key string, active bool, problem, recovered string) {
	problemMu.Lock()
	was := problems[key]
	problems[key] = active
	problemMu.Unlock()
	switch {
	case active && !was:
		Record(ctx, d, Event{Action: ActionProblem, Detail: problem})
	case was && !active:
		Record(ctx, d, Event{Action: ActionRecovered, Detail: recovered})
	}
}
