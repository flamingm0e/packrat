package manage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

// sdb is blank; sdh has an ext4 "Old Backup" with files; sdg an old md
// member; sdm is a single disk mounted at /mnt/disk/photos (Other).
func singleSetup(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Files: map[string]string{"/etc/fstab": "fstab"}, Commands: map[string]string{},
		OK: []string{"wipefs ", "sgdisk ", "udevadm ", "mkfs.", "mkdir ", "mount ", "umount ", "systemctl ", "dnf "}}
	f.Commands["findmnt -rn -o TARGET,SOURCE"] = "findmnt-photos.txt"
	id := func(n string) string { return "/dev/disk/by-id/wwn-0x5000dec0de0000" + n }
	inv := &inventory.Inventory{CollectedAt: time.Unix(1e9, 0),
		Disks: []disks.Disk{
			{Name: "sda", ByID: id("00"), System: true, SizeBytes: tb, Usage: &disks.Usage{Pool: "system", Engine: "system"}},
			{Name: "sdb", ByID: id("51"), Serial: "S51", SizeBytes: 2 * tb},
			{Name: "sdg", ByID: id("59"), Serial: "S59", SizeBytes: 2 * tb, Partitions: []disks.Partition{{Name: "sdg", FSType: "linux_raid_member"}}},
			{Name: "sdh", ByID: id("55"), Serial: "ZA1B2C3D", SizeBytes: 2 * tb, Partitions: []disks.Partition{
				{Name: "sdh1", ByID: id("55") + "-part1", FSType: "ext4", Label: "Old Backup", UUID: "3f9a1c2e-0000-4000-8000-000000000001", FSUsed: 1.2e12}}},
			{Name: "sdi", ByID: id("56"), Serial: "S56", SizeBytes: 4 * tb, Usage: &disks.Usage{Pool: "tank", Engine: "zfs", Role: "mirror"}},
			{Name: "sdm", ByID: id("60"), Serial: "S60", SizeBytes: 2 * tb, Usage: &disks.Usage{Pool: "/mnt/disk/photos", Engine: "filesystem", Role: "xfs"},
				Partitions: []disks.Partition{{Name: "sdm1", ByID: id("60") + "-part1", FSType: "xfs", PartUUID: "6f1e0d2c-0000-4000-8000-000000000060", Mountpoints: []string{"/mnt/disk/photos"}}}},
		},
		Pools: []inventory.Pool{{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true}}}
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()},
		Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Platform:  platform.Info{Family: platform.FamilyEL},
		Now:       func() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) }}
	return m, f
}

func cmds(pl *Plan) []string {
	var out []string
	for _, op := range pl.Ops {
		if op.Kind == "run" {
			out = append(out, strings.Join(op.Cmd, " "))
		}
	}
	return out
}

func allowedOps(t *testing.T, pl *Plan) {
	t.Helper()
	for _, op := range pl.Ops {
		switch op.Kind {
		case "run":
			if err := sys.AllowedWrite(op.Cmd[0], op.Cmd[1:]); err != nil {
				t.Errorf("allowlist: %v", err)
			}
		case "file":
			if err := sys.AllowedFile(op.Path); err != nil && !strings.HasPrefix(op.Path, "/etc/packrat/") {
				t.Errorf("file: %v", err)
			}
		}
	}
}

func TestMountDisk(t *testing.T) {
	m, f := singleSetup(t)
	ctx := context.Background()
	o := Options{Action: "mount-disk", Disks: []string{"sdh"}, Persist: true}
	pl, err := m.Plan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(cmds(pl), "\n")
	if got != "mkdir -p /mnt/disk/old-backup\nsystemctl daemon-reload\nmount /mnt/disk/old-backup" {
		t.Errorf("commands:\n%s", got)
	}
	var fstab string
	for _, op := range pl.Ops {
		if op.Path == "/etc/fstab" {
			fstab = op.Diff[0]
		}
	}
	if fstab != "+ UUID=3f9a1c2e-0000-4000-8000-000000000001 /mnt/disk/old-backup ext4 defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service 0 0" {
		t.Errorf("fstab: %s", fstab)
	}
	allowedOps(t, pl)
	if !strings.Contains(pl.Text, "mount /mnt/disk/old-backup") {
		t.Errorf("text = %q", pl.Text)
	}
	if pl.Pkr != "pkr disk mount sdh --mount /mnt/disk/old-backup" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	// only until restart, read-only: mounted by its by-id name, no fstab
	pl, _ = m.Plan(ctx, Options{Action: "mount-disk", Disks: []string{"sdh"}, ReadOnly: true, Mount: "/mnt/old"})
	if got := strings.Join(cmds(pl), "\n"); got != "mkdir -p /mnt/old\nmount -o ro,noload -t ext4 /dev/disk/by-id/wwn-0x5000dec0de000055-part1 /mnt/old" {
		t.Errorf("once:\n%s", got)
	}
	allowedOps(t, pl)
	for _, bad := range []Options{
		{Action: "mount-disk", Disks: []string{"sdb"}},                            // nothing on it
		{Action: "mount-disk", Disks: []string{"sdg"}},                            // an md member
		{Action: "mount-disk", Disks: []string{"sdi"}},                            // in a pool
		{Action: "mount-disk", Disks: []string{"sda"}},                            // the system
		{Action: "mount-disk", Disks: []string{"sdm"}},                            // mounted already
		{Action: "mount-disk", Disks: []string{"sdh"}, Mount: "/etc/x"},           // not under /mnt
		{Action: "mount-disk", Disks: []string{"sdh"}, Mount: "/mnt/disk/photos"}, // taken
	} {
		if _, err := m.Plan(ctx, bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	_ = f
}

func TestFormatDisk(t *testing.T) {
	m, f := singleSetup(t)
	ctx := context.Background()
	pl, err := m.Plan(ctx, Options{Action: "format-disk", Disks: []string{"sdb"}, Pool: "scratch"})
	if err != nil {
		t.Fatal(err)
	}
	id := "/dev/disk/by-id/wwn-0x5000dec0de000051"
	guid := fsUUID("single", id, "scratch")
	want := []string{
		"wipefs --no-act -q -a " + id,
		"sgdisk -n1:0:0 -t1:8300 -u1:" + guid + " " + id,
		"udevadm settle",
		"mkfs.xfs -L scratch " + id + "-part1",
		"mkdir -p /mnt/disk/scratch",
		"systemctl daemon-reload",
		"mount /mnt/disk/scratch",
	}
	if got := strings.Join(cmds(pl), "\n"); got != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s", got)
	}
	allowedOps(t, pl)
	if len(pl.Warnings) != 1 || pl.Pkr != "pkr disk format sdb --name scratch --fs xfs" {
		t.Errorf("plan: %+v %s", pl.Warnings, pl.Pkr)
	}
	// exFAT: installs exfatprogs first, basic-data partition type
	pl, _ = m.Plan(ctx, Options{Action: "format-disk", Disks: []string{"sdb"}, Pool: "travel", FS: "exfat"})
	got := strings.Join(cmds(pl), "\n")
	if !strings.HasPrefix(got, "dnf install -y exfatprogs") || !strings.Contains(got, "-t1:0700") || !strings.Contains(got, "mkfs.exfat -L travel") {
		t.Errorf("exfat:\n%s", got)
	}
	allowedOps(t, pl)
	// exfatprogs there already: nothing to install
	f.ModTimes = map[string]time.Time{"/usr/sbin/mkfs.exfat": time.Now()}
	if pl, _ = m.Plan(ctx, Options{Action: "format-disk", Disks: []string{"sdb"}, Pool: "travel", FS: "exfat"}); strings.Contains(strings.Join(cmds(pl), "\n"), "dnf") {
		t.Errorf("installs exfatprogs again: %v", cmds(pl))
	}
	// an old disk: only with its serial typed
	if _, err := m.Plan(ctx, Options{Action: "format-disk", Disks: []string{"sdh"}, Pool: "x"}); !errors.Is(err, ErrInput) {
		t.Errorf("old disk without its serial: %v", err)
	}
	pl, err = m.Plan(ctx, Options{Action: "format-disk", Disks: []string{"sdh"}, Pool: "x", FS: "ext4", Wipe: map[string]string{"sdh": "za1b2c3d"}})
	if err != nil || !strings.Contains(strings.Join(cmds(pl), "\n"), "wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000055-part1") {
		t.Errorf("old disk: %v %v", err, cmds(pl))
	}
	allowedOps(t, pl)
	for _, bad := range []Options{
		{Action: "format-disk", Disks: []string{"sdb"}, Pool: "bad name"},
		{Action: "format-disk", Disks: []string{"sdb"}, Pool: "x", FS: "ntfs"},
		{Action: "format-disk", Disks: []string{"sdi"}, Pool: "x"},
		{Action: "format-disk", Disks: []string{"sdm"}, Pool: "x"},
	} {
		if _, err := m.Plan(ctx, bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestUnmountDisk(t *testing.T) {
	m, f := singleSetup(t)
	ctx := context.Background()
	f.Files["/etc/fstab"] = "fstab-photos"
	pl, err := m.Plan(ctx, Options{Action: "unmount-disk", Pool: "/mnt/disk/photos"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cmds(pl), "\n"); got != "umount /mnt/disk/photos\nsystemctl daemon-reload" {
		t.Errorf("commands:\n%s", got)
	}
	var diff []string
	for _, op := range pl.Ops {
		if op.Path == "/etc/fstab" {
			diff = op.Diff
			if strings.Contains(op.after, "/mnt/disk/photos") || !strings.Contains(op.after, "/boot") {
				t.Errorf("fstab after:\n%s", op.after)
			}
		}
	}
	if len(diff) < 1 || !strings.HasPrefix(diff[0], "- PARTUUID=") {
		t.Errorf("diff = %v", diff)
	}
	allowedOps(t, pl)
	// #267: another filesystem's line for the same folder stays, with a
	// warning; only this disk's goes
	other := "UUID=99999999-0000-4000-8000-000000000000 /mnt/disk/photos ext4 noauto 0 0"
	cur, _ := f.ReadFile("/etc/fstab")
	if f.Written == nil {
		f.Written = map[string]string{}
	}
	f.Written["/etc/fstab"] = string(cur) + other + "\n"
	pl2, err := m.Plan(ctx, Options{Action: "unmount-disk", Pool: "/mnt/disk/photos"})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range pl2.Ops {
		if op.Path == "/etc/fstab" && (!strings.Contains(op.after, other) || strings.Contains(op.after, "PARTUUID=6f1e0d2c")) {
			t.Errorf("fstab after:\n%s", op.after)
		}
	}
	if len(pl2.Warnings) == 0 || !strings.Contains(pl2.Warnings[0], "something else") {
		t.Errorf("warnings = %q", pl2.Warnings)
	}
	if pl2.Revision == pl.Revision {
		t.Error("the review didn't change with fstab")
	}
	delete(f.Written, "/etc/fstab")
	// a share on it: not until it's gone
	m.Store.SaveShares(config.Shares{Shares: []config.Share{{Name: "photos", Path: "/mnt/disk/photos/2024"}}}) //nolint:errcheck
	if _, err := m.Plan(ctx, Options{Action: "unmount-disk", Pool: "/mnt/disk/photos"}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "photos") {
		t.Errorf("with a share: %v", err)
	}
	if _, err := m.Plan(ctx, Options{Action: "unmount-disk", Pool: "/mnt/nothing"}); !errors.Is(err, ErrInput) {
		t.Errorf("nothing there: %v", err)
	}
}

func TestDiskName(t *testing.T) {
	for in, want := range map[string]string{"Old Backup": "old-backup", "": "sdh", "USB.Disk_2": "usb-disk_2", "ÄÖ": "sdh"} {
		if got := diskName(in, "sdh"); got != want {
			t.Errorf("%q = %q", in, got)
		}
	}
}

func TestSingleReservations(t *testing.T) {
	m, f := singleSetup(t)
	ctx := context.Background()
	inv, _ := m.Inventory(ctx)
	d := &inv.Disks[3]
	part := &d.Partitions[0]
	part.PartUUID = fsUUID("single", d.ByID, "old")
	q := Options{Action: "mount-disk", Disks: []string{"sdh"}, Persist: true}
	for _, prefix := range []string{"PARTUUID=", "/dev/disk/by-partuuid/"} {
		f.Written = map[string]string{"/etc/fstab": prefix + part.PartUUID + " /mnt/disk/old ext4 defaults,nofail 0 0\n"}
		if _, err := m.Plan(ctx, q); err == nil {
			t.Fatal("mounted reserved partition")
		}
		if _, err := m.Plan(ctx, Options{Action: "format-disk", Disks: q.Disks, Pool: "new", Wipe: map[string]string{"sdh": d.Serial}}); err == nil {
			t.Fatal("formatted reserved disk")
		}
	}
	f.Written = nil
	clone := *d
	clone.Name = "sdz"
	clone.ByID += "-clone"
	clone.Partitions = []disks.Partition{*part}
	clone.Partitions[0].ByID = clone.ByID + "-part1"
	clone.Partitions[0].Name = "sdz1"
	inv.Disks = append(inv.Disks, clone)
	if _, err := m.Plan(ctx, q); err == nil {
		t.Fatal("an ambiguous mount at boot")
	}
	q.Persist = false
	if _, err := m.Plan(ctx, q); err != nil {
		t.Fatal(err)
	}
}

func TestSingleFormatTools(t *testing.T) {
	ctx := context.Background()
	for _, tool := range []string{"mkfs.xfs", "sgdisk", "wipefs", "udevadm", "mkfs.exfat"} {
		m, f := singleSetup(t)
		f.Missing = map[string]bool{tool: true}
		q := Options{Action: "format-disk", Disks: []string{"sdh"}, Pool: "new", Wipe: map[string]string{"sdh": "ZA1B2C3D"}}
		if tool == "mkfs.exfat" {
			q.FS = "exfat"
		}
		pl, err := m.Plan(ctx, q)
		if err == nil {
			q.Revision = pl.Revision
			_, err = m.Apply(ctx, q, "admin")
		}
		if err == nil || !strings.Contains(err.Error(), tool) {
			t.Errorf("%s: %v", tool, err)
		}
	}
}

// #248: read-only never replays a journal (plain ro does, writing to the
// disk): norecovery for XFS, noload for ext3/ext4.
func TestReadOnlyOpts(t *testing.T) {
	for fs, want := range map[string]string{
		"xfs":   "defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service,ro,norecovery",
		"ext4":  "defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service,ro,noload",
		"ext3":  "defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service,ro,noload",
		"ext2":  "defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service,ro",
		"exfat": "defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service,umask=0022,ro",
	} {
		if got := mountOpts(fs, true); got != want {
			t.Errorf("mountOpts(%s, ro) = %q, want %q", fs, got, want)
		}
	}
	if got := mountOpts("xfs", false); strings.Contains(got, "ro") {
		t.Errorf("read-write: %q", got)
	}
}

func TestUnmountSyncDependency(t *testing.T) {
	m, _ := singleSetup(t)
	j := config.RsyncJob{Name: "photos", Enabled: true, Local: "/mnt/disk/photos/sub", Direction: "push", Every: "hourly", Delete: true, Remote: config.Remote{Kind: "daemon", Host: "backup-02", Module: "photos"}}
	if err := m.Store.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{j}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Plan(context.Background(), Options{Action: "unmount-disk", Pool: "/mnt/disk/photos"}); err == nil || !strings.Contains(err.Error(), "sync job photos") {
		t.Fatal(err)
	}
}

// Not while a stack Packrat manages keeps its folder on the disk.
func TestUnmountUnderAStack(t *testing.T) {
	m, _ := singleSetup(t)
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "jelly", Dir: "/mnt/disk/photos/jelly"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Plan(context.Background(), Options{Action: "unmount-disk", Pool: "/mnt/disk/photos"}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "the stack jelly") {
		t.Errorf("unmount under a stack: %v", err)
	}
}

func TestFstabUUIDAliases(t *testing.T) {
	if got := fstabMount(`/dev/disk/by-label/Old\x20Backup /mnt/archive ext4 noauto 0 0`, disks.Disk{}, disks.Partition{Label: "Old Backup"}); got != "/mnt/archive" {
		t.Fatal(got)
	}
	p := disks.Partition{UUID: "abc", Label: "archive"}
	for _, src := range []string{"UUID=abc", "/dev/disk/by-uuid/abc", "LABEL=archive", "/dev/disk/by-label/archive"} {
		if got := fstabMount(src+" /mnt/archive ext4 noauto 0 0", disks.Disk{}, p); got != "/mnt/archive" {
			t.Fatal(src, got)
		}
	}
}

// The first blink of a bay light installs ledmon; on Debian without a BMC
// openipmi's service, which comes with it, is turned off after that.
func TestLocateTurnsOpenIPMIOff(t *testing.T) {
	for _, had := range []bool{false, true} {
		m, f := singleSetup(t)
		m.Platform = platform.Info{ID: "debian", Family: platform.FamilyDebian}
		f.Missing = map[string]bool{"ledctl": true}
		f.OK = append(f.OK, "env ")
		f.ModTimes = map[string]time.Time{"/sys/firmware/dmi/entries/1-0": time.Unix(1, 0)}
		if had {
			f.ModTimes["/etc/init.d/openipmi"] = time.Unix(1, 0)
		}
		m.Locate(context.Background(), "sdb", true) // ledctl stays missing here
		calls := strings.Join(f.Calls, "\n")
		inst, off := strings.Index(calls, "apt-get install -y ledmon"), strings.Index(calls, "systemctl disable openipmi")
		if inst < 0 || (off > inst) == had {
			t.Errorf("openipmi there before: %v, calls:\n%s", had, calls)
		}
	}
}

// Not while a restic plan backs the disk up, or keeps its repository on
// it (#393); a plan that's off doesn't stop it, unless it's running.
func TestUnmountResticDependency(t *testing.T) {
	b2 := config.Repo{Kind: "b2", Bucket: "x"}
	for _, c := range []struct {
		name, source string
		repo         config.Repo
		on           bool
		busy         string
		refused      bool
	}{
		{"the mount root", "/mnt/disk/photos", b2, true, "", true},
		{"a folder on it", "/mnt/disk/photos/2024", b2, true, "", true},
		{"a folder around it", "/mnt/disk", b2, true, "", true},
		{"a lookalike", "/mnt/disk/photos-old", b2, true, "", false},
		{"off", "/mnt/disk/photos", b2, false, "", false},
		{"off, still running", "/mnt/disk/photos", b2, false, "restic-p", true},
		{"its repository", "/tank/docs", config.Repo{Kind: "local", Path: "/mnt/disk/photos/restic"}, true, "", true},
		{"a check of its repository", "/tank/docs", config.Repo{Kind: "local", Path: "/mnt/disk/photos/restic"}, false, "restic-repo-r", true},
	} {
		m, _ := singleSetup(t)
		m.Busy = func(id string) (string, error) {
			if id == c.busy {
				return "a job", nil
			}
			return "", nil
		}
		if err := m.Store.SaveBackups(config.Backups{Repos: []config.ResticRepo{{Name: "r", Repo: c.repo}},
			Restic: []config.ResticPlan{{Name: "p", Sources: []string{c.source}, Repository: "r", Every: "hourly", Enabled: c.on, Keep: config.Keep{Frequent: 1}}}}); err != nil {
			t.Fatal(err)
		}
		_, err := m.Plan(context.Background(), Options{Action: "unmount-disk", Pool: "/mnt/disk/photos"})
		if (err != nil) != c.refused || (err != nil && (!errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "restic"))) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
