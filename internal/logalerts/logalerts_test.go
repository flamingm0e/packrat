package logalerts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/notify"
	"packrat/internal/sys"
	"packrat/internal/syslogs"
)

// Lines recorded on AlmaLinux 10 and Debian 13 (kernels 6.12), but for the
// link and controller ones: a fake disk has none, so those are as published
// logs have them. kind "" means no alert.
var kernelLines = []struct{ msg, event, kind, dev string }{
	{"critical medium error, dev sdy, sector 4660 op 0x0:(READ) flags 0x800 phys_seg 1 prio class 2", DiskErrors, read, "sdy"},
	{"device offline error, dev sdy, sector 0 op 0x1:(WRITE) flags 0x800 phys_seg 1 prio class 2", DiskErrors, offline, "sdy"},
	{"I/O error, dev nvme0n1, sector 80 op 0x1:(WRITE) flags 0x0 phys_seg 1 prio class 2", DiskErrors, write, "nvme0n1"},
	{"blk_update_request: I/O error, dev sdb, sector 1953525040 op 0x0:(READ) flags 0x0 phys_seg 1 prio class 0", DiskErrors, read, "sdb"},
	{"Buffer I/O error on dev sdy, logical block 16385, lost sync page write", DiskErrors, write, "sdy"},
	{"Buffer I/O error on dev sdy1, logical block 0, async page read", DiskErrors, read, "sdy"},
	{"critical target error, dev sde, sector 80 op 0x3:(DISCARD) flags 0x800 phys_seg 1 prio class 2", "", "", ""},
	{"operation not supported error, dev sde, sector 80 op 0x9:(WRITE_ZEROES) flags 0x800 phys_seg 0 prio class 2", "", "", ""},
	{"I/O error, dev fd0, sector 0 op 0x0:(READ) flags 0x0 phys_seg 1 prio class 2", "", "", ""},
	{"I/O error, dev sr0, sector 0 op 0x0:(READ) flags 0x0 phys_seg 1 prio class 2", "", "", ""},
	{"Buffer I/O error on dev dm-0, logical block 5, async page read", "", "", ""},
	{"sd 34:0:0:0: [sdy] tag#154 Add. Sense: Unrecovered read error", "", "", ""},
	{"ata3: hard resetting link", DiskErrors, reset, "ata3"},
	{"ata3: SATA link up 6.0 Gbps (SStatus 133 SControl 300)", "", "", ""},
	{"ata3.00: exception Emask 0x10 SAct 0x78 SErr 0x280100 action 0x6 frozen", "", "", ""},
	{"sd 0:0:3:0: attempting task abort!scmd(0x00000000d1c8e3bd), outstanding for 30336 ms & timeout 30000 ms", DiskErrors, reset, "0:0:3:0"},
	{"sd 0:0:3:0: Power-on or device reset occurred", "", "", ""},
	{"mpt3sas_cm0: sending diag reset !!", DiskErrors, reset, "mpt3sas_cm0"},
	{"mpt3sas0: sending diag reset !!", DiskErrors, reset, "mpt3sas0"},
	{"nvme nvme0: I/O 256 QID 89 timeout, reset controller", DiskErrors, reset, "nvme0"},
	{"nvme nvme0: controller is down; will reset: CSTS=0xffffffff, PCI_STATUS=0x10", DiskErrors, reset, "nvme0"},

	{"EXT4-fs error (device loop0): ext4_dx_csum_verify:502: inode #65537: comm ls: dir seems corrupt?  Run e2fsck -D.", Filesystem, damage, "loop0"},
	{"EXT4-fs (sdy): shut down requested (2)", Filesystem, readonly, "sdy"},
	{"EXT4-fs (sda2): Remounting filesystem read-only", Filesystem, readonly, "sda2"},
	{"EXT4-fs (sda2): error count since last fsck: 3", Filesystem, damage, "sda2"},
	{"Aborting journal on device sdy-8.", Filesystem, readonly, "sdy"},
	{"JBD2: I/O error when updating journal superblock for sdy-8.", Filesystem, damage, "sdy"},
	{"EXT4-fs (sda2): mounted filesystem 5a0e2c1e-0000-4000-8000-000000000000 r/w with ordered data mode. Quota mode: none.", "", "", ""},
	{"EXT4-fs (sda2): re-mounted 5a0e2c1e-0000-4000-8000-000000000000 ro.", "", "", ""},
	{"XFS (loop0): Metadata corruption detected at xfs_dir3_data_reada_verify+0x29/0x70 [xfs], xfs_dir3_data_reada block 0x60", Filesystem, damage, "loop0"},
	{"XFS (loop0): Unmount and run xfs_repair", Filesystem, damage, "loop0"},
	{"XFS (dm-0): Filesystem has been shut down due to log error (0x2).", Filesystem, readonly, "dm-0"},
	{"XFS (dm-0): Mounting V5 Filesystem 5a0e2c1e-0000-4000-8000-000000000000", "", "", ""},
	{"XFS (dm-0): Ending clean mount", "", "", ""},
	{"BTRFS warning (device loop0): csum failed root 5 ino 558 off 0 csum 0x8941f998 expected csum 0x1a2b3c4d mirror 1", Filesystem, damage, "loop0"},
	{"BTRFS error (device sdc): bdev /dev/sdd errs: wr 0, rd 0, flush 0, corrupt 1, gen 0", Filesystem, damage, "sdc"},
	{"BTRFS error (device loop0): unable to fixup (regular) error at logical 298844160 on dev /dev/loop0 physical 298844160", Filesystem, damage, "loop0"},
	{"BTRFS info (device sdc state EA): forced readonly", Filesystem, readonly, "sdc"},
	{"BTRFS info (device sdc): bdev /dev/sdd errs: wr 0, rd 0, flush 0, corrupt 1, gen 0", "", "", ""},
	{"BTRFS info (device sdc): first mount of filesystem 5a0e2c1e-0000-4000-8000-000000000000", "", "", ""},
	{"BTRFS info (device sdc): scrub: started on devid 1", "", "", ""},

	{"python3 invoked oom-killer: gfp_mask=0xcc0(GFP_KERNEL), order=0, oom_score_adj=0", "", "", ""},
	{"oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=jt-oom.service,mems_allowed=0,oom_memcg=/system.slice/jt-oom.service,task_memcg=/system.slice/jt-oom.service,task=python3,pid=3490,uid=0", OutOfMemory, ended, ""},
	{"oom-kill:constraint=CONSTRAINT_NONE,nodemask=(null),cpuset=/,mems_allowed=0-1,global_oom,task_memcg=/user.slice,task=chrome,pid=51370,uid=1000", OutOfMemory, ended, ""},
	{"Memory cgroup out of memory: Killed process 3490 (python3) total-vm:219336kB, anon-rss:64000kB", OutOfMemory, killed, ""},
	{"Out of memory: Killed process 51370 (chrome) total-vm:219336kB", OutOfMemory, killed, ""},
	{"virbr0: port 3(vnet17) entered disabled state", "", "", ""},
}

func TestMatch(t *testing.T) {
	for _, c := range kernelLines {
		h, ok := match(syslogs.Line{Kernel: true, Service: "kernel", Message: c.msg})
		if ok != (c.event != "") || h.event != c.event || h.kind != c.kind || h.dev != c.dev {
			t.Errorf("%q\n  = %+v, %v", c.msg, h, ok)
		}
		// the same text from a program, Packrat's own among them, is nothing
		for _, l := range []syslogs.Line{{Service: "packratd", Unit: "packratd.service", PID: 77}, {Kernel: true, Service: "packratd"}, {Service: "x", Unit: "x.service", PID: 1}} {
			if l.Message = c.msg; true {
				if h, ok := match(l); ok {
					t.Errorf("%+v raised %+v", l, h)
				}
			}
		}
	}
	for _, c := range []struct {
		unit, msg string
		pid       int
		want      bool
	}{
		{"jt-crash.service", "jt-crash.service: Failed with result 'exit-code'.", 1, true},
		{"jt-crash.service", "jt-crash.service: Failed with result 'exit-code'.", 900, false},
		{"jt-crash.service", "jt-crash.service: Main process exited, code=exited, status=1/FAILURE", 1, false},
		{"jt-crash.service", "jt-crash.service: Deactivated successfully.", 1, false},
		{"packrat-job-12-scrub.service", "packrat-job-12-scrub.service: Failed with result 'exit-code'.", 1, false},
		{"packrat-newt.service", "packrat-newt.service: Failed with result 'exit-code'.", 1, false},
		{"wg-quick@wg1.service", "wg-quick@wg1.service: Failed with result 'exit-code'.", 1, false},
	} {
		if _, ok := match(syslogs.Line{Service: "x", Unit: c.unit, PID: c.pid, Message: c.msg}); ok != c.want {
			t.Errorf("%s %q pid %d = %v", c.unit, c.msg, c.pid, ok)
		}
	}
}

func TestGroups(t *testing.T) {
	id := strings.Repeat("ab", 32)
	for _, g := range []string{"/system.slice/docker-" + id + ".scope", "/docker/" + id, "/system.slice/docker-" + id + ".scope/init"} {
		if container(g) != id {
			t.Errorf("container(%q) = %q", g, container(g))
		}
	}
	if s := service("/user.slice/user-1000.slice/user@1000.service/app.slice/x.service"); s != "x.service" {
		t.Error(s)
	}
	if s := service("/user.slice"); s != "" {
		t.Error(s)
	}
}

type kv map[string]string

func (k kv) Value(n string) (string, error) { return k[n], nil }
func (k kv) SetValue(n, v string) error     { k[n] = v; return nil }

// journal is a log in memory. A line's ID is its place in it.
type journal struct {
	lines []syslogs.Line
	err   error
	page  []syslogs.Line
}

func (j *journal) After(_ context.Context, id string, since time.Time, n int) ([]syslogs.Line, error) {
	if j.err != nil {
		return nil, j.err
	}
	var at int
	fmt.Sscan(id, &at) //nolint:errcheck
	for id == "" && at < len(j.lines) && !j.lines[at].Time.After(since) {
		at++
	}
	return slices.Clone(j.lines[at:min(at+n, len(j.lines))]), nil
}

func (j *journal) Newest(context.Context) (syslogs.Line, bool, error) {
	if len(j.lines) == 0 {
		return syslogs.Line{}, false, nil
	}
	return j.lines[len(j.lines)-1], true, nil
}

func (j *journal) Read(context.Context, syslogs.Filter) (*syslogs.Page, error) {
	return &syslogs.Page{Lines: j.page}, nil
}

type bench struct {
	t    *testing.T
	j    *journal
	w    *Watcher
	kv   kv
	now  time.Time
	inv  *inventory.Inventory
	host *sys.Fake
	open map[string]bool
}

func newBench(t *testing.T) *bench {
	b := &bench{t: t, j: &journal{}, kv: kv{}, now: time.Date(2026, 12, 28, 14, 0, 0, 0, time.UTC), open: map[string]bool{}}
	b.host = &sys.Fake{Dir: t.TempDir(), Commands: map[string]string{}, Files: map[string]string{}, Globs: map[string][]string{
		"/sys/block/sde/device/scsi_device/*":                {"/sys/block/sde/device/scsi_device/0:0:3:0"},
		"/sys/devices/pci*/*/ata*/host*/target*/*/block/sd*": {"/sys/devices/pci0000:00/0000:00:1f.2/ata3/host2/target2:0:0/2:0:0:0/block/sde"},
	}}
	b.inv = &inventory.Inventory{
		Disks: []disks.Disk{
			{Name: "sde", WWN: "0x5000000000000001", ByID: "/dev/disk/by-id/wwn-0x5000000000000001", SizeBytes: 8001563222016},
			{Name: "sdf", WWN: "0x5000000000000002", SizeBytes: 500107862016, Usage: &disks.Usage{Pool: "tank", Engine: "zfs", Role: "mirror"}},
			{Name: "sdc", WWN: "0x5000000000000003", Usage: &disks.Usage{Pool: "data", Engine: "btrfs", Role: "raid1"}},
		},
		Pools: []inventory.Pool{
			{ID: "zfs-tank", Name: "tank", Engine: "zfs", Members: []inventory.Member{{Disk: "sdf", State: "ONLINE"}}},
			{ID: "btrfs-data", Name: "data", Engine: "btrfs", Mountpoint: "/mnt/data", Members: []inventory.Member{{Disk: "sdc"}}},
		},
	}
	b.w = b.watcher()
	b.log("before the alerts were there: nothing", 0)
	b.kernel("critical medium error, dev sde, sector 1 op 0x0:(READ) flags 0x0")
	b.want()
	return b
}

func (b *bench) watcher() *Watcher {
	return &Watcher{Logs: b.j, Host: b.host, KV: b.kv, Now: func() time.Time { return b.now },
		Bays: func() map[string]string { return map[string]string{"/dev/disk/by-id/wwn-0x5000000000000001": "Bay 4"} },
		Container: func(_ context.Context, id string) string {
			return map[string]string{strings.Repeat("ab", 32): "photos"}[id]
		}}
}

func (b *bench) file(text string) string {
	f, err := os.CreateTemp(b.host.Dir, "")
	if err != nil {
		b.t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(text) //nolint:errcheck
	return filepath.Base(f.Name())
}

func (b *bench) add(l syslogs.Line) {
	l.ID, l.Time = fmt.Sprint(len(b.j.lines)+1), b.now
	b.j.lines = append(b.j.lines, l)
}
func (b *bench) log(msg string, pid int) { b.add(syslogs.Line{Service: "x", Message: msg, PID: pid}) }
func (b *bench) kernel(msgs ...string) {
	for _, m := range msgs {
		b.add(syslogs.Line{Kernel: true, Service: "kernel", Message: m})
	}
}
func (b *bench) after(d time.Duration) { b.now = b.now.Add(d) }

func (b *bench) check() notify.LogFindings {
	b.t.Helper()
	f, err := b.w.Check(context.Background(), b.inv, func(k string) bool { return b.open[k] })
	if err != nil {
		b.t.Fatal(err)
	}
	return f
}

// want checks again and compares the titles.
func (b *bench) want(titles ...string) notify.LogFindings {
	b.t.Helper()
	f := b.check()
	got := []string{}
	for _, c := range f.Conditions {
		got = append(got, c.Title)
	}
	slices.Sort(got)
	slices.Sort(titles)
	if !slices.Equal(got, titles) {
		b.t.Fatalf("alerts = %q, want %q", got, titles)
	}
	return f
}

const mediumError = "critical medium error, dev sde, sector %d op 0x0:(READ) flags 0x800 phys_seg 1 prio class 2"

func TestOneAlertForADisk(t *testing.T) {
	b := newBench(t)
	for i := range 14 {
		b.kernel(fmt.Sprintf(mediumError, i))
		b.after(time.Second)
	}
	f := b.want("Disk sde: read errors")
	c := f.Conditions["log_disk:0x5000000000000001"]
	if c.Log == nil || c.Log.Count != 14 || len(c.Log.Lines) != 5 || c.Log.Dropped != 9 || c.Detail != "sde · Bay 4 · 8 TB" || c.Link != "/storage/disks/sde" {
		t.Fatalf("%+v %+v", c, c.Log)
	}
	if !strings.Contains(c.Log.Lines[1].Message, "sector 1 ") || !strings.Contains(c.Log.Lines[4].Message, "sector 13 ") {
		t.Errorf("not the first and the latest lines: %+v", c.Log.Lines)
	}

	// a restart of packratd neither skips lines nor reports them again
	b.w = b.watcher()
	if c := b.want("Disk sde: read errors").Conditions["log_disk:0x5000000000000001"]; c.Log.Count != 14 {
		t.Errorf("after a restart: %d", c.Log.Count)
	}
	b.kernel(fmt.Sprintf(mediumError, 99))
	b.w = b.watcher()
	if c := b.want("Disk sde: read errors").Conditions["log_disk:0x5000000000000001"]; c.Log.Count != 15 {
		t.Errorf("a line from while it was off: %d", c.Log.Count)
	}

	// the log can't be read: what's open stays, and nothing is skipped
	b.j.err = errors.New("no")
	b.want("Disk sde: read errors")
	b.kernel(strings.ReplaceAll(fmt.Sprintf(mediumError, 7), "0x0:(READ)", "0x1:(WRITE)"))
	b.j.err = nil
	b.want("Disk sde: read and write errors")

	b.after(23 * time.Hour)
	b.want("Disk sde: read and write errors")
	b.after(time.Hour)
	b.want()

	// dismissed: it ends, and a new line opens a new one
	b.kernel(fmt.Sprintf(mediumError, 1))
	b.want("Disk sde: read errors")
	if ok, err := b.w.Forget("log_disk:0x5000000000000001"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	b.w = b.watcher()
	b.want()
	b.kernel(fmt.Sprintf(mediumError, 1))
	if c := b.want("Disk sde: read errors").Conditions["log_disk:0x5000000000000001"]; c.Log.Count != 1 {
		t.Errorf("a new alert counts from one: %d", c.Log.Count)
	}
}

// The kernel may give a disk's name to another one at the next start.
func TestNamesAcrossARestart(t *testing.T) {
	b := newBench(t)
	b.host.Files["/proc/sys/kernel/random/boot_id"] = b.file("00000000-0000-4000-8000-000000000001\n")
	// lines of no known start: the fake ones have none
	b.want()
	b.kernel(fmt.Sprintf(mediumError, 1))
	b.inv.Disks[0].WWN = "0x5000000000000009" // sde is another disk now
	f := b.want("Disk sde: read errors")
	if _, wrong := f.Conditions["log_disk:0x5000000000000009"]; wrong {
		t.Errorf("the new sde got the old one's errors: %v", f.Conditions)
	}
}

// A disk that's gone from the inventory is still the disk it was.
func TestDiskGone(t *testing.T) {
	b := newBench(t)
	b.inv.Disks = b.inv.Disks[1:]
	b.kernel("device offline error, dev sde, sector 0 op 0x1:(WRITE) flags 0x800 phys_seg 1 prio class 2")
	if c := b.want("Disk sde stopped answering").Conditions["log_disk:0x5000000000000001"]; c.Detail != "sde · Bay 4 · 8 TB" {
		t.Errorf("%+v", c)
	}
}

// A disk plugged in a moment ago: the inventory doesn't have it yet when
// its first errors come, and does when the next ones do.
func TestDiskNotKnownYet(t *testing.T) {
	b := newBench(t)
	kept := b.inv.Disks
	b.kv, b.inv.Disks = kv{}, kept[1:]
	b.w = b.watcher()
	b.want()
	b.kernel(fmt.Sprintf(mediumError, 1))
	if c := b.want("Disk sde: read errors").Conditions["log_disk:sde"]; c.Detail != "sde" {
		t.Errorf("%+v", c)
	}
	b.inv.Disks = kept
	b.kernel(fmt.Sprintf(mediumError, 2))
	if c := b.want("Disk sde: read errors").Conditions["log_disk:sde"]; c.Log == nil || c.Log.Count != 2 || c.Detail != "sde · Bay 4 · 8 TB" {
		t.Errorf("%+v", c)
	}
}

func TestLastWords(t *testing.T) {
	var in []syslogs.Line
	for i, pid := range []int{1, 1, 1, 70, 1, 70, 70, 1, 70} { // newest first
		in = append(in, syslogs.Line{ID: fmt.Sprint(i), PID: pid})
	}
	got := ""
	for _, l := range lastWords(in) {
		got += l.ID
	}
	if got != "53210" {
		t.Error(got)
	}
}

func TestResets(t *testing.T) {
	b := newBench(t)
	b.kernel("ata3: hard resetting link")
	b.want()
	b.after(50 * time.Minute)
	b.kernel("sd 0:0:3:0: attempting task abort!scmd(0x00000000d1c8e3bd)")
	b.want() // two
	b.after(20 * time.Minute)
	b.kernel("ata3: hard resetting link")
	b.want() // the first was over an hour ago
	b.kernel("ata3: hard resetting link")
	if c := b.want("Disk sde keeps being reset").Conditions["log_disk:0x5000000000000001"]; c.Log.Count != 3 || len(c.Log.Lines) != 3 {
		t.Errorf("%+v", c.Log)
	}
	b.kernel("mpt3sas_cm0: sending diag reset !!", "mpt3sas_cm0: sending diag reset !!", "mpt3sas_cm0: sending diag reset !!")
	b.want("Disk sde keeps being reset", "Disk controller mpt3sas_cm0 keeps being reset")
}

func TestCovered(t *testing.T) {
	b := newBench(t)
	b.open["disk_failing:0x5000000000000001"] = true
	b.kernel(fmt.Sprintf(mediumError, 1))
	b.want()

	// a pool's disk waits one check, for the pool's own alert
	bad := "I/O error, dev sdf, sector 80 op 0x1:(WRITE) flags 0x0 phys_seg 1 prio class 2"
	b.kernel(bad)
	b.want()
	b.open["pool_degraded:zfs-tank"], b.inv.Pools[0].Members[0].State = true, "FAULTED"
	b.want()
	b.kernel(bad)
	b.want()
	b.want()
	// but one the pool still uses is news, also in a degraded pool
	b.inv.Pools[0].Members[0].State = "ONLINE"
	b.kernel(bad)
	b.want()
	b.want("Disk sdf: write errors")

	// Btrfs: its own counters' alert says it, but not that it went read-only
	b.open["pool_errors:btrfs-data"] = true
	b.kernel("BTRFS error (device sdc): bdev /dev/sdc errs: wr 0, rd 0, flush 0, corrupt 1, gen 0")
	b.want("Disk sdf: write errors")
	b.kernel("BTRFS info (device sdc state EA): forced readonly")
	b.want("Disk sdf: write errors", "The filesystem on data stopped accepting changes")
}

func TestDiskAndFilesystem(t *testing.T) {
	b := newBench(t)
	b.host.Files["/proc/self/mountinfo"] = b.file("29 1 253:0 / / rw - xfs /dev/mapper/root rw\n61 29 8:65 / /srv/my\\040files rw,relatime shared:1 - ext4 /dev/sde1 rw\n62 29 8:65 /x /srv/my\\040files/sub rw - ext4 /dev/sde1 rw\n")
	b.host.Files["/sys/class/block/sde1/dev"] = b.file("8:65\n")
	b.kernel(strings.ReplaceAll(fmt.Sprintf(mediumError, 1), "sde", "sde"))
	b.want("Disk sde: read errors")
	b.kernel("device offline error, dev sde, sector 0 op 0x1:(WRITE) flags 0x800", "Aborting journal on device sde1-8.", "EXT4-fs (sde1): shut down requested (2)", "device offline error, dev sde, sector 8 op 0x1:(WRITE) flags 0x800")
	f := b.want("The filesystem on /srv/my files stopped accepting changes")
	if !f.Folded["log_disk:0x5000000000000001"] {
		t.Error("the disk's alert isn't folded")
	}
	c := f.Conditions["log_filesystem:0x5000000000000001/1"]
	if c.Log == nil || c.Log.Count != 5 || c.Detail != "ext4 on sde1 · /srv/my files · sde · Bay 4 · 8 TB" {
		t.Fatalf("%+v %+v", c, c.Log)
	}

	// unmounted: it keeps the name it had
	b.host.Files["/proc/self/mountinfo"] = b.file("")
	b.kernel("Aborting journal on device sde1-8.")
	b.want("The filesystem on /srv/my files stopped accepting changes")

	b.w.PoolMuted = func(p inventory.Pool) bool { return p.ID == "btrfs-data" }
	b.kernel("BTRFS info (device sdc state EA): forced readonly")
	b.want("The filesystem on /srv/my files stopped accepting changes")
}

func TestMemory(t *testing.T) {
	b := newBench(t)
	oom := "oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=x,mems_allowed=0,oom_memcg=/%[1]s,task_memcg=/%[1]s,task=python3,pid=%[2]d,uid=0"
	b.kernel(fmt.Sprintf(oom, "system.slice/docker-"+strings.Repeat("ab", 32)+".scope", 10), "Memory cgroup out of memory: Killed process 10 (python3) total-vm:219336kB")
	b.kernel(fmt.Sprintf(oom, "system.slice/docker-"+strings.Repeat("ab", 32)+".scope", 11), "Memory cgroup out of memory: Killed process 11 (python3) total-vm:219336kB")
	c := b.want("Out of memory: python3 was ended").Conditions["log_memory:container/photos"]
	if c.Log == nil || c.Log.Count != 2 || len(c.Log.Lines) != 4 || c.Detail != "In the container photos · the kernel ended it to free memory · 2 times" {
		t.Fatalf("%+v %+v", c, c.Log)
	}
	// a service ended for memory has one alert, not two
	b.service("jt-oom", "failed", "oom-kill", 0)
	b.kernel(fmt.Sprintf(oom, "system.slice/jt-oom.service", 12))
	b.fails("jt-oom", 1)
	b.want("Out of memory: python3 was ended", "Out of memory: python3 was ended")
}

func (b *bench) service(name, active, result string, restarts int) {
	b.host.Commands["systemctl "+strings.Join(sys.UnitStateArgs(name+".service"), " ")] = b.file(
		fmt.Sprintf("Result=%s\nNRestarts=%d\nId=%s.service\nLoadState=loaded\nActiveState=%s\nSubState=x\n", result, restarts, name, active))
}

func (b *bench) fails(name string, n int) {
	for range n {
		b.add(syslogs.Line{Service: name, Unit: name + ".service", PID: 1, Message: name + ".service: Failed with result 'exit-code'."})
	}
}

func TestService(t *testing.T) {
	b := newBench(t)
	// failed once, and started again: nothing
	b.service("web", "active", "success", 1)
	b.fails("web", 1)
	b.want()

	b.service("backup", "failed", "exit-code", 0)
	b.fails("backup", 1)
	b.j.page = []syslogs.Line{{ID: "2", Message: "second"}, {ID: "1", Message: "first"}}
	c := b.want("backup failed").Conditions["log_service:backup.service"]
	if c.Detail != "It isn't running: it exited with an error" || len(c.Log.Lines) != 2 || c.Log.Lines[0].Message != "first" {
		t.Errorf("%+v %+v", c, c.Log)
	}
	// it stays while it's failed, however long, and can't be forgotten
	b.after(48 * time.Hour)
	b.want("backup failed")
	if ok, _ := b.w.Forget("log_service:backup.service"); ok {
		t.Error("forgot a service that's still failed")
	}
	b.service("backup", "activating", "success", 0)
	b.want("backup failed")
	b.service("backup", "inactive", "success", 0)
	b.want()

	// one that restarts by itself is never "failed" in between
	b.service("web", "active", "exit-code", 5)
	b.fails("web", 5)
	b.want("web keeps failing")
	b.after(5 * time.Minute)
	b.want("web keeps failing")
	b.after(6 * time.Minute)
	b.want()
	// right after that, a new failure counts from one
	b.service("web", "failed", "exit-code", 0)
	b.fails("web", 1)
	if c := b.want("web failed").Conditions["log_service:web.service"]; c.Log.Count != 1 {
		t.Errorf("%+v", c.Log)
	}
	b.service("web", "active", "success", 0)
	b.want()
	// it gave up
	b.after(2 * time.Hour)
	b.service("web", "failed", "exit-code", 5)
	b.fails("web", 5)
	if c := b.want("web keeps failing").Conditions["log_service:web.service"]; c.Detail != "systemd restarted it 5 times and then gave up: it exited with an error" {
		t.Error(c.Detail)
	}
	// removed
	b.host.Commands["systemctl "+strings.Join(sys.UnitStateArgs("web.service"), " ")] = b.file("Id=web.service\nLoadState=not-found\nActiveState=failed\n")
	b.want()
}

func TestSavedOnlyWhenChanged(t *testing.T) {
	b := newBench(t)
	b.check()
	delete(b.kv, stateKey)
	b.after(time.Minute)
	b.check()
	if _, wrote := b.kv[stateKey]; wrote {
		t.Error("wrote its state with nothing new")
	}
}

// #418: another disk in the place, and under the name, of one whose
// filesystem has an alert.
func TestReplacedDisk(t *testing.T) {
	const older, newer = "0x5000000000000001", "0x5000000000000009"
	readonlyFS := "EXT4-fs (sde1): Remounting filesystem read-only"
	fs := "The filesystem on sde1 stopped accepting changes"
	b := newBench(t)
	b.kernel(readonlyFS, fmt.Sprintf(mediumError, 1))
	b.want(fs)
	b.after(time.Minute)
	b.inv.Disks[0].WWN = newer
	b.kernel(fmt.Sprintf(mediumError, 2))
	f := b.want(fs, "Disk sde: read errors")
	if c := f.Conditions["log_disk:"+newer]; c.Log == nil || c.Log.Count != 1 {
		t.Errorf("the new disk: %+v", f.Conditions)
	}
	if c := f.Conditions["log_filesystem:"+older+"/1"]; c.Log == nil || c.Log.Count != 2 {
		t.Errorf("the old one's filesystem: %+v", f.Conditions)
	}
	// its own filesystem takes its errors in, and only its
	b.kernel(readonlyFS)
	f = b.want(fs, fs)
	if c := f.Conditions["log_filesystem:"+newer+"/1"]; c.Log == nil || c.Log.Count != 2 || !f.Folded["log_disk:"+newer] {
		t.Errorf("the new one's filesystem: %+v", f)
	}

	// the other way round: the old disk's errors first
	b = newBench(t)
	b.kernel(fmt.Sprintf(mediumError, 1))
	b.want("Disk sde: read errors")
	b.inv.Disks[0].WWN = newer
	b.kernel(readonlyFS)
	b.want("Disk sde: read errors", fs)
}

// The same disk under another name after a restart is still the same one,
// also in what v1.14.2 kept.
func TestSameDiskOtherName(t *testing.T) {
	b := newBench(t)
	b.kernel("EXT4-fs (sde1): Remounting filesystem read-only")
	b.want("The filesystem on sde1 stopped accepting changes")
	was := `"on":[{"name":"sde","key":"0x5000000000000001"}]`
	if !strings.Contains(b.kv[stateKey], was) {
		t.Fatal(b.kv[stateKey])
	}
	b.kv[stateKey] = strings.Replace(b.kv[stateKey], was, `"disks":["sde"]`, 1)
	b.w = b.watcher()
	b.inv.Disks[0].Name = "sdq"
	b.kernel(strings.ReplaceAll(fmt.Sprintf(mediumError, 1), "sde", "sdq"))
	if c := b.want("The filesystem on sde1 stopped accepting changes").Conditions["log_filesystem:0x5000000000000001/1"]; c.Log == nil || c.Log.Count != 2 {
		t.Errorf("%+v", c)
	}
}

// #419: ten minutes without a failure, also when the first ones are more
// than an hour ago by then.
func TestKeepsFailingAcrossTheHour(t *testing.T) {
	b := newBench(t)
	b.service("web", "active", "success", 3)
	b.fails("web", 1)
	b.want()
	b.after(55 * time.Minute)
	b.fails("web", 2)
	b.want("web keeps failing")
	b.after(5 * time.Minute)
	b.want("web keeps failing")
	b.w = b.watcher()
	b.after(4 * time.Minute)
	b.want("web keeps failing")
	b.after(time.Minute)
	b.want()
	b.fails("web", 1)
	b.want() // it counts from the start again

	b.fails("web", 2)
	b.want("web keeps failing")
	b.service("web", "inactive", "success", 0) // stopped by hand
	b.want()
}

// #420: nothing ends while the log can't be read.
func TestNothingEndsUnread(t *testing.T) {
	const title = "Disk sde keeps being reset"
	resets := []string{"ata3: hard resetting link", "ata3: hard resetting link", "ata3: hard resetting link"}
	for _, again := range []bool{false, true} {
		b := newBench(t)
		b.service("web", "active", "success", 3)
		b.kernel(resets...)
		b.fails("web", 3)
		b.want(title, "web keeps failing")
		b.after(24 * time.Hour)
		b.j.err = context.DeadlineExceeded
		b.want(title, "web keeps failing")
		if again {
			b.kernel(resets[0])
		}
		b.after(time.Minute)
		b.j.err = nil
		if !again {
			b.want()
			continue
		}
		if c := b.want(title).Conditions["log_disk:0x5000000000000001"]; c.Log.Count != 4 {
			t.Errorf("the same alert goes on: %+v", c.Log)
		}
	}
}

// #424: an empty log at the first check.
func TestEmptyLog(t *testing.T) {
	b := newBench(t)
	b.j.lines, b.kv = nil, kv{}
	b.w = b.watcher()
	b.want()
	b.after(time.Minute)
	b.w = b.watcher()
	b.want()
	b.kernel(fmt.Sprintf(mediumError, 1))
	b.w = b.watcher()
	if c := b.want("Disk sde: read errors").Conditions["log_disk:0x5000000000000001"]; c.Log.Count != 1 {
		t.Errorf("%+v", c.Log)
	}
}
