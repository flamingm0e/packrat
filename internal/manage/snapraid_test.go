package manage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/platform"
	"packrat/internal/storage"
	"packrat/internal/sys"
)

// The dev VM's SnapRAID array, unmounted: 6 data + 2 parity XFS disks
// whose UUIDs match the content file header in testdata/content.head.
var vmDisks = []struct{ name, label, uuid, role string }{
	{"sda", "d1", "627598bb-c5d4-4351-992a-2bcb201c847c", "data"},
	{"sde", "d2", "404d9457-26ea-47e3-b26a-7efa8cdc99d3", "data"},
	{"sdd", "d3", "6752ecc0-54bf-48a4-8bc4-6fbe22d2faac", "data"},
	{"sdf", "d4", "4560ddda-6c2a-424a-8c4b-2cdac702c5fb", "data"},
	{"sdi", "d5", "b3ff0fdd-0a68-4f68-b4ca-54971f829d04", "data"},
	{"sdc", "d6", "2b64b6ea-1586-4537-a807-08659debefd0", "data"},
	{"sdb", "parity1", "975e87ca-581e-4c41-a5fc-36050cd1b61e", "parity"},
	{"sdh", "parity2", "5b2957c1-ad3b-4922-89d6-d05a0609a7a6", "parity"},
}

func snapSetup(t *testing.T, confOn string) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", ReadOnly: true,
		Files:    map[string]string{"/etc/fstab": "empty"},
		Globs:    map[string][]string{},
		ModTimes: map[string]time.Time{},
		Commands: map[string]string{},
	}
	inv := &inventory.Inventory{CollectedAt: time.Unix(1e9, 0),
		Disks: []disks.Disk{{Name: "vda", System: true, Partitions: []disks.Partition{{Name: "vda4", FSType: "xfs", Mountpoints: []string{"/"}}}}}}
	for i, d := range vmDisks {
		part := d.name + "1"
		byid := fmt.Sprintf("/dev/disk/by-id/wwn-0x5000dec0de%06d-part1", i+1)
		inv.Disks = append(inv.Disks, disks.Disk{Name: d.name, ByID: strings.TrimSuffix(byid, "-part1"),
			Partitions: []disks.Partition{{Name: part, ByID: byid, FSType: "xfs", Label: d.label, UUID: d.uuid, SizeBytes: 4 << 30}}})
		dir := sys.ProbeDir(part)
		f.Commands["mkdir -p "+dir] = ""
		f.Commands["mount -o ro,norecovery,nouuid -t xfs "+byid+" "+dir] = ""
		f.Commands["umount "+dir] = ""
		f.Commands["rmdir "+dir] = ""
		if d.role == "data" {
			f.Globs[dir+"/*"] = []string{dir + "/media", dir + "/snapraid.content"}
			f.Files[dir+"/snapraid.content"] = "content.head"
			f.ModTimes[dir+"/snapraid.content"] = time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
		} else {
			f.Globs[dir+"/*"] = []string{dir + "/snapraid.parity"}
		}
		if part == confOn {
			f.Globs[dir+"/*"] = append(f.Globs[dir+"/*"], dir+"/snapraid.conf")
			f.Files[dir+"/snapraid.conf"] = "snapraid.conf"
		}
	}
	// An ext4 disk with nothing on it, and a btrfs one that is skipped.
	inv.Disks = append(inv.Disks,
		disks.Disk{Name: "sdj", Partitions: []disks.Partition{{Name: "sdj1", ByID: "/dev/disk/by-id/wwn-0x9-part1", FSType: "ext4", UUID: "e1"}}},
		disks.Disk{Name: "sdk", Partitions: []disks.Partition{{Name: "sdk1", ByID: "/dev/disk/by-id/wwn-0xa-part1", FSType: "btrfs"}}})
	dir := sys.ProbeDir("sdj1")
	f.Commands["mkdir -p "+dir] = ""
	f.Commands["mount -o ro,noload -t ext4 /dev/disk/by-id/wwn-0x9-part1 "+dir] = ""
	f.Commands["umount "+dir] = ""
	f.Commands["rmdir "+dir] = ""
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()},
		Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil },
		Platform:  platform.Info{Family: platform.FamilyEL},
		Now:       func() time.Time { return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC) }}
	return m, f
}

func TestProbeRunsInReadOnlyModeAndUnmountsEverything(t *testing.T) {
	m, f := snapSetup(t, "")
	sc, err := m.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sc.Unmounted != 9 || sc.Probe != nil {
		t.Fatalf("before probing: unmounted = %d, probe = %v", sc.Unmounted, sc.Probe)
	}
	pr, err := m.ProbeDisks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pr.Filesystems) != 9 || len(pr.Skipped) != 1 || !strings.Contains(pr.Skipped[0], "sdk1 (btrfs)") {
		t.Fatalf("probed %d, skipped %v", len(pr.Filesystems), pr.Skipped)
	}
	for _, fs := range pr.Filesystems {
		if fs.Error != "" {
			t.Errorf("%s: %s", fs.Partition, fs.Error)
		}
	}
	mounts, umounts := 0, 0
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "mount ") {
			mounts++
			if !strings.Contains(c, "-o ro,") {
				t.Errorf("probe mount without ro: %s", c)
			}
		}
		if strings.HasPrefix(c, "umount ") {
			umounts++
		}
		if strings.HasPrefix(c, "write ") {
			t.Errorf("the probe wrote a file: %s", c)
		}
	}
	if mounts != 9 || umounts != 9 {
		t.Errorf("mounts = %d, umounts = %d", mounts, umounts)
	}
	sc, _ = m.Scan(context.Background())
	var c *Candidate
	for i := range sc.Candidates {
		if sc.Candidates[i].SnapRAID != nil {
			c = &sc.Candidates[i]
		}
	}
	if c == nil {
		t.Fatal("no SnapRAID candidate after probing")
	}
	if c.Pool.Layout != "6 data + 2 parity" || c.Pool.Name != "snapraid" {
		t.Errorf("pool = %+v", c.Pool)
	}
	for _, mb := range c.Pool.Members {
		if mb.Disk == "" {
			t.Errorf("member %s %s not found", mb.Role, mb.Group)
		}
	}
	if c.SnapRAID.Sources[0].Kind != "content" {
		t.Errorf("default source = %v (no config on the disks)", c.SnapRAID.Sources)
	}
}

func TestImportSnapRAIDFromContent(t *testing.T) {
	m, f := snapSetup(t, "")
	if _, err := m.ProbeDisks(context.Background()); err != nil {
		t.Fatal(err)
	}
	o := Options{Action: "import", Pool: "snapraid", As: "media", Mount: "/mnt/media", Diff: true}
	pl, err := m.Plan(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"mount -t xfs /dev/disk/by-id/wwn-0x5000dec0de000001-part1 /mnt/disks/d1",
		"mount -o ro -t xfs /dev/disk/by-id/wwn-0x5000dec0de000007-part1 /mnt/parity/1",
		"/mnt/disks/d1:/mnt/disks/d2:/mnt/disks/d3:/mnt/disks/d4:/mnt/disks/d5:/mnt/disks/d6 /mnt/media mergerfs cache.files=off,category.create=epmfs,moveonenospc=true,minfreespace=1G,posix_acl=true,fsname=media,nofail 0 0", // 4 GiB disks: 1G, as a new pool gets
		"systemctl daemon-reload\nsystemctl start mnt-media.mount",
		"+ data d1 /mnt/disks/d1/",
		"+ 2-parity /mnt/parity/2/snapraid.parity",
		"/dev/disk/by-id/wwn-0x5000dec0de000008-part1 /mnt/parity/2 xfs defaults,nofail,ro 0 0",
		"mkdir -p /var/snapraid",
		"snapraid diff",
	} {
		if !strings.Contains(pl.Text, want) {
			t.Errorf("plan lacks %q:\n%s", want, pl.Text)
		}
	}
	if pl.Pkr != "pkr pool import snapraid --as media --mount /mnt/media --from-content --diff-first" {
		t.Errorf("pkr = %q", pl.Pkr)
	}
	if !slices.ContainsFunc(pl.Warnings, func(w string) bool { return strings.Contains(w, "last sync was 3 days ago") }) {
		t.Errorf("warnings = %v", pl.Warnings)
	}
	// Read-only mode refuses to apply; managing mode writes the config.
	res, err := applyReviewed(t, m, context.Background(), o, "admin")
	if err != nil || res.OK {
		t.Fatalf("read-only apply: %v %+v", err, res)
	}
	f.ReadOnly = false
	f.Commands["snapraid diff"] = ""
	f.Exit = map[string]int{"snapraid diff": 2} // differences found: still fine
	for _, op := range pl.Ops {
		if op.Kind == "run" {
			f.Commands[strings.Join(op.Cmd, " ")] = ""
		}
	}
	m.probe = nil
	if _, err := m.ProbeDisks(context.Background()); err != nil {
		t.Fatal(err)
	}
	res, err = applyReviewed(t, m, context.Background(), o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	conf := f.Written["/etc/snapraid.conf"]
	if !strings.Contains(conf, "data d6 /mnt/disks/d6/") || !strings.Contains(conf, "content /mnt/disks/d1/snapraid.content") {
		t.Errorf("snapraid.conf:\n%s", conf)
	}
	if !strings.Contains(f.Written["/etc/fstab"], " /mnt/media mergerfs cache.files=off") {
		t.Errorf("fstab:\n%s", f.Written["/etc/fstab"])
	}
	ps, _ := m.Store.Pools()
	if len(ps) != 1 || ps[0].ID != "snapraid-media" || !ps[0].ParityReadOnly || ps[0].Mount != "/mnt/media" {
		t.Errorf("record = %+v", ps)
	}
	if len(ps) == 1 {
		if len(ps[0].Disks) < 2 || ps[0].Disks[0].UUID == "" || ps[0].Disks[0].Dir == "" {
			t.Errorf("disk identities = %+v", ps[0].Disks)
		}
	}
	if m.LastProbe() != nil {
		t.Error("the probe should be forgotten after the disks were mounted")
	}
}

func TestImportSnapRAIDFoundConfig(t *testing.T) {
	m, _ := snapSetup(t, "sdb1")
	m.ProbeDisks(context.Background())
	sc, _ := m.Scan(context.Background())
	for _, c := range sc.Candidates {
		if c.SnapRAID != nil && (c.SnapRAID.Sources[0].Kind != "found" || c.SnapRAID.Sources[0].Label != "Found on sdb1") {
			t.Errorf("sources = %+v", c.SnapRAID.Sources)
		}
	}
	pl, err := m.Plan(context.Background(), Options{Action: "import", Pool: "snapraid", Source: "found", ConfigOn: "sdb1"})
	if err != nil {
		t.Fatal(err)
	}
	// The old config's own mount points, mapped by the content file's UUIDs.
	for _, want := range []string{
		"mount -t xfs /dev/disk/by-id/wwn-0x5000dec0de000003-part1 /mnt/data/disk3",
		"mount -o ro -t xfs /dev/disk/by-id/wwn-0x5000dec0de000007-part1 /mnt/parity/1-parity",
	} {
		if !strings.Contains(pl.Text, want) {
			t.Errorf("plan lacks %q:\n%s", want, pl.Text)
		}
	}
	if !strings.Contains(pl.Pkr, "--snapraid-config sdb1:/snapraid.conf") {
		t.Errorf("pkr = %q", pl.Pkr)
	}
	// The old config keeps a content file on the system disk.
	if !strings.Contains(pl.Text, "mkdir -p /var/snapraid") {
		t.Errorf("no folder for /var/snapraid/snapraid.content:\n%s", pl.Text)
	}
}

func TestImportSnapRAIDUploadAndMap(t *testing.T) {
	m, _ := snapSetup(t, "")
	m.ProbeDisks(context.Background())
	ctx := context.Background()
	// Upload: a config whose paths are outside /mnt is refused.
	_, err := m.Plan(ctx, Options{Action: "import", Pool: "snapraid", Source: "upload", Config: "parity /data/p/snapraid.parity\ndata d1 /data/d1/\n"})
	if err == nil || !strings.Contains(err.Error(), "outside /mnt") {
		t.Errorf("upload outside /mnt: %v", err)
	}
	// Map by hand: two data disks and one parity.
	mp := map[string]string{"sda1": "d1", "sde1": "d2", "sdb1": "parity"}
	pl, err := m.Plan(ctx, Options{Action: "import", Pool: "snapraid", Source: "manual", Map: mp})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl.Pkr, "--map sda1=d1,sde1=d2,sdb1=parity") || !strings.Contains(pl.Text, "+ data d2 /mnt/disks/d2/") {
		t.Errorf("manual plan:\n%s\n%s", pl.Pkr, pl.Text)
	}
	for _, bad := range []map[string]string{
		{"sda1": "d1", "sde1": "d1", "sdb1": "parity"},
		{"sda1": "d1", "sdb1": "2-parity"},
		{"sda1": "d1"},
		{"sda1": "d 1", "sdb1": "parity"},
		{"sdz9": "d1", "sdb1": "parity"},
	} {
		if _, err := m.Plan(ctx, Options{Action: "import", Pool: "snapraid", Source: "manual", Map: bad}); err == nil {
			t.Errorf("map %v should be refused", bad)
		}
	}
}

func TestImportSnapRAIDRefusesSecondArray(t *testing.T) {
	m, f := snapSetup(t, "")
	f.Files["/etc/snapraid.conf"] = "snapraid.conf"
	m.ProbeDisks(context.Background())
	if _, err := m.Plan(context.Background(), Options{Action: "import", Pool: "snapraid"}); err == nil || !strings.Contains(err.Error(), "already has /etc/snapraid.conf") {
		t.Errorf("err = %v", err)
	}
	m.probe = nil
	if _, err := m.Plan(context.Background(), Options{Action: "import", Pool: "snapraid"}); err == nil || !strings.Contains(err.Error(), "pool scan --probe") {
		t.Errorf("without a probe: %v", err)
	}
}

func TestUnlock(t *testing.T) {
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{"zfs load-key tank/secure": "", "zfs mount -R tank/secure": "", "zfs load-key tank/keyed": "", "zfs mount -R tank/keyed": ""}}
	inv := &inventory.Inventory{Pools: []inventory.Pool{{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true,
		Locked: []string{"tank/keyed", "tank/secure"},
		Datasets: []storage.Dataset{
			{Name: "tank/secure", EncryptionRoot: "tank/secure", KeyStatus: "unavailable", KeyFormat: "passphrase", KeyLocation: "prompt"},
			{Name: "tank/keyed", EncryptionRoot: "tank/keyed", KeyStatus: "unavailable", KeyFormat: "raw", KeyLocation: "file:///root/tank.key"},
		}}}}
	m := &Manager{Host: f, Store: &config.Store{Dir: t.TempDir()},
		Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil }}
	ctx := context.Background()
	pl, err := m.Plan(ctx, Options{Action: "unlock", Pool: "tank"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pl.NeedsKeys, []string{"tank/secure"}) || !strings.Contains(pl.Text, "zfs load-key tank/keyed\nzfs mount -R tank/keyed") {
		t.Errorf("plan: %v\n%s", pl.NeedsKeys, pl.Text)
	}
	if _, err := applyReviewed(t, m, ctx, Options{Action: "unlock", Pool: "tank"}, "admin"); err == nil {
		t.Error("apply without the passphrase should be refused")
	}
	o := Options{Action: "unlock", Pool: "tank", Keys: map[string]string{"tank/secure": "correct horse"}}
	res, err := applyReviewed(t, m, ctx, o, "admin")
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	if f.Stdin["zfs load-key tank/secure"] != "correct horse\n" || f.Stdin["zfs load-key tank/keyed"] != "" {
		t.Errorf("stdin = %q", f.Stdin)
	}
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "correct horse") {
		t.Error("the passphrase leaked into the result")
	}
	if _, err := m.Plan(ctx, Options{Action: "unlock", Pool: "tank", Dataset: "tank/other"}); err == nil {
		t.Error("unlocking a dataset that is not locked should be refused")
	}
}

// Issue #4: a disk the content file knows by UUID is never replaced by a
// disk that only has the old label.
func TestImportNeverSubstitutesByLabel(t *testing.T) {
	for _, gone := range []string{"sde", "sdb"} { // data d2, parity 1
		m, _ := snapSetup(t, "sdh1")
		inv, _ := m.Inventory(context.Background())
		for i := range inv.Disks {
			if inv.Disks[i].Name == gone {
				inv.Disks[i].Partitions[0].UUID = "11111111-2222-3333-4444-555555555555" // a replacement, same label
			}
		}
		m.ProbeDisks(context.Background())
		_, err := m.Plan(context.Background(), Options{Action: "import", Pool: "snapraid", Source: "found", ConfigOn: "sdh1"})
		if err == nil || !strings.Contains(err.Error(), "is missing") {
			t.Errorf("%s replaced: %v", gone, err)
		}
	}
}

// Issue #5: no two disks on the same or nested mount points.
func TestImportRefusesCollidingMountPoints(t *testing.T) {
	m, _ := snapSetup(t, "")
	m.ProbeDisks(context.Background())
	for _, conf := range []string{
		"parity /mnt/p1/snapraid.parity\ndata d1 /mnt/data/a/\ndata d2 /mnt/data/a/\n",
		"parity /mnt/data/a/p/snapraid.parity\ndata d1 /mnt/data/a/\ndata d2 /mnt/data/b/\n",
	} {
		_, err := m.Plan(context.Background(), Options{Action: "import", Pool: "snapraid", Source: "upload", Config: conf})
		if err == nil || !strings.Contains(err.Error(), "same or nested") {
			t.Errorf("%q: %v", conf, err)
		}
	}
}

// Issue #6: read-only first means no journal replay; parity stays plain ro
// (the first sync remounts it read-write). Issue #28: content file names
// found on the disks are kept.
func TestImportReadOnlyNoReplayAndContentNames(t *testing.T) {
	m, f := snapSetup(t, "")
	dir := sys.ProbeDir("sda1")
	f.Globs[dir+"/*"] = []string{dir + "/media", dir + "/old-array.content"}
	f.Files[dir+"/old-array.content"] = "content.head"
	m.ProbeDisks(context.Background())
	pl, err := m.Plan(context.Background(), Options{Action: "import", Pool: "snapraid", Source: "content", ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"mount -o ro,norecovery -t xfs /dev/disk/by-id/wwn-0x5000dec0de000001-part1 /mnt/disks/d1",
		"mount -o ro -t xfs /dev/disk/by-id/wwn-0x5000dec0de000007-part1 /mnt/parity/1",
		"/mnt/disks/d1 xfs defaults,nofail,ro,norecovery 0 0",
		"+ content /mnt/disks/d1/old-array.content",
		"+ content /mnt/disks/d2/snapraid.content",
	} {
		if !strings.Contains(pl.Text, want) {
			t.Errorf("plan lacks %q", want)
		}
	}
}

// Keep-free for an imported array follows the rule for a new one: 20G,
// or 1G when a data disk is under 400 GB (20G there refused every file).
func TestDefaultMinFree(t *testing.T) {
	big, small := &ProbedFS{SizeBytes: 10e12}, &ProbedFS{SizeBytes: 4 << 30}
	if got := defaultMinFree([]slot{{name: "d1", fs: big}, {parity: 1, fs: small}}); got != "20G" {
		t.Errorf("large data disks (a small parity one) = %s", got)
	}
	if got := defaultMinFree([]slot{{name: "d1", fs: big}, {name: "d2", fs: small}}); got != "1G" {
		t.Errorf("a small data disk = %s", got)
	}
}
