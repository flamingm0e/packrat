package jobs

import (
	"context"
	"strings"
	"testing"

	"packrat/internal/config"
	"packrat/internal/sys"
)

func TestDiskJob(t *testing.T) {
	g := setup(t)
	g.f.Files["/etc/fstab"] = "fstab"
	g.f.OK = append(g.f.OK, "systemd-run ", "setfattr ", "umount ", "mount ", "systemctl daemon-reload", "systemctl reset-failed", "journalctl ")
	if err := g.r.Config.SavePool(config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "imported", Maintenance: "packrat",
		Disks: []config.PoolDisk{{Label: "data disk d1", Dir: "/mnt/disk1", UUID: "old-uuid"}}}); err != nil {
		t.Fatal(err)
	}
	cur, _ := g.f.ReadFile("/etc/fstab")
	oldLine := strings.Split(strings.TrimSpace(string(cur)), "\n")[0]
	steps := []Step{
		{Kind: "unit", Label: "Copying d1 (first pass), it's long", Cmd: []string{"env", "rsync", "-aHAX", "--info=progress2", "/mnt/disk1/", "/mnt/.new-disk1/"}},
		{Kind: "run", Label: "Unmount", Cmd: []string{"umount", "/mnt/disk1"}},
		{Kind: "fstab", Label: "fstab", Old: oldLine, New: "/dev/disk/by-id/wwn-0x9-part1 /mnt/disk1 ext4 defaults,nofail 0 0"},
		{Kind: "record", Label: "record", Pool: "snapraid-media", Dir: "/mnt/disk1", Old: "old-uuid", New: "new-uuid"},
	}
	j, err := g.r.SubmitDiskJob(context.Background(), DiskJob{Task: "replace-disk", Pool: "snapraid-media", PoolName: "media", Engine: "snapraid", Title: "Replace a disk · media", Disks: []string{"sda"}, Steps: steps}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	unit := sys.JobUnit(j.ID, "diska")
	g.f.Commands["systemctl show "+unit+" -p ActiveState,SubState,ExecMainStatus"] = "unit-running.txt"
	g.tick(t, "2026-12-04 12:00")
	j, _ = g.r.Get(j.ID)
	if j.State != Running || j.Unit != unit {
		t.Fatalf("after start: %s %s %v", j.State, j.Unit, j.Log)
	}
	g.f.Commands["systemctl show "+unit+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-0.txt"
	g.tick(t, "2026-12-04 12:01")
	j, _ = g.r.Get(j.ID)
	if j.State != Done {
		t.Fatalf("job: %s %s %v", j.State, j.Result, j.Log)
	}
	fst := g.f.Written["/etc/fstab"]
	if !strings.Contains(fst, "wwn-0x9-part1 /mnt/disk1 ext4") || strings.Contains(fst, oldLine) {
		t.Errorf("fstab:\n%s", fst)
	}
	ps, _ := g.r.Config.Pools()
	for _, p := range ps {
		if p.ID == "snapraid-media" && p.Disks[0].UUID != "new-uuid" {
			t.Errorf("record: %+v", p.Disks)
		}
	}
	// A failing unit stops the job before the later steps.
	j2, _ := g.r.SubmitDiskJob(context.Background(), DiskJob{Task: "replace-disk", Pool: "snapraid-media", PoolName: "media", Engine: "snapraid", Title: "x", Disks: []string{"sda"},
		Steps: []Step{steps[0], {Kind: "run", Label: "never", Cmd: []string{"umount", "/mnt/never"}}}}, "admin")
	u2 := sys.JobUnit(j2.ID, "diska")
	g.f.Commands["systemctl show "+u2+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-2.txt"
	g.tick(t, "2026-12-04 12:02")
	g.tick(t, "2026-12-04 12:03")
	j2, _ = g.r.Get(j2.ID)
	if j2.State != Failed || !strings.Contains(j2.Result, "Copying d1 (first pass), it's long failed (exit 2)") {
		t.Errorf("failed job: %s %s", j2.State, j2.Result)
	}
	for _, c := range g.f.Calls {
		if strings.Contains(c, "/mnt/never") {
			t.Error("a step after the failure ran")
		}
	}
}

// A quick step that fails after a followed one ends the job there, once
// (#88); files vanishing during the first copy pass don't fail it (#89).
func TestDiskJobLaterStepFails(t *testing.T) {
	g := setup(t)
	g.f.OK = append(g.f.OK, "systemd-run ", "systemctl reset-failed", "journalctl ")
	first := Step{Kind: "unit", Label: "Copying d1 (first pass)", Cmd: []string{"env", "rsync", "-aHAX", "--info=progress2", "/mnt/disk1/", "/mnt/.new-disk1/"}}
	job := func(steps ...Step) *Job {
		j, err := g.r.SubmitDiskJob(context.Background(), DiskJob{Task: "replace-disk", Pool: "snapraid-media", PoolName: "media", Engine: "snapraid", Title: "x", Disks: []string{"sda"}, Steps: steps}, "admin")
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	show := func(j *Job, fixture string) {
		g.f.Commands["systemctl show "+sys.JobUnit(j.ID, "diska")+" -p ActiveState,SubState,ExecMainStatus"] = fixture
	}
	j := job(first, Step{Kind: "run", Label: "Unmount the old disk", Cmd: []string{"umount", "/mnt/disk1"}})
	g.f.Commands["umount /mnt/disk1"] = ""
	g.f.Exit = map[string]int{"umount /mnt/disk1": 32}
	show(j, "unit-exited-24.txt") // files vanished: goes on to the next step
	for _, at := range []string{"12:00", "12:01", "12:02", "12:03"} {
		g.tick(t, "2026-12-04 "+at)
	}
	j, _ = g.r.Get(j.ID)
	if j.State != Failed || !strings.Contains(j.Result, "Unmount the old disk") || !strings.Contains(j.Result, "the steps after it didn't run") {
		t.Errorf("job: %s %q", j.State, j.Result)
	}
	n := 0
	for _, c := range g.f.Calls {
		if c == "umount /mnt/disk1" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("umount ran %d times, want once", n)
	}
	if !strings.Contains(strings.Join(j.Log, "\n"), "rsync exit 24") {
		t.Errorf("no note about the vanished files: %+v", j.Log)
	}

	// a real copy failure says where the new disk is still mounted
	j2 := job(first)
	show(j2, "unit-exited-2.txt")
	g.tick(t, "2026-12-04 12:10")
	g.tick(t, "2026-12-04 12:11")
	j2, _ = g.r.Get(j2.ID)
	if j2.State != Failed || !strings.Contains(j2.Result, "umount /mnt/.new-disk1") {
		t.Errorf("failed copy: %s %q", j2.State, j2.Result)
	}
}

// #135: a failed unit step's result carries the command's last line, so
// the job list says why ("Module btrfs not found …"), not just "exit 1".
func TestDiskJobFailureSaysWhy(t *testing.T) {
	g := setup(t)
	g.f.OK = append(g.f.OK, "systemd-run ", "systemctl reset-failed")
	j, err := g.r.SubmitDiskJob(context.Background(), DiskJob{Task: "install-tools", Title: "Install btrfs-progs",
		Disks: []string{"system packages"}, Steps: []Step{{Kind: "unit", Label: "btrfs-progs: load the module", Cmd: []string{"modprobe", "btrfs"}}}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	unit := sys.JobUnit(j.ID, "diska")
	g.f.Commands["systemctl show "+unit+" -p ActiveState,SubState,ExecMainStatus"] = "unit-exited-1.txt"
	g.f.Commands["journalctl -u "+unit+" -o cat --no-pager -n 2000"] = "modprobe-not-found.txt"
	for _, at := range []string{"12:00", "12:01", "12:02"} {
		g.tick(t, "2026-12-04 "+at)
	}
	j, _ = g.r.Get(j.ID)
	if j.State != Failed || !strings.Contains(j.Result, "load the module failed (exit 1): modprobe: FATAL: Module btrfs not found") {
		t.Errorf("job: %s %q", j.State, j.Result)
	}
}
