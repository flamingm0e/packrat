package docker

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/sys"
)

type fakeJobs struct {
	got  *jobs.DiskJob
	held map[string]*jobs.Job
	dirs map[string]*jobs.Job
}

func (f *fakeJobs) SubmitDiskJob(_ context.Context, d jobs.DiskJob, _ string) (*jobs.Job, error) {
	f.got = &d
	return &jobs.Job{ID: 9, Title: d.Title}, nil
}
func (f *fakeJobs) Get(id int64) (*jobs.Job, error)             { return &jobs.Job{ID: id}, nil }
func (f *fakeJobs) StackJobs() (map[string]*jobs.Job, error)    { return f.held, nil }
func (f *fakeJobs) StackFolders() (map[string]*jobs.Job, error) { return f.dirs, nil }

const (
	appYAML    = "services:\n  app:\n    image: x\n    volumes:\n      - /opt/stacks/app/data:/data\n      - /mnt/media:/media:ro\n"
	dockgeYAML = "services:\n  dockge:\n    volumes:\n      - /opt/stacks:/opt/stacks\n    environment:\n      - DOCKGE_STACKS_DIR=/opt/stacks\n"
)

// appsMounted: the dataset the tests put stacks in is there.
const appsMounted = "31 30 0:31 / /NASPool/apps rw - zfs NASPool/apps rw\n"

// moveSetup: app and web in /opt/stacks, Dockge in /opt/dockge, all
// running; app and dockge adopted.
func moveSetup(t *testing.T) (*Manager, *sys.Fake, *fakeJobs) {
	m, f := setup(t)
	inv, _ := m.Inventory(context.Background())
	for i := range inv.Pools {
		inv.Pools[i].Imported = true
	}
	f.Commands["docker compose ls --all --format json"] = "move/ls.json"
	f.Commands["docker ps -a --no-trunc --format json"] = "move/ps.json"
	for _, s := range []string{"app", "web"} {
		f.Commands["docker compose -p "+s+" -f /opt/stacks/"+s+"/compose.yaml config --format json"] = "move/" + s + ".json"
		f.Commands["docker compose -p "+s+" -f /opt/stacks/"+s+"/compose.yaml --profile * config --format json"] = "move/" + s + ".json"
	}
	f.Commands["docker compose -p dockge -f /opt/dockge/compose.yaml config --format json"] = "move/dockge.json"
	f.Commands["docker compose -p dockge -f /opt/dockge/compose.yaml --profile * config --format json"] = "move/dockge.json"
	f.Files["/proc/self/mountinfo"] = "move/mountinfo"
	f.Globs = nil
	f.Written = map[string]string{"/opt/stacks/app/compose.yaml": appYAML, "/opt/stacks/app/.env": "PASS=secret\nDIR=/opt/stacks/app/x\n",
		"/opt/stacks/web/compose.yaml": "services: {}\n", "/opt/dockge/compose.yaml": dockgeYAML}
	j := &fakeJobs{}
	m.Jobs = j
	m.Tree = func(context.Context, string) (Size, error) { return Size{Bytes: 1 << 30, Files: 10}, nil }
	m.Free = func(string) (int64, error) { return 10 << 30, nil }
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{
		{Name: "app", Dir: "/opt/stacks/app", Files: []string{"/opt/stacks/app/compose.yaml"}, Ports: []string{"80/tcp@public"}},
		{Name: "dockge", Dir: "/opt/dockge", Files: []string{"/opt/dockge/compose.yaml"}},
	}}); err != nil {
		t.Fatal(err)
	}
	return m, f, j
}

func labels2(l []jobs.Step) string {
	var s []string
	for _, x := range l {
		s = append(s, x.Label)
	}
	return strings.Join(s, " | ")
}

func TestMoveStack(t *testing.T) {
	m, f, j := moveSetup(t)
	ctx := context.Background()
	q := Request{Action: "move", Name: "app", Dir: "/NASPool/apps/app", NewDataset: "NASPool/apps/app"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	mv := pl.Move
	if mv.From != "/opt/stacks/app" || mv.To != "/NASPool/apps/app" || mv.Bytes != 1<<30 || !slices.Equal(mv.Stays, []string{"/mnt/media"}) || !slices.Equal(mv.Volumes, []string{"app_cache"}) || len(mv.Changes) != 2 {
		t.Fatalf("%+v", mv)
	}
	if d := strings.Join(mv.Changes[0].Diff, "\n"); d != "-       - /opt/stacks/app/data:/data\n+       - /NASPool/apps/app/data:/data" {
		t.Errorf("diff:\n%s", d)
	}
	if w := strings.Join(pl.Warnings, " "); !strings.Contains(w, "Dockge sees only stacks in /opt/stacks") {
		t.Errorf("warnings: %s", w)
	}
	q.Revision = pl.Revision
	m.Now = func() time.Time { return time.Date(2026, 12, 5, 10, 1, 0, 0, time.UTC) } // a minute later: the same plan
	res, err := m.Apply(ctx, q, "admin")
	if err != nil || res.Job == nil || res.Job.ID != 9 {
		t.Fatalf("%+v %v", res, err)
	}
	want := "Check again that everything is as reviewed | Make the new folder | Copy /opt/stacks/app while it runs | Stop app | Copy the last changes | Rewrite the paths in compose.yaml (app) | Rewrite the paths in .env (app) | Record the new folder | Check app | Start app | Wait until everything runs"
	if got := labels2(j.got.Steps); got != want {
		t.Errorf("steps:\n%s, want\n%s", got, want)
	}
	if j.got.UndoFrom != 3 || labels2(j.got.Undo) != "Record the old folder | Start app from the old folder" || !slices.Equal(j.got.Disks, []string{"folder /opt/stacks/app", "folder /NASPool/apps/app", "stack app"}) {
		t.Errorf("undo from %d: %s; holds %v", j.got.UndoFrom, labels2(j.got.Undo), j.got.Disks)
	}
	r := j.got.Steps[7].Record.Put[0]
	if r.Dir != "/NASPool/apps/app" || r.Files[0] != "/NASPool/apps/app/compose.yaml" || r.MovedFrom != "/opt/stacks/app" || len(r.Ports) != 1 {
		t.Errorf("record: %+v", r)
	}
	// a password in the .env is in neither the plan nor the job
	for _, s := range append(pl.Commands, mv.Changes[1].Diff...) {
		if strings.Contains(s, "secret") {
			t.Errorf("shows the password: %s", s)
		}
	}
	for _, s := range j.got.Steps {
		if s.Kind == "unit" {
			if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(1, "diska"), "x", s.Cmd)); err != nil {
				t.Error(err)
			}
		}
	}
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "write ") {
			t.Errorf("the plan wrote: %s", c)
		}
	}
	// nothing else changes it while the job runs
	j.held = map[string]*jobs.Job{"app": {ID: 9, Title: "Move app"}}
	if _, err := m.Plan(ctx, Request{Action: "stop", Name: "app"}); err == nil || !strings.Contains(err.Error(), "job 9") {
		t.Errorf("stop during the move: %v", err)
	}
}

func TestMoveStacksFolder(t *testing.T) {
	m, _, j := moveSetup(t)
	ctx := context.Background()
	q := Request{Action: "move", Name: "dockge", StacksFolder: true, Dir: "/NASPool/apps/stacks"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pl.Move.Stacks, []string{"app", "web"}) || !slices.Equal(pl.Move.Stopped, []string{"app", "web", "dockge"}) || !strings.Contains(strings.Join(pl.Notes, " "), "also adopts web") {
		t.Errorf("%+v %v", pl.Move, pl.Notes)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
	var own *jobs.Step
	for i, s := range j.got.Steps {
		if s.Kind == "stack-file" && s.Dir == "/opt/dockge/compose.yaml" {
			own = &j.got.Steps[i]
		}
	}
	if own == nil || !own.File.Move.Both {
		t.Fatalf("Dockge's own file isn't changed: %s", labels2(j.got.Steps))
	}
	if got := labels2(j.got.Undo); got != "Put compose.yaml back (dockge) | Record the old folder | Start app from the old folder | Start web from the old folder | Start dockge from the old folder" {
		t.Errorf("undo: %s", got)
	}
	if d := j.got.Undo[1].Record.Drop; !slices.Equal(d, []string{"web"}) {
		t.Errorf("going back also un-adopts web: %v", d)
	}
}

// What a stack left behind in the folder would be copied along.
// Stacks with no containers stay listed when every running stack beside them
// has moved out: Dockge's stacks folder is searched, and so is the folder a
// stack was moved from.
func TestStoppedStacksStayListed(t *testing.T) {
	for _, c := range []struct {
		name  string
		saved []config.Stack
	}{
		{"Dockge's folder", []config.Stack{
			{Name: "app", Dir: "/NASPool/apps/app", Files: []string{"/NASPool/apps/app/compose.yaml"}},
			{Name: "dockge", Dir: "/opt/dockge", Files: []string{"/opt/dockge/compose.yaml"}},
		}},
		{"the folder a stack moved from", []config.Stack{
			{Name: "app", Dir: "/NASPool/apps/app", Files: []string{"/NASPool/apps/app/compose.yaml"}, MovedFrom: "/opt/stacks/app"},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, f, _ := moveSetup(t)
			delete(f.Commands, "docker compose ls --all --format json")
			f.Globs = map[string][]string{"/opt/stacks/*/compose.yaml": {"/opt/stacks/app/compose.yaml", "/opt/stacks/idle/compose.yaml"}}
			if err := m.Store.SaveStacks(config.Stacks{Stacks: c.saved}); err != nil {
				t.Fatal(err)
			}
			l, err := m.stacks(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, s := range l {
				got[s.Name] = s.Dir
			}
			if got["idle"] != "/opt/stacks/idle" || got["app"] != "/NASPool/apps/app" || len(l) != len(c.saved)+1 {
				t.Errorf("%v", got)
			}
		})
	}
}

func TestMoveFolderLeftover(t *testing.T) {
	m, _, _ := moveSetup(t)
	if err := m.Store.PutStacks([]config.Stack{{Name: "blog", Dir: "/NASPool/apps/blog", Files: []string{"/NASPool/apps/blog/compose.yaml"}, MovedFrom: "/opt/stacks/blog"}}, nil); err != nil {
		t.Fatal(err)
	}
	pl, err := m.Plan(context.Background(), Request{Action: "move", Name: "dockge", StacksFolder: true, Dir: "/NASPool/apps/stacks"})
	if err != nil || !strings.Contains(strings.Join(pl.Warnings, " "), "/opt/stacks/blog is what blog left behind") {
		t.Errorf("%v %+v", err, pl)
	}
}

func TestMoveRefuses(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		q    Request
		do   func(*Manager, *sys.Fake)
		want string
	}{
		{"not adopted", Request{Name: "web", Dir: "/NASPool/apps/web"}, nil, "adopt it first"},
		{"not a pool", Request{Name: "app", Dir: "/opt/other"}, nil, "isn't on a pool"},
		{"inside itself", Request{Name: "app", Dir: "/opt/stacks/app/new"}, nil, "inside each other"},
		{"no space", Request{Name: "app", Dir: "/NASPool/apps/app"}, func(m *Manager, _ *sys.Fake) { m.Free = func(string) (int64, error) { return 1 << 30, nil } }, "only 1.0 GiB is free"},
		{"not Dockge", Request{Name: "app", Dir: "/NASPool/apps/stacks", StacksFolder: true}, nil, "no stacks folder"},
		{"a mount inside", Request{Name: "app", Dir: "/NASPool/apps/app"}, func(_ *Manager, f *sys.Fake) {
			f.Written["/proc/self/mountinfo"] = appsMounted + "30 25 0:30 / /opt/stacks/app/nfs rw - nfs x rw\n"
		}, "mounted at /opt/stacks/app/nfs"},
		{"mounts that can't be read", Request{Name: "app", Dir: "/NASPool/apps/app"}, func(_ *Manager, f *sys.Fake) { delete(f.Files, "/proc/self/mountinfo") }, "reading what is mounted"},
		{"Dockge names the new folder already", Request{Name: "dockge", Dir: "/NASPool/apps/stacks", StacksFolder: true}, func(_ *Manager, f *sys.Fake) {
			f.Written["/opt/dockge/compose.yaml"] = dockgeYAML + "# \n      - /NASPool/apps/stacks:/x\n"
		}, "already"},
	} {
		m, f, _ := moveSetup(t)
		if c.do != nil {
			c.do(m, f)
		}
		c.q.Action = "move"
		if _, err := m.Plan(ctx, c.q); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// A folder that is a mount of its own moves (#396).
func TestMoveFromItsOwnMount(t *testing.T) {
	m, f, _ := moveSetup(t)
	f.Written["/proc/self/mountinfo"] = appsMounted + "30 25 0:30 / /opt/stacks/app rw - xfs x rw\n"
	if _, err := m.Plan(context.Background(), Request{Action: "move", Name: "app", Dir: "/NASPool/apps/app"}); err != nil {
		t.Error(err)
	}
}

// An old folder that is gone already is only forgotten: no name to type.
func TestDeleteOldRecordOnly(t *testing.T) {
	m, _, j := moveSetup(t)
	ctx := context.Background()
	if err := m.Store.PutStacks([]config.Stack{{Name: "app", Dir: "/NASPool/apps/app", Files: []string{"/NASPool/apps/app/compose.yaml"}, MovedFrom: "/opt/stacks/app"}}, nil); err != nil {
		t.Fatal(err)
	}
	q := Request{Action: "delete-old", Name: "app"}
	pl, err := m.Plan(ctx, q)
	if err != nil || len(pl.Commands) != 0 { // how the UI and pkr tell
		t.Fatalf("%v %+v", err, pl)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q, "admin"); err != nil || j.got != nil {
		t.Fatalf("%v %+v", err, j.got)
	}
	if rec, _ := m.Store.Stacks(); rec.Stacks[0].MovedFrom != "" {
		t.Error("not forgotten")
	}
}

func TestDeleteOld(t *testing.T) {
	m, f, j := moveSetup(t)
	ctx := context.Background()
	q := Request{Action: "delete-old", Name: "app"}
	if _, err := m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "no old folder") {
		t.Errorf("never moved: %v", err)
	}
	if err := m.Store.PutStacks([]config.Stack{{Name: "app", Dir: "/NASPool/apps/app", Files: []string{"/NASPool/apps/app/compose.yaml"}, MovedFrom: "/opt/stacks/app"}}, nil); err != nil {
		t.Fatal(err)
	}
	// gone already: only forgotten
	pl, err := m.Plan(ctx, q)
	if err != nil || pl.job != nil || pl.record == nil {
		t.Fatalf("gone: %+v %v", pl, err)
	}
	f.ModTimes["/opt/stacks/app"] = time.Now()
	f.Commands["docker compose -p app -f /NASPool/apps/app/compose.yaml config --format json"] = "move/web.json"
	inspect := "docker container inspect " + strings.Repeat("a", 64) + " " + strings.Repeat("b", 64) + " " + strings.Repeat("c", 64)
	f.Commands[inspect] = "move/inspect.json"
	// docker compose ls still says /opt/stacks/app: another tool started it
	if _, err := m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "runs from /opt/stacks/app") {
		t.Errorf("runs from the old copy: %v", err)
	}
	f.Commands["docker compose ls --all --format json"] = ""
	if pl, err = m.Plan(ctx, q); err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	// the name, as for deleting a stack (#397)
	for _, c := range []string{"", "web"} {
		q.Confirm = c
		if _, err := m.Apply(ctx, q, "admin"); err == nil || !strings.Contains(err.Error(), "type the stack's name, app") || j.got != nil {
			t.Fatalf("confirmed with %q: %v", c, err)
		}
	}
	q.Confirm = "app"
	if _, err := m.Apply(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
	if c := strings.Join(j.got.Steps[1].Cmd, " "); c != "rm -rf --one-file-system -- /opt/stacks/app" || j.got.Steps[2].Record.Put[0].MovedFrom != "" {
		t.Errorf("%+v", j.got.Steps)
	}
	// a container outside Compose that uses it
	f.Commands[inspect] = "move/inspect-old.json"
	if _, err := m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "the container old uses") {
		t.Errorf("in use: %v", err)
	}
	f.Commands[inspect] = "move/inspect.json"
	delete(f.Files, "/proc/self/mountinfo")
	if _, err := m.Plan(ctx, q); err == nil {
		t.Error("deletes without knowing what is mounted there")
	}
}

// holding makes the fake runner hold what each submitted job reserves, as
// the real one does while it waits or runs.
func (f *fakeJobs) holding(id int64) {
	j := &jobs.Job{ID: id, Title: f.got.Title}
	if f.held == nil {
		f.held, f.dirs = map[string]*jobs.Job{}, map[string]*jobs.Job{}
	}
	for _, d := range f.got.Disks {
		if n, ok := strings.CutPrefix(d, "stack "); ok {
			f.held[n] = j
		}
		if n, ok := strings.CutPrefix(d, "folder "); ok {
			f.dirs[n] = j
		}
	}
}

// Two moves never share a folder, also before the first one wrote anything
// into it: the last pass of each deletes what isn't its own (#392).
func TestMoveReservesItsFolders(t *testing.T) {
	m, f, j := moveSetup(t)
	ctx := context.Background()
	submit := func(q Request) error {
		pl, err := m.Plan(ctx, q)
		if err != nil {
			return err
		}
		q.Revision = pl.Revision
		_, err = m.Apply(ctx, q, "admin")
		return err
	}
	if err := submit(Request{Action: "move", Name: "app", Dir: "/NASPool/apps/target"}); err != nil {
		t.Fatal(err)
	}
	first := j.got
	j.holding(9)
	f.Files["/NASPool/apps/x"] = ""
	for _, dir := range []string{"/NASPool/apps/target", "/NASPool/apps/target/sub", "/NASPool/apps"} {
		if err := submit(Request{Action: "move", Name: "dockge", Dir: dir}); err == nil || !strings.Contains(err.Error(), "job 9 is working in /NASPool/apps/target") {
			t.Errorf("a second move to %s: %v", dir, err)
		}
	}
	// a new dataset would be mounted over it
	if err := submit(Request{Action: "move", Name: "dockge", Dir: "/NASPool/apps/target/a/b", NewDataset: "NASPool/apps/target"}); err == nil {
		t.Error("a new dataset over the first move's folder")
	}
	// nor is what the first one still reads moved or deleted under it
	if err := submit(Request{Action: "move", Name: "dockge", StacksFolder: true, Dir: "/NASPool/apps/stacks"}); err == nil || !strings.Contains(err.Error(), "job 9") {
		t.Errorf("moving the folder around it: %v", err)
	}
	if j.got != first {
		t.Fatal("a refused move was submitted")
	}
	if err := submit(Request{Action: "move", Name: "dockge", Dir: "/NASPool/apps/target2"}); err != nil {
		t.Errorf("another folder: %v", err)
	}
}

// A move that waited looks again before it copies: at the folder it copies
// into, the mounts and the files (#392).
func TestMoveRechecks(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		do   func(*Manager, *sys.Fake)
		want string
	}{
		"nothing changed": {func(*Manager, *sys.Fake) {}, ""},
		"the folder has files now": {func(_ *Manager, f *sys.Fake) {
			f.ModTimes["/NASPool/apps/app"] = time.Now()
			f.Globs = map[string][]string{"/NASPool/apps/app/*": {"/NASPool/apps/app/theirs"}}
		}, "isn't empty"},
		"a disk is mounted inside": {func(_ *Manager, f *sys.Fake) {
			f.Written["/proc/self/mountinfo"] = appsMounted + "30 25 0:30 / /opt/stacks/app/nfs rw - nfs x rw\n"
		}, "mounted at"},
		"the compose file changed": {func(_ *Manager, f *sys.Fake) {
			f.Written["/opt/stacks/app/compose.yaml"] = appYAML + "# more\n"
		}, "changed since you reviewed"},
	} {
		m, f, j := moveSetup(t)
		q := Request{Action: "move", Name: "app", Dir: "/NASPool/apps/app"}
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		if _, err := m.Apply(ctx, q, "admin"); err != nil {
			t.Fatal(err)
		}
		j.holding(9)
		c.do(m, f)
		err = m.Recheck(ctx, 9, j.got.Steps[0].Review)
		if (err == nil) != (c.want == "") || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", name, err)
		}
		if c.want == "" {
			if err := m.Recheck(ctx, 10, j.got.Steps[0].Review); err == nil {
				t.Error("another job took over its stack")
			}
		}
	}
	m, _, _ := moveSetup(t)
	if err := m.Recheck(ctx, 9, ""); err == nil {
		t.Error("a job without its review went on")
	}
}

// The top of a dataset takes a stack when it's empty, hidden files counted,
// and only when the dataset is really there (owner, 2026-12-26).
func TestMoveToTheTopOfADataset(t *testing.T) {
	ctx := context.Background()
	q := Request{Action: "move", Name: "app", Dir: "/NASPool/apps"}
	m, f, _ := moveSetup(t)
	f.ModTimes["/NASPool/apps"] = time.Now()
	pl, err := m.Plan(ctx, q)
	if err != nil || pl.Move.To != "/NASPool/apps" {
		t.Fatalf("empty: %+v %v", pl, err)
	}
	if err := m.Store.SaveShares(config.Shares{Shares: []config.Share{{Name: "apps", Path: "/NASPool/apps"}}}); err != nil {
		t.Fatal(err)
	}
	if pl, err = m.Plan(ctx, q); err != nil || !strings.Contains(strings.Join(pl.Warnings, " "), "The share apps is this folder: whoever can open it sees the stack's files, which can hold passwords, and anything saved there during the move is deleted") {
		t.Errorf("shared: %+v %v", pl, err)
	}
	f.Globs = map[string][]string{"/NASPool/apps/*": {"/NASPool/apps/.keep"}}
	if _, err = m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "isn't empty: pick a new or empty folder, such as /NASPool/apps/app") {
		t.Errorf("not empty: %v", err)
	}
	f.Globs = nil
	f.Written["/proc/self/mountinfo"] = "30 25 0:30 / /NASPool rw - zfs NASPool rw\n"
	for _, d := range []string{"/NASPool/apps", "/NASPool/apps/app"} {
		q.Dir = d
		if _, err = m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "NASPool/apps isn't mounted") {
			t.Errorf("%s, not mounted: %v", d, err)
		}
	}
	q.Dir = "/NASPool/app"
	if _, err = m.Plan(ctx, q); err != nil {
		t.Errorf("beside it: %v", err)
	}
}
