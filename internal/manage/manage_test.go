package manage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

func setup(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata",
		Files: map[string]string{
			"/var/spool/cron/root":                             "crontab",
			"/usr/lib/systemd/system/zfs-scrub@.service":       "zfs-scrub@.service",
			"/usr/lib/systemd/system/zfs-scrub-monthly@.timer": "zfs-scrub-monthly@.timer",
			"/etc/fstab":      "empty",
			"/etc/mdadm.conf": "empty",
		},
		Globs: map[string][]string{
			"/etc/systemd/system/*.wants/*.timer": {"/etc/systemd/system/timers.target.wants/zfs-scrub-monthly@tank.timer"},
		},
		Commands: map[string]string{},
	}
	inv := &inventory.Inventory{CollectedAt: time.Unix(1e9, 0),
		Disks: []disks.Disk{
			{Name: "sdx", ByID: "/dev/disk/by-id/wwn-0x1", Partitions: []disks.Partition{{Name: "sdx1", ByID: "/dev/disk/by-id/wwn-0x1-part1"}}},
			{Name: "sdy", ByID: "/dev/disk/by-id/wwn-0x2", Partitions: []disks.Partition{{Name: "sdy1", ByID: "/dev/disk/by-id/wwn-0x2-part1"}}},
		},
		Pools: []inventory.Pool{
			{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true, State: "ONLINE"},
			{ID: "zfs-old", Name: "old", Engine: "zfs", Imported: false, State: "ONLINE", Status: "The pool was last accessed by another system."},
			{ID: "mdadm-md_2ffast", Name: "md/fast", Engine: "mdadm", Imported: false, UUID: "9c1e4f2a:7b30d1c8:52e6a0f1:3d8b9e47",
				Members: []inventory.Member{{Device: "/dev/sdx1"}, {Device: "/dev/sdy1"}}},
		}}
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()},
		Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Platform:  platform.Info{Family: platform.FamilyEL},
		Now:       func() time.Time { return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC) }}
	return m, f
}

func no() *bool { b := false; return &b }

func TestScanFindsSchedules(t *testing.T) {
	m, _ := setup(t)
	sc, err := m.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range sc.Candidates {
		got[c.Pool.Name] = c.Action
		if c.Pool.Name == "tank" {
			var what []string
			for _, e := range c.Schedules {
				what = append(what, e.Kind+":"+e.What())
			}
			want := "cron:scrub · every ZFS pool|cron:scrub|cron:trim|timer:scrub"
			if strings.Join(what, "|") != want {
				t.Errorf("tank schedules = %v\nwant %s", what, want)
			}
		}
	}
	if got["tank"] != "adopt" || got["old"] != "import" || got["md/fast"] != "import" {
		t.Errorf("actions = %v", got)
	}
}

func TestAdoptWaitsForOldSchedules(t *testing.T) {
	m, f := setup(t)
	pl, err := m.Plan(context.Background(), Options{Action: "adopt", Pool: "tank"})
	if err != nil {
		t.Fatal(err)
	}
	if pl.Record.Maintenance != "waiting" || pl.RunsCommands || len(pl.Ops) != 1 {
		t.Errorf("plan = %+v", pl)
	}
	if !strings.HasPrefix(pl.Text, "# no commands on the pool") {
		t.Errorf("text = %q", pl.Text)
	}
	for _, c := range f.Calls {
		if !strings.HasPrefix(c, "modtime ") {
			t.Errorf("planning ran %q", c)
		}
	}
}

func TestAdoptDisableAndUnmanage(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	orig, _ := f.ReadFile("/var/spool/cron/root")
	o := Options{Action: "adopt", Pool: "tank", DisableOld: true}
	pl, err := m.Plan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if pl.Record.Maintenance != "packrat" || pl.Pkr != "pkr pool adopt tank --disable-old-schedule" {
		t.Errorf("record %+v pkr %q", pl.Record, pl.Pkr)
	}
	f.Commands["systemctl disable --now zfs-scrub-monthly@tank.timer"] = ""
	res, err := applyReviewed(t, m, ctx, o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	cron := f.Written["/var/spool/cron/root"]
	for _, want := range []string{
		"#packrat-disabled(zfs-tank) 0 2 1 * * /usr/sbin/zpool scrub tank",
		"#packrat-disabled(zfs-tank) 0 3 * * 0 /usr/sbin/zpool trim tank",
		"#packrat-disabled(zfs-tank) 24 0 8-14",
		"\n0 4 * * * /usr/sbin/zpool scrub other", // other pools untouched
	} {
		if !strings.Contains(cron, want) {
			t.Errorf("crontab missing %q:\n%s", want, cron)
		}
	}
	if f.Written["/etc/packrat/backup/var_spool_cron_root.20261204-120000"] != string(orig) {
		t.Error("no backup of the crontab")
	}
	ps, _ := m.Store.Pools()
	if len(ps) != 1 || ps[0].By != "admin" || len(ps[0].Disabled) != 4 {
		t.Fatalf("pools.toml = %+v", ps)
	}
	if _, err := m.Plan(ctx, o); err == nil {
		t.Error("adopting twice should fail")
	}

	un, err := m.Plan(ctx, Options{Action: "unmanage", Pool: "tank"})
	if err != nil || !strings.Contains(un.Text, "  + 0 2 1 * * /usr/sbin/zpool scrub tank") || !strings.Contains(un.Text, "  - #packrat-disabled(zfs-tank) 0 2 1 * *") {
		t.Errorf("unmanage plan: %v\n%s", err, un.Text)
	}
	f.Commands["systemctl enable --now zfs-scrub-monthly@tank.timer"] = ""
	res, err = applyReviewed(t, m, ctx, Options{Action: "unmanage", Pool: "tank"}, "admin")
	if err != nil || !res.OK {
		t.Fatalf("unmanage: %v %+v", err, res)
	}
	if f.Written["/var/spool/cron/root"] != string(orig) {
		t.Errorf("crontab not restored:\n%s", f.Written["/var/spool/cron/root"])
	}
	if ps, _ := m.Store.Pools(); len(ps) != 0 {
		t.Errorf("still managed: %+v", ps)
	}
}

func TestImportZFS(t *testing.T) {
	m, f := setup(t)
	o := Options{Action: "import", Pool: "old", As: "archive", ReadOnly: true, Force: true, Maintenance: no()}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	want := "zpool import -d /dev/disk/by-id -f -o readonly=on old archive"
	if !strings.HasPrefix(pl.Text, want) || pl.Record.ID != "zfs-archive" || len(pl.Warnings) != 1 {
		t.Errorf("text %q record %s warnings %v", pl.Text, pl.Record.ID, pl.Warnings)
	}
	if pl.Pkr != "pkr pool import old --as archive --read-only --force --no-maintenance" {
		t.Errorf("pkr = %q", pl.Pkr)
	}
	if _, err := m.Plan(context.Background(), Options{Action: "import", Pool: "old", ReadOnly: true, Upgrade: true}); err == nil {
		t.Error("read-only + upgrade should be refused")
	}
	f.Commands[want] = ""
	if res, err := applyReviewed(t, m, context.Background(), o, "admin"); err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
}

// A member with no by-id name stops the plan: Packrat never names a disk
// as /dev/sdX, whose name can move to another disk (#158).
func TestImportMDNeedsByID(t *testing.T) {
	m, _ := setup(t)
	inv, _ := m.Inventory(context.Background())
	inv.Disks[1].Partitions[0].ByID = ""
	inv.Disks[1].ByID = ""
	_, err := m.Plan(context.Background(), Options{Action: "import", Pool: "md/fast"})
	if err == nil || !strings.Contains(err.Error(), "sdy1") || !strings.Contains(err.Error(), "by-id") {
		t.Errorf("plan: %v, want a refusal naming sdy1", err)
	}
}

func TestImportMD(t *testing.T) {
	m, f := setup(t)
	o := Options{Action: "import", Pool: "md/fast", Mount: "/srv/fast", Fsck: true, Persist: true}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	want := `mdadm --assemble /dev/md/fast --uuid=9c1e4f2a:7b30d1c8:52e6a0f1:3d8b9e47 /dev/disk/by-id/wwn-0x1-part1 /dev/disk/by-id/wwn-0x2-part1
fsck -n /dev/md/fast
mkdir -p /srv/fast
mount /dev/md/fast /srv/fast
~ /etc/mdadm.conf
  + ARRAY /dev/md/fast UUID=9c1e4f2a:7b30d1c8:52e6a0f1:3d8b9e47
~ /etc/fstab
  + /dev/md/fast /srv/fast auto defaults,nofail 0 0
systemctl daemon-reload
dracut -f`
	if !strings.HasPrefix(pl.Text, want) {
		t.Errorf("text:\n%s\nwant prefix:\n%s", pl.Text, want)
	}
	for _, op := range pl.Ops {
		if op.Kind == "run" {
			f.Commands[strings.Join(op.Cmd, " ")] = ""
		}
	}
	res, err := applyReviewed(t, m, context.Background(), o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	if f.Written["/etc/fstab"] != "/dev/md/fast /srv/fast auto defaults,nofail 0 0\n" {
		t.Errorf("fstab = %q", f.Written["/etc/fstab"])
	}
	if _, err := m.Plan(context.Background(), Options{Action: "import", Pool: "md/fast", Mount: "/etc"}); err == nil {
		t.Error("mount on /etc should be refused")
	}
}

func TestApplyRefusedInReadOnly(t *testing.T) {
	m, f := setup(t)
	f.ReadOnly = true
	o := Options{Action: "import", Pool: "old", Force: true}
	f.Commands["zpool import -d /dev/disk/by-id -f old"] = ""
	res, err := applyReviewed(t, m, context.Background(), o, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Log[0].Error, "not allowed") {
		t.Errorf("read-only apply = %+v", res)
	}
	if ps, _ := m.Store.Pools(); len(ps) != 0 {
		t.Error("recorded a pool despite the failure")
	}
}

// A cron-run script (run-parts) is never edited: adopting waits for it.
func TestAdoptWaitsForScripts(t *testing.T) {
	m, f := setup(t)
	f.Globs["/etc/cron.daily/*"] = []string{"/etc/cron.daily/zfs-scrub"}
	f.Files["/etc/cron.daily/zfs-scrub"] = "periodic-scrub"
	pl, err := m.Plan(context.Background(), Options{Action: "adopt", Pool: "tank", DisableOld: true})
	if err != nil {
		t.Fatal(err)
	}
	if pl.Record.Maintenance != "waiting" || !strings.Contains(strings.Join(pl.Warnings, " "), "/etc/cron.daily/zfs-scrub") {
		t.Errorf("maintenance = %s, warnings = %v", pl.Record.Maintenance, pl.Warnings)
	}
	for _, op := range pl.Ops {
		if op.Path == "/etc/cron.daily/zfs-scrub" {
			t.Error("Packrat must not edit the script")
		}
	}
}

// Issue #6: a read-only mdadm import mounts without journal replay.
func TestMDReadOnlyNoReplay(t *testing.T) {
	m, _ := setup(t)
	pl, err := m.Plan(context.Background(), Options{Action: "import", Pool: "md/fast", Mount: "/srv/fast", ReadOnly: true, Persist: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Text, "mount -o ro,norecovery /dev/md/fast /srv/fast") || !strings.Contains(pl.Text, "defaults,nofail,ro,norecovery") {
		t.Errorf("plan:\n%s", pl.Text)
	}
}

// applyReviewed plans, then applies that plan by its revision, like the
// UI and pkr do.
func applyReviewed(t *testing.T, m *Manager, ctx context.Context, o Options, user string) (*Result, error) {
	t.Helper()
	if pl, err := m.Plan(ctx, o); err == nil {
		o.Revision = pl.Revision
	}
	return m.Apply(ctx, o, user)
}

// Issue #27: Apply runs only the plan that was reviewed.
func TestApplyRefusesAChangedPlan(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	o := Options{Action: "adopt", Pool: "tank", DisableOld: true}
	pl, err := m.Plan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := m.Plan(ctx, o); again.Revision != pl.Revision {
		t.Fatal("the same plan twice must have the same revision")
	}
	if _, err := m.Apply(ctx, o, "admin"); err == nil || !strings.Contains(err.Error(), "revision") {
		t.Errorf("apply without a revision: %v", err)
	}
	// The old schedule changes between preview and apply.
	f.Files["/var/spool/cron/root"] = "empty"
	o.Revision = pl.Revision
	if _, err := m.Apply(ctx, o, "admin"); !errors.Is(err, ErrStale) {
		t.Errorf("changed cron file: %v", err)
	}
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "write ") || strings.HasPrefix(c, "systemctl") {
			t.Errorf("a stale plan ran %q", c)
		}
	}
}

// #26: a timer that scrubs every ZFS pool, turned off when tank was
// adopted, must stay off while Packrat still maintains another ZFS pool.
func TestSharedTimerStaysOffForTheOtherPool(t *testing.T) {
	ctx := context.Background()
	const shared = "zfs-scrub-all.timer"
	prep := func(t *testing.T) (*Manager, *sys.Fake) {
		m, f := setup(t)
		inv, _ := m.Inventory(ctx)
		inv.Pools = append(inv.Pools, inventory.Pool{ID: "zfs-pool2", Name: "pool2", Engine: "zfs", Imported: true, State: "ONLINE"})
		f.Files["/usr/lib/systemd/system/zfs-scrub-all.service"] = "zfs-scrub-all.service"
		f.ModTimes = map[string]time.Time{"/usr/lib/zfs-linux/scrub": time.Unix(1e9, 0)}
		f.Globs["/etc/systemd/system/*.wants/*.timer"] = append(f.Globs["/etc/systemd/system/*.wants/*.timer"], "/etc/systemd/system/timers.target.wants/"+shared)
		f.Commands["systemctl disable --now zfs-scrub-monthly@tank.timer"] = ""
		f.Commands["systemctl disable --now "+shared] = ""
		f.Commands["systemctl enable --now zfs-scrub-monthly@tank.timer"] = ""
		f.Commands["systemctl enable --now "+shared] = ""
		if res, err := applyReviewed(t, m, ctx, Options{Action: "adopt", Pool: "tank", DisableOld: true}, "admin"); err != nil || !res.OK {
			t.Fatalf("adopt tank: %v %+v", err, res)
		}
		f.Globs["/etc/systemd/system/*.wants/*.timer"] = nil // both timers are off now
		return m, f
	}
	enables := func(pl *Plan) bool {
		for _, op := range pl.Ops {
			if strings.Join(op.Cmd, " ") == "systemctl enable --now "+shared {
				return true
			}
		}
		return false
	}
	record := func(m *Manager, id string) *config.ManagedPool {
		ps, _ := m.Store.Pools()
		for i := range ps {
			if ps[i].ID == id {
				return &ps[i]
			}
		}
		return nil
	}
	lists := func(r *config.ManagedPool) bool {
		return r != nil && slices.ContainsFunc(r.Disabled, func(d config.DisabledSchedule) bool { return d.File == shared })
	}

	t.Run("adopting pool2 takes the shared timer over", func(t *testing.T) {
		m, _ := prep(t)
		if !lists(record(m, "zfs-tank")) {
			t.Fatalf("tank's record lacks %s: %+v", shared, record(m, "zfs-tank"))
		}
		pl, err := m.Plan(ctx, Options{Action: "adopt", Pool: "pool2", DisableOld: true})
		if err != nil || !lists(&pl.Record) {
			t.Fatalf("pool2 plan: %v %+v", err, pl.Record.Disabled)
		}
		if res, err := applyReviewed(t, m, ctx, Options{Action: "adopt", Pool: "pool2", DisableOld: true}, "admin"); err != nil || !res.OK {
			t.Fatalf("adopt pool2: %v %+v", err, res)
		}
		un, err := m.Plan(ctx, Options{Action: "unmanage", Pool: "tank"})
		if err != nil || enables(un) || !strings.Contains(un.Text, "systemctl enable --now zfs-scrub-monthly@tank.timer") {
			t.Fatalf("unmanage tank must keep %s off and restore tank's own timer: %v\n%s", shared, err, un.Text)
		}
		if res, err := applyReviewed(t, m, ctx, Options{Action: "unmanage", Pool: "tank"}, "admin"); err != nil || !res.OK {
			t.Fatalf("unmanage tank: %v %+v", err, res)
		}
		un, _ = m.Plan(ctx, Options{Action: "unmanage", Pool: "pool2"})
		if !enables(un) {
			t.Errorf("the last pool let go must turn %s back on:\n%s", shared, un.Text)
		}
	})
	t.Run("record from before the fix: handed over on unmanage", func(t *testing.T) {
		m, _ := prep(t)
		old := config.ManagedPool{ID: "zfs-pool2", Name: "pool2", Engine: "zfs", How: "adopted", Maintenance: "packrat", By: "someone"}
		if err := m.Store.SavePool(old); err != nil {
			t.Fatal(err)
		}
		un, err := m.Plan(ctx, Options{Action: "unmanage", Pool: "tank"})
		if err != nil || enables(un) {
			t.Fatalf("unmanage tank: %v\n%s", err, un.Text)
		}
		if res, err := applyReviewed(t, m, ctx, Options{Action: "unmanage", Pool: "tank"}, "admin"); err != nil || !res.OK {
			t.Fatalf("unmanage tank: %v %+v", err, res)
		}
		r := record(m, "zfs-pool2")
		if !lists(r) || r.By != "someone" {
			t.Fatalf("pool2 record = %+v", r)
		}
		if un, _ := m.Plan(ctx, Options{Action: "unmanage", Pool: "pool2"}); !enables(un) {
			t.Errorf("letting pool2 go must turn %s back on:\n%s", shared, un.Text)
		}
	})
}

// #17: a failure partway through undoes what can be undone and says
// where that leaves the system.
func TestFailedApplyRollsBack(t *testing.T) {
	ctx := context.Background()
	t.Run("adopt: cron edit fails after the timer was turned off", func(t *testing.T) {
		m, f := setup(t)
		orig, _ := f.ReadFile("/var/spool/cron/root")
		f.Commands["systemctl disable --now zfs-scrub-monthly@tank.timer"] = ""
		f.Commands["systemctl enable --now zfs-scrub-monthly@tank.timer"] = ""
		f.WriteErr = map[string]error{"/var/spool/cron/root": errors.New("disk full")}
		res, err := applyReviewed(t, m, ctx, Options{Action: "adopt", Pool: "tank", DisableOld: true}, "admin")
		if err != nil || res.OK {
			t.Fatalf("apply: %v %+v", err, res)
		}
		if len(res.Undone) != 1 || res.Undone[0].Op != "systemctl enable --now zfs-scrub-monthly@tank.timer" || res.Undone[0].Error != "" {
			t.Errorf("undone = %+v", res.Undone)
		}
		if !strings.Contains(res.Summary, "nothing is left changed") {
			t.Errorf("summary = %q", res.Summary)
		}
		if ps, _ := m.Store.Pools(); len(ps) != 0 {
			t.Errorf("recorded anyway: %+v", ps)
		}
		if cur, _ := f.ReadFile("/var/spool/cron/root"); string(cur) != string(orig) {
			t.Error("crontab changed")
		}
		// Retry works once the cause is gone.
		f.WriteErr = nil
		if res, err := applyReviewed(t, m, ctx, Options{Action: "adopt", Pool: "tank", DisableOld: true}, "admin"); err != nil || !res.OK {
			t.Fatalf("retry: %v %+v", err, res)
		}
	})
	t.Run("mdadm import: fails after the array came up", func(t *testing.T) {
		m, f := setup(t)
		o := Options{Action: "import", Pool: "md/fast", Mount: "/srv/fast", Persist: true}
		pl, err := m.Plan(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		for _, op := range pl.Ops {
			if op.Kind == "run" {
				f.Commands[strings.Join(op.Cmd, " ")] = ""
			}
		}
		f.Exit = map[string]int{"dracut -f": 1}
		res, err := applyReviewed(t, m, ctx, o, "admin")
		if err != nil || res.OK {
			t.Fatalf("apply: %v %+v", err, res)
		}
		if !strings.Contains(res.Summary, "md/fast is running on this system") || !strings.Contains(res.Summary, "pkr pool adopt md/fast") ||
			!strings.Contains(res.Summary, "/etc/fstab") {
			t.Errorf("summary = %q", res.Summary)
		}
		for _, u := range res.Undone {
			if strings.Contains(u.Op, "fstab") || strings.Contains(u.Op, "mdadm.conf") {
				t.Errorf("storage file undone: %+v", u)
			}
		}
		if !strings.Contains(f.Written["/etc/fstab"], "/dev/md/fast /srv/fast") {
			t.Error("fstab line should be kept with the running array")
		}
		if ps, _ := m.Store.Pools(); len(ps) != 0 {
			t.Errorf("recorded: %+v", ps)
		}
	})
}

// A plan that backs up a crontab names the backup by the time; a plan
// reviewed a while ago must still apply (the revision leaves it out).
func TestRevisionIgnoresTheBackupTime(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	o := Options{Action: "adopt", Pool: "tank", DisableOld: true}
	pl, err := m.Plan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	m.Now = func() time.Time { return time.Date(2026, 12, 4, 12, 1, 30, 0, time.UTC) }
	f.Commands["systemctl disable --now zfs-scrub-monthly@tank.timer"] = ""
	o.Revision = pl.Revision
	res, err := m.Apply(ctx, o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("a plan reviewed 90 s ago must still apply: %v %+v", err, res)
	}
}

// Two exported pools with one name can each be imported by their numeric
// id; only a pool that is really running takes the name (#96).
func TestImportSameNameExported(t *testing.T) {
	m, _ := setup(t)
	ctx := context.Background()
	inv, _ := m.Inventory(ctx)
	inv.Pools = append(inv.Pools,
		inventory.Pool{ID: "zfs-vault-111", Name: "vault", Engine: "zfs", UUID: "111", State: "ONLINE"},
		inventory.Pool{ID: "zfs-vault-222", Name: "vault", Engine: "zfs", UUID: "222", State: "ONLINE"},
		inventory.Pool{ID: "zfs-tank-333", Name: "tank", Engine: "zfs", UUID: "333", State: "ONLINE"})
	pl, err := m.Plan(ctx, Options{Action: "import", Pool: "zfs-vault-222"})
	if err != nil || !strings.HasPrefix(pl.Text, "zpool import -d /dev/disk/by-id 222") {
		t.Fatalf("import of one of two exported vaults: %v %v", err, pl)
	}
	if _, err := m.Plan(ctx, Options{Action: "import", Pool: "zfs-tank-333"}); !errors.Is(err, ErrInput) {
		t.Errorf("an exported tank next to the running tank needs another name: %v", err)
	}
	if pl, err := m.Plan(ctx, Options{Action: "import", Pool: "zfs-tank-333", As: "tank2"}); err != nil || !strings.HasPrefix(pl.Text, "zpool import -d /dev/disk/by-id 333 tank2") {
		t.Errorf("import as tank2: %v", err)
	}
}

// A managed array that didn't come up at boot (not assembled) is
// brought back with Import: the record keeps its name, settings and the
// old schedules it turned off, and only the mount is updated (before,
// the only way back was Stop managing, which dropped the settings). A
// managed pool that's running is still refused.
func TestImportBringsBackAManagedPool(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	since := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	was := config.ManagedPool{ID: "mdadm-fast", Name: "fast", Engine: "mdadm", How: "created", Since: since, By: "robin",
		Alerts: false, Maintenance: "packrat", UUID: "9c1e4f2a:7b30d1c8:52e6a0f1:3d8b9e47", Mount: "/mnt/mdadm",
		Disabled: []config.DisabledSchedule{{Kind: "timer", File: "mdcheck_start.timer"}}}
	if err := m.Store.SavePool(was); err != nil {
		t.Fatal(err)
	}
	o := Options{Action: "import", Pool: "md/fast", Mount: "/srv/fast", Persist: true}
	pl, err := m.Plan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(pl.Notes, " "), "Packrat already manages fast") || !strings.Contains(pl.Text, "mdadm --assemble /dev/md/fast") {
		t.Errorf("plan: %+v\n%s", pl.Notes, pl.Text)
	}
	for _, op := range pl.Ops {
		if op.Kind == "run" {
			f.Commands[strings.Join(op.Cmd, " ")] = ""
		}
	}
	if res, err := applyReviewed(t, m, ctx, o, "admin"); err != nil || !res.OK {
		t.Fatalf("apply: %+v %v", res, err)
	}
	ps, _ := m.Store.Pools()
	if len(ps) != 1 {
		t.Fatalf("records = %+v", ps)
	}
	r := ps[0]
	if r.ID != "mdadm-fast" || r.Name != "fast" || r.How != "created" || !r.Since.Equal(since) || r.Alerts || r.Maintenance != "packrat" || len(r.Disabled) != 1 || r.Mount != "/srv/fast" {
		t.Errorf("record = %+v", r)
	}
	// a managed pool that runs: still refused
	m.Store.SavePool(config.ManagedPool{ID: "zfs-tank", Name: "tank", Engine: "zfs", How: "adopted", Since: since}) //nolint:errcheck
	if _, err := m.Plan(ctx, Options{Action: "import", Pool: "tank"}); err == nil || !strings.Contains(err.Error(), "already managed") {
		t.Errorf("a running managed pool: %v", err)
	}
}

// Phase 12, on Rocky: an mdadm pool created as "fast" is listed by its
// device (md127), so pkr pool show fast said "no pool". FindPool finds
// it through its record (the same UUID); an unmanaged name doesn't.
func TestFindPoolByGivenName(t *testing.T) {
	m, _ := setup(t)
	inv, _ := m.Inventory(context.Background())
	uuid := "bc6f62d2:198ec9d6:ed919fbd:fc240b48"
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "mdadm-md127", Name: "md127", Engine: "mdadm", Imported: true, UUID: uuid})
	if err := m.Store.SavePool(config.ManagedPool{ID: "mdadm-fast", Name: "fast", Engine: "mdadm", How: "created", UUID: uuid}); err != nil {
		t.Fatal(err)
	}
	if p, ok := m.FindPool(inv, "fast"); !ok || p.ID != "mdadm-md127" {
		t.Errorf("fast: %+v %v", p, ok)
	}
	if _, ok := m.FindPool(inv, "nope"); ok {
		t.Error("an unknown name was found")
	}
	// and it can be unmanaged by the name it's listed by
	if pl, err := m.Plan(context.Background(), Options{Action: "unmanage", Pool: "md127"}); err != nil || pl.Name != "fast" {
		t.Errorf("unmanage md127: %v", err)
	}
}

// One line for two pools (#442): turned off once, the plan says what else it
// stops, the other pool takes it over, and it comes back only when neither
// pool needs it off.
func TestScheduleNamingTwoPools(t *testing.T) {
	ctx := context.Background()
	const line, timerUnit = "0 3 * * 0 zpool scrub tank archive", "both.timer"
	for _, kind := range []string{"cron", "timer"} {
		for _, order := range []string{"archive adopted after", "archive waiting before"} {
			t.Run(kind+", "+order, func(t *testing.T) {
				m, f := setup(t)
				inv, _ := m.Inventory(ctx)
				inv.Pools = append(inv.Pools, inventory.Pool{ID: "zfs-archive", Name: "archive", Engine: "zfs", Imported: true, State: "ONLINE"})
				const wants = "/etc/systemd/system/*.wants/*.timer"
				f.Globs[wants] = nil
				if kind == "cron" {
					f.Files["/var/spool/cron/root"] = "crontab-two"
				} else {
					f.Files["/var/spool/cron/root"] = "empty"
					f.Files["/etc/systemd/system/both.service"] = "both.service"
					f.Globs[wants] = []string{"/etc/systemd/system/timers.target.wants/" + timerUnit}
				}
				f.Commands["systemctl disable --now "+timerUnit], f.Commands["systemctl enable --now "+timerUnit] = "", ""
				do := func(o Options) *Plan {
					t.Helper()
					pl, err := m.Plan(ctx, o)
					if err != nil {
						t.Fatal(err)
					}
					if res, err := applyReviewed(t, m, ctx, o, "admin"); err != nil || !res.OK {
						t.Fatalf("%+v: %v %+v", o, err, res)
					}
					return pl
				}
				off := func() bool {
					if kind == "timer" {
						return len(f.Globs[wants]) == 0
					}
					b, _ := f.ReadFile("/var/spool/cron/root")
					return strings.Contains(string(b), "#packrat-disabled(") && strings.Count(string(b), line) == 1
				}
				if order == "archive waiting before" {
					if pl := do(Options{Action: "adopt", Pool: "archive"}); pl.Record.Maintenance != "waiting" {
						t.Fatalf("archive = %s", pl.Record.Maintenance)
					}
				}
				pl := do(Options{Action: "adopt", Pool: "tank", DisableOld: true})
				if kind == "timer" {
					f.Globs[wants] = nil
				}
				if !off() {
					t.Fatal("still on")
				}
				says := strings.Contains(strings.Join(pl.Notes, "\n"), "also stops it for archive")
				if says != (order == "archive adopted after") {
					t.Errorf("notes = %q", pl.Notes)
				}
				if order == "archive adopted after" {
					if pl := do(Options{Action: "adopt", Pool: "archive", DisableOld: true}); len(pl.Record.Disabled) != 1 {
						t.Errorf("archive's record: %+v", pl.Record.Disabled)
					}
				}
				do(Options{Action: "unmanage", Pool: "tank"})
				if !off() || slices.Contains(f.Calls, "systemctl enable --now "+timerUnit) {
					t.Fatal("back on while Packrat maintains archive")
				}
				do(Options{Action: "unmanage", Pool: "archive"})
				if kind == "timer" && !slices.Contains(f.Calls, "systemctl enable --now "+timerUnit) || kind == "cron" && off() {
					t.Error("not back on after both")
				}
			})
		}
	}
}

// An existing Btrfs scrub holds Packrat's back, on a filesystem of its own
// or on an array (#439).
func TestAdoptFindsBtrfsScrub(t *testing.T) {
	m, inv, _ := setupArray(t, "btrfs")
	f := m.Host.(*sys.Fake)
	p := &inv.Pools[len(inv.Pools)-1]
	p.Mountpoint = "/mnt/media"
	f.Files["/var/spool/cron/root"] = "crontab-btrfs"
	f.Commands["findmnt -rn -o TARGET,SOURCE,UUID"] = "empty"
	pl, err := m.Plan(context.Background(), Options{Action: "adopt", Pool: "md127"})
	if err != nil || len(pl.Schedules) != 1 || pl.Record.Maintenance != "waiting" {
		t.Fatalf("%v: %+v, maintenance %s", err, pl.Schedules, pl.Record.Maintenance)
	}
	if pl, err = m.Plan(context.Background(), Options{Action: "adopt", Pool: "md127", DisableOld: true}); err != nil || !strings.Contains(pl.Text, "+ #packrat-disabled(mdadm-md127) 0 2 * * 0 btrfs scrub start /mnt/media") {
		t.Errorf("%v\n%s", err, pl.Text)
	}
	p.Mountpoint = "/mnt/other"
	if pl, _ = m.Plan(context.Background(), Options{Action: "adopt", Pool: "md127"}); len(pl.Schedules) != 0 {
		t.Errorf("another filesystem's scrub: %+v", pl.Schedules)
	}
}

// A pool whose maintenance is off doesn't keep a shared schedule off (#447):
// it comes back with the last pool that Packrat maintained, in either order.
func TestMaintenanceOffDoesntKeepSchedulesOff(t *testing.T) {
	ctx := context.Background()
	const line, timerUnit = "0 3 * * 0 zpool scrub tank archive", "both.timer"
	const wants = "/etc/systemd/system/*.wants/*.timer"
	no := false
	for _, kind := range []string{"cron", "timer"} {
		for _, order := range []string{"after", "before", "recorded by v1.14.12"} {
			t.Run(kind+", "+order, func(t *testing.T) {
				m, f := setup(t)
				inv, _ := m.Inventory(ctx)
				inv.Pools = append(inv.Pools, inventory.Pool{ID: "zfs-archive", Name: "archive", Engine: "zfs", Imported: true, State: "ONLINE"})
				f.Globs[wants] = nil
				if kind == "cron" {
					f.Files["/var/spool/cron/root"] = "crontab-two"
				} else {
					f.Files["/var/spool/cron/root"] = "empty"
					f.Files["/etc/systemd/system/both.service"] = "both.service"
					f.Globs[wants] = []string{"/etc/systemd/system/timers.target.wants/" + timerUnit}
				}
				f.Commands["systemctl disable --now "+timerUnit], f.Commands["systemctl enable --now "+timerUnit] = "", ""
				do := func(o Options) *Plan {
					t.Helper()
					pl, err := m.Plan(ctx, o)
					if err != nil {
						t.Fatal(err)
					}
					if res, err := applyReviewed(t, m, ctx, o, "admin"); err != nil || !res.OK {
						t.Fatalf("%+v: %v %+v", o, err, res)
					}
					return pl
				}
				if order == "before" {
					do(Options{Action: "adopt", Pool: "archive", Maintenance: &no})
				}
				tank := do(Options{Action: "adopt", Pool: "tank", DisableOld: true})
				if kind == "timer" {
					f.Globs[wants] = nil
				}
				if order != "before" {
					if pl := do(Options{Action: "adopt", Pool: "archive", Maintenance: &no}); len(pl.Record.Disabled) != 0 {
						t.Errorf("archive's record: %+v", pl.Record.Disabled)
					}
				}
				if order == "recorded by v1.14.12" {
					ps, _ := m.Store.Pools()
					for _, p := range ps {
						if p.Name == "archive" {
							p.Disabled = tank.Record.Disabled
							if err := m.Store.SavePool(p); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				do(Options{Action: "unmanage", Pool: "tank"})
				b, _ := f.ReadFile("/var/spool/cron/root")
				if kind == "timer" && !slices.Contains(f.Calls, "systemctl enable --now "+timerUnit) ||
					kind == "cron" && (strings.Contains(string(b), "#packrat-disabled(") || !strings.Contains(string(b), line)) {
					t.Errorf("not back on: nothing scrubs either pool\n%s", b)
				}
			})
		}
	}
}
