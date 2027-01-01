// Package monitor samples CPU, memory, disk and network use and what is
// using them, for the System monitor page, the Overview CPU panel and
// pkr top (issue #74, owner decision 2026-12-05). It reads /proc and /sys
// only: read-only, no commands. Live samples every 2 s are kept in
// memory; minute averages of the CPU are kept 7 days in SQLite (history).
package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/inventory"
	"packrat/internal/tz"
)

// Point is the CPU at one moment, in percent of all threads.
type Point struct {
	T      time.Time `json:"t"`
	User   float64   `json:"user"`
	System float64   `json:"system"`
	IOWait float64   `json:"iowait"`
}

// CPU is the processor now and over a range.
type CPU struct {
	Model     string     `json:"model,omitempty"`
	Cores     int        `json:"cores,omitempty"`
	Threads   int        `json:"threads"`
	Now       Point      `json:"now"`
	Points    []Point    `json:"points"`
	PerThread []float64  `json:"per_thread"`
	Load      [3]float64 `json:"load"`
	Running   int        `json:"running"`
	Processes int        `json:"processes"`
	TempC     float64    `json:"temp_c,omitempty"`
	MHz       float64    `json:"mhz,omitempty"`
}

// Memory, in bytes. Apps = total - free - page cache - ZFS ARC.
type Memory struct {
	Total     int64   `json:"total"`
	Apps      int64   `json:"apps"`
	ARC       int64   `json:"arc"`
	Cache     int64   `json:"cache"`
	Free      int64   `json:"free"`
	SwapTotal int64   `json:"swap_total"`
	SwapUsed  int64   `json:"swap_used"`
	ARCHit    float64 `json:"arc_hit_pct,omitempty"`
	// Points: every 10 s over the last 15 minutes (the Overview's panel).
	Points []MemPoint `json:"points"`
}

// MemPoint is memory at one moment, in bytes.
type MemPoint struct {
	T     time.Time `json:"t"`
	Apps  int64     `json:"apps"`
	ARC   int64     `json:"arc"`
	Cache int64     `json:"cache"`
	Free  int64     `json:"free"`
}

// IO is a pool's (or a disk's, or an interface's) throughput now.
type IO struct {
	Kind  string  `json:"kind"` // pool, disk, net
	Name  string  `json:"name"`
	About string  `json:"about,omitempty"`
	Read  float64 `json:"read_bps"`  // bytes/s (net: received)
	Write float64 `json:"write_bps"` // bytes/s (net: sent)
	Busy  float64 `json:"busy_pct"`  // busiest disk's time busy; net: of link speed
}

// Proc is a process, or a group of them.
type Proc struct {
	Name   string  `json:"name"`
	What   string  `json:"what,omitempty"`
	Href   string  `json:"href,omitempty"`
	Count  int     `json:"count"`         // processes in the group
	PID    int     `json:"pid,omitempty"` // ungrouped
	CPU    float64 `json:"cpu_pct"`
	Mem    int64   `json:"mem"`
	MemARC bool    `json:"mem_is_arc,omitempty"`
	Read   float64 `json:"read_bps"`
	Write  float64 `json:"write_bps"`
	GPU    float64 `json:"gpu_pct,omitempty"` // its busiest GPU engine
	// In the tree: the parent, how deep it is, and the process with
	// everything under it (when it has children).
	PPID   int     `json:"ppid,omitempty"`
	Depth  int     `json:"depth,omitempty"`
	Branch *Branch `json:"branch,omitempty"`

	gpu gpuUse
}

// Snapshot is GET /api/v1/monitor.
type Snapshot struct {
	At       time.Time `json:"at"`
	Range    string    `json:"range"`
	Interval int       `json:"interval_seconds"`
	CPU      CPU       `json:"cpu"`
	Memory   Memory    `json:"memory"`
	IO       []IO      `json:"io"`
	GPUs     []GPU     `json:"gpus"` // none: no GPU Packrat can read
	Procs    []Proc    `json:"procs"`
	// Note explains a high iowait (which pool, which job), if any.
	Note string `json:"note,omitempty"`
}

type sample struct {
	at     time.Time
	cpu    CPU
	mem    Memory
	io     []IO
	groups []Proc
	flat   []Proc
	all    []Proc // every process, for the tree
	gpus   []GPU
	// ctrs: each container's CPU and memory, by its 12-character ID
	ctrs map[string]ContainerUsage
}

// Monitor samples on Run and answers Snapshot.
type Monitor struct {
	Root      string // "/" (tests: a fixture tree)
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	DB        *sql.DB // minute history (nil: memory only)
	Now       func() time.Time

	tickMu     sync.Mutex // serialize sampling and counter updates
	mu         sync.Mutex // published sample and histories
	live       []Point    // every 2 s, last 4 minutes
	minutes    []Point    // minute averages, last 7 days
	published  sample     // immutable once published
	cur        sample     // owned by the sampler
	prevCPU    [][]uint64 // /proc/stat rows: total, then per thread
	prevDisk   map[string][3]uint64
	prevNet    map[string][2]uint64
	prevProc   map[int][3]uint64   // ticks, read bytes, write bytes
	prevGPU    map[string]gpuCount // card/client/engine → its counter
	gpuFDs     map[int][]string    // PID → its open GPU files (fdinfo)
	gpuFDAt    time.Time
	gpuNames   map[string]string // PCI ID → name
	prevAt     time.Time
	poolOf     map[string]string // disk → pool name
	poolAt     time.Time
	ctrNames   map[string][2]string // container ID → name, compose project
	minuteAcc  []Point
	minuteOpen time.Time
	memLive    []MemPoint // every 10 s, last 15 minutes
}

const (
	interval = 2 * time.Second
	liveLen  = 120 // 4 minutes
	memEvery = 10 * time.Second
	memLen   = 90 // 15 minutes
	keep     = 7 * 24 * time.Hour
)

func (m *Monitor) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

func (m *Monitor) path(p string) string { return filepath.Join(m.Root, p) }

func (m *Monitor) read(p string) string {
	b, err := os.ReadFile(m.path(p))
	if err != nil {
		return ""
	}
	return string(b)
}

// Run samples until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	m.loadHistory()
	t := time.NewTicker(interval)
	defer t.Stop()
	m.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.Tick(ctx)
		}
	}
}

// Tick takes one sample.
func (m *Monitor) Tick(ctx context.Context) {
	m.tickMu.Lock()
	defer m.tickMu.Unlock()
	now := m.now()
	// Outside the publication lock: collecting the inventory can take seconds on a
	// NAS with many disks, and every reader would wait for it (#81).
	m.refreshPools(ctx, now)
	m.cur = sample{at: now}
	dt := now.Sub(m.prevAt).Seconds()
	first := m.prevAt.IsZero() || dt <= 0
	m.prevAt = now

	// CPU
	rows := parseStat(m.read("proc/stat"))
	var p Point
	var per []float64
	var dtotal uint64
	if len(rows) > 0 && len(m.prevCPU) == len(rows) && !first {
		p, dtotal = cpuPoint(m.prevCPU[0], rows[0])
		for i := 1; i < len(rows); i++ {
			q, _ := cpuPoint(m.prevCPU[i], rows[i])
			per = append(per, round1(q.User+q.System+q.IOWait))
		}
	}
	m.prevCPU = rows
	p.T = now
	c := CPU{Threads: max(len(rows)-1, 1), Now: p, PerThread: per}
	c.Model, c.Cores, c.MHz = cpuInfo(m.read("proc/cpuinfo"))
	if f := strings.Fields(m.read("proc/loadavg")); len(f) >= 4 {
		for i := 0; i < 3; i++ {
			c.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
		if a, b, ok := strings.Cut(f[3], "/"); ok {
			c.Running, _ = strconv.Atoi(a)
			c.Processes, _ = strconv.Atoi(b)
		}
	}
	c.TempC = m.temp()
	m.cur.cpu = c
	// Memory
	m.cur.mem = memory(m.read("proc/meminfo"), m.read("proc/spl/kstat/zfs/arcstats"))
	// Disks and network
	if !first {
		m.cur.io = m.ioNow(dt)
	} else {
		m.ioNow(1) // prime the counters
	}

	// Processes
	m.procs(dt, dtotal, first)

	// Publish all series together. Later ticks allocate fresh slices and
	// maps, so readers can keep the previous sample while we collect.
	m.mu.Lock()
	m.published = m.cur
	var closed *Point
	if !first {
		m.live = append(m.live, p)
		if len(m.live) > liveLen {
			m.live = m.live[len(m.live)-liveLen:]
		}
		closed = m.minute(p)
	}

	if n := len(m.memLive); n == 0 || now.Sub(m.memLive[n-1].T) >= memEvery-interval/2 {
		mm := m.cur.mem
		m.memLive = append(m.memLive, MemPoint{T: now, Apps: mm.Apps, ARC: mm.ARC, Cache: mm.Cache, Free: mm.Free})
		if len(m.memLive) > memLen {
			m.memLive = m.memLive[len(m.memLive)-memLen:]
		}
	}

	m.mu.Unlock()
	if closed != nil {
		m.saveMinute(*closed, p.T.Add(-keep))
	}
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

// parseStat reads the cpu rows of /proc/stat: user nice system idle iowait
// irq softirq steal.
func parseStat(s string) [][]uint64 {
	var rows [][]uint64
	for _, l := range strings.Split(s, "\n") {
		f := strings.Fields(l)
		if len(f) < 9 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		r := make([]uint64, 8)
		for i := 0; i < 8; i++ {
			r[i], _ = strconv.ParseUint(f[i+1], 10, 64)
		}
		rows = append(rows, r)
	}
	return rows
}

func cpuPoint(a, b []uint64) (Point, uint64) {
	d := make([]float64, 8)
	var total uint64
	for i := 0; i < 8; i++ {
		if b[i] >= a[i] {
			d[i] = float64(b[i] - a[i])
			total += b[i] - a[i]
		}
	}
	if total == 0 {
		return Point{}, 0
	}
	t := float64(total)
	return Point{User: round1((d[0] + d[1]) / t * 100), System: round1((d[2] + d[5] + d[6] + d[7]) / t * 100), IOWait: round1(d[4] / t * 100)}, total
}

func cpuInfo(s string) (model string, cores int, mhz float64) {
	var sum float64
	n := 0
	for _, l := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "model name":
			if model == "" {
				model = v
			}
		case "cpu cores":
			if cores == 0 {
				cores, _ = strconv.Atoi(v)
			}
		case "cpu MHz":
			f, _ := strconv.ParseFloat(v, 64)
			sum += f
			n++
		}
	}
	if n > 0 {
		mhz = float64(int(sum / float64(n)))
	}
	return
}

// temp reads the CPU temperature from a known hwmon driver.
func (m *Monitor) temp() float64 {
	names, _ := filepath.Glob(m.path("sys/class/hwmon/hwmon*/name"))
	for _, n := range names {
		b, _ := os.ReadFile(n)
		switch strings.TrimSpace(string(b)) {
		case "k10temp", "coretemp", "zenpower", "cpu_thermal":
			t, err := os.ReadFile(filepath.Join(filepath.Dir(n), "temp1_input"))
			if err == nil {
				v, _ := strconv.ParseFloat(strings.TrimSpace(string(t)), 64)
				return float64(int(v / 1000))
			}
		}
	}
	return 0
}

func kv(s string) map[string]int64 {
	out := map[string]int64{}
	for _, l := range strings.Split(s, "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 {
			v, err := strconv.ParseInt(f[1], 10, 64)
			if err == nil {
				out[strings.TrimSuffix(f[0], ":")] = v
			}
		}
	}
	return out
}

func memory(meminfo, arcstats string) Memory {
	mi := kv(meminfo)
	k := func(s string) int64 { return mi[s] * 1024 }
	mem := Memory{Total: k("MemTotal"), Free: k("MemFree"), Cache: k("Buffers") + k("Cached") + k("SReclaimable"), SwapTotal: k("SwapTotal")}
	mem.SwapUsed = mem.SwapTotal - k("SwapFree")
	// arcstats: name type data
	arc := map[string]int64{}
	for _, l := range strings.Split(arcstats, "\n") {
		f := strings.Fields(l)
		if len(f) == 3 {
			if v, err := strconv.ParseInt(f[2], 10, 64); err == nil {
				arc[f[0]] = v
			}
		}
	}
	mem.ARC = arc["size"]
	if h, ms := arc["hits"], arc["misses"]; h+ms > 0 {
		mem.ARCHit = round1(float64(h) / float64(h+ms) * 100)
	}
	mem.Apps = max(0, mem.Total-mem.Free-mem.Cache-mem.ARC)
	return mem
}

// minute folds a live point into the current minute's average.
func (m *Monitor) minute(p Point) *Point {
	var closed *Point
	t := p.T.Truncate(time.Minute)
	if !m.minuteOpen.IsZero() && !t.Equal(m.minuteOpen) && len(m.minuteAcc) > 0 {
		var avg Point
		for _, q := range m.minuteAcc {
			avg.User += q.User
			avg.System += q.System
			avg.IOWait += q.IOWait
		}
		n := float64(len(m.minuteAcc))
		avg = Point{T: m.minuteOpen, User: round1(avg.User / n), System: round1(avg.System / n), IOWait: round1(avg.IOWait / n)}
		m.minutes = append(m.minutes, avg)
		cut := p.T.Add(-keep)
		for len(m.minutes) > 0 && m.minutes[0].T.Before(cut) {
			m.minutes = m.minutes[1:]
		}
		closed = &avg
		m.minuteAcc = nil
	}
	m.minuteOpen = t
	m.minuteAcc = append(m.minuteAcc, p)
	return closed
}

func (m *Monitor) loadHistory() {
	if m.DB == nil {
		return
	}
	_, _ = m.DB.Exec(`CREATE TABLE IF NOT EXISTS monitor_cpu (t INTEGER PRIMARY KEY, user REAL, system REAL, iowait REAL)`)
	rows, err := m.DB.Query(`SELECT t, user, system, iowait FROM monitor_cpu WHERE t >= ? ORDER BY t`, m.now().Add(-keep).Unix())
	if err != nil {
		return
	}
	defer rows.Close()
	m.mu.Lock()
	defer m.mu.Unlock()
	for rows.Next() {
		var t int64
		var p Point
		if rows.Scan(&t, &p.User, &p.System, &p.IOWait) == nil {
			p.T = time.Unix(t, 0).In(tz.Local())
			m.minutes = append(m.minutes, p)
		}
	}
}

func (m *Monitor) saveMinute(p Point, cut time.Time) {
	if m.DB == nil {
		return
	}
	_, _ = m.DB.Exec(`INSERT OR REPLACE INTO monitor_cpu (t, user, system, iowait) VALUES (?, ?, ?, ?)`, p.T.Unix(), p.User, p.System, p.IOWait)
	if p.T.Minute() == 0 {
		_, _ = m.DB.Exec(`DELETE FROM monitor_cpu WHERE t < ?`, cut.Unix())
	}
}

// refreshPools maps disks to pools every 30 s.
func (m *Monitor) refreshPools(ctx context.Context, now time.Time) {
	due := m.Inventory != nil && now.Sub(m.poolAt) >= 30*time.Second
	if due {
		m.poolAt = now
	}
	if !due {
		return
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return
	}
	poolOf := map[string]string{}
	for _, p := range inv.Pools {
		if p.Engine == "mergerfs" || !p.Imported {
			continue
		}
		for _, mb := range p.Members {
			if mb.Disk != "" {
				poolOf[mb.Disk] = p.Name
			}
		}
	}
	for _, d := range inv.Disks {
		if d.System && poolOf[d.Name] == "" {
			poolOf[d.Name] = "system:" + d.Name
		}
	}
	m.poolOf = poolOf
}

var reWhole = regexp.MustCompile(`^(sd[a-z]+|vd[a-z]+|nvme\d+n\d+|xvd[a-z]+)$`)

// ioNow is throughput per pool (pool disks summed) and per interface.
func (m *Monitor) ioNow(dt float64) []IO {
	cur := map[string][3]uint64{}
	for _, l := range strings.Split(m.read("proc/diskstats"), "\n") {
		f := strings.Fields(l)
		if len(f) < 14 || !reWhole.MatchString(f[2]) {
			continue
		}
		r, _ := strconv.ParseUint(f[5], 10, 64)
		w, _ := strconv.ParseUint(f[9], 10, 64)
		t, _ := strconv.ParseUint(f[12], 10, 64)
		cur[f[2]] = [3]uint64{r * 512, w * 512, t}
	}
	type acc struct {
		r, w, busy float64
		n          int
	}
	groups := map[string]*acc{}
	for d, c := range cur {
		p, ok := m.prevDisk[d]
		if !ok || m.poolOf[d] == "" {
			continue
		}
		g := groups[m.poolOf[d]]
		if g == nil {
			g = &acc{}
			groups[m.poolOf[d]] = g
		}
		g.r += float64(c[0]-min(c[0], p[0])) / dt
		g.w += float64(c[1]-min(c[1], p[1])) / dt
		g.busy = max(g.busy, min(100, float64(c[2]-min(c[2], p[2]))/(dt*10)))
		g.n++
	}
	m.prevDisk = cur
	var out []IO
	for name, g := range groups {
		io := IO{Kind: "pool", Name: name, About: strconv.Itoa(g.n) + " disks", Read: g.r, Write: g.w, Busy: round1(g.busy)}
		if d, ok := strings.CutPrefix(name, "system:"); ok {
			io.Kind, io.Name, io.About = "disk", d, "system"
		}
		out = append(out, io)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == "pool"
		}
		return out[i].Name < out[j].Name
	})
	// Network: physical interfaces only.
	ncur := map[string][2]uint64{}
	for _, l := range strings.Split(m.read("proc/net/dev"), "\n") {
		name, rest, ok := strings.Cut(l, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "lo" || strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "virbr") {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		rx, _ := strconv.ParseUint(f[0], 10, 64)
		tx, _ := strconv.ParseUint(f[8], 10, 64)
		ncur[name] = [2]uint64{rx, tx}
	}
	var names []string
	for n := range ncur {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c, p := ncur[n], m.prevNet[n]
		if _, ok := m.prevNet[n]; !ok {
			continue
		}
		io := IO{Kind: "net", Name: n, Read: float64(c[0]-min(c[0], p[0])) / dt, Write: float64(c[1]-min(c[1], p[1])) / dt}
		if sp, err := strconv.ParseFloat(strings.TrimSpace(m.read("sys/class/net/"+n+"/speed")), 64); err == nil && sp > 0 {
			io.About = speed(sp)
			io.Busy = round1(min(100, max(io.Read, io.Write)*8/(sp*1e6)*100))
		}
		out = append(out, io)
	}
	m.prevNet = ncur
	return out
}

func speed(mbps float64) string {
	if mbps >= 1000 {
		return strconv.FormatFloat(mbps/1000, 'g', 3, 64) + " GbE"
	}
	return strconv.Itoa(int(mbps)) + " Mb/s"
}

// ---- processes ----------------------------------------------------------------

var (
	reJob    = regexp.MustCompile(`packrat-job-(\d+)-`)
	reDocker = regexp.MustCompile(`docker-([0-9a-f]{64})\.scope`)
	zfsK     = []string{"z_", "txg_", "spl_", "arc_", "dbu_", "dp_", "zthr", "l2arc", "zvol", "mmp", "dbuf_"}
	unitWhat = map[string][2]string{
		"smb": {"SMB", "/shares"}, "nmb": {"SMB name service", "/shares"}, "nfs-server": {"NFS", "/shares"}, "rpc-statd": {"NFS", "/shares"},
		"sshd": {"SSH", "/network"}, "packratd": {"Packrat", ""}, "docker": {"Docker", "/docker"}, "containerd": {"Docker", "/docker"},
		"zfs-zed": {"ZFS events", "/storage"}, "crond": {"cron", ""}, "chronyd": {"time sync", ""},
	}
)

type procInfo struct {
	pid, ppid  int
	comm       string
	ticks      uint64
	rss        int64
	read, writ uint64
	cgroup     string
}

func (m *Monitor) scanProcs() []procInfo {
	dirs, _ := os.ReadDir(m.path("proc"))
	out := make([]procInfo, 0, len(dirs))
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		base := "proc/" + d.Name() + "/"
		st := m.read(base + "stat")
		i, j := strings.IndexByte(st, '('), strings.LastIndexByte(st, ')')
		if i < 0 || j < i {
			continue
		}
		p := procInfo{pid: pid, comm: st[i+1 : j]}
		f := strings.Fields(st[j+1:])
		if len(f) < 22 {
			continue
		}
		p.ppid, _ = strconv.Atoi(f[1])
		u, _ := strconv.ParseUint(f[11], 10, 64)
		s, _ := strconv.ParseUint(f[12], 10, 64)
		p.ticks = u + s
		rssPages, _ := strconv.ParseInt(f[21], 10, 64)
		p.rss = rssPages * 4096
		for _, l := range strings.Split(m.read(base+"io"), "\n") {
			if v, ok := strings.CutPrefix(l, "read_bytes: "); ok {
				p.read, _ = strconv.ParseUint(v, 10, 64)
			}
			if v, ok := strings.CutPrefix(l, "write_bytes: "); ok {
				p.writ, _ = strconv.ParseUint(v, 10, 64)
			}
		}
		if cg := m.read(base + "cgroup"); cg != "" {
			p.cgroup = strings.TrimSpace(strings.Split(cg, "\n")[0])
		}
		out = append(out, p)
	}
	return out
}

// group names a process's group: a container, a Packrat job, a systemd
// unit, a kernel subsystem, logins.
func (m *Monitor) group(p procInfo) (key string, g Proc) {
	switch {
	case p.pid == 2 || p.ppid == 2:
		for _, z := range zfsK {
			if strings.HasPrefix(p.comm, z) {
				return "k:zfs", Proc{Name: "ZFS (kernel)", What: "ZFS threads", Href: "/storage"}
			}
		}
		if strings.HasPrefix(p.comm, "md") && (strings.Contains(p.comm, "raid") || strings.Contains(p.comm, "resync") || strings.Contains(p.comm, "reshape")) {
			return "k:md", Proc{Name: "mdadm (kernel)", What: "RAID threads", Href: "/storage"}
		}
		return "k", Proc{Name: "Kernel", What: "other kernel threads"}
	}
	if mm := reDocker.FindStringSubmatch(p.cgroup); mm != nil {
		name, stack := m.container(mm[1])
		g := Proc{Name: name, What: "Container", Href: "/docker"}
		if stack != "" {
			g.What, g.Href = "Container · stack "+stack, "/docker?stack="+stack
		}
		return "c:" + mm[1], g
	}
	if mm := reJob.FindStringSubmatch(p.cgroup); mm != nil {
		return "j:" + mm[1], Proc{Name: p.comm, What: "Packrat job " + mm[1], Href: "/jobs?job=" + mm[1]}
	}
	if strings.Contains(p.cgroup, "/user.slice") {
		return "u", Proc{Name: "Logins", What: "SSH and console sessions", Href: "/network"}
	}
	// The unit: the last path element that is a .service or .mount
	// (services can keep processes in sub-groups).
	unit := ""
	for _, el := range strings.Split(p.cgroup, "/") {
		if strings.HasSuffix(el, ".service") || strings.HasSuffix(el, ".mount") {
			unit = el
		}
	}
	if unit != "" {
		mount := strings.HasSuffix(unit, ".mount")
		unit = strings.TrimSuffix(strings.TrimSuffix(unit, ".service"), ".mount")
		w := unitWhat[unit]
		if mount {
			w = [2]string{"mergerfs pool", "/storage"}
		}
		name := p.comm
		if w[0] == "" {
			w[0] = unit + " service"
		}
		if unit == "docker" || unit == "containerd" {
			name = "dockerd + containerd"
		}
		return "s:" + w[0], Proc{Name: name, What: w[0], Href: w[1]}
	}
	return "p:" + p.comm, Proc{Name: p.comm}
}

// container names a Docker container from its config on disk.
func (m *Monitor) container(id string) (string, string) {
	if m.ctrNames == nil {
		m.ctrNames = map[string][2]string{}
	}
	if v, ok := m.ctrNames[id]; ok {
		return v[0], v[1]
	}
	var cfg struct {
		Name   string
		Config struct{ Labels map[string]string }
	}
	name, stack := id[:12], ""
	if json.Unmarshal([]byte(m.read("var/lib/docker/containers/"+id+"/config.v2.json")), &cfg) == nil && cfg.Name != "" {
		name, stack = strings.TrimPrefix(cfg.Name, "/"), cfg.Config.Labels["com.docker.compose.project"]
	}
	m.ctrNames[id] = [2]string{name, stack}
	return name, stack
}

func (m *Monitor) procs(dt float64, dtotal uint64, first bool) {
	ps := m.scanProcs()
	gpu := m.gpus(ps, dt, first)
	cur := make(map[int][3]uint64, len(ps))
	groups := map[string]*Proc{}
	flat, all := make([]Proc, 0, len(ps)), make([]Proc, 0, len(ps))
	for _, p := range ps {
		cur[p.pid] = [3]uint64{p.ticks, p.read, p.writ}
		prev, seen := m.prevProc[p.pid]
		var cpu, rd, wr float64
		if seen && !first && dtotal > 0 {
			// dtotal is in ticks over all threads; a process's ticks are
			// over one, so the share of the whole machine is d/dtotal.
			cpu = float64(p.ticks-min(p.ticks, prev[0])) / float64(dtotal) * 100
			rd = float64(p.read-min(p.read, prev[1])) / dt
			wr = float64(p.writ-min(p.writ, prev[2])) / dt
		}
		key, g := m.group(p)
		gp := groups[key]
		if gp == nil {
			g2 := g
			g2.gpu = gpuUse{}
			gp = &g2
			groups[key] = gp
		}
		gp.Count++
		gp.CPU += cpu
		gp.Mem += p.rss
		gp.Read += rd
		gp.Write += wr
		gp.gpu.add(gpu[p.pid])
		one := Proc{Name: p.comm, What: g.What, Href: g.Href, Count: 1, PID: p.pid, PPID: p.ppid, CPU: cpu, Mem: p.rss, Read: rd, Write: wr, GPU: gpu[p.pid].busiest(), gpu: gpu[p.pid]}
		all = append(all, one)
		one.CPU = round1(cpu)
		flat = append(flat, one)
	}
	m.prevProc = cur
	var out []Proc
	ctrs := map[string]ContainerUsage{}
	for k, g := range groups {
		g.CPU, g.GPU = round1(g.CPU), g.gpu.busiest()
		if id, ok := strings.CutPrefix(k, "c:"); ok && len(id) >= 12 {
			ctrs[id[:12]] = ContainerUsage{CPU: g.CPU, Mem: g.Mem}
		}
		if k == "k:zfs" {
			g.Mem, g.MemARC = m.cur.mem.ARC, true
		}
		out = append(out, *g)
	}
	sortProcs(out, "cpu")
	// The busiest 50 and the 50 using the most memory: sorting by memory
	// must find a big idle process too (#80).
	sortProcs(flat, "mem")
	byMem := append([]Proc{}, flat[:min(len(flat), 50)]...)
	sortProcs(flat, "cpu")
	if len(flat) > 50 {
		flat = flat[:50]
	}
	for _, p := range byMem {
		if !slices.ContainsFunc(flat, func(q Proc) bool { return q.PID == p.PID }) {
			flat = append(flat, p)
		}
	}
	m.cur.groups, m.cur.flat, m.cur.all, m.cur.ctrs = out, flat, all, ctrs
}

// ContainerUsage is a container's share of the whole machine's CPU (0–100,
// like the system monitor) and its processes' memory.
type ContainerUsage struct {
	CPU float64
	Mem int64
}

// Containers is the latest sample's usage per running container, by its
// 12-character ID (the Docker page, owner 2026-12-13: no docker stats).
// Nil until the monitor has sampled.
func (m *Monitor) Containers() map[string]ContainerUsage {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.published.ctrs == nil {
		return nil
	}
	out := make(map[string]ContainerUsage, len(m.published.ctrs))
	for k, v := range m.published.ctrs {
		out[k] = v
	}
	return out
}

func sortProcs(ps []Proc, by string) {
	sort.SliceStable(ps, func(i, j int) bool {
		if by == "mem" {
			return ps[i].Mem > ps[j].Mem
		}
		if ps[i].CPU != ps[j].CPU {
			return ps[i].CPU > ps[j].CPU
		}
		return ps[i].Mem > ps[j].Mem
	})
}

// View is how the processes are listed.
type View int

const (
	Groups    View = iota // by service, container and job
	Processes             // the busiest single processes
	Tree                  // every process under its parent
)

// Snapshot answers for a range (live, 1h, 24h, 7d) and a view.
func (m *Monitor) Snapshot(rng string, view View, sortBy string) Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Snapshot{At: m.published.at, Range: rng, CPU: m.published.cpu, Memory: m.published.mem, IO: append([]IO{}, m.published.io...), GPUs: append([]GPU{}, m.published.gpus...)}
	switch rng {
	case "1h", "24h", "7d":
		span := map[string]time.Duration{"1h": time.Hour, "24h": 24 * time.Hour, "7d": keep}[rng]
		step := map[string]int{"1h": 1, "24h": 5, "7d": 30}[rng]
		s.Interval = step * 60
		s.CPU.Points = bucket(m.minutes, m.published.at.Add(-span), step)
	default:
		s.Range, s.Interval = "live", int(interval.Seconds())
		s.CPU.Points = append([]Point{}, m.live...)
	}
	if s.CPU.Points == nil {
		s.CPU.Points = []Point{}
	}
	if s.CPU.PerThread == nil {
		s.CPU.PerThread = []float64{}
	}
	s.Memory.Points = append([]MemPoint{}, m.memLive...)
	if view == Tree {
		s.Procs = tree(m.published.all, sortBy)
	} else {
		src := m.published.groups
		if view == Processes {
			src = m.published.flat
		}
		s.Procs = append([]Proc{}, src...)
		sortProcs(s.Procs, sortBy)
		if len(s.Procs) > 30 {
			s.Procs = s.Procs[:30]
		}
	}
	s.Note = m.note()
	return s
}

// bucket averages minute points into steps of n minutes from since.
func bucket(ps []Point, since time.Time, n int) []Point {
	var out []Point
	var acc Point
	k := 0
	var start time.Time
	for _, p := range ps {
		if p.T.Before(since) {
			continue
		}
		if k == 0 {
			start = p.T
		}
		acc.User += p.User
		acc.System += p.System
		acc.IOWait += p.IOWait
		k++
		if k == n || p.T.Sub(start) >= time.Duration(n)*time.Minute {
			out = append(out, Point{T: start, User: round1(acc.User / float64(k)), System: round1(acc.System / float64(k)), IOWait: round1(acc.IOWait / float64(k))})
			acc, k = Point{}, 0
		}
	}
	if k > 0 {
		out = append(out, Point{T: start, User: round1(acc.User / float64(k)), System: round1(acc.System / float64(k)), IOWait: round1(acc.IOWait / float64(k))})
	}
	return out
}

// note explains a high iowait: the busiest pool, and a job using it.
func (m *Monitor) note() string {
	if m.published.cpu.Now.IOWait < 10 {
		return ""
	}
	var busy *IO
	for i := range m.published.io {
		if m.published.io[i].Kind != "net" && (busy == nil || m.published.io[i].Busy > busy.Busy) {
			busy = &m.published.io[i]
		}
	}
	s := "iowait is " + strconv.Itoa(int(m.published.cpu.Now.IOWait)) + "%: the CPU is mostly waiting for disks, not busy"
	if busy != nil && busy.Busy > 20 {
		s += ". " + busy.Name + "'s disks are " + strconv.Itoa(int(busy.Busy)) + "% busy"
	}
	for _, g := range m.published.groups {
		if strings.HasPrefix(g.What, "Packrat job") && (g.Read+g.Write) > 1e6 {
			s += " (" + g.What + ": " + g.Name + ")"
			break
		}
	}
	return s + "."
}
