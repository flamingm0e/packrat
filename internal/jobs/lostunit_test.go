package jobs

import (
	"context"
	"strings"
	"testing"

	"packrat/internal/sys"
)

func TestUnitCheckGone(t *testing.T) {
	g, j := repoRig(t, fakeRestic{}, Request{Task: "restic-check"})
	g.f.Commands["systemctl show "+sys.JobUnit(1, "check")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-gone.txt"
	g.f.Commands["journalctl -u "+sys.JobUnit(1, "check")+" -o cat --no-pager -n 2000"] = "empty"
	for i := 0; i < 4; i++ {
		g.tick(t, "")
	}
	j, _ = g.r.Get(j.ID)
	if j.State != Failed || !strings.Contains(j.Result, "cut short") {
		t.Errorf("a check lost in a restart: %s %q", j.State, j.Result)
	}
}

func TestUnitScrubGone(t *testing.T) {
	g := setup(t)
	snapFake(g, "diff-few.txt")
	g.f.Commands["systemctl show "+sys.JobUnit(1, "scrub")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-gone.txt"
	if _, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"2026-12-04 12:00", "2026-12-04 12:01", "2026-12-04 12:02", "2026-12-04 12:03"} {
		g.tick(t, at)
	}
	j := g.find(t, "Sync + scrub")
	if j.Outcome != "warn" || !strings.Contains(j.Result, "cut short") {
		t.Errorf("a scrub lost in a restart: %s/%s %q", j.State, j.Outcome, j.Result)
	}
}

func TestUnitNothingToSync(t *testing.T) {
	g := setup(t)
	snapFake(g, "empty")
	g.f.Commands["systemctl show "+sys.JobUnit(1, "diff")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.f.Commands["systemctl show "+sys.JobUnit(1, "scrub")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	if _, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"2026-12-04 12:00", "2026-12-04 12:01", "2026-12-04 12:02", "2026-12-04 12:03"} {
		g.tick(t, at)
	}
	j := g.find(t, "Sync + scrub")
	if _, ok := g.r.Store.LastSynced("snapraid-media"); !ok || j.State != Done {
		t.Errorf("nothing to sync: %s %q, and it doesn't count as synced", j.State, j.Result)
	}
}

func noStart(g *rig, steps ...string) {
	for _, s := range steps {
		u := sys.JobUnit(1, s)
		for k := range g.f.Commands {
			if len(k) > 11 && k[:11] == "systemd-run" && strings.Contains(k, "--unit="+u+" ") {
				delete(g.f.Commands, k) // systemd-run exits 1
			}
		}
		g.f.Commands["systemctl show "+u+" -p LoadState,ActiveState"] = "unit-nostart.txt"
		g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-nostart.txt"
		g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "empty"
	}
}

func TestUnitNoStart(t *testing.T) {
	g, j := repoRig(t, fakeRestic{}, Request{Task: "restic-check"})
	noStart(g, "check")
	for i := 0; i < 4; i++ {
		g.tick(t, "")
	}
	j, _ = g.r.Get(j.ID)
	if j.State != Failed {
		t.Errorf("a check that never started: %s %q", j.State, j.Result)
	}

	g, j = resticRig(t, fakeRestic{})
	noStart(g, "backup", "unlock", "forget")
	for i := 0; i < 6; i++ {
		g.tick(t, "")
	}
	j, _ = g.r.Get(j.ID)
	if j.State != Failed {
		t.Errorf("a backup that never started: %s %q", j.State, j.Result)
	}

	g = setup(t)
	snapFake(g, "diff-few.txt")
	noStart(g, "sync")
	if _, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"2026-12-04 12:00", "2026-12-04 12:01", "2026-12-04 12:02", "2026-12-04 12:03"} {
		g.tick(t, at)
	}
	s := g.find(t, "Sync + scrub")
	if _, ok := g.r.Store.LastSynced("snapraid-media"); ok || s.State != Failed {
		t.Errorf("a sync that never started: %s %q, synced %v", s.State, s.Result, ok)
	}
}
