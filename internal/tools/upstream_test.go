package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"packrat/internal/platform"
	"packrat/internal/sys"
)

// Option 2 (owner, 2026-12-06): the tested version by default; a newer
// upstream release is shown and installed only on request, as untested.
func TestUpstreamReleases(t *testing.T) {
	releases := map[string]string{ // repo → the API's answer
		"/repos/trapexit/mergerfs/releases/latest":  `{"tag_name":"2.43.0","prerelease":false,"assets":[{"name":"mergerfs-2.43.0-1.el9.x86_64.rpm"},{"name":"mergerfs-2.43.0-1.el10.x86_64.rpm"}]}`,
		"/repos/amadvance/snapraid/releases/latest": `{"tag_name":"v15.2","prerelease":false,"assets":[{"name":"snapraid-15.2-1.x86_64.rpm"}]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, ok := releases[r.URL.Path]; ok {
			w.Write([]byte(b))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	m, f := rig(t)
	m.UpstreamAPI = srv.URL
	f.Missing = map[string]bool{"snapraid": true, "mergerfs": true}
	got := map[string]Tool{}
	for _, x := range m.List(context.Background()).Tools {
		got[x.Key] = x
	}
	if mg := got["mergerfs"]; !mg.Newer || mg.Latest != "2.43.0" || mg.Tested != platform.MergerfsVersion {
		t.Errorf("mergerfs: %+v", mg)
	}
	if sr := got["snapraid"]; sr.Newer || sr.Latest != "15.2" {
		t.Errorf("snapraid (upstream = tested): %+v", sr)
	}
	// the default install is the tested version
	pl, err := m.Plan(context.Background(), Request{Install: []string{"mergerfs"}})
	if err != nil || !strings.Contains(strings.Join(pl.Commands, "\n"), platform.MergerfsRPM) {
		t.Fatalf("default: %v %v", err, pl)
	}
	// on request, upstream's latest, with a warning
	pl, err = m.Plan(context.Background(), Request{Install: []string{"mergerfs"}, Latest: []string{"mergerfs"}})
	if err != nil || !strings.Contains(strings.Join(pl.Commands, "\n"), platform.MergerfsURL("2.43.0")) || !strings.Contains(strings.Join(pl.Warnings, " "), "tested with "+platform.MergerfsVersion) || !strings.Contains(pl.Pkr, "--latest") {
		t.Fatalf("latest: %v %+v", err, pl)
	}
	if _, err := m.Plan(context.Background(), Request{Install: []string{"snapraid"}, Latest: []string{"snapraid"}}); err == nil {
		t.Error("latest that isn't newer was accepted")
	}
	// installed at the tested version: the latest upgrades it (no fuse3 again)
	m, f = rig(t)
	m.UpstreamAPI = srv.URL
	f.Missing = map[string]bool{"snapraid": true}
	f.Commands["mergerfs --version"] = "mergerfs-version.txt"
	pl, err = m.Plan(context.Background(), Request{Install: []string{"mergerfs"}, Latest: []string{"mergerfs"}})
	if err != nil || strings.Contains(strings.Join(pl.Commands, "\n"), "fuse3") || !strings.Contains(strings.Join(pl.Commands, "\n"), "2.43.0") {
		t.Fatalf("upgrade: %v %+v", err, pl)
	}
	if _, err := m.Plan(context.Background(), Request{Install: []string{"mergerfs"}}); err == nil {
		t.Error("an installed tool was planned without --latest")
	}
}

func TestToolReleaseURL(t *testing.T) {
	for u, want := range map[string]bool{
		platform.MergerfsRPM:           true,
		platform.SnapRAIDRPM:           true,
		platform.MergerfsURL("2.43.0"): true,
		platform.SnapRAIDURL("16.0"):   true,
		"https://github.com/trapexit/mergerfs/releases/download/2.43.0/mergerfs-2.42.0-1.el10.x86_64.rpm": false, // versions differ
		"https://github.com/trapexit/mergerfs/releases/download/2.43.0/mergerfs-2.43.0-1.el9.x86_64.rpm":  false,
		"https://github.com/evil/mergerfs/releases/download/2.43.0/mergerfs-2.43.0-1.el10.x86_64.rpm":     false,
		"https://github.com/amadvance/snapraid/releases/download/v1;rm/snapraid-1;rm-1.x86_64.rpm":        false,
	} {
		if got := sys.ToolReleaseURL(u); got != want {
			t.Errorf("%s: %v, want %v", u, got, want)
		}
	}
}

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"2.43.0", "2.42.0", true}, {"2.42.0", "2.42.0", false}, {"15.10", "15.9", true}, {"15.2", "15.10", false}, {"16", "15.2", true}} {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("%s > %s = %v", c.a, c.b, got)
		}
	}
}

// An older copy installed, upstream's newest = the tested version: the
// upgrade is offered, and it isn't "untested".
func TestUpstreamOlderInstalled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tag_name":"` + platform.MergerfsVersion + `","assets":[{"name":"mergerfs-` + platform.MergerfsVersion + `-1.el10.x86_64.rpm"}]}`))
	}))
	defer srv.Close()
	m, f := rig(t)
	m.UpstreamAPI = srv.URL
	f.Missing = map[string]bool{"snapraid": true}
	f.Commands["mergerfs --version"] = "mergerfs-old-version.txt"
	pl, err := m.Plan(context.Background(), Request{Install: []string{"mergerfs"}, Latest: []string{"mergerfs"}})
	if err != nil || len(pl.Warnings) != 0 || !strings.Contains(strings.Join(pl.Commands, "\n"), platform.MergerfsRPM) {
		t.Errorf("%v %+v", err, pl)
	}
}

// #142: an installed copy newer than the tested version can go back to
// it (dnf downgrade, allowed by the host); the plain install still says
// it's installed, and a tested copy has nothing to go back to.
func TestBackToTested(t *testing.T) {
	m, f := rig(t)
	f.Missing = map[string]bool{"snapraid": true}
	f.Commands["mergerfs --version"] = "mergerfs-new-version.txt"
	var mg Tool
	for _, x := range m.List(context.Background()).Tools {
		if x.Key == "mergerfs" {
			mg = x
		}
	}
	if !mg.Untested || mg.Tested != platform.MergerfsVersion {
		t.Fatalf("mergerfs row: %+v", mg)
	}
	pl, err := m.Plan(context.Background(), Request{Install: []string{"mergerfs"}, Tested: []string{"mergerfs"}})
	want := "dnf downgrade -y " + platform.MergerfsRPM
	if err != nil || strings.Join(pl.Commands, "\n") != want || !strings.Contains(pl.Pkr, "--tested") {
		t.Fatalf("plan: %v %+v", err, pl)
	}
	args := append([]string{"systemd-run"}, sys.JobUnitArgs(sys.JobUnit(1, "diska"), "Packrat job 1: x", []string{"dnf", "downgrade", "-y", platform.MergerfsRPM})...)
	if err := sys.AllowedWrite(args[0], args[1:]); err != nil {
		t.Errorf("the host doesn't allow the downgrade: %v", err)
	}
	args = append([]string{"systemd-run"}, sys.JobUnitArgs(sys.JobUnit(1, "diska"), "Packrat job 1: x", []string{"dnf", "downgrade", "-y", "kernel"})...)
	if sys.AllowedWrite(args[0], args[1:]) == nil {
		t.Error("dnf downgrade of anything else was allowed")
	}
	if _, err := m.Plan(context.Background(), Request{Install: []string{"mergerfs"}}); err == nil {
		t.Error("plain install of an installed tool was accepted")
	}
	f.Commands["mergerfs --version"] = "mergerfs-version.txt"
	if _, err := m.Plan(context.Background(), Request{Install: []string{"mergerfs"}, Tested: []string{"mergerfs"}}); err == nil {
		t.Error("going back from the tested version was accepted")
	}
}
