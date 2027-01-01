package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"packrat/internal/disks"
	"packrat/internal/inventory"
)

func write(t testing.TB, root, p, s string) {
	t.Helper()
	full := filepath.Join(root, p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// proc writes a process: comm, ppid, ticks, rss pages, io, cgroup.
func proc(t testing.TB, root string, pid, ppid int, comm string, ticks int, rd, wr int, cg string) {
	f := make([]string, 22)
	for i := range f {
		f[i] = "0"
	}
	f[0], f[1] = "S", itoa(ppid)
	f[11] = itoa(ticks)
	f[21] = "2560" // 10 MiB
	write(t, root, "proc/"+itoa(pid)+"/stat", itoa(pid)+" ("+comm+") "+strings.Join(f, " "))
	write(t, root, "proc/"+itoa(pid)+"/io", "read_bytes: "+itoa(rd)+"\nwrite_bytes: "+itoa(wr)+"\n")
	write(t, root, "proc/"+itoa(pid)+"/cgroup", "0::"+cg+"\n")
}

func itoa(i int) string   { return strconv.Itoa(i) }
func fmtInt(i int) string { return strconv.Itoa(i) }

func TestMonitor(t *testing.T) {
	root := t.TempDir()
	stat := func(u, sy, idle, iow, u0, u1, ti int) string {
		return "cpu  " + itoa(u) + " 0 " + itoa(sy) + " " + itoa(idle) + " " + itoa(iow) + " 0 0 0 0 0\n" +
			"cpu0 " + itoa(u0) + " 0 0 " + itoa(ti) + " 0 0 0 0 0 0\ncpu1 " + itoa(u1) + " 0 0 " + itoa(ti) + " 0 0 0 0 0 0\n"
	}
	write(t, root, "proc/stat", stat(100, 50, 1000, 10, 0, 0, 100))
	write(t, root, "proc/loadavg", "1.50 1.20 0.90 3/412 999\n")
	write(t, root, "proc/cpuinfo", "model name\t: AMD Ryzen 5 3600 6-Core Processor\ncpu MHz\t\t: 3600.000\ncpu cores\t: 6\nmodel name\t: x\ncpu MHz\t\t: 4000.000\n")
	write(t, root, "proc/meminfo", "MemTotal: 33554432 kB\nMemFree: 4194304 kB\nBuffers: 1048576 kB\nCached: 3145728 kB\nSReclaimable: 0 kB\nSwapTotal: 8388608 kB\nSwapFree: 8388608 kB\n")
	write(t, root, "proc/spl/kstat/zfs/arcstats", "13 1 0x01 99 26400\nname type data\nhits 4 970\nmisses 4 30\nsize 4 15032385536\n")
	write(t, root, "proc/diskstats", "   8       0 sda 1 0 0 0 1 0 0 0 0 0 0 0\n   8      16 sdb 1 0 0 0 1 0 0 0 0 0 0 0\n   8       1 sda1 1 0 99999 0 1 0 0 0 0 0 0 0\n")
	write(t, root, "proc/net/dev", "Inter-|\n face |\n  eno1: 1000 0 0 0 0 0 0 0 2000 0 0 0 0 0 0 0\n    lo: 5 0 0 0 0 0 0 0 5 0 0 0 0 0 0 0\n")
	write(t, root, "sys/class/net/eno1/speed", "1000\n")
	write(t, root, "sys/class/hwmon/hwmon0/name", "k10temp\n")
	write(t, root, "sys/class/hwmon/hwmon0/temp1_input", "61250\n")
	proc(t, root, 100, 1, "snapraid", 0, 0, 0, "/system.slice/packrat-job-41-sync.service")
	proc(t, root, 200, 1, "smbd", 0, 0, 0, "/system.slice/smb.service")
	proc(t, root, 201, 200, "smbd", 0, 0, 0, "/system.slice/smb.service")
	proc(t, root, 300, 2, "txg_sync", 0, 0, 0, "/")
	proc(t, root, 500, 1, "mount.mergerfs", 0, 0, 0, "/system.slice/mnt-media.mount")
	proc(t, root, 600, 1, "systemd-udevd", 0, 0, 0, "/system.slice/systemd-udevd.service/udev")
	cid := strings.Repeat("ab", 32)
	proc(t, root, 400, 1, "ffmpeg", 0, 0, 0, "/system.slice/docker-"+cid+".scope")
	write(t, root, "var/lib/docker/containers/"+cid+"/config.v2.json", `{"Name":"/jellyfin","Config":{"Labels":{"com.docker.compose.project":"media"}}}`)

	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	inv := &inventory.Inventory{Disks: []disks.Disk{{Name: "sda"}, {Name: "sdb"}},
		Pools: []inventory.Pool{{Name: "media", Engine: "snapraid", Imported: true, Members: []inventory.Member{{Disk: "sda"}, {Disk: "sdb"}}}}}
	m := &Monitor{Root: root, Now: func() time.Time { return now }, Inventory: func(context.Context) (*inventory.Inventory, error) { return inv, nil }}
	m.Tick(context.Background())

	// 2 s later: 200 ticks over both threads; snapraid used 60, smbd 20+10.
	now = now.Add(2 * time.Second)
	write(t, root, "proc/stat", stat(160, 70, 1100, 30, 50, 10, 200))
	write(t, root, "proc/diskstats", "   8       0 sda 1 0 4096 0 1 0 0 0 0 1600 0 0\n   8      16 sdb 1 0 0 0 1 0 2048 0 0 400 0 0\n")
	write(t, root, "proc/net/dev", "  eno1: 251000 0 0 0 0 0 0 0 2000 0 0 0 0 0 0 0\n")
	proc(t, root, 100, 1, "snapraid", 60, 4096*512, 0, "/system.slice/packrat-job-41-sync.service")
	proc(t, root, 200, 1, "smbd", 20, 0, 0, "/system.slice/smb.service")
	proc(t, root, 201, 200, "smbd", 10, 0, 0, "/system.slice/smb.service")
	proc(t, root, 300, 2, "txg_sync", 2, 0, 0, "/")
	proc(t, root, 400, 1, "ffmpeg", 8, 0, 0, "/system.slice/docker-"+cid+".scope")
	m.Tick(context.Background())

	s := m.Snapshot("live", Groups, "cpu")
	c := s.CPU
	if c.Now.User != 30 || c.Now.System != 10 || c.Now.IOWait != 10 || len(c.Points) != 1 {
		t.Errorf("cpu now = %+v (points %d)", c.Now, len(c.Points))
	}
	if c.Threads != 2 || c.Model != "AMD Ryzen 5 3600 6-Core Processor" || c.Cores != 6 || c.MHz != 3800 || c.TempC != 61 || c.Load[0] != 1.5 || c.Processes != 412 {
		t.Errorf("cpu = %+v", c)
	}
	if len(c.PerThread) != 2 || c.PerThread[0] != 33.3 {
		t.Errorf("per thread = %v", c.PerThread)
	}
	mem := s.Memory
	if mem.ARC != 15032385536 || mem.ARCHit != 97 || mem.Cache != 4<<30 || mem.Apps != (32-4-4)*(1<<30)-15032385536 {
		t.Errorf("memory = %+v", mem)
	}
	var got []string
	for _, io := range s.IO {
		got = append(got, io.Kind+":"+io.Name+":"+fmtInt(int(io.Read))+":"+fmtInt(int(io.Write))+":"+fmtInt(int(io.Busy)))
	}
	if strings.Join(got, " ") != "pool:media:1048576:524288:80 net:eno1:125000:0:0" {
		t.Errorf("io = %v", got)
	}
	got = nil
	for _, p := range s.Procs {
		got = append(got, p.Name+"|"+p.What+"|"+fmtInt(p.Count)+"|"+fmtInt(int(p.CPU*10)))
	}
	if strings.Join(got[:4], " ") != "snapraid|Packrat job 41|1|300 smbd|SMB|2|150 jellyfin|Container · stack media|1|40 ZFS (kernel)|ZFS threads|1|10" {
		t.Errorf("procs = %v", got)
	}
	// the Docker page's figures: the container by its 12-character ID
	if cs := m.Containers(); len(cs) != 1 || cs[cid[:12]].CPU != 4 || cs[cid[:12]].Mem != s.Procs[2].Mem {
		t.Errorf("containers = %+v", cs)
	}
	if s.Procs[3].Mem != 15032385536 || !s.Procs[3].MemARC {
		t.Errorf("zfs memory: %+v", s.Procs[3])
	}
	if !strings.Contains(s.Note, "iowait is 10%") || !strings.Contains(s.Note, "media's disks are 80% busy") || !strings.Contains(s.Note, "Packrat job 41") {
		t.Errorf("note = %q", s.Note)
	}
	whats := map[string]string{}
	for _, p := range s.Procs {
		whats[p.Name] = p.What
	}
	if whats["mount.mergerfs"] != "mergerfs pool" || whats["systemd-udevd"] != "systemd-udevd service" {
		t.Errorf("unit groups: %v", whats)
	}
	flat := m.Snapshot("live", Processes, "mem")
	if flat.Procs[0].PID == 0 {
		t.Errorf("flat: %+v", flat.Procs[0])
	}
}

func TestBucket(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	var ps []Point
	for i := 0; i < 10; i++ {
		ps = append(ps, Point{T: t0.Add(time.Duration(i) * time.Minute), User: float64(i)})
	}
	b := bucket(ps, t0, 5)
	if len(b) != 2 || b[0].User != 2 || b[1].User != 7 {
		t.Errorf("bucket = %+v", b)
	}
}

// Sorting single processes by memory finds a big idle process among many
// busy ones (#80), and readers don't wait for the inventory (#81).
func TestMemSortAndSlowInventory(t *testing.T) {
	root := t.TempDir()
	write(t, root, "proc/stat", "cpu  100 0 50 1000 10 0 0 0 0 0\ncpu0 0 0 0 100 0 0 0 0 0 0\n")
	write(t, root, "proc/loadavg", "0.10 0.10 0.10 1/80 999\n")
	write(t, root, "proc/meminfo", "MemTotal: 33554432 kB\nMemFree: 4194304 kB\n")
	for i := 0; i < 60; i++ {
		proc(t, root, 200+i, 1, "busy"+itoa(i), 0, 0, 0, "/user.slice")
	}
	proc(t, root, 999, 1, "idle-db", 0, 0, 0, "/user.slice")
	big := make([]string, 22)
	for i := range big {
		big[i] = "0"
	}
	big[0], big[1], big[21] = "S", "1", "1048576" // 4 GiB
	write(t, root, "proc/999/stat", "999 (idle-db) "+strings.Join(big, " "))
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	slow := make(chan struct{})
	m := &Monitor{Root: root, Now: func() time.Time { return now }, Inventory: func(context.Context) (*inventory.Inventory, error) {
		<-slow
		return &inventory.Inventory{}, nil
	}}
	ticked := make(chan struct{})
	go func() { m.Tick(context.Background()); close(ticked) }()
	got := make(chan Snapshot, 1)
	go func() { got <- m.Snapshot("live", Processes, "mem") }()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("a reader waited for the inventory")
	}
	close(slow)
	<-ticked
	// the busy ones use CPU between two samples; the idle one doesn't
	for i := 0; i < 60; i++ {
		f := make([]string, 22)
		for k := range f {
			f[k] = "0"
		}
		f[0], f[1], f[11], f[21] = "S", "1", "500", "100"
		write(t, root, "proc/"+itoa(200+i)+"/stat", itoa(200+i)+" (busy"+itoa(i)+") "+strings.Join(f, " "))
	}
	now = now.Add(2 * time.Second)
	m.Tick(context.Background())
	s := m.Snapshot("live", Processes, "mem")
	if len(s.Procs) == 0 || s.Procs[0].Name != "idle-db" {
		t.Errorf("by memory, first = %+v", s.Procs[:min(len(s.Procs), 2)])
	}
}

func TestMemoryHistory(t *testing.T) {
	root := t.TempDir()
	write(t, root, "proc/meminfo", "MemTotal: 33554432 kB\nMemFree: 4194304 kB\nBuffers: 1048576 kB\nCached: 3145728 kB\nSReclaimable: 0 kB\n")
	write(t, root, "proc/spl/kstat/zfs/arcstats", "name type data\nsize 4 15032385536\n")
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	m := &Monitor{Root: root, Now: func() time.Time { return now }}
	for i := 0; i < 600; i++ { // 20 minutes of 2-second ticks
		m.Tick(context.Background())
		now = now.Add(2 * time.Second)
	}
	pts := m.Snapshot("live", Groups, "").Memory.Points
	if len(pts) != memLen {
		t.Fatalf("%d points, want %d (15 minutes)", len(pts), memLen)
	}
	if d := pts[1].T.Sub(pts[0].T); d != 10*time.Second {
		t.Errorf("points every %s", d)
	}
	p := pts[len(pts)-1]
	if p.ARC != 15032385536 || p.Free != 4194304*1024 || p.Cache != 4194304*1024 || p.Apps <= 0 {
		t.Errorf("point = %+v", p)
	}
}

// BenchmarkProcessSample includes the fixture reads, grouping and ranking.
func BenchmarkProcessSample(b *testing.B) {
	m := Monitor{Root: b.TempDir()}
	for i := 100; i < 1100; i++ {
		proc(b, m.Root, i, 1, "worker", 0, 1, 2, "/system.slice/service"+itoa(i%60)+".service")
	}
	m.procs(2, 400, true)
	if len(m.cur.all) != 1000 {
		b.Fatal(len(m.cur.all))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		m.procs(2, 400, false)
	}
}
