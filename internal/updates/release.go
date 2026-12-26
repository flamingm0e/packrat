package updates

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	neturl "net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/notify"
	"packrat/internal/release"
	"packrat/internal/sys"
	"packrat/internal/version"
)

// Packrat releases (owner decision 2026-12-05, question 13): a signed
// manifest next to the files, on packrat.jmf.tech (owner, 2026-12-15).
// Packrat lists the releases from the feed (a list in the shape of Gitea's
// releases API: the public site's releases/feed.json, or a Gitea
// repository's releases), checks the
// manifest's signature against the key built into packratd and every
// file's sha256, replaces packratd and pkr (keeping the old ones as
// .previous) and restarts packratd. On a package install (Phase 7, owner
// 2026-12-07) it downloads and checks the release's .rpm or .deb instead,
// and the job installs it with dnf or apt in its own unit (the package
// restarts packratd); going back installs the previous release's package
// from the feed.

// feedTokenFile holds the token for a private release feed.
const feedTokenFile = sys.SecretsDir + "/release-feed.token"

// Release is one Packrat release that verified.
type Release struct {
	Version    string    `json:"version"`
	Channel    string    `json:"channel"`
	Date       time.Time `json:"date"`
	Notes      string    `json:"notes,omitempty"`
	Size       int64     `json:"size"` // packratd and pkr, or the package, for this machine
	Prerelease bool      `json:"prerelease"`
	Tag        string    `json:"tag"`
	files      map[string]string
	manifest   *release.Manifest
}

// ReleaseView is the Packrat card.
type ReleaseView struct {
	Running string `json:"running"`
	// Dev: the running packratd isn't a release (a development build).
	Dev     bool   `json:"dev"`
	Channel string `json:"channel"`
	Feed    bool   `json:"feed"`
	// Latest is the newest release on the channel whose signature checks.
	Latest *Release `json:"latest,omitempty"`
	// Available: Latest is newer than what runs (or this is a dev build).
	Available bool       `json:"available"`
	CheckedAt *time.Time `json:"checked_at,omitempty"` // nil: not checked since packratd started
	Error     string     `json:"error,omitempty"`
	// Previous is the version kept to go back to ("" = none).
	Previous string `json:"previous,omitempty"`
	// Installing: a download, check or swap is under way.
	Installing string `json:"installing,omitempty"`
	CanInstall bool   `json:"can_install"` // the binaries' folder is known, or a package installed Packrat
	// Install is how a release installs here: rpm or deb (Packrat came as
	// that package: dnf or apt installs the release's package), programs
	// (packratd and pkr are replaced where they are), or "" (unknown).
	Install string `json:"install"`
}

// giteaRelease is the part of Gitea's release JSON Packrat reads.
type giteaRelease struct {
	ID         int64     `json:"id"`
	Tag        string    `json:"tag_name"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Published  time.Time `json:"published_at"`
	Assets     []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

type releaseState struct {
	mu sync.Mutex
	// cancel stops a download; committing is set once the programs are
	// being replaced, and from then on it can't be canceled (#106).
	cancel     context.CancelFunc
	committing bool
	checked    time.Time
	latest     *Release
	// source is the channel and feed latest was checked on: a release
	// from other settings is never shown or installed (#152).
	source    string
	err       string
	busy      string // what is under way
	done      bool
	result    string
	failure   error
	restarted bool
	// pkgCmd installs the downloaded package (package installs); pkgWas
	// is the version it replaces.
	pkgCmd []string
	pkgWas string
}

func (m *Manager) pubKey() ed25519.PublicKey {
	if m.PublicKey != nil {
		return m.PublicKey
	}
	return release.PublicKey
}

func (m *Manager) client() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

func (m *Manager) feedGet(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "packrat/"+version.Version)
	// The private feed's token goes only to the feed's own server: the
	// feed lists the asset URLs, and one elsewhere must not get it (#165).
	if sameOrigin(url, m.settings().FeedURL()) {
		if b, err := m.Host.ReadFile(feedTokenFile); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				req.Header.Set("Authorization", "token "+t)
			}
		}
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", url, limit)
	}
	return b, nil
}

// sameOrigin reports whether two URLs have the same scheme, host and port.
func sameOrigin(a, b string) bool {
	ua, err := neturl.Parse(a)
	if err != nil || ua.Host == "" {
		return false
	}
	ub, err := neturl.Parse(b)
	if err != nil || ub.Host == "" {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// CheckReleasesNow is the System page's check when it opens (owner,
// 2026-12-06: "when you open the System page it checks automatically"),
// only with automatic release checks on (owner, 2026-12-07):
// the feed only (not dnf), skipped when a check ran in the last minute so
// reopening the page doesn't ask the feed again and again.
func (m *Manager) CheckReleasesNow(ctx context.Context) (*ReleaseView, error) {
	m.rel.mu.Lock()
	recent := !m.rel.checked.IsZero() && m.now().Sub(m.rel.checked) < time.Minute
	m.rel.mu.Unlock()
	if recent || !m.settings().AutoCheck {
		return m.ReleaseView(), nil
	}
	return m.CheckReleases(ctx)
}

// CheckReleases reads the feed and keeps the newest release on the
// channel whose manifest is signed by the Packrat release key.
func (m *Manager) CheckReleases(ctx context.Context) (*ReleaseView, error) {
	u := m.settings()
	st := &m.rel
	feed := u.FeedURL()
	if feed == "" {
		m.forgetReleases()
		return m.ReleaseView(), nil
	}
	latest, err := m.newestRelease(ctx, feed, u.Channel)
	st.mu.Lock()
	if releaseSource(m.settings()) != releaseSource(u) {
		// the channel or feed changed while this check ran
		st.mu.Unlock()
		return m.ReleaseView(), nil
	}
	st.checked = m.now().UTC()
	st.latest, st.err, st.source = latest, "", releaseSource(u)
	if err != nil {
		st.err = err.Error()
	}
	st.mu.Unlock()
	return m.ReleaseView(), nil
}

// releaseSource names where release checks look: the channel and feed.
func releaseSource(u config.Updates) string { return u.Channel + " " + u.FeedURL() }

// forgetReleases drops the last release check, as if none had run.
func (m *Manager) forgetReleases() {
	st := &m.rel
	st.mu.Lock()
	st.latest, st.err, st.checked, st.source = nil, "", time.Time{}, ""
	st.mu.Unlock()
}

// currentLatest is the checked release, if it was checked on the channel
// and feed set now (st.mu held).
func (st *releaseState) currentLatest(u config.Updates) *Release {
	if st.source != releaseSource(u) {
		return nil
	}
	return st.latest
}

func (m *Manager) newestRelease(ctx context.Context, feed, channel string) (*Release, error) {
	rels, problems, err := m.feedReleases(ctx, feed, channel)
	if err != nil {
		return nil, err
	}
	var best *Release // the highest verified version, whatever the feed's order (#110)
	for _, rel := range rels {
		if best == nil || newerVersion(rel.Version, best.Version) {
			best = rel
		}
	}
	if best != nil {
		return best, nil
	}
	if len(problems) > 0 {
		return nil, errors.New("no usable release: " + strings.Join(problems, "; "))
	}
	return nil, nil
}

// feedReleases reads the feed's newest releases on the channel (Beta also
// lists Stable ones) and returns those whose manifest is signed by the
// Packrat release key and that have files for this machine, with what was
// wrong with the others.
func (m *Manager) feedReleases(ctx context.Context, feed, channel string) ([]*Release, []string, error) {
	b, err := m.feedGet(ctx, feed+"?limit=20", 2<<20)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the release feed: %w", err)
	}
	var rs []giteaRelease
	if err := json.Unmarshal(b, &rs); err != nil {
		return nil, nil, fmt.Errorf("the release feed isn't a release list: %w", err)
	}
	var problems []string
	var out []*Release
	pkg := sys.SelfPackage()
	for _, r := range rs {
		if r.Draft || (r.Prerelease && channel != release.Beta) {
			continue
		}
		urls := map[string]string{}
		for _, a := range r.Assets {
			urls[a.Name] = a.URL
		}
		if urls[release.ManifestName] == "" || urls[release.SignatureName] == "" {
			problems = append(problems, r.Tag+": no signed manifest")
			continue
		}
		man, err := m.feedGet(ctx, urls[release.ManifestName], 1<<20)
		if err != nil {
			problems = append(problems, r.Tag+": "+err.Error())
			continue
		}
		sig, err := m.feedGet(ctx, urls[release.SignatureName], 4<<10)
		if err != nil {
			problems = append(problems, r.Tag+": "+err.Error())
			continue
		}
		mf, err := release.VerifyWith(m.pubKey(), man, sig)
		if err != nil {
			problems = append(problems, r.Tag+": "+err.Error())
			continue
		}
		if mf.Channel == release.Beta && channel != release.Beta {
			continue
		}
		rel := &Release{Version: mf.Version, Channel: mf.Channel, Notes: mf.Notes, Prerelease: r.Prerelease, Tag: r.Tag, files: urls, manifest: mf}
		rel.Date, _ = time.Parse(time.RFC3339, mf.Date)
		if rel.Date.IsZero() {
			rel.Date = r.Published
		}
		if pkg != "" {
			f, has := mf.PackageFile(pkg, runtime.GOARCH)
			if !has || urls[f.Name] == "" {
				problems = append(problems, r.Tag+": no ."+pkg+" package for "+runtime.GOARCH)
				continue
			}
			rel.Size = f.Size
			out = append(out, rel)
			continue
		}
		ok := true
		for _, b := range sys.SelfBinaries {
			f, has := mf.File(b + "-" + runtime.GOOS + "-" + runtime.GOARCH)
			if !has || urls[f.Name] == "" {
				ok = false
				break
			}
			rel.Size += f.Size
		}
		if !ok {
			problems = append(problems, r.Tag+": no "+runtime.GOOS+"/"+runtime.GOARCH+" files")
			continue
		}
		out = append(out, rel)
	}
	return out, problems, nil
}

// ReleaseView is the Packrat card's state.
func (m *Manager) ReleaseView() *ReleaseView {
	u := m.settings()
	st := &m.rel
	st.mu.Lock()
	defer st.mu.Unlock()
	v := &ReleaseView{Running: version.Version, Dev: !isRelease(version.Version), Channel: u.Channel, Feed: u.FeedURL() != "",
		Latest: st.currentLatest(u), Error: st.err, Installing: st.busy}
	switch {
	case sys.SelfPackage() != "":
		v.Install, v.CanInstall = sys.SelfPackage(), true
	case sys.SelfDir() != "":
		v.Install, v.CanInstall = "programs", true
	}
	if !st.checked.IsZero() && st.source == releaseSource(u) {
		t := st.checked
		v.CheckedAt = &t
	} else {
		v.Error = ""
	}
	if m.KV != nil {
		v.Previous, _ = m.KV.Value(previousKey)
	}
	if v.Latest != nil {
		v.Available = v.Dev || newerVersion(v.Latest.Version, version.Version)
	}
	return v
}

const previousKey = "release_previous"

// isRelease reports whether v is a release version (0.10.0, v0.11.0-beta.1)
// rather than a development build (a git commit).
func isRelease(v string) bool {
	_, ok := semver(v)
	return ok
}

// semVersion is a version split into its numbers and its pre-release
// identifiers (0.10.0-beta.1: 0 10 0, beta 1).
type semVersion struct {
	core [3]int
	pre  []string // none: a final release
}

// semver parses v (a leading v, and build metadata after +, are left
// out).
func semver(v string) (semVersion, bool) {
	var out semVersion
	v = strings.TrimPrefix(v, "v")
	v, _, _ = strings.Cut(v, "+")
	main, pre, hasPre := strings.Cut(v, "-")
	parts := strings.Split(main, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out.core[i] = n
	}
	if hasPre {
		out.pre = strings.Split(pre, ".")
	}
	return out, true
}

// compare orders versions as SemVer 2.0 does (#165): by the numbers, then
// a final release after its pre-releases, then the pre-release
// identifiers one by one: numbers by value and below words, words in
// ASCII order, and a shorter list first when the rest is equal
// (beta.2 < beta.11 < rc.1 < final).
func (a semVersion) compare(b semVersion) int {
	for i := range a.core {
		if a.core[i] != b.core[i] {
			return cmpInt(a.core[i], b.core[i])
		}
	}
	switch {
	case len(a.pre) == 0 && len(b.pre) == 0:
		return 0
	case len(a.pre) == 0:
		return 1
	case len(b.pre) == 0:
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		x, errX := strconv.Atoi(a.pre[i])
		y, errY := strconv.Atoi(b.pre[i])
		numX, numY := errX == nil && x >= 0, errY == nil && y >= 0
		switch {
		case numX && numY:
			if x != y {
				return cmpInt(x, y)
			}
		case numX:
			return -1
		case numY:
			return 1
		default:
			if c := strings.Compare(a.pre[i], b.pre[i]); c != 0 {
				return c
			}
		}
	}
	return cmpInt(len(a.pre), len(b.pre))
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// newerVersion reports whether release a is newer than b.
func newerVersion(a, b string) bool {
	x, okA := semver(a)
	y, okB := semver(b)
	if !okA || !okB {
		return okA && !okB
	}
	return x.compare(y) > 0
}

// AutoRelease is the release to install automatically in the window: only on
// Stable, only when automatic Packrat releases are on, only a newer
// release than what runs (never over a development build).
func (m *Manager) AutoRelease() string {
	u := m.settings()
	if !u.AutoPackrat || u.Channel != release.Stable {
		return ""
	}
	v := m.ReleaseView()
	if v.Latest == nil || v.Dev || !v.Available || v.Latest.Channel != release.Stable {
		return ""
	}
	return v.Latest.Version
}

// ReleaseStart downloads, checks and installs a release (or, with
// "previous", puts the kept programs back) in the background; the job
// follows it with ReleaseProgress.
func (m *Manager) ReleaseStart(ctx context.Context, ver string) error {
	u := m.settings()
	st := &m.rel
	st.mu.Lock()
	if st.busy != "" {
		st.mu.Unlock()
		return errors.New("a release install is already under way")
	}
	latest := st.currentLatest(u)
	st.busy, st.done, st.result, st.failure = "Starting", false, "", nil
	st.pkgCmd, st.pkgWas = nil, ""
	wctx, cancel := context.WithCancel(context.Background())
	st.cancel, st.committing = cancel, false
	st.mu.Unlock()
	if ver != "previous" && (latest == nil || latest.Version != ver) {
		m.releaseDone("", fmt.Errorf("release %s is no longer the newest on the %s channel of the feed: check again", ver, u.Channel))
		return nil
	}
	go func() {
		if ver == "previous" {
			m.releaseDone(m.restorePrevious(wctx))
			return
		}
		m.releaseDone(m.install(wctx, latest))
	}()
	return nil
}

func (m *Manager) releaseStep(s string) {
	m.rel.mu.Lock()
	m.rel.busy = s
	m.rel.mu.Unlock()
	if m.Jobs != nil {
		go m.Jobs.Wake() // the job shows the new step now
	}
}

func (m *Manager) releaseDone(result string, err error) {
	st := &m.rel
	st.mu.Lock()
	st.busy, st.done, st.result, st.failure = "", true, result, err
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	st.committing = false
	st.mu.Unlock()
	if m.Jobs != nil {
		go m.Jobs.Wake() // the job ends now, not at the runner's next tick
	}
}

// ReleaseProgress says what an install is doing, or how it ended.
func (m *Manager) ReleaseProgress() (step string, done bool, result string, err error) {
	st := &m.rel
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.busy, st.done, st.result, st.failure
}

func (m *Manager) replacer() (sys.SelfReplacer, error) {
	r, ok := m.Host.(sys.SelfReplacer)
	if !ok || sys.SelfDir() == "" {
		return nil, errors.New("Packrat doesn't know where packratd and pkr are installed")
	}
	return r, nil
}

func (m *Manager) install(ctx context.Context, rel *Release) (string, error) {
	if sys.SelfPackage() != "" {
		return m.downloadPackage(ctx, rel, false)
	}
	rep, err := m.replacer()
	if err != nil {
		return "", err
	}
	data := map[string][]byte{}
	for _, b := range sys.SelfBinaries {
		f, _ := rel.manifest.File(b + "-" + runtime.GOOS + "-" + runtime.GOARCH)
		m.releaseStep("Downloading " + f.Name)
		body, err := m.feedGet(ctx, rel.files[f.Name], f.Size)
		if err != nil {
			return "", fmt.Errorf("downloading %s: %w", f.Name, err)
		}
		m.releaseStep("Checking " + f.Name)
		if err := release.CheckFile(f, bytes.NewReader(body)); err != nil {
			return "", err
		}
		data[b] = body
	}
	// From here the programs are replaced: no more canceling (#106).
	m.rel.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.rel.mu.Unlock()
		return "", errors.New("canceled before anything was replaced")
	}
	m.rel.committing = true
	m.rel.mu.Unlock()
	m.releaseStep("Installing")
	was := version.Version
	// both at once: the kept pair becomes .previous only when both new
	// programs are in place (#107)
	var noPrev *sys.ErrNoPrevious
	switch err := rep.ReplacePair(data); {
	case errors.As(err, &noPrev):
		// installed all the same: say so, with no version to go back to
		if m.KV != nil {
			m.KV.SetValue(previousKey, "") //nolint:errcheck
		}
		slog.Warn("Packrat release installed without a previous pair", "version", rel.Version, "was", was, "err", noPrev.Err)
		return fmt.Sprintf("Installed Packrat %s (was %s) · packratd restarts. The old programs couldn't be kept (%v), so going back to %s isn't possible", rel.Version, was, noPrev.Err, was), nil
	case err != nil:
		return "", err
	}
	if m.KV != nil {
		m.KV.SetValue(previousKey, was) //nolint:errcheck
	}
	slog.Info("Packrat release installed", "version", rel.Version, "was", was)
	return fmt.Sprintf("Installed Packrat %s (was %s; the old programs are kept to go back) · packratd restarts", rel.Version, was), nil
}

func (m *Manager) restorePrevious(ctx context.Context) (string, error) {
	prev := ""
	if m.KV != nil {
		prev, _ = m.KV.Value(previousKey)
	}
	if prev == "" {
		return "", errors.New("there is no previous Packrat to go back to")
	}
	if sys.SelfPackage() != "" {
		return m.previousPackage(ctx, prev)
	}
	rep, err := m.replacer()
	if err != nil {
		return "", err
	}
	if err := rep.RestorePreviousPair(); err != nil {
		return "", err
	}
	if m.KV != nil {
		m.KV.SetValue(previousKey, version.Version) //nolint:errcheck
	}
	return fmt.Sprintf("Went back to Packrat %s (was %s) · packratd restarts", prev, version.Version), nil
}

// downloadPackage downloads the release's package for this system,
// checks it against the signed manifest and keeps it in sys.ReleaseDir;
// the job then installs it with ReleasePackageCmd.
func (m *Manager) downloadPackage(ctx context.Context, rel *Release, downgrade bool) (string, error) {
	keeper, ok := m.Host.(sys.ReleasePackageKeeper)
	if !ok {
		return "", errors.New("Packrat can't keep a downloaded package here")
	}
	pkg := sys.SelfPackage()
	f, has := rel.manifest.PackageFile(pkg, runtime.GOARCH)
	if !has || rel.files[f.Name] == "" {
		return "", fmt.Errorf("release %s has no .%s package for %s", rel.Version, pkg, runtime.GOARCH)
	}
	m.releaseStep("Downloading " + f.Name)
	body, err := m.feedGet(ctx, rel.files[f.Name], f.Size)
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", f.Name, err)
	}
	m.releaseStep("Checking " + f.Name)
	if err := release.CheckFile(f, bytes.NewReader(body)); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", errors.New("canceled: nothing was installed")
	}
	path, err := keeper.KeepReleasePackage(f.Name, body)
	if err != nil {
		return "", err
	}
	m.rel.mu.Lock()
	m.rel.pkgCmd, m.rel.pkgWas = sys.PackageInstallCmd(path, downgrade), version.Version
	m.rel.mu.Unlock()
	return "Downloaded and checked " + f.Name, nil
}

// previousPackage finds the release that ran before on the feed (any
// channel) and downloads its package to go back to.
func (m *Manager) previousPackage(ctx context.Context, prev string) (string, error) {
	u := m.settings()
	if u.FeedURL() == "" {
		return "", errors.New("no release feed: going back downloads Packrat " + prev + "'s package from it")
	}
	rels, _, err := m.feedReleases(ctx, u.FeedURL(), release.Beta)
	if err != nil {
		return "", err
	}
	for _, rel := range rels {
		if strings.TrimPrefix(rel.Version, "v") == strings.TrimPrefix(prev, "v") {
			return m.downloadPackage(ctx, rel, true)
		}
	}
	return "", fmt.Errorf("Packrat %s isn't on the release feed with a .%s package, so Packrat can't go back to it", prev, sys.SelfPackage())
}

// ReleasePackageCmd is the command that installs the package a release
// install downloaded (nil: none; a programs install), and the version it
// replaces. The job runs it in its own unit.
func (m *Manager) ReleasePackageCmd() ([]string, string) {
	m.rel.mu.Lock()
	defer m.rel.mu.Unlock()
	return m.rel.pkgCmd, m.rel.pkgWas
}

// ReleaseInstalled records the version a package install replaced, to go
// back to.
func (m *Manager) ReleaseInstalled(was string) {
	if m.KV != nil && was != "" {
		m.KV.SetValue(previousKey, was) //nolint:errcheck
	}
}

// ReleaseInstall is how releases install here: rpm, deb, programs or "".
func (m *Manager) ReleaseInstall() string { return m.ReleaseView().Install }

// RestartSelf restarts packratd a moment later, so the finished job is
// saved first.
func (m *Manager) RestartSelf() {
	st := &m.rel
	st.mu.Lock()
	if st.restarted {
		st.mu.Unlock()
		return
	}
	st.restarted = true
	st.mu.Unlock()
	go func() {
		time.Sleep(2 * time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := m.Host.Run(ctx, sys.RestartSelfCmd[0], sys.RestartSelfCmd[1:]...); err != nil {
			slog.Warn("restarting packratd after a release", "err", err)
		}
	}()
}

// SaveFeedToken keeps (or, empty, drops) the token for a private feed.
func (m *Manager) SaveFeedToken(token string) error {
	w, ok := m.Host.(sys.Writer)
	if !ok {
		return errors.New("can't write the token")
	}
	return w.WriteFile(feedTokenFile, []byte(strings.TrimSpace(token)+"\n"))
}

// Conditions are the alerts updates keep open: a newer Packrat release
// while automatic releases are off ("Packrat tells you").
func (m *Manager) Conditions() map[string]notify.Condition {
	out := map[string]notify.Condition{}
	v := m.ReleaseView()
	if v.Latest == nil || !v.Available || v.Dev || m.AutoRelease() != "" {
		return out
	}
	out["release_available:"+v.Latest.Version] = notify.Condition{Event: "release_available", Title: "Packrat " + v.Latest.Version + " is available",
		Detail: "You run " + v.Running + ". Install it on System › Updates, or with pkr update install packrat.", Link: "/system"}
	return out
}

// ReleaseCancel stops a release install that is still downloading or
// checking. Once the programs are being replaced it refuses: stopping
// halfway would leave packratd and pkr from different releases (#106).
func (m *Manager) ReleaseCancel() error {
	st := &m.rel
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.busy == "" {
		return nil // nothing under way
	}
	if st.committing {
		return errors.New("Packrat is replacing packratd and pkr: that can't be stopped halfway; it takes a moment")
	}
	if st.cancel != nil {
		st.cancel()
	}
	return nil
}
