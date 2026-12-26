package jobs

import (
	"context"
	"strings"
	"testing"

	"packrat/internal/config"
)

func TestPullProgress(t *testing.T) {
	out := []string{" Image x:1 Pulling", " c16bfa66b48b Pulling fs layer 0B", " 977bd1625036 Downloading 3.146MB"}
	if p := pullProgress(out); p != 0 {
		t.Error(p)
	}
	out = append(out, " c16bfa66b48b Pull complete 0B", " 977bd1625036 Download complete 0B")
	if p := pullProgress(out); p != 85 {
		t.Error(p)
	}
	if l := pullLines(out); len(l) != 1 || pullProgress(l) != -1 {
		t.Errorf("%q", l)
	}
}

func updateJob(name string) DiskJob {
	c := []string{"docker", "compose", "-p", name, "-f", "/tank/apps/" + name + "/compose.yaml"}
	return DiskJob{Task: UpdateStack, Title: "Update " + name, Disks: []string{StackLock(name), StackFolder("/tank/apps/" + name), StackUpdates}, Steps: []Step{
		{Kind: "unit", Label: "Download the images", Cmd: append(c[:6:6], "pull")},
		{Kind: "stack-swap", Label: "Keep the previous images", Pool: name},
		{Kind: "unit", Label: "Start the new containers", Cmd: append(c[:6:6], "up", "-d")},
		{Kind: "stack-watch", Label: "Watch the containers", Pool: name},
		{Kind: "stack-updated", Label: "Clean up", Pool: name},
	}}
}

// Two updates run one after the other, and one that fails doesn't stop the
// next. The download can be canceled; what comes after it can't.
func TestStackUpdates(t *testing.T) {
	m := moveJob(t)
	ctx := context.Background()
	if _, err := m.r.Cancel(ctx, m.id, "local"); err != nil {
		t.Fatal(err)
	}
	m.f.OK = append(m.f.OK, "systemctl stop ")
	var steps []string
	m.r.StackStep = func(_ context.Context, s StackStep) (bool, error) {
		steps = append(steps, s.Name+" "+s.Kind)
		return true, nil
	}
	a, err := m.r.SubmitDiskJob(ctx, updateJob("a"), "local")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := m.r.SubmitDiskJob(ctx, updateJob("b"), "local")
	get := func(j *Job) *Job {
		x, err := m.r.Store.Get(j.ID)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	if err := m.r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if get(a).State != Running || get(b).State != Waiting || !strings.Contains(get(b).WaitingFor, "Update a") {
		t.Fatalf("a %s, b %s (%s)", get(a).State, get(b).State, get(b).WaitingFor)
	}
	// past the download
	x := get(a)
	x.Params["at"] = "2"
	if err := m.r.Store.Save(x); err != nil {
		t.Fatal(err)
	}
	if _, err := m.r.Cancel(ctx, a.ID, "local"); err == nil || !strings.Contains(err.Error(), "can't be canceled halfway") {
		t.Errorf("canceled while its containers are replaced: %v", err)
	}
	m.r.mu.Lock()
	m.r.diskFail(ctx, x, "it doesn't stay up")
	err = m.r.Store.Save(x)
	m.r.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if get(a).State != Failed || get(b).State != Running {
		t.Fatalf("a %s, b %s", get(a).State, get(b).State)
	}
	if _, err := m.r.Cancel(ctx, b.ID, "local"); err != nil {
		t.Errorf("canceling the download: %v", err)
	}
	if len(steps) != 0 {
		t.Errorf("ran %v", steps)
	}
}

// An automatic update that is held up past its window doesn't start.
func TestStackUpdateAfterWindow(t *testing.T) {
	m := moveJob(t)
	ctx := context.Background()
	if _, err := m.r.Cancel(ctx, m.id, "local"); err != nil {
		t.Fatal(err)
	}
	d := updateJob("a")
	d.StackAuto, d.Until = true, m.r.now()
	a, err := m.r.SubmitDiskJob(ctx, d, "schedule")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.r.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if x, err := m.r.Store.Get(a.ID); err != nil || x.State != Skipped || x.Params[StackAuto] != "1" {
		t.Errorf("%+v %v", x, err)
	}
}

// An update waits for a backup of the stack's folder, and a backup for the
// update.
func TestUpdateWaitsForBackup(t *testing.T) {
	g := setup(t)
	if err := g.r.Config.SaveBackups(config.Backups{Restic: []config.ResticPlan{{Name: "apps", Sources: []string{"/tank/apps"}}, {Name: "photos", Sources: []string{"/tank/photos"}}}}); err != nil {
		t.Fatal(err)
	}
	up := &Job{ID: 1, Task: UpdateStack, Title: "Update a", Kind: "disk", Disks: []string{StackLock("a"), StackFolder("/tank/apps/a")}}
	bk := func(plan string) *Job {
		return &Job{ID: 2, Kind: "restic", Title: "Backup", Params: map[string]string{"plan": plan}}
	}
	rs := &Job{ID: 3, Kind: "restic-restore", Title: "Restore", Params: map[string]string{"into": `{"/x/db":"/tank/apps/a/db"}`}}
	for _, c := range []struct {
		j, run *Job
		wait   bool
	}{{up, bk("apps"), true}, {bk("apps"), up, true}, {up, bk("photos"), false}, {up, rs, true}, {rs, up, true}, {bk("apps"), rs, false}} {
		if why := g.r.backupClash(c.j, []*Job{c.run}); (why != "") != c.wait {
			t.Errorf("%s beside %s: %q", c.j.Title, c.run.Title, why)
		}
	}
}
