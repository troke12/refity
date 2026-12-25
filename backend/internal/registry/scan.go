package registry

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/database"
)

// Known vulnerabilities. The work is done by a container of its own (folder scanner/), which asks for an
// image, looks at it with Trivy and sends back the result. It downloads an image once and keeps the list
// of its packages; checking that list against new vulnerabilities takes a moment, and is done every day.
//
// The scanner logs in with an ordinary pull token that is marked as its own: that token also opens
// /api/scanner/, and its pulls are not counted, or no image would ever look unused.

const (
	scanKey      = "scan"
	scanInterval = 24 * time.Hour
	// scanLease: an image handed to a scanner that never answers is offered again after this.
	scanLease       = time.Hour
	maxScanNewest   = 1000
	maxScanFindings = 1000
	// MaxScanReport caps a report, which is parsed in memory.
	MaxScanReport = 64 << 20
)

type ScanSettings struct {
	Enabled bool `json:"enabled"`
	// Newest images of every repository are scanned; 0 scans all with a tag.
	Newest int `json:"newest"`
	// TokenID is the access token of the scanner.
	TokenID int64 `json:"token_id"`
}

// ScanFinding is one vulnerability in one package.
type ScanFinding struct {
	ID        string `json:"id"`
	Severity  string `json:"severity"`
	Package   string `json:"package"`
	Installed string `json:"installed"`
	Fixed     string `json:"fixed"`
	Title     string `json:"title"`
	// Where: the file it is in; empty for a package of the system.
	Where string `json:"where"`
}

type ScanResult struct {
	ScannedAt *time.Time `json:"scanned_at"`
	Critical  int        `json:"critical"`
	High      int        `json:"high"`
	Medium    int        `json:"medium"`
	Low       int        `json:"low"`
	Fixable   int        `json:"fixable"`
	Error     string     `json:"error"`
	// System is the Linux distribution, if there is one. EndOfLife: it gets no more security updates, so
	// newer vulnerabilities may not be listed for it.
	System    string        `json:"system"`
	EndOfLife bool          `json:"end_of_life"`
	Findings  []ScanFinding `json:"findings"`
	// Omitted findings, the least severe ones.
	Omitted int `json:"omitted"`
}

// ScanJob is what a scanner works on. Reference is the digest to pull, Digest the one to report.
type ScanJob struct {
	Repository string
	Reference  string
	Digest     string
	image      string
}

type scannerKey struct{}

func isScanner(ctx context.Context) bool {
	is, _ := ctx.Value(scannerKey{}).(bool)
	return is
}

var (
	scannerToken atomic.Int64 // id of its access token
	scannerSeen  atomic.Int64 // unix time

	scanMu       sync.Mutex
	scanLeases   = map[string]time.Time{} // repo@image digest
	scanJobs     = map[string]ScanJob{}   // repo@digest of the platform
	scanRequests = map[string]time.Time{} // repo@image digest, asked for by hand

	// ErrNoScanner: nothing would work on a request.
	ErrNoScanner = errors.New("no scanner is running")
	// ErrScanUnknown: nobody gave out this job.
	ErrScanUnknown = errors.New("this image was not given out for scanning")
)

func LoadScanSettings(d *database.Database) (ScanSettings, error) {
	s := ScanSettings{Newest: 3}
	_, err := loadJSONSetting(d, scanKey, &s)
	return s, err
}

func initScan(d *database.Database) {
	scannerToken.Store(0)
	if d == nil {
		return
	}
	s, err := LoadScanSettings(d)
	if err != nil {
		log.Printf("[SCAN] The settings could not be read: %v", err)
		return
	}
	scannerToken.Store(s.TokenID)
}

func SaveScanSettings(d *database.Database, s ScanSettings) error {
	if s.Newest < 0 || s.Newest > maxScanNewest {
		return &InvalidError{fmt.Sprintf("The number of images must be between 0 (all) and %d", maxScanNewest)}
	}
	scanMu.Lock()
	defer scanMu.Unlock()
	if err := saveJSONSetting(d, scanKey, s); err != nil {
		return err
	}
	scannerToken.Store(s.TokenID)
	return nil
}

// ScannerRequest reports whether a request comes from the scanner.
func ScannerRequest(r *http.Request) bool {
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	t, ok := findToken(secret)
	if !ok || t.ID != scannerToken.Load() {
		return false
	}
	scannerSeen.Store(time.Now().Unix())
	return true
}

// ScannerSeen is when the scanner last asked for work.
func ScannerSeen() *time.Time {
	at := scannerSeen.Load()
	if at == 0 {
		return nil
	}
	t := time.Unix(at, 0)
	return &t
}

// scanTarget is one image the settings ask for.
type scanTarget struct {
	repo, image string
	tags        []string
	pushed      time.Time
	requested   bool
}

func scanTargets(d *database.Database, s ScanSettings) ([]scanTarget, error) {
	images, err := d.GetAllImages()
	if err != nil {
		return nil, err
	}
	byImage := map[string]*scanTarget{}
	byRepo := map[string][]*scanTarget{}
	for _, img := range images {
		if !validateRepoName(img.Name) || !validDigest.MatchString(img.Digest) {
			continue
		}
		key := img.Name + "@" + img.Digest
		t := byImage[key]
		if t == nil {
			_, requested := scanRequests[key]
			t = &scanTarget{repo: img.Name, image: img.Digest, requested: requested}
			byImage[key] = t
			byRepo[img.Name] = append(byRepo[img.Name], t)
		}
		t.tags = append(t.tags, img.Tag)
		if img.CreatedAt.After(t.pushed) {
			t.pushed = img.CreatedAt
		}
	}
	var out []scanTarget
	for _, list := range byRepo {
		sort.Slice(list, func(i, j int) bool { return list[i].pushed.After(list[j].pushed) })
		for i, t := range list {
			if t.requested || s.Enabled && (s.Newest == 0 || i < s.Newest) {
				sort.Strings(t.tags)
				out = append(out, *t)
			}
		}
	}
	return out, nil
}

// NextScan picks the image whose turn it is: requested ones, then new ones, then the one that was checked
// longest ago. It returns nil when nothing is due.
func NextScan(ctx context.Context, d *database.Database) (*ScanJob, error) {
	scanMu.Lock()
	defer scanMu.Unlock()
	s, err := LoadScanSettings(d)
	if err != nil {
		return nil, err
	}
	targets, err := scanTargets(d, s)
	if err != nil {
		return nil, err
	}
	scans, err := d.Scans()
	if err != nil {
		return nil, err
	}
	last := map[string]time.Time{}
	for _, sc := range scans {
		last[sc.Repository+"@"+sc.Image] = sc.AttemptedAt
	}
	now := time.Now()
	due := targets[:0]
	for _, t := range targets {
		key := t.repo + "@" + t.image
		if now.Sub(scanLeases[key]) < scanLease || !t.requested && now.Sub(last[key]) < scanInterval {
			continue
		}
		due = append(due, t)
	}
	sort.Slice(due, func(i, j int) bool {
		a, b := due[i], due[j]
		if a.requested != b.requested {
			return a.requested
		}
		if x, y := last[a.repo+"@"+a.image], last[b.repo+"@"+b.image]; !x.Equal(y) {
			return x.Before(y)
		}
		return a.pushed.After(b.pushed)
	})
	for _, t := range due {
		key := t.repo + "@" + t.image
		job, err := scanJob(ctx, d, t)
		if errors.Is(err, ErrStorage) {
			return nil, err
		}
		if err != nil {
			delete(scanRequests, key)
			if err := d.ScanFailed(t.repo, t.image, t.image, err.Error(), now); err != nil {
				return nil, err
			}
			continue
		}
		scanLeases[key] = now
		scanJobs[job.Repository+"@"+job.Digest] = *job
		return job, nil
	}
	return nil, nil
}

// scanJob finds the platform to look at and makes sure that it can be pulled by digest.
func scanJob(ctx context.Context, d *database.Database, t scanTarget) (*ScanJob, error) {
	read := func(ref string) ([]byte, imageManifest, error) {
		var m imageManifest
		data, err := resolveManifest(ctx, d, t.repo, ref)
		if isNotFound(err) {
			return nil, m, errors.New("the image is not completely stored")
		}
		if err != nil {
			return nil, m, ErrStorage
		}
		if json.Unmarshal(data, &m) != nil {
			return nil, m, errors.New("the manifest is damaged")
		}
		return data, m, nil
	}
	data, m, err := read(t.image)
	if err != nil {
		return nil, err
	}
	job := &ScanJob{Repository: t.repo, Digest: manifestDigests(data)[0], image: t.image}
	if len(m.Manifests) > 0 {
		var children []string
		for _, c := range m.Manifests {
			if !validDigest.MatchString(c.Digest) || c.Platform.OS != "linux" || c.Annotations["vnd.docker.reference.type"] != "" {
				continue
			}
			if c.Platform.Architecture == runtime.GOARCH {
				children = append([]string{c.Digest}, children...)
			} else {
				children = append(children, c.Digest)
			}
		}
		err = errors.New("the image has no Linux platform")
		for _, child := range children {
			if data, _, err = read(child); err == nil || errors.Is(err, ErrStorage) {
				job.Digest = child
				break
			}
		}
		if err != nil {
			return nil, err
		}
	}
	// Images in Docker's older format are served as OCI, so they have to be asked for by that digest.
	job.Reference = job.Digest
	if !isMirrored(t.repo) {
		oci := rewriteManifestToOCI(data)
		if job.Reference = godigest.FromBytes(oci).String(); job.Reference != job.Digest {
			p := manifestPathOf(t.repo, job.Reference)
			touchObject(p)
			ok, err := objectExistsErr(ctx, p)
			if err != nil {
				return nil, ErrStorage
			}
			if !ok {
				if err := persistManifest(oci, p); err != nil {
					return nil, ErrStorage
				}
			}
		}
	}
	return job, nil
}

func finishScan(repo, digest string) (ScanJob, bool) {
	scanMu.Lock()
	defer scanMu.Unlock()
	job, ok := scanJobs[repo+"@"+digest]
	delete(scanJobs, repo+"@"+digest)
	delete(scanLeases, repo+"@"+job.image)
	delete(scanRequests, repo+"@"+job.image)
	return job, ok
}

// ScanFailed records why the scanner could not look at an image.
func ScanFailed(d *database.Database, repo, digest, message string) error {
	job, ok := finishScan(repo, digest)
	if !ok {
		return ErrScanUnknown
	}
	message = strings.TrimSpace(strings.ToValidUTF8(message, ""))
	if i := strings.LastIndexByte(message, '\n'); i >= 0 {
		message = message[i+1:]
	}
	if message == "" {
		message = "the scanner gave no reason"
	}
	if r := []rune(message); len(r) > 300 {
		message = string(r[:300])
	}
	log.Printf("[SCAN] %s@%s: %s", repo, digest, message)
	return d.ScanFailed(repo, digest, job.image, message, time.Now())
}

var severityRank = map[string]int{"CRITICAL": 0, "HIGH": 1, "MEDIUM": 2, "LOW": 3}

// SaveScanReport stores what Trivy found (its JSON report) and tells about new critical vulnerabilities.
func SaveScanReport(ctx context.Context, d *database.Database, repo, digest string, report io.Reader) error {
	var r struct {
		SchemaVersion int
		Metadata      struct {
			OS struct {
				Family, Name string
				EOSL         bool
			}
		}
		Results []struct {
			Target, Class   string
			Vulnerabilities []struct {
				VulnerabilityID, PkgName, PkgPath, InstalledVersion, FixedVersion, Severity, Title string
			}
		}
	}
	if err := json.NewDecoder(report).Decode(&r); err != nil || r.SchemaVersion == 0 {
		return &InvalidError{"This is not a report"}
	}
	now := time.Now()
	sc := database.Scan{Repository: repo, Digest: digest, AttemptedAt: now, ScannedAt: &now,
		System: strings.TrimSpace(r.Metadata.OS.Family + " " + r.Metadata.OS.Name), EndOfLife: r.Metadata.OS.EOSL}
	findings := []ScanFinding{}
	seen := map[ScanFinding]bool{}
	for _, res := range r.Results {
		for _, v := range res.Vulnerabilities {
			f := ScanFinding{ID: v.VulnerabilityID, Severity: v.Severity, Package: v.PkgName, Installed: v.InstalledVersion, Fixed: v.FixedVersion,
				Title: v.Title, Where: v.PkgPath}
			if f.Where == "" && res.Class != "os-pkgs" {
				f.Where = res.Target
			}
			if seen[f] {
				continue
			}
			seen[f] = true
			switch f.Severity {
			case "CRITICAL":
				sc.Critical++
			case "HIGH":
				sc.High++
			case "MEDIUM":
				sc.Medium++
			default:
				f.Severity = "LOW"
				sc.Low++
			}
			if f.Fixed != "" {
				sc.Fixable++
			}
			findings = append(findings, f)
		}
	}
	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if x, y := severityRank[a.Severity], severityRank[b.Severity]; x != y {
			return x < y
		}
		if (a.Fixed != "") != (b.Fixed != "") {
			return a.Fixed != ""
		}
		if a.Package != b.Package {
			return a.Package < b.Package
		}
		return a.ID < b.ID
	})
	if len(findings) > maxScanFindings {
		findings = findings[:maxScanFindings]
	}
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	if err := errors.Join(json.NewEncoder(z).Encode(findings), z.Close()); err != nil {
		return err
	}
	sc.Findings = buf.Bytes()

	job, ok := finishScan(repo, digest)
	if !ok {
		return ErrScanUnknown
	}
	sc.Image = job.image
	known, err := knownCritical(d, repo)
	if err != nil {
		return err
	}
	if err := d.SaveScan(sc); err != nil {
		return err
	}
	noteCritical(ctx, d, sc, findings, known)
	return nil
}

// knownCritical returns the critical vulnerabilities found in any image of repo so far.
func knownCritical(d *database.Database, repo string) (map[string]bool, error) {
	scans, err := d.ScansWithFindings(repo)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, sc := range scans {
		list, err := readFindings(sc.Findings)
		if err != nil {
			return nil, err
		}
		for _, f := range list {
			if f.Severity == "CRITICAL" {
				known[f.ID] = true
			}
		}
	}
	return known, nil
}

// noteCritical records critical vulnerabilities the repository did not have before. Every push of the same
// base image would otherwise repeat the same message.
func noteCritical(ctx context.Context, d *database.Database, sc database.Scan, findings []ScanFinding, known map[string]bool) {
	var fresh []string
	listed := map[string]bool{}
	for _, f := range findings {
		if f.Severity != "CRITICAL" || known[f.ID] || listed[f.ID] {
			continue
		}
		listed[f.ID] = true
		text := f.ID + " in " + f.Package
		if f.Fixed != "" {
			text += " (fixed in " + f.Fixed + ")"
		}
		fresh = append(fresh, text)
	}
	if len(fresh) == 0 {
		return
	}
	target := sc.Image
	if images, err := d.GetImagesByRepository(sc.Repository); err == nil {
		for _, img := range images {
			if img.Digest == sc.Image && ValidateTag(img.Tag) {
				target = img.Tag
				break
			}
		}
	}
	noun := "vulnerabilities"
	if len(fresh) == 1 {
		noun = "vulnerability"
	}
	detail := fmt.Sprintf("%d new critical %s: %s", len(fresh), noun, strings.Join(fresh[:min(len(fresh), 3)], ", "))
	if len(fresh) > 3 {
		detail += fmt.Sprintf(" and %d more", len(fresh)-3)
	}
	Record(ctx, d, Event{Action: ActionVulnerable, Repository: sc.Repository, Target: target, Digest: sc.Image, Detail: detail})
}

func readFindings(b []byte) ([]ScanFinding, error) {
	list := []ScanFinding{}
	if len(b) == 0 {
		return list, nil
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return list, json.NewDecoder(z).Decode(&list)
}

func scanOf(d *database.Database, repo, digest string) (*ScanResult, error) {
	sc, err := d.GetScan(repo, digest)
	if errors.Is(err, database.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	list, err := readFindings(sc.Findings)
	if err != nil {
		return nil, err
	}
	return &ScanResult{ScannedAt: sc.ScannedAt, Critical: sc.Critical, High: sc.High, Medium: sc.Medium, Low: sc.Low, Fixable: sc.Fixable,
		Error: sc.Error, System: sc.System, EndOfLife: sc.EndOfLife, Findings: list, Omitted: sc.Critical + sc.High + sc.Medium + sc.Low - len(list)}, nil
}

// scannerAtWork: it asks once a minute, but is silent while it looks at an image.
func scannerAtWork() bool {
	seen := ScannerSeen()
	return seen != nil && time.Since(*seen) < scanLease
}

// RequestScan puts an image first in line.
func RequestScan(ctx context.Context, d *database.Database, repo, ref string) error {
	if !scannerAtWork() {
		return ErrNoScanner
	}
	images, err := d.GetImagesByRepository(repo)
	if err != nil {
		return err
	}
	for _, img := range images {
		if img.Tag == ref || img.Digest == ref {
			scanMu.Lock()
			scanRequests[repo+"@"+img.Digest] = time.Now()
			scanMu.Unlock()
			return nil
		}
	}
	return ErrManifestNotFound
}

// ScannedImage is a line of the overview.
type ScannedImage struct {
	Repository string     `json:"repository"`
	Tags       []string   `json:"tags"`
	Digest     string     `json:"digest"`
	PushedAt   time.Time  `json:"pushed_at"`
	ScannedAt  *time.Time `json:"scanned_at"`
	Critical   int        `json:"critical"`
	High       int        `json:"high"`
	Medium     int        `json:"medium"`
	Low        int        `json:"low"`
	Fixable    int        `json:"fixable"`
	Error      string     `json:"error"`
}

// ScanOverview lists the images the settings ask for, the worst first.
func ScanOverview(d *database.Database) ([]ScannedImage, error) {
	s, err := LoadScanSettings(d)
	if err != nil {
		return nil, err
	}
	scanMu.Lock()
	targets, err := scanTargets(d, s)
	scanMu.Unlock()
	if err != nil {
		return nil, err
	}
	scans, err := d.Scans()
	if err != nil {
		return nil, err
	}
	byImage := map[string]database.Scan{}
	for _, sc := range scans {
		key := sc.Repository + "@" + sc.Image
		if old, ok := byImage[key]; !ok || sc.AttemptedAt.After(old.AttemptedAt) {
			byImage[key] = sc
		}
	}
	out := []ScannedImage{}
	for _, t := range targets {
		sc := byImage[t.repo+"@"+t.image]
		out = append(out, ScannedImage{Repository: t.repo, Tags: t.tags, Digest: t.image, PushedAt: t.pushed, ScannedAt: sc.ScannedAt,
			Critical: sc.Critical, High: sc.High, Medium: sc.Medium, Low: sc.Low, Fixable: sc.Fixable, Error: sc.Error})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		for _, v := range [][2]int{{a.Critical, b.Critical}, {a.High, b.High}, {a.Medium, b.Medium}, {a.Low, b.Low}} {
			if v[0] != v[1] {
				return v[0] > v[1]
			}
		}
		if a.Repository != b.Repository {
			return a.Repository < b.Repository
		}
		return a.PushedAt.After(b.PushedAt)
	})
	return out, nil
}
