package manage

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/sys"
)

// jobRig runs a Manager's jobs with the real runner on the fake host. It
// keeps the host's mount table and its units.
type jobRig struct {
	r        *jobs.Runner
	st       *jobs.Store
	f        *sys.Fake
	dir      string // fixtures made as the test goes
	mounts   []string
	hold     bool   // units keep running
	failUnit string // a unit whose command starts with this fails
}

func withJobs(t *testing.T, m *Manager, f *sys.Fake) *jobRig {
	t.Helper()
	st, err := jobs.OpenStore(filepath.Join(t.TempDir(), "packrat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g := &jobRig{st: st, f: f, dir: t.TempDir()}
	f.OK = append(f.OK, "systemd-run ", "systemctl reset-failed ", "journalctl ", "umount ")
	g.write(t, "findmnt", "/ /dev/sda1 root-uuid\n")
	f.Commands["findmnt -rn -o TARGET,SOURCE,UUID"] = g.rel("findmnt")
	f.OnRun = func(cmd string) {
		w := strings.Fields(cmd)
		switch {
		case w[0] == "mount" && f.Exit[cmd] == 0:
			g.mounts = append(g.mounts, w[len(w)-1])
		case w[0] == "umount" && f.Exit[cmd] == 0:
			g.mounts = slices.DeleteFunc(g.mounts, func(d string) bool { return d == w[1] })
		case w[0] == "systemd-run":
			unit := strings.TrimPrefix(w[1], "--unit=")
			_, inner, _ := strings.Cut(cmd, " --quiet -- ")
			state := "ActiveState=active\nSubState=exited\nExecMainStatus=0\n"
			if g.hold {
				state = "ActiveState=active\nSubState=running\nExecMainStatus=0\n"
			} else if g.failUnit != "" && strings.HasPrefix(inner, g.failUnit) {
				state = "ActiveState=failed\nSubState=failed\nExecMainStatus=1\n"
			}
			g.write(t, unit, state)
			f.Commands["systemctl show "+unit+" -p ActiveState,SubState,ExecMainStatus"] = g.rel(unit)
		}
		l := "/ /dev/sda1 root-uuid\n"
		for _, d := range g.mounts {
			l += d + " /dev/x some-uuid\n"
		}
		g.write(t, "findmnt", l)
	}
	g.r = g.runner(m)
	m.Creating = st.Creating
	m.Queue = func(ctx context.Context, d jobs.DiskJob, user string) (int64, error) {
		j, err := g.r.SubmitDiskJob(ctx, d, user)
		if err != nil {
			return 0, err
		}
		return j.ID, nil
	}
	return g
}

// runner is packratd's job runner; a second one is packratd after a restart.
func (g *jobRig) runner(m *Manager) *jobs.Runner {
	return &jobs.Runner{Host: g.f, Store: g.st, Config: m.Store, Inventory: m.Inventory, Managing: func() bool { return true }, Now: m.Now}
}

func (g *jobRig) write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(g.dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (g *jobRig) rel(name string) string {
	wd, _ := filepath.Abs(g.f.Dir)
	p, _ := filepath.Rel(wd, filepath.Join(g.dir, name))
	return p
}

func (g *jobRig) tick(t *testing.T) {
	t.Helper()
	if err := g.r.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (g *jobRig) get(t *testing.T, id int64) *jobs.Job {
	t.Helper()
	j, err := g.r.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func (g *jobRig) finish(t *testing.T, id int64) *jobs.Job {
	t.Helper()
	for range 40 {
		g.tick(t)
		if j := g.get(t, id); !j.Active() {
			return j
		}
	}
	t.Fatalf("job %d doesn't end: %+v", id, g.get(t, id))
	return nil
}

func (g *jobRig) ran(prefix string) int {
	n := 0
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// formats counts the units that make a filesystem (a plan also runs mkfs,
// to see that it's installed).
func (g *jobRig) formats() int {
	n := 0
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, "systemd-run ") && strings.Contains(c, " --quiet -- mkfs.ext4 ") {
			n++
		}
	}
	return n
}

func startSnapRAID(t *testing.T, m *Manager) int64 {
	t.Helper()
	ctx := context.Background()
	o := Options{Action: "create", Engine: "snapraid", Pool: "media2", Disks: []string{"sdb", "sdc", "sdd"}, Parity: 1}
	pl, err := m.Plan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	o.Revision = pl.Revision
	res, err := m.Apply(ctx, o, "admin")
	if err != nil || !res.OK || res.Plan.JobID == 0 {
		t.Fatalf("apply: %v %+v", err, res)
	}
	return res.Plan.JobID
}

// While a pool's disks are formatted, it's not on the system yet, but its
// disks are taken, no second pool can be started, and packratd may restart.
func TestCreateJobHoldsDisksThroughRestart(t *testing.T) {
	m, f := builderSetup(t)
	g := withJobs(t, m, f)
	// the inventory as packratd serves it: the pool being made on top
	base, _ := m.Inventory(context.Background())
	m.Inventory = func(context.Context) (*inventory.Inventory, error) { return m.SettingUp().Mark(base), nil }
	g.hold = true
	id := startSnapRAID(t, m)
	g.tick(t)
	j := g.get(t, id)
	if j.State != jobs.Running || !strings.Contains(j.ProgressText, "1 of 3") || j.Progress != 0 {
		t.Errorf("job = %s %q %v", j.State, j.ProgressText, j.Progress)
	}

	b, err := m.BuilderDisks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b.Creating == nil || b.Creating.Pool != "media2" || b.Creating.JobID != id {
		t.Errorf("creating = %+v", b.Creating)
	}
	for _, d := range b.Disks {
		mine := slices.Contains([]string{"sdb", "sdc", "sdd"}, d.Name)
		if mine != (d.Reason == "being set up for media2") {
			t.Errorf("%s: %s %q", d.Name, d.State, d.Reason)
		}
	}
	if base.Disks[1].Usage != nil {
		t.Error("the shared inventory was changed")
	}
	for _, o := range []Options{
		{Action: "create", Engine: "zfs", Pool: "other", Layout: "mirror", Disks: []string{"sdd", "sde"}},
		{Action: "destroy", Pool: "media2"},
	} {
		if _, err := m.Plan(context.Background(), o); err == nil || !strings.Contains(err.Error(), "media2 is being created (job") {
			t.Errorf("%s while creating: %v", o.Action, err)
		}
	}

	// packratd restarts: the unit goes on, and is followed, not run again
	g.r = g.runner(m)
	g.tick(t)
	if n := g.formats(); n != 1 {
		t.Errorf("%d formats started, want the one that runs", n)
	}
	g.hold = false
	g.write(t, j.Unit, "ActiveState=active\nSubState=exited\nExecMainStatus=0\n")
	if j := g.finish(t, id); j.State != jobs.Done {
		t.Fatalf("job: %s %s", j.State, j.Result)
	}
	if n := g.formats(); n != 3 {
		t.Errorf("%d formats, want 3", n)
	}
	if m.SettingUp() != nil {
		t.Error("still being set up")
	}
	ps, _ := m.Store.Pools()
	if len(ps) != 1 || ps[0].By != "admin" || ps[0].Since.IsZero() {
		t.Errorf("record = %+v", ps)
	}
}

// A create can be canceled while it formats: nothing but the disks was
// touched, and they're free again.
func TestCreateJobCancel(t *testing.T) {
	m, f := builderSetup(t)
	g := withJobs(t, m, f)
	f.OK = append(f.OK, "systemctl stop ")
	g.hold = true
	id := startSnapRAID(t, m)
	g.tick(t)
	j, err := g.r.Cancel(context.Background(), id, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if j.State != jobs.Canceled || !strings.Contains(j.Result, "nothing else was changed") {
		t.Errorf("%s: %s", j.State, j.Result)
	}
	if f.Written["/etc/fstab"] != "" || f.Written["/etc/snapraid.conf"] != "" || m.SettingUp() != nil || g.ran("systemctl stop") != 1 {
		t.Errorf("after the cancel: %v %+v", f.Written, m.SettingUp())
	}
}

// A disk that can't be formatted stops the job; a reboot halfway too.
func TestCreateJobFormatFails(t *testing.T) {
	for _, state := range []string{"ActiveState=failed\nSubState=failed\nExecMainStatus=1\n", "ActiveState=inactive\nSubState=dead\nExecMainStatus=0\n"} {
		m, f := builderSetup(t)
		g := withJobs(t, m, f)
		g.hold = true
		id := startSnapRAID(t, m)
		g.tick(t)
		g.write(t, g.get(t, id).Unit, state)
		j := g.finish(t, id)
		if j.State != jobs.Failed || !strings.Contains(j.Result, "nothing else was changed") || g.formats() != 1 {
			t.Errorf("%s: %s", j.State, j.Result)
		}
		if strings.Contains(state, "dead") && !strings.Contains(j.Result, "did the NAS restart?") {
			t.Errorf("result = %s", j.Result)
		}
		if ps, _ := m.Store.Pools(); len(ps) != 0 || f.Written["/etc/fstab"] != "" {
			t.Errorf("left behind: %+v %v", ps, f.Written)
		}
	}
}

// What someone else changes in /etc/fstab while the disks are formatted
// stays, both when the pool is made and when it's taken back.
func TestCreateJobKeepsOtherFstabChanges(t *testing.T) {
	for _, fail := range []bool{false, true} {
		m, f := builderSetup(t)
		g := withJobs(t, m, f)
		g.hold = true
		id := startSnapRAID(t, m)
		g.tick(t)
		cur, _ := f.ReadFile("/etc/fstab")
		mine := string(cur) + "/dev/sdz1 /srv/other ext4 defaults 0 0\n"
		if err := f.WriteFile("/etc/fstab", []byte(mine)); err != nil {
			t.Fatal(err)
		}
		if fail {
			f.Commands["systemctl start mnt-snap.mount"], f.Exit = "", map[string]int{"systemctl start mnt-snap.mount": 1}
		}
		g.hold = false
		g.write(t, g.get(t, id).Unit, "ActiveState=active\nSubState=exited\nExecMainStatus=0\n")
		g.finish(t, id)
		got := f.Written["/etc/fstab"]
		if !strings.HasPrefix(got, mine) || strings.Contains(got, "/mnt/snap mergerfs") == fail || (fail && got != mine) {
			t.Errorf("fail %v, fstab:\n%s", fail, got)
		}
		if fail && len(g.mounts) != 0 {
			t.Errorf("still mounted: %v", g.mounts)
		}
	}
}

func TestSetupMarkNil(t *testing.T) {
	inv := &inventory.Inventory{Disks: []disks.Disk{{Name: "sdb"}}, CollectedAt: time.Unix(1, 0)}
	var s *inventory.Setup
	if s.Mark(inv) != inv {
		t.Error("no pool being made: the inventory should be the cached one")
	}
}

// The empty mount points a destroyed or failed pool leaves don't stop a new
// one of the same name; anything in them does.
func TestCreateSnapRAIDOldMountPoints(t *testing.T) {
	const base = "/mnt/disks/media2"
	for _, c := range []struct {
		name string
		more map[string][]string
		ok   bool
	}{
		{"empty folders", nil, true},
		{"a file in one", map[string][]string{base + "/d1/*": {base + "/d1/film.mkv"}}, false},
		{"a hidden file in one", map[string][]string{base + "/d1/.[!.]*": {base + "/d1/.x"}}, false},
		{"a file, not a folder", map[string][]string{base + "/d1/.": nil}, false},
		{"another folder", map[string][]string{base + "/*": {base + "/photos"}, base + "/photos/.": {base + "/photos/."}}, false},
	} {
		m, f := builderSetup(t)
		f.Globs = map[string][]string{base + "/*": {base + "/d1", base + "/parity1"}, base + "/d1/.": {base + "/d1/."}, base + "/parity1/.": {base + "/parity1/."}}
		for k, v := range c.more {
			f.Globs[k] = v
		}
		_, err := m.Plan(context.Background(), Options{Action: "create", Engine: "snapraid", Pool: "media2", Disks: []string{"sdb", "sdc", "sdd"}, Parity: 1})
		if (err == nil) != c.ok || (!c.ok && !strings.Contains(err.Error(), "already has files in it")) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
