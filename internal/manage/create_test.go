package manage

import (
	"context"
	"errors"
	"os"
	"packrat/internal/jobs"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

const tb = int64(1e12)

func builderSetup(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Files: map[string]string{"/etc/fstab": "fstab", "/etc/mdadm.conf": "empty"}, Commands: map[string]string{},
		OK: []string{"wipefs ", "sgdisk ", "udevadm ", "zpool create", "mdadm --create", "mkfs.", "mkdir ", "mount ", "mergerfs ", "systemctl ", "dracut ", "modprobe "}}
	id := func(n string) string { return "/dev/disk/by-id/wwn-0x5000dec0de0000" + n }
	inv := &inventory.Inventory{CollectedAt: time.Unix(1e9, 0),
		Disks: []disks.Disk{
			{Name: "sda", ByID: id("00"), System: true, SizeBytes: tb, Usage: &disks.Usage{Pool: "system", Engine: "system"}},
			{Name: "sdb", ByID: id("51"), Serial: "S51", SizeBytes: 18 * tb},
			{Name: "sdc", ByID: id("52"), Serial: "S52", SizeBytes: 18 * tb},
			{Name: "sdd", ByID: id("53"), Serial: "S53", SizeBytes: 16 * tb},
			{Name: "sde", ByID: id("54"), Serial: "S54", SizeBytes: 16 * tb},
			{Name: "sdh", ByID: id("55"), Serial: "ZA1B2C3D", SizeBytes: 8 * tb, Partitions: []disks.Partition{
				{Name: "sdh1", ByID: id("55") + "-part1", FSType: "ext4", Label: "backup", FSUsed: 2.1e12}}},
			{Name: "sdi", ByID: id("56"), Serial: "S56", SizeBytes: 4 * tb, Usage: &disks.Usage{Pool: "tank", Engine: "zfs", Role: "mirror"}},
			{Name: "sdj", ByID: id("57"), Serial: "S57", SizeBytes: 4 * tb, Partitions: []disks.Partition{
				{Name: "sdj1", ByID: id("57") + "-part1", FSType: "xfs", Mountpoints: []string{"/srv/x"}}}},
			{Name: "sdk", ByID: "", Serial: "S58", SizeBytes: 4 * tb},
		},
		Pools: []inventory.Pool{{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true}}}
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()},
		Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Platform:  platform.Info{Family: platform.FamilyEL},
		Now:       func() time.Time { return time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC) }}
	return m, f
}

func TestBuilderDisks(t *testing.T) {
	m, _ := builderSetup(t)
	b, err := m.BuilderDisks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range b.Disks {
		got[d.Name] = d.State + "|" + d.Reason + d.Old + "|" + d.Confirm
	}
	want := map[string]string{
		"sda": "in-use|holds the system|",
		"sdb": "blank||",
		"sdh": "old|ext4 “backup”, 1.9 TiB used|ZA1B2C3D",
		"sdi": "in-use|in pool tank (mirror)|",
		"sdj": "in-use|mounted at /srv/x|",
		"sdk": "in-use|has no stable /dev/disk/by-id name|",
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %q, want %q", k, got[k], w)
		}
	}
	if b.SnapRAID != "" {
		t.Errorf("SnapRAID blocked: %s", b.SnapRAID)
	}
}

func TestCreateRefuses(t *testing.T) {
	m, _ := builderSetup(t)
	cases := []struct {
		o    Options
		want string
	}{
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdi"}, Layout: "mirror"}, "in pool tank"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdj"}, Layout: "mirror"}, "mounted at /srv/x"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sda"}, Layout: "mirror"}, "holds the system"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdh"}, Layout: "mirror"}, "type its serial, ZA1B2C3D"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdh"}, Layout: "mirror", Wipe: map[string]string{"sdh": "WRONG"}}, "type its serial"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdc"}, Layout: "mirror", Wipe: map[string]string{"sdd": "S53"}}, "not one of the pool's disks"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdb"}, Layout: "mirror"}, "listed twice"},
		{Options{Engine: "zfs", Pool: "tank", Disks: []string{"sdb", "sdc"}, Layout: "mirror"}, "already a pool named tank"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdc", "sdd"}, Layout: "raidz2"}, "at least 4 disks"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdc"}, Layout: "stripe"}, "unknown ZFS layout"},
		{Options{Engine: "zfs", Pool: "../x", Disks: []string{"sdb", "sdc"}}, "not a valid pool name"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdc"}, Layout: "mirror", Passphrase: "short"}, "8 to 512"},
		{Options{Engine: "mdadm", Pool: "fast2", Disks: []string{"sdb", "sdc"}, Layout: "raid1", Mount: "/etc"}, "mount point"},
		{Options{Engine: "snapraid", Pool: "media2", Disks: []string{"sdb"}, Parity: 1}, "at least 2 disks"},
		{Options{Engine: "snapraid", Pool: "averyverylongname", Disks: []string{"sdb", "sdc"}}, "at most 12"},
		{Options{Engine: "zfs", Pool: "tank2", Disks: []string{"sdb", "sdd"}, Layout: "mirror"}, "same size"},
		{Options{Engine: "snapraid", Pool: "media2", Disks: []string{"sdb", "sdc"}, MinFree: "10T"}, "more than half of the smallest disk"},
		{Options{Engine: "lvm", Pool: "x", Disks: []string{"sdb", "sdc"}}, "unknown engine"},
		{Options{Engine: "btrfs", Pool: "x", Disks: []string{"sdb", "sdc"}}, "no Btrfs module"},
	}
	for _, c := range cases {
		c.o.Action = "create"
		_, err := m.Plan(context.Background(), c.o)
		if err == nil || !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: err = %v, want %q", c.o, err, c.want)
		}
	}
}

func TestCreateZFSWithOldDisk(t *testing.T) {
	m, f := builderSetup(t)
	inv, _ := m.Inventory(context.Background())
	inv.Disks[5].SizeBytes = 18 * tb // sdh: the same size as sdb and sdc
	o := Options{Action: "create", Engine: "zfs", Pool: "tank2", Layout: "raidz1", Disks: []string{"sdb", "sdc", "sdh"},
		Wipe: map[string]string{"sdh": "za1b2c3d"}, Passphrase: "correct horse battery"}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	id := "/dev/disk/by-id/wwn-0x5000dec0de0000"
	want := strings.Join([]string{
		// every picked disk is checked before the first erase (#83)
		"wipefs --no-act -q -a " + id + "51",
		"wipefs --no-act -q -a " + id + "52",
		"wipefs --no-act -q -a " + id + "55",
		"wipefs -a " + id + "55-part1",
		"wipefs -a " + id + "55",
		"sgdisk --zap-all " + id + "55",
		"udevadm settle",
		"zpool create -o ashift=12 -O compression=lz4 -O xattr=sa -O acltype=posixacl -O atime=off -O encryption=on -O keyformat=passphrase -O keylocation=prompt -m /mnt/zfs tank2 raidz1 " + id + "51 " + id + "52 " + id + "55",
		"~ " + m.Store.Dir + "/pools.toml",
	}, "\n")
	if got := strings.Join(runLines(pl), "\n"); got != want {
		t.Errorf("ops:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(pl.Text, "correct horse") {
		t.Error("the passphrase is in the plan text")
	}
	if pl.Pkr != "pkr pool create tank2 --engine zfs --layout raidz1 --encrypt passphrase --disks sdb,sdc,sdh --wipe sdh=ZA1B2C3D" {
		t.Errorf("pkr = %s", pl.Pkr)
	}
	if hasWarning(pl, "differ in size") || !hasWarning(pl, "Wipes the old data on sdh") {
		t.Errorf("warnings = %v", pl.Warnings)
	}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	var zc string
	for k := range f.Stdin {
		if strings.HasPrefix(k, "zpool create") {
			zc = f.Stdin[k]
		}
	}
	if zc != "correct horse battery\n" {
		t.Errorf("passphrase on stdin = %q", zc)
	}
	ps, _ := m.Store.Pools()
	if len(ps) != 1 || ps[0].Name != "tank2" || ps[0].How != "created" || ps[0].By != "admin" || ps[0].Maintenance != "packrat" {
		t.Errorf("record = %+v", ps)
	}
	// The plan is the same when it is planned again (the revision holds).
	pl2, err2 := m.Plan(context.Background(), Options{Action: "create", Engine: "zfs", Pool: "tank3", Layout: "mirror", Disks: []string{"sdd", "sde"}})
	pl3, _ := m.Plan(context.Background(), Options{Action: "create", Engine: "zfs", Pool: "tank3", Layout: "mirror", Disks: []string{"sdd", "sde"}})
	if err2 != nil || pl2.Revision != pl3.Revision {
		t.Error("revision changes between plans")
	}
}

func TestCreateBtrfs(t *testing.T) {
	m, f := builderSetup(t)
	f.Files["/proc/filesystems"] = "proc-filesystems"
	o := Options{Action: "create", Engine: "btrfs", Pool: "vault", Layout: "raid1", Disks: []string{"sdb", "sdd", "sde"}}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(runLines(pl), "\n")
	if !strings.HasPrefix(got, "modprobe btrfs\n") {
		t.Errorf("the module must load before any disk is touched (#135):\n%s", got)
	}
	for _, w := range []string{
		"sgdisk -n1:0:0 -t1:8300 /dev/disk/by-id/wwn-0x5000dec0de000051",
		"mkfs.btrfs -q -U " + pl.Record.UUID + " -L vault -d raid1 -m raid1 /dev/disk/by-id/wwn-0x5000dec0de000051-part1 /dev/disk/by-id/wwn-0x5000dec0de000053-part1 /dev/disk/by-id/wwn-0x5000dec0de000054-part1",
		"mkdir -p /mnt/btrfs", "~ /etc/fstab", "systemctl daemon-reload", "systemctl start mnt-btrfs.mount",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
	if pl.Record.ID != "btrfs-vault" || pl.Pkr != "pkr pool create vault --engine btrfs --layout raid1 --disks sdb,sdd,sde" {
		t.Errorf("record %s, pkr %q", pl.Record.ID, pl.Pkr)
	}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	if !strings.Contains(f.Written["/etc/fstab"], "UUID="+pl.Record.UUID+" /mnt/btrfs btrfs compress=zstd:1,noatime,nofail 0 0") {
		t.Errorf("fstab: %q", f.Written["/etc/fstab"])
	}
	// one disk: single with dup metadata; RAID5/6 and too few disks refused
	pl, err = m.Plan(context.Background(), Options{Action: "create", Engine: "btrfs", Pool: "one", Disks: []string{"sdb"}, Compression: "off"})
	if err != nil || !strings.Contains(strings.Join(runLines(pl), "\n"), "-d single -m dup") || len(pl.Warnings) == 0 {
		t.Errorf("single: %v %v", err, pl)
	}
	for _, c := range []struct {
		o    Options
		want string
	}{
		{Options{Layout: "raid5", Disks: []string{"sdb", "sdc", "sdd"}}, "can lose data"},
		{Options{Layout: "raid1c3", Disks: []string{"sdb", "sdc"}}, "at least 3"},
		{Options{Layout: "raid1", Metadata: "raid1c3", Disks: []string{"sdb", "sdc"}}, "metadata raid1c3 needs at least 3"},
		{Options{Layout: "raid1", Metadata: "dup", Disks: []string{"sdb", "sdc"}}, "doesn't go with"},
		{Options{Layout: "raid1", Compression: "gzip", Disks: []string{"sdb", "sdc"}}, "unknown compression"},
	} {
		c.o.Action, c.o.Engine, c.o.Pool = "create", "btrfs", "v2"
		if _, err := m.Plan(context.Background(), c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.o, err, c.want)
		}
	}
}

func TestCreateMD(t *testing.T) {
	m, f := builderSetup(t)
	g := withJobs(t, m, f)
	o := Options{Action: "create", Engine: "mdadm", Pool: "fast2", Layout: "raid5", Disks: []string{"sdb", "sdc", "sdd"}}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(runLines(pl), "\n")
	for _, w := range []string{
		"mdadm --create /dev/md/fast2 --run --metadata=1.2 --level=5 --raid-devices=3 --chunk=512K --uuid=",
		"wipefs -a /dev/md/fast2\nmkfs.xfs -L fast2 /dev/md/fast2", "mkdir -p /mnt/mdadm", "mount /dev/md/fast2 /mnt/mdadm",
		"~ /etc/mdadm.conf", "~ /etc/fstab", "systemctl daemon-reload", "dracut -f",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	if j := g.finish(t, res.Plan.JobID); j.State != jobs.Done {
		t.Fatalf("job: %s %s\n%s", j.State, j.Result, strings.Join(j.Log, "\n"))
	}
	if f.Written["/etc/packrat/backup/etc_fstab.20261205-120000"] == "" || f.Written["/etc/packrat/backup/etc_mdadm.conf.20261205-120000"] != "" {
		t.Errorf("backups: fstab is backed up, the empty mdadm.conf isn't: %v", f.Written)
	}
	if !strings.Contains(f.Written["/etc/mdadm.conf"], "ARRAY /dev/md/fast2 metadata=1.2 UUID="+pl.Record.UUID) ||
		!strings.Contains(f.Written["/etc/fstab"], "/dev/md/fast2 /mnt/mdadm xfs defaults,nofail 0 0") {
		t.Errorf("files: %v", f.Written)
	}
}

func TestCreateSnapRAID(t *testing.T) {
	m, f := builderSetup(t)
	g := withJobs(t, m, f)
	o := Options{Action: "create", Engine: "snapraid", Pool: "media2", Parity: 1, Disks: []string{"sdd", "sdb", "sde"}}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(runLines(pl), "\n")
	id := "/dev/disk/by-id/wwn-0x5000dec0de0000"
	// sdb is the largest: parity, no reserved blocks.
	for _, w := range []string{
		"sgdisk -n1:0:0 -t1:8300 " + id + "51",
		"-L media2-p1 -m 0 -T largefile4 " + id + "51-part1",
		"-L media2-d1 " + id + "53-part1",
		"mount -t ext4 " + id + "51-part1 /mnt/disks/media2/parity1",
		"+ /mnt/disks/media2/d1:/mnt/disks/media2/d2 /mnt/snap mergerfs cache.files=off,category.create=epmfs,moveonenospc=true,minfreespace=20G,posix_acl=true,fsname=media2,nofail 0 0",
		"systemctl daemon-reload\nsystemctl start mnt-snap.mount\n~ ",
		"~ /etc/snapraid.conf", "+ parity /mnt/disks/media2/parity1/snapraid.parity", "+ data d2 /mnt/disks/media2/d2/",
		"+ content /var/snapraid/media2.content",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
	if strings.Contains(got, "snapraid sync") {
		t.Error("the first sync is a maintenance job, not part of the plan")
	}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	if j := g.finish(t, res.Plan.JobID); j.State != jobs.Done {
		t.Fatalf("job: %s %s\n%s", j.State, j.Result, strings.Join(j.Log, "\n"))
	}
	ps, _ := m.Store.Pools()
	if len(ps) != 1 || len(ps[0].Disks) != 3 || ps[0].Disks[0].Label != "parity disk" || ps[0].ParityReadOnly {
		t.Errorf("record = %+v", ps)
	}
	if !strings.Contains(f.Written["/etc/fstab"], id+"53-part1 /mnt/disks/media2/d1 ext4 defaults,nofail 0 0") {
		t.Errorf("fstab:\n%s", f.Written["/etc/fstab"])
	}
	// One SnapRAID array per system.
	f.Written["/etc/snapraid.conf"] = "parity /x\n"
	if _, err := m.Plan(context.Background(), Options{Action: "create", Engine: "snapraid", Pool: "media3", Disks: []string{"sdc", "sdh"}, Wipe: map[string]string{"sdh": "ZA1B2C3D"}}); err == nil || !strings.Contains(err.Error(), "one array per system") {
		t.Errorf("second array: %v", err)
	}
}

func TestCreateSnapRAIDStaleContent(t *testing.T) {
	m, f := builderSetup(t)
	// An old content file with the new pool's name is never overwritten.
	f.Files["/var/snapraid/media9.content"] = "empty"
	if _, err := m.Plan(context.Background(), Options{Action: "create", Engine: "snapraid", Pool: "media9", Disks: []string{"sdc", "sdd"}}); err == nil || !strings.Contains(err.Error(), "old SnapRAID content file") {
		t.Errorf("stale content file: %v", err)
	}
}

func TestCreateFailureSummary(t *testing.T) {
	m, f := builderSetup(t)
	f.Exit = map[string]int{}
	o := Options{Action: "create", Engine: "mdadm", Pool: "fast2", Layout: "raid1", Disks: []string{"sdb", "sdh"}, Wipe: map[string]string{"sdh": "ZA1B2C3D"}}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range pl.Ops {
		if op.Kind == "run" && op.Cmd[0] == "mdadm" {
			f.Commands[strings.Join(op.Cmd, " ")] = ""
			f.Exit[strings.Join(op.Cmd, " ")] = 1
		}
	}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	if !strings.Contains(res.Summary, "disk steps above already took effect") || strings.Contains(res.Summary, "keep") {
		t.Errorf("summary = %s", res.Summary)
	}
	if ps, _ := m.Store.Pools(); len(ps) != 0 {
		t.Errorf("recorded after a failure: %+v", ps)
	}
}

func runLines(pl *Plan) []string {
	var out []string
	for _, op := range pl.Ops {
		if op.Kind == "job" {
			for _, st := range op.Steps {
				for _, l := range strings.Split(st.Text(), "\n") {
					out = append(out, strings.TrimSpace(l))
				}
			}
		} else if op.Kind == "run" {
			out = append(out, strings.Join(op.Cmd, " "))
		} else {
			out = append(out, "~ "+op.Path)
			for _, d := range op.Diff {
				out = append(out, d)
			}
		}
	}
	// The ZFS test compares exactly: keep diff lines out of it there.
	if pl.Engine == "zfs" {
		var k []string
		for _, l := range out {
			if !strings.HasPrefix(l, "+") && !strings.HasPrefix(l, " ") {
				k = append(k, l)
			}
		}
		return k
	}
	return out
}

func hasWarning(pl *Plan, s string) bool {
	for _, w := range pl.Warnings {
		if strings.Contains(w, s) {
			return true
		}
	}
	return false
}

// Disks that are somebody's are never offered as "old" (#83, #86): LVM or
// LUKS built on them, a line in /etc/fstab while unmounted, anything with
// data while a storage engine couldn't be read. An empty partition table
// isn't blank.
func TestBuilderDisksInUse(t *testing.T) {
	m, f := builderSetup(t)
	ctx := context.Background()
	inv, _ := m.Inventory(ctx)
	id := func(n string) string { return "/dev/disk/by-id/wwn-0x5000dec0de0000" + n }
	inv.Disks = append(inv.Disks,
		disks.Disk{Name: "sdm", ByID: id("60"), Serial: "S60", SizeBytes: 4 * tb, Holders: []string{"vg-data (lvm, mounted at /data)"}, Partitions: []disks.Partition{
			{Name: "sdm1", ByID: id("60") + "-part1", FSType: "ext4"}, {Name: "sdm2", ByID: id("60") + "-part2", FSType: "LVM2_member"}}},
		disks.Disk{Name: "sdn", ByID: id("61"), Serial: "S61", SizeBytes: 4 * tb, Partitions: []disks.Partition{
			{Name: "sdn1", ByID: id("61") + "-part1", FSType: "xfs", UUID: "aaaaaaaa-0000-4000-8000-000000000001"}}},
		disks.Disk{Name: "sdo", ByID: id("62"), Serial: "S62", SizeBytes: 4 * tb, PTType: "dos"})
	f.Dir = t.TempDir()
	os.WriteFile(f.Dir+"/fstab", []byte("UUID=AAAAAAAA-0000-4000-8000-000000000001 /mnt/data/disk1 xfs defaults,nofail 0 0\n"), 0o644)
	os.WriteFile(f.Dir+"/empty", nil, 0o644)
	state := func() map[string]string {
		b, err := m.BuilderDisks(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, d := range b.Disks {
			got[d.Name] = d.State + "|" + d.Reason + d.Old
		}
		return got
	}
	got := state()
	for k, w := range map[string]string{
		"sdm": "in-use|holds vg-data (lvm, mounted at /data)",
		"sdn": "in-use|listed in /etc/fstab (/mnt/data/disk1): remove that line first if the disk is free",
		"sdo": "old|an empty MBR partition table",
		"sdh": "old|ext4 “backup”, 1.9 TiB used",
	} {
		if got[k] != w {
			t.Errorf("%s = %q, want %q", k, got[k], w)
		}
	}
	if _, err := m.Plan(ctx, Options{Action: "create", Engine: "mdadm", Pool: "x", Layout: "raid1", Disks: []string{"sdb", "sdn"}, Wipe: map[string]string{"sdn": "S61"}}); !errors.Is(err, ErrInput) {
		t.Errorf("a disk in fstab was planned: %v", err)
	}
	// A failed detector blocks the disks its engine could own (#83), and
	// only those (#135): an ext4 disk can't be a ZFS member, but it could
	// be a SnapRAID data disk; an empty partition table could be anyone's.
	inv.Warnings = []string{"ZFS: zpool: exit status 1"}
	if got := state(); got["sdh"] != "old|ext4 “backup”, 1.9 TiB used" || !strings.HasPrefix(got["sdo"], "in-use|has old data") || got["sdb"] != "blank|" {
		t.Errorf("with ZFS unread: sdh=%q sdo=%q sdb=%q", got["sdh"], got["sdo"], got["sdb"])
	}
	inv.Warnings = []string{"SnapRAID: snapraid.conf: permission denied"}
	if got := state(); !strings.HasPrefix(got["sdh"], "in-use|has old data") {
		t.Errorf("with SnapRAID unread: sdh=%q", got["sdh"])
	}
	inv.Warnings = []string{"something new: failed"}
	if got := state(); !strings.HasPrefix(got["sdh"], "in-use|has old data") {
		t.Errorf("an unknown warning: sdh=%q", got["sdh"])
	}
}

// A missing tool stops the plan before anything is wiped (#84).
func TestCreateMissingTool(t *testing.T) {
	m, f := builderSetup(t)
	f.Missing = map[string]bool{"zpool": true}
	_, err := m.Plan(context.Background(), Options{Action: "create", Engine: "zfs", Pool: "tank2", Layout: "mirror", Disks: []string{"sdb", "sdc"}})
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "zpool isn't installed") {
		t.Errorf("plan without zpool: %v", err)
	}
}

// A SnapRAID create that fails partway is taken back, so it can be run
// again: disks unmounted, snapraid.conf and fstab as before (#84, #85).
func TestCreateSnapRAIDFailureCanRetry(t *testing.T) {
	m, f := builderSetup(t)
	g := withJobs(t, m, f)
	f.Exit = map[string]int{}
	f.OK = append(f.OK, "umount ")
	ctx := context.Background()
	o := Options{Action: "create", Engine: "snapraid", Pool: "media2", Disks: []string{"sdb", "sdc", "sdd"}, Parity: 1}
	pl, err := m.Plan(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	f.Commands["systemctl start mnt-snap.mount"] = ""
	f.Exit["systemctl start mnt-snap.mount"] = 1
	o.Revision = pl.Revision
	res, err := m.Apply(ctx, o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	job := g.finish(t, res.Plan.JobID)
	if job.State != jobs.Failed {
		t.Fatalf("job: %s %s", job.State, job.Result)
	}
	if c, ok := f.Written["/etc/snapraid.conf"]; ok && strings.TrimSpace(c) != "" {
		t.Errorf("snapraid.conf kept:\n%s", c)
	}
	if c := f.Written["/etc/fstab"]; strings.Contains(c, "media2") {
		t.Errorf("fstab kept its new lines:\n%s", c)
	}
	umounts := 0
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "umount /mnt/") {
			umounts++
		}
	}
	if umounts != 3 {
		t.Errorf("unmounted %d disks, want 3: %q", umounts, f.Calls)
	}
	if strings.Contains(job.Result, "adopt it") || !strings.Contains(job.Result, "create the pool again") {
		t.Errorf("result = %s", job.Result)
	}
	if b, _ := m.BuilderDisks(ctx); b.SnapRAID != "" {
		t.Errorf("a retry is blocked: %s", b.SnapRAID)
	}
}

// When an array came up and a later step fails, the summary names the
// files that keep their new lines (#85).
func TestCreateFailureNamesKeptFiles(t *testing.T) {
	m, f := builderSetup(t)
	g := withJobs(t, m, f)
	g.failUnit = "dracut -f"
	o := Options{Action: "create", Engine: "mdadm", Pool: "fast2", Layout: "raid1", Disks: []string{"sdb", "sdc"}}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	job := g.finish(t, res.Plan.JobID)
	if job.State != jobs.Failed || !strings.Contains(job.Result, "/etc/fstab") || !strings.Contains(job.Result, "mdadm.conf") || !strings.Contains(job.Result, "adopt it") {
		t.Errorf("result = %s %s", job.State, job.Result)
	}
	if !strings.Contains(f.Written["/etc/fstab"], "/dev/md/fast2") {
		t.Error("the array is up, but fstab lost its line")
	}
}

// #103: a new pool never mounts where something already is: a ZFS dataset
// mounted without fstab, an unmounted dataset's mount point, any live
// mount, or a folder with files in it.
func TestCreateRefusesTakenMountPoints(t *testing.T) {
	m, f := builderSetup(t)
	f.Commands["findmnt -rn -o TARGET,SOURCE"] = "findmnt-targets.txt"
	f.Commands["zfs list -H -t filesystem -o name,mountpoint"] = "zfs-mountpoints.txt"
	if f.Globs == nil {
		f.Globs = map[string][]string{}
	}
	f.Globs["/srv/stuff/*"] = []string{"/srv/stuff/a.txt"}
	ctx := context.Background()
	for mount, want := range map[string]string{
		"/srv/files":  "NASPool/files",
		"/srv/old":    "ZFS dataset NASPool/old",
		"/mnt/backup": "mounted at /mnt/backup",
		"/srv/stuff":  "already has files",
	} {
		o := Options{Action: "create", Engine: "mdadm", Pool: "fast2", Layout: "raid1", Disks: []string{"sdb", "sdc"}, Mount: mount}
		_, err := m.Plan(ctx, o)
		if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", mount, err)
		}
	}
	// the default /mnt/mdadm is free
	if _, err := m.Plan(ctx, Options{Action: "create", Engine: "mdadm", Pool: "fast2", Layout: "raid1", Disks: []string{"sdb", "sdc"}}); err != nil {
		t.Errorf("a free mount point: %v", err)
	}
	// ZFS and SnapRAID check theirs too
	if _, err := m.Plan(ctx, Options{Action: "create", Engine: "zfs", Pool: "z", Layout: "mirror", Disks: []string{"sdb", "sdc"}, Mount: "/srv/files"}); err == nil {
		t.Error("ZFS pool over a dataset's mount point")
	}
	if _, err := m.Plan(ctx, Options{Action: "create", Engine: "snapraid", Pool: "s", Disks: []string{"sdb", "sdc"}, Mount: "/mnt/backup"}); err == nil {
		t.Error("SnapRAID pool over a live mount")
	}
}

func TestDefaultMountTaken(t *testing.T) {
	m, f := setup(t)
	ctx := context.Background()
	if got := m.defaultMount(ctx, "snapraid", "media2"); got != "/mnt/snap" {
		t.Errorf("free: %s", got)
	}
	f.Globs["/mnt/snap/*"] = []string{"/mnt/snap/movies"}
	if got := m.defaultMount(ctx, "snapraid", "media2"); got != "/mnt/snap-media2" {
		t.Errorf("taken: %s", got)
	}
}

func TestMissingErrNamesTheTool(t *testing.T) {
	err := missingErr([]string{"sgdisk", "mkfs.btrfs"}, "the pool can't be made")
	if !strings.Contains(err.Error(), "install gdisk, btrfs under System › Storage tools, or with pkr system tools install gdisk,btrfs") {
		t.Error(err)
	}
	ops := []Op{{Kind: "run", Cmd: []string{"sgdisk", "-n1:0:0"}}, {Kind: "run", Steps: []jobs.Step{{Cmd: []string{"env", "rsync", "-aHAX"}}}}, {Kind: "run", Cmd: []string{"udevadm", "settle"}}}
	if got := strings.Join(opTools(ops), ","); got != "sgdisk,rsync" {
		t.Error(got)
	}
}

// #135: kernel/fs/btrfs can exist without its module (AlmaLinux: the
// folder comes with kernel-modules-core, btrfs.ko with kernel-modules).
func TestBtrfsModuleCheck(t *testing.T) {
	m, f := builderSetup(t)
	f.Files["/proc/sys/kernel/osrelease"] = "osrelease"
	k := "/lib/modules/6.12.0-264.24.1.el10_3.x86_64"
	f.ModTimes = map[string]time.Time{k + "/kernel/fs/btrfs": time.Unix(1, 0)}
	if why := m.btrfsMissing(); !strings.Contains(why, "kernel-modules-6.12.0-264.24.1.el10_3.x86_64") {
		t.Errorf("folder without its module: %q", why)
	}
	if _, err := m.Plan(context.Background(), Options{Action: "create", Engine: "btrfs", Pool: "vault", Disks: []string{"sdb", "sdc"}}); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Errorf("create without the module: %v", err)
	}
	f.Globs = map[string][]string{k + "/kernel/fs/btrfs/btrfs.ko*": {k + "/kernel/fs/btrfs/btrfs.ko.xz"}}
	if why := m.btrfsMissing(); why != "" {
		t.Errorf("module file there: %q", why)
	}
	f.Globs, f.ModTimes = nil, nil
	if why := m.btrfsMissing(); !strings.Contains(why, "no Btrfs module") {
		t.Errorf("no folder (Rocky): %q", why)
	}
}

// #135: a Btrfs create that fails before its pool is mounted takes the
// new filesystem off the disks, so nothing is left to import.
func TestCreateBtrfsTakenBack(t *testing.T) {
	m, f := builderSetup(t)
	f.Files["/proc/filesystems"] = "proc-filesystems"
	o := Options{Action: "create", Engine: "btrfs", Pool: "vault", Disks: []string{"sdb", "sdc"}}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	unit := "systemctl start mnt-btrfs.mount"
	f.Commands[unit] = ""
	f.Exit = map[string]int{unit: 1}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || res.OK {
		t.Fatalf("expected a failure: %v %+v", err, res)
	}
	undone := ""
	for _, l := range res.Undone {
		undone += l.Op + "\n"
	}
	for _, w := range []string{"wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000051-part1", "wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000052\n", "restore /etc/fstab", "udevadm settle"} {
		if !strings.Contains(undone, w) {
			t.Errorf("missing %q in undone:\n%s", w, undone)
		}
	}
	if !strings.Contains(res.Summary, "taken off the disks again") {
		t.Errorf("summary: %s", res.Summary)
	}
	if ps, _ := m.Store.Pools(); len(ps) != 0 {
		t.Errorf("recorded: %+v", ps)
	}
}

// #135: on a kernel without Btrfs (Rocky), an unmounted Btrfs filesystem
// can never be a pool here, so its disks are old disks (typed serial),
// not "in pool vault" forever. Where Btrfs works, they stay in use: the
// pool can be imported (and destroyed) instead.
func TestBuilderDeadBtrfs(t *testing.T) {
	m, f := builderSetup(t)
	inv, _ := m.Inventory(context.Background())
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "btrfs-vault", Name: "vault", Engine: "btrfs", Imported: false,
		Members: []inventory.Member{{Disk: "sdb", Device: "/dev/sdb1", Role: "member"}}})
	for i := range inv.Disks {
		if inv.Disks[i].Name == "sdb" {
			inv.Disks[i].Usage = &disks.Usage{Pool: "vault", Engine: "btrfs", Role: "member"}
			inv.Disks[i].Partitions = []disks.Partition{{Name: "sdb1", ByID: inv.Disks[i].ByID + "-part1", FSType: "btrfs", Label: "vault"}}
		}
	}
	state := func() BuilderDisk {
		b, err := m.BuilderDisks(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range b.Disks {
			if d.Name == "sdb" {
				return d
			}
		}
		t.Fatal("no sdb")
		return BuilderDisk{}
	}
	// Btrfs works here: import it instead
	f.Files["/proc/filesystems"] = "proc-filesystems"
	if d := state(); d.State != "in-use" {
		t.Errorf("Btrfs available: %+v", d)
	}
	// Rocky: no Btrfs module in this kernel
	delete(f.Files, "/proc/filesystems")
	f.Files["/proc/sys/kernel/osrelease"] = "osrelease"
	f.Files["/etc/os-release"] = "os-release-rocky"
	if d := state(); d.State != "old" || !strings.Contains(d.Old, "btrfs “vault”") || d.Confirm != "S51" {
		t.Errorf("Rocky: %+v", d)
	}
	// and with ZFS unreadable (its module not loaded), as on the owner's
	// host: a btrfs disk still isn't ZFS's
	inv.Warnings = []string{"ZFS: zpool: exit status 1: Failed to initialize the libzfs library."}
	if d := state(); d.State != "old" {
		t.Errorf("Rocky, ZFS unread: %+v", d)
	}
}

// An /etc/fstab Packrat can't read could mount a disk at boot: disks with
// partitions count as in use then. With no /etc/fstab at all, nothing in
// it mounts anything (#165).
func TestBuilderDisksFstabUnreadable(t *testing.T) {
	m, f := builderSetup(t)
	ctx := context.Background()
	state := func() map[string]string {
		b, err := m.BuilderDisks(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, d := range b.Disks {
			got[d.Name] = d.State + "|" + d.Reason + d.Old
		}
		return got
	}
	f.Dir = t.TempDir()
	os.Mkdir(f.Dir+"/fstab", 0o755) // reading it fails, and not because it's missing
	got := state()
	if !strings.HasPrefix(got["sdh"], "in-use|/etc/fstab can't be read") {
		t.Errorf("sdh with fstab unreadable = %q", got["sdh"])
	}
	if got["sdb"] != "blank|" {
		t.Errorf("sdb (no partitions) = %q", got["sdb"])
	}
	delete(f.Files, "/etc/fstab")
	if got := state(); got["sdh"] != "old|ext4 “backup”, 1.9 TiB used" {
		t.Errorf("sdh with no fstab = %q", got["sdh"])
	}
}
