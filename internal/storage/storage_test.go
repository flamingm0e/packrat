package storage

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

func read(t *testing.T, f string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseZpoolStatusVM(t *testing.T) {
	pools := ParseZpoolStatus(read(t, "vm-zpool-status.txt"))
	if len(pools) != 1 || pools[0].Name != "NASPool" || pools[0].State != "ONLINE" {
		t.Fatalf("pools: %+v", pools)
	}
	v := pools[0].Vdevs
	if len(v) != 2 || v[0].Type != "mirror" || len(v[0].Devices) != 2 || len(v[1].Devices) != 2 {
		t.Fatalf("vdevs: %+v", v)
	}
	if v[0].Devices[0].Path != "/dev/disk/by-id/wwn-0x5000dec0de000021-part1" {
		t.Errorf("member path: %q", v[0].Devices[0].Path)
	}
	if pools[0].Errors != "No known data errors" {
		t.Errorf("errors: %q", pools[0].Errors)
	}
}

func TestParseZpoolStatusNAS(t *testing.T) {
	// Real layout of the reference NAS (zpool status without -P).
	p := ParseZpoolStatus(read(t, "nas-zpool-status.txt"))
	if len(p) != 1 || p[0].Name != "NASPool" || len(p[0].Vdevs) != 2 {
		t.Fatalf("pools: %+v", p)
	}
	if p[0].Scan == "" || p[0].Vdevs[1].Name != "mirror-1" || p[0].Vdevs[1].Devices[0].Path != "wwn-0x5000aaaa0000000b" && p[0].Vdevs[1].Devices[0].Path == "" {
		t.Errorf("scan/vdevs: %q %+v", p[0].Scan, p[0].Vdevs)
	}
}

func TestParseZpoolStatusDegraded(t *testing.T) {
	p := ParseZpoolStatus(read(t, "synthetic-zpool-status-degraded.txt"))[0]
	if p.State != "DEGRADED" || p.Status == "" {
		t.Fatalf("state/status: %+v", p)
	}
	if want := "resilver in progress"; len(p.Scan) < len(want) || p.Scan[:len(want)] != want {
		t.Errorf("scan: %q", p.Scan)
	}
	classes := map[string]int{}
	for _, v := range p.Vdevs {
		classes[v.Class]++
	}
	if classes["data"] != 1 || classes["log"] != 1 || classes["cache"] != 1 || classes["spare"] != 1 {
		t.Errorf("classes: %v (%+v)", classes, p.Vdevs)
	}
	raidz := p.Vdevs[0]
	if raidz.Type != "raidz2" || len(raidz.Devices) != 5 {
		t.Errorf("raidz2 members (incl. replacing): %+v", raidz.Devices)
	}
	var unavail, resilver bool
	for _, d := range raidz.Devices {
		unavail = unavail || d.State == "UNAVAIL"
		resilver = resilver || d.Note == "(resilvering)"
	}
	if !unavail || !resilver {
		t.Errorf("replacing members not captured: %+v", raidz.Devices)
	}
}

func TestDetectZFSVM(t *testing.T) {
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"zpool list -Hp -o name,size,alloc,free,frag,cap,health,altroot": "vm-zpool-list.txt",
		"zpool status -P": "vm-zpool-status.txt",
		"zfs list -Hp -t filesystem,volume -o name,type,used,avail,refer,mountpoint,volsize,compression,encryptionroot,keystatus,keyformat,keylocation,mounted": "vm-zfs-list.txt",
		"zpool import": "vm-zpool-import.txt",
	}}
	pools, err := DetectZFS(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 1 || !pools[0].Imported || pools[0].Size != 20401094656 {
		t.Fatalf("pools: %+v", pools)
	}
	var vols, fss int
	for _, d := range pools[0].Datasets {
		if d.Type == "volume" {
			vols++
		} else {
			fss++
		}
	}
	if vols != 2 || fss != 5 {
		t.Errorf("datasets: %d volumes, %d filesystems", vols, fss)
	}
	none, err := DetectZFS(context.Background(), &sys.Fake{Missing: map[string]bool{"zpool": true}})
	if err != nil || none != nil {
		t.Errorf("missing zpool should mean no ZFS: %v %v", none, err)
	}
}

func TestMdstat(t *testing.T) {
	if a := ParseMdstat(read(t, "vm-mdstat")); len(a) != 0 {
		t.Errorf("empty mdstat: %+v", a)
	}
	a := ParseMdstat(read(t, "synthetic-mdstat"))
	if len(a) != 2 {
		t.Fatalf("arrays: %+v", a)
	}
	if a[0].Name != "md127" || a[0].Level != "raid1" || a[0].Degraded || len(a[0].Members) != 2 {
		t.Errorf("md127: %+v", a[0])
	}
	if !a[1].Degraded || a[1].Status != "[UU_U]" || a[1].Progress == "" || !a[1].Members[1].Faulty {
		t.Errorf("md0: %+v", a[1])
	}
	// mdadm not installed (like the dev VM): mdstat only, no error.
	f := &sys.Fake{Dir: "testdata", Files: map[string]string{"/proc/mdstat": "synthetic-mdstat"}, Missing: map[string]bool{"mdadm": true}}
	arr, err := DetectMD(context.Background(), f, nil)
	if err != nil || len(arr) != 2 {
		t.Errorf("DetectMD without mdadm: %v %+v", err, arr)
	}
	f.Files["/proc/mounts"] = "synthetic-mounts"
	f.Commands = map[string]string{"lsblk -b -n -d -o FSSIZE,FSUSED /dev/md0": "lsblk-md0-fs.txt"}
	arr, _ = DetectMD(context.Background(), f, nil)
	for _, x := range arr {
		if want := map[string]string{"md0": "/srv/fast disk"}[x.Name]; x.Mountpoint != want {
			t.Errorf("%s mounted at %q, want %q", x.Name, x.Mountpoint, want)
		}
		// a mounted array's filesystem size, as lsblk gives it (the
		// Debian dev VM's raid1 of two 2 GiB disks)
		if x.Name == "md0" && (x.FSSize != 2077229056 || x.FSUsed != 73654272) {
			t.Errorf("md0 size = %d, used %d", x.FSSize, x.FSUsed)
		}
	}
	f2 := &sys.Fake{Dir: "testdata", Files: map[string]string{"/proc/mdstat": "vm-mdstat"},
		Commands: map[string]string{"mdadm --examine --export /dev/sdx1": "synthetic-mdadm-examine-export.txt",
			"mdadm --examine --export /dev/sdy1": "synthetic-mdadm-examine-export.txt"}}
	arr, _ = DetectMD(context.Background(), f2, []string{"/dev/sdx1", "/dev/sdy1"})
	if len(arr) != 1 || arr[0].Assembled || arr[0].UUID != "aaaa:bbbb:cccc:dddd" || len(arr[0].Members) != 2 || arr[0].Members[1].Device != "sdy1" || arr[0].Level != "raid1" || arr[0].Name != "md/old" {
		t.Errorf("unassembled array (one entry, both members): %+v", arr)
	}
}

func TestSnapRAID(t *testing.T) {
	for _, file := range []string{"vm-snapraid.conf", "nas-snapraid.conf"} {
		s := ParseSnapRAIDConf(read(t, file))
		if len(s.Parity) != 2 || s.Parity[1].Level != 2 || len(s.Data) != 6 || len(s.Content) != 7 {
			t.Errorf("%s: %+v", file, s)
		}
		if s.Data[0].Name != "d1" || s.Data[0].Path != "/mnt/data/disk1/" || s.BlockSize != 256 || s.Autosave != 500 {
			t.Errorf("%s data/settings: %+v", file, s)
		}
		if dirs := s.ParityDirs(); dirs[1][0] != "/mnt/parity/1-parity" {
			t.Errorf("%s parity dirs: %v", file, dirs)
		}
	}
	// tabs between the words (#51)
	tabs := ParseSnapRAIDConf([]byte("parity\t/mnt/parity1/snapraid.parity\n2-parity \t/mnt/parity2/snapraid.parity\ndata\td1\t/mnt/disk1/\ndisk d2  /mnt/disk2/\ncontent\t/var/snapraid.content\n"))
	if len(tabs.Parity) != 2 || len(tabs.Data) != 2 || tabs.Data[0] != (DataDisk{Name: "d1", Path: "/mnt/disk1/"}) || tabs.Data[1].Path != "/mnt/disk2/" || tabs.Parity[1].Files[0] != "/mnt/parity2/snapraid.parity" || len(tabs.Content) != 1 {
		t.Errorf("tabs: %+v", tabs)
	}
	when := time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
	f := &sys.Fake{Dir: "testdata", Files: map[string]string{"/etc/snapraid.conf": "vm-snapraid.conf"},
		ModTimes: map[string]time.Time{"/var/snapraid/snapraid.content": when, "/mnt/data/disk1/snapraid.content": when.Add(-time.Hour)}}
	s, err := DetectSnapRAID(f)
	if err == nil && s != nil && s.LastSync != nil {
		t.Error("DetectSnapRAID must not touch content files")
	}
	s.SetLastSync(f, []string{"/var/snapraid/snapraid.content", "/mnt/data/disk1/snapraid.content"})
	if err != nil || s == nil || s.LastSync == nil || !s.LastSync.Equal(when) {
		t.Errorf("DetectSnapRAID: %v %+v", err, s)
	}
	if s, _ := DetectSnapRAID(&sys.Fake{}); s != nil {
		t.Error("no config should mean no SnapRAID")
	}
}

func TestMergerFS(t *testing.T) {
	branches := []string{"/mnt/data/disk1", "/mnt/data/disk2", "/mnt/data/disk3", "/mnt/data/disk4", "/mnt/data/disk5", "/mnt/data/disk6"}
	for _, fstab := range []string{"vm-fstab", "nas-fstab"} {
		f := &sys.Fake{Dir: "testdata", Files: map[string]string{"/etc/fstab": fstab, "/proc/mounts": "vm-mounts"},
			Globs: map[string][]string{"/mnt/data/*": branches}}
		pools, err := DetectMergerFS(f)
		if err != nil || len(pools) != 1 {
			t.Fatalf("%s: %v %+v", fstab, err, pools)
		}
		p := pools[0]
		if p.Mountpoint != "/mnt/media" || p.FSName != "mediaPool" || !p.Mounted || !p.InFstab {
			t.Errorf("%s: %+v", fstab, p)
		}
		if p.CreatePolicy != "lfs" || !p.MoveOnENOSPC || len(p.Branches) != 6 || p.BranchSpec != "/mnt/data/*" {
			t.Errorf("%s options: %+v", fstab, p)
		}
	}
}

func TestParseContentHeader(t *testing.T) {
	b, err := os.ReadFile("testdata/vm-snapraid.content.head")
	if err != nil {
		t.Fatal(err)
	}
	h, err := ParseContentHeader(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Data) != 6 || h.Data[0].Name != "d1" || h.Data[0].UUID != "627598bb-c5d4-4351-992a-2bcb201c847c" || h.Data[5].Name != "d6" {
		t.Errorf("data = %+v", h.Data)
	}
	if len(h.Parity) != 2 || h.Parity[0].Level != 1 || h.Parity[0].UUID != "975e87ca-581e-4c41-a5fc-36050cd1b61e" || h.Parity[1].Level != 2 {
		t.Errorf("parity = %+v", h.Parity)
	}
	if _, err := ParseContentHeader(b[:40]); err == nil {
		t.Error("a cut-short header should fail")
	}
	if _, err := ParseContentHeader([]byte("hello world, not snapraid")); err == nil {
		t.Error("not a content file should fail")
	}
	// SnapRAID 15.2 (SNAPCNT3: 'y', then parity as 'Q' with its split
	// files), from the fresh Rocky VM (Phase 12). Only d2 held data, so
	// only d2 is mapped.
	b, err = os.ReadFile("testdata/snapraid-15.content")
	if err != nil {
		t.Fatal(err)
	}
	h, err = ParseContentHeader(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Data) != 1 || h.Data[0].Name != "d2" || h.Data[0].UUID != "194cd862-55a0-43b0-90fc-775eb3da42dd" {
		t.Errorf("15.2 data = %+v", h.Data)
	}
	if len(h.Parity) != 1 || h.Parity[0].Level != 1 || h.Parity[0].UUID != "5b2b5389-ba0e-41d6-97ea-d91be6b30493" {
		t.Errorf("15.2 parity = %+v", h.Parity)
	}
}

// dRAID: the type is draid2, and a distributed spare is a device (#53).
func TestParseZpoolStatusDRAID(t *testing.T) {
	p := ParseZpoolStatus(read(t, "synthetic-zpool-status-draid.txt"))[0]
	if len(p.Vdevs) != 2 || p.Vdevs[0].Type != "draid2" || p.Vdevs[0].Name != "draid2:4d:8c:1s-0" || len(p.Vdevs[0].Devices) != 9 {
		t.Fatalf("vdevs = %+v", p.Vdevs)
	}
	if sp := p.Vdevs[1]; sp.Class != "spare" || sp.Type != "disk" || len(sp.Devices) != 1 || sp.Devices[0].Path != "draid2-0-0" {
		t.Errorf("distributed spare = %+v", sp)
	}
}

// An empty snapraid.conf (left by destroying the array) or one with only
// comments is no array.
func TestDetectSnapRAIDEmpty(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []string{"", "# nothing here\n"} {
		if err := os.WriteFile(dir+"/snapraid.conf", []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
		f := &sys.Fake{Dir: dir, Files: map[string]string{"/etc/snapraid.conf": "snapraid.conf"}}
		if s, err := DetectSnapRAID(f); err != nil || s != nil {
			t.Errorf("%q: %+v %v", c, s, err)
		}
	}
}

// #136: while Secure Boot rejects the ZFS module, Packrat runs no zpool
// (each one made the kernel retry the load and log "Loading of module
// with unavailable key is rejected" on the console).
func TestDetectZFSSecureBootBlocked(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(dir+"/lockdown", []byte("none [integrity] confidentiality\n"), 0o644)
	os.WriteFile(dir+"/mok", []byte("/var/lib/dkms/mok.pub is not enrolled\n"), 0o644)
	f := &sys.Fake{Dir: dir, Files: map[string]string{"/sys/kernel/security/lockdown": "lockdown"},
		Commands: map[string]string{"mokutil --test-key /var/lib/dkms/mok.pub": "mok"},
		ModTimes: map[string]time.Time{"/var/lib/dkms/mok.pub": time.Unix(1, 0)}}
	pools, err := DetectZFS(context.Background(), f)
	if err == nil || !strings.Contains(err.Error(), "Secure Boot") || len(pools) != 0 {
		t.Errorf("blocked: %v %v", pools, err)
	}
	if ScanImportable(context.Background(), f) != nil {
		t.Error("scanned for importable pools")
	}
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "zpool") {
			t.Errorf("ran %q while the module can't load", c)
		}
	}
}

// An encrypted Fedora root: subvolumes at / and /home, and the top level
// mounted under /mnt too. The top is the mount shown, but every mount is
// kept, so the system's own filesystem is known (#179).
func TestBtrfsMountsKeepsEveryTarget(t *testing.T) {
	data := []byte("/dev/mapper/luks-1b2c / btrfs rw,relatime,seclabel,compress=zstd:1,subvolid=256,subvol=/root 0 0\n" +
		"/dev/mapper/luks-1b2c /home btrfs rw,relatime,seclabel,compress=zstd:1,subvolid=257,subvol=/home 0 0\n" +
		"/dev/mapper/luks-1b2c /mnt/top btrfs rw,relatime,seclabel,subvolid=5,subvol=/ 0 0\n" +
		"/dev/sdw1 /mnt/fast btrfs rw,relatime,subvolid=5,subvol=/ 0 0\n")
	ms := btrfsMounts(data)
	if len(ms) != 2 {
		t.Fatalf("mounts = %+v", ms)
	}
	for _, m := range ms {
		if m.source == "/dev/mapper/luks-1b2c" && (m.target != "/mnt/top" || !slices.Equal(m.all, []string{"/", "/home", "/mnt/top"})) {
			t.Errorf("root = %+v", m)
		}
	}
}

// zpool import has one status: a pool with features to upgrade doesn't say
// that another system never exported it. The pool's label does.
func TestImportableNotExported(t *testing.T) {
	list := "  pool: tank\n    id: 42\n state: ONLINE\nstatus: Some supported features are not enabled on the pool.\nconfig:\n\n\ttank      ONLINE\n\t  mirror-0  ONLINE\n\t    wwn-0x5000dec0de000021  ONLINE\n\t    wwn-0x5000dec0de000022  ONLINE\n"
	label, err := os.ReadFile("testdata/zdb-label-active.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, label  string
		held, status bool
	}{
		{"never exported", string(label), true, true},
		{"exported", strings.Replace(string(label), "state: 0", "state: 1", 1), false, false},
	} {
		dir := t.TempDir()
		for n, s := range map[string]string{"import": list, "label": c.label, "hostid": "\x01\x02\x03\x04"} {
			if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		f := &sys.Fake{Dir: dir, Commands: map[string]string{"zpool import": "import", "zdb -l wwn-0x5000dec0de000021": "label"}, Files: map[string]string{"/etc/hostid": "hostid"}}
		ps := ScanImportable(context.Background(), f)
		if len(ps) != 1 || ps[0].NotExported != c.held || strings.Contains(ps[0].Status, "another system (old-nas)") != c.status {
			t.Errorf("%s: %+v", c.name, ps)
		}
	}
}
