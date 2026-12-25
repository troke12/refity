package registry

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"refity/backend/internal/database"
)

// GCSchedule is when garbage collections run on their own. It lives in the database, so it is changed
// from the web UI, takes effect without a restart and survives one.
type GCSchedule struct {
	// IntervalDays between runs; 0 switches the schedule off.
	IntervalDays int `json:"interval_days"`
	// Untagged runs also delete images without a tag.
	Untagged bool `json:"untagged"`
	// NextRunAt also fixes the time of day of all later runs.
	NextRunAt *time.Time `json:"next_run_at,omitempty"`
}

const (
	gcScheduleKey     = "gc_schedule"
	gcMaxIntervalDays = 365
	// gcMissedAfter: a run that could not start for this long (server down, another run active) moves to
	// the same time the next day, so that a restart at noon does not start last night's cleanup.
	gcMissedAfter = time.Hour
	gcDay         = 24 * time.Hour
)

var (
	gcScheduleMu        sync.Mutex // a change from the UI and the scheduler moving on must not overwrite each other
	gcScheduleCheckTime = time.Minute
)

func loadGCSchedule(d *database.Database) (GCSchedule, error) {
	var s GCSchedule
	v, ok, err := d.GetSetting(gcScheduleKey)
	if err != nil || !ok {
		return s, err
	}
	return s, json.Unmarshal([]byte(v), &s)
}

func saveGCSchedule(d *database.Database, s GCSchedule) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return d.SetSetting(gcScheduleKey, string(b))
}

func (s GCSchedule) validate(now time.Time) error {
	if s.IntervalDays < 0 || s.IntervalDays > gcMaxIntervalDays {
		return errors.New("interval_days must be between 0 (off) and 365")
	}
	if s.IntervalDays == 0 {
		return nil
	}
	if s.NextRunAt == nil || !s.NextRunAt.After(now) || s.NextRunAt.After(now.Add(gcMaxIntervalDays*gcDay)) {
		return errors.New("next_run_at must be in the future, at most a year ahead")
	}
	return nil
}

// following returns the first slot after now, step days apart.
func following(slot, now time.Time, days int) time.Time {
	step := time.Duration(days) * gcDay
	if !slot.After(now) {
		slot = slot.Add((now.Sub(slot)/step + 1) * step)
	}
	return slot
}

// checkGCSchedule starts a run when one is due.
func checkGCSchedule(d *database.Database, now time.Time) error {
	gcScheduleMu.Lock()
	defer gcScheduleMu.Unlock()
	s, err := loadGCSchedule(d)
	if err != nil {
		return err
	}
	if s.IntervalDays <= 0 || s.NextRunAt == nil || s.NextRunAt.After(now) {
		return nil
	}
	due := *s.NextRunAt
	if now.Sub(due) > gcMissedAfter {
		next := following(due, now, 1)
		s.NextRunAt = &next
		log.Printf("[GC] Scheduled run of %v was missed, next one %v", due, next)
		return saveGCSchedule(d, s)
	}
	// Moved on before the start: if this cannot be saved, the run would start over and over.
	next := following(due, now, s.IntervalDays)
	s.NextRunAt = &next
	if err := saveGCSchedule(d, s); err != nil {
		return err
	}
	if err := StartGC(d, GCOptions{Remove: true, Untagged: s.Untagged}); err != nil {
		s.NextRunAt = &due // try again at the next check
		return errors.Join(err, saveGCSchedule(d, s))
	}
	return nil
}

// RunGCSchedule checks the schedule in the background until Shutdown.
func RunGCSchedule(d *database.Database) {
	goBackground(func(ctx context.Context) {
		t := time.NewTicker(gcScheduleCheckTime)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := checkGCSchedule(d, time.Now()); err != nil {
					log.Printf("[GC] Scheduled run not started: %v", err)
				}
			}
		}
	})
}

// GCScheduleHandler serves /api/maintenance/gc/schedule: GET reads the schedule, PUT replaces it.
func GCScheduleHandler(d *database.Database) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPut {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		gcScheduleMu.Lock()
		defer gcScheduleMu.Unlock()
		var s GCSchedule
		var err error
		if r.Method == http.MethodGet {
			s, err = loadGCSchedule(d)
		} else {
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&s) != nil {
				registryError(w, "UNSUPPORTED", "invalid JSON", http.StatusBadRequest)
				return
			}
			if verr := s.validate(time.Now()); verr != nil {
				registryError(w, "UNSUPPORTED", verr.Error(), http.StatusBadRequest)
				return
			}
			if s.IntervalDays == 0 {
				s.NextRunAt = nil
			}
			if err = saveGCSchedule(d, s); err == nil {
				log.Printf("[GC] Schedule changed: every %d day(s) (0 = off), untagged=%v", s.IntervalDays, s.Untagged)
				Record(r.Context(), d, Event{Action: ActionChangeSetting, Target: "cleanup schedule"})
			}
		}
		if err != nil {
			log.Printf("[GC] schedule: %v", err)
			registryError(w, "UNKNOWN", "the schedule could not be read or saved", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s)
	}
}
