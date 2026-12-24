package registry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"refity/backend/internal/database"
)

func schedule(t *testing.T, d *database.Database) GCSchedule {
	t.Helper()
	s, err := loadGCSchedule(d)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestGCScheduleRunsWhenDue(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	e.pushImage(gcRepo, "v1")
	b, unused := randomBlob(t, 500)
	e.pushBlob(gcRepo, b, unused)
	e.age(gcRepo)
	now := time.Now()
	due := now.Add(-time.Minute).UTC()
	check := func(at time.Time) {
		t.Helper()
		if err := checkGCSchedule(d, at); err != nil {
			t.Fatal(err)
		}
	}
	check(now) // nothing configured
	if err := saveGCSchedule(d, GCSchedule{IntervalDays: 7, NextRunAt: &due}); err != nil {
		t.Fatal(err)
	}
	check(due.Add(-time.Second)) // not yet
	if !e.stored("blobs", unused) || !schedule(t, d).NextRunAt.Equal(due) {
		t.Fatal("ran before it was due")
	}

	// Another run is active: the slot is kept and tried again.
	gcMu.Lock()
	gcStatus.Running = true
	gcMu.Unlock()
	err := checkGCSchedule(d, now)
	gcMu.Lock()
	gcStatus.Running = false
	gcMu.Unlock()
	if err == nil || !schedule(t, d).NextRunAt.Equal(due) {
		t.Fatalf("while another run is active: %v, next %v", err, schedule(t, d).NextRunAt)
	}

	check(now)
	eventually(t, "the scheduled run", func() bool { return !CurrentGC().Running })
	if e.stored("blobs", unused) {
		t.Fatal("the scheduled run deleted nothing")
	}
	if next := schedule(t, d).NextRunAt; !next.Equal(due.Add(7 * gcDay)) {
		t.Fatalf("next run %v, want a week after %v", next, due)
	}
}

func TestGCScheduleSkipsMissedRun(t *testing.T) {
	_, d := newGCEnv(t, envOpts{})
	now := time.Now()
	due := now.Add(-49 * time.Hour).UTC()
	if err := saveGCSchedule(d, GCSchedule{IntervalDays: 7, NextRunAt: &due}); err != nil {
		t.Fatal(err)
	}
	before := CurrentGC().StartedAt
	if err := checkGCSchedule(d, now); err != nil {
		t.Fatal(err)
	}
	if after := CurrentGC().StartedAt; after != before {
		t.Fatal("a run missed days ago started right away")
	}
	if next := schedule(t, d).NextRunAt; !next.Equal(due.Add(72 * time.Hour)) {
		t.Fatalf("next run %v, want the same time of day within 24 h", next)
	}
}

func TestGCScheduleHandler(t *testing.T) {
	_, d := newGCEnv(t, envOpts{})
	h := GCScheduleHandler(d)
	call := func(method, body string) (int, string) {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(method, "/api/maintenance/gc/schedule", strings.NewReader(body)))
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	if code, body := call(http.MethodGet, ""); code != 200 || body != `{"interval_days":0,"untagged":false}` {
		t.Fatalf("default: %d %s", code, body)
	}
	at := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339) }
	for _, body := range []string{
		`nonsense`, `{"interval_days":-1}`, `{"interval_days":366,"next_run_at":"` + at(time.Hour) + `"}`,
		`{"interval_days":7}`, `{"interval_days":7,"next_run_at":"` + at(-time.Hour) + `"}`,
	} {
		if code, _ := call(http.MethodPut, body); code != http.StatusBadRequest {
			t.Errorf("PUT %s: %d, want 400", body, code)
		}
	}
	next := at(time.Hour)
	if code, body := call(http.MethodPut, `{"interval_days":7,"untagged":true,"next_run_at":"`+next+`"}`); code != 200 {
		t.Fatalf("PUT: %d %s", code, body)
	}
	if _, body := call(http.MethodGet, ""); body != `{"interval_days":7,"untagged":true,"next_run_at":"`+next+`"}` {
		t.Fatalf("saved: %s", body)
	}
	if code, body := call(http.MethodPut, `{"interval_days":0}`); code != 200 || strings.Contains(body, "next_run_at") {
		t.Fatalf("switching off: %d %s", code, body)
	}
}
