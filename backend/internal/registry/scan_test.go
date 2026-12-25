package registry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"refity/backend/internal/auth"
	"refity/backend/internal/database"
)

func report(vulns ...string) string {
	return `{"SchemaVersion":2,"Metadata":{"OS":{"Family":"alpine","Name":"3.12","EOSL":true}},"Results":[{"Target":"x.json (alpine 3.12)","Class":"os-pkgs","Vulnerabilities":[` + strings.Join(vulns, ",") + `]}]}`
}

func vuln(id, severity, fixed string) string {
	return fmt.Sprintf(`{"VulnerabilityID":%q,"PkgName":"openssl","InstalledVersion":"1","FixedVersion":%q,"Severity":%q,"Title":"t"}`, id, fixed, severity)
}

func newScanEnv(t *testing.T, newest int) (*testEnv, *database.Database) {
	t.Helper()
	scanMu.Lock()
	clear(scanLeases)
	clear(scanJobs)
	clear(scanRequests)
	scanMu.Unlock()
	scannerSeen.Store(time.Now().Unix())
	e, d := newGCEnv(t, envOpts{})
	if err := SaveScanSettings(d, ScanSettings{Enabled: true, Newest: newest}); err != nil {
		t.Fatal(err)
	}
	return e, d
}

func nextJob(t *testing.T, d *database.Database) *ScanJob {
	t.Helper()
	job, err := NextScan(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestScanQueueAndResults(t *testing.T) {
	e, d := newScanEnv(t, 2)
	ctx := context.Background()
	for i, tag := range []string{"v1", "v2", "v3"} {
		e.pushAged(d, tag, 9-i)
	}
	e.waitDrained(10 * time.Second)
	first, second := nextJob(t, d), nextJob(t, d)
	if first == nil || second == nil || nextJob(t, d) != nil {
		t.Fatalf("the two newest images are due: %v %v", first, second)
	}
	img, _ := d.GetImage(gcRepo, "v3")
	if first.image != img.Digest {
		t.Error("the newest comes first")
	}
	// What it is told to pull can be pulled by that digest.
	b, _ := e.fetch("/v2/"+gcRepo+"/manifests/"+first.Reference, 200)
	if !manifestHasDigest(b, first.Reference) {
		t.Error("the content does not have the digest")
	}

	oldCritical := vuln("CVE-1", "CRITICAL", "2")
	if err := SaveScanReport(ctx, d, gcRepo, first.Digest, strings.NewReader(report(vuln("CVE-3", "LOW", ""), oldCritical, oldCritical, vuln("CVE-2", "HIGH", "")))); err != nil {
		t.Fatal(err)
	}
	res, err := scanOf(d, gcRepo, first.Digest)
	if err != nil || res.Critical != 1 || res.High != 1 || res.Low != 1 || res.Fixable != 1 || len(res.Findings) != 3 || res.Findings[0].ID != "CVE-1" ||
		res.System != "alpine 3.12" || !res.EndOfLife || res.Findings[0].Where != "" {
		t.Fatalf("%+v %v", res, err)
	}
	// The same one in another image of the repository is no news, another one is.
	if err := SaveScanReport(ctx, d, gcRepo, second.Digest, strings.NewReader(report(oldCritical))); err != nil {
		t.Fatal(err)
	}
	vulnerable := func() (out []database.Activity) {
		list, err := d.ListActivity(database.ActivityFilter{Actions: []string{ActionVulnerable}, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if list := vulnerable(); len(list) != 1 || list[0].Target != "v3" || list[0].Detail != "1 new critical vulnerability: CVE-1 in openssl (fixed in 2)" {
		t.Errorf("%+v", list)
	}
	if nextJob(t, d) != nil {
		t.Error("everything was checked today")
	}

	// A day later, and one asked for by hand comes first.
	for _, digest := range []string{first.Digest, second.Digest} {
		sc, err := d.GetScan(gcRepo, digest)
		if err != nil {
			t.Fatal(err)
		}
		sc.AttemptedAt = time.Now().Add(-25 * time.Hour)
		if err := d.SaveScan(sc); err != nil {
			t.Fatal(err)
		}
	}
	if err := RequestScan(ctx, d, gcRepo, "v1"); err != nil {
		t.Fatal(err)
	}
	img, _ = d.GetImage(gcRepo, "v1")
	job := nextJob(t, d)
	if job == nil || job.image != img.Digest {
		t.Fatalf("%+v", job)
	}
	if err := ScanFailed(d, gcRepo, job.Digest, "noise\n2026 FATAL no space left\n"); err != nil {
		t.Fatal(err)
	}
	if res, _ := scanOf(d, gcRepo, job.Digest); res == nil || res.Error != "2026 FATAL no space left" || res.ScannedAt != nil {
		t.Errorf("%+v", res)
	}
	job = nextJob(t, d)
	if job == nil {
		t.Fatal("the daily check is due")
	}
	if err := SaveScanReport(ctx, d, gcRepo, job.Digest, strings.NewReader(report(oldCritical, vuln("CVE-9", "CRITICAL", "")))); err != nil {
		t.Fatal(err)
	}
	if list := vulnerable(); len(list) != 2 || !strings.Contains(list[0].Detail, "CVE-9") || strings.Contains(list[0].Detail, "CVE-1 ") {
		t.Errorf("%+v", list)
	}
	if err := SaveScanReport(ctx, d, gcRepo, job.Digest, strings.NewReader(report())); !errors.Is(err, ErrScanUnknown) {
		t.Errorf("a result nobody asked for: %v", err)
	}
	var invalid *InvalidError
	if err := SaveScanReport(ctx, d, gcRepo, job.Digest, strings.NewReader("{}")); !errors.As(err, &invalid) {
		t.Errorf("not a report: %v", err)
	}
	if over, err := ScanOverview(d); err != nil || len(over) != 2 || over[0].Critical != 2 {
		t.Errorf("%+v %v", over, err)
	}

	if err := d.DeleteImage(gcRepo, "v3"); err != nil {
		t.Fatal(err)
	}
	if err := d.PruneScans(); err != nil {
		t.Fatal(err)
	}
	if scans, _ := d.Scans(); len(scans) != 2 {
		t.Errorf("results of deleted images stay: %+v", scans)
	}
}

func TestScanJobPicksPlatform(t *testing.T) {
	_, d, h := newMirrorEnv(t)
	if err := SaveScanSettings(d, ScanSettings{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	clear(scanLeases)
	im := h.publish(t, "library/node", "22")
	if err := storeMirrored(context.Background(), "hub/node", "library/node", "22", im.index, nil); err != nil {
		t.Fatal(err)
	}
	hubEventually(t, "platform", func() bool {
		_, err := readManifest(context.Background(), manifestPathOf("hub/node", im.digest))
		_, rowErr := d.GetImage("hub/node", "22")
		return err == nil && rowErr == nil
	})
	job := nextJob(t, d)
	if job == nil || job.Digest != im.digest || job.Reference != im.digest || job.image != im.indexDigest {
		t.Fatalf("%+v", job)
	}
}

func TestScannerToken(t *testing.T) {
	e, d := newScanEnv(t, 0)
	secret, other := NewTokenSecret(), NewTokenSecret()
	tok, err := d.CreateAccessToken(database.AccessToken{Name: "scanner", Repositories: []string{"*"}}, secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateAccessToken(database.AccessToken{Name: "other", Repositories: []string{"*"}}, other); err != nil {
		t.Fatal(err)
	}
	if err := SaveScanSettings(d, ScanSettings{Enabled: true, TokenID: tok.ID}); err != nil {
		t.Fatal(err)
	}
	for header, want := range map[string]bool{"Bearer " + secret: true, "Bearer " + other: false, "Bearer ": false, secret: false, "": false} {
		r, _ := http.NewRequest(http.MethodPost, "/api/scanner/next", nil)
		r.Header.Set("Authorization", header)
		if ScannerRequest(r) != want {
			t.Errorf("%.12q: want %v", header, want)
		}
	}
	e.pushAged(d, "v1", 3)
	seen := make(chan bool, 1)
	basicAuth(func(_ http.ResponseWriter, r *http.Request) {
		seen <- isScanner(r.Context()) && auth.ActorFrom(r.Context()).Name == "scanner"
	})(nil, func() *http.Request {
		r, _ := http.NewRequest(http.MethodGet, "/v2/"+gcRepo+"/manifests/v1", nil)
		r.SetBasicAuth("scanner", secret)
		r.RemoteAddr = "127.0.0.1:1"
		return r
	}())
	if !<-seen {
		t.Error("pulls of the scanner are not recognised")
	}
}
