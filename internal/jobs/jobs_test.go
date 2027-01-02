package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"packrat/internal/appdata"
	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

type rig struct {
	r   *Runner
	f   *sys.Fake
	now time.Time
	mgr bool
}

// setup: tank (ZFS, sdi+sdj) and media (SnapRAID, sda data + sdb parity),
// both maintained by Packrat. Sunday 6 Dec 2026 02:00 is tank's monthly
// scrub and media's nightly sync is at 03:00.
func setup(t *testing.T) *rig {
	t.Helper()
	st, err := OpenStore(filepath.Join(t.TempDir(), "packrat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Store{Dir: t.TempDir()}
	for _, p := range []config.ManagedPool{
		{ID: "zfs-tank", Name: "tank", Engine: "zfs", How: "adopted", Maintenance: "packrat"},
		{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "imported", Maintenance: "packrat"},
	} {
		if err := cfg.SavePool(p); err != nil {
			t.Fatal(err)
		}
	}
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{}, Files: map[string]string{
		"/etc/snapraid.conf": "snapraid.conf"}}
	f.Commands["findmnt -rn -o TARGET,SOURCE,UUID"] = "findmnt-all.txt"
	smart := &disks.SMART{Available: true, Protocol: "ATA"}
	inv := &inventory.Inventory{
		Disks: []disks.Disk{
			{Name: "sdi", ByID: "/dev/disk/by-id/wwn-0xi", SMART: smart}, {Name: "sdj", ByID: "/dev/disk/by-id/wwn-0xj", SMART: smart},
			{Name: "sda", ByID: "/dev/disk/by-id/wwn-0xa", SMART: smart}, {Name: "sdb", ByID: "/dev/disk/by-id/wwn-0xb", SMART: smart},
		},
		Pools: []inventory.Pool{
			{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true, Members: []inventory.Member{{Disk: "sdi"}, {Disk: "sdj"}}},
			{ID: "snapraid-media", Name: "media", Engine: "snapraid", Imported: true, Members: []inventory.Member{{Disk: "sda", Role: "data"}, {Disk: "sdb", Role: "parity"}}},
		}}
	g := &rig{f: f, mgr: true, now: time.Date(2026, 12, 4, 11, 59, 0, 0, time.Local)}
	g.r = &Runner{Host: f, Store: st, Config: cfg,
		Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Managing:  func() bool { return g.mgr }, Now: func() time.Time { return g.now }}
	return g
}

func (g *rig) tick(t *testing.T, at string) {
	t.Helper()
	if at != "" {
		v, err := time.ParseInLocation("2006-01-02 15:04", at, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		g.now = v
	}
	if err := g.r.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (g *rig) find(t *testing.T, title string) *Job {
	t.Helper()
	for _, q := range [][]*Job{must(g.r.Store.Active()), must(g.r.Store.History(100))} {
		for _, j := range q {
			if strings.HasPrefix(j.Title, title) {
				return j
			}
		}
	}
	t.Fatalf("no job %q", title)
	return nil
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestScheduledScrubRunsAndFinishes(t *testing.T) {
	g := setup(t)
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	g.tick(t, "2026-12-06 01:59") // first tick: remembers the time, nothing due
	if a := must(g.r.Store.Active()); len(a) != 0 {
		t.Fatalf("nothing should be due yet: %+v", a)
	}
	g.tick(t, "2026-12-06 02:00")
	j := g.find(t, "Scrub · tank")
	if j.State != Running || j.By != "schedule" || !strings.HasPrefix(j.Slot, "zfs-tank/scrub/") {
		t.Fatalf("job = %+v", j)
	}
	g.tick(t, "2026-12-06 02:05")
	j = g.find(t, "Scrub · tank")
	if j.Progress < 38 || j.Progress > 39 || j.ETA != "04:21:12 to go" || !strings.Contains(j.ProgressText, "9.8T of 27.1T") {
		t.Errorf("progress = %v %q %q", j.Progress, j.ProgressText, j.ETA)
	}
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbed.txt"
	g.tick(t, "2026-12-06 09:03")
	j = g.find(t, "Scrub · tank")
	if j.State != Done || j.Outcome != "ok" || j.Result != "0 errors · repaired 0B · took 07:02:11" {
		t.Errorf("finished = %s %s %q", j.State, j.Outcome, j.Result)
	}
	// The same slot is never run twice.
	g.tick(t, "2026-12-06 09:04")
	n := 0
	for _, h := range must(g.r.Store.History(10)) {
		if strings.HasPrefix(h.Title, "Scrub · tank") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d scrub jobs", n)
	}
}

func TestReadOnlyModeRunsNothing(t *testing.T) {
	g := setup(t)
	g.mgr = false
	g.tick(t, "2026-12-06 01:59")
	g.tick(t, "2026-12-06 03:30")
	if a := must(g.r.Store.Active()); len(a) != 0 {
		t.Fatalf("read-only mode scheduled %d jobs", len(a))
	}
	for _, c := range g.f.Calls {
		t.Errorf("read-only mode ran %q", c)
	}
}

func TestOneJobPerDisk(t *testing.T) {
	g := setup(t)
	g.f.Commands["smartctl -t long /dev/disk/by-id/wwn-0xi"] = ""
	g.f.Commands["smartctl -c --json /dev/disk/by-id/wwn-0xi"] = "empty"
	g.f.Commands["smartctl -X /dev/disk/by-id/wwn-0xi"] = ""
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	ctx := context.Background()
	if _, err := g.r.Submit(ctx, Request{Task: "smart-long", Disk: "sdi"}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:00")
	if _, err := g.r.Submit(ctx, Request{Pool: "tank", Task: "scrub"}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:01")
	scrub := g.find(t, "Scrub · tank")
	if scrub.State != Waiting || !strings.Contains(scrub.WaitingFor, "sdi: SMART long test · sdi") {
		t.Fatalf("scrub should wait for sdi: %s %q", scrub.State, scrub.WaitingFor)
	}
	if _, err := g.r.Submit(ctx, Request{Pool: "tank", Task: "scrub"}, "admin"); err == nil {
		t.Error("a second scrub of the same pool should be refused")
	}
	// Cancel the test: the scrub starts at the next tick.
	if _, err := g.r.Cancel(ctx, g.find(t, "SMART long").ID, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:02")
	if s := g.find(t, "Scrub · tank"); s.State != Running {
		t.Errorf("scrub = %s (%s)", s.State, s.WaitingFor)
	}
	if smt := g.find(t, "SMART long"); smt.State != Canceled || !strings.Contains(strings.Join(g.f.Calls, "\n"), "smartctl -X /dev/disk/by-id/wwn-0xi") {
		t.Errorf("smart test = %s, calls %v", smt.State, g.f.Calls)
	}
}

func snapFake(g *rig, diff string) {
	f := g.f
	for _, step := range []string{"diff", "sync", "scrub"} {
		u := sys.JobUnit(1, step)
		args := map[string][]string{"diff": {"-c", "/etc/snapraid.conf", "diff"}, "sync": {"-c", "/etc/snapraid.conf", "--gui", "--log", ">&1", "sync"}, "scrub": {"-c", "/etc/snapraid.conf", "--gui", "--log", ">&1", "scrub", "-p", "8", "-o", "10"}}[step]
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(u, "Packrat job 1: snapraid "+step+" · media", append([]string{"snapraid"}, args...)), " ")] = ""
		f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
		f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "empty"
		f.Commands["systemctl stop "+u] = ""
		f.Commands["systemctl reset-failed "+u] = ""
	}
	f.Commands["systemctl show "+sys.JobUnit(1, "diff")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-2.txt"
	f.Commands["journalctl -u "+sys.JobUnit(1, "diff")+" -o cat --no-pager -n 2000"] = diff
}

func TestSyncGuardSkipsAfterManyRemovals(t *testing.T) {
	g := setup(t)
	snapFake(g, "diff-many-removed.txt")
	ctx := context.Background()
	j, err := g.r.Submit(ctx, Request{Pool: "media", Task: "sync"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(j.Commands, "\n"), "at most 50 files were removed") || j.Title != "Sync + scrub 8% · media" {
		t.Errorf("job = %q %v", j.Title, j.Commands)
	}
	g.tick(t, "2026-12-04 12:00") // starts the diff unit
	g.tick(t, "2026-12-04 12:01") // diff done: guard
	j = g.find(t, "Sync + scrub")
	if j.State != Skipped || j.Outcome != "error" || j.Result != "Skipped by the guard: 214 files removed (limit 50)" {
		t.Fatalf("job = %s %s %q", j.State, j.Outcome, j.Result)
	}
	for _, c := range g.f.Calls {
		if strings.Contains(c, " sync") && strings.HasPrefix(c, "systemd-run") {
			t.Errorf("sync ran despite the guard: %s", c)
		}
	}
}

func TestSyncRunsWhenFewRemovedThenScrubs(t *testing.T) {
	g := setup(t)
	snapFake(g, "diff-few.txt")
	ctx := context.Background()
	if _, err := g.r.Submit(ctx, Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	for i, at := range []string{"2026-12-04 12:00", "2026-12-04 12:01", "2026-12-04 12:02", "2026-12-04 12:03"} {
		g.tick(t, at)
		_ = i
	}
	j := g.find(t, "Sync + scrub")
	if j.State != Done || j.Result != "5 changed · scrub 8% ok" {
		t.Fatalf("job = %s %q\n%s", j.State, j.Result, strings.Join(j.Log, "\n"))
	}
	calls := strings.Join(g.f.Calls, "\n")
	for _, want := range []string{"snapraid -c /etc/snapraid.conf diff", "snapraid -c /etc/snapraid.conf --gui --log >&1 sync", "snapraid -c /etc/snapraid.conf --gui --log >&1 scrub -p 8 -o 10"} {
		if !strings.Contains(calls, want) {
			t.Errorf("did not run %q", want)
		}
	}
}

func TestSyncSkippedWhenADataDiskIsNotMounted(t *testing.T) {
	g := setup(t)
	g.f.Commands["findmnt -rn -o TARGET,SOURCE,UUID"] = "findmnt-d1-missing.txt"
	if _, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:00")
	j := g.find(t, "Sync + scrub")
	if j.State != Skipped || !strings.Contains(j.Result, "data disk d1 (/mnt/disks/d1) is not mounted") {
		t.Fatalf("job = %s %q", j.State, j.Result)
	}
}

func TestSetScheduleAndOverview(t *testing.T) {
	g := setup(t)
	ctx := context.Background()
	limit := 200
	ov, err := g.r.SetSchedule(ctx, ScheduleChange{Pool: "media", Task: "sync", Schedule: &config.Schedule{Enabled: true, Freq: "daily", Time: "04:30"}, GuardRemoved: &limit})
	if err != nil {
		t.Fatal(err)
	}
	var media PoolSchedule
	for _, p := range ov.Pools {
		if p.Name == "media" {
			media = p
		}
	}
	if media.GuardRemoved != 200 || media.Tasks[0].Time != "04:30" || media.Tasks[0].Next == nil || media.Tasks[0].Next.Hour() != 4 {
		t.Errorf("media = %+v", media)
	}
	if _, err := g.r.SetSchedule(ctx, ScheduleChange{Pool: "media", Task: "scrub", Schedule: &config.Schedule{Enabled: true, Freq: "daily", Time: "05:00"}}); err == nil {
		t.Error("the SnapRAID scrub runs after the sync; a time of its own should be refused")
	}
	if _, err := g.r.SetSchedule(ctx, ScheduleChange{Pool: "tank", Task: "scrub", GuardRemoved: &limit}); err == nil {
		t.Error("a guard on a ZFS pool should be refused")
	}
	if ov.SMART.Disks != 4 || len(ov.Next) == 0 {
		t.Errorf("smart disks = %d, next = %d", ov.SMART.Disks, len(ov.Next))
	}
}

func TestFirstSyncMakesParityWritable(t *testing.T) {
	g := setup(t)
	snapFake(g, "diff-few.txt")
	g.f.Files["/etc/fstab"] = "fstab"
	g.f.Commands["mount -o remount,rw /mnt/parity/1"] = ""
	g.f.Commands["findmnt -rn -o TARGET,OPTIONS"] = "findmnt-rw.txt"
	rec := config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "imported", Maintenance: "packrat", ParityReadOnly: true}
	if err := g.r.Config.SavePool(rec); err != nil {
		t.Fatal(err)
	}
	j, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(j.Commands[0], "mount -o remount,rw") {
		t.Errorf("commands = %v", j.Commands)
	}
	g.tick(t, "2026-12-04 12:00")
	if got := g.f.Written["/etc/fstab"]; !strings.Contains(got, "/mnt/parity/1 xfs defaults,nofail 0 0") || !strings.Contains(got, "/mnt/disks/d1 xfs defaults,nofail 0 0") {
		t.Errorf("fstab:\n%s", got)
	}
	ps, _ := g.r.Config.Pools()
	for _, p := range ps {
		if p.ID == "snapraid-media" && p.ParityReadOnly {
			t.Error("parity_read_only should be cleared")
		}
	}
}

// Issue #1: a SMART test must finish through repeated ticks (the runner
// reloads jobs from SQLite every tick) and free its disk.
func TestSMARTTestFinishesAndFreesTheDisk(t *testing.T) {
	g := setup(t)
	dev := "/dev/disk/by-id/wwn-0xi"
	g.f.Commands["smartctl -t long "+dev] = ""
	g.f.Commands["smartctl -c --json "+dev] = "smart-ata-running.json"
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	ctx := context.Background()
	g.r.Submit(ctx, Request{Task: "smart-long", Disk: "sdi"}, "admin")
	g.tick(t, "2026-12-04 12:00")
	g.r.Submit(ctx, Request{Pool: "tank", Task: "scrub"}, "admin")
	g.tick(t, "2026-12-04 12:01")
	if j := g.find(t, "SMART long"); j.State != Running || j.Progress != 10 {
		t.Fatalf("running: %s %v", j.State, j.Progress)
	}
	g.f.Commands["smartctl -c --json "+dev] = "smart-ata-passed.json"
	g.tick(t, "2026-12-04 14:00")
	if j := g.find(t, "SMART long"); j.State != Done || j.Result != "Passed" {
		t.Fatalf("finished: %s %q", j.State, j.Result)
	}
	g.tick(t, "2026-12-04 14:01")
	if s := g.find(t, "Scrub · tank"); s.State != Running {
		t.Errorf("the scrub should start once sdi is free: %s (%s)", s.State, s.WaitingFor)
	}
}

// Issue #2: NVMe reads its self-test log; a drive that reports nothing
// fails as unavailable, never passes.
func TestSMARTNVMeAndUnavailable(t *testing.T) {
	g := setup(t)
	g.r.Inventory = func(context.Context) (*inventory.Inventory, error) {
		return &inventory.Inventory{Disks: []disks.Disk{
			{Name: "nvme0n1", ByID: "/dev/disk/by-id/nvme-eui.1", SMART: &disks.SMART{Available: true, Protocol: "NVMe"}},
			{Name: "sdq", ByID: "/dev/disk/by-id/wwn-0xq", SMART: &disks.SMART{Available: true, Protocol: "ATA"}},
			{Name: "sdr", ByID: "/dev/disk/by-id/wwn-0xr", SMART: &disks.SMART{Available: true, Protocol: "SCSI"}},
		}}, nil
	}
	n := "/dev/disk/by-id/nvme-eui.1"
	g.f.Commands["smartctl -t short "+n] = ""
	g.f.Commands["smartctl -n standby -i "+n] = ""
	g.f.Commands["smartctl -l selftest --json "+n] = "smart-nvme-running.json"
	q := "/dev/disk/by-id/wwn-0xq"
	g.f.Commands["smartctl -t short "+q] = ""
	g.f.Commands["smartctl -n standby -i "+q] = ""
	g.f.Commands["smartctl -c --json "+q] = "smart-nothing.json"
	ctx := context.Background()
	if _, err := g.r.Submit(ctx, Request{Task: "smart-short", Disk: "sdr"}, "admin"); err == nil || !strings.Contains(err.Error(), "SCSI") {
		t.Errorf("SCSI self-tests: %v", err)
	}
	g.r.Submit(ctx, Request{Task: "smart-short", Disk: "nvme0n1"}, "admin")
	g.r.Submit(ctx, Request{Task: "smart-short", Disk: "sdq"}, "admin")
	g.tick(t, "2026-12-04 12:00")
	g.tick(t, "2026-12-04 12:01")
	if j := g.find(t, "SMART short test · nvme0n1"); j.State != Running || j.Progress != 40 {
		t.Fatalf("nvme running: %s %v", j.State, j.Progress)
	}
	g.f.Commands["smartctl -l selftest --json "+n] = "smart-nvme-failed.json"
	g.tick(t, "2026-12-04 12:02")
	g.tick(t, "2026-12-04 12:03")
	if j := g.find(t, "SMART short test · nvme0n1"); j.State != Done || j.Outcome != "error" || !strings.Contains(j.Result, "failed segments") {
		t.Errorf("nvme failed: %s %s %q", j.State, j.Outcome, j.Result)
	}
	if j := g.find(t, "SMART short test · sdq"); j.State != Failed || !strings.Contains(j.Result, "doesn't report") {
		t.Errorf("no status: %s %q", j.State, j.Result)
	}
}

// Issue #13: a guard limit of 0 is kept (any removal skips the sync), not
// turned back into the default 50.
func TestGuardLimitZeroIsKept(t *testing.T) {
	g := setup(t)
	snapFake(g, "diff-few.txt") // 2 removed
	zero := 0
	if _, err := g.r.SetSchedule(context.Background(), ScheduleChange{Pool: "media", Task: "sync", GuardRemoved: &zero}); err != nil {
		t.Fatal(err)
	}
	m, _ := g.r.Config.Maintenance()
	if pm := m.PoolTasks("snapraid-media", "snapraid"); pm.Guard() != 0 {
		t.Fatalf("saved guard = %d", pm.Guard())
	}
	if _, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:00")
	g.tick(t, "2026-12-04 12:01")
	if j := g.find(t, "Sync + scrub"); j.State != Skipped || j.Result != "Skipped by the guard: 2 files removed (limit 0)" {
		t.Errorf("job = %s %q", j.State, j.Result)
	}
}

// Issue #14: a job queued before Stop managing never starts afterwards.
func TestQueuedJobDroppedAfterUnmanage(t *testing.T) {
	g := setup(t)
	g.f.Commands["zpool scrub tank"] = ""
	if _, err := g.r.Submit(context.Background(), Request{Pool: "tank", Task: "scrub"}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Config.RemovePool("zfs-tank"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:00")
	j := g.find(t, "Scrub · tank")
	if j.State != Canceled || strings.Contains(strings.Join(g.f.Calls, "\n"), "zpool scrub tank") {
		t.Errorf("job = %s %q, calls %v", j.State, j.Result, g.f.Calls)
	}
}

// Issue #10: a pool waiting for its old schedule starts Packrat's
// maintenance once that schedule is gone.
func TestWaitingPoolTakesOverWhenOldScheduleIsGone(t *testing.T) {
	g := setup(t)
	rec := config.ManagedPool{ID: "zfs-tank", Name: "tank", Engine: "zfs", How: "adopted", Maintenance: "waiting"}
	g.r.Config.SavePool(rec)
	g.f.Files["/var/spool/cron/root"] = "crontab-scrub"
	g.tick(t, "2026-12-04 12:00")
	if ps, _ := g.r.Config.Pools(); ps[0].Maintenance != "waiting" {
		t.Fatalf("the cron line is still there: %s", ps[0].Maintenance)
	}
	delete(g.f.Files, "/var/spool/cron/root")
	g.tick(t, "2026-12-04 12:01")
	if ps, _ := g.r.Config.Pools(); ps[0].Maintenance != "packrat" {
		t.Errorf("after the cron line is gone: %s", ps[0].Maintenance)
	}
}

// Issue #22: a slow notification never holds up the runner.
func TestSlowOnFinishDoesNotBlock(t *testing.T) {
	g := setup(t)
	block := make(chan struct{})
	defer close(block)
	g.r.OnFinish = func(*Job) { <-block }
	g.f.Commands["findmnt -rn -o TARGET,SOURCE,UUID"] = "findmnt-d1-missing.txt" // the sync is skipped at once
	g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin")
	done := make(chan struct{})
	go func() { g.tick(t, "2026-12-04 12:00"); g.tick(t, "2026-12-04 12:01"); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Tick waited for OnFinish")
	}
}

// Issue #3: switching to read-only between SnapRAID steps ends the job
// cleanly instead of leaving it on a unit that never started.
func TestReadOnlyBetweenSnapRAIDSteps(t *testing.T) {
	g := setup(t)
	snapFake(g, "diff-few.txt")
	g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin")
	g.tick(t, "2026-12-04 12:00") // diff started
	g.mgr = false
	g.tick(t, "2026-12-04 12:01") // diff ended: no sync in read-only mode
	j := g.find(t, "Sync + scrub")
	if j.State != Canceled || !strings.Contains(j.Result, "read-only") || j.Unit != "" {
		t.Errorf("job = %s %q unit %q", j.State, j.Result, j.Unit)
	}
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, "systemd-run") && strings.Contains(c, " sync") {
			t.Errorf("sync started in read-only mode: %s", c)
		}
	}
}

// #16: the right folders mounted is not enough: each must hold the
// filesystem the pool record names.
func TestSyncChecksDiskIdentity(t *testing.T) {
	const fm = "findmnt -rn -o TARGET,SOURCE,UUID"
	ctx := context.Background()
	noSync := func(t *testing.T, g *rig) {
		t.Helper()
		for _, c := range g.f.Calls {
			if strings.HasPrefix(c, "systemd-run") && strings.Contains(c, " sync") {
				t.Errorf("sync ran: %s", c)
			}
		}
	}
	record := func(g *rig, disks ...config.PoolDisk) {
		p := config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "imported", Maintenance: "packrat", Disks: disks}
		if err := g.r.Config.SavePool(p); err != nil {
			t.Fatal(err)
		}
	}
	d1 := config.PoolDisk{Label: "data disk d1", Dir: "/mnt/disks/d1", UUID: "aaaaaaaa-0000-4000-8000-0000000000d1"}

	t.Run("another filesystem at the mount point", func(t *testing.T) {
		g := setup(t)
		snapFake(g, "diff-few.txt")
		record(g, d1)
		g.f.Commands[fm] = "findmnt-d1-wrong.txt"
		g.r.Submit(ctx, Request{Pool: "media", Task: "sync"}, "admin") //nolint:errcheck
		g.tick(t, "2026-12-04 12:00")
		j := g.find(t, "Sync + scrub")
		if j.State != Skipped || !strings.Contains(j.Result, "is a different filesystem than expected (/dev/sdc1") {
			t.Fatalf("job = %s %q", j.State, j.Result)
		}
		for _, c := range g.f.Calls {
			if strings.HasPrefix(c, "systemd-run") {
				t.Errorf("ran: %s", c)
			}
		}
	})
	t.Run("disk swapped while diff ran", func(t *testing.T) {
		g := setup(t)
		snapFake(g, "diff-few.txt")
		record(g, d1)
		g.r.Submit(ctx, Request{Pool: "media", Task: "sync"}, "admin") //nolint:errcheck
		g.tick(t, "2026-12-04 12:00")                                  // diff starts with the right disk
		g.f.Commands[fm] = "findmnt-d1-wrong.txt"
		g.tick(t, "2026-12-04 12:01") // diff done: checked again before sync
		j := g.find(t, "Sync + scrub")
		if j.State != Skipped || !strings.Contains(j.Result, "not synced, to protect the parity") {
			t.Fatalf("job = %s %q", j.State, j.Result)
		}
		noSync(t, g)
	})
	t.Run("unmounted while diff ran", func(t *testing.T) {
		g := setup(t)
		snapFake(g, "diff-few.txt")
		record(g, d1)
		g.r.Submit(ctx, Request{Pool: "media", Task: "sync"}, "admin") //nolint:errcheck
		g.tick(t, "2026-12-04 12:00")
		g.f.Commands[fm] = "findmnt-d1-missing.txt"
		g.tick(t, "2026-12-04 12:01")
		if j := g.find(t, "Sync + scrub"); j.State != Skipped || !strings.Contains(j.Result, "is not mounted") {
			t.Fatalf("job = %s %q", j.State, j.Result)
		}
		noSync(t, g)
	})
	t.Run("learned on the first run, then enforced", func(t *testing.T) {
		g := setup(t) // the record has no disks yet
		snapFake(g, "diff-few.txt")
		g.r.Submit(ctx, Request{Pool: "media", Task: "sync"}, "admin") //nolint:errcheck
		g.tick(t, "2026-12-04 12:00")
		ps, _ := g.r.Config.Pools()
		var got []config.PoolDisk
		for _, p := range ps {
			if p.ID == "snapraid-media" {
				got = p.Disks
			}
		}
		if len(got) != 2 || got[0].UUID == "" {
			t.Fatalf("recorded = %+v", got)
		}
		j := g.find(t, "Sync + scrub")
		if !strings.Contains(strings.Join(j.Log, "\n"), "Recorded data disk d1 (/mnt/disks/d1) as filesystem aaaaaaaa-0000-4000-8000-0000000000d1") {
			t.Errorf("log:\n%s", strings.Join(j.Log, "\n"))
		}
		g.f.Commands[fm] = "findmnt-d1-wrong.txt"
		g.tick(t, "2026-12-04 12:01")
		if j := g.find(t, "Sync + scrub"); j.State != Skipped {
			t.Fatalf("after learning, a swapped disk must stop the sync: %s %q", j.State, j.Result)
		}
		noSync(t, g)
	})
}

// #18: a restart between launching work and saving the job must not lose
// it, launch it twice, or free its disks while it runs.
func TestRestartWhileLaunching(t *testing.T) {
	ctx := context.Background()
	diffUnit := sys.JobUnit(1, "diff")
	diffRun := func(g *rig) string {
		for c := range g.f.Commands {
			if strings.HasPrefix(c, "systemd-run --unit="+diffUnit+" ") {
				return c
			}
		}
		t.Fatal("no diff command in the fake")
		return ""
	}
	launches := func(g *rig) (n int) {
		for _, c := range g.f.Calls {
			if strings.HasPrefix(c, "systemd-run --unit="+diffUnit+" ") {
				n++
			}
		}
		return
	}
	// The job as the previous packratd saved it: running, its diff unit
	// about to be started.
	crashed := func(t *testing.T, g *rig) *Job {
		t.Helper()
		j, err := g.r.Submit(ctx, Request{Pool: "media", Task: "sync"}, "admin")
		if err != nil {
			t.Fatal(err)
		}
		now := g.now
		j.State, j.Started, j.Step, j.Unit, j.Launching = Running, &now, "diff", diffUnit, diffUnit
		if err := g.r.Store.Save(j); err != nil {
			t.Fatal(err)
		}
		return j
	}

	t.Run("unit already running: followed, not started again", func(t *testing.T) {
		g := setup(t)
		snapFake(g, "diff-few.txt")
		crashed(t, g)
		g.f.Commands["systemctl show "+diffUnit+" -p LoadState,ActiveState"] = "unit-loaded.txt"
		g.tick(t, "2026-12-04 12:00")
		j := g.find(t, "Sync + scrub")
		if j.State != Running || j.Launching != "" || launches(g) != 0 || !strings.Contains(strings.Join(j.Log, "\n"), "it is running, following it") {
			t.Fatalf("job = %s launching=%q launches=%d\n%s", j.State, j.Launching, launches(g), strings.Join(j.Log, "\n"))
		}
		// Its disks stay reserved: a SMART test on sda waits.
		if _, err := g.r.Submit(ctx, Request{Disk: "sda", Task: "smart-short"}, "admin"); err != nil {
			t.Fatal(err)
		}
		g.tick(t, "2026-12-04 12:00")
		if s := g.find(t, "SMART short"); s == nil || s.State != Waiting {
			t.Errorf("smart job = %+v", s)
		}
	})
	t.Run("unit never started: started once", func(t *testing.T) {
		g := setup(t)
		snapFake(g, "diff-few.txt")
		crashed(t, g)
		g.f.Commands["systemctl show "+diffUnit+" -p LoadState,ActiveState"] = "unit-not-found.txt"
		g.tick(t, "2026-12-04 12:00")
		j := g.find(t, "Sync + scrub")
		if j.State != Running || j.Unit != diffUnit || launches(g) != 1 || !strings.Contains(strings.Join(j.Log, "\n"), "starting snapraid diff again") {
			t.Fatalf("job = %s unit=%q launches=%d\n%s", j.State, j.Unit, launches(g), strings.Join(j.Log, "\n"))
		}
	})
	t.Run("waiting record, unit already exists: followed", func(t *testing.T) {
		g := setup(t)
		snapFake(g, "diff-few.txt")
		if _, err := g.r.Submit(ctx, Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
			t.Fatal(err)
		}
		g.f.Exit = map[string]int{diffRun(g): 1} // "Unit … was already loaded"
		g.f.Commands["systemctl show "+diffUnit+" -p LoadState,ActiveState"] = "unit-loaded.txt"
		g.tick(t, "2026-12-04 12:00")
		j := g.find(t, "Sync + scrub")
		if j.State != Running || j.Unit != diffUnit || !strings.Contains(strings.Join(j.Log, "\n"), "already running: following it") {
			t.Fatalf("job = %s %q\n%s", j.State, j.Result, strings.Join(j.Log, "\n"))
		}
	})
}

// fakeSyncs is a sync job with versions: rsync, then a prune step.
type fakeSyncs struct{ finished int }

func (fakeSyncs) Due(from, to time.Time) ([]SnapshotSlot, error) { return nil, nil }
func (fakeSyncs) Title(name string) string                       { return "Sync · " + name }
func (fakeSyncs) Prepare(name string, at time.Time) (string, []string, map[string]string, error) {
	return "Sync · " + name, []string{"rsync …"}, map[string]string{"sync": name, "shape": "s1"}, nil
}
func (fakeSyncs) Command(map[string]string) ([]string, error) {
	return []string{"rsync", "-a", "--info=progress2", "--mkpath", "rsync://laptop/home/", "/NASPool/backups/laptop/20261205-0200.incomplete/"}, nil
}
func (s *fakeSyncs) Finished(_ context.Context, _ map[string]string, complete bool, _ func(string)) ([]string, string, error) {
	s.finished++
	if !complete {
		return nil, "Copied to a new version; old versions were kept", nil
	}
	return []string{"rm", "-rf", "--one-file-system", "--", "/NASPool/backups/laptop/20261101-0200"}, "Copied to a new version", nil
}

// An rsync job runs in a unit, shows progress, then removes old versions
// in a second unit, and needs no pool record.
func TestRsyncJob(t *testing.T) {
	g := setup(t)
	fs := &fakeSyncs{}
	g.r.Syncs = fs
	ctx := context.Background()
	f := g.f
	cmd, _ := fs.Command(nil)
	for step, c := range map[string][]string{"rsync": append([]string{"env"}, cmd...), "prune": {"rm", "-rf", "--one-file-system", "--", "/NASPool/backups/laptop/20261101-0200"}} {
		u := sys.JobUnit(1, step)
		args := sys.JobUnitArgs(u, "Packrat job 1: "+step+" · laptop", c)
		if step == "rsync" {
			args = sys.JobUnitArgsOut(u, "Packrat job 1: "+step+" · laptop", c)
		}
		f.Commands["systemd-run "+strings.Join(args, " ")] = ""
		f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
		f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "rsync-progress.txt"
		f.Commands["systemctl stop "+u] = ""
		f.Commands["systemctl reset-failed "+u] = ""
	}
	j, err := g.r.Submit(ctx, Request{Task: "rsync", Pool: "laptop", Revision: "s1"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	g.tick(t, "")
	j, _ = g.r.Get(j.ID)
	if j.State != Running || j.Step != "rsync" || j.Progress != 45 || !strings.Contains(j.ProgressText, "12.34MB/s") {
		t.Fatalf("job = %+v", j)
	}
	f.Commands["systemctl show "+sys.JobUnit(1, "rsync")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.Step != "prune" || fs.finished != 1 {
		t.Fatalf("after rsync = %+v", j)
	}
	f.Commands["systemctl show "+sys.JobUnit(1, "prune")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Result != "Copied to a new version" {
		t.Errorf("done = %+v", j)
	}
}

// rsync exit 24 (files vanished during the copy) is a warning, and starts
// no step that removes old versions (#387).
func TestRsyncVanishedFilesKeepVersions(t *testing.T) {
	g := setup(t)
	fs := &fakeSyncs{}
	g.r.Syncs = fs
	cmd, _ := fs.Command(nil)
	u := sys.JobUnit(1, "rsync")
	g.f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsOut(u, "Packrat job 1: rsync · laptop", append([]string{"env"}, cmd...)), " ")] = ""
	g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-24.txt"
	g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "rsync-progress.txt"
	g.f.Commands["systemctl stop "+u] = ""
	g.f.Commands["systemctl reset-failed "+u] = ""
	j, err := g.r.Submit(context.Background(), Request{Task: "rsync", Pool: "laptop", Revision: "s1"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Outcome != "warn" || j.Result != "Copied to a new version; old versions were kept (some files vanished while copying)" {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}
	if fs.finished != 1 || g.launched(sys.JobUnit(1, "prune")) {
		t.Errorf("finished %d times, calls = %q", fs.finished, g.f.Calls)
	}
}

// fakeRestic's plans have revision "r1" unless rev says otherwise; plans
// in appendOnly are on an append-only server.
type fakeRestic struct {
	program    string // the repository's (restic)
	rev        map[string]string
	appendOnly map[string]bool
	following  map[string][]string
	prune      map[string]bool // plans whose run prunes the repository (Phase 13)
	holders    []string        // who holds the repository's locks (Phase 14)
	repoRev    *string         // a repository's revision, when a test changes it (#369)
	where      map[string]string
	copies     map[string][]string          // a plan's second copies (Phase 24)
	apps       func() (*appdata.Run, error) // a plan with stacks (Phase 18)
	stops      []string
	reach      []string // the settings go to a linked system (Phase 21)
	reached    *[]string
}

func (f fakeRestic) StackStops(string) []string { return f.stops }
func (f fakeRestic) Apps(context.Context, string, int64) (*appdata.Run, error) {
	if f.apps == nil {
		return nil, nil
	}
	return f.apps()
}
func (fakeRestic) AppsStep(name string, paths []string) ([]string, string, error) {
	return append([]string{"restic", "-r", "/NASPool/backups/restic", "--password-file", "/etc/packrat/secrets/restic-r.password", "--cache-dir", sys.ResticCache, "backup", "--json", "--tag", "packrat-" + name, "--host", "vault-01"}, paths...), "", nil
}

func (f fakeRestic) AppendOnly(name string) bool { return f.appendOnly[name] }

func (f fakeRestic) Revision(name string) string {
	if v, ok := f.rev[name]; ok {
		return v
	}
	return "r1"
}

func (fakeRestic) Due(from, to time.Time) ([]SnapshotSlot, error) { return nil, nil }
func (fakeRestic) Prepare(name string, check bool) (string, []string, error) {
	return "Backup · " + name, []string{"restic …"}, nil
}
func (f fakeRestic) Step(name, step string) ([]string, string, error) {
	if step == "unlock" && f.program == "borg" {
		return nil, "", nil
	}
	name = strings.TrimPrefix(name, settingsRun) // its repository's secrets
	return resticCmd(name), "/etc/packrat/secrets/restic-" + name + ".env", nil
}

// resticCmd is an allowed restic command (the runner doesn't look inside).
func resticCmd(name string) []string {
	return []string{"restic", "-r", "/NASPool/backups/restic", "--password-file", sys.ResticPasswordFile(name), "--cache-dir", sys.ResticCache, "check"}
}
func (fakeRestic) Forget(string)                   {}
func (f fakeRestic) Following(job string) []string { return f.following[job] }
func (fakeRestic) Repository(string) string        { return "/NASPool/backups/restic" }

func (fakeRestic) DueChecks(from, to time.Time) ([]SnapshotSlot, error) { return nil, nil }
func (fakeRestic) RepoName(name string) string                          { return name }
func (fakeRestic) PlanRepository(name string) string                    { return name }
func (f fakeRestic) RepoRevision(string) string {
	if f.repoRev != nil {
		return *f.repoRev
	}
	return "r1"
}

// RepoWhere: every repository is one place unless where says otherwise.
func (f fakeRestic) RepoProgram(string) string { return cmp.Or(f.program, "restic") }
func (f fakeRestic) RepoWhere(name string) string {
	if w, ok := f.where[name]; ok {
		return w
	}
	return "/NASPool/backups/restic"
}
func (f fakeRestic) PruneDue(name string) bool { return f.prune[name] }
func (fakeRestic) RestoreStep(repo, id, stage string, paths []string) ([]string, string, error) {
	return resticCmd(repo), "/etc/packrat/secrets/restic-" + repo + ".env", nil
}
func (f fakeRestic) PrepareRepo(name, task string) (string, []string, error) {
	if task == "unlock" && f.appendOnly[name] {
		return "", nil, inputErr("append-only")
	}
	return map[string]string{"check": "Check repository · ", "fullcheck": "Full check · ", "unlock": "Unlock · "}[task] + name, []string{"restic …"}, nil
}
func (f fakeRestic) LockHolders(context.Context, string) []string { return f.holders }
func (f fakeRestic) Reach(string) []string                        { return f.reach }
func (f fakeRestic) Reached(_ string, lines []string) error {
	if f.reached != nil {
		*f.reached = lines
	}
	return nil
}
func (fakeRestic) Stage(_ context.Context, name string) ([]string, error) {
	if strings.HasPrefix(name, settingsRun) {
		return []string{"~ machine.json"}, nil
	}
	return nil, nil
}
func (f fakeRestic) RepoAppendOnly(name string) bool { return f.appendOnly[name] }

// The settings backup: what it adds is gathered first, its result names
// what changed, and runs to two repositories take turns (Phase 18).
func TestSettingsBackupJob(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{appendOnly: map[string]bool{"settings@a": true}, where: map[string]string{}}
	f := g.f
	u := sys.JobUnit(1, "backup")
	f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsEnv(u, "Packrat job 1: backup · settings", "/etc/packrat/secrets/restic-a.env", resticCmd("a")), " ")] = ""
	f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
	f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "restic-status.txt"
	f.Commands["systemctl stop "+u] = ""
	f.Commands["systemctl reset-failed "+u] = ""
	j, err := g.submitReviewed(Request{Task: "restic", Pool: "settings@a"})
	if err != nil {
		t.Fatal(err)
	}
	if j.PoolName != "settings" || Group(j) != "backups" || !slices.Contains(j.Disks, "this NAS's settings") {
		t.Errorf("job = %+v", j)
	}
	g.tick(t, "")
	f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "restic-settings.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || !strings.HasPrefix(j.Result, "Backed up: 2 files changed (shares.toml, machine.json) (snapshot 9f8e7d6c)") || !strings.Contains(strings.Join(j.Log, "\n"), "~ machine.json") {
		t.Errorf("done = %s %q %q", j.State, j.Result, j.Log)
	}
	if changedText(nil) != "nothing changed" || changedText([]string{"a", "b", "c", "d", "e"}) != "5 files changed (a, b, c and 2 more)" {
		t.Error("changedText")
	}
}

// The settings to a linked system: reaching it is a step of its own, whose
// refusal is the result; the backup starts only after it (Phase 21).
func TestSettingsBackupReaches(t *testing.T) {
	sys.SetSelfDir("/usr/bin")
	t.Cleanup(func() { sys.SetSelfDir("") })
	for _, code := range []string{"0", "1"} {
		g := setup(t)
		f := g.f
		said := []string{}
		name, cmd := "a", sys.ReachSettingsCmd("backup-02")
		g.r.Restic = fakeRestic{appendOnly: map[string]bool{"settings@" + name: true}, reach: cmd, reached: &said}
		u, b := sys.JobUnit(1, "reach"), sys.JobUnit(1, "backup")
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsEnv(u, "Packrat job 1: reach · settings", "", cmd), " ")] = ""
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsEnv(b, "Packrat job 1: backup · settings", "/etc/packrat/secrets/restic-"+name+".env", resticCmd(name)), " ")] = ""
		f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-" + code + ".txt"
		f.Commands["systemctl show "+b+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
		f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "reach-" + code + ".txt"
		f.Commands["journalctl -u "+b+" -o cat --no-pager -n 2000"] = "restic-status.txt"
		f.Commands["systemctl stop "+u] = ""
		f.Commands["systemctl reset-failed "+u] = ""
		j, err := g.submitReviewed(Request{Task: "restic", Pool: "settings@" + name})
		if err != nil {
			t.Fatal(err)
		}
		g.tick(t, "")
		if j, _ = g.r.Get(j.ID); j.Step != "reach" {
			t.Fatalf("%s: started with %q: %q", code, j.Step, j.Log)
		}
		g.tick(t, "")
		j, _ = g.r.Get(j.ID)
		if code == "1" {
			if j.State != Failed || j.Result != "Not backed up: backup-02 has no room for this NAS" || len(said) != 0 {
				t.Errorf("refused: %s %q %q", j.State, j.Result, said)
			}
			continue
		}
		if j.Step != "backup" || j.State != Running || len(said) == 0 || strings.Contains(strings.Join(j.Log, "\n"), "Reached [") {
			t.Errorf("reached: %s %s %q %q", j.Step, j.State, said, j.Log)
		}
	}
}

// A restic run: backup with progress and its summary as the result, then
// forget --prune; the unit loads the plan's credentials file.
func TestResticJob(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{}
	f := g.f
	for _, step := range []string{"backup", "unlock", "forget"} {
		u := sys.JobUnit(1, step)
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsEnv(u, "Packrat job 1: "+step+" · offsite", "/etc/packrat/secrets/restic-offsite.env", resticCmd("offsite")), " ")] = ""
		f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
		f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "restic-status.txt"
		f.Commands["systemctl stop "+u] = ""
		f.Commands["systemctl reset-failed "+u] = ""
	}
	j, err := g.submitReviewed(Request{Task: "restic", Pool: "offsite"})
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.Progress != 42 || j.ETA != "about 2 min left" {
		t.Fatalf("running = %+v", j)
	}
	// another plan's run on the same repository waits for this one (#67)
	other, err := g.submitReviewed(Request{Task: "restic", Pool: "photos"})
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	if other, _ = g.r.Get(other.ID); other.State != Waiting || !strings.Contains(other.WaitingFor, "Backup · offsite") {
		t.Errorf("same repository = %s %q", other.State, other.WaitingFor)
	}
	g.r.Cancel(context.Background(), other.ID, "admin")
	f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	f.Commands["journalctl -u "+sys.JobUnit(1, "backup")+" -o cat --no-pager -n 2000"] = "restic-summary.txt"
	g.tick(t, "")
	// stale locks are removed before forget (Phase 14, Q31)
	if j, _ = g.r.Get(j.ID); j.Step != "unlock" {
		t.Fatalf("after backup = %+v", j)
	}
	f.Commands["systemctl show "+sys.JobUnit(1, "unlock")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	f.Commands["journalctl -u "+sys.JobUnit(1, "unlock")+" -o cat --no-pager -n 2000"] = "restic-unlock.txt"
	g.tick(t, "")
	f.Commands["systemctl show "+sys.JobUnit(1, "forget")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Result != "Backed up: 3 new and 1 changed files, 5.0 MiB added (snapshot 9f8e7d6c); removed 1 stale lock first" {
		t.Errorf("done = %+v", j)
	}
}

// resticRig is a restic run of plan offsite whose units the fake host
// knows, with its backup running.
func resticRig(t *testing.T, fr fakeRestic) (*rig, *Job) {
	t.Helper()
	g := setup(t)
	g.r.Restic = fr
	for _, step := range []string{"backup", "unlock", "forget", "prune"} {
		u := sys.JobUnit(1, step)
		g.f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsEnv(u, "Packrat job 1: "+step+" · offsite", "/etc/packrat/secrets/restic-offsite.env", resticCmd("offsite")), " ")] = ""
		g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
		g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "restic-summary.txt"
		g.f.Commands["systemctl stop "+u] = ""
		g.f.Commands["systemctl reset-failed "+u] = ""
	}
	j, err := g.submitReviewed(Request{Task: "restic", Pool: "offsite"})
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	return g, j
}

func (g *rig) launched(unit string) bool {
	for _, c := range g.f.Calls {
		if strings.HasPrefix(c, "systemd-run") && strings.Contains(c, unit) {
			return true
		}
	}
	return false
}

// An incomplete backup (restic exit 3) keeps the old snapshots: no forget
// --prune runs after it (#144).
func TestResticIncompleteBackupKeepsSnapshots(t *testing.T) {
	g, j := resticRig(t, fakeRestic{})
	g.f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-3.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Outcome != "warn" || !strings.Contains(j.Result, "old snapshots were kept") {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}
	if g.launched(sys.JobUnit(1, "forget")) {
		t.Error("forget --prune ran after an incomplete backup")
	}
}

// A plan on an append-only REST server backs up and stops: forget
// --prune would be refused (owner, 2026-12-10).
func TestResticAppendOnlySkipsForget(t *testing.T) {
	g, j := resticRig(t, fakeRestic{appendOnly: map[string]bool{"offsite": true}})
	g.f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Outcome != "ok" || !strings.HasSuffix(j.Result, "; old snapshots stay: the server is append-only") {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}
	if g.launched(sys.JobUnit(1, "forget")) {
		t.Error("forget --prune ran on an append-only server")
	}
}

// A plan edited during its backup doesn't get forget --prune against its
// new repository (#145).
func TestResticPlanChangedDuringBackup(t *testing.T) {
	fr := fakeRestic{rev: map[string]string{}}
	g, j := resticRig(t, fr)
	fr.rev["offsite"] = "r2"
	g.f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Outcome != "warn" || !strings.Contains(j.Result, "the plan changed during the backup") {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}
	if g.launched(sys.JobUnit(1, "forget")) {
		t.Error("forget --prune ran for a changed plan")
	}
}

// A queued run whose plan changed before it started doesn't start (#145).
func TestResticPlanChangedWhileQueued(t *testing.T) {
	fr := fakeRestic{rev: map[string]string{}}
	g := setup(t)
	g.r.Restic = fr
	j, err := g.submitReviewed(Request{Task: "restic", Pool: "offsite"})
	if err != nil {
		t.Fatal(err)
	}
	fr.rev["offsite"] = "r2"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Failed || !strings.Contains(j.Result, "the plan changed") {
		t.Errorf("job = %s %q", j.State, j.Result)
	}
	if g.launched(sys.JobUnit(1, "backup")) {
		t.Error("backup started for a changed plan")
	}
}

// A resilver that interrupts a scrub ends the scrub job; a pool that
// can't be checked any more ends it after a while (#62).
func TestScrubInterruptedByResilver(t *testing.T) {
	g := setup(t)
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	g.tick(t, "2026-12-06 01:59")
	g.tick(t, "2026-12-06 02:00")
	g.tick(t, "2026-12-06 02:01")
	g.f.Commands["zpool status tank"] = "zpool-status-resilvering.txt"
	g.tick(t, "2026-12-06 02:04")
	j := g.find(t, "Scrub · tank")
	if j.State != Canceled || !strings.Contains(j.Result, "resilver") {
		t.Errorf("job = %s %q", j.State, j.Result)
	}
}

func TestScrubOfVanishedPoolEnds(t *testing.T) {
	g := setup(t)
	g.f.Commands["zpool scrub tank"] = ""
	g.f.Commands["zpool status tank"] = "zpool-status-scrubbing.txt"
	g.tick(t, "2026-12-06 01:59")
	g.tick(t, "2026-12-06 02:00")
	delete(g.f.Commands, "zpool status tank")
	g.f.Missing = map[string]bool{"zpool": true}
	at := g.now
	for i := 0; i < maxPollErrors; i++ {
		at = at.Add(20 * time.Second)
		g.now = at
		g.tick(t, "")
	}
	j := g.find(t, "Scrub · tank")
	if j.Active() || !strings.HasPrefix(j.Result, "Lost track") {
		t.Errorf("job = %s %q", j.State, j.Result)
	}
	if n := strings.Count(strings.Join(j.Log, "\n"), "checking progress"); n > 5 {
		t.Errorf("%d progress errors logged", n)
	}
}

// Exit 2 without a readable summary is never "nothing changed" (#63).
func TestSyncFailsWithoutDiffSummary(t *testing.T) {
	g := setup(t)
	snapFake(g, "diff-no-summary.txt")
	if _, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:00")
	g.tick(t, "2026-12-04 12:01")
	j := g.find(t, "Sync + scrub")
	if j.State != Failed || !strings.Contains(j.Result, "summary couldn't be read from the log (120 files listed as removed)") || !strings.Contains(j.Result, "--force") {
		t.Fatalf("job = %s %q", j.State, j.Result)
	}
	synced := func() bool {
		for _, c := range g.f.Calls {
			if strings.HasPrefix(c, "systemd-run ") && strings.HasSuffix(c, " sync") {
				return true
			}
		}
		return false
	}
	if synced() {
		t.Error("synced anyway")
	}
	// "Sync anyway" gets past it: the owner has looked at the changes (#100)
	g.f.OK = append(g.f.OK, "systemd-run ", "systemctl stop", "systemctl reset-failed")
	g.f.Commands["systemctl show "+sys.JobUnit(2, "diff")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-2.txt"
	g.f.Commands["journalctl -u "+sys.JobUnit(2, "diff")+" -o cat --no-pager -n 2000"] = "diff-no-summary.txt"
	if _, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync", Force: true}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:02")
	g.tick(t, "2026-12-04 12:03")
	if !synced() {
		t.Errorf("a forced sync didn't start: %q", g.f.Calls)
	}
	// journald must not drop lines of a job's output
	if !slices.Contains(sys.JobUnitArgs("u", "d", []string{"x"}), "LogRateLimitIntervalSec=0") {
		t.Error("job units keep journald's rate limit")
	}
}

type snapAt struct{ at time.Time }

func (s snapAt) Due(from, to time.Time) ([]SnapshotSlot, error) {
	if s.at.After(from) && !s.at.After(to) {
		return []SnapshotSlot{{Plan: "hourly", At: s.at}}, nil
	}
	return nil, nil
}
func (snapAt) Commands(string, time.Time) (string, []string, string, error) {
	return "Snapshot · hourly", []string{"zfs snapshot"}, "r1", nil
}
func (snapAt) TakeReviewed(context.Context, string, string, time.Time, func(string)) (string, string, error) {
	return "ok", "taken", nil
}

// A broken maintenance.toml doesn't stop snapshot schedules, says why
// pool maintenance can't be scheduled, and a slot missed meanwhile is
// caught up once it's fixed (#65).
func TestBrokenMaintenanceFileKeepsOtherSchedules(t *testing.T) {
	g := setup(t)
	at := time.Date(2026, 12, 4, 14, 0, 0, 0, time.Local)
	g.r.Snapshots = snapAt{at}
	g.tick(t, "2026-12-04 13:58")
	path := filepath.Join(g.r.Config.Dir, "maintenance.toml")
	if err := os.WriteFile(path, []byte("this is = = not toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 14:00")
	if g.r.ScheduleProblem() == "" {
		t.Error("no problem reported")
	}
	g.find(t, "Snapshot · hourly") // scheduled despite the broken file
	os.Remove(path)
	g.tick(t, "2026-12-04 14:01")
	if g.r.ScheduleProblem() != "" {
		t.Errorf("problem after the fix: %s", g.r.ScheduleProblem())
	}
	v, _ := g.r.Store.Value("last_tick")
	if v != strconv.FormatInt(g.now.Unix(), 10) {
		t.Errorf("last_tick = %s", v)
	}
}

// A pool imported read-only first waits until its data disks are
// read-write (#66); a sync asked for meanwhile changes nothing.
func TestReadOnlyImportWaitsForReadWrite(t *testing.T) {
	g := setup(t)
	rec := config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "imported", Maintenance: "read-only", ParityReadOnly: true,
		Disks: []config.PoolDisk{{Label: "data disk d1", Dir: "/mnt/disks/d1"}, {Label: "parity disk", Dir: "/mnt/parity/1"}}}
	if err := g.r.Config.SavePool(rec); err != nil {
		t.Fatal(err)
	}
	g.f.Commands["findmnt -rn -o TARGET,OPTIONS"] = "findmnt-ro.txt"
	g.tick(t, "2026-12-04 12:00")
	if ps, _ := g.r.Config.Pools(); ps[1].Maintenance != "read-only" {
		t.Fatalf("maintenance = %s", ps[1].Maintenance)
	}
	if _, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:01")
	if j := g.find(t, "Sync"); j.State != Skipped || strings.Contains(strings.Join(g.f.Calls, "\n"), "remount,rw") {
		t.Errorf("job = %s %q", j.State, j.Result)
	}
	g.f.Commands["findmnt -rn -o TARGET,OPTIONS"] = "findmnt-rw.txt"
	g.tick(t, "2026-12-04 12:02")
	g.tick(t, "2026-12-04 12:03")
	if ps, _ := g.r.Config.Pools(); ps[1].Maintenance != "packrat" {
		t.Errorf("after read-write: %s", ps[1].Maintenance)
	}
}

// The same with maintenance off, or waiting for an old schedule: the record
// doesn't say read-only then, but a sync asked for by hand must not touch
// the parity either (#438).
func TestReadOnlyImportWithMaintenanceOffOrWaiting(t *testing.T) {
	for _, maint := range []string{"off", "waiting"} {
		t.Run(maint, func(t *testing.T) {
			g := setup(t)
			snapFake(g, "diff-few.txt")
			g.f.Files["/etc/fstab"] = "fstab"
			g.f.Commands["mount -o remount,rw /mnt/parity/1"] = ""
			if maint == "waiting" {
				g.f.Files["/var/spool/cron/root"] = "cron-snapraid"
			}
			g.f.Commands["findmnt -rn -o TARGET,OPTIONS"] = "findmnt-ro.txt"
			rec := config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "imported", Maintenance: maint, ParityReadOnly: true,
				Disks: []config.PoolDisk{{Label: "data disk d1", Dir: "/mnt/disks/d1"}, {Label: "parity 1", Dir: "/mnt/parity/1"}}}
			if err := g.r.Config.SavePool(rec); err != nil {
				t.Fatal(err)
			}
			state := func() string {
				ps, _ := g.r.Config.Pools()
				return ps[slices.IndexFunc(ps, func(p config.ManagedPool) bool { return p.ID == rec.ID })].Maintenance
			}
			remounted := func() bool { return strings.Contains(strings.Join(g.f.Calls, "\n"), "remount,rw") }
			sync := func(at string) *Job {
				j, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin")
				if err != nil {
					t.Fatal(err)
				}
				g.tick(t, at)
				j, _ = g.r.Get(j.ID)
				return j
			}
			if j := sync("2026-12-04 12:00"); j.State != Skipped || remounted() {
				t.Fatalf("read-only: %s %q, remounted %v", j.State, j.Result, remounted())
			}
			if state() != maint {
				t.Errorf("maintenance = %s", state())
			}
			if maint == "waiting" {
				// the cron line goes while the disks are still read-only
				g.f.Files["/var/spool/cron/root"] = "empty"
				g.tick(t, "2026-12-04 12:01")
				if state() != "read-only" {
					t.Errorf("the old schedule went, still mounted read-only: %s", state())
				}
			}
			g.f.Commands["findmnt -rn -o TARGET,OPTIONS"] = "findmnt-rw.txt"
			if j := sync("2026-12-04 12:02"); j.State == Skipped || !remounted() {
				t.Errorf("read-write: %s %q, remounted %v", j.State, j.Result, remounted())
			}
		})
	}
}

// The counts come from snapraid's own log file, so a listing too long for
// the journal still meets the guard, and a normal big change still syncs
// when forced (#100).
func TestSyncGuardReadsDiffLog(t *testing.T) {
	g := setup(t)
	snapFake(g, "diff-no-summary.txt") // the journal lost the summary
	g.r.DiffLog = sys.SnapDiffLog
	g.f.OK = append(g.f.OK, "systemd-run ")
	g.f.Commands["tail -n 40 "+sys.SnapDiffLog] = "diff-log-tail.txt"
	if _, err := g.r.Submit(context.Background(), Request{Pool: "media", Task: "sync"}, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "2026-12-04 12:00")
	g.tick(t, "2026-12-04 12:01")
	j := g.find(t, "Sync + scrub")
	if j.State != Skipped || !strings.Contains(j.Result, "20000 files removed") {
		t.Fatalf("job = %s %q", j.State, j.Result)
	}
	if !slices.ContainsFunc(g.f.Calls, func(c string) bool {
		return strings.HasSuffix(c, "snapraid -c /etc/snapraid.conf --log "+sys.SnapDiffLog+" diff")
	}) {
		t.Errorf("diff ran without --log: %q", g.f.Calls)
	}
	if !sys.SnapRAIDCommand([]string{"-c", "/etc/snapraid.conf", "--log", sys.SnapDiffLog, "diff"}) || sys.SnapRAIDCommand([]string{"-c", "/etc/snapraid.conf", "--log", "/etc/passwd", "diff"}) {
		t.Error("allowlist: --log must be the diff log only")
	}
}

// SnapRAID 15 reports files moved to another data disk as "relocated"
// (12.x counted them as copied and removed): they count as changes, not
// as removals for the guard.
func TestDiffCounts15Relocated(t *testing.T) {
	b, err := os.ReadFile("testdata/diff-15-relocated.txt")
	if err != nil {
		t.Fatal(err)
	}
	c, ok := diffCounts(strings.Split(string(b), "\n"))
	if !ok || c["relocated"] != 12 || c["removed"] != 1 || c["added"] != 1 {
		t.Fatalf("counts = %v (found %v)", c, ok)
	}
}

func TestLegacyContent(t *testing.T) {
	out := []string{"Loading state from /var/snapraid/snapraid.content...", "Legacy content format is no longer supported.", "Run 'snapraid sync' with SnapRAID 14.x to upgrade the content file."}
	if !legacyContent(out) || legacyContent([]string{"Comparing...", "No differences"}) {
		t.Fatal("legacyContent")
	}
}

// Btrfs scrub: progress from btrfs scrub status, the result from -R.
func TestBtrfsScrubPoll(t *testing.T) {
	g := setup(t)
	started := time.Date(2026, 12, 6, 6, 6, 50, 0, time.Local)
	j := &Job{Kind: "scrub", Engine: "btrfs", State: Running, Params: map[string]string{"mount": "/mnt/fast"}, Started: &started}
	g.f.Commands["btrfs scrub status /mnt/fast"] = "btrfs-scrub-running.txt"
	if err := g.r.pollBtrfsScrub(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if j.Progress < 6.5 || j.Progress > 6.6 || j.ProgressText != "7% · 202.50MiB of 3.03GiB" || j.ETA != "0:01:11 to go" {
		t.Errorf("running = %.2f %q %q", j.Progress, j.ProgressText, j.ETA)
	}
	g.f.Commands["btrfs scrub status /mnt/fast"] = "btrfs-scrub-finished.txt"
	g.f.Commands["btrfs scrub status -R /mnt/fast"] = "btrfs-scrub-done-raw.txt"
	g.r.pollBtrfsScrub(context.Background(), j)
	if j.State != Done || j.Outcome != "ok" || j.Result != "0 errors · took 0:00:00" {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}
	j = &Job{Kind: "scrub", Engine: "btrfs", State: Running, Params: map[string]string{"mount": "/mnt/fast"}, Started: &started}
	g.f.Commands["btrfs scrub status -R /mnt/fast"] = "btrfs-scrub-errors-raw.txt"
	g.r.pollBtrfsScrub(context.Background(), j)
	if j.Outcome != "error" || !strings.HasPrefix(j.Result, "4 errors, 1 couldn't be repaired") {
		t.Errorf("errors = %s %q", j.Outcome, j.Result)
	}
	// an earlier scrub still showing: not this job's result
	late := started.Add(time.Hour)
	j = &Job{Kind: "scrub", Engine: "btrfs", State: Running, Params: map[string]string{"mount": "/mnt/fast"}, Started: &late}
	g.r.pollBtrfsScrub(context.Background(), j)
	if j.State != Running {
		t.Errorf("took the previous scrub's result: %s %q", j.State, j.Result)
	}
	if got := config.DefaultTasks("btrfs"); len(got) != 1 || got[0].Task != "scrub" {
		t.Errorf("default btrfs tasks = %+v", got)
	}
}

type fakeRepl struct{ rev map[string]string }

func (fakeRepl) Due(from, to time.Time) ([]SnapshotSlot, error) { return nil, nil }
func (fakeRepl) Prepare(name string) (string, []string, error) {
	return "Replicate · " + name, []string{"zfs snapshot …"}, nil
}
func (f fakeRepl) Revision(name string) string {
	if v, ok := f.rev[name]; ok {
		return v
	}
	return "0123456789abcdef"
}
func (fakeRepl) Reserves(name string) []string { return []string{"replica backup/vault01/photos"} }
func (fakeRepl) Forget(string)                 {}

// A replication run: packratd -replicate in a unit, its progress, and its
// result line as the job's result; a failure says why.
func TestReplicationJob(t *testing.T) {
	sys.SetSelfDir("/usr/bin")
	t.Cleanup(func() { sys.SetSelfDir("") })
	for _, end := range []string{"repl-done.txt", "repl-failed.txt"} {
		g := setup(t)
		g.r.Replication = fakeRepl{}
		u := sys.JobUnit(1, "replicate")
		g.f.Commands["systemd-run "+strings.Join(sys.JobUnitArgs(u, "Packrat job 1: replicate · offsite", sys.ReplRunCmd("offsite", "0123456789abcdef")), " ")] = ""
		g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
		g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "repl-running.txt"
		g.f.Commands["systemctl stop "+u] = ""
		g.f.Commands["systemctl reset-failed "+u] = ""
		j, err := g.submitReviewed(Request{Task: "replication", Pool: "offsite"})
		if err != nil {
			t.Fatal(err)
		}
		g.tick(t, "")
		g.tick(t, "")
		if j, _ = g.r.Get(j.ID); j.Progress != 40 || j.State != Running {
			t.Fatalf("running = %+v", j)
		}
		g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = end
		g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = map[string]string{"repl-done.txt": "unit-exited-0.txt", "repl-failed.txt": "unit-exited-1.txt"}[end]
		g.tick(t, "")
		j, _ = g.r.Get(j.ID)
		switch end {
		case "repl-done.txt":
			if j.State != Done || j.Outcome != "ok" || !strings.HasPrefix(j.Result, "Replicated tank/photos") {
				t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
			}
		default:
			if j.State != Failed || !strings.Contains(j.Result, "out of space") {
				t.Errorf("failed = %s %q", j.State, j.Result)
			}
		}
	}
}

// A copy brought back runs packratd -bring-back, and a second one into the
// same dataset is refused. Queueing it doesn't hold the runner up.
func TestBringBackJob(t *testing.T) {
	sys.SetSelfDir("/usr/bin")
	t.Cleanup(func() { sys.SetSelfDir("") })
	g := setup(t)
	g.r.kick = make(chan struct{}, 1)
	q := BackJob{System: "backup-02", From: "backup/replicas/vault-01/photos@packrat-repl-offsite-20261227-020003", As: "tank/photos-from-backup-02"}
	u := sys.JobUnit(1, "bringback")
	run := "systemd-run " + strings.Join(sys.JobUnitArgs(u, "Packrat job 1: bringback · from backup-02", sys.BackRunCmd(q.System, q.From, q.As)), " ")
	g.f.Commands[run] = ""
	g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "repl-done.txt"
	g.f.Commands["systemctl stop "+u] = ""
	g.f.Commands["systemctl reset-failed "+u] = ""
	queued := make(chan error, 1)
	go func() { _, err := g.r.SubmitBack(q, "local"); queued <- err }()
	select {
	case err := <-queued:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("queueing it never returns")
	}
	if _, err := g.r.SubmitBack(q, "alex"); err == nil || !strings.Contains(err.Error(), "already waiting") {
		t.Errorf("a second one: %v", err)
	}
	if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(u, "x", sys.BackRunCmd(q.System, q.From, q.As))); err != nil {
		t.Error(err)
	}
	if sys.AllowedWrite("systemd-run", sys.JobUnitArgs(u, "x", sys.BackRunCmd(q.System, "tank/x@mine", q.As))) == nil {
		t.Error("any snapshot is allowed")
	}
	g.tick(t, "")
	g.tick(t, "")
	j, err := g.r.Get(1)
	if err != nil || j.State != Done || j.Outcome != "ok" || Group(j) != "backups" || j.Params["copied"] != "" {
		t.Errorf("%+v %v", j, err)
	}
}

// A tick's slow parts that touch no job (collecting the inventory, the
// read-only and old-schedule checks) don't hold up Cancel or Submit
// (#162).
func TestCancelAndSubmitDuringSlowTick(t *testing.T) {
	g := setup(t)
	g.now = time.Date(2026, 12, 4, 12, 0, 0, 0, time.Local)
	ctx := context.Background()
	waiting := must(g.r.Submit(ctx, Request{Pool: "tank", Task: "scrub"}, "admin"))
	waiting.Due = g.now.Add(time.Hour) // not started by this tick
	must(0, g.r.Store.Save(waiting))
	inv := must(g.r.Inventory(ctx))
	entered, release := make(chan struct{}), make(chan struct{})
	var once bool
	g.r.Inventory = func(context.Context) (*inventory.Inventory, error) {
		if !once {
			once = true
			close(entered)
			<-release // a slow collection, inside the tick
		}
		return inv, nil
	}
	done := make(chan error, 1)
	go func() { done <- g.r.Tick(ctx) }()
	<-entered
	ok := make(chan error, 1)
	go func() {
		if _, err := g.r.Cancel(ctx, waiting.ID, "admin"); err != nil {
			ok <- err
			return
		}
		_, err := g.r.Submit(ctx, Request{Disk: "sdi", Task: "smart-short"}, "admin")
		ok <- err
	}()
	select {
	case err := <-ok:
		if err != nil {
			t.Errorf("cancel or submit: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("Cancel or Submit waited for the tick's inventory")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if j := must(g.r.Store.Get(waiting.ID)); j.State != Canceled {
		t.Errorf("the canceled job is %s after the tick", j.State)
	}
}

// An ATA self-test status of 0 also means no test has ever run. A test
// Packrat never saw running passes only when the drive's log has it
// (a fast SSD finishes a short test between two polls); otherwise it
// isn't confirmed (#165).
func TestSMARTNeverSeenRunning(t *testing.T) {
	for _, c := range []struct {
		log, state, result string
	}{
		{"smart-ata-log-recent.json", Done, "Passed"},
		{"smart-ata-log-old.json", Failed, "Not confirmed"},
		{"", Failed, "Not confirmed"}, // the log can't be read
	} {
		t.Run(c.log, func(t *testing.T) {
			g := setup(t)
			dev := "/dev/disk/by-id/wwn-0xi"
			g.f.Commands["smartctl -n standby -i "+dev] = ""
			g.f.Commands["smartctl -t short "+dev] = ""
			g.f.Commands["smartctl -c --json "+dev] = "smart-ata-passed.json" // status 0 from the start
			if c.log != "" {
				g.f.Commands["smartctl -A -l selftest --json "+dev] = c.log
			}
			g.r.Submit(context.Background(), Request{Task: "smart-short", Disk: "sdi"}, "admin")
			for _, at := range []string{"2026-12-04 12:00", "2026-12-04 12:01", "2026-12-04 12:02", "2026-12-04 12:03"} {
				g.tick(t, at)
			}
			if j := g.find(t, "SMART short"); j.State != c.state || !strings.HasPrefix(j.Result, c.result) {
				t.Errorf("%s %q, want %s %q", j.State, j.Result, c.state, c.result)
			}
		})
	}
}

// A restic plan that runs after an rclone job (#215): queued when the job
// finished OK, skipped with the reason when it failed, was canceled or was
// only a dry run; once per job run; never for an rsync job.
func TestFollowUp(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{following: map[string][]string{"gdrive-copy": {"gdrive"}}}
	run := func(state, outcome, result string, params map[string]string) *Job {
		t.Helper()
		if params == nil {
			params = map[string]string{"tool": "rclone", "mode": "copy"}
		}
		j := &Job{Kind: "rsync", Task: "rsync", Pool: "rsync-gdrive-copy", PoolName: "gdrive-copy", State: Running, Params: params, Disks: []string{}}
		if err := g.r.Store.Save(j); err != nil {
			t.Fatal(err)
		}
		j.finish(g.now, state, outcome, result)
		g.r.Store.Save(j) //nolint:errcheck
		g.r.followUp(j)
		return j
	}
	last := func() *Job {
		t.Helper()
		j, err := g.r.Store.LastFinished("restic-gdrive", "restic")
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	queued := func() []*Job {
		var out []*Job
		act, _ := g.r.Store.Active()
		for _, j := range act {
			if j.Kind == "restic" {
				out = append(out, j)
			}
		}
		return out
	}

	ok := run(Done, "ok", "Copied gdrive: → /NASPool/gdrive-copy", nil)
	if q := queued(); len(q) != 1 || q[0].By != "after gdrive-copy" || q[0].PoolName != "gdrive" || q[0].Params["rev"] != "r1" {
		t.Fatalf("after an OK run: %+v", q)
	}
	g.r.followUp(ok) // told twice (a restart): still one run
	if q := queued(); len(q) != 1 {
		t.Fatalf("queued twice: %d", len(q))
	}
	g.r.Store.Save(&Job{ID: queued()[0].ID, Kind: "restic", State: Done, Outcome: "ok", Pool: "restic-gdrive", Task: "restic", Finished: &g.now}) //nolint:errcheck

	cases := []struct {
		state, outcome, result string
		params                 map[string]string
		want                   string
	}{
		{Failed, "error", "rclone failed (exit 7): rate limit", nil, "Skipped: gdrive-copy failed (rclone failed (exit 7): rate limit)"},
		{Canceled, "warn", "Canceled by admin", nil, "Skipped: gdrive-copy was canceled"},
		{Done, "ok", "Dry run done", map[string]string{"tool": "rclone", "mode": "sync", "first": "1"}, "Skipped: gdrive-copy's run was a dry run: nothing was copied"},
	}
	for _, c := range cases {
		g.now = g.now.Add(time.Minute)
		run(c.state, c.outcome, c.result, c.params)
		if j := last(); j == nil || j.State != Canceled || j.Outcome != "warn" || j.Result != c.want {
			t.Errorf("%s: last = %+v, want %q", c.state, j, c.want)
		}
		if q := queued(); len(q) != 0 {
			t.Errorf("%s: queued %d", c.state, len(q))
		}
	}

	// a bisync's first run (--resync) copies: the plan follows
	g.now = g.now.Add(time.Minute)
	run(Done, "ok", "First run (resync) done", map[string]string{"tool": "rclone", "mode": "bisync", "first": "1"})
	if q := queued(); len(q) != 1 {
		t.Errorf("after a resync: %d queued", len(q))
	}
	for _, j := range queued() {
		g.r.Store.Save(&Job{ID: j.ID, Kind: "restic", State: Done, Outcome: "ok", Pool: "restic-gdrive", Task: "restic", Finished: &g.now}) //nolint:errcheck
	}

	// read-only mode runs nothing, and says so
	g.mgr = false
	g.now = g.now.Add(time.Minute)
	run(Done, "ok", "Copied", nil)
	if j := last(); j.Result != "Skipped: read-only mode" || len(queued()) != 0 {
		t.Errorf("read-only: %+v", j)
	}
	g.mgr = true

	// rsync jobs and other rclone jobs have no followers
	n, _ := g.r.Store.Kind("restic", 100)
	run(Done, "ok", "Copied", map[string]string{"tool": "rsync"})
	j := &Job{Kind: "rsync", PoolName: "other", State: Done, Params: map[string]string{"tool": "rclone"}}
	g.r.followUp(j)
	if m, _ := g.r.Store.Kind("restic", 100); len(m) != len(n) {
		t.Errorf("followed a job it shouldn't: %d → %d", len(n), len(m))
	}
}

func TestAfterRunReservesSync(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{following: map[string][]string{"pull": {"offsite"}}}
	j := &Job{Kind: "rsync", Task: "rsync", Pool: "rsync-pull", PoolName: "pull", State: Done, Outcome: "ok", Params: map[string]string{"tool": "rclone", "mode": "copy", "to": "/NASPool/copy"}}
	if err := g.r.Store.Save(j); err != nil {
		t.Fatal(err)
	}
	g.r.followUp(j)
	jobs, err := g.r.Store.Active()
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs: %v %v", jobs, err)
	}
	if jobs[0].overlaps(map[string]string{"rclone pull": "copying"}) == "" {
		t.Fatal("backup can run alongside the next copy")
	}
	next := &Job{Kind: "rsync", PoolName: "pull", State: Waiting, Due: g.now.Add(-time.Minute), Params: j.Params}
	busy := &Job{Kind: "restic", State: Running, Disks: jobs[0].Disks, Title: "Other backup"}
	for _, job := range []*Job{next, busy} {
		if err := g.r.Store.Save(job); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.r.startWaiting(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{next.ID, jobs[0].ID} {
		got, err := g.r.Store.Get(id)
		if err != nil || got.State != Waiting || got.WaitingFor == "" {
			t.Fatalf("should wait: %+v %v", got, err)
		}
	}
}

// #305: a second run of the same rsync job (scheduled or by hand) waits
// while one is running, its pruning included; another job doesn't.
func TestRsyncRunsOneAtATime(t *testing.T) {
	g := setup(t)
	running := &Job{Kind: "rsync", Task: "rsync", Pool: "rsync-laptop", PoolName: "laptop", State: Running, Step: "prune", Title: "Sync · laptop", Params: map[string]string{"sync": "laptop"}}
	next := &Job{Kind: "rsync", Task: "rsync", Pool: "rsync-laptop", PoolName: "laptop", State: Waiting, Due: g.now.Add(-time.Minute), By: "schedule", Params: map[string]string{"sync": "laptop"}}
	for _, j := range []*Job{running, next} {
		if err := g.r.Store.Save(j); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.r.startWaiting(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := g.r.Store.Get(next.ID); got.State != Waiting || !strings.Contains(got.WaitingFor, "rsync laptop") {
		t.Fatalf("second run: %+v", got)
	}
	other := &Job{Kind: "rsync", PoolName: "desk", Params: map[string]string{"sync": "desk"}}
	if other.overlaps(map[string]string{"rsync laptop": "Sync · laptop"}) != "" {
		t.Error("another job waits for laptop")
	}
}

func TestInterruptedInsert(t *testing.T) {
	g := setup(t)
	s := g.r.Store
	if _, err := s.DB().Exec("CREATE TRIGGER interrupt BEFORE UPDATE ON jobs BEGIN SELECT RAISE(ABORT, 'write interrupted'); END"); err != nil {
		t.Fatal(err)
	}
	j := &Job{State: Waiting, Kind: "snapshot", Due: g.now}
	if err := s.Save(j); err == nil || j.ID != 0 {
		t.Fatal(err, j.ID)
	}
	if a, err := s.Active(); err != nil || len(a) != 0 {
		t.Fatal(err, a)
	}
	if _, err := s.DB().Exec("DROP TRIGGER interrupt"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(j); err != nil || j.ID == 0 {
		t.Fatal(err, j.ID)
	}
	if a, err := s.Active(); err != nil || len(a) != 1 || a[0].ID != j.ID {
		t.Fatal(err, a)
	}
}

type brokenSnapshots struct{ snapAt }

func (brokenSnapshots) Due(time.Time, time.Time) ([]SnapshotSlot, error) {
	return nil, os.ErrPermission
}
func TestProviderCatchUp(t *testing.T) {
	g := setup(t)
	g.tick(t, "2026-12-04 11:58")
	g.r.Snapshots = brokenSnapshots{}
	g.tick(t, "2026-12-04 12:00")
	if g.r.ScheduleProblem() == "" {
		t.Fatal("provider error hidden")
	}
	g.r.Snapshots = snapAt{at: g.now}
	g.tick(t, "2026-12-04 12:01")
	g.tick(t, "2026-12-04 12:02")
	if h, err := g.r.Store.Kind("snapshot", 10); err != nil || len(h) != 1 || g.r.ScheduleProblem() != "" {
		t.Fatal(err, h, g.r.ScheduleProblem())
	}
}

// Phase 13: a run whose turn it is prunes its repository after forget, and
// records it (the repository's last prune comes from that). Whether it's
// its turn is asked after forget, not when the run was queued.
func TestResticJobPrunes(t *testing.T) {
	g, j := resticRig(t, fakeRestic{prune: map[string]bool{"offsite": true}})
	f := g.f
	if j, _ = g.r.Get(j.ID); j.Params["repo"] != "offsite" {
		t.Fatalf("queued = %+v", j.Params)
	}
	f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	f.Commands["systemctl show "+sys.JobUnit(1, "unlock")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	f.Commands["systemctl show "+sys.JobUnit(1, "forget")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	if !g.launched(sys.JobUnit(1, "prune")) {
		t.Fatal("prune didn't run after forget")
	}
	f.Commands["systemctl show "+sys.JobUnit(1, "prune")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Params["pruned"] != "offsite" || !strings.HasSuffix(j.Result, "; pruned offsite") {
		t.Errorf("done = %+v", j)
	}
	if at, ok := g.r.Store.LastPruned("offsite"); !ok || at.IsZero() {
		t.Error("the prune isn't in the history")
	}
}

// Phase 13, Q29: a restore stages on the target's pool, restic restores
// into it in a unit, each item moves into place (a taken name gets
// (restored)), and the staging folder goes.
func TestResticRestoreJob(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{}
	f := g.f
	u := sys.JobUnit(1, "restore")
	f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsEnv(u, "Packrat job 1: restore · offsite", "/etc/packrat/secrets/restic-offsite.env", resticCmd("offsite")), " ")] = ""
	f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
	f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "restic-status.txt"
	f.Commands["systemctl stop "+u] = ""
	f.Commands["systemctl reset-failed "+u] = ""
	f.Taken = map[string]bool{"/NASPool/family/2024/scan-0412.pdf": true}
	j, err := g.r.SubmitRestore(context.Background(), RestoreJob{Repository: "offsite", Snapshot: "a41f9c02", Mount: "/NASPool",
		Paths: []string{"/NASPool/family/2024/Christmas", "/NASPool/family/2024/scan-0412.pdf"},
		Into:  map[string]string{"/NASPool/family/2024/Christmas": "/NASPool/family/2024", "/NASPool/family/2024/scan-0412.pdf": "/NASPool/family/2024"}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.Step != "restore" || len(f.Staged) != 1 || f.Staged[0] != "/NASPool/.packrat-restore/job-1" {
		t.Fatalf("started = %+v %q", j, f.Staged)
	}
	f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	j, _ = g.r.Get(j.ID)
	if j.State != Done || f.Moved["/NASPool/.packrat-restore/job-1/NASPool/family/2024/Christmas"] != "/NASPool/family/2024/Christmas" ||
		f.Moved["/NASPool/.packrat-restore/job-1/NASPool/family/2024/scan-0412.pdf"] != "/NASPool/family/2024/scan-0412 (restored).pdf" {
		t.Errorf("done = %+v, moved %q", j, f.Moved)
	}
	if len(f.Unstaged) != 1 || !strings.Contains(j.Result, "Restored 2 of 2 into /NASPool/family/2024; a name was taken, so: scan-0412 (restored).pdf") {
		t.Errorf("result = %q, unstaged %q", j.Result, f.Unstaged)
	}
}

// restoreRig is a restore of two items from offsite whose unit the fake
// host knows, queued as job 1.
func restoreRig(t *testing.T, fr fakeRestic) (*rig, *Job, string) {
	t.Helper()
	g := setup(t)
	g.r.Restic = fr
	f := g.f
	u := sys.JobUnit(1, "restore")
	f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsEnv(u, "Packrat job 1: restore · offsite", "/etc/packrat/secrets/restic-offsite.env", resticCmd("offsite")), " ")] = ""
	f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
	f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "restic-status.txt"
	f.Commands["systemctl stop "+u] = ""
	f.Commands["systemctl reset-failed "+u] = ""
	j, err := g.r.SubmitRestore(context.Background(), RestoreJob{Repository: "offsite", Snapshot: "a41f9c02", Mount: "/NASPool",
		Paths: []string{"/NASPool/family/2024/Christmas", "/NASPool/family/2024/scan-0412.pdf"},
		Into:  map[string]string{"/NASPool/family/2024/Christmas": "/NASPool/family/2024", "/NASPool/family/2024/scan-0412.pdf": "/NASPool/family/2024"}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	return g, j, u
}

const stage1 = "/NASPool/.packrat-restore/job-1"

// #369: a restore that waited while its repository was edited doesn't
// start against the new location: nothing is staged, restic never runs.
func TestResticRestoreRepositoryChanged(t *testing.T) {
	rev := "original"
	g := setup(t)
	g.r.Restic = fakeRestic{repoRev: &rev}
	f := g.f
	// a backup to the same repository runs first: the restore waits
	for _, step := range []string{"backup"} {
		u := sys.JobUnit(1, step)
		f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsEnv(u, "Packrat job 1: "+step+" · offsite", "/etc/packrat/secrets/restic-offsite.env", resticCmd("offsite")), " ")] = ""
		f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
		f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "restic-summary.txt"
		f.Commands["systemctl stop "+u] = ""
		f.Commands["systemctl reset-failed "+u] = ""
	}
	if _, err := g.submitReviewed(Request{Task: "restic", Pool: "offsite"}); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	j, err := g.r.SubmitRestore(context.Background(), RestoreJob{Repository: "offsite", Snapshot: "a41f9c02", Mount: "/NASPool",
		Paths: []string{"/NASPool/family/2024/scan-0412.pdf"}, Into: map[string]string{"/NASPool/family/2024/scan-0412.pdf": "/NASPool/family/2024"}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Waiting || j.WaitingFor == "" || j.Params["rev"] != "original" {
		t.Fatalf("behind the backup = %+v", j)
	}
	// the repository is pointed somewhere else; the backup ends
	rev = "changed"
	f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-11.txt"
	for i := 0; i < 4; i++ {
		g.tick(t, "")
	}
	j, _ = g.r.Get(j.ID)
	if j.State != Failed || !strings.Contains(j.Result, "the repository changed after this restore was reviewed") {
		t.Errorf("after the edit = %s %q", j.State, j.Result)
	}
	if len(f.Staged) != 0 || slices.ContainsFunc(f.Calls, func(c string) bool { return strings.Contains(c, "-restore.service") }) {
		t.Errorf("staged %q, ran %q", f.Staged, f.Calls)
	}
}

// #370: a canceled restore's partial download is removed once its restic
// is stopped; so is the staging folder of one that couldn't start; a
// folder that can't be removed is named in the result.
func TestResticRestoreCleansUp(t *testing.T) {
	g, j, u := restoreRig(t, fakeRestic{})
	g.tick(t, "")
	if _, err := g.r.Cancel(context.Background(), j.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	j, _ = g.r.Get(j.ID)
	if j.State != Canceled || len(g.f.Unstaged) != 1 || g.f.Unstaged[0] != stage1 || !strings.HasSuffix(j.Result, "; removed what was downloaded") {
		t.Errorf("canceled = %s %q, unstaged %q", j.State, j.Result, g.f.Unstaged)
	}
	if calls := g.f.Calls; slices.Index(calls, "systemctl stop "+u) < 0 {
		t.Errorf("the unit wasn't stopped first: %q", calls)
	}

	g, j, _ = restoreRig(t, fakeRestic{})
	g.f.UnstageErr = errors.New("device or resource busy")
	g.tick(t, "")
	if _, err := g.r.Cancel(context.Background(), j.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	if j, _ = g.r.Get(j.ID); !strings.Contains(j.Result, "the staging folder "+stage1+" couldn't be removed (device or resource busy): remove it by hand") {
		t.Errorf("cleanup failure = %q", j.Result)
	}

	// restic couldn't be started after the folder was made
	g, j, u = restoreRig(t, fakeRestic{})
	for k := range g.f.Commands {
		if strings.HasPrefix(k, "systemd-run ") {
			delete(g.f.Commands, k)
		}
	}
	g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Failed || len(g.f.Staged) != 1 || len(g.f.Unstaged) != 1 {
		t.Errorf("launch failure = %s %q, staged %q, unstaged %q", j.State, j.Result, g.f.Staged, g.f.Unstaged)
	}
}

// #372: a restore that placed nothing fails (pkr --wait exits 1); one
// that placed some warns, naming the rest.
func TestResticRestorePlacement(t *testing.T) {
	denied := errors.New("permission denied")
	for _, c := range []struct {
		fail  []string
		state string
		out   string
		want  string
	}{
		{[]string{"Christmas", "scan-0412.pdf"}, Failed, "error", "Nothing was restored: /NASPool/family/2024/Christmas (permission denied), /NASPool/family/2024/scan-0412.pdf (permission denied)"},
		{[]string{"scan-0412.pdf"}, Done, "warn", "Restored 1 of 2 into /NASPool/family/2024; not restored: /NASPool/family/2024/scan-0412.pdf (permission denied)"},
		{nil, Done, "ok", "Restored 2 of 2 into /NASPool/family/2024"},
	} {
		g, j, u := restoreRig(t, fakeRestic{})
		g.f.MoveErr = map[string]error{}
		for _, n := range c.fail {
			g.f.MoveErr[stage1+"/NASPool/family/2024/"+n] = denied
		}
		g.tick(t, "")
		g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
		g.tick(t, "")
		j, _ = g.r.Get(j.ID)
		if j.State != c.state || j.Outcome != c.out || j.Result != c.want || len(g.f.Unstaged) != 1 {
			t.Errorf("%d failed: %s %s %q, unstaged %q", len(c.fail), j.State, j.Outcome, j.Result, g.f.Unstaged)
		}
	}
}

// #373: a repository job reserves its repository's location, not that of
// a plan with the repository's name: it takes its turn with a backup to
// the same place, and doesn't wait for one to another.
func TestRepoJobReservesItsRepository(t *testing.T) {
	g := setup(t)
	// the plan "spare" backs up to the cloud; the repository "spare" is local
	fr := fakeRestic{where: map[string]string{"spare": "/mnt/media/restic"}}
	g.r.Restic = fr
	for _, q := range []Request{{Task: "restic-check", Pool: "spare"}, {Task: "restic-unlock", Pool: "spare"}} {
		j, err := g.submitReviewed(q)
		if err != nil {
			t.Fatal(err)
		}
		if len(j.Disks) != 1 || j.Disks[0] != "repository /mnt/media/restic" {
			t.Errorf("%s reserves %q", q.Task, j.Disks)
		}
	}
	j, err := g.r.SubmitRestore(context.Background(), RestoreJob{Repository: "spare", Snapshot: "a41f9c02", Mount: "/NASPool",
		Paths: []string{"/NASPool/x"}, Into: map[string]string{"/NASPool/x": "/NASPool"}}, "admin")
	if err != nil || len(j.Disks) != 1 || j.Disks[0] != "repository /mnt/media/restic" {
		t.Errorf("restore reserves %q %v", j.Disks, err)
	}
}

// repoRig is a job on repository offsite (Phase 14) whose units the fake
// host knows.
func repoRig(t *testing.T, fr fakeRestic, q Request) (*rig, *Job) {
	t.Helper()
	g := setup(t)
	g.r.Restic = fr
	for _, step := range []string{"unlock", "check", "fullcheck"} {
		u := sys.JobUnit(1, step)
		g.f.Commands["systemd-run "+strings.Join(sys.JobUnitArgsEnv(u, "Packrat job 1: "+step+" · offsite", "/etc/packrat/secrets/restic-offsite.env", resticCmd("offsite")), " ")] = ""
		g.f.Commands["systemctl show "+u+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
		g.f.Commands["journalctl -u "+u+" -o cat --no-pager -n 2000"] = "restic-summary.txt"
		g.f.Commands["systemctl stop "+u] = ""
		g.f.Commands["systemctl reset-failed "+u] = ""
	}
	q.Pool = "offsite"
	j, err := g.submitReviewed(q)
	if err != nil {
		t.Fatal(err)
	}
	return g, j
}

// Phase 14: a full check removes stale locks, then reads all the data;
// on an append-only server it doesn't unlock.
func TestResticFullCheck(t *testing.T) {
	g, j := repoRig(t, fakeRestic{}, Request{Task: "restic-check", Full: true})
	if j.Kind != "restic-check" || j.Title != "Full check · offsite" || j.Params["full"] != "1" || j.Pool != "restic-repo-offsite" {
		t.Fatalf("queued = %+v", j)
	}
	g.f.Commands["journalctl -u "+sys.JobUnit(1, "unlock")+" -o cat --no-pager -n 2000"] = "restic-unlock.txt"
	g.tick(t, "")
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.Step != "fullcheck" {
		t.Fatalf("after unlock = %+v", j)
	}
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Result != "The repository is fine (all the data read); removed 1 stale lock first" {
		t.Errorf("done = %s %q %q", j.State, j.Result, j.Log)
	}

	g, j = repoRig(t, fakeRestic{appendOnly: map[string]bool{"offsite": true}}, Request{Task: "restic-check"})
	g.tick(t, "")
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || g.launched(sys.JobUnit(1, "unlock")) || j.Result != "The repository is fine (5% of the data read)" {
		t.Errorf("append-only = %s %q, unlocked %v", j.State, j.Result, g.launched(sys.JobUnit(1, "unlock")))
	}
}

// Phase 14: a check that finds problems points to the repair steps; one
// that can't start on a lock says who holds it.
func TestResticCheckProblems(t *testing.T) {
	g, j := repoRig(t, fakeRestic{}, Request{Task: "restic-check"})
	g.f.Commands["systemctl show "+sys.JobUnit(1, "check")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-1.txt"
	g.tick(t, "")
	g.tick(t, "")
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Failed || !strings.Contains(j.Result, "When a check finds problems") {
		t.Errorf("problems = %s %q", j.State, j.Result)
	}
}

// Phase 14: Unlock removes stale locks and says who still holds one.
func TestResticUnlockJob(t *testing.T) {
	g, j := repoRig(t, fakeRestic{}, Request{Task: "restic-unlock"})
	if j.Kind != "restic-unlock" || j.Title != "Unlock · offsite" {
		t.Fatalf("queued = %+v", j)
	}
	g.f.Commands["journalctl -u "+sys.JobUnit(1, "unlock")+" -o cat --no-pager -n 2000"] = "restic-unlock.txt"
	g.tick(t, "")
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Outcome != "ok" || j.Result != "Removed 1 stale lock" || g.launched(sys.JobUnit(1, "check")) {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}

	g, j = repoRig(t, fakeRestic{holders: []string{"restic on laptop (robin, PID 4182, exclusive, refreshed 17 Dec 09:14)"}}, Request{Task: "restic-unlock"})
	g.tick(t, "")
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Outcome != "warn" || !strings.HasPrefix(j.Result, "No stale locks to remove; still locked by restic on laptop (robin, PID 4182") {
		t.Errorf("live lock = %s %s %q", j.State, j.Outcome, j.Result)
	}

	g = setup(t)
	g.r.Restic = fakeRestic{appendOnly: map[string]bool{"offsite": true}}
	if _, err := g.r.Submit(context.Background(), Request{Task: "restic-unlock", Pool: "offsite"}, "admin"); err == nil {
		t.Error("unlocked an append-only repository")
	}
	if _, err := g.r.Submit(context.Background(), Request{Task: "scrub", Pool: "tank", Full: true}, "admin"); err == nil {
		t.Error("full on a scrub")
	}
}

// Phase 14: forget that fails on a lock says who holds it.
func TestResticForgetLocked(t *testing.T) {
	g, j := resticRig(t, fakeRestic{holders: []string{"restic on laptop (robin, PID 4182, exclusive, refreshed 17 Dec 09:14)"}})
	g.f.Commands["systemctl show "+sys.JobUnit(1, "backup")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	g.f.Commands["systemctl show "+sys.JobUnit(1, "unlock")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "")
	g.f.Commands["systemctl show "+sys.JobUnit(1, "forget")+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-11.txt"
	g.tick(t, "")
	if j, _ = g.r.Get(j.ID); j.State != Done || j.Outcome != "warn" || !strings.Contains(j.Result, "removing old snapshots failed (exit 11): the repository is locked by restic on laptop") {
		t.Errorf("done = %s %s %q", j.State, j.Outcome, j.Result)
	}
}

// #382: a staging folder that can't be made (something is already at its
// path) fails the restore and is left alone: only a folder the job made is
// removed.
func TestResticRestoreStageTaken(t *testing.T) {
	g := setup(t)
	g.r.Restic = fakeRestic{}
	f := g.f
	f.StageErr = fmt.Errorf("the staging folder /NASPool/.packrat-restore/job-1 %w", sys.ErrStageTaken)
	j, err := g.r.SubmitRestore(context.Background(), RestoreJob{Repository: "offsite", Snapshot: "a41f9c02", Mount: "/NASPool",
		Paths: []string{"/NASPool/family/2024/Christmas"}, Into: map[string]string{"/NASPool/family/2024/Christmas": "/NASPool/family/2024"}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	g.tick(t, "")
	j, _ = g.r.Get(j.ID)
	if j.State != Failed || !strings.Contains(j.Result, "is already there") || len(f.Unstaged) != 0 || j.Params["stage"] != "" {
		t.Fatalf("job %+v, unstaged %q", j, f.Unstaged)
	}
	if slices.ContainsFunc(f.Calls, func(c string) bool { return strings.Contains(c, "-restore.service") }) {
		t.Error("restic ran")
	}
}

// submitReviewed runs a request the way the UI and pkr do: with the
// revision of the review.
func (g *rig) submitReviewed(q Request) (*Job, error) {
	j, err := g.r.Prepare(context.Background(), q)
	if err != nil {
		return nil, err
	}
	q.Revision = j.Revision
	return g.r.Submit(context.Background(), q, "admin")
}

// snapRev is a snapshot plan whose settings a test changes.
type snapRev struct {
	snapAt
	rev *string
}

func (s snapRev) Commands(string, time.Time) (string, []string, string, error) {
	return "Snapshots", nil, *s.rev, nil
}

// #388: a manual run is what was reviewed. A plan or repository edited
// between the review and the run, or no review at all, is refused before
// anything is queued; an unchanged one runs.
func TestManualRunsAreReviewed(t *testing.T) {
	ctx := context.Background()
	for _, q := range []Request{{Task: "restic"}, {Task: "restic-check"}, {Task: "restic-check", Full: true}, {Task: "restic-unlock"}, {Task: "replication"}, {Task: "snapshot"}} {
		q.Pool = "offsite"
		g := setup(t)
		rev, plans := "r1", map[string]string{"offsite": "r1"}
		g.r.Restic, g.r.Replication, g.r.Snapshots = fakeRestic{rev: plans, repoRev: &rev}, fakeRepl{rev: plans}, snapRev{rev: &rev}
		refused := func(why string) {
			t.Helper()
			if _, err := g.r.Submit(ctx, q, "admin"); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "needs a review") {
				t.Errorf("%s (full %v): %s: %v", q.Task, q.Full, why, err)
			}
			if active, _ := g.r.Store.Active(); len(active) != 0 {
				t.Errorf("%s: %s: queued", q.Task, why)
			}
		}
		refused("no revision")
		seen, err := g.r.Prepare(ctx, q)
		if err != nil || seen.Revision != "r1" {
			t.Fatalf("%s: %+v %v", q.Task, seen, err)
		}
		q.Revision = seen.Revision
		rev, plans["offsite"] = "r2", "r2"
		refused("edited since")
		rev, plans["offsite"] = "", ""
		q.Revision = ""
		refused("settings that can't be read")
		rev, plans["offsite"] = "r1", "r1"
		q.Revision = "r1"
		if j, err := g.r.Submit(ctx, q, "admin"); err != nil || j.State != Waiting {
			t.Errorf("%s: unchanged: %v", q.Task, err)
		}
	}
}

// A running array is listed by the name Packrat gave it; the check goes to
// the kernel's name, and either name starts it.
func TestCheckRenamedArray(t *testing.T) {
	for _, name := range []string{"fast", "md127"} {
		g := setup(t)
		if err := g.r.Config.SavePool(config.ManagedPool{ID: "mdadm-fast", Name: "fast", Engine: "mdadm", How: "created", UUID: "a:b", Maintenance: "packrat"}); err != nil {
			t.Fatal(err)
		}
		inv := must(g.r.Inventory(context.Background()))
		inv.Pools = append(inv.Pools, inventory.Pool{ID: "mdadm-md127", Name: "fast", Device: "md127", Engine: "mdadm", Imported: true, UUID: "a:b"})
		j, err := g.r.Submit(context.Background(), Request{Pool: name, Task: "check"}, "admin")
		if err != nil {
			t.Fatal(err)
		}
		if j.Params["md"] != "md127" || j.PoolName != "fast" || j.Commands[0] != "echo check > /sys/block/md127/md/sync_action" {
			t.Errorf("%s: %+v", name, j)
		}
	}
}

// wrote makes p a file of the rig holding v.
func (g *rig) wrote(t *testing.T, p, v string) {
	t.Helper()
	if g.f.Dir == "testdata" {
		g.f.Dir = t.TempDir()
	}
	name := strings.ReplaceAll(p, "/", "_")
	if err := os.WriteFile(filepath.Join(g.f.Dir, name), []byte(v+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.f.Files[p] = name
}

// An mdadm check that a restart, a lost disk or a rebuild cut short didn't
// pass (#491).
func TestCheckCutShort(t *testing.T) {
	const md, boot = "/sys/block/md127/md/", "/proc/sys/kernel/random/boot_id"
	for _, c := range []struct {
		name, action, boot, degraded string
		state                        string
	}{
		{"ended", "idle", "b1", "0", Done},
		{"restarted", "idle", "b2", "0", Failed},
		{"a disk dropped out", "idle", "b1", "1", Failed},
		{"rebuilding", "recover", "b1", "0", Failed},
		{"still checking", "check", "b1", "0", Running},
	} {
		g := setup(t)
		g.wrote(t, boot, "b1")
		g.wrote(t, md+"degraded", "0")
		g.wrote(t, md+"sync_action", "idle")
		g.wrote(t, md+"mismatch_cnt", "0")
		j := &Job{Kind: "check", State: Running, Params: map[string]string{"md": "md127"}}
		if err := g.r.start(context.Background(), j); err != nil {
			t.Fatal(err)
		}
		clear(g.f.Written) // the kernel's answer, not what was written
		g.wrote(t, boot, c.boot)
		g.wrote(t, md+"degraded", c.degraded)
		g.wrote(t, md+"sync_action", c.action)
		if err := g.r.pollMD(j); err != nil || j.State != c.state {
			t.Errorf("%s: %s %q %v", c.name, j.State, j.Result, err)
		}
	}
}

// A replaced mdadm disk is done only when the new one works in the array;
// else the step that takes the old one out never runs (#488).
func TestMDReplaceNeedsTheNewDisk(t *testing.T) {
	const md, id, old = "/sys/block/md127/md/", "/dev/disk/by-id/wwn-0xnew", "/dev/disk/by-id/wwn-0xold-part1"
	for _, c := range []struct {
		name, state, want string
		ok                bool
	}{
		{"copied", "in_sync", "", true},
		{"the new disk failed", "faulty", "state is faulty", false},
		{"never used", "spare", "state is spare", false},
		{"gone from the array", "", "isn't in the array", false},
	} {
		g := setup(t)
		g.wrote(t, md+"sync_action", "idle")
		g.wrote(t, "kname", "sdx")
		g.f.Commands["lsblk -dno KNAME "+id] = "kname"
		g.f.Commands["mdadm /dev/md/fast --remove failed"] = ""
		g.wrote(t, "kold", "sdi1")
		g.f.Commands["lsblk -dno KNAME "+old] = "kold"
		g.wrote(t, md+"dev-sdi1/state", "in_sync,want_replacement")
		if c.state != "" {
			g.wrote(t, md+"dev-sdx/state", c.state)
		}
		steps, _ := json.Marshal([]Step{{Kind: "md-wait", MD: "md127", Label: "Copying", Member: id, Old: old},
			{Kind: "run", Label: "Take the old disk out", Cmd: []string{"mdadm", "/dev/md/fast", "--remove", "failed"}}})
		j := &Job{Kind: "disk", State: Running, Params: map[string]string{"at": "0", "md-seen": "1", "steps": string(steps)}}
		for range 2 {
			if j.State != Running {
				break
			}
			if err := g.r.diskPoll(context.Background(), j); err != nil {
				t.Fatal(err)
			}
		}
		removed := slices.ContainsFunc(g.f.Calls, func(s string) bool { return strings.HasPrefix(s, "mdadm ") })
		// after a failure the kernel must not start another copy by itself
		if kept := slices.Contains(g.f.Calls, "sys "+md+"dev-sdi1/state=-want_replacement"); kept == c.ok {
			t.Errorf("%s: the old disk's mark taken back: %v", c.name, kept)
		}
		if removed != c.ok || (j.State == Done) != c.ok || !strings.Contains(j.Result, c.want) {
			t.Errorf("%s: %s %q, old disk taken out: %v", c.name, j.State, j.Result, removed)
		}
	}
}

// A Btrfs scrub that ran already is followed, not reported as not started (#491).
func TestBtrfsScrubFollowed(t *testing.T) {
	g := setup(t)
	const start = "btrfs scrub start /mnt/fast"
	g.f.Commands[start], g.f.Exit, g.f.Stderr = "", map[string]int{start: 1}, map[string]string{start: "ERROR: scrub is already running."}
	g.f.Commands["btrfs scrub status /mnt/fast"] = "btrfs-scrub-running.txt"
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC) // long after the fixture's
	j := &Job{Kind: "scrub", Engine: "btrfs", State: Running, Started: &at, Polls: 9, Params: map[string]string{"mount": "/mnt/fast"}}
	if err := g.r.start(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	if err := g.r.pollBtrfsScrub(context.Background(), j); err != nil || j.State != Running || j.ProgressText == "" {
		t.Errorf("%s %q %q %v", j.State, j.Result, j.ProgressText, err)
	}
}

// The desktop's widget gets no history (#497).
func TestListNoHistory(t *testing.T) {
	g := setup(t)
	at := g.now
	if err := g.r.Store.Save(&Job{Kind: "scrub", Title: "old", State: Done, Finished: &at}); err != nil {
		t.Fatal(err)
	}
	all, brief := must(g.r.List(context.Background(), "", "", 0)), must(g.r.List(context.Background(), "", "", NoHistory))
	if len(all.History) != 1 || brief.History == nil || len(brief.History) != 0 || len(brief.Next) != len(all.Next) {
		t.Errorf("history = %d, brief %v", len(all.History), brief.History)
	}
}
