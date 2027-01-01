package monitor

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GPU is a graphics card now. The kernel counts each engine's time per
// program that has the card open (/proc/PID/fdinfo, drm-usage-stats), so no
// vendor tool runs. Intel (i915, xe) and AMD (amdgpu) count it; NVIDIA's own
// driver doesn't, so its cards aren't listed.
type GPU struct {
	Name   string `json:"name"`
	Driver string `json:"driver"`
	PCI    string `json:"pci"`
	// Busy is the busiest engine, in percent.
	Busy    float64  `json:"busy_pct"`
	Engines []Engine `json:"engines"`
	TempC   float64  `json:"temp_c,omitempty"`
	// The card's own memory, in bytes (none on integrated graphics): used by
	// programs, and the total where the driver says it (amdgpu).
	MemUsed  int64 `json:"mem_used,omitempty"`
	MemTotal int64 `json:"mem_total,omitempty"`
}

// Engine is one kind of work a GPU does side by side with the others.
type Engine struct {
	Name string  `json:"name"`
	Busy float64 `json:"busy_pct"`
}

// gpuUse is a process's (or a group's) share of each engine: card and
// engine → percent.
type gpuUse map[string]float64

func (u gpuUse) add(v gpuUse) {
	for k, p := range v {
		u[k] += p
	}
}

// busiest is the figure shown for a program: its busiest engine.
func (u gpuUse) busiest() float64 {
	var hi float64
	for _, p := range u {
		hi = max(hi, p)
	}
	return round1(min(100, hi))
}

// gpuFDEvery is how often every process's open files are looked through for
// a GPU; in between only the ones found, and new processes, are read.
const gpuFDEvery = 10 * time.Second

var gpuDrivers = map[string]string{"i915": "Intel", "xe": "Intel", "amdgpu": "AMD"}

// engineName: the drivers' names for the same things.
var engineName = map[string]string{
	"render": "3D", "rcs": "3D", "gfx": "3D",
	"compute": "Compute", "ccs": "Compute",
	"video": "Video", "vcs": "Video", "video-enhance": "Video enhance", "vecs": "Video enhance",
	"dec": "Video decode", "enc": "Video encode", "enc_1": "Video encode 2", "jpeg": "JPEG",
	"copy": "Copy", "bcs": "Copy", "dma": "Copy",
}

// gpuCount is an engine's counter for one client: nanoseconds busy (total 0),
// or cycles busy out of total cycles (xe).
type gpuCount struct{ busy, total uint64 }

type gpuClient struct {
	driver, pci, id string
	engines         map[string]gpuCount
	capacity        map[string]float64
	mem             int64
}

// parseFdinfo reads one open GPU file's counters.
func parseFdinfo(s string) (c gpuClient, ok bool) {
	c.engines, c.capacity = map[string]gpuCount{}, map[string]float64{}
	var vram int64
	for _, l := range strings.Split(s, "\n") {
		k, v, found := strings.Cut(l, ":")
		k, isDRM := strings.CutPrefix(k, "drm-")
		f := strings.Fields(v)
		if !found || !isDRM || len(f) == 0 {
			continue
		}
		n, _ := strconv.ParseUint(f[0], 10, 64)
		size := int64(n)
		if len(f) > 1 {
			switch f[1] {
			case "KiB":
				size <<= 10
			case "MiB":
				size <<= 20
			}
		}
		switch {
		case k == "driver":
			c.driver = f[0]
		case k == "pdev":
			c.pci = f[0]
		case k == "client-id":
			c.id = f[0]
		case strings.HasPrefix(k, "engine-capacity-"):
			c.capacity[k[len("engine-capacity-"):]] = float64(n)
		case strings.HasPrefix(k, "engine-"):
			c.engines[k[len("engine-"):]] = gpuCount{busy: n}
		case strings.HasPrefix(k, "total-cycles-"):
			e := c.engines[k[len("total-cycles-"):]]
			e.total = n
			c.engines[k[len("total-cycles-"):]] = e
		case strings.HasPrefix(k, "cycles-"):
			e := c.engines[k[len("cycles-"):]]
			e.busy = n
			c.engines[k[len("cycles-"):]] = e
		case strings.HasPrefix(k, "resident-local"), strings.HasPrefix(k, "resident-vram"):
			c.mem += size
		case k == "memory-vram": // amdgpu's older name, beside the new one
			vram = size
		}
	}
	if c.mem == 0 {
		c.mem = vram
	}
	return c, c.id != "" && c.pci != ""
}

// cards lists the GPUs whose driver counts engine time.
func (m *Monitor) cards() []GPU {
	dirs, _ := filepath.Glob(m.path("sys/class/drm/card[0-9]*"))
	var out []GPU
	for _, d := range dirs {
		if strings.Contains(filepath.Base(d), "-") { // a connector
			continue
		}
		b, _ := os.ReadFile(filepath.Join(d, "device/uevent"))
		g, id := GPU{Engines: []Engine{}}, ""
		for _, l := range strings.Split(string(b), "\n") {
			switch k, v, _ := strings.Cut(l, "="); k {
			case "DRIVER":
				g.Driver = v
			case "PCI_ID":
				id = v
			case "PCI_SLOT_NAME":
				g.PCI = v
			}
		}
		if gpuDrivers[g.Driver] == "" || g.PCI == "" {
			continue
		}
		g.Name = m.gpuName(g.Driver, id)
		num := func(pattern string) float64 {
			files, _ := filepath.Glob(filepath.Join(d, pattern))
			for _, f := range files {
				if b, err := os.ReadFile(f); err == nil {
					v, _ := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
					return v
				}
			}
			return 0
		}
		g.TempC = float64(int(num("device/hwmon/hwmon*/temp[12]_input") / 1000))
		g.MemTotal = int64(num("device/mem_info_vram_total"))
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PCI < out[j].PCI })
	return out
}

// gpuName is the card's name from the system's PCI ID list, or its maker's.
func (m *Monitor) gpuName(driver, id string) string {
	if n, ok := m.gpuNames[id]; ok {
		return n
	}
	name := gpuDrivers[driver] + " GPU"
	vendor, device, _ := strings.Cut(strings.ToLower(id), ":")
	in := false
	for _, f := range []string{"usr/share/hwdata/pci.ids", "usr/share/misc/pci.ids"} {
		list := m.read(f)
		for _, l := range strings.Split(list, "\n") {
			if l == "" || l[0] == '#' {
				continue
			}
			if l[0] != '\t' {
				if in {
					break // past the vendor
				}
				in = strings.HasPrefix(l, vendor+" ")
				continue
			}
			if v, ok := strings.CutPrefix(l, "\t"+device+" "); in && ok {
				name = strings.TrimSpace(v)
				// "DG2 [Arc A380]": the name in brackets is the one it's sold by
				if _, b, ok := strings.Cut(name, "["); ok {
					name = strings.TrimSuffix(b, "]")
				}
				if !strings.HasPrefix(name, gpuDrivers[driver]) {
					name = gpuDrivers[driver] + " " + name
				}
				break
			}
		}
		if list != "" {
			break
		}
	}
	if m.gpuNames == nil {
		m.gpuNames = map[string]string{}
	}
	m.gpuNames[id] = name
	return name
}

// drmFiles needs only the descriptor numbers. Read them in bounded
// batches without sorting or constructing a DirEntry for every socket.
func (m *Monitor) drmFiles(base string) []string {
	dir := m.path(base + "/fd")
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer f.Close()
	var files []string
	for {
		names, err := f.Readdirnames(128)
		for _, name := range names {
			if to, e := os.Readlink(dir + "/" + name); e == nil && strings.HasPrefix(to, "/dev/dri/") {
				files = append(files, base+"/fdinfo/"+name)
			}
		}
		if err != nil {
			break
		}
	}
	// Keep the same order for clients with several open descriptors.
	sort.Strings(files)
	return files
}

// gpuFiles is the fdinfo paths of each process's open GPU files.
func (m *Monitor) gpuFiles(ps []procInfo, now time.Time) map[int][]string {
	all := m.gpuFDs == nil || now.Sub(m.gpuFDAt) >= gpuFDEvery
	if all {
		m.gpuFDAt = now
	}
	next := make(map[int][]string, len(ps))
	for _, p := range ps {
		if known, ok := m.gpuFDs[p.pid]; ok && !all {
			next[p.pid] = known
			continue
		}
		base := "proc/" + strconv.Itoa(p.pid)
		var files []string
		if p.pid != 2 && p.ppid != 2 { // kernel threads have no open files
			files = m.drmFiles(base)
		}
		next[p.pid] = files
	}
	m.gpuFDs = next
	return next
}

// gpus samples every card and what each process uses of it.
func (m *Monitor) gpus(ps []procInfo, dt float64, first bool) map[int]gpuUse {
	m.cur.gpus = m.cards()
	if len(m.cur.gpus) == 0 {
		m.gpuFDs, m.prevGPU = nil, nil
		return nil
	}
	files := m.gpuFiles(ps, m.prevAt)
	cur := map[string]gpuCount{}
	use, total := map[int]gpuUse{}, gpuUse{}
	seen := map[string]bool{}
	mem := map[string]int64{}
	for _, p := range ps {
		for _, f := range files[p.pid] {
			c, ok := parseFdinfo(m.read(f))
			client := c.pci + "/" + c.id
			// One client can be open many times, also in child processes.
			if !ok || seen[client] {
				continue
			}
			seen[client] = true
			mem[c.pci] += c.mem
			for e, n := range c.engines {
				key := client + "/" + e
				cur[key] = n
				engine := c.pci + "|" + e
				total[engine] += 0 // listed, also when idle
				prev, had := m.prevGPU[key]
				if !had || first || n.busy <= prev.busy {
					continue
				}
				span := dt * 1e9
				if n.total > 0 {
					span = float64(n.total - min(n.total, prev.total))
				}
				if span <= 0 {
					continue
				}
				pct := min(100, float64(n.busy-prev.busy)/span/max(1, c.capacity[e])*100)
				if use[p.pid] == nil {
					use[p.pid] = gpuUse{}
				}
				use[p.pid][engine] += pct
				total[engine] += pct
			}
		}
	}
	m.prevGPU = cur
	for i := range m.cur.gpus {
		g := &m.cur.gpus[i]
		g.MemUsed = mem[g.PCI]
		for k, pct := range total {
			e, ok := strings.CutPrefix(k, g.PCI+"|")
			if !ok {
				continue
			}
			name := engineName[e]
			if name == "" {
				name = e
			}
			pct = round1(min(100, pct))
			g.Engines = append(g.Engines, Engine{Name: name, Busy: pct})
			g.Busy = max(g.Busy, pct)
		}
		sort.Slice(g.Engines, func(a, b int) bool { return g.Engines[a].Name < g.Engines[b].Name })
	}
	return use
}
