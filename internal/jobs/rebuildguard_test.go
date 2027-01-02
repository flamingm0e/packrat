package jobs

import (
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// A sync after a SnapRAID rebuild that didn't finish would lose the files
// that aren't back yet: it's skipped, until the rebuild is done or the
// owner syncs anyway.
func TestSyncAfterUnfinishedRebuild(t *testing.T) {
	g := setup(t)
	g.f.OK = []string{"systemd-run "}
	set := func(on bool) {
		t.Helper()
		if err := g.r.Config.SavePool(config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "created", Maintenance: "packrat", Mount: "/mnt/media",
			Disks: []config.PoolDisk{{Label: "d1", Dir: "/mnt/d1", Rebuilding: on}, {Label: "d2", Dir: "/mnt/d2"}}}); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	if _, err := g.r.Submit(t.Context(), Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-05 01:00")
	g.tick(t, "2026-12-05 01:01")
	j := g.find(t, "Sync + scrub")
	if j.State != Skipped || !strings.Contains(j.Result, "guard") || !strings.Contains(j.Result, "/mnt/d1") {
		t.Fatalf("%s %q", j.State, j.Result)
	}
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, "systemd-run") {
			t.Errorf("it ran %s", c)
		}
	}
	// another folder's rebuild doesn't clear it; its own does
	for dir, left := range map[string]bool{"/mnt/d2": true, "/mnt/d1": false} {
		set(true)
		if err := g.r.rebuilt("snapraid-media", dir); err != nil {
			t.Fatal(err)
		}
		if why, err := g.r.unrebuilt(j); err != nil || (why != "") != left {
			t.Errorf("after %s: %q %v", dir, why, err)
		}
	}
}

// Finished by hand, the rebuild leaves nothing to sync: syncing anyway
// clears the mark then too.
func TestSyncAnywayClearsTheMark(t *testing.T) {
	g := setup(t)
	snapFake(g, "empty")
	for _, s := range []string{"diff", "scrub"} {
		g.f.Commands["systemctl show "+sys.JobUnit(1, s)+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	}
	if err := g.r.Config.SavePool(config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "created", Maintenance: "packrat", Mount: "/mnt/media",
		Disks: []config.PoolDisk{{Label: "d1", Dir: "/mnt/d1", Rebuilding: true}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.r.Submit(t.Context(), Request{Pool: "media", Task: "sync", Force: true}, "admin"); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"2026-12-04 12:00", "2026-12-04 12:01", "2026-12-04 12:02", "2026-12-04 12:03"} {
		g.tick(t, at)
	}
	j := g.find(t, "Sync + scrub")
	if why, err := g.r.unrebuilt(j); j.State != Done || why != "" || err != nil {
		t.Errorf("%s %q, still %q %v", j.State, j.Result, why, err)
	}
}
