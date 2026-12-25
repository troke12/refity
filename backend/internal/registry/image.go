package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	godigest "github.com/opencontainers/go-digest"
	"refity/backend/internal/database"
)

// maxConfigBytes caps an image config that is read into memory; real ones are a few kilobytes.
const maxConfigBytes = 8 << 20

// ImageInfo describes one image: its platforms with settings and layers.
type ImageInfo struct {
	Digest string `json:"digest"`
	// PullDigest is what docker shows and pins; it differs for images pushed in Docker's older format.
	PullDigest string         `json:"pull_digest"`
	Size       int64          `json:"size"`
	Tags       []string       `json:"tags"`
	PushedAt   *time.Time     `json:"pushed_at"`
	Pulls      int64          `json:"pulls"`
	LastPullAt *time.Time     `json:"last_pull_at"`
	Platforms  []PlatformInfo `json:"platforms"`
	// Mirrored: from Docker Hub. NotPulled counts its platforms nobody has pulled, which are not stored.
	Mirrored  bool `json:"mirrored"`
	NotPulled int  `json:"not_pulled"`
	// Scanner: one is at work, so a scan can be asked for.
	Scanner bool `json:"scanner"`
}

type PlatformInfo struct {
	Digest       string            `json:"digest"`
	OS           string            `json:"os"`
	Architecture string            `json:"architecture"`
	Variant      string            `json:"variant"`
	Size         int64             `json:"size"`
	Created      *time.Time        `json:"created"`
	User         string            `json:"user"`
	WorkingDir   string            `json:"working_dir"`
	Entrypoint   []string          `json:"entrypoint"`
	Cmd          []string          `json:"cmd"`
	Env          []string          `json:"env"`
	Ports        []string          `json:"ports"`
	Volumes      []string          `json:"volumes"`
	Labels       map[string]string `json:"labels"`
	Layers       []LayerInfo       `json:"layers"`
	// Error: the settings could not be read. The layers are still right.
	Error string `json:"error,omitempty"`
	// Scan is what the scanner found, if it has looked at this platform.
	Scan *ScanResult `json:"scan"`
}

// LayerInfo is one build step. Steps that only change settings have no digest.
type LayerInfo struct {
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	CreatedBy string `json:"created_by"`
}

type imageManifest struct {
	Config    descriptor   `json:"config"`
	Layers    []descriptor `json:"layers"`
	Manifests []struct {
		descriptor
		Platform struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			Variant      string `json:"variant"`
		} `json:"platform"`
		Annotations map[string]string `json:"annotations"`
	} `json:"manifests"`
}

type imageConfig struct {
	OS           string     `json:"os"`
	Architecture string     `json:"architecture"`
	Variant      string     `json:"variant"`
	Created      *time.Time `json:"created"`
	Config       struct {
		User         string
		WorkingDir   string
		Entrypoint   []string
		Cmd          []string
		Env          []string
		ExposedPorts map[string]struct{}
		Volumes      map[string]struct{}
		Labels       map[string]string
	} `json:"config"`
	History []struct {
		CreatedBy  string `json:"created_by"`
		EmptyLayer bool   `json:"empty_layer"`
	} `json:"history"`
}

// resolveManifest returns the manifest of a tag or digest. A digest that only the database still knows is
// taken from there.
func resolveManifest(ctx context.Context, d *database.Database, repo, ref string) ([]byte, error) {
	data, err := readManifest(ctx, manifestPathOf(repo, ref))
	if !isNotFound(err) || d == nil || !validDigest.MatchString(ref) {
		return data, err
	}
	contents, derr := d.GetManifestContents(repo)
	if derr != nil {
		return nil, derr
	}
	if c, ok := contents[ref]; ok && manifestHasDigest([]byte(c), ref) {
		return []byte(c), nil
	}
	return nil, err
}

// readConfig returns a small blob, from the spool or the cache if it is there, and checks its digest.
func readConfig(ctx context.Context, repo string, d descriptor) ([]byte, error) {
	if !validDigest.MatchString(d.Digest) || d.Size > maxConfigBytes {
		return nil, fmt.Errorf("unusable config descriptor")
	}
	p := blobPathOf(repo, d.Digest)
	var data []byte
	var err error
	if f, _, ok := openLocalBlob(p); ok {
		data, err = io.ReadAll(io.LimitReader(f, maxConfigBytes))
		f.Close()
	} else if data, err = sftpDriver.GetContent(ctx, p); err == nil {
		if rc := blobCache(); rc != nil {
			_ = rc.PutBytes(p, data, d.Digest)
		}
	}
	if err != nil {
		return nil, err
	}
	if godigest.FromBytes(data).String() != d.Digest {
		return nil, fmt.Errorf("the stored config is damaged")
	}
	return data, nil
}

// InspectImage describes the image a tag or digest stands for.
func InspectImage(ctx context.Context, d *database.Database, repo, ref string) (*ImageInfo, error) {
	if sftpDriver == nil {
		return nil, ErrStorage
	}
	data, err := resolveManifest(ctx, d, repo, ref)
	if isNotFound(err) {
		return nil, ErrManifestNotFound
	}
	if err != nil {
		return nil, ErrStorage
	}
	var m imageManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, ErrIncomplete
	}
	digests := manifestDigests(data)
	info := &ImageInfo{Digest: digests[0], PullDigest: digests[1], Tags: []string{}, Mirrored: isMirrored(repo)}

	images, err := d.GetImagesByRepository(repo)
	if err != nil {
		return nil, err
	}
	for _, img := range images {
		if (img.Digest == digests[0] || img.Digest == digests[1]) && ValidateTag(img.Tag) {
			info.Tags = append(info.Tags, img.Tag)
			if info.PushedAt == nil || img.CreatedAt.Before(*info.PushedAt) {
				info.PushedAt = &img.CreatedAt
			}
		}
	}
	sort.Strings(info.Tags)
	pulls, err := d.GetPulls(repo)
	if err != nil {
		return nil, err
	}
	if p := PullsOf(pulls, digests[0], digests[1]); p.Count > 0 {
		info.Pulls, info.LastPullAt = p.Count, &p.LastAt
	}

	if len(m.Manifests) == 0 {
		info.Platforms = []PlatformInfo{describePlatform(ctx, repo, digests[0], data)}
	} else {
		ctx, release := manySmallCalls(ctx)
		defer release()
		var children []int
		for i, c := range m.Manifests {
			// Build attestations sit next to the platforms and are no images.
			if validDigest.MatchString(c.Digest) && c.Annotations["vnd.docker.reference.type"] == "" && c.Platform.OS != "unknown" {
				children = append(children, i)
			}
		}
		info.Platforms = make([]PlatformInfo, len(children))
		order := make([]int, len(children))
		for i := range order {
			order[i] = i
		}
		_ = forEach(ctx, order, func(i int) error {
			c := m.Manifests[children[i]]
			p := PlatformInfo{Digest: c.Digest, Error: "not found in storage"}
			if b, err := readManifest(ctx, manifestPathOf(repo, c.Digest)); err == nil {
				p = describePlatform(ctx, repo, c.Digest, b)
			} else if !isNotFound(err) {
				p.Error = "storage did not answer"
			} else if info.Mirrored {
				return nil
			}
			if p.OS == "" {
				p.OS, p.Architecture = c.Platform.OS, c.Platform.Architecture
			}
			if p.Variant == "" {
				p.Variant = c.Platform.Variant
			}
			info.Platforms[i] = p
			return nil
		})
		info.Platforms = slices.DeleteFunc(info.Platforms, func(p PlatformInfo) bool { return p.Digest == "" })
		info.NotPulled = len(children) - len(info.Platforms)
	}
	info.Scanner = scannerAtWork()
	for i, p := range info.Platforms {
		if info.Platforms[i].Scan, err = scanOf(d, repo, p.Digest); err != nil {
			return nil, err
		}
		info.Size += p.Size
	}
	return info, nil
}

func describePlatform(ctx context.Context, repo, digest string, manifest []byte) PlatformInfo {
	p := PlatformInfo{Digest: digest, Entrypoint: []string{}, Cmd: []string{}, Env: []string{}, Ports: []string{}, Volumes: []string{},
		Labels: map[string]string{}, Layers: []LayerInfo{}}
	var m imageManifest
	if json.Unmarshal(manifest, &m) != nil {
		p.Error = "unreadable manifest"
		return p
	}
	layers := make([]LayerInfo, 0, len(m.Layers))
	for _, l := range m.Layers {
		p.Size += l.Size
		layers = append(layers, LayerInfo{Digest: l.Digest, Size: l.Size})
	}
	p.Layers = layers
	data, err := readConfig(ctx, repo, m.Config)
	var c imageConfig
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	if err != nil {
		p.Error = "the settings could not be read"
		if isNotFound(err) || os.IsNotExist(err) {
			p.Error = "the settings are missing in storage"
		}
		return p
	}
	p.OS, p.Architecture, p.Variant, p.Created = c.OS, c.Architecture, c.Variant, c.Created
	p.User, p.WorkingDir = c.Config.User, c.Config.WorkingDir
	p.Entrypoint, p.Cmd, p.Env = append(p.Entrypoint, c.Config.Entrypoint...), append(p.Cmd, c.Config.Cmd...), append(p.Env, c.Config.Env...)
	p.Ports, p.Volumes = keysOf(c.Config.ExposedPorts), keysOf(c.Config.Volumes)
	if c.Config.Labels != nil {
		p.Labels = c.Config.Labels
	}
	// The history names the command behind each layer, if it is complete.
	full := 0
	for _, h := range c.History {
		if !h.EmptyLayer {
			full++
		}
	}
	if full == len(layers) && full > 0 {
		steps := make([]LayerInfo, 0, len(c.History))
		for _, h := range c.History {
			step := LayerInfo{}
			if !h.EmptyLayer {
				step, layers = layers[0], layers[1:]
			}
			step.CreatedBy = strings.TrimSpace(h.CreatedBy)
			steps = append(steps, step)
		}
		p.Layers = steps
	}
	return p
}

func keysOf(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
