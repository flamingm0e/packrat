package updates

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"packrat/internal/release"
	"packrat/internal/sys"
	"packrat/internal/version"
)

// The public feed (owner, 2026-12-15) is plain files in a bucket served as
// a website: releases/feed.json, written by release.AddToFeed, and each
// release's folder. packratd reads it as a Gitea feed, with ?limit=20 on
// the end, which a static server ignores.
func TestReleaseFromAStaticFeed(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	root := t.TempDir()
	var asked []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		if r.Method != http.MethodGet {
			http.Error(w, "read-only", http.StatusMethodNotAllowed)
			return
		}
		http.FileServer(http.Dir(root)).ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	var feed []byte
	for _, rl := range []struct{ ver, channel string }{{"0.10.0", "stable"}, {"0.11.0-beta.1", "beta"}} {
		dir := filepath.Join(root, "releases", rl.ver)
		os.MkdirAll(dir, 0o755)
		m := release.Manifest{Version: rl.ver, Channel: rl.channel, Commit: "abc", Date: "2026-12-1" + map[string]string{"stable": "4", "beta": "5"}[rl.channel] + "T10:00:00Z", Notes: "- notes"}
		for _, b := range sys.SelfBinaries {
			name := b + "-" + runtime.GOOS + "-" + runtime.GOARCH
			body := []byte(b + " " + rl.ver)
			os.WriteFile(filepath.Join(dir, name), body, 0o644)
			sum := sha256.Sum256(body)
			m.Files = append(m.Files, release.File{Name: name, OS: runtime.GOOS, Arch: runtime.GOARCH, Size: int64(len(body)), SHA256: hex.EncodeToString(sum[:])})
		}
		man, _ := json.Marshal(m)
		sig := release.Sign(priv, man)
		os.WriteFile(filepath.Join(dir, release.ManifestName), man, 0o644)
		os.WriteFile(filepath.Join(dir, release.SignatureName), sig, 0o644)
		var err error
		if feed, err = release.AddToFeed(feed, srv.URL+"/releases/", m, int64(len(man)), int64(len(sig))); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(root, "releases", "feed.json"), feed, 0o644)

	m, f := rig(t)
	m.HTTP, m.PublicKey = srv.Client(), pub
	feedURL := srv.URL + "/releases/feed.json"
	if _, err := m.SaveSettings(SettingsChange{Feed: &feedURL}); err != nil {
		t.Fatal(err)
	}
	sys.SetSelfDir("/usr/local/bin")
	t.Cleanup(func() { sys.SetSelfDir("") })
	old := version.Version
	version.Version = "0.9.0"
	t.Cleanup(func() { version.Version = old })
	t.Cleanup(m.bg.Wait)

	ctx := context.Background()
	v, _ := m.CheckReleases(ctx)
	if v.Error != "" || v.Latest == nil || v.Latest.Version != "0.10.0" || !v.Available {
		t.Fatalf("stable = %+v (asked %v)", v, asked)
	}
	if len(asked) == 0 || asked[0] != "/releases/feed.json?limit=20" {
		t.Errorf("first request = %v", asked)
	}
	if err := m.ReleaseStart(ctx, "0.10.0"); err != nil {
		t.Fatal(err)
	}
	res, err := waitRelease(t, m)
	if err != nil || !strings.Contains(res, "Installed Packrat 0.10.0") {
		t.Fatalf("install = %q, %v", res, err)
	}
	if f.Written["/usr/local/bin/packratd"] != "packratd 0.10.0" {
		t.Errorf("packratd = %q", f.Written["/usr/local/bin/packratd"])
	}
}

func TestAddToFeedReplacesATagAndKeepsTheNewest(t *testing.T) {
	var feed []byte
	for i := 0; i < release.FeedKeep+3; i++ {
		m := release.Manifest{Version: "0.1." + string(rune('a'+i)), Channel: "stable", Date: "2026-12-01T10:" + twoDigits(i) + ":00Z",
			Files: []release.File{{Name: "pkr-linux-amd64", OS: "linux", Arch: "amd64", Size: 1, SHA256: strings.Repeat("0", 64)}}}
		var err error
		if feed, err = release.AddToFeed(feed, "https://packrat.jmf.tech/releases", m, 10, 10); err != nil {
			t.Fatal(err)
		}
	}
	var rs []release.FeedRelease
	json.Unmarshal(feed, &rs)
	if len(rs) != release.FeedKeep || !strings.HasSuffix(rs[0].Tag, string(rune('a'+release.FeedKeep+2))) {
		t.Fatalf("%d releases, first %s", len(rs), rs[0].Tag)
	}
	if u := rs[0].Assets[0].URL; u != "https://packrat.jmf.tech/releases/"+rs[0].Tag+"/pkr-linux-amd64" {
		t.Errorf("asset URL = %s", u)
	}
	again := release.Manifest{Version: rs[3].Tag, Channel: "beta", Date: "2026-12-02T10:00:00Z",
		Files: []release.File{{Name: "pkr-linux-amd64", OS: "linux", Arch: "amd64", Size: 1, SHA256: strings.Repeat("0", 64)}}}
	feed, _ = release.AddToFeed(feed, "https://packrat.jmf.tech/releases", again, 10, 10)
	json.Unmarshal(feed, &rs)
	n := 0
	for _, r := range rs {
		if r.Tag == again.Version {
			n++
		}
	}
	if n != 1 || rs[0].Tag != again.Version || !rs[0].Prerelease {
		t.Errorf("replaced release: %d copies, first %+v", n, rs[0].Tag)
	}
	if _, err := release.AddToFeed([]byte("not json"), "https://x", again, 1, 1); err == nil {
		t.Error("a broken feed was accepted")
	}
}

func twoDigits(i int) string { return string(rune('0'+i/10)) + string(rune('0'+i%10)) }
