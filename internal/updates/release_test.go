package updates

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/release"
	"packrat/internal/sys"
	"packrat/internal/version"
)

// feed serves a Gitea-like release list: each release's manifest is
// signed with priv, and its files hold "<name> <version>".
type feed struct {
	priv     ed25519.PrivateKey
	releases []feedRelease
	srv      *httptest.Server
	auth     atomic.Value // the last request's Authorization
	hits     atomic.Int32
	// assets: another server the release list points the files at (nil:
	// the feed's own)
	assets *httptest.Server
}

type feedRelease struct {
	tag, version, channel string
	prerelease, draft     bool
	tamper                bool // the files don't match the manifest
}

func (f *feed) file(name, ver string) []byte { return []byte(name + " " + ver) }

// packages are a release's .rpm and .deb (amd64), named as nfpm names them.
func packages(ver string) []string {
	return []string{"packrat-" + ver + "-1.x86_64.rpm", "packrat_" + ver + "-1_amd64.deb"}
}

func (f *feed) handler(w http.ResponseWriter, r *http.Request) {
	f.auth.Store(r.Header.Get("Authorization"))
	f.serve(w, r)
}

func (f *feed) serve(w http.ResponseWriter, r *http.Request) {
	f.hits.Add(1)
	base := f.srv.URL
	if f.assets != nil {
		base = f.assets.URL
	}
	if r.URL.Path == "/api/v1/repos/me/packrat/releases" {
		var out []map[string]any
		for _, rl := range f.releases {
			var assets []map[string]any
			for _, n := range append([]string{release.ManifestName, release.SignatureName, "packratd-" + runtime.GOOS + "-" + runtime.GOARCH, "pkr-" + runtime.GOOS + "-" + runtime.GOARCH}, packages(rl.version)...) {
				assets = append(assets, map[string]any{"name": n, "size": 1, "browser_download_url": base + "/dl/" + rl.tag + "/" + n})
			}
			out = append(out, map[string]any{"id": 1, "tag_name": rl.tag, "draft": rl.draft, "prerelease": rl.prerelease, "published_at": "2026-12-04T10:00:00Z", "assets": assets})
		}
		json.NewEncoder(w).Encode(out)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/dl/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	for _, rl := range f.releases {
		if rl.tag != parts[0] {
			continue
		}
		man := f.manifest(rl)
		switch parts[1] {
		case release.ManifestName:
			w.Write(man)
		case release.SignatureName:
			w.Write(release.Sign(f.priv, man))
		default:
			b := f.file(strings.SplitN(parts[1], "-", 2)[0], rl.version)
			if strings.HasSuffix(parts[1], ".rpm") || strings.HasSuffix(parts[1], ".deb") {
				b = f.file(parts[1], rl.version)
			}
			if rl.tamper {
				b[len(b)-1] ^= 1 // same size, different bytes
			}
			w.Write(b)
		}
		return
	}
	http.NotFound(w, r)
}

func (f *feed) manifest(rl feedRelease) []byte {
	m := release.Manifest{Version: rl.version, Channel: rl.channel, Commit: "abc", Date: "2026-12-04T10:00:00Z", Notes: "- System › Updates\n- pkr update"}
	for _, b := range sys.SelfBinaries {
		body := f.file(b, rl.version)
		sum := sha256.Sum256(body)
		m.Files = append(m.Files, release.File{Name: b + "-" + runtime.GOOS + "-" + runtime.GOARCH, OS: runtime.GOOS, Arch: runtime.GOARCH, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])})
	}
	for _, n := range packages(rl.version) {
		body := f.file(n, rl.version)
		sum := sha256.Sum256(body)
		fl := release.File{Name: n, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}
		fl.OS, fl.Arch, fl.Package = release.DescribeFile(n)
		m.Files = append(m.Files, fl)
	}
	b, _ := json.Marshal(m)
	return b
}

func releaseRig(t *testing.T, rels ...feedRelease) (*Manager, *sys.Fake, *feed) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(nil)
	fd := &feed{priv: priv, releases: rels}
	fd.srv = httptest.NewTLSServer(http.HandlerFunc(fd.handler))
	t.Cleanup(fd.srv.Close)
	m, f := rig(t)
	m.HTTP, m.PublicKey = fd.srv.Client(), pub
	feedURL := fd.srv.URL + "/api/v1/repos/me/packrat/releases"
	if _, err := m.SaveSettings(SettingsChange{Feed: &feedURL}); err != nil {
		t.Fatal(err)
	}
	sys.SetSelfDir("/usr/local/bin")
	t.Cleanup(func() { sys.SetSelfDir("") })
	old := version.Version
	version.Version = "0.9.0"
	t.Cleanup(func() { version.Version = old })
	t.Cleanup(m.bg.Wait) // runs first: a background check still reads version.Version (#174)
	return m, f, fd
}

func waitRelease(t *testing.T, m *Manager) (string, error) {
	t.Helper()
	for i := 0; i < 200; i++ {
		_, done, res, err := m.ReleaseProgress()
		if done {
			return res, err
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the install never ended")
	return "", nil
}

func TestReleaseChannelsAndInstall(t *testing.T) {
	m, f, _ := releaseRig(t,
		feedRelease{tag: "v0.11.0-beta.1", version: "0.11.0-beta.1", channel: "beta", prerelease: true},
		feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"},
		feedRelease{tag: "v0.9.0", version: "0.9.0", channel: "stable"})
	ctx := context.Background()
	v, _ := m.CheckReleases(ctx)
	if v.Error != "" || v.Latest == nil || v.Latest.Version != "0.10.0" || !v.Available || v.Dev {
		t.Fatalf("stable = %+v", v)
	}
	if v.Latest.Notes == "" || v.Latest.Size == 0 {
		t.Errorf("notes and size = %+v", v.Latest)
	}
	beta := "beta"
	m.SaveSettings(SettingsChange{Channel: &beta})
	if v, _ = m.CheckReleases(ctx); v.Latest == nil || v.Latest.Version != "0.11.0-beta.1" {
		t.Fatalf("beta = %+v", v)
	}
	stable := "stable"
	m.SaveSettings(SettingsChange{Channel: &stable})
	m.CheckReleases(ctx)
	if err := m.ReleaseStart(ctx, "0.10.0"); err != nil {
		t.Fatal(err)
	}
	res, err := waitRelease(t, m)
	if err != nil || !strings.Contains(res, "Installed Packrat 0.10.0 (was 0.9.0") {
		t.Fatalf("install = %q, %v", res, err)
	}
	want := map[string]string{"/usr/local/bin/packratd": "packratd 0.10.0", "/usr/local/bin/pkr": "pkr 0.10.0"}
	for p, body := range want {
		if f.Written[p] != body {
			t.Errorf("%s = %q", p, f.Written[p])
		}
	}
	if prev, _ := m.KV.Value(previousKey); prev != "0.9.0" {
		t.Errorf("previous = %q", prev)
	}
}

// Both programs installed but the old pair couldn't be kept: the install
// is done, not failed, and there's no version to go back to (#165).
func TestReleaseInstalledWithoutPrevious(t *testing.T) {
	m, f, _ := releaseRig(t, feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"})
	ctx := context.Background()
	m.KV.SetValue(previousKey, "0.8.0") // from an earlier install: no longer true
	f.FailPrevious = true
	m.CheckReleases(ctx)
	if err := m.ReleaseStart(ctx, "0.10.0"); err != nil {
		t.Fatal(err)
	}
	res, err := waitRelease(t, m)
	if err != nil || !strings.Contains(res, "Installed Packrat 0.10.0") || !strings.Contains(res, "isn't possible") {
		t.Fatalf("install = %q, %v", res, err)
	}
	if prev, _ := m.KV.Value(previousKey); prev != "" {
		t.Errorf("previous = %q, want none", prev)
	}
}

func TestReleaseRefusesBadSignaturesAndFiles(t *testing.T) {
	m, f, fd := releaseRig(t, feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable", tamper: true})
	ctx := context.Background()
	m.CheckReleases(ctx)
	m.ReleaseStart(ctx, "0.10.0")
	if _, err := waitRelease(t, m); err == nil || !strings.Contains(err.Error(), "does not match the release") {
		t.Errorf("tampered file = %v", err)
	}
	for p := range f.Written {
		if strings.HasPrefix(p, "/usr/local/bin/") {
			t.Errorf("%s was replaced by a file that doesn't match", p)
		}
	}
	// a manifest signed by another key is no release at all
	_, other, _ := ed25519.GenerateKey(nil)
	fd.priv = other
	fd.releases[0].tamper = false
	v, _ := m.CheckReleases(ctx)
	if v.Latest != nil || !strings.Contains(v.Error, "not signed by the Packrat release key") {
		t.Errorf("wrong key = %+v", v)
	}
}

func TestReleaseFeedToken(t *testing.T) {
	m, f, fd := releaseRig(t, feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"})
	tok := "s3cret"
	if _, err := m.SaveSettings(SettingsChange{FeedToken: &tok}); err != nil {
		t.Fatal(err)
	}
	if f.Written[feedTokenFile] != "s3cret\n" {
		t.Fatalf("token file = %q", f.Written[feedTokenFile])
	}
	m.CheckReleases(context.Background())
	if fd.auth.Load() != "token s3cret" {
		t.Errorf("Authorization = %q", fd.auth.Load())
	}
}

// The token goes only to the feed's own server, never to asset URLs the
// feed points elsewhere (#165).
func TestReleaseFeedTokenStaysWithTheFeed(t *testing.T) {
	m, _, fd := releaseRig(t, feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"})
	var mu sync.Mutex // requests come in on goroutines of their own (#454)
	var elsewhere []string
	fd.assets = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		elsewhere = append(elsewhere, r.Header.Get("Authorization"))
		mu.Unlock()
		fd.serve(w, r)
	}))
	t.Cleanup(fd.assets.Close)
	tok := "s3cret"
	if _, err := m.SaveSettings(SettingsChange{FeedToken: &tok}); err != nil {
		t.Fatal(err)
	}
	v, _ := m.CheckReleases(context.Background())
	if v.Latest == nil {
		t.Fatalf("no release: %+v", v)
	}
	if fd.auth.Load() != "token s3cret" {
		t.Errorf("the feed itself: Authorization = %q", fd.auth.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(elsewhere) == 0 {
		t.Fatal("nothing was fetched from the other server")
	}
	for _, a := range elsewhere {
		if a != "" {
			t.Errorf("the other server got Authorization %q", a)
		}
	}
}

func TestSameOrigin(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"https://git.example.net/api/v1/x", "https://git.example.net/dl/y", true},
		{"https://GIT.example.net/a", "https://git.example.net/b", true},
		{"https://git.example.net:3000/a", "https://git.example.net/b", false},
		{"http://git.example.net/a", "https://git.example.net/b", false},
		{"https://git.example.net.evil.io/a", "https://git.example.net/b", false},
		{"/relative", "https://git.example.net/b", false},
		{"https://git.example.net/a", "", false},
	} {
		if got := sameOrigin(c.a, c.b); got != c.same {
			t.Errorf("sameOrigin(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestVersions(t *testing.T) {
	for _, c := range []struct {
		a, b  string
		newer bool
	}{
		{"0.10.0", "0.9.0", true}, {"v0.10.0", "0.10.0", false}, {"0.10.0", "0.10.0-beta.3", true},
		{"0.11.0-beta.2", "0.11.0-beta.1", true}, {"0.9.9", "0.10.0", false}, {"0.10.0", "a9ffe61-dirty", true}, {"a9ffe61", "0.9.0", false},
		// pre-releases as SemVer orders them, not by their last number (#165)
		{"0.11.0-rc.1", "0.11.0-beta.2", true}, {"0.11.0-beta.2", "0.11.0-rc.1", false},
		{"0.11.0-beta.11", "0.11.0-beta.2", true}, {"0.11.0-beta", "0.11.0-beta.1", false},
		{"0.11.0-beta.1", "0.11.0-1", true}, {"0.11.0-alpha.9", "0.11.0-beta.1", false},
		{"0.11.0", "0.11.0-rc.9", true}, {"0.11.0+build.5", "0.11.0", false}, {"0.11.0-rc.1", "0.10.9", true},
	} {
		if got := newerVersion(c.a, c.b); got != c.newer {
			t.Errorf("%s newer than %s = %v", c.a, c.b, got)
		}
	}
	if isRelease("a9ffe61-dirty") || !isRelease("v1.2.3") {
		t.Error("isRelease")
	}
}

func TestAutoReleaseStableOnly(t *testing.T) {
	m, _, _ := releaseRig(t, feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"})
	m.CheckReleases(context.Background())
	if m.AutoRelease() != "" {
		t.Error("automatic releases are off by default")
	}
	on := true
	m.SaveSettings(SettingsChange{AutoPackrat: &on})
	if m.AutoRelease() != "0.10.0" {
		t.Errorf("auto = %q", m.AutoRelease())
	}
	// the System page's "Coming up" reads it from the view (#242)
	if v := m.View(context.Background(), true); v.AutoRelease != "0.10.0" {
		t.Errorf("view auto_release = %q", v.AutoRelease)
	}
	version.Version = "a9ffe61-dirty"
	if m.AutoRelease() != "" {
		t.Error("never over a development build automatically")
	}
}

// #106: canceling while a file downloads stops the worker; nothing is
// replaced. Once replacing has begun, cancel refuses.
func TestReleaseCancelDuringDownload(t *testing.T) {
	m, f, fd := releaseRig(t, feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"})
	ctx := context.Background()
	m.CheckReleases(ctx)
	hold := make(chan struct{})
	inner := fd.srv.Config.Handler
	fd.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "packratd-") {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		inner.ServeHTTP(w, r)
	})
	if err := m.ReleaseStart(ctx, "0.10.0"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if step, _, _, _ := m.ReleaseProgress(); strings.HasPrefix(step, "Downloading") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := m.ReleaseCancel(); err != nil {
		t.Fatal(err)
	}
	_, err := waitRelease(t, m)
	close(hold)
	if err == nil {
		t.Fatal("a canceled install ended well")
	}
	for p := range f.Written {
		if strings.HasPrefix(p, "/usr/local/bin/") {
			t.Errorf("%s was replaced after the cancel", p)
		}
	}
	m.rel.mu.Lock()
	m.rel.busy, m.rel.committing = "Installing", true
	m.rel.mu.Unlock()
	if err := m.ReleaseCancel(); err == nil {
		t.Error("cancel accepted while replacing")
	}
}

// #107: a failed install keeps the previous pair and its version record.
func TestFailedReleaseInstallKeepsThePreviousPair(t *testing.T) {
	m, f, _ := releaseRig(t, feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"})
	ctx := context.Background()
	f.Written = map[string]string{"/usr/local/bin/packratd": "packratd 0.9.0", "/usr/local/bin/pkr": "pkr 0.9.0",
		"/usr/local/bin/packratd.previous": "packratd 0.8.0", "/usr/local/bin/pkr.previous": "pkr 0.8.0"}
	m.KV.SetValue(previousKey, "0.8.0")
	f.FailReplace = "packratd"
	m.CheckReleases(ctx)
	m.ReleaseStart(ctx, "0.10.0")
	if _, err := waitRelease(t, m); err == nil {
		t.Fatal("the install worked")
	}
	want := map[string]string{"/usr/local/bin/packratd": "packratd 0.9.0", "/usr/local/bin/pkr": "pkr 0.9.0",
		"/usr/local/bin/packratd.previous": "packratd 0.8.0", "/usr/local/bin/pkr.previous": "pkr 0.8.0"}
	for p, v := range want {
		if f.Written[p] != v {
			t.Errorf("%s = %q, want %q", p, f.Written[p], v)
		}
	}
	if prev, _ := m.KV.Value(previousKey); prev != "0.8.0" {
		t.Errorf("previous version record = %q", prev)
	}
}

// #110: an older fix release published after a newer one doesn't hide it.
func TestNewestReleaseWhateverTheFeedOrder(t *testing.T) {
	m, _, _ := releaseRig(t,
		feedRelease{tag: "v0.9.1", version: "0.9.1", channel: "stable"},
		feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"},
		feedRelease{tag: "v0.9.0", version: "0.9.0", channel: "stable"})
	v, _ := m.CheckReleases(context.Background())
	if v.Latest == nil || v.Latest.Version != "0.10.0" || !v.Available {
		t.Errorf("latest = %+v", v.Latest)
	}
}

// Phase 7: a package install downloads and checks the release's package
// for its format and keeps it for the job; it never replaces the programs.
// Going back downloads the previous release's package to downgrade to.
func TestReleaseOnAPackageInstall(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("the feed has amd64 packages")
	}
	for _, pkg := range []string{"rpm", "deb"} {
		m, f, _ := releaseRig(t,
			feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"},
			feedRelease{tag: "v0.9.0", version: "0.9.0", channel: "stable"})
		sys.SetSelfPackage(pkg)
		t.Cleanup(func() { sys.SetSelfPackage("") })
		ctx := context.Background()
		v, _ := m.CheckReleases(ctx)
		if v.Install != pkg || !v.CanInstall || v.Latest == nil || v.Latest.Version != "0.10.0" {
			t.Fatalf("%s: view = %+v", pkg, v)
		}
		if v.Latest.Size != int64(len(packages("0.10.0")[map[string]int{"rpm": 0, "deb": 1}[pkg]]+" 0.10.0")) {
			t.Errorf("%s: size %d is not the package's", pkg, v.Latest.Size)
		}
		if err := m.ReleaseStart(ctx, "0.10.0"); err != nil {
			t.Fatal(err)
		}
		res, err := waitRelease(t, m)
		name := packages("0.10.0")[map[string]int{"rpm": 0, "deb": 1}[pkg]]
		if err != nil || res != "Downloaded and checked "+name {
			t.Fatalf("%s: install = %q, %v", pkg, res, err)
		}
		path := sys.ReleaseDir + "/" + name
		if f.Written[path] != name+" 0.10.0" || f.Written["/usr/local/bin/packratd"] != "" {
			t.Errorf("%s: written = %v", pkg, f.Written)
		}
		cmd, was := m.ReleasePackageCmd()
		if strings.Join(cmd, " ") != strings.Join(sys.PackageInstallCmd(path, false), " ") || was != "0.9.0" {
			t.Errorf("%s: cmd = %q was %q", pkg, cmd, was)
		}
		if prev, _ := m.KV.Value(previousKey); prev != "" {
			t.Errorf("%s: previous recorded before the package is installed: %q", pkg, prev)
		}
		m.ReleaseInstalled(was)
		version.Version = "0.10.0"
		if err := m.ReleaseStart(ctx, "previous"); err != nil {
			t.Fatal(err)
		}
		res, err = waitRelease(t, m)
		old := packages("0.9.0")[map[string]int{"rpm": 0, "deb": 1}[pkg]]
		if err != nil || res != "Downloaded and checked "+old {
			t.Fatalf("%s: going back = %q, %v", pkg, res, err)
		}
		cmd, was = m.ReleasePackageCmd()
		if strings.Join(cmd, " ") != strings.Join(sys.PackageInstallCmd(sys.ReleaseDir+"/"+old, true), " ") || was != "0.10.0" {
			t.Errorf("%s: going back cmd = %q was %q", pkg, cmd, was)
		}
	}
}

// Owner, 2026-12-07: the official feed by default, looked at only when
// asked unless automatic release checks are on.
func TestFeedDefaultAndAutoCheck(t *testing.T) {
	m, _ := rig(t)
	u := m.settings()
	if u.FeedURL() != config.OfficialFeed || u.AutoCheck {
		t.Fatalf("defaults: feed %q, auto check %v", u.FeedURL(), u.AutoCheck)
	}
	none := "none"
	if s, err := m.SaveSettings(SettingsChange{Feed: &none}); err != nil || s.FeedURL != "" {
		t.Errorf("none: %+v %v", s, err)
	}
	official := config.OfficialFeed
	if s, err := m.SaveSettings(SettingsChange{Feed: &official}); err != nil || s.Feed != "" || s.FeedURL != config.OfficialFeed {
		t.Errorf("the official URL is kept as the default: %+v %v", s, err)
	}
	on, off := true, false
	if s, _ := m.SaveSettings(SettingsChange{AutoPackrat: &on}); !s.AutoCheck {
		t.Error("installing releases automatically turns checks on")
	}
	if s, _ := m.SaveSettings(SettingsChange{AutoCheck: &off}); s.AutoPackrat {
		t.Error("turning checks off turns automatic installs off")
	}
}

func TestReleaseCheckOnOpenNeedsAutoCheck(t *testing.T) {
	m, _, fd := releaseRig(t, feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"})
	if v, _ := m.CheckReleasesNow(context.Background()); v.CheckedAt != nil || fd.hits.Load() != 0 {
		t.Errorf("checked with automatic checks off (%d requests)", fd.hits.Load())
	}
	if v, _ := m.CheckReleases(context.Background()); v.Latest == nil {
		t.Error("an asked-for check reads the feed")
	}
	on := true
	m.SaveSettings(SettingsChange{AutoCheck: &on})
	m.rel.checked = time.Time{}
	if v, _ := m.CheckReleasesNow(context.Background()); v.CheckedAt == nil {
		t.Error("with automatic checks on, opening System checks")
	}
}

// A release checked on Beta isn't offered or installed once the channel is
// Stable, even without a new check (#152); a review made on Beta doesn't
// apply either.
// Nothing known yet (packratd just started), or the last check failed:
// asking to install looks at the feed first (#471).
func TestReleasePlanChecksFirst(t *testing.T) {
	m, _, fd := releaseRig(t, feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"})
	setupJobs(t, m)
	ctx := context.Background()
	pl, err := m.Plan(ctx, Request{What: "packrat"})
	if err != nil || pl.Version != "0.10.0" {
		t.Fatalf("not checked yet: %+v %v", pl, err)
	}
	hits := fd.hits.Load()
	if _, err := m.Plan(ctx, Request{What: "packrat"}); err != nil || fd.hits.Load() != hits {
		t.Errorf("a known release was looked up again: %v", err)
	}
	m.forgetReleases()
	list := fd.releases
	fd.releases = []feedRelease{{tag: "v0.10.0", version: "0.10.0", channel: "nightly"}} // its manifest is refused
	if _, err := m.Plan(ctx, Request{What: "packrat"}); err == nil {
		t.Error("an unusable release was offered")
	}
	fd.releases = list
	if pl, err := m.Plan(ctx, Request{What: "packrat"}); err != nil || pl.Version != "0.10.0" {
		t.Errorf("after a failed check: %+v %v", pl, err)
	}
	none := "none"
	m.SaveSettings(SettingsChange{Feed: &none})
	hits = fd.hits.Load()
	if _, err := m.Plan(ctx, Request{What: "packrat"}); !errors.Is(err, ErrInput) || fd.hits.Load() != hits {
		t.Errorf("no feed: %v", err)
	}
}

func TestReleaseForgottenOnChannelChange(t *testing.T) {
	m, _, _ := releaseRig(t,
		feedRelease{tag: "v0.11.0-beta.1", version: "0.11.0-beta.1", channel: "beta", prerelease: true},
		feedRelease{tag: "v0.10.0", version: "0.10.0", channel: "stable"})
	setupJobs(t, m)
	ctx := context.Background()
	beta, stable := "beta", "stable"
	m.SaveSettings(SettingsChange{Channel: &beta})
	if v, _ := m.CheckReleases(ctx); v.Latest == nil || v.Latest.Version != "0.11.0-beta.1" {
		t.Fatalf("beta = %+v", v)
	}
	pl, err := m.Plan(ctx, Request{What: "packrat"})
	if err != nil {
		t.Fatal(err)
	}
	m.SaveSettings(SettingsChange{Channel: &stable}) // automatic checks are off: no new check
	if v := m.ReleaseView(); v.Latest != nil || v.Available || v.CheckedAt != nil {
		t.Errorf("stable shows %+v", v)
	}
	if _, err := m.Apply(ctx, Request{What: "packrat", Revision: pl.Revision}, "admin"); err == nil {
		t.Error("the Beta review installed on Stable")
	}
	if err := m.ReleaseStart(ctx, "0.11.0-beta.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := waitRelease(t, m); err == nil {
		t.Error("the Beta release installed on Stable")
	}
	// checked on Stable now: the same channel again keeps it
	m.CheckReleases(ctx)
	pl, _ = m.Plan(ctx, Request{What: "packrat"})
	m.SaveSettings(SettingsChange{Channel: &stable})
	if pl2, err := m.Plan(ctx, Request{What: "packrat"}); err != nil || pl2.Revision != pl.Revision || pl2.Version != "0.10.0" {
		t.Errorf("same channel = %+v %v", pl2, err)
	}
}
