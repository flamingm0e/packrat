package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/platform"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Upstream releases (owner, 2026-12-06, option 2): SnapRAID and mergerfs
// install at the versions Packrat is tested with; Storage tools also shows
// when upstream has a newer release and can install that one on request,
// marked untested. Read from GitHub's releases API, cached.

type upstreamRepo struct {
	repo   string // owner/name on GitHub
	tested string
}

var upstreams = map[string]upstreamRepo{
	"snapraid": {"amadvance/snapraid", platform.SnapRAIDVersion},
	"mergerfs": {"trapexit/mergerfs", platform.MergerfsVersion},
}

// assetVersion is the version in a release file's name when it's the
// package this system installs (EL10 RPM, Debian .deb), "" otherwise.
func assetVersion(p platform.Info, key, name string) string {
	var re *regexp.Regexp
	switch {
	case p.Family == platform.FamilyDebian && key == "snapraid":
		re = regexp.MustCompile(`^snapraid_([0-9]+(\.[0-9]+){1,3})-1_amd64\.deb$`)
	case p.Family == platform.FamilyDebian && key == "mergerfs":
		re = regexp.MustCompile(`^mergerfs_([0-9]+(\.[0-9]+){1,3})\.debian-` + regexp.QuoteMeta(p.Codename) + `_amd64\.deb$`)
	case key == "snapraid":
		re = regexp.MustCompile(`^snapraid-([0-9]+(\.[0-9]+){1,3})-1\.x86_64\.rpm$`)
	case key == "mergerfs":
		re = regexp.MustCompile(`^mergerfs-([0-9]+(\.[0-9]+){1,3})-1\.el10\.x86_64\.rpm$`)
	default:
		return ""
	}
	if m := re.FindStringSubmatch(name); m != nil && sys.ToolReleaseURL(p.ToolURL(key, m[1])) {
		return m[1]
	}
	return ""
}

type upstreamRelease struct {
	version string // "" = unknown (no answer, or no EL10 RPM in it)
	at      time.Time
}

// upstreamCache: one answer per repo, kept 12 hours (an hour after a
// failure), so the Storage tools card doesn't ask GitHub every minute.
type upstreamCache struct {
	mu   sync.Mutex
	seen map[string]upstreamRelease
}

// GitHubAPI is where packratd asks for releases (Manager.UpstreamAPI).
const GitHubAPI = "https://api.github.com"

// upstreamLatest is upstream's newest release of key with this system's
// package (EL10 RPM, Debian .deb).
func (m *Manager) upstreamLatest(ctx context.Context, key string) string {
	up, ok := upstreams[key]
	if !ok || m.UpstreamAPI == "" {
		return ""
	}
	m.up.mu.Lock()
	if m.up.seen == nil {
		m.up.seen = map[string]upstreamRelease{}
	}
	if r, ok := m.up.seen[key]; ok {
		ttl := 12 * time.Hour
		if r.version == "" {
			ttl = time.Hour
		}
		if time.Since(r.at) < ttl {
			m.up.mu.Unlock()
			return r.version
		}
	}
	m.up.mu.Unlock()
	v := fetchLatest(ctx, m.UpstreamAPI, up, func(name string) string { return assetVersion(m.Platform, key, name) })
	m.up.mu.Lock()
	m.up.seen[key] = upstreamRelease{version: v, at: tz.Now()}
	m.up.mu.Unlock()
	return v
}

func fetchLatest(ctx context.Context, api string, up upstreamRepo, version func(string) string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+"/repos/"+up.repo+"/releases/latest", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "packrat")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var rel struct {
		Prerelease bool `json:"prerelease"`
		Assets     []struct {
			Name string `json:"name"`
		} `json:"assets"`
	}
	if json.NewDecoder(resp.Body).Decode(&rel) != nil || rel.Prerelease {
		return ""
	}
	for _, a := range rel.Assets {
		if v := version(a.Name); v != "" {
			return v
		}
	}
	return ""
}

var versionRe = regexp.MustCompile(`[0-9]+(\.[0-9]+){1,3}`)

// newerVersion: a is a later dotted version than b.
func newerVersion(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}
