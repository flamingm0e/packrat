package manage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/disks"
	"packrat/internal/docker"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

// destroySetup: vault (Btrfs raid1 on sdb1 and sdc1) mounted at
// /mnt/vault from fstab, managed, with a snapshot plan, a restic plan
// (one source on vault, one elsewhere) and an rsync job that use it.
func destroySetup(t *testing.T) (*Manager, *sys.Fake, *inventory.Inventory) {
	t.Helper()
	m := btrfsSetup(t, "raid1 · 2 devices", 2*tb)
	f := m.Host.(*sys.Fake)
	f.OK = append(f.OK, "btrfs subvolume list", "umount ", "zpool ", "mdadm ", "zfs list")
	f.Written = map[string]string{"/etc/fstab": "UUID=0a1b / xfs defaults 0 0\nUUID=7f3e /mnt/vault btrfs defaults,nofail 0 0\n"}
	inv, _ := m.Inventory(context.Background())
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.Name == "sdb" || d.Name == "sdc" {
			d.Partitions = []disks.Partition{{Name: d.Name + "1", ByID: d.ByID + "-part1", FSType: "btrfs", Mountpoints: []string{"/mnt/vault"}}}
		}
	}
	inv.Pools[len(inv.Pools)-1].Members[0].Device = "/dev/sdb1"
	if err := m.Store.SaveBackups(config.Backups{
		Snapshots: []config.SnapshotPlan{{Name: "vault-daily", Subvolumes: []string{"vault/projects"}, Every: "daily"}, {Name: "tank-hourly", Datasets: []string{"tank/x"}, Every: "hourly"}},
		Restic: []config.ResticPlan{{Name: "mixed", Sources: []string{"/mnt/vault/projects", "/srv/other"}, Repo: config.Repo{Kind: "b2", Bucket: "b"}, Every: "daily"},
			{Name: "only", Sources: []string{"/mnt/vault/docs"}, Repo: config.Repo{Kind: "b2", Bucket: "b"}, Every: "daily"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.Store.SaveSyncs(config.Syncs{Rsync: []config.RsyncJob{{Name: "laptop", Direction: "pull", Local: "/mnt/vault/laptop"}, {Name: "keep", Direction: "pull", Local: "/srv/keep"}}}); err != nil {
		t.Fatal(err)
	}
	return m, f, inv
}

func TestDestroyBtrfs(t *testing.T) {
	ctx := context.Background()
	m, f, _ := destroySetup(t)
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "vault", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	if pl.Blocked != "" || len(pl.Warnings) > 0 {
		t.Fatalf("blocked %q, warnings %v", pl.Blocked, pl.Warnings)
	}
	for _, w := range []string{
		"umount /mnt/vault",
		"~ /etc/fstab\n  - UUID=7f3e /mnt/vault btrfs defaults,nofail 0 0",
		"systemctl daemon-reload",
		"wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000051-part1",
		"wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000051\n",
		"wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000052",
		"udevadm settle",
		"- snapshot plan vault-daily",
		"~ restic plan mixed: - /mnt/vault/projects",
		"- restic plan only",
		"- rsync job laptop",
	} {
		if !strings.Contains(pl.Text+"\n", w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	if strings.Contains(pl.Text, "tank-hourly") || strings.Contains(pl.Text, "keep") {
		t.Errorf("touches what doesn't use vault:\n%s", pl.Text)
	}
	if pl.Pkr != "pkr pool destroy vault --wipe-disks" {
		t.Errorf("pkr: %s", pl.Pkr)
	}
	kinds := map[string]int{}
	for _, u := range pl.Uses {
		kinds[u.Kind]++
	}
	if kinds["snapshots"] != 1 || kinds["backup"] != 2 || kinds["sync"] != 1 {
		t.Errorf("uses: %+v", pl.Uses)
	}
	if len(pl.Disks) != 2 || !pl.Disks[0].Whole {
		t.Errorf("disks: %+v", pl.Disks)
	}

	// the name must be typed
	if _, err := m.Apply(ctx, Options{Action: "destroy", Pool: "vault", WipeDisks: true, Revision: pl.Revision, Confirm: "vaul"}, "admin"); !errors.Is(err, ErrInput) {
		t.Fatalf("wrong name: %v", err)
	}
	if len(f.Calls) > 0 && strings.Contains(strings.Join(f.Calls, "\n"), "umount") {
		t.Fatal("ran something without the name")
	}
	res, err := m.Apply(ctx, Options{Action: "destroy", Pool: "vault", WipeDisks: true, Revision: pl.Revision, Confirm: "vault"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK {
		t.Fatalf("failed: %+v", res)
	}
	calls := strings.Join(f.Calls, "\n")
	um, wipe := strings.Index(calls, "umount /mnt/vault"), strings.Index(calls, "wipefs -a")
	if um < 0 || wipe < 0 || wipe < um {
		t.Errorf("order: unmount before wiping:\n%s", calls)
	}
	if got := f.Written["/etc/fstab"]; strings.Contains(got, "/mnt/vault") || !strings.Contains(got, "UUID=0a1b /") {
		t.Errorf("fstab: %q", got)
	}
	if ps, _ := m.Store.Pools(); len(ps) != 0 {
		t.Errorf("still managed: %+v", ps)
	}
	b, _ := m.Store.Backups()
	if len(b.Snapshots) != 1 || b.Snapshots[0].Name != "tank-hourly" || len(b.Restic) != 1 || len(b.Restic[0].Sources) != 1 || b.Restic[0].Sources[0] != "/srv/other" {
		t.Errorf("backups: %+v", b)
	}
	y, _ := m.Store.Syncs()
	if len(y.Rsync) != 1 || y.Rsync[0].Name != "keep" {
		t.Errorf("syncs: %+v", y)
	}
}

func TestDestroyNoWipe(t *testing.T) {
	m, _, _ := destroySetup(t)
	pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "vault"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pl.Text, "wipefs") || !strings.Contains(strings.Join(pl.Notes, " "), "aren't wiped") || pl.Pkr != "pkr pool destroy vault" {
		t.Errorf("no wipe:\n%s\n%v", pl.Text, pl.Notes)
	}
}

func TestDestroyStopsAtFailure(t *testing.T) {
	ctx := context.Background()
	m, f, _ := destroySetup(t)
	f.Commands["umount /mnt/vault"] = ""
	f.Exit = map[string]int{"umount /mnt/vault": 32}
	f.Stderr = map[string]string{"umount /mnt/vault": "umount: /mnt/vault: target is busy."}
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "vault", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.Apply(ctx, Options{Action: "destroy", Pool: "vault", WipeDisks: true, Revision: pl.Revision, Confirm: "vault"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Summary, "still there with all its data") || strings.Contains(res.Summary, "partly unmounted") {
		t.Errorf("summary: %q", res.Summary)
	}
	if strings.Contains(strings.Join(f.Calls, "\n"), "wipefs") {
		t.Error("wiped after a failure")
	}
	if ps, _ := m.Store.Pools(); len(ps) != 1 {
		t.Errorf("forgot the pool after a failure: %+v", ps)
	}
}

func TestDestroyZFS(t *testing.T) {
	ctx := context.Background()
	m, f, inv := destroySetup(t)
	id := func(n string) string { return "/dev/disk/by-id/wwn-0x5000dec0de0000" + n }
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.Name == "sdd" || d.Name == "sde" {
			d.Partitions = zfsParts(d, "fast")
		}
	}
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "zfs-fast", Name: "fast", Engine: "zfs", Imported: true, UsedBytes: 3 * tb, Mountpoint: "/fast",
		Members: []inventory.Member{{Disk: "sdd", Device: id("53") + "-part1", Role: "mirror"}, {Disk: "sde", Device: id("54") + "-part1", Role: "mirror"}}})
	if err := m.Store.SavePool(config.ManagedPool{ID: "zfs-fast", Name: "fast", Engine: "zfs", How: "created", Maintenance: "packrat"}); err != nil {
		t.Fatal(err)
	}
	// replication plans: from fast, into fast, partly from fast, unrelated
	b, _ := m.Store.Backups()
	b.Replication = []config.ReplicationPlan{
		{Name: "from", Datasets: []string{"fast/photos"}, Target: config.ReplTarget{Kind: "ssh", User: "root", Host: "b2", Dataset: "rpool/v"}, Every: "daily"},
		{Name: "into", Datasets: []string{"tank/x"}, Target: config.ReplTarget{Kind: "local", Dataset: "fast/copies"}, Every: "daily"},
		{Name: "part", Datasets: []string{"fast/docs", "tank/y"}, Target: config.ReplTarget{Kind: "local", Dataset: "tank/copies"}, Every: "daily"},
		{Name: "other", Datasets: []string{"tank/z"}, Target: config.ReplTarget{Kind: "local", Dataset: "faster/copies"}, Every: "daily"},
	}
	if err := m.Store.SaveBackups(b); err != nil {
		t.Fatal(err)
	}
	// the restic server other computers back up to (Phase 24)
	if err := m.Store.UpdateComputers(func(c *config.Computers) error {
		*c = config.Computers{On: true, Pool: "fast", Dataset: "fast/computers", Port: 8210, List: []config.Computer{{Name: "robin-laptop", Space: "500G"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// and a linked system's copies: said, but no reason to refuse
	if err := m.Store.UpdateCopies(func(c *config.Copies) error {
		c.Senders = []config.CopySender{{Name: "vault-02", Dataset: "fast/packrat/vault-02"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// #456: unread mount points aren't "nothing uses it"
	const mounts = "zfs list -H -r -t filesystem,volume -o name,mountpoint,mounted fast"
	m.Holders = &datasets.Manager{Host: f, ProcRoot: t.TempDir()}
	f.Exit = map[string]int{mounts: 1}
	if pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "fast"}); err != nil || !strings.Contains(pl.Blocked, "mount points can't be read") {
		t.Fatalf("unread mounts: %v %+v", err, pl)
	}
	m.Holders, f.Exit = nil, nil
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "fast", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"zpool destroy fast", "zpool labelclear -f " + id("53") + "-part1", "wipefs -a " + id("54") + "\n",
		"- replication plan from", "- replication plan into", "~ replication plan part: - fast/docs",
		"systemctl disable --now packrat-computers.service", "- backups of robin-laptop", "- copies from vault-02"} {
		if !strings.Contains(pl.Text+"\n", w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	if strings.Contains(pl.Text, "umount") || strings.Contains(pl.Text, "/etc/fstab") {
		t.Errorf("ZFS needs no unmount or fstab:\n%s", pl.Text)
	}
	if !pl.Disks[0].Whole {
		t.Errorf("ZFS's reserved partition 9 should count as the pool's: %+v", pl.Disks)
	}
	res, err := m.Apply(ctx, Options{Action: "destroy", Pool: "fast", WipeDisks: true, Revision: pl.Revision, Confirm: "fast"}, "admin")
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	if strings.Contains(pl.Text, "plan other") {
		t.Errorf("touches a plan that doesn't use fast (faster is another pool):\n%s", pl.Text)
	}
	if b, _ = m.Store.Backups(); len(b.Replication) != 2 || b.Replication[0].Name != "part" || len(b.Replication[0].Datasets) != 1 || b.Replication[0].Datasets[0] != "tank/y" || b.Replication[1].Name != "other" {
		t.Errorf("replication: %+v", b.Replication)
	}
	calls := strings.Join(f.Calls, "\n")
	if c, err := m.Store.Computers(); err != nil || c.On || len(c.List) > 0 {
		t.Errorf("computers: %+v %v", c, err)
	}
	if i := strings.Index(calls, "disable --now packrat-computers"); i < 0 || i > strings.Index(calls, "zpool destroy fast") {
		t.Errorf("the restic server isn't stopped before the destroy:\n%s", calls)
	}
	if strings.Index(calls, "zpool destroy fast") > strings.Index(calls, "zpool labelclear") {
		t.Errorf("labels cleared before the destroy:\n%s", calls)
	}
}

func TestDestroyRefuses(t *testing.T) {
	ctx := context.Background()
	m, _, inv := destroySetup(t)
	if _, err := m.Plan(ctx, Options{Action: "destroy", Pool: "tank"}); err == nil || !strings.Contains(err.Error(), "not managed") {
		t.Errorf("unmanaged: %v", err)
	}
	inv.Pools[len(inv.Pools)-1].Mountpoint = "/data"
	if _, err := m.Plan(ctx, Options{Action: "destroy", Pool: "vault"}); err == nil || !strings.Contains(err.Error(), "outside /mnt") {
		t.Errorf("system folder: %v", err)
	}
	inv.Pools[len(inv.Pools)-1].Mountpoint = "/mnt/vault"
	m.Busy = func(string) (string, error) { return "a scrub", nil }
	if _, err := m.Plan(ctx, Options{Action: "destroy", Pool: "vault"}); err == nil || !strings.Contains(err.Error(), "a scrub is running") {
		t.Errorf("busy: %v", err)
	}
}

func TestDestroyMdadm(t *testing.T) {
	ctx := context.Background()
	m, f, inv := destroySetup(t)
	id := func(n string) string { return "/dev/disk/by-id/wwn-0x5000dec0de0000" + n }
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.Name == "sdd" || d.Name == "sde" {
			d.Partitions = []disks.Partition{{Name: d.Name + "1", ByID: d.ByID + "-part1", FSType: "linux_raid_member"}}
		}
	}
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "mdadm-backup", Name: "backup", Engine: "mdadm", Imported: true, UUID: "3f2a1b9c:00000000:11111111:22222222",
		Mountpoint: "/mnt/backup", Layout: "raid1", Members: []inventory.Member{{Disk: "sdd", Device: "/dev/sdd1", Role: "member"}, {Disk: "sde", Device: "/dev/sde1", Role: "member"}}})
	if err := m.Store.SavePool(config.ManagedPool{ID: "mdadm-backup", Name: "backup", Engine: "mdadm", How: "created"}); err != nil {
		t.Fatal(err)
	}
	f.Written["/etc/fstab"] += "LABEL=backup /mnt/backup xfs defaults,nofail 0 0\n"
	f.Written["/etc/mdadm.conf"] = "MAILADDR root\nARRAY /dev/md/backup metadata=1.2 UUID=3f2a1b9c:00000000:11111111:22222222\nARRAY /dev/md/other UUID=1:2:3:4\n"
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "backup", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"umount /mnt/backup\nmdadm --stop /dev/md/backup", "- LABEL=backup /mnt/backup", "- ARRAY /dev/md/backup", "dracut -f",
		"mdadm --zero-superblock " + id("53") + "-part1", "wipefs -a " + id("54") + "\n"} {
		if !strings.Contains(pl.Text+"\n", w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	if strings.Contains(pl.Text, "/mnt/vault") || strings.Contains(pl.Text, "md/other") {
		t.Errorf("touches another pool:\n%s", pl.Text)
	}
	res, err := m.Apply(ctx, Options{Action: "destroy", Pool: "backup", WipeDisks: true, Revision: pl.Revision, Confirm: "backup"}, "admin")
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	if got := f.Written["/etc/mdadm.conf"]; strings.Contains(got, "md/backup") || !strings.Contains(got, "md/other") {
		t.Errorf("mdadm.conf: %q", got)
	}
}

func TestDestroySnapRAID(t *testing.T) {
	ctx := context.Background()
	m, f, inv := destroySetup(t)
	for i := range inv.Disks {
		d := &inv.Disks[i]
		mp := map[string]string{"sdd": "/mnt/disks/d1", "sde": "/mnt/parity/1"}[d.Name]
		if mp != "" {
			d.Partitions = []disks.Partition{{Name: d.Name + "1", ByID: d.ByID + "-part1", FSType: "xfs", UUID: "uuid-" + d.Name, Mountpoints: []string{mp}}}
		}
	}
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "snapraid-media", Name: "media", Engine: "snapraid", Imported: true, Mountpoint: "/mnt/media",
		Members: []inventory.Member{{Disk: "sdd", Device: "/mnt/disks/d1/", Role: "data", Group: "d1"}, {Disk: "sde", Device: "/mnt/parity/1/snapraid.parity", Role: "parity", Group: "parity"}}})
	if err := m.Store.SavePool(config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "created", Mount: "/mnt/media",
		Disks: []config.PoolDisk{{Label: "d1", Dir: "/mnt/disks/d1", UUID: "uuid-sdd"}, {Label: "parity", Dir: "/mnt/parity/1", UUID: "uuid-sde"}}}); err != nil {
		t.Fatal(err)
	}
	f.Written["/etc/fstab"] += "/mnt/disks/* /mnt/media fuse.mergerfs defaults 0 0\nUUID=uuid-sdd /mnt/disks/d1 xfs defaults 0 0\nUUID=uuid-sde /mnt/parity/1 xfs defaults 0 0\n"
	f.Written["/etc/snapraid.conf"] = "parity /mnt/parity/1/snapraid.parity\ndata d1 /mnt/disks/d1/\n"
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "media"})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"umount /mnt/media\numount /mnt/disks/d1\numount /mnt/parity/1", "- UUID=uuid-sdd /mnt/disks/d1", "- /mnt/disks/* /mnt/media", "~ /etc/snapraid.conf"} {
		if !strings.Contains(pl.Text, w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	res, err := m.Apply(ctx, Options{Action: "destroy", Pool: "media", Revision: pl.Revision, Confirm: "media"}, "admin")
	if err != nil || !res.OK {
		t.Fatalf("%v %+v", err, res)
	}
	if got, ok := f.Written["/etc/snapraid.conf"]; !ok || got != "" {
		t.Errorf("snapraid.conf: %q", got)
	}
	if !strings.Contains(f.Written["/etc/packrat/backup/etc_snapraid.conf.20261205-120000"], "data d1") {
		t.Errorf("no backup of snapraid.conf: %v", f.Written)
	}
	if fs := f.Written["/etc/fstab"]; !strings.Contains(fs, "/mnt/vault") || strings.Contains(fs, "/mnt/media") {
		t.Errorf("fstab: %q", fs)
	}
}

// zpool status names a whole-disk member by the disk (wwn-…), though ZFS
// put its labels on partition 1: they're cleared there.
func TestDestroyZFSWholeDisk(t *testing.T) {
	ctx := context.Background()
	m, _, inv := destroySetup(t)
	id := func(n string) string { return "/dev/disk/by-id/wwn-0x5000dec0de0000" + n }
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.Name == "sdd" || d.Name == "sde" {
			d.Partitions = zfsParts(d, "fast")
		}
	}
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "zfs-fast", Name: "fast", Engine: "zfs", Imported: true,
		Members: []inventory.Member{{Disk: "sdd", Device: "wwn-0x5000dec0de000053", Role: "mirror"}, {Disk: "sde", Device: "wwn-0x5000dec0de000054", Role: "mirror"}}})
	if err := m.Store.SavePool(config.ManagedPool{ID: "zfs-fast", Name: "fast", Engine: "zfs", How: "adopted"}); err != nil {
		t.Fatal(err)
	}
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "fast", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"zpool labelclear -f " + id("53") + "-part1\n", "zpool labelclear -f " + id("54") + "-part1\n", "wipefs -a " + id("53") + "\n"} {
		if !strings.Contains(pl.Text+"\n", w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	if strings.Contains(pl.Text, "part9") {
		t.Errorf("the reserved partition has no labels to clear:\n%s", pl.Text)
	}
}

// An mdadm array on raw disks: the superblock is on the disk itself.
func TestDestroyMdadmRawDisk(t *testing.T) {
	ctx := context.Background()
	m, _, inv := destroySetup(t)
	id := func(n string) string { return "/dev/disk/by-id/wwn-0x5000dec0de0000" + n }
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "mdadm-raw", Name: "raw", Engine: "mdadm", Imported: true,
		Members: []inventory.Member{{Disk: "sdd", Device: "/dev/sdd", Role: "member"}, {Disk: "sde", Device: "/dev/sde", Role: "member"}}})
	if err := m.Store.SavePool(config.ManagedPool{ID: "mdadm-raw", Name: "raw", Engine: "mdadm", How: "adopted"}); err != nil {
		t.Fatal(err)
	}
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "raw", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Text, "mdadm --zero-superblock "+id("53")+"\n") || strings.Count(pl.Text, "wipefs -a "+id("53")+"\n") != 1 {
		t.Errorf("raw disks:\n%s", pl.Text)
	}
}

// The VM's case: the array runs as md127 but was recorded as "fast";
// they're matched by UUID, and the stop names a device that exists.
func TestDestroyMdadmByUUID(t *testing.T) {
	// listed by its recorded name, or (nothing recorded yet) the kernel's
	for _, name := range []string{"fast", "md127"} {
		t.Run(name, func(t *testing.T) { testDestroyMdadm(t, name) })
	}
}

func testDestroyMdadm(t *testing.T, name string) {
	ctx := context.Background()
	m, f, inv := destroySetup(t)
	for i := range inv.Disks {
		if inv.Disks[i].Name == "sdd" {
			inv.Disks[i].Partitions = []disks.Partition{{Name: "sdd1", ByID: inv.Disks[i].ByID + "-part1", FSType: "linux_raid_member"}}
		}
	}
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "mdadm-md127", Name: name, Device: "md127", Engine: "mdadm", Imported: true, UUID: "da538981:7580b3c5:a0ee2383:950c8113",
		Mountpoint: "/mnt/fast-md", Members: []inventory.Member{{Disk: "sdd", Device: "/dev/sdd1", Role: "member"}}})
	if err := m.Store.SavePool(config.ManagedPool{ID: "mdadm-fast", Name: "fast", Engine: "mdadm", How: "imported", UUID: "da538981:7580b3c5:a0ee2383:950c8113"}); err != nil {
		t.Fatal(err)
	}
	f.Written["/etc/mdadm.conf"] = "ARRAY /dev/md/fast UUID=da538981:7580b3c5:a0ee2383:950c8113\n"
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "fast"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Text, "mdadm --stop /dev/md127") || !strings.Contains(pl.Text, "- ARRAY /dev/md/fast") || pl.Name != "fast" {
		t.Errorf("by UUID, kernel name:\n%s", pl.Text)
	}
	f.ModTimes = map[string]time.Time{"/dev/md/fast": time.Unix(1, 0)}
	pl, err = m.Plan(ctx, Options{Action: "destroy", Pool: "mdadm-md127"})
	if err != nil || !strings.Contains(pl.Text, "mdadm --stop /dev/md/fast") {
		t.Errorf("by its link: %v\n%v", err, pl)
	}
}

// Run again after it stopped halfway: what's no longer mounted isn't
// unmounted again (umount would fail on it).
func TestDestroyResumes(t *testing.T) {
	m, f, _ := destroySetup(t)
	f.Commands["findmnt -rn -o TARGET,SOURCE"] = "findmnt-after-partial"
	pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "vault"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pl.Text, "umount /mnt/vault") || !strings.Contains(pl.Text, "- UUID=7f3e /mnt/vault") {
		t.Errorf("resume:\n%s", pl.Text)
	}
}

// #129: another filesystem beside a Btrfs member stays, and so does the
// disk's partition table.
func TestDestroyKeepsOtherPartitions(t *testing.T) {
	m, _, inv := destroySetup(t)
	for i := range inv.Disks {
		if inv.Disks[i].Name == "sdb" {
			inv.Disks[i].Partitions = append(inv.Disks[i].Partitions, disks.Partition{Name: "sdb2", ByID: inv.Disks[i].ByID + "-part2", FSType: "ext4"})
		}
	}
	pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "vault", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	id := "/dev/disk/by-id/wwn-0x5000dec0de000051"
	if strings.Contains(pl.Text, id+"-part2") || strings.Contains(pl.Text+"\n", "wipefs -a "+id+"\n") || !strings.Contains(pl.Text, "wipefs -a "+id+"-part1") {
		t.Errorf("wiped beyond the member:\n%s", pl.Text)
	}
	if pl.Disks[0].Whole {
		t.Errorf("sdb isn't the pool's alone: %+v", pl.Disks[0])
	}
}

// #130: a SnapRAID member path holding another filesystem than the one
// recorded, or one Packrat never recorded, stops the plan.
func TestDestroySnapRAIDIdentity(t *testing.T) {
	ctx := context.Background()
	m, _, inv := destroySetup(t)
	for i := range inv.Disks {
		if inv.Disks[i].Name == "sdd" {
			inv.Disks[i].Partitions = []disks.Partition{{Name: "sdd1", ByID: inv.Disks[i].ByID + "-part1", FSType: "xfs", UUID: "someone-elses", Mountpoints: []string{"/mnt/disks/d1"}}}
		}
	}
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "snapraid-media", Name: "media", Engine: "snapraid", Imported: true, Mountpoint: "/mnt/media",
		Members: []inventory.Member{{Disk: "sdd", Device: "/mnt/disks/d1/", Role: "data", Group: "d1"}}})
	rec := config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "adopted", Disks: []config.PoolDisk{{Label: "d1", Dir: "/mnt/disks/d1", UUID: "the-original"}}}
	if err := m.Store.SavePool(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Plan(ctx, Options{Action: "destroy", Pool: "media", WipeDisks: true}); err == nil || !strings.Contains(err.Error(), "isn't the one Packrat recorded") {
		t.Errorf("another filesystem: %v", err)
	}
	rec.Disks = nil
	if err := m.Store.SavePool(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Plan(ctx, Options{Action: "destroy", Pool: "media"}); err == nil || !strings.Contains(err.Error(), "no record of which filesystem") {
		t.Errorf("unrecorded: %v", err)
	}
}

// #131: a subvolume mounted on its own is unmounted first, and every
// fstab entry of the filesystem goes.
func TestDestroyBtrfsSubvolumeMounts(t *testing.T) {
	m, f, inv := destroySetup(t)
	inv.Pools[len(inv.Pools)-1].UUID = "7f3e0000-0000-0000-0000-000000000001"
	f.Commands["findmnt -rn -o TARGET,SOURCE"] = "findmnt-vault-subvol"
	f.Written["/etc/fstab"] = "UUID=0a1b / xfs defaults 0 0\nUUID=7f3e0000-0000-0000-0000-000000000001 /mnt/vault btrfs defaults 0 0\nUUID=7f3e0000-0000-0000-0000-000000000001 /mnt/projects btrfs subvol=projects 0 0\nUUID=7f3e0000-0000-0000-0000-000000000001 /mnt/old btrfs subvol=old,noauto 0 0\n"
	pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "vault"})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"umount /mnt/projects\numount /mnt/vault", "- UUID=7f3e0000-0000-0000-0000-000000000001 /mnt/projects", "- UUID=7f3e0000-0000-0000-0000-000000000001 /mnt/old"} {
		if !strings.Contains(pl.Text, w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	if strings.Contains(pl.Text, "UUID=0a1b") {
		t.Errorf("touched another filesystem's entry:\n%s", pl.Text)
	}
}

// #132: the boot files are written before the pool is taken apart; a
// failing write leaves it untouched, and a failing unmount puts them back.
func TestDestroyFailureStages(t *testing.T) {
	ctx := context.Background()
	m, f, _ := destroySetup(t)
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "vault"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(pl.Text, "~ /etc/fstab") > strings.Index(pl.Text, "umount /mnt/vault") || strings.Index(pl.Text, "pools.toml") > strings.Index(pl.Text, "systemctl daemon-reload") {
		t.Errorf("order: fstab, unmount, forget, reload:\n%s", pl.Text)
	}
	// the fstab write fails: nothing is torn down
	f.WriteErr = map[string]error{"/etc/fstab": errors.New("disk full")}
	res, err := m.Apply(ctx, Options{Action: "destroy", Pool: "vault", Revision: pl.Revision, Confirm: "vault"}, "admin")
	if err != nil || res.OK || !strings.Contains(res.Summary, "before vault itself was touched") || strings.Contains(strings.Join(f.Calls, "\n"), "umount") {
		t.Fatalf("fstab fails: %v %+v", err, res)
	}
	// the unmount fails: fstab is put back
	f.WriteErr = nil
	f.Commands["umount /mnt/vault"] = ""
	f.Exit = map[string]int{"umount /mnt/vault": 32}
	before := f.Written["/etc/fstab"]
	pl, _ = m.Plan(ctx, Options{Action: "destroy", Pool: "vault"})
	res, err = m.Apply(ctx, Options{Action: "destroy", Pool: "vault", Revision: pl.Revision, Confirm: "vault"}, "admin")
	if err != nil || res.OK || f.Written["/etc/fstab"] != before || len(res.Undone) != 1 {
		t.Fatalf("unmount fails: fstab %q, %+v", f.Written["/etc/fstab"], res)
	}
	// after the pool is gone and forgotten, a failing reload says what to run
	f.Exit = map[string]int{"systemctl daemon-reload": 1}
	f.Commands["systemctl daemon-reload"] = ""
	pl, _ = m.Plan(ctx, Options{Action: "destroy", Pool: "vault"})
	res, err = m.Apply(ctx, Options{Action: "destroy", Pool: "vault", Revision: pl.Revision, Confirm: "vault"}, "admin")
	if err != nil || res.OK || !strings.Contains(res.Summary, "systemctl daemon-reload failed: run it by hand") {
		t.Fatalf("reload fails: %v %+v", err, res)
	}
	if ps, _ := m.Store.Pools(); len(ps) != 0 {
		t.Errorf("not forgotten: %+v", ps)
	}
}

// #133: Packrat's stack records on the pool are found with Docker
// stopped, and stop the plan (their containers would come back).
func TestDestroyStacksDockerStopped(t *testing.T) {
	ctx := context.Background()
	m, f, _ := destroySetup(t)
	if err := m.Store.SaveStacks(config.Stacks{Stacks: []config.Stack{{Name: "app", Dir: "/mnt/vault/app", Files: []string{"/mnt/vault/app/compose.yaml"}}, {Name: "other", Dir: "/srv/other"}}}); err != nil {
		t.Fatal(err)
	}
	// Docker not installed: the record is forgotten
	f.Missing = map[string]bool{"docker": true}
	m.Docker = &docker.Manager{Host: f, Store: m.Store}
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "vault"})
	if err != nil || pl.Blocked != "" || !strings.Contains(pl.Text, "- stack app") || strings.Contains(pl.Text, "stack other") {
		t.Fatalf("not installed: %v %q\n%s", err, pl.Blocked, pl.Text)
	}
	// #458: a plan loses a forgotten stack, and goes when nothing is left
	b, err := m.Store.Backups()
	if err != nil {
		t.Fatal(err)
	}
	repo := config.Repo{Kind: "b2", Bucket: "b"}
	b.Restic = []config.ResticPlan{
		{Name: "nightly", Sources: []string{"/srv/docs"}, Stacks: []config.PlanStack{{Name: "app"}, {Name: "other"}}, Repo: repo, Every: "daily"},
		{Name: "app-only", Stacks: []config.PlanStack{{Name: "app"}}, Repo: repo, Every: "daily"},
		{Name: "rest", Stacks: []config.PlanStack{{Name: "other"}}, Repo: repo, Every: "daily"}}
	if err := m.Store.SaveBackups(b); err != nil {
		t.Fatal(err)
	}
	pl, err = m.Plan(ctx, Options{Action: "destroy", Pool: "vault"})
	if err != nil || !strings.Contains(pl.Text, "~ restic plan nightly: - stack app") || !strings.Contains(pl.Text, "- restic plan app-only") || strings.Contains(pl.Text, "plan rest") {
		t.Fatalf("plans: %v\n%s", err, pl.Text)
	}
	for _, o := range pl.Ops {
		if strings.HasSuffix(o.Path, "/backups.toml") {
			if err := o.apply(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if b, err = m.Store.Backups(); err != nil || len(b.Restic) != 2 || len(b.Restic[0].Stacks) != 1 || b.Restic[0].Stacks[0].Name != "other" || len(b.Restic[0].Sources) != 1 || b.Restic[1].Name != "rest" {
		t.Fatalf("saved plans: %v %+v", err, b.Restic)
	}
	// installed but stopped: blocked
	f.Missing = nil
	f.Commands["docker version --format json"] = ""
	f.Exit = map[string]int{"docker version --format json": 1}
	pl, err = m.Plan(ctx, Options{Action: "destroy", Pool: "vault"})
	if err != nil || !strings.Contains(pl.Blocked, "Docker isn't running") || !strings.Contains(pl.Blocked, "app") {
		t.Fatalf("stopped: %v %q", err, pl.Blocked)
	}
}

// #139: a data disk a stopped destroy already unmounted is still found
// (by its recorded UUID) and wiped; a recorded disk that isn't attached
// is named as not wiped.
func TestDestroySnapRAIDUnmountedMember(t *testing.T) {
	ctx := context.Background()
	m, f, inv := destroySetup(t)
	for i := range inv.Disks {
		d := &inv.Disks[i]
		switch d.Name {
		case "sdd": // d1, unmounted
			d.Partitions = []disks.Partition{{Name: "sdd1", ByID: d.ByID + "-part1", FSType: "xfs", UUID: "uuid-sdd"}}
		case "sde":
			d.Partitions = []disks.Partition{{Name: "sde1", ByID: d.ByID + "-part1", FSType: "xfs", UUID: "uuid-sde", Mountpoints: []string{"/mnt/parity/1"}}}
		}
	}
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "snapraid-media", Name: "media", Engine: "snapraid", Imported: true, Mountpoint: "/mnt/media",
		Members: []inventory.Member{{Device: "/mnt/disks/d1/", Role: "data", Group: "d1"}, {Disk: "sde", Device: "/mnt/parity/1/snapraid.parity", Role: "parity", Group: "parity"}}})
	rec := config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "created", Mount: "/mnt/media",
		Disks: []config.PoolDisk{{Label: "d1", Dir: "/mnt/disks/d1", UUID: "uuid-sdd"}, {Label: "parity", Dir: "/mnt/parity/1", UUID: "uuid-sde"}}}
	if err := m.Store.SavePool(rec); err != nil {
		t.Fatal(err)
	}
	f.Written["/etc/fstab"] += "UUID=uuid-sdd /mnt/disks/d1 xfs defaults 0 0\nUUID=uuid-sde /mnt/parity/1 xfs defaults 0 0\n"
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "media", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	var sdd string
	for _, dk := range inv.Disks {
		if dk.Name == "sdd" {
			sdd = dk.ByID + "-part1"
		}
	}
	if !strings.Contains(pl.Text, "wipefs -a "+sdd) || len(pl.Warnings) != 0 {
		t.Errorf("unmounted d1 not wiped:\n%s\n%v", pl.Text, pl.Warnings)
	}
	// d1's disk detached: not wiped, and the plan says so
	for i := range inv.Disks {
		if inv.Disks[i].Name == "sdd" {
			inv.Disks[i].Partitions = nil
		}
	}
	pl, err = m.Plan(ctx, Options{Action: "destroy", Pool: "media", WipeDisks: true})
	if err != nil || !strings.Contains(strings.Join(pl.Warnings, " "), "d1 is not attached") {
		t.Errorf("detached: %v %v", err, pl)
	}
}

// #140: another filesystem's fstab line at the pool's mount point stays.
func TestDestroyKeepsOtherFstabLines(t *testing.T) {
	m, f, _ := destroySetup(t)
	f.Written["/etc/fstab"] += "UUID=other /mnt/vault ext4 noauto 0 0\n"
	pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "vault"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Text, "- UUID=7f3e /mnt/vault") || strings.Contains(pl.Text, "- UUID=other") {
		t.Errorf("fstab:\n%s", pl.Text)
	}
}

// #253: a plan that survives the destroy but ran after an rclone job the
// destroy removes goes back to Manual, in the review and on apply.
func TestDestroyFollowersManual(t *testing.T) {
	ctx := context.Background()
	m, _, _ := destroySetup(t)
	b, _ := m.Store.Backups()
	b.Restic = append(b.Restic,
		config.ResticPlan{Name: "after-vault", Sources: []string{"/srv/docs"}, Repo: config.Repo{Kind: "b2", Bucket: "b"}, Every: "after", After: "vault-copy"},
		config.ResticPlan{Name: "after-other", Sources: []string{"/srv/docs"}, Repo: config.Repo{Kind: "b2", Bucket: "b"}, Every: "after", After: "other-copy"})
	m.Store.SaveBackups(b)
	y, _ := m.Store.Syncs()
	y.Rclone = []config.RcloneJob{{Name: "vault-copy", Mode: "copy", From: "gdrive:", To: "/mnt/vault/drive"}, {Name: "other-copy", Mode: "copy", From: "gdrive:o", To: "/srv/drive"}}
	m.Store.SaveSyncs(y)
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "vault", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Text, "~ restic plan after-vault: runs after rclone job vault-copy, which is removed: now Manual") || strings.Contains(pl.Text, "after-other:") {
		t.Fatalf("review:\n%s", pl.Text)
	}
	if res, err := m.Apply(ctx, Options{Action: "destroy", Pool: "vault", WipeDisks: true, Revision: pl.Revision, Confirm: "vault"}, "admin"); err != nil || !res.OK {
		t.Fatalf("apply %+v %v", res, err)
	}
	b, _ = m.Store.Backups()
	for _, p := range b.Restic {
		switch p.Name {
		case "after-vault":
			if p.Every != "manual" || p.After != "" {
				t.Errorf("after-vault = %+v", p)
			}
		case "after-other":
			if p.Every != "after" || p.After != "other-copy" {
				t.Errorf("after-other = %+v", p)
			}
		}
	}
}

// A pool made elsewhere (Proxmox, disks behind a Dell PERC) names its
// disks by a by-id link other than the one Packrat keeps: scsi-3<wwn>
// or ata-MODEL_SERIAL rather than wwn-0x<wwn>. The inventory finds the
// disk behind such a link; destroy must find its partitions too.
func TestDestroyZFSOtherLinks(t *testing.T) {
	ctx := context.Background()
	m, _, inv := destroySetup(t)
	id := func(n string) string { return "/dev/disk/by-id/wwn-0x5000dec0de0000" + n }
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.Name == "sdd" || d.Name == "sde" {
			d.Partitions = zfsParts(d, "data1")
		}
	}
	inv.Pools = append(inv.Pools, inventory.Pool{ID: "zfs-data1", Name: "data1", Engine: "zfs", Imported: true,
		Members: []inventory.Member{
			{Disk: "sdd", Device: "/dev/disk/by-id/scsi-35000dec0de000053-part1", Role: "mirror"},
			{Disk: "sde", Device: "ata-WDC_WD80EFZZ_SERIAL54", Role: "mirror"},
		}})
	if err := m.Store.SavePool(config.ManagedPool{ID: "zfs-data1", Name: "data1", Engine: "zfs", How: "adopted"}); err != nil {
		t.Fatal(err)
	}
	pl, err := m.Plan(ctx, Options{Action: "destroy", Pool: "data1", WipeDisks: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"zpool labelclear -f " + id("53") + "-part1\n", "zpool labelclear -f " + id("54") + "-part1\n", "wipefs -a " + id("53") + "\n", "wipefs -a " + id("54") + "\n"} {
		if !strings.Contains(pl.Text+"\n", w) {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
	if strings.Contains(pl.Text, "part9") {
		t.Errorf("the reserved partition has no labels to clear:\n%s", pl.Text)
	}
}

// zfsParts is what ZFS makes of a whole disk given to pool: the member
// as partition 1 (labeled with the pool's name) and the 8 MiB reserved
// partition 9.
func zfsParts(d *disks.Disk, pool string) []disks.Partition {
	return []disks.Partition{
		{Name: d.Name + "1", ByID: d.ByID + "-part1", FSType: "zfs_member", Label: pool, SizeBytes: 8*tb - 8<<20},
		{Name: d.Name + "9", ByID: d.ByID + "-part9", SizeBytes: 8 << 20},
	}
}

// #315: only ZFS's own small reserved partition 9 beside the member lets
// the disk be wiped whole; a big raw partition 9 or 19 keeps the
// partition table, and isn't touched.
func TestDestroyZFSReservedPartition(t *testing.T) {
	for _, c := range []struct {
		name  string
		extra disks.Partition
		whole bool
	}{
		{"reserved", disks.Partition{Name: "sdd9", ByID: "-part9", SizeBytes: 8 << 20}, true},
		{"raw partition 9", disks.Partition{Name: "sdd9", ByID: "-part9", SizeBytes: 500 << 30}, false},
		{"raw partition 19", disks.Partition{Name: "sdd19", ByID: "-part19", SizeBytes: 500 << 30}, false},
		{"partition 19, small", disks.Partition{Name: "sdd19", ByID: "-part19", SizeBytes: 8 << 20}, false},
		{"size unknown", disks.Partition{Name: "sdd9", ByID: "-part9"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, _, inv := destroySetup(t)
			id := "/dev/disk/by-id/wwn-0x5000dec0de000053"
			for i := range inv.Disks {
				d := &inv.Disks[i]
				if d.Name == "sdd" {
					extra := c.extra
					extra.ByID = d.ByID + extra.ByID
					d.Partitions = []disks.Partition{{Name: "sdd1", ByID: d.ByID + "-part1", FSType: "zfs_member", Label: "data1", SizeBytes: 2 * tb}, extra}
				}
			}
			inv.Pools = append(inv.Pools, inventory.Pool{ID: "zfs-data1", Name: "data1", Engine: "zfs", Imported: true,
				Members: []inventory.Member{{Disk: "sdd", Device: id + "-part1", Role: "member"}}})
			if err := m.Store.SavePool(config.ManagedPool{ID: "zfs-data1", Name: "data1", Engine: "zfs", How: "adopted"}); err != nil {
				t.Fatal(err)
			}
			pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "data1", WipeDisks: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(pl.Disks) != 1 || pl.Disks[0].Whole != c.whole {
				t.Fatalf("whole should be %v: %+v", c.whole, pl.Disks)
			}
			if !strings.Contains(pl.Text, "wipefs -a "+id+"-part1") {
				t.Errorf("the member isn't wiped:\n%s", pl.Text)
			}
			erased := strings.Contains(pl.Text+"\n", "wipefs -a "+id+"\n")
			if erased != c.whole {
				t.Errorf("partition table erased: %v, want %v:\n%s", erased, c.whole, pl.Text)
			}
			if !c.whole && strings.Contains(pl.Text, c.extra.ByID+"\n") {
				t.Errorf("touches the other partition:\n%s", pl.Text)
			}
		})
	}
}

// #316: zpool status names the whole disk, which holds partitions of two
// pools. Only data1's partition is wiped; other's and the partition
// table stay. A partition Packrat can't attribute beside them stops the
// plan.
func TestDestroyZFSWholeDiskTwoPools(t *testing.T) {
	id := "/dev/disk/by-id/wwn-0x5000dec0de000053"
	setup := func(t *testing.T, parts func(d *disks.Disk) []disks.Partition) (*Manager, *inventory.Inventory) {
		m, _, inv := destroySetup(t)
		for i := range inv.Disks {
			if d := &inv.Disks[i]; d.Name == "sdd" {
				d.Partitions = parts(d)
			}
		}
		inv.Pools = append(inv.Pools, inventory.Pool{ID: "zfs-data1", Name: "data1", Engine: "zfs", Imported: true,
			Members: []inventory.Member{{Disk: "sdd", Device: "scsi-35000dec0de000053", Role: "member"}}})
		if err := m.Store.SavePool(config.ManagedPool{ID: "zfs-data1", Name: "data1", Engine: "zfs", How: "adopted"}); err != nil {
			t.Fatal(err)
		}
		return m, inv
	}
	t.Run("two pools", func(t *testing.T) {
		m, _ := setup(t, func(d *disks.Disk) []disks.Partition {
			return []disks.Partition{
				{Name: "sdd1", ByID: d.ByID + "-part1", FSType: "zfs_member", Label: "data1", UUID: "1111", SizeBytes: tb},
				{Name: "sdd2", ByID: d.ByID + "-part2", FSType: "zfs_member", Label: "other", UUID: "2222", SizeBytes: tb},
			}
		})
		pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "data1", WipeDisks: true})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(pl.Text, "zpool labelclear -f "+id+"-part1\n") || !strings.Contains(pl.Text, "wipefs -a "+id+"-part1\n") {
			t.Errorf("data1's partition isn't wiped:\n%s", pl.Text)
		}
		if strings.Contains(pl.Text, "part2") || strings.Contains(pl.Text+"\n", "wipefs -a "+id+"\n") {
			t.Errorf("touches other's partition or the partition table:\n%s", pl.Text)
		}
		if len(pl.Disks) != 1 || pl.Disks[0].Whole {
			t.Errorf("sdd isn't data1's alone: %+v", pl.Disks)
		}
	})
	t.Run("same name, another GUID", func(t *testing.T) {
		m, inv := setup(t, func(d *disks.Disk) []disks.Partition {
			return []disks.Partition{
				{Name: "sdd1", ByID: d.ByID + "-part1", FSType: "zfs_member", Label: "data1", UUID: "1111", SizeBytes: tb},
				{Name: "sdd2", ByID: d.ByID + "-part2", FSType: "zfs_member", Label: "data1", UUID: "2222", SizeBytes: tb},
			}
		})
		inv.Pools[len(inv.Pools)-1].UUID = "1111"
		pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "data1", WipeDisks: true})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(pl.Text, "part2") || !strings.Contains(pl.Text, id+"-part1") || pl.Disks[0].Whole {
			t.Errorf("wiped the other data1:\n%s", pl.Text)
		}
	})
	for name, parts := range map[string]func(d *disks.Disk) []disks.Partition{
		"unlabeled beside another pool": func(d *disks.Disk) []disks.Partition {
			return []disks.Partition{
				{Name: "sdd1", ByID: d.ByID + "-part1", FSType: "zfs_member", SizeBytes: tb},
				{Name: "sdd2", ByID: d.ByID + "-part2", FSType: "zfs_member", Label: "other", SizeBytes: tb},
			}
		},
		"two of the pool's name": func(d *disks.Disk) []disks.Partition {
			return []disks.Partition{
				{Name: "sdd1", ByID: d.ByID + "-part1", FSType: "zfs_member", Label: "data1", SizeBytes: tb},
				{Name: "sdd2", ByID: d.ByID + "-part2", FSType: "zfs_member", Label: "data1", SizeBytes: tb},
			}
		},
		"only another pool's": func(d *disks.Disk) []disks.Partition {
			return []disks.Partition{{Name: "sdd1", ByID: d.ByID + "-part1", FSType: "zfs_member", Label: "other", SizeBytes: tb}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := setup(t, parts)
			if _, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "data1", WipeDisks: true}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "sdd") {
				t.Errorf("should refuse: %v", err)
			}
		})
	}
	t.Run("named partition of another pool", func(t *testing.T) {
		m, inv := setup(t, func(d *disks.Disk) []disks.Partition {
			return []disks.Partition{{Name: "sdd1", ByID: d.ByID + "-part1", FSType: "zfs_member", Label: "other", SizeBytes: tb}}
		})
		inv.Pools[len(inv.Pools)-1].Members[0].Device = id + "-part1"
		if _, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "data1", WipeDisks: true}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "other") {
			t.Errorf("should refuse: %v", err)
		}
	})
}

// Btrfs replication plans from and into a destroyed pool (Phase 24).
func TestDestroyBtrfsReplication(t *testing.T) {
	m, _, _ := destroySetup(t)
	b, _ := m.Store.Backups()
	b.Replication = []config.ReplicationPlan{
		{Name: "from", Subvolumes: []string{"vault/photos"}, Target: config.ReplTarget{Kind: "ssh", User: "root", Host: "b2", Path: "/backup"}},
		{Name: "into", Subvolumes: []string{"cold/x"}, Target: config.ReplTarget{Kind: "local", Path: "/mnt/vault/copies"}},
		{Name: "part", Subvolumes: []string{"vault/docs", "cold/y"}, Target: config.ReplTarget{Kind: "local", Path: "/mnt/vault2/copies"}},
	}
	if err := m.Store.SaveBackups(b); err != nil {
		t.Fatal(err)
	}
	pl, err := m.Plan(context.Background(), Options{Action: "destroy", Pool: "vault"})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"- replication plan from", "- replication plan into", "~ replication plan part: - vault/docs"} {
		if !strings.Contains(pl.Text+"\n", w+"\n") {
			t.Errorf("missing %q in\n%s", w, pl.Text)
		}
	}
}
