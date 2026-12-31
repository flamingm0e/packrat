package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"packrat/internal/composepath"
	"packrat/internal/config"
	plans "packrat/internal/gone"
	"packrat/internal/sys"
)

const (
	oldYAML = "services:\n  app:\n    volumes:\n      - /opt/stacks/app/d:/d\n"
	newYAML = "services:\n  app:\n    volumes:\n      - /tank/app/d:/d\n"
)

type moveRig struct {
	*rig
	t   *testing.T
	id  int64
	at  int
	dir string
}

func moveJob(t *testing.T) *moveRig {
	g := setup(t)
	dir := t.TempDir()
	for _, n := range []string{"unit-running.txt", "unit-exited-0.txt", "unit-exited-1.txt", "findmnt-all.txt"} {
		b, err := os.ReadFile("testdata/" + n)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, n), b, 0o644) //nolint:errcheck
	}
	g.f.Dir = dir
	g.f.OK = append(g.f.OK, "systemd-run ", "systemctl reset-failed", "journalctl ", "mkdir ")
	g.f.Written = map[string]string{"/tank/app/compose.yaml": oldYAML}
	was := config.Stack{Name: "app", Dir: "/opt/stacks/app", Files: []string{"/opt/stacks/app/compose.yaml"}}
	is := config.Stack{Name: "app", Dir: "/tank/app", Files: []string{"/tank/app/compose.yaml"}, MovedFrom: "/opt/stacks/app"}
	if err := g.r.Config.PutStacks([]config.Stack{was, {Name: "other"}}, nil); err != nil {
		t.Fatal(err)
	}
	c := func(f string, rest ...string) []string {
		return append([]string{"docker", "compose", "-p", "app", "-f", f}, rest...)
	}
	m := &moveRig{rig: g, t: t, dir: dir}
	m.write("config.json", `{"services":{"app":{"volumes":[{"type":"bind","source":"/tank/app/d"}]}}}`)
	m.write("ps.json", `{"State":"running","Status":"Up 5 seconds","Labels":"com.docker.compose.project=app,com.docker.compose.service=app"}`)
	g.f.Commands["docker compose -p app -f /tank/app/compose.yaml config --format json"] = "config.json"
	g.f.Commands["docker ps -a --no-trunc --format json"] = "ps.json"
	j, err := g.r.SubmitDiskJob(context.Background(), DiskJob{Task: "move-stack", Title: "Move app", Disks: []string{StackLock("app")}, Steps: []Step{
		{Kind: "run", Label: "Make the new folder", Cmd: []string{"mkdir", "-p", "/tank/app"}},
		{Kind: "unit", Label: "Copy while it runs", Cmd: sys.StackCopyCmd("/opt/stacks/app", "/tank/app", false)},
		{Kind: "unit", Label: "Stop app", Cmd: c("/opt/stacks/app/compose.yaml", "stop")},
		{Kind: "unit", Label: "Copy the last changes", Cmd: sys.StackCopyCmd("/opt/stacks/app", "/tank/app", true)},
		{Kind: "stack-file", Label: "Rewrite", Dir: "/tank/app/compose.yaml", File: &StackFile{
			Move:   composepath.Move{From: "/opt/stacks/app", To: "/tank/app", Dir: "/opt/stacks/app"},
			Before: composepath.Hash([]byte(oldYAML)), After: composepath.Hash([]byte(newYAML))}},
		{Kind: "stack-record", Label: "Record", Record: &StackRecord{Put: []config.Stack{is}}},
		{Kind: "stack-check", Label: "Check app", Cmd: c("/tank/app/compose.yaml", "config", "--format", "json"), Old: "/opt/stacks/app"},
		{Kind: "unit", Label: "Start app", Cmd: c("/tank/app/compose.yaml", "up", "-d", "--force-recreate")},
		{Kind: "stack-wait", Label: "Wait", Services: []string{"app/app"}},
	}, Undo: []Step{
		{Kind: "stack-record", Label: "Record the old folder", Record: &StackRecord{Put: []config.Stack{was}}},
		{Kind: "unit", Label: "Start app from the old folder", Cmd: c("/opt/stacks/app/compose.yaml", "up", "-d", "--force-recreate")},
	}, UndoFrom: 2, UndoDone: "Packrat went back"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	m.id = j.ID
	return m
}

func (m *moveRig) write(n, s string) { os.WriteFile(filepath.Join(m.dir, n), []byte(s), 0o644) } //nolint:errcheck

// next ends the unit that runs with a status and ticks.
func (m *moveRig) next(exit string) *Job {
	m.t.Helper()
	j, _ := m.r.Get(m.id)
	if j.Unit != "" {
		m.f.Commands["systemctl show "+j.Unit+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-" + exit + ".txt"
	}
	return m.wait()
}

func (m *moveRig) wait() *Job {
	m.t.Helper()
	m.at++
	m.tick(m.t, "2026-12-04 12:"+string(rune('0'+m.at/10))+string(rune('0'+m.at%10)))
	j, _ := m.r.Get(m.id)
	return j
}

func (m *moveRig) stack() config.Stack {
	r, _ := m.r.Config.Stacks()
	if len(r.Stacks) != 2 {
		m.t.Errorf("the other stack's record is gone: %+v", r)
	}
	for _, s := range r.Stacks {
		if s.Name == "app" {
			return s
		}
	}
	return config.Stack{}
}

func TestMoveStackJob(t *testing.T) {
	m := moveJob(t)
	if j := m.wait(); j.State != Running || !strings.Contains(j.Unit, "diskb") {
		t.Fatalf("%+v", j)
	}
	if held, _ := m.r.StackJobs(); held["app"] == nil {
		t.Error("the job doesn't hold the stack")
	}
	m.next("0") // the first copy: app stops
	if _, err := m.r.Cancel(context.Background(), m.id, "admin"); err == nil || !strings.Contains(err.Error(), "halfway") {
		t.Errorf("canceled with the stack stopped: %v", err)
	}
	m.next("0") // stopped
	m.next("0") // the last copy, the file, the record, the check
	if m.f.Written["/tank/app/compose.yaml"] != newYAML || m.stack().Dir != "/tank/app" {
		t.Errorf("%q %+v", m.f.Written["/tank/app/compose.yaml"], m.stack())
	}
	m.next("0") // up
	if j := m.wait(); j.State != Running {
		t.Errorf("one look isn't enough: %+v", j)
	}
	if j := m.wait(); j.State != Done {
		t.Errorf("%s %s %v", j.State, j.Result, j.Log)
	}
}

func TestMoveStackGoesBack(t *testing.T) {
	for name, fail := range map[string]func(*moveRig) *Job{
		"the stop fails":      func(m *moveRig) *Job { return m.next("1") },
		"the last copy fails": func(m *moveRig) *Job { m.next("0"); return m.next("1") },
		"it doesn't start":    func(m *moveRig) *Job { m.next("0"); m.next("0"); return m.next("1") },
		"it still uses the old folder": func(m *moveRig) *Job {
			m.write("config.json", `{"services":{"app":{"volumes":[{"type":"bind","source":"/opt/stacks/app/d"}]}}}`)
			m.next("0")
			return m.next("0")
		},
		"it starts and dies": func(m *moveRig) *Job {
			m.write("ps.json", `{"State":"restarting","Status":"Restarting (1)","Labels":"com.docker.compose.project=app,com.docker.compose.service=app"}`)
			m.next("0")
			m.next("0")
			m.next("0")
			m.wait()
			m.wait()
			return m.wait()
		},
	} {
		m := moveJob(t)
		m.wait()
		m.next("0")
		j := fail(m)
		if j.State != Running || !strings.Contains(j.Unit, "undo") {
			t.Fatalf("%s: not on its way back: %s %s %s", name, j.State, j.Unit, j.Result)
		}
		if m.stack().Dir != "/opt/stacks/app" || m.stack().MovedFrom != "" {
			t.Errorf("%s: record %+v", name, m.stack())
		}
		if j = m.next("0"); j.State != Failed || !strings.Contains(j.Result, "Packrat went back") {
			t.Errorf("%s: %s %s", name, j.State, j.Result)
		}
	}
}

// Before the stack stops there is nothing to put back.
func TestMoveStackFirstCopyFails(t *testing.T) {
	m := moveJob(t)
	m.wait()
	j := m.next("1")
	if j.State != Failed || strings.Contains(strings.Join(m.f.Calls, "\n"), "up -d") || strings.Contains(j.Result, "went back") {
		t.Errorf("%s %s", j.State, j.Result)
	}
}

// The way back is tried a few times (Docker still starting), then said.
func TestMoveStackBackRetries(t *testing.T) {
	m := moveJob(t)
	m.wait()
	m.next("0")
	j := m.next("1")
	for i := 0; i < 20 && j.State == Running; i++ {
		j = m.next("1")
	}
	if j.State != Failed || !strings.Contains(j.Result, "Start app from the old folder didn't work") {
		t.Errorf("%s %s\n%s", j.State, j.Result, strings.Join(j.Log, "\n"))
	}
	n := 0
	for _, c := range m.f.Calls {
		if strings.HasPrefix(c, "systemd-run") && strings.Contains(c, "undo") {
			n++
		}
	}
	if n != 6 {
		t.Errorf("%d tries, want 6", n)
	}
}

// The review is made again as the job starts: when it isn't the same, or
// can't be made, no step runs (#391, #392).
func TestStackReviewStep(t *testing.T) {
	for name, c := range map[string]struct {
		check func(context.Context, int64, string) error
		runs  bool
	}{
		"the same": {func(_ context.Context, job int64, review string) error {
			if job != 1 || review != "r" {
				return errors.New("asked about something else")
			}
			return nil
		}, true},
		"changed":    {func(context.Context, int64, string) error { return errors.New("the plan changed") }, false},
		"no checker": {nil, false},
	} {
		g := setup(t)
		g.f.OK = append(g.f.OK, "mkdir ")
		g.r.StackReview = c.check
		j, err := g.r.SubmitDiskJob(context.Background(), DiskJob{Task: "move-stack", Title: "Move app", Disks: []string{StackLock("app"), StackFolder("/tank/app")},
			Steps:    []Step{{Kind: "stack-review", Label: "Check", Review: "r"}, {Kind: "run", Label: "Make the new folder", Cmd: []string{"mkdir", "-p", "/tank/app"}}},
			Undo:     []Step{{Kind: "stack-record", Label: "Back", Record: &StackRecord{}}},
			UndoFrom: 2}, "admin")
		if err != nil {
			t.Fatal(err)
		}
		if dirs, err := g.r.StackFolders(); err != nil || dirs["/tank/app"] == nil || len(dirs) != 1 {
			t.Errorf("%s: holds %v %v", name, dirs, err)
		}
		g.tick(t, "")
		j, _ = g.r.Get(j.ID)
		ran := slices.Contains(g.f.Calls, "mkdir -p /tank/app")
		if ran != c.runs || (j.State == Done) != c.runs || (!c.runs && !strings.Contains(j.Result, "othing was changed")) {
			t.Errorf("%s: ran %v, %s %q", name, ran, j.State, j.Result)
		}
		if dirs, _ := g.r.StackFolders(); len(dirs) != 0 {
			t.Errorf("%s: an ended job still holds %v", name, dirs)
		}
	}
}

// Deleting a stack with its dataset takes it out of the backup plans.
func TestPlansGone(t *testing.T) {
	g := setup(t)
	if err := g.r.Config.UpdateBackups(func(b *config.Backups) (bool, error) {
		b.Snapshots = []config.SnapshotPlan{
			{Name: "app", Datasets: []string{"tank/apps/app"}, Every: "daily", Time: "03:00", Keep: config.Keep{Daily: 7}},
			{Name: "all", Datasets: []string{"tank/apps/app", "tank/photos"}, Every: "daily", Time: "03:00", Keep: config.Keep{Daily: 7}}}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.r.SubmitDiskJob(context.Background(), DiskJob{Task: "delete-stack", Title: "Delete app", Disks: []string{StackLock("app")}, Steps: []Step{
		{Kind: "plans-gone", Label: "Update the plans", Gone: &plans.Gone{Datasets: []string{"tank/apps/app"}}, New: "~ /etc/packrat/backups.toml"},
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.r.Tick(context.Background())
	b, err := g.r.Config.Backups()
	if err != nil || len(b.Snapshots) != 1 || b.Snapshots[0].Name != "all" || !slices.Equal(b.Snapshots[0].Datasets, []string{"tank/photos"}) {
		t.Errorf("%v %+v", err, b.Snapshots)
	}
}
