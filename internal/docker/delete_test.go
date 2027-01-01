package docker

import (
	"context"
	"slices"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/jobs"
	"packrat/internal/sys"
)

func deleteSetup(t *testing.T) (*Manager, *sys.Fake, *fakeJobs) {
	m, f, j := moveSetup(t)
	f.Commands["docker system df -v --format json"] = "move/df.json"
	f.Commands["docker network ls --no-trunc --format json"] = ""
	f.Commands["docker volume inspect app_cache"] = "move/volume.json"
	f.Commands["docker container inspect "+strings.Repeat("a", 64)+" "+strings.Repeat("b", 64)+" "+strings.Repeat("c", 64)] = "move/inspect-all.json"
	return m, f, j
}

func TestDeleteStack(t *testing.T) {
	m, f, j := deleteSetup(t)
	ctx := context.Background()
	q := Request{Action: "delete", Name: "app"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	d := pl.Delete
	// the external volume isn't its own; its folder and /mnt/media are named
	if len(d.Volumes) != 1 || d.Volumes[0].Name != "app_cache" || d.Volumes[0].Bytes != 5e6 || d.NoFolder != "" || !slices.Equal(d.Stays, []string{"/mnt/media"}) {
		t.Fatalf("%+v", d)
	}
	if c := strings.Join(pl.Commands, "\n"); strings.Contains(c, "rm ") || strings.Contains(c, "volume rm") || !strings.Contains(c, "docker compose -p app -f /opt/stacks/app/compose.yaml --profile * down --remove-orphans\n") {
		t.Errorf("by default only the containers go:\n%s", c)
	}
	all := q
	all.Folder, all.Volumes = true, true
	pa, err := m.Plan(ctx, all)
	if err != nil {
		t.Fatal(err)
	}
	// the review without the folder can't be applied with it
	all.Revision, all.Confirm = pl.Revision, "app"
	if _, err := m.Apply(ctx, all, ""); err != ErrStale {
		t.Errorf("another review's revision: %v", err)
	}
	all.Revision, all.Confirm = pa.Revision, "ap"
	if _, err := m.Apply(ctx, all, ""); err == nil || j.got != nil {
		t.Errorf("deleted without its name: %v", err)
	}
	all.Confirm = "app"
	if _, err := m.Apply(ctx, all, ""); err != nil {
		t.Fatal(err)
	}
	var cmds []string
	for _, s := range j.got.Steps {
		cmds = append(cmds, strings.Join(s.Cmd, " "))
	}
	if !slices.Equal(cmds, []string{"", "docker compose -p app -f /opt/stacks/app/compose.yaml --profile * down --remove-orphans", "docker volume rm app_cache", "rm -rf --one-file-system -- /opt/stacks/app", ""}) || !slices.Equal(j.got.Steps[4].Record.Drop, []string{"app"}) {
		t.Errorf("%q", cmds)
	}
	// a mount that isn't a dataset inside a pool is emptied, not removed
	f.Written["/proc/self/mountinfo"] = "30 25 0:30 / /opt/stacks/app rw - zfs x rw\n"
	if pa, err = m.Plan(ctx, all); err != nil || !strings.Contains(strings.Join(pa.Commands, "\n"), "find /opt/stacks/app -xdev -mindepth 1 -delete") {
		t.Errorf("a mount point: %v %v", err, pa)
	}
}

// A stack in a ZFS dataset of its own (owner, 2026-12-31): deleting the
// folder destroys the dataset with the reviewed snapshots, and the backup
// plans that use it follow.
func TestDeleteOwnDataset(t *testing.T) {
	ctx := context.Background()
	const mounted = "30 25 0:30 / /opt/stacks/app rw - zfs tank/apps/app rw\n"
	const loss = "zfs list -Hp -t filesystem,volume,snapshot -r -o name,used,creation,guid tank/apps/app"
	own := func(t *testing.T) (*Manager, *sys.Fake, *fakeJobs) {
		m, f, j := deleteSetup(t)
		f.Written["/proc/self/mountinfo"] = mounted
		f.Commands["zfs list -H -o name tank/apps/app"] = ""
		f.Commands[loss] = "move/own-loss.txt"
		f.Commands["zfs list -H -r -t filesystem,volume -o name,mountpoint,mounted tank/apps/app"] = "move/own-mountpoint.txt"
		m.Datasets = &datasets.Manager{Host: f, Store: m.Store, ProcRoot: t.TempDir()}
		return m, f, j
	}
	cmdOf := func(j *jobs.DiskJob) string {
		for _, s := range j.Steps {
			if len(s.Cmd) > 0 && s.Cmd[0] != "docker" {
				return strings.Join(s.Cmd, " ")
			}
		}
		return ""
	}
	m, f, j := own(t)
	if err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		b.Snapshots = []config.SnapshotPlan{{Name: "apps", Datasets: []string{"tank/apps/app"}, Every: "daily", Time: "03:00", Keep: config.Keep{Daily: 7}}}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	q := Request{Action: "delete", Name: "app"}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if d := pl.Delete; d.Dataset != "tank/apps/app" || d.Snapshots != 2 || d.Oldest == "" || d.NoFolder != "" || strings.Contains(strings.Join(pl.Commands, "\n"), "zfs") {
		t.Fatalf("not ticked: it's offered, and stays: %+v %q", d, pl.Commands)
	}
	q.Folder, q.Confirm = true, "app"
	if pl, err = m.Plan(ctx, q); err != nil {
		t.Fatal(err)
	}
	if c := strings.Join(pl.Commands, "\n"); !strings.Contains(c, "zfs destroy -r tank/apps/app") || !strings.Contains(c, "- snapshot plan apps") || !strings.Contains(strings.Join(pl.Notes, "\n"), "its 2 snapshots") {
		t.Errorf("%s\n%q", c, pl.Notes)
	}
	// as many snapshots, but another one: reviewed again
	q.Revision = pl.Revision
	f.Commands[loss] = "move/own-loss-again.txt"
	if _, err := m.Apply(ctx, q, ""); err != ErrStale || j.got != nil {
		t.Errorf("another snapshot: %v", err)
	}
	f.Commands[loss] = "move/own-loss.txt"
	if _, err := m.Apply(ctx, q, ""); err != nil {
		t.Fatal(err)
	}
	if got := cmdOf(j.got); got != "zfs destroy -r tank/apps/app" {
		t.Errorf("%q", got)
	}
	if n := len(j.got.Steps); j.got.Steps[n-2].Kind != "plans-gone" || !slices.Equal(j.got.Steps[n-2].Gone.Datasets, []string{"tank/apps/app"}) || j.got.Steps[n-1].Kind != "stack-record" {
		t.Errorf("%+v", j.got.Steps)
	}

	// no snapshots: without -r, so one taken meanwhile stops it
	m, f, j = own(t)
	f.Commands[loss] = "move/own-loss-bare.txt"
	q.Revision = ""
	if pl, err = m.Plan(ctx, q); err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q, ""); err != nil || cmdOf(j.got) != "zfs destroy tank/apps/app" {
		t.Errorf("no snapshots: %v %+v", err, j.got)
	}

	// a dataset inside it, not mounted
	m, f, _ = own(t)
	f.Commands[loss] = "move/own-loss-child.txt"
	if _, err := m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "tank/apps/app/db") {
		t.Errorf("a dataset inside: %v", err)
	}
	if pl, err := m.Plan(ctx, Request{Action: "delete", Name: "app"}); err != nil || pl.Delete.NoFolder == "" {
		t.Errorf("keeping the folder: %v", err)
	}

	// not the whole dataset, or mounted elsewhere too, or a pool's top: never destroyed
	for _, mi := range []string{
		"30 25 0:30 /sub /opt/stacks/app rw - zfs tank/apps/app rw\n",
		mounted + "31 25 0:30 / /srv/x rw - zfs tank/apps/app rw\n",
		mounted + "31 30 0:31 / /opt/stacks/app rw - ext4 /dev/sdb1 rw\n",
		"30 25 0:30 / /opt/stacks/app rw - zfs tank rw\n",
	} {
		m, f, _ = own(t)
		f.Written["/proc/self/mountinfo"] = mi
		pl, err := m.Plan(ctx, q)
		if err != nil || pl.Delete.Dataset != "" || strings.Contains(strings.Join(pl.Commands, "\n"), "zfs") {
			t.Errorf("%s%v %+v", mi, err, pl)
		}
	}
}

func TestDeleteKeepsWhatOthersUse(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		do   func(*Manager, *sys.Fake)
		want string
	}{
		"another stack": {func(_ *Manager, f *sys.Fake) {
			f.Commands["docker compose -p web -f /opt/stacks/web/compose.yaml config --format json"] = "move/app.json"
		}, "web uses /opt/stacks/app/data"},
		"a share": {func(m *Manager, _ *sys.Fake) {
			m.Shared = func(context.Context, string) []string { return []string{"docs"} }
		}, "shared (docs)"},
		"another job": {func(m *Manager, _ *sys.Fake) {
			m.Jobs.(*fakeJobs).dirs = map[string]*jobs.Job{"/opt/stacks/app/x": {ID: 7, Title: "Move y"}}
		}, "job 7 is working in"},
		"a mount inside": {func(_ *Manager, f *sys.Fake) { f.Written["/proc/self/mountinfo"] = "1 2 3 / /opt/stacks/app/nfs rw\n" }, "mounted at /opt/stacks/app/nfs"},
	} {
		m, f, _ := deleteSetup(t)
		c.do(m, f)
		pl, err := m.Plan(ctx, Request{Action: "delete", Name: "app"})
		if err != nil || !strings.Contains(pl.Delete.NoFolder, c.want) {
			t.Errorf("%s: %v %+v", name, err, pl)
		}
		if _, err := m.Plan(ctx, Request{Action: "delete", Name: "app", Folder: true}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s, with the folder: %v", name, err)
		}
	}
	// a container of another stack on its volume
	m, f, _ := deleteSetup(t)
	f.Commands["docker container inspect "+strings.Repeat("a", 64)+" "+strings.Repeat("b", 64)+" "+strings.Repeat("c", 64)] = "move/inspect-shared.json"
	if _, err := m.Plan(ctx, Request{Action: "delete", Name: "app", Volumes: true}); err == nil || !strings.Contains(err.Error(), "uses the volume app_cache too") {
		t.Errorf("a shared volume: %v", err)
	}
	// #395: a stack that is down, so has no container on it, names it as external
	m, f, j := deleteSetup(t)
	const webConfig = "docker compose -p web -f /opt/stacks/web/compose.yaml config --format json"
	const webAll = "docker compose -p web -f /opt/stacks/web/compose.yaml --profile * config --format json"
	volumes := Request{Action: "delete", Name: "app", Volumes: true}
	pl, err := m.Plan(ctx, volumes)
	if err != nil {
		t.Fatal(err)
	}
	volumes.Revision, volumes.Confirm = pl.Revision, "app"
	f.Commands[webConfig], f.Commands[webAll] = "move/web-external.json", "move/web-external.json"
	if _, err := m.Apply(ctx, volumes, ""); err == nil || !strings.Contains(err.Error(), "the stack web uses the volume app_cache too") || j.got != nil {
		t.Errorf("a stack that is down: %v", err)
	}
	if pl, err := m.Plan(ctx, Request{Action: "delete", Name: "app"}); err != nil || len(pl.Delete.Volumes) != 1 || pl.Delete.NoVolumes == "" {
		t.Errorf("keeping them: %v %+v", err, pl)
	}
	// one whose file can't be read may use it
	f.Exit = map[string]int{webConfig: 1}
	if _, err := m.Plan(ctx, volumes); err == nil || !strings.Contains(err.Error(), "can't tell whether it uses them") {
		t.Errorf("an unreadable stack: %v", err)
	}
	f.Exit = nil
	f.Commands[webConfig], f.Commands[webAll] = "move/web.json", "move/web.json" // it no longer names it
	if _, err := m.Apply(ctx, volumes, ""); err != nil || j.got == nil {
		t.Errorf("after the reference is gone: %v", err)
	}
	if _, err := m.Plan(ctx, Request{Action: "delete", Name: "web"}); err == nil || !strings.Contains(err.Error(), "adopt it first") {
		t.Errorf("not managed: %v", err)
	}
}

// #394: volumes that can't be listed are not no volumes.
func TestDeleteWithoutVolumeList(t *testing.T) {
	ctx := context.Background()
	inspect := "docker container inspect " + strings.Repeat("a", 64) + " " + strings.Repeat("b", 64) + " " + strings.Repeat("c", 64)
	for _, fails := range []string{"docker system df -v --format json", inspect} {
		m, f, j := deleteSetup(t)
		q := Request{Action: "delete", Name: "app", Volumes: true, Confirm: "app"}
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		f.Exit = map[string]int{fails: 1}
		if _, err := m.Plan(ctx, q); err == nil || !strings.Contains(err.Error(), "can't be listed") {
			t.Errorf("planned without %q: %v", fails, err)
		}
		if _, err := m.Apply(ctx, q, ""); err == nil || j.got != nil {
			t.Errorf("deleted without %q: %v", fails, err)
		}
		// keeping them still works
		q.Volumes = false
		if pl, err = m.Plan(ctx, q); err != nil || pl.Delete.NoVolumes == "" || strings.Contains(strings.Join(pl.Commands, " "), "volume rm") {
			t.Fatalf("keeping them without %q: %v %+v", fails, err, pl)
		}
		q.Revision = pl.Revision
		if _, err := m.Apply(ctx, q, ""); err != nil || j.got == nil {
			t.Errorf("keeping them without %q: %v", fails, err)
		}
	}
}

// #391: the volumes that go are the reviewed ones: more, fewer, or another
// one under the same name is another review, for Apply and for a job that
// waited.
func TestDeleteVolumesAsReviewed(t *testing.T) {
	ctx := context.Background()
	const config = "docker compose -p app -f /opt/stacks/app/compose.yaml config --format json"
	const all = "docker compose -p app -f /opt/stacks/app/compose.yaml --profile * config --format json"
	for name, change := range map[string]func(*sys.Fake){
		"one more":               func(f *sys.Fake) { f.Commands[config], f.Commands[all] = "move/app-both.json", "move/app-both.json" },
		"one fewer":              func(f *sys.Fake) { f.Commands[config], f.Commands[all] = "move/app-none.json", "move/app-none.json" },
		"made again since":       func(f *sys.Fake) { f.Commands["docker volume inspect app_cache"] = "move/volume-again.json" },
		"can't be looked at":     func(f *sys.Fake) { f.Exit = map[string]int{"docker volume inspect app_cache": 1} },
		"its file is unreadable": func(f *sys.Fake) { f.Exit = map[string]int{config: 1} },
	} {
		m, f, j := deleteSetup(t)
		f.Commands["docker volume inspect shared_ext"] = "move/volume-ext.json"
		q := Request{Action: "delete", Name: "app", Volumes: true, Confirm: "app"}
		pl, err := m.Plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		if _, err := m.Apply(ctx, q, ""); err != nil {
			t.Fatal(err)
		}
		review := j.got.Steps[0].Review
		j.holding(9)
		if err := m.Recheck(ctx, 9, review); err != nil {
			t.Errorf("%s: nothing changed yet: %v", name, err)
		}
		change(f)
		if err := m.Recheck(ctx, 9, review); err == nil {
			t.Errorf("%s: the job went on", name)
		}
		j.got, j.held, j.dirs = nil, nil, nil
		if _, err := m.Apply(ctx, q, ""); err == nil || j.got != nil {
			t.Errorf("%s: applied", name)
		}
	}
	// the unnamed volumes of its containers are its own too
	m, f, _ := deleteSetup(t)
	f.Commands["docker system df -v --format json"] = "move/df-unnamed.json"
	f.Commands["docker container inspect "+strings.Repeat("a", 64)+" "+strings.Repeat("b", 64)+" "+strings.Repeat("c", 64)] = "move/inspect-unnamed.json"
	if pl, err := m.Plan(ctx, Request{Action: "delete", Name: "app"}); err != nil || len(pl.Delete.Volumes) != 2 {
		t.Errorf("unnamed volumes: %v %+v", err, pl)
	}
}

// What Compose labeled as the stack's is its own, whether or not its file
// still names it, and exactly what is listed goes.
func TestDeleteListsLabeledVolumes(t *testing.T) {
	m, f, _ := deleteSetup(t)
	f.Commands["docker system df -v --format json"] = "move/df-labels.json"
	f.Commands["docker volume inspect app_old"] = "move/volume-old.json"
	pl, err := m.Plan(context.Background(), Request{Action: "delete", Name: "app", Volumes: true})
	if err != nil || len(pl.Delete.Volumes) != 2 || pl.Delete.Volumes[1].Name != "app_old" ||
		!strings.Contains(strings.Join(pl.Commands, "\n"), "down --remove-orphans\ndocker volume rm app_cache\ndocker volume rm app_old\n") {
		t.Fatalf("%v %+v", err, pl)
	}
}

// The Volumes tab: a stack with no container on a volume still needs it.
func TestVolumeOfAStackThatIsDown(t *testing.T) {
	ctx := context.Background()
	const web = "docker compose -p web -f /opt/stacks/web/compose.yaml config --format json"
	const webAll = "docker compose -p web -f /opt/stacks/web/compose.yaml --profile * config --format json"
	q := ResourceRequest{Action: "volume-rm", Name: "shared_ext"}
	rig := func() (*Manager, *sys.Fake) {
		m, f, _ := deleteSetup(t)
		f.Commands["docker volume inspect shared_ext"] = "move/volume-ext.json"
		f.Commands["docker ps -a --no-trunc --format json"] = "move/ps-web-down.json"
		f.Commands["docker container inspect "+strings.Repeat("a", 64)+" "+strings.Repeat("c", 64)] = "move/inspect-web-down.json"
		// (app no longer names it)
		for _, p := range []string{"", "--profile * "} {
			f.Commands["docker compose -p app -f /opt/stacks/app/compose.yaml "+p+"config --format json"] = "move/web.json"
		}
		return m, f
	}
	m, f := rig()
	pl, err := m.PlanResource(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision, q.Confirm = pl.Revision, q.Name
	// named since the review, and only by a service whose profile is off
	f.Commands[webAll] = "move/web-profile.json"
	if _, err := m.ApplyResource(ctx, q); err == nil || !strings.Contains(err.Error(), "the stack web uses shared_ext") {
		t.Errorf("a stack that is down: %v", err)
	}
	res, err := m.ReadResources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range res.Volumes {
		if v.Name == "shared_ext" && !slices.Equal(v.Used, []Use{{Stack: "web", State: noContainer}}) {
			t.Errorf("used: %+v", v.Used)
		}
	}
	if res.Space.VolumesUnused != 0 {
		t.Errorf("unused space: %d", res.Space.VolumesUnused)
	}
	// a file that can't be read, either way
	for _, cmd := range []string{web, webAll} {
		m, f = rig()
		f.Exit = map[string]int{cmd: 1}
		if _, err := m.PlanResource(ctx, q); err == nil || !strings.Contains(err.Error(), "can't tell whether it uses shared_ext") {
			t.Errorf("unreadable %q: %v", cmd, err)
		}
	}
	// with containers, those tell what it uses: a note, not a refusal
	m, f = rig()
	f.Exit = map[string]int{"docker compose -p app -f /opt/stacks/app/compose.yaml config --format json": 1}
	if pl, err := m.PlanResource(ctx, q); err != nil || !strings.Contains(strings.Join(pl.Notes, " "), "app's compose file can't be read") {
		t.Errorf("unreadable, with containers: %v %+v", err, pl)
	}
	// stacks that can't be listed are not no stacks
	m, f = rig()
	f.Exit = map[string]int{"docker version --format json": 1}
	f.Commands["docker version --format json"] = ""
	if _, err := m.PlanResource(ctx, q); err == nil {
		t.Error("planned without the stacks")
	}
}

func TestBackupPreventsForgettingStack(t *testing.T) {
	m, _, _ := deleteSetup(t)
	q := Request{Action: "delete", Name: "app", Confirm: "app"}
	p, err := m.Plan(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = p.Revision
	if err := m.Store.SaveBackups(config.Backups{Restic: []config.ResticPlan{{Name: "nightly", Sources: []string{"/tank/docs"}, Stacks: []config.PlanStack{{Name: "app"}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Apply(t.Context(), q, "alex"); err == nil || !strings.Contains(err.Error(), "nightly") {
		t.Fatalf("delete: %v", err)
	}
	if _, err := m.Plan(t.Context(), Request{Action: "unmanage", Name: "app"}); err == nil || !strings.Contains(err.Error(), "nightly") {
		t.Fatalf("unmanage: %v", err)
	}
}

// Every container the review names goes: a renamed service's, an inactive
// profile's and a one-off's too. With one from another compose file in the
// project, those Compose can't tell apart stay, and so does what they may
// use (#473).
func TestDeleteTakesLeftoverContainers(t *testing.T) {
	m, f, _ := deleteSetup(t)
	g := &updRig{m: m, f: f}
	line := func(id, name, service, oneOff, file string) string {
		return strings.ReplaceAll(psLine(id, name, service, "running", oneOff, file), "project=dozzle", "project=app")
	}
	const file = "/opt/stacks/app/compose.yaml"
	own := []string{line("1", "app-app-1", "app", "False", file), line("2", "app-old-1", "old", "False", file), line("3", "app-app-run-1", "app", "True", file)}
	g.fixture(t, "docker ps -a --no-trunc --format json", strings.Join(own, "\n"))
	q := Request{Action: "delete", Name: "app"}
	pl, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Delete.Containers) != 3 || !strings.Contains(strings.Join(pl.Commands, "\n"), " --profile * down --remove-orphans") {
		t.Errorf("%+v %q", pl.Delete, pl.Commands)
	}
	// a one-off of the renamed service: Compose leaves it while it runs
	run := line("5", "app-old-run-1", "old", "True", file)
	g.fixture(t, "docker ps -a --no-trunc --format json", strings.Join(append(slices.Clone(own), run), "\n"))
	if _, err := m.Plan(context.Background(), q); err == nil || !strings.Contains(err.Error(), "docker stop app-old-run-1") {
		t.Errorf("a running one-off: %v", err)
	}
	g.fixture(t, "docker ps -a --no-trunc --format json", strings.Join(append(slices.Clone(own), strings.Replace(run, "running", "exited", 1)), "\n"))
	if p, err := m.Plan(context.Background(), q); err != nil || len(p.Delete.Containers) != 4 {
		t.Errorf("an ended one-off: %v", err)
	}
	g.fixture(t, "docker ps -a --no-trunc --format json", strings.Join(append(own, line("4", "app-db-1", "db", "False", "/opt/other/compose.yaml")), "\n"))
	two, err := m.Plan(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if c := strings.Join(two.Commands, "\n"); !slices.Equal(two.Delete.Containers, []string{"app-app-1"}) || strings.Contains(c, "orphans") || !strings.Contains(c, " --profile * down") {
		t.Errorf("%+v %s", two.Delete, c)
	}
	if two.Revision == pl.Revision || two.Delete.NoFolder == "" || two.Delete.NoVolumes == "" || !strings.Contains(strings.Join(two.Warnings, " "), "app-db-1") {
		t.Errorf("%+v %q", two.Delete, two.Warnings)
	}
	q.Folder = true
	if _, err := m.Plan(context.Background(), q); err == nil {
		t.Error("the folder went with a container left that may use it")
	}
}
