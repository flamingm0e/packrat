package docker

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/jobs"
)

// autoJobs keeps the jobs it's given; the test ends them.
type autoJobs struct {
	fakeJobs
	all  []*jobs.Job
	subs []jobs.DiskJob
}

func (f *autoJobs) SubmitDiskJob(_ context.Context, d jobs.DiskJob, by string) (*jobs.Job, error) {
	j := &jobs.Job{ID: int64(len(f.all) + 1), Task: d.Task, Title: d.Title, By: by, State: jobs.Running}
	f.all, f.subs = append(f.all, j), append(f.subs, d)
	return j, nil
}
func (f *autoJobs) Get(id int64) (*jobs.Job, error) { return f.all[id-1], nil }

// autoRig: Christmas morning in the window, dozzle updates by itself and
// has a newer image, c.
type autoRig struct {
	*upRig
	jobs   *autoJobs
	open   bool
	end    time.Time
	busy   bool // a system update runs
	ro     bool
	report []string
}

func newAutoRig(t *testing.T) *autoRig {
	g := &autoRig{upRig: newUpRig(t), jobs: &autoJobs{}, open: true}
	g.untagged(t, "a", "b", "c", "d")
	g.m.Jobs = g.jobs
	g.end = g.now.Add(2 * time.Hour)
	g.m.Window = func(time.Time) (time.Time, bool) { return g.end, g.open }
	g.m.SystemUpdate = func() bool { return g.busy }
	g.m.ReadOnly = func() bool { return g.ro }
	g.m.Report = func(_ context.Context, problem bool, title, detail, _ string) error {
		g.report = append(g.report, map[bool]string{true: "! ", false: ""}[problem]+title+" | "+detail)
		return nil
	}
	g.compose(t, `{"services":{"dozzle":{"image":"amir20/dozzle:latest"}}}`)
	g.reg[doz], g.reg[who] = "sha256:"+hex64("c"), "sha256:"+hex64("b")
	if err := g.m.SetAutoUpdate("dozzle", true); err != nil {
		t.Fatal(err)
	}
	return g
}

func (g *autoRig) compose(t *testing.T, cfg string) {
	g.fixture(t, "docker compose -p dozzle -f "+stacks+"/dozzle/compose.yaml config --format json", cfg)
}

func (g *autoRig) tick(t *testing.T) {
	t.Helper()
	if err := g.m.autoStep(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// into lets the window's first two minutes pass.
func (g *autoRig) into(t *testing.T) {
	t.Helper()
	g.tick(t)
	g.now = g.now.Add(autoWait)
	g.tick(t)
}

// run does the last job's steps: the update brings image to, which then is
// as c says.
func (g *autoRig) run(t *testing.T, to string, c ctr) {
	t.Helper()
	j := g.jobs.all[len(g.jobs.all)-1]
	g.next()
	g.keep[jobs.StackAuto] = "1"
	kind := "stack-swap"
	if j.Task == jobs.RollbackStack {
		kind = "stack-note"
	} else {
		g.pulled(t, to)
	}
	if _, err := g.step(kind, j.ID); err != nil {
		t.Fatal(err)
	}
	g.keep["stack-since"] = g.now.UTC().Format(time.RFC3339)
	c.image, c.started = to, g.now
	g.is(t, c)
	g.runs(t, doz+":latest "+to, who+":latest b", map[string]string{to: to, "b": "b"})
	g.is(t, c)
	g.now = g.now.Add(3 * time.Minute)
	_, err := g.step("stack-watch", j.ID)
	if err == nil {
		_, err = g.step("stack-updated", j.ID)
	}
	if j.State = jobs.Done; err != nil {
		j.State, j.Result = jobs.Failed, err.Error()
	}
}

func (g *autoRig) tasks() string {
	var out []string
	for _, j := range g.jobs.all {
		out = append(out, j.Task)
	}
	return strings.Join(out, " ")
}

func TestAutoUpdate(t *testing.T) {
	g := newAutoRig(t)
	g.tick(t)
	if g.tasks() != "" {
		t.Fatal("didn't leave the start of the window to the system's updates")
	}
	g.now = g.now.Add(autoWait)
	g.busy = true
	g.tick(t)
	g.busy, g.ro = false, true
	g.tick(t)
	if g.tasks() != "" {
		t.Fatal("ran beside a system update, or in read-only mode")
	}
	g.ro = false
	g.tick(t)
	if g.tasks() != "update-stack" || !g.jobs.subs[0].StackAuto || !g.jobs.subs[0].Until.Equal(g.end) || g.jobs.all[0].By != "schedule" {
		t.Fatalf("%s %+v", g.tasks(), g.jobs.subs)
	}
	g.tick(t)
	g.run(t, "c", ctr{status: "running"})
	g.tick(t)
	g.tick(t)
	if len(g.report) != 1 || g.report[0] != "dozzle was updated | dozzle: amir20/dozzle:latest" || g.tasks() != "update-stack" {
		t.Fatalf("%q %s", g.report, g.tasks())
	}
	if len(g.sent) != 0 {
		t.Errorf("also said there was a newer image: %q", g.sent)
	}
	// once a window; the next one has nothing newer
	g.end = g.end.Add(7 * 24 * time.Hour)
	g.into(t)
	if g.tasks() != "update-stack" || len(g.report) != 1 {
		t.Errorf("%s %q", g.tasks(), g.report)
	}
}

func TestAutoUpdateGoesBack(t *testing.T) {
	g := newAutoRig(t)
	g.into(t)
	g.run(t, "c", ctr{status: "restarting", restarts: 5})
	g.open = false // going back doesn't wait for the next window
	g.tick(t)
	if g.tasks() != "update-stack rollback-stack" || !g.jobs.subs[1].Until.IsZero() || len(g.report) != 0 {
		t.Fatalf("%s %q", g.tasks(), g.report)
	}
	g.run(t, "a", ctr{status: "running"})
	g.tick(t)
	if len(g.report) != 1 || !strings.HasPrefix(g.report[0], "! dozzle: the automatic update didn't come up, so Packrat went back | dozzle-dozzle-1 doesn't stay up. It restarted 5 times. It runs on its previous") {
		t.Fatalf("%q", g.report)
	}
	ov, _ := g.m.Read(context.Background())
	if u := ov.Stacks[0].Updated; u == nil || u.State != "back" || !u.Auto || u.Job != 1 || u.Trouble == "" || !ov.Stacks[0].AutoUpdate {
		t.Errorf("page: %+v", u)
	}
	// that image isn't tried again; a newer one is
	g.open, g.end = true, g.end.Add(7*24*time.Hour)
	g.into(t)
	if len(g.jobs.all) != 2 {
		t.Fatalf("tried the same image again: %s", g.tasks())
	}
	g.reg[doz] = "sha256:" + hex64("d")
	g.end = g.end.Add(7 * 24 * time.Hour)
	g.m.autoSeen = time.Time{}
	g.into(t)
	if len(g.jobs.all) != 3 {
		t.Fatalf("didn't try the newer image: %s", g.tasks())
	}
}

// With a database, or when the compose file fetches the newest at each
// start, it's left as it is; so is one that going back doesn't help.
func TestAutoUpdateLeaves(t *testing.T) {
	for _, c := range []struct{ cfg, why string }{
		{`{"services":{"dozzle":{"image":"amir20/dozzle:latest"},"db":{"image":"postgres:17"}}}`, "Because this stack has a database, Packrat left it as it is."},
		{`{"services":{"dozzle":{"image":"amir20/dozzle:latest","pull_policy":"always"}}}`, "Because the compose file has pull_policy set for dozzle"},
	} {
		g := newAutoRig(t)
		g.compose(t, c.cfg)
		g.into(t)
		g.run(t, "c", ctr{status: "exited"})
		g.tick(t)
		if g.tasks() != "update-stack" || len(g.report) != 1 || !strings.Contains(g.report[0], c.why) || g.past().Left == "" || !g.past().Auto {
			t.Errorf("%s %q %+v", g.tasks(), g.report, g.past())
		}
	}
	g := newAutoRig(t)
	g.into(t)
	g.run(t, "c", ctr{status: "exited"})
	g.tick(t)
	g.run(t, "a", ctr{status: "exited"})
	g.tick(t)
	g.tick(t)
	if g.tasks() != "update-stack rollback-stack" || len(g.report) != 1 || !strings.Contains(g.report[0], "didn't bring it up either") || !g.past().Undo {
		t.Errorf("%s %q %+v", g.tasks(), g.report, g.past())
	}
}

func TestAutoUpdateLeftOut(t *testing.T) {
	// taken back by hand: not brought again
	g := newAutoRig(t)
	g.into(t)
	g.run(t, "c", ctr{status: "running"})
	g.tick(t)
	if err := g.m.setPast("dozzle", func(p *past) *past { p.State = "back"; return p }); err != nil {
		t.Fatal(err)
	}
	g.runs(t, doz+":latest a", who+":latest b", map[string]string{"a": "a", "b": "b"})
	g.is(t, ctr{image: "a", status: "running", started: g.now})
	g.end = g.end.Add(7 * 24 * time.Hour)
	g.m.autoSeen = time.Time{}
	g.into(t)
	if len(g.jobs.all) != 1 {
		t.Errorf("brought back what was taken back by hand: %s", g.tasks())
	}

	// the download failed: said, and tried again next time
	g = newAutoRig(t)
	g.into(t)
	g.jobs.all[0].State, g.jobs.all[0].Result = jobs.Failed, "Download the images failed (exit 1)"
	g.tick(t)
	if len(g.report) != 1 || !strings.Contains(g.report[0], "! dozzle wasn't updated | Download the images failed (exit 1). Its containers weren't touched.") {
		t.Errorf("%q", g.report)
	}
	g.end = g.end.Add(7 * 24 * time.Hour)
	g.m.autoSeen = time.Time{}
	g.into(t)
	if len(g.jobs.all) != 2 {
		t.Errorf("not tried again: %s", g.tasks())
	}

	// the registry doesn't answer yet
	g = newAutoRig(t)
	d := g.reg[doz]
	g.reg[doz], g.reg[who] = "", ""
	g.tick(t)
	g.now = g.now.Add(autoWait)
	if err := g.m.autoStep(context.Background()); err == nil {
		t.Error("no word about the registries")
	}
	g.reg[doz] = d
	g.tick(t)
	if g.tasks() != "" {
		t.Error("asked again at once")
	}
	g.now = g.now.Add(autoRetry)
	g.tick(t)
	if g.tasks() != "update-stack" {
		t.Errorf("not asked again: %s", g.tasks())
	}

	// off, it does nothing; with the daily check off, only its own images
	// are looked up
	g = newAutoRig(t)
	if err := g.m.SetDaily(false); err != nil {
		t.Fatal(err)
	}
	g.into(t)
	if slices.Contains(g.asked, who) || g.tasks() != "update-stack" {
		t.Errorf("asked %v, %s", g.asked, g.tasks())
	}
	g = newAutoRig(t)
	if err := g.m.SetAutoUpdate("dozzle", false); err != nil {
		t.Fatal(err)
	}
	g.into(t)
	if g.tasks() != "" || len(g.asked) != 0 {
		t.Errorf("off: %s, asked %v", g.tasks(), g.asked)
	}
	if err := g.m.SetAutoUpdate("nope", true); err == nil {
		t.Error("turned on for a stack Packrat doesn't manage")
	}
}
