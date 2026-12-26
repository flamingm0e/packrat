package restic

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"packrat/internal/appdata"
	"packrat/internal/config"
)

const web, vol, media, zfsDB = "/NASPool/photos", "/var/lib/docker/volumes/web_db/_data", "/mnt/media/music", "/NASPool/gdrive-copy"

// stacked is a manager with one stack: a folder on ZFS, a volume on the
// system disk, and a media folder others use too.
func stacked(t *testing.T) (*Manager, *[]appdata.Stack) {
	m, f := setup(t)
	f.Commands[findmnt(vol)] = "mount-naspool.json"
	f.Written = map[string]string{"/proc/self/mountinfo": "1 0 1:1 / / rw - xfs /dev/vda rw\n2 1 1:2 / /NASPool rw - zfs NASPool rw\n"}
	ss := &[]appdata.Stack{{Name: "web", Database: true, Files: []string{web + "/compose.yaml"}, Services: []string{"app"}, Parts: []appdata.Part{
		{ID: web, Path: web, Kind: appdata.Compose, In: true},
		{ID: "web_db", Path: vol, Kind: appdata.Volume, In: true, Live: "it’s on the system disk"},
		{ID: media, Path: media, Kind: appdata.Folder, Why: "used by 2 stacks"}}}}
	m.AppData = func(context.Context, string, bool) ([]appdata.Stack, error) { return *ss, nil }
	return m, ss
}

func appsPlan(s config.PlanStack) Request {
	p := b2()
	p.Name, p.Sources, p.Stacks = "apps", nil, []config.PlanStack{s}
	return Request{Action: "create", ResticPlan: p}
}

func TestPlanStacks(t *testing.T) {
	m, _ := stacked(t)
	withRepos(t, m, []config.ResticRepo{b2Repo()})
	ctx := context.Background()
	pl, err := m.Plan(ctx, appsPlan(config.PlanStack{Name: "web"}))
	if err != nil {
		t.Fatal(err)
	}
	if s := pl.plan.Stacks[0]; !slices.Equal(s.Folders, []string{web, "web_db"}) || !slices.Equal(s.LeftOut, []string{media}) || s.Stop {
		t.Errorf("takes %+v", s)
	}
	if r := pl.Stacks[0]; !r.Warn || !strings.Contains(r.Note, "It keeps running. web_db can’t be in a snapshot") {
		t.Errorf("review = %+v", r)
	}
	if !strings.Contains(pl.Pkr, "create apps --stacks web --repository offsite") || pl.plan.SourceFS[vol] == "" {
		t.Errorf("pkr = %s, fs = %v", pl.Pkr, pl.plan.SourceFS)
	}
	pl, err = m.Plan(ctx, appsPlan(config.PlanStack{Name: "web", Stop: true, Folders: []string{media}, LeftOut: []string{"web_db"}}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Pkr, "--stacks web --stop web --leave-out web:web_db --take web:"+media) {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	for want, s := range map[string]config.PlanStack{"doesn't manage a stack called gone": {Name: "gone"}, "at least one folder of the stack web": {Name: "web", LeftOut: []string{web, "web_db"}}} {
		if _, err := m.Plan(ctx, appsPlan(s)); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	q := appsPlan(config.PlanStack{Name: "web"})
	q.Stacks = nil
	if _, err := m.Plan(ctx, q); !errors.Is(err, ErrInput) {
		t.Errorf("nothing to back up: %v", err)
	}
}

func TestAppsRun(t *testing.T) {
	m, ss := stacked(t)
	withRepos(t, m, []config.ResticRepo{b2Repo()})
	ctx := context.Background()
	q := appsPlan(config.PlanStack{Name: "web", Stop: true})
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	// saving anything else keeps what was recorded for the volume's folder
	if err := m.Store.SaveBackups(pl.cfg); err != nil {
		t.Fatal(err)
	}
	if p, _ := m.plan("apps"); p.SourceFS[vol] == "" || p.Sources == nil {
		t.Errorf("fs = %v, sources = %#v", p.SourceFS, p.Sources)
	}
	run, err := m.Apps(ctx, "apps", 7)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(run.Paths, []string{web, vol}) || len(run.Snaps) != 1 || len(run.Binds) != 1 || len(run.Stacks) != 1 || run.Stacks[0].Early || !slices.Equal(run.Stacks[0].Services, []string{"app"}) {
		t.Errorf("run = %+v", run)
	}
	cmd, _, err := m.AppsStep("apps", run.Paths)
	if err != nil || !strings.HasSuffix(strings.Join(cmd, " "), "--tag packrat-apps --host vault-01 --exclude-caches "+web+" "+vol) {
		t.Errorf("cmd = %q %v", cmd, err)
	}
	s := &(*ss)[0]
	was := *s
	// not running: nothing to stop
	s.Services = nil
	if run, _ = m.Apps(ctx, "apps", 7); run == nil || len(run.Stacks) != 0 {
		t.Errorf("stopped = %+v", run)
	}
	// a folder added to the compose file since is backed up too
	s.Parts = append(slices.Clone(was.Parts), appdata.Part{ID: zfsDB, Path: zfsDB, Kind: appdata.Folder, In: true})
	if run, err = m.Apps(ctx, "apps", 7); err != nil || !slices.Contains(run.Paths, zfsDB) || !strings.Contains(strings.Join(run.Log, "\n"), "backed up too") {
		t.Errorf("new = %+v %v", run, err)
	}
	// what would push good backups out fails instead
	for want, change := range map[string]func(){
		"isn't managed here any more": func() { *ss = nil },
		"can't be read":               func() { s.Problem = "no such file" },
		"is its disk mounted?":        func() { s.Gone = []string{web} },
	} {
		*ss = []appdata.Stack{was}
		s = &(*ss)[0]
		change()
		if _, err := m.Apps(ctx, "apps", 7); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "the old snapshots stay") {
			t.Errorf("%s: %v", want, err)
		}
	}
	// a plan without stacks isn't a run of this kind
	if run, err := m.Apps(ctx, "none", 7); run != nil || err == nil {
		t.Errorf("none = %v %v", run, err)
	}
}
