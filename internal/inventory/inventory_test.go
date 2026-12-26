package inventory

import (
	"context"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"packrat/internal/disks"
	"packrat/internal/storage"
	"packrat/internal/sys"
)

// vmFake serves the outputs recorded in the dev VM (testdata/vm).
func vmFake() *sys.Fake {
	f := &sys.Fake{Dir: "testdata/vm",
		Commands: map[string]string{
			"lsblk -J -b -O": "lsblk.json",
			"zpool list -Hp -o name,size,alloc,free,frag,cap,health,altroot": "zpool-list.txt",
			"zpool status -P": "zpool-status.txt",
			"zfs list -Hp -t filesystem,volume -o name,type,used,avail,refer,mountpoint,volsize,compression,encryptionroot,keystatus,keyformat,keylocation,mounted": "zfs-list.txt",
			"zpool import": "zpool-import.txt",
		},
		Missing:  map[string]bool{"mdadm": true},
		Exit:     map[string]int{},
		Files:    map[string]string{"/etc/fstab": "fstab.txt", "/proc/mounts": "mounts.txt", "/proc/mdstat": "mdstat.txt", "/etc/snapraid.conf": "snapraid.conf"},
		ModTimes: map[string]time.Time{"/var/snapraid/snapraid.content": time.Now().Add(-3 * time.Hour)},
		Globs:    map[string][]string{"/mnt/data/*": {"/mnt/data/disk1", "/mnt/data/disk2", "/mnt/data/disk3", "/mnt/data/disk4", "/mnt/data/disk5", "/mnt/data/disk6"}},
	}
	for _, d := range []string{"sda", "sdb", "sdc", "sdd", "sde", "sdf", "sdg", "sdh", "sdi", "sdj", "sdk", "sdl", "sdm", "vda"} {
		key := "smartctl -x --json -n standby,0 /dev/" + d
		f.Commands[key] = "smartctl-sdb.json" // virtual disks: SMART unavailable
		f.Exit[key] = 4
	}
	return f
}

func TestCollectVM(t *testing.T) {
	inv, err := Collect(context.Background(), vmFake())
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Warnings) != 0 {
		t.Errorf("warnings: %v", inv.Warnings)
	}
	if len(inv.Disks) != 14 {
		t.Errorf("disks: %d", len(inv.Disks))
	}
	if len(inv.Pools) != 2 {
		t.Fatalf("pools: %+v", inv.Pools)
	}

	zfs, ok := inv.Pool("NASPool")
	if !ok || zfs.Engine != "zfs" || zfs.Health != "healthy" || zfs.Layout != "2 × mirror · 4 disks" {
		t.Errorf("zfs pool: %+v", zfs)
	}
	for _, m := range zfs.Members {
		if m.Disk == "" || m.Role != "mirror" {
			t.Errorf("zfs member not matched to a disk: %+v", m)
		}
	}
	if zfs.SizeBytes != 4055015424+15708545024 || zfs.Mountpoint != "/NASPool" {
		t.Errorf("zfs size/mount: %d %q", zfs.SizeBytes, zfs.Mountpoint)
	}

	sr, ok := inv.Pool("mediaPool")
	if !ok || sr.Engine != "snapraid" || sr.Mountpoint != "/mnt/media" || sr.Health != "healthy" {
		t.Fatalf("snapraid pool: %+v", sr)
	}
	roles := map[string]int{}
	for _, m := range sr.Members {
		roles[m.Role]++
		if m.Disk == "" {
			t.Errorf("snapraid member without disk: %+v", m)
		}
	}
	if roles["data"] != 6 || roles["parity"] != 2 {
		t.Errorf("roles: %v", roles)
	}
	if sr.Layout != "6 data + 2 parity · mergerfs" {
		t.Errorf("layout: %q", sr.Layout)
	}

	usage := map[string]string{}
	for _, d := range inv.Disks {
		if d.Usage != nil {
			usage[d.Name] = d.Usage.Pool + "/" + d.Usage.Role
		}
	}
	// sdb is parity1, sda is d1, sdj is the Docker disk, vda the system disk.
	want := map[string]string{"sda": "mediaPool/data", "sdb": "mediaPool/parity", "sdm": "NASPool/mirror", "sdj": "/var/lib/docker/ext4", "vda": "system/system"}
	for d, w := range want {
		if usage[d] != w {
			t.Errorf("usage of %s: got %q, want %q", d, usage[d], w)
		}
	}
	for _, d := range inv.Disks {
		if d.SMART == nil || d.SMART.Available || d.SMART.Error != "" {
			t.Errorf("SMART on virtual disk %s: %+v", d.Name, d.SMART)
		}
	}
}

func TestBuildDegradedSnapRAID(t *testing.T) {
	data, _ := os.ReadFile("testdata/vm/lsblk.json")
	ds, _ := disks.ParseLsblk(data)
	// Unmount disk 6 by dropping its mountpoint.
	for i := range ds {
		for j := range ds[i].Partitions {
			if len(ds[i].Partitions[j].Mountpoints) > 0 && ds[i].Partitions[j].Mountpoints[0] == "/mnt/data/disk6" {
				ds[i].Partitions[j].Mountpoints = nil
			}
		}
	}
	conf, _ := os.ReadFile("testdata/vm/snapraid.conf")
	sr := storage.ParseSnapRAIDConf(conf)
	_, pools := Build(ds, nil, nil, sr, nil, time.Now())
	if len(pools) != 1 || pools[0].Health != "degraded" || pools[0].Name != "snapraid" {
		t.Errorf("pool with an unmounted data disk: %+v", pools)
	}
}

func TestServiceCaches(t *testing.T) {
	s := &Service{Runner: vmFake(), TTL: time.Minute}
	a, err := s.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.Get(context.Background())
	if a != b {
		t.Error("second Get within the TTL should return the cached inventory")
	}
}

// Issue #8: a missing SnapRAID disk keeps the pool degraded even when the
// mergerfs pool is down too.
func TestSnapRAIDMissingDiskAndMergerfsDown(t *testing.T) {
	ds := []disks.Disk{{Name: "sda", Partitions: []disks.Partition{{Name: "sda1", Mountpoints: []string{"/mnt/disks/d1"}, FSSize: 10, FSUsed: 5}}}}
	sr := &storage.SnapRAID{Data: []storage.DataDisk{{Name: "d1", Path: "/mnt/disks/d1/"}, {Name: "d2", Path: "/mnt/disks/d2/"}},
		Parity: []storage.ParityLevel{{Level: 1, Files: []string{"/mnt/disks/d1/x.parity"}}}}
	p := snapraidPool(sr, &storage.MergerFS{FSName: "media", Mountpoint: "/mnt/media", Mounted: false}, newIndex(ds), time.Now())
	if p.Health != "degraded" {
		t.Errorf("health = %s", p.Health)
	}
}

// Issue #15: names that differ only in case or punctuation get different
// IDs.
func TestPoolIDsDontCollide(t *testing.T) {
	seen := map[string]string{}
	for _, n := range []string{"Tank", "tank", "md/fast", "md-fast", "md_fast", "a.b", "a_2eb"} {
		id := ID("zfs", n)
		if prev, ok := seen[id]; ok {
			t.Errorf("%q and %q share the ID %s", prev, n, id)
		}
		seen[id] = n
	}
	if ID("zfs", "NASPool") != "zfs-NASPool" || ID("mdadm", "md/fast") != "mdadm-md_2ffast" {
		t.Errorf("ids: %s %s", ID("zfs", "NASPool"), ID("mdadm", "md/fast"))
	}
}

// Members named by ata-, scsi- or nvme- model links still match their
// disks, so the pool's own disks don't count as stray and zpool import
// isn't run on every collection (#38).
func TestZFSMembersByModelLinks(t *testing.T) {
	f := vmFake()
	f.Commands["zpool status -P"] = "zpool-status-ata.txt"
	delete(f.Commands, "zpool import")
	inv, err := Collect(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	zfs, ok := inv.Pool("NASPool")
	if !ok {
		t.Fatal("no NASPool")
	}
	want := map[string]bool{"sdm": true, "sdl": true, "sdk": true, "sdi": true}
	for _, m := range zfs.Members {
		if !want[m.Disk] {
			t.Errorf("member not matched: %+v", m)
		}
	}
	for _, c := range f.Calls {
		if c == "zpool import" {
			t.Error("zpool import ran: the pool's own disks counted as stray")
		}
	}
}

// An exported pool named like a running one gets its numeric id in its ID
// (#50).
func TestDuplicateZFSNames(t *testing.T) {
	_, pools := Build(nil, []storage.ZPool{{Name: "tank", Imported: true, State: "ONLINE"}, {Name: "tank", GUID: "1234567890", State: "ONLINE"}}, nil, nil, nil, time.Now())
	if len(pools) != 2 || pools[0].ID != "zfs-tank" || pools[1].ID != "zfs-tank-1234567890" {
		t.Fatalf("ids = %s %s", pools[0].ID, pools[1].ID)
	}
	inv := &Inventory{Pools: pools}
	if p, _ := inv.Pool("tank"); !p.Imported {
		t.Error("Pool by name: the running one")
	}
	if p, _ := inv.Importable("tank"); p.Imported || p.UUID != "1234567890" {
		t.Errorf("Importable by name = %+v", p)
	}
}

// A hot spare in use is counted once (#52).
func TestSpareInUseCountedOnce(t *testing.T) {
	b, err := os.ReadFile("../storage/testdata/synthetic-zpool-status-spare.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, pools := Build(nil, storage.ParseZpoolStatus(b), nil, nil, nil, time.Now())
	if pools[0].Layout != "mirror · 3 disks" || len(pools[0].Members) != 3 {
		t.Errorf("layout %q members %+v", pools[0].Layout, pools[0].Members)
	}
}

// NVMe links with a namespace suffix (nvme-MODEL_SERIAL_1, as newer udev
// makes them) match their disk too (#93).
func TestNVMeNamespaceLinks(t *testing.T) {
	ds := []disks.Disk{{Name: "nvme0n1", Path: "/dev/nvme0n1", Serial: "S5GXNX0R123456", ByID: "/dev/disk/by-id/nvme-eui.0025385b01234567"},
		{Name: "nvme1n1", Path: "/dev/nvme1n1", Serial: "S5GXNX0R999999_1", ByID: "/dev/disk/by-id/nvme-eui.0025385b07654321"}}
	ix := newIndex(ds)
	for link, want := range map[string]string{
		"/dev/disk/by-id/nvme-Samsung_SSD_980_PRO_1TB_S5GXNX0R123456-part1":   "nvme0n1",
		"/dev/disk/by-id/nvme-Samsung_SSD_980_PRO_1TB_S5GXNX0R123456_1-part1": "nvme0n1",
		"/dev/disk/by-id/nvme-Samsung_SSD_980_PRO_1TB_S5GXNX0R123456_1":       "nvme0n1",
		"/dev/disk/by-id/nvme-Samsung_SSD_980_PRO_1TB_S5GXNX0R999999_1":       "nvme1n1", // a serial that itself ends in _1
		"/dev/disk/by-id/nvme-Samsung_SSD_980_PRO_1TB_S5GXNX0R000000_1":       "",
	} {
		if got := ix.disk(link); got != want {
			t.Errorf("%s = %q, want %q", link, got, want)
		}
	}
}

// zpool failing for a moment (while ZFS is updated) leaves ZFS unread:
// its pools are unknown, not missing, so no alert takes them for offline.
func TestCollectZFSUnread(t *testing.T) {
	f := vmFake()
	f.Exit["zpool list -Hp -o name,size,alloc,free,frag,cap,health,altroot"] = 1
	inv, err := Collect(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := inv.Pool("NASPool"); ok || !slices.Contains(inv.Unread, "zfs") {
		t.Errorf("unread %v, pools %+v", inv.Unread, inv.Pools)
	}
	if inv, _ := Collect(context.Background(), vmFake()); len(inv.Unread) != 0 {
		t.Errorf("all read: unread %v", inv.Unread)
	}
}

// gated is a host whose disk listing waits until it is let through, and
// counts the listings.
type gated struct {
	*sys.Fake
	mu    sync.Mutex
	runs  int
	gate  chan struct{} // nil: don't wait
	began chan struct{}
}

func (g *gated) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == "lsblk" {
		g.mu.Lock()
		g.runs++
		gate := g.gate
		g.mu.Unlock()
		if gate != nil {
			g.began <- struct{}{}
			<-gate
		}
	}
	return g.Fake.Run(ctx, name, args...)
}

func (g *gated) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.runs
}

// A page that polls as often as the TTL doesn't wait for a collection on
// every poll (the Jobs page did): a cached inventory past the TTL is
// returned at once and collected again behind the answer, once.
func TestServiceServesStaleWhileItCollects(t *testing.T) {
	g := &gated{Fake: vmFake(), began: make(chan struct{}, 8)}
	s := &Service{Runner: g, TTL: time.Minute}
	ctx := context.Background()
	a, err := s.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a.CollectedAt = time.Now().Add(-90 * time.Second) // past the TTL
	g.mu.Lock()
	g.gate = make(chan struct{})
	g.mu.Unlock()
	for i := 0; i < 3; i++ {
		if b, err := s.Get(ctx); err != nil || b != a { // would hang here if it waited
			t.Fatalf("Get past the TTL = %p %v, want the cached %p", b, err, a)
		}
	}
	<-g.began
	close(g.gate)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, _ := s.Get(ctx); b != a {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the collection behind the answer never replaced the cached inventory")
		}
		time.Sleep(time.Millisecond)
	}
	if n := g.count(); n != 2 {
		t.Errorf("%d collections, want 2: the first, and one for the three stale reads", n)
	}
}

// An inventory too old to show, or dropped by Invalidate, is never
// returned: Get waits for a fresh one. A collection that began before
// Invalidate doesn't become the cached inventory.
func TestServiceWaitsWhenTooOldOrInvalidated(t *testing.T) {
	g := &gated{Fake: vmFake(), began: make(chan struct{}, 8)}
	s := &Service{Runner: g, TTL: time.Minute}
	ctx := context.Background()
	a, _ := s.Get(ctx)
	a.CollectedAt = time.Now().Add(-staleFor * time.Minute)
	b, err := s.Get(ctx)
	if err != nil || b == a {
		t.Fatalf("an inventory %d TTLs old was served (%v)", staleFor, err)
	}

	// a collection runs behind a stale read; then something changes
	b.CollectedAt = time.Now().Add(-90 * time.Second)
	g.mu.Lock()
	g.gate = make(chan struct{})
	g.mu.Unlock()
	s.Get(ctx) //nolint:errcheck
	<-g.began
	s.Invalidate()
	got := make(chan *Inventory)
	go func() {
		inv, _ := s.Get(ctx)
		got <- inv
	}()
	<-g.began // the look after the change has begun
	select {
	case inv := <-got:
		t.Fatalf("Get after Invalidate returned %p without waiting for its own look", inv)
	case <-time.After(20 * time.Millisecond):
	}
	close(g.gate)
	c := <-got
	if c == nil || c == b {
		t.Fatal("Get after Invalidate didn't return a fresh inventory")
	}
	// both looks are over; the cached one is the look made after the change
	deadline := time.Now().Add(5 * time.Second)
	for g.count() < 4 || func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.flight != nil }() {
		if time.Now().After(deadline) {
			t.Fatal("collections didn't finish")
		}
		time.Sleep(time.Millisecond)
	}
	if d, _ := s.Get(ctx); d != c {
		t.Error("the look that began before Invalidate replaced the one made after it")
	}
}

// A request that gives up doesn't wait on, or cancel, the collection.
func TestServiceGetHonorsContext(t *testing.T) {
	g := &gated{Fake: vmFake(), began: make(chan struct{}, 8), gate: make(chan struct{})}
	s := &Service{Runner: g, TTL: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Get(ctx); err == nil {
		t.Fatal("Get with a canceled context returned no error")
	}
	close(g.gate)
	if inv, err := s.Get(context.Background()); err != nil || inv == nil {
		t.Fatalf("the collection it started was lost: %v", err)
	}
}
