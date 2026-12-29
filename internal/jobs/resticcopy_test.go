package jobs

import (
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

func (f fakeRestic) DueCopies(from, to time.Time) ([]SnapshotSlot, error) { return nil, nil }
func (f fakeRestic) DueTests(from, to time.Time) ([]SnapshotSlot, error)  { return nil, nil }
func (f fakeRestic) CopiesAfter(plan string) []string                     { return f.copies[plan] }
func (fakeRestic) PrepareCopy(name string) (string, []string, error) {
	return "Copy · main to offsite", []string{"restic copy …"}, nil
}
func (f fakeRestic) CopyRevision(name string) string {
	if v, ok := f.rev[name]; ok {
		return v
	}
	return "0123456789abcdef"
}
func (fakeRestic) CopyEnds(name string) (string, string, []string) {
	return "main", "offsite", []string{"docs", "apps"}
}
func (fakeRestic) CopyPruneDue(string) bool { return true }
func (fakeRestic) PrepareTest(plan string) (string, []string, error) {
	return "Test restore · " + plan, []string{"restic restore …"}, nil
}
func (fakeRestic) TestPlaces(string) []string { return []string{"/NASPool"} }
func (fakeRestic) ForgetRepo(string)          {}

// ownUnit makes the fake host know a job's unit, with these lines and state.
func (g *rig) ownUnit(id int64, step, output, state string) {
	u := sys.JobUnit(id, step)
	g.f.OK = append(g.f.OK, "systemd-run --unit="+u)
	g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = state
	g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = output
	g.f.Commands["systemctl stop "+u] = ""
	g.f.Commands["systemctl reset-failed "+u] = ""
}

// A copy reserves both repositories, runs packratd in its unit, and records
// the prune and that it copied.
func TestResticCopy(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{where: map[string]string{"main": "/NASPool/main", "offsite": "b2:nas-offsite:restic"}}
	g.r.Ends = func(pool string) ([]string, string) { return nil, "dest of " + pool }
	g.ownUnit(1, "secondcopy", "restic-copy-run.txt", "unit-exited-0.txt")
	j, err := g.submitReviewed(Request{Task: "restic-copy", Pool: "main-offsite"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(j.Disks, "; "); got != "repository /NASPool/main; repository b2:nas-offsite:restic" {
		t.Errorf("reserves %q", got)
	}
	g.tick(t, "")
	run := ""
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, "systemd-run") {
			run = c
		}
	}
	if !strings.Contains(run, "-copy-restic main-offsite -rev 0123456789abcdef -prune") {
		t.Errorf("ran %q", run)
	}
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Outcome != "ok" || j.Result != "Copied 2 snapshots to offsite; removed 1 old one; pruned offsite" {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}
	if j.Params["pruned"] != "offsite" || j.Params["dest"] != "dest of restic-copy.main-offsite" || j.Params["copied"] != "1" {
		t.Errorf("params = %v", j.Params)
	}
	if Group(j) != "backups" {
		t.Errorf("group %s", Group(j))
	}
}

// A copy notes how old the newest backup it holds of each plan is: one of the
// plan's last run from that run's end, an older one from its own time (#430).
func TestResticCopyHolds(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{}
	g.r.Ends = func(string) ([]string, string) { return nil, "there" }
	start, end := time.Date(2026, 12, 5, 3, 30, 0, 0, time.UTC), time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	for _, p := range []string{"docs", "apps"} {
		if err := g.r.Store.Save(&Job{Kind: "restic", Task: "restic", Pool: "restic-" + p, State: Done, Outcome: "ok", Started: &start, Finished: &end,
			Params: map[string]string{"copied": "partial", "reads": `["/tank/` + p + `"]`, "dest": "main"}}); err != nil {
			t.Fatal(err)
		}
	}
	j, err := g.submitReviewed(Request{Task: "restic-copy", Pool: "main-offsite"})
	if err != nil {
		t.Fatal(err)
	}
	g.ownUnit(j.ID, "secondcopy", "restic-copy-holds.txt", "unit-exited-0.txt")
	g.tick(t, "")
	g.tick(t, "")
	c, ok := g.r.Store.LastCopy(CopyPool("main-offsite"), "restic-copy")
	if !ok || !c.Newest["docs"].Equal(end) || !c.Newest["apps"].Equal(time.Date(2026, 12, 1, 3, 30, 0, 0, time.UTC)) || len(c.Newest) != 2 {
		t.Errorf("%v %+v", ok, c)
	}
	if strings.Join(c.Lacks, " ") != "docs" {
		t.Errorf("lacks %v", c.Lacks)
	}
}

// A copy that was edited while it waited doesn't run.
func TestResticCopyChanged(t *testing.T) {
	fr := fakeRestic{rev: map[string]string{}}
	g := setup(t)
	g.r.Restic = fr
	j, err := g.submitReviewed(Request{Task: "restic-copy", Pool: "main-offsite"})
	if err != nil {
		t.Fatal(err)
	}
	fr.rev["main-offsite"] = "fedcba9876543210"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Failed || !strings.Contains(j.Result, "changed after this run") {
		t.Errorf("job = %s %q", j.State, j.Result)
	}
}

// A backup that made its snapshot queues its copies once; one that failed
// queues none.
func TestCopyAfterBackup(t *testing.T) {
	for state, want := range map[string]int{"unit-exited-0.txt": 1, "unit-exited-1.txt": 0} {
		g, j := resticRig(t, fakeRestic{copies: map[string][]string{"offsite": {"main-offsite"}}, appendOnly: map[string]bool{"offsite": true}})
		g.f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = state
		g.ownUnit(2, "secondcopy", "restic-copy-run.txt", "unit-running.txt")
		g.tick(t, "")
		n := 0
		js, _ := g.r.Store.Active()
		for _, a := range js {
			if a.Kind == "restic-copy" {
				n++
				if a.By != "after offsite" {
					t.Errorf("by %q", a.By)
				}
			}
		}
		if n != want {
			j, _ = g.r.Get(j.ID)
			t.Errorf("%s: %d copies queued, want %d (%s %s)", state, n, want, j.State, j.Result)
		}
	}
}

// A test restore that finds damage fails, names the files, and its scratch
// folder is removed.
func TestResticTestRestore(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{rev: map[string]string{"docs": "0123456789abcdef"}}
	g.ownUnit(1, "testrestore", "restic-test-failed.txt", "unit-exited-1.txt")
	j, err := g.submitReviewed(Request{Task: "restic-test", Pool: "docs"})
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	stage := "/NASPool/.packrat-restore/job-1"
	if len(g.f.Staged) != 1 || g.f.Staged[0] != stage {
		t.Fatalf("staged %v", g.f.Staged)
	}
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Failed || j.Result != "2 of 212 files couldn’t be restored from main" {
		t.Errorf("done = %s %q", j.State, j.Result)
	}
	if j.Params["files"] != "212" || j.Params["failed_count"] != "2" || !strings.Contains(j.Params["failed"], "/tank/documents/taxes/return.pdf") {
		t.Errorf("params = %v", j.Params)
	}
	if len(g.f.Unstaged) != 1 || g.f.Unstaged[0] != stage {
		t.Errorf("unstaged %v", g.f.Unstaged)
	}
	js, err := g.r.Store.Tests("docs", 5)
	if err != nil || len(js) != 1 {
		t.Errorf("tests = %v %v", js, err)
	}
}

// Canceling a test removes its scratch folder too.
func TestResticTestCanceled(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{rev: map[string]string{"docs": "0123456789abcdef"}}
	g.ownUnit(1, "testrestore", "restic-test-failed.txt", "unit-running.txt")
	j, err := g.submitReviewed(Request{Task: "restic-test", Pool: "docs"})
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	if _, err := g.r.Cancel(t.Context(), j.ID, "alex"); err != nil {
		t.Fatal(err)
	}
	if len(g.f.Unstaged) != 1 {
		t.Errorf("unstaged %v", g.f.Unstaged)
	}
}
