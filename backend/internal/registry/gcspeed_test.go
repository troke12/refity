package registry

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/database"
)

// seedImages writes n old images straight to storage, each with its own layer and config, and records their
// tags (v0 is the oldest). Much faster than pushing them.
func (e *testEnv) seedImages(d *database.Database, n int) []gcImage {
	e.t.Helper()
	old := time.Now().Add(-48 * time.Hour)
	write := func(kind, name string, b []byte) {
		p := e.srv.File("registry/" + gcRepo + "/" + kind + "/" + name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			e.t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			e.t.Fatal(err)
		}
	}
	for _, kind := range []string{"blobs", "manifests"} {
		if err := os.MkdirAll(e.srv.File("registry/"+gcRepo+"/"+kind), 0o755); err != nil {
			e.t.Fatal(err)
		}
	}
	if _, err := d.CreateRepository(gcRepo); err != nil {
		e.t.Fatal(err)
	}
	var out []gcImage
	for i := range n {
		layer, conf := []byte(fmt.Sprintf("layer %d", i)), []byte(fmt.Sprintf("config %d", i))
		ld, cd := godigest.FromBytes(layer).String(), godigest.FromBytes(conf).String()
		m := manifestFor(cd, len(conf), ld, len(layer))
		im := gcImage{m, godigest.FromBytes(m).String(), ld, layer, cd}
		write("blobs", ld, layer)
		write("blobs", cd, conf)
		write("manifests", im.digest, m)
		write("manifests", fmt.Sprintf("v%d", i), m)
		e.date(d, fmt.Sprintf("v%d", i), im, n-i+2)
		out = append(out, im)
	}
	return out
}

func (e *testEnv) wantCollected(images []gcImage, keep int) {
	e.t.Helper()
	for i, im := range images {
		want := i >= len(images)-keep
		e.wantStored(fmt.Sprintf("v%d", i), im, want)
		if e.stored("manifests", fmt.Sprintf("v%d", i)) != want || e.stored("manifests", im.digest) != want {
			e.t.Fatalf("manifests of v%d: want stored=%v", i, want)
		}
	}
}

func TestGCOverlapsRoundTrips(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	images := e.seedImages(d, 60)
	const rtt = 20 * time.Millisecond
	e.srv.SetLatency(rtt)
	start := time.Now()
	res := collect(t, d, GCOptions{Remove: true, Policy: TagPolicy{KeepLast: 5}})
	took := time.Since(start)
	e.srv.SetLatency(0)
	t.Logf("%d images removed in %v", res.ExpiredImages, took)
	if res.ExpiredImages != 55 || res.RemovedTags != 55 || res.RemovedManifests != 55 || res.RemovedBlobs != 110 {
		t.Fatalf("%+v", res)
	}
	e.wantCollected(images, 5)
	// Two at a time this took over 10 s.
	if took > 5*time.Second {
		t.Fatalf("took %v", took)
	}
	e.want(gcRepo, "v59", http.StatusOK)
	e.want(gcRepo, "v0", http.StatusNotFound)
}

// A connection that dies while images are being removed neither ends the run nor costs a kept image anything.
func TestGCSurvivesALostConnection(t *testing.T) {
	e, d := newGCEnv(t, envOpts{acquire: 10 * time.Second})
	images := e.seedImages(d, 60)
	e.srv.SetLatency(10 * time.Millisecond)
	stop, dropped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(dropped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
			left, _ := os.ReadDir(e.srv.File("registry/" + gcRepo + "/manifests"))
			if len(left) < 110 { // of 120: the removal is under way
				e.srv.DropAll()
				return
			}
		}
	}()
	res, err := collectRepo(context.Background(), d, gcRepo, GCOptions{Remove: true, Policy: TagPolicy{KeepLast: 5}})
	close(stop)
	<-dropped
	if err != nil {
		t.Fatal(err)
	}
	if res.RemovedTags != 55 || res.RemovedManifests != 55 || res.RemovedBlobs != 110 {
		t.Fatalf("%+v", res)
	}
	if e.srv.Dials() <= 4 {
		t.Fatal("no connection was lost")
	}
	e.wantCollected(images, 5)
}

// Cut off for good half way, the kept images are whole and the next run finishes the job.
func TestGCResumesAfterAnOutage(t *testing.T) {
	e, d := newGCEnv(t, envOpts{acquire: time.Second})
	images := e.seedImages(d, 60)
	o := GCOptions{Remove: true, Policy: TagPolicy{KeepLast: 5}}
	e.srv.SetLatency(10 * time.Millisecond)
	stop, dropped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(dropped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
			left, _ := os.ReadDir(e.srv.File("registry/" + gcRepo + "/manifests"))
			if len(left) < 90 {
				e.srv.SetRefuse(true)
				e.srv.DropAll()
				return
			}
		}
	}()
	_, err := collectRepo(context.Background(), d, gcRepo, o)
	close(stop)
	<-dropped
	if err == nil {
		t.Fatal("no error during an outage")
	}
	for i := 55; i < 60; i++ {
		e.wantStored(fmt.Sprintf("v%d", i), images[i], true)
	}
	e.srv.SetRefuse(false)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, err = collectRepo(context.Background(), d, gcRepo, o); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	e.srv.SetLatency(0)
	e.wantCollected(images, 5)
	if rows, err := d.GetImagesByRepository(gcRepo); err != nil || len(rows) != 5 {
		t.Fatalf("%d tags in the database, %v", len(rows), err)
	}
}

// Without the note of an interrupted removal, a tag only the database has still protects its layers.
func TestGCTellsHalfRemovedFromMissing(t *testing.T) {
	e, d := newGCEnv(t, envOpts{})
	images := e.seedImages(d, 3)
	for _, tag := range []string{"v0", "v1"} {
		if err := os.Remove(e.srv.File("registry/" + gcRepo + "/manifests/" + tag)); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.MarkReleased(gcRepo, []string{images[0].digest}); err != nil {
		t.Fatal(err)
	}
	if res := collect(t, d, GCOptions{}); res.UnusedBlobs != 2 {
		t.Fatalf("report: %+v", res)
	}
	if _, err := d.GetImage(gcRepo, "v0"); err != nil {
		t.Fatalf("a report changed the database: %v", err)
	}
	collect(t, d, GCOptions{Remove: true})
	e.wantStored("v0", images[0], false)
	e.wantStored("v1", images[1], true)
	e.wantStored("v2", images[2], true)
	if _, err := d.GetImage(gcRepo, "v0"); err == nil {
		t.Fatal("the row of v0 is still there")
	}
	if _, err := d.GetImage(gcRepo, "v1"); err != nil {
		t.Fatalf("v1: %v", err)
	}
}
