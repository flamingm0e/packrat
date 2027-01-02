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
	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

func poolDiskSetup(t *testing.T) (*Manager, *sys.Fake, *[]jobs.DiskJob) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata/pooldisks", Files: map[string]string{"/etc/fstab": "fstab", "/etc/snapraid.conf": "snapraid.conf", "/etc/mdadm.conf": "../empty"},
		Commands: map[string]string{"findmnt -n -o FSTYPE /srv/fast": "xfs"},
		OK:       []string{"wipefs ", "sgdisk ", "udevadm ", "zpool ", "mdadm ", "mkfs.", "mkdir ", "mount ", "umount ", "setfattr ", "systemctl "}}
	id := func(n string) string { return "/dev/disk/by-id/wwn-0x5000dec0de0000" + n }
	d := func(name, n string, tb int64, extra ...disks.Partition) disks.Disk {
		return disks.Disk{Name: name, ByID: id(n), Serial: "S" + n, SizeBytes: tb * 1e12, Partitions: extra}
	}
	use := func(dk disks.Disk, pool, eng, role string) disks.Disk {
		dk.Usage = &disks.Usage{Pool: pool, Engine: eng, Role: role}
		return dk
	}
	inv := &inventory.Inventory{CollectedAt: time.Unix(1e9, 0),
		Disks: []disks.Disk{
			use(d("sda", "21", 12), "tank", "zfs", "mirror"), use(d("sdb", "22", 12), "tank", "zfs", "mirror"),
			use(d("sdc", "23", 12), "tank", "zfs", "mirror"), use(d("sdd", "24", 12), "tank", "zfs", "mirror"),
			use(d("sde", "31", 4), "fast", "mdadm", "member"), use(d("sdf", "32", 4), "fast", "mdadm", "member"), use(d("sdg", "33", 4), "fast", "mdadm", "member"),
			use(d("sdh", "01", 8), "media", "snapraid", "data"), use(d("sdi", "02", 8), "media", "snapraid", "data"), use(d("sdj", "11", 10), "media", "snapraid", "parity"),
			d("sdp", "51", 12), d("sdq", "52", 12), d("sdr", "53", 4), d("sds", "54", 8), d("sdt", "55", 18),
		},
		Pools: []inventory.Pool{
			{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true, SizeBytes: 24e12, Layout: "2 × mirror · 4 disks", Members: []inventory.Member{
				{Disk: "sda", Device: id("21") + "-part1", Role: "mirror", Group: "mirror-0", State: "ONLINE"}, {Disk: "sdb", Device: id("22") + "-part1", Role: "mirror", Group: "mirror-0", State: "ONLINE"},
				{Disk: "sdc", Device: id("23") + "-part1", Role: "mirror", Group: "mirror-1", State: "ONLINE"}, {Disk: "sdd", Device: id("24") + "-part1", Role: "mirror", Group: "mirror-1", State: "ONLINE"}}},
			{ID: "mdadm-md127", Name: "fast", Device: "md127", Engine: "mdadm", Imported: true, UUID: "aa:bb:cc:dd", SizeBytes: 8e12, Layout: "RAID5 · 3 disks", Mountpoint: "/srv/fast", Members: []inventory.Member{
				{Disk: "sde", Device: "sde", Role: "member", State: "active"}, {Disk: "sdf", Device: "sdf", Role: "member", State: "active"}, {Disk: "sdg", Device: "sdg", Role: "member", State: "active"}}},
			{ID: "snapraid-media", Name: "media", Engine: "snapraid", Imported: true, Mountpoint: "/mnt/media", SizeBytes: 16e12, Layout: "2 data + 1 parity", Members: []inventory.Member{
				{Disk: "sdh", Device: "/mnt/data/disk1/", Role: "data", Group: "d1", State: "mounted"}, {Disk: "sdi", Device: "/mnt/data/disk2/", Role: "data", Group: "d2", State: "mounted"},
				{Disk: "sdj", Device: "/mnt/parity/1-parity/snapraid.parity", Role: "parity", Group: "parity", State: "mounted"}}},
		}}
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()},
		Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Platform:  platform.Info{Family: platform.FamilyEL},
		Now:       func() time.Time { return time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC) }}
	for _, r := range []config.ManagedPool{
		{ID: "zfs-tank", Name: "tank", Engine: "zfs", How: "adopted", Maintenance: "packrat"},
		{ID: "mdadm-fast", Name: "fast", Engine: "mdadm", How: "created", UUID: "aa:bb:cc:dd", Mount: "/srv/fast", Maintenance: "packrat"},
		{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "adopted", Maintenance: "packrat", Disks: []config.PoolDisk{
			{Label: "data disk d1", Dir: "/mnt/data/disk1", UUID: "u1"}, {Label: "data disk d2", Dir: "/mnt/data/disk2", UUID: "u2"}, {Label: "parity disk", Dir: "/mnt/parity/1-parity", UUID: "u3"}}},
	} {
		if err := m.Store.SavePool(r); err != nil {
			t.Fatal(err)
		}
	}
	var queued []jobs.DiskJob
	m.Queue = func(_ context.Context, d jobs.DiskJob, _ string) (int64, error) {
		queued = append(queued, d)
		return int64(40 + len(queued)), nil
	}
	return m, f, &queued
}

func applyOK(t *testing.T, m *Manager, o Options) *Plan {
	t.Helper()
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatalf("%s %s: %v", o.Action, o.Purpose, err)
	}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply %s: %v %+v", o.Purpose, err, res)
	}
	return pl
}

func TestPoolDisksPurposes(t *testing.T) {
	m, _, _ := poolDiskSetup(t)
	want := map[string]string{
		"tank":  "vdev:Another mirror:2: attach:Another copy in a mirror:1: spare:Hot spare:1: expand:Expand a raidz:1:tank has no raidz.",
		"fast":  "grow:Grow the array:1: spare:Spare:1: level:Change the RAID level:1:Not offered yet: a level change is a long reshape with its own risks. Do it from a terminal for now.",
		"media": "data:Data disk:1: parity:Parity disk:1:",
	}
	for pool, w := range want {
		pd, err := m.PoolDisks(context.Background(), pool)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, p := range pd.Purposes {
			got = append(got, p.Key+":"+p.Title+":"+string(rune('0'+p.Count))+":"+p.Off)
		}
		if strings.Join(got, " ") != w {
			t.Errorf("%s purposes:\n%s\nwant\n%s", pool, strings.Join(got, " "), w)
		}
	}
}

func TestAddDiskZFS(t *testing.T) {
	m, _, q := poolDiskSetup(t)
	pl := applyOK(t, m, Options{Action: "add-disk", Pool: "tank", Purpose: "vdev", Disks: []string{"sdp", "sdq"}})
	if !strings.Contains(pl.Text, "zpool add tank mirror /dev/disk/by-id/wwn-0x5000dec0de000051 /dev/disk/by-id/wwn-0x5000dec0de000052") || len(*q) != 0 {
		t.Errorf("vdev plan:\n%s", pl.Text)
	}
	pl = applyOK(t, m, Options{Action: "add-disk", Pool: "tank", Purpose: "attach", Disks: []string{"sdp"}})
	if !strings.Contains(pl.Text, "zpool attach tank /dev/disk/by-id/wwn-0x5000dec0de000021-part1 /dev/disk/by-id/wwn-0x5000dec0de000051") || len(*q) != 1 || (*q)[0].Steps[0].Kind != "zpool-wait" {
		t.Errorf("attach plan:\n%s\njobs %+v", pl.Text, *q)
	}
	for _, c := range []struct {
		o    Options
		want string
	}{
		{Options{Purpose: "vdev", Disks: []string{"sdp"}}, "takes 2 disks"},
		{Options{Purpose: "vdev", Disks: []string{"sdp", "sdt"}}, "same size"},
		{Options{Purpose: "attach", Disks: []string{"sdr"}}, "too small"},
		{Options{Purpose: "expand", Disks: []string{"sdp"}}, "has no raidz"},
		{Options{Purpose: "spare", Disks: []string{"sda"}}, "in pool tank"},
	} {
		c.o.Action, c.o.Pool = "add-disk", "tank"
		if _, err := m.Plan(context.Background(), c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.o, err, c.want)
		}
	}
}

func TestAddDiskMD(t *testing.T) {
	m, _, q := poolDiskSetup(t)
	pl := applyOK(t, m, Options{Action: "add-disk", Pool: "fast", Purpose: "grow", Disks: []string{"sdr"}})
	for _, w := range []string{"mdadm /dev/md127 --add /dev/disk/by-id/wwn-0x5000dec0de000053", "mdadm --grow /dev/md127 --raid-devices=4", "xfs_growfs /srv/fast"} {
		if !strings.Contains(pl.Text, w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	if len(*q) != 1 || (*q)[0].Steps[0].Kind != "md-wait" || (*q)[0].Steps[0].MD != "md127" || (*q)[0].Steps[1].Cmd[0] != "xfs_growfs" {
		t.Errorf("job: %+v", *q)
	}
}

func TestAddDiskSnapRAID(t *testing.T) {
	m, f, _ := poolDiskSetup(t)
	pl := applyOK(t, m, Options{Action: "add-disk", Pool: "media", Purpose: "data", Disks: []string{"sds"}})
	for _, w := range []string{"mkdir -p /mnt/data/disk3", "mount -t ext4 /dev/disk/by-id/wwn-0x5000dec0de000054-part1 /mnt/data/disk3",
		"+ data d3 /mnt/data/disk3/", "+ content /mnt/data/disk3/snapraid.content", "+ /mnt/data/disk1:/mnt/data/disk2:/mnt/data/disk3 /mnt/media mergerfs",
		"setfattr -n user.mergerfs.branches -v +>/mnt/data/disk3 /mnt/media/.mergerfs"} {
		if !strings.Contains(pl.Text, w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	conf := f.Written["/etc/snapraid.conf"]
	if !strings.Contains(conf, "data d2 /mnt/data/disk2/\ndata d3 /mnt/data/disk3/\n") || !strings.Contains(conf, "content /mnt/data/disk2/snapraid.content\ncontent /mnt/data/disk3/snapraid.content\n") {
		t.Errorf("snapraid.conf:\n%s", conf)
	}
	ps, _ := m.Store.Pools()
	for _, p := range ps {
		if p.ID == "snapraid-media" && (len(p.Disks) != 4 || p.Disks[3].Dir != "/mnt/data/disk3" || p.By != "") {
			t.Errorf("record: %+v", p)
		}
	}
	// A data disk can't be larger than the parity disk (10 TB).
	if _, err := m.Plan(context.Background(), Options{Action: "add-disk", Pool: "media", Purpose: "data", Disks: []string{"sdt"}}); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("large data disk: %v", err)
	}
	// Parity: at least as large as the largest data disk; ext4 -m 0.
	pl = applyOK(t, m, Options{Action: "add-disk", Pool: "media", Purpose: "parity", Disks: []string{"sdt"}})
	if !strings.Contains(pl.Text, "-m 0 -T largefile4") || !strings.Contains(pl.Text, "+ 2-parity /mnt/parity/2-parity/snapraid.parity") {
		t.Errorf("parity plan:\n%s", pl.Text)
	}
}

func TestReplace(t *testing.T) {
	m, _, q := poolDiskSetup(t)
	pl := applyOK(t, m, Options{Action: "replace-disk", Pool: "tank", Old: "sdb", Disks: []string{"sdp"}})
	if !strings.Contains(pl.Text, "zpool replace tank /dev/disk/by-id/wwn-0x5000dec0de000022-part1 /dev/disk/by-id/wwn-0x5000dec0de000051") {
		t.Errorf("zfs:\n%s", pl.Text)
	}
	if _, err := m.Plan(context.Background(), Options{Action: "replace-disk", Pool: "tank", Old: "sdb", Disks: []string{"sdr"}}); err == nil || !strings.Contains(err.Error(), "too small") {
		t.Errorf("small replacement: %v", err)
	}
	*q = nil
	pl = applyOK(t, m, Options{Action: "replace-disk", Pool: "fast", Old: "sdf", Disks: []string{"sdr"}, Mode: "copy"})
	if !strings.Contains(pl.Text, "mdadm /dev/md127 --replace /dev/disk/by-id/wwn-0x5000dec0de000032 --with /dev/disk/by-id/wwn-0x5000dec0de000053") ||
		len(*q) != 1 || (*q)[0].Steps[1].Cmd[2] != "--remove" {
		t.Errorf("md copy:\n%s\n%+v", pl.Text, *q)
	}
	*q = nil
	pl = applyOK(t, m, Options{Action: "replace-disk", Pool: "media", Old: "sdi", Disks: []string{"sds"}, Mode: "copy"})
	steps := (*q)[0].Steps
	var kinds []string
	for _, s := range steps {
		kinds = append(kinds, s.Kind)
	}
	if strings.Join(kinds, ",") != "unit,run,unit,run,run,run,run,fstab,record,pool-branch" || steps[0].Cmd[len(steps[0].Cmd)-1] != "/mnt/data/.new-disk2/" ||
		steps[7].Old != "/dev/disk/by-id/wwn-0x5000dec0de000002-part1 /mnt/data/disk2 xfs defaults,nofail 0 0" || steps[8].Old != "u2" {
		t.Errorf("snapraid copy steps: %+v", steps)
	}
	*q = nil
	pl = applyOK(t, m, Options{Action: "replace-disk", Pool: "media", Old: "sdi", Disks: []string{"sds"}, Mode: "rebuild"})
	if !strings.Contains(pl.Text, "snapraid -c /etc/snapraid.conf -d d2 fix") || !strings.Contains(pl.Text, "umount /mnt/data/disk2") || (*q)[0].Steps[1].Cmd[5] != "-a" {
		t.Errorf("snapraid rebuild:\n%s", pl.Text)
	}
}

func TestAddDiskFailureRestoresFiles(t *testing.T) {
	m, f, _ := poolDiskSetup(t)
	o := Options{Action: "add-disk", Pool: "media", Purpose: "data", Disks: []string{"sds"}}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range pl.Ops {
		if op.Kind == "run" && op.Cmd[0] == "setfattr" {
			f.Commands[strings.Join(op.Cmd, " ")] = ""
			f.Exit = map[string]int{strings.Join(op.Cmd, " "): 1}
		}
	}
	o.Revision = pl.Revision
	res, err := m.Apply(context.Background(), o, "admin")
	if err != nil || res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	orig, _ := f.ReadFile("/etc/fstab")
	if strings.Contains(string(orig), "disk3") || strings.Contains(f.Written["/etc/snapraid.conf"], "d3") {
		t.Errorf("files not restored:\n%s\n%s", orig, f.Written["/etc/snapraid.conf"])
	}
	if !strings.Contains(res.Summary, "already took effect") || strings.Contains(res.Summary, "keep their new lines") {
		t.Errorf("summary: %s", res.Summary)
	}
}

// A working disk is never failed out of an md array that can't spare it
// (#87); the parity check after a parity rebuild reads the parity (#90);
// the wipe warning names every disk (#91).
func TestReplaceGuards(t *testing.T) {
	m, _, q := poolDiskSetup(t)
	ctx := context.Background()
	inv, _ := m.Inventory(ctx)
	md := &inv.Pools[1]
	rebuild := Options{Action: "replace-disk", Pool: "fast", Old: "sdf", Disks: []string{"sdr"}, Mode: "rebuild"}

	md.Health = "healthy"
	pl, err := m.Plan(ctx, rebuild)
	if err != nil || !strings.Contains(pl.Text, "--fail /dev/disk/by-id/wwn-0x5000dec0de000032") {
		t.Fatalf("rebuild on a healthy RAID5: %v", err)
	}
	md.Health = "degraded"
	md.Members[0].State = "faulty"
	if _, err := m.Plan(ctx, rebuild); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "Copy it instead") {
		t.Errorf("rebuild of a working disk in a degraded array: %v", err)
	}
	// the failed disk itself can still be rebuilt, and the working one copied
	failed := rebuild
	failed.Old = "sde"
	if _, err := m.Plan(ctx, failed); err != nil {
		t.Errorf("rebuild of the failed disk: %v", err)
	}
	md.Health, md.Members[0].State, md.Layout = "healthy", "active", "RAID0 · 3 disks"
	for _, mode := range []string{"copy", "rebuild"} {
		o := rebuild
		o.Mode = mode
		if _, err := m.Plan(ctx, o); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "no redundancy") {
			t.Errorf("RAID0 %s: %v", mode, err)
		}
	}

	*q = nil
	applyOK(t, m, Options{Action: "replace-disk", Pool: "media", Old: "sdj", Disks: []string{"sdt"}, Mode: "rebuild"})
	check := (*q)[0].Steps[1].Cmd
	if strings.Join(check, " ") != "snapraid -c /etc/snapraid.conf -d parity check" {
		t.Errorf("parity check = %q", check)
	}
	if sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(1, "diskb"), "Packrat job 1: check", check)) != nil {
		t.Errorf("the allowlist refuses %q", check)
	}

	if w := wipeWarning([]disks.Disk{{Name: "sdp"}, {Name: "sdq"}}); !strings.Contains(w, "sdp, sdq") {
		t.Errorf("wipe warning = %s", w)
	}
}

// #111: a degraded RAID 5 (3 slots, 2 present) can't grow; the disk goes
// in as a spare (the rebuild). A whole array grows to its configured
// width + 1.
func TestDegradedMDCantGrow(t *testing.T) {
	m, _, _ := poolDiskSetup(t)
	ctx := context.Background()
	inv, _ := m.Inventory(ctx)
	md := &inv.Pools[1]
	md.Health = "degraded"
	md.Members = md.Members[:2]
	md.Facts = append(md.Facts, inventory.Fact{Label: "Array", Value: "[UU_]"})
	_, err := m.Plan(ctx, Options{Action: "add-disk", Pool: "fast", Purpose: "grow", Disks: []string{"sdr"}})
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "degraded") {
		t.Errorf("grow on a degraded array = %v", err)
	}
	pl, err := m.Plan(ctx, Options{Action: "add-disk", Pool: "fast", Purpose: "spare", Disks: []string{"sdr"}})
	if err != nil || !strings.Contains(pl.Text, "mdadm /dev/md127 --add") || strings.Contains(pl.Text, "--grow") {
		t.Errorf("spare on a degraded array = %v\n%v", err, pl)
	}
	// whole again: the width comes from the status, not the disks counted
	md.Health = "healthy"
	md.Members = inv.Pools[1].Members[:2] // a member not seen by the inventory
	md.Facts[len(md.Facts)-1].Value = "[UUU]"
	if pl, err = m.Plan(ctx, Options{Action: "add-disk", Pool: "fast", Purpose: "grow", Disks: []string{"sdr"}}); err != nil || !strings.Contains(pl.Text, "--raid-devices=4") {
		t.Errorf("grow a whole 3-disk array = %v\n%v", err, pl)
	}
}
