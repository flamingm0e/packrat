package monitor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// openGPU gives a process an open GPU file with these counters.
func openGPU(t *testing.T, root string, pid int, fd, fdinfo string) {
	t.Helper()
	write(t, root, "proc/"+itoa(pid)+"/fdinfo/"+fd, fdinfo)
	link := filepath.Join(root, "proc", itoa(pid), "fd", fd)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/dri/renderD128", link); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
}

func TestGPU(t *testing.T) {
	root := t.TempDir()
	write(t, root, "proc/stat", "cpu  0 0 0 0 0 0 0 0 0 0\ncpu0 0 0 0 0 0 0 0 0 0 0\n")
	write(t, root, "sys/class/drm/card0/device/uevent", "DRIVER=i915\nPCI_CLASS=30000\nPCI_ID=8086:56A5\nPCI_SLOT_NAME=0000:03:00.0\n")
	write(t, root, "sys/class/drm/card0-DP-1/status", "connected\n")
	write(t, root, "sys/class/drm/card1/device/uevent", "DRIVER=xe\nPCI_ID=8086:64A0\nPCI_SLOT_NAME=0000:00:02.0\n")
	write(t, root, "sys/class/drm/card1/device/hwmon/hwmon4/temp2_input", "48000\n")
	// a server's management chip: no engines to count
	write(t, root, "sys/class/drm/card2/device/uevent", "DRIVER=ast\nPCI_ID=1A03:2000\nPCI_SLOT_NAME=0000:05:00.0\n")
	write(t, root, "usr/share/hwdata/pci.ids", "# list\n1002  AMD\n\t56a5  Wrong vendor\n8086  Intel Corporation\n\t56a5  DG2 [Arc A380]\n\t\t1849 6006  a board\n\t64a0  Lunar Lake [Intel Arc Graphics 130V / 140V]\n")
	cid := strings.Repeat("ab", 32)
	cg := "/system.slice/docker-" + cid + ".scope"
	proc(t, root, 400, 1, "jellyfin", 0, 0, 0, cg)
	proc(t, root, 401, 400, "ffmpeg", 0, 0, 0, cg)
	proc(t, root, 402, 400, "ffmpeg", 0, 0, 0, cg)
	proc(t, root, 500, 1, "llama", 0, 0, 0, "/system.slice/llama.service")

	i915 := func(client string, render, video int) string {
		return fmt.Sprintf("pos:\t0\ndrm-driver:\ti915\ndrm-client-id:\t%s\ndrm-pdev:\t0000:03:00.0\ndrm-total-local0:\t99 MiB\ndrm-resident-local0:\t64 MiB\ndrm-resident-system0:\t8 MiB\ndrm-engine-render:\t%d ns\ndrm-engine-copy:\t0 ns\ndrm-engine-video:\t%d ns\ndrm-engine-capacity-video:\t2\n", client, render, video)
	}
	xe := func(busy, total int) string {
		return fmt.Sprintf("drm-driver:\txe\ndrm-client-id:\t7\ndrm-pdev:\t0000:00:02.0\ndrm-resident-gtt:\t424528 KiB\ndrm-cycles-ccs:\t%d\ndrm-total-cycles-ccs:\t%d\n", busy, total)
	}
	const s = 1_000_000_000
	openGPU(t, root, 401, "5", i915("11", 0, 0))
	openGPU(t, root, 401, "6", i915("11", 0, 0)) // the same client again
	openGPU(t, root, 402, "5", i915("12", 0, 5*s))
	openGPU(t, root, 500, "9", xe(1000, 50000))
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	m := &Monitor{Root: root, Now: func() time.Time { return now }}
	m.Tick(context.Background())
	if g := m.Snapshot("live", Groups, "cpu").GPUs; len(g) != 2 || g[0].Busy != 0 || g[1].Busy != 0 {
		t.Fatalf("the first sample has nothing to compare with: %+v", g)
	}

	// 2 s later: one ffmpeg used 1 s of render and 2 s of the two video
	// engines, the other 1 s of video; llama 250 of 1000 cycles.
	now = now.Add(2 * time.Second)
	write(t, root, "proc/stat", "cpu  10 0 0 90 0 0 0 0 0 0\ncpu0 10 0 0 90 0 0 0 0 0 0\n")
	openGPU(t, root, 401, "5", i915("11", 1*s, 2*s))
	openGPU(t, root, 401, "6", i915("11", 1*s, 2*s))
	openGPU(t, root, 402, "5", i915("12", 0, 6*s))
	openGPU(t, root, 500, "9", xe(1250, 51000))
	m.Tick(context.Background())
	snap := m.Snapshot("live", Groups, "cpu")
	if len(snap.GPUs) != 2 {
		t.Fatalf("gpus = %+v", snap.GPUs)
	}
	xeCard, arc := snap.GPUs[0], snap.GPUs[1]
	if xeCard.Name != "Intel Arc Graphics 130V / 140V" || xeCard.Busy != 25 || xeCard.TempC != 48 || xeCard.MemUsed != 0 {
		t.Errorf("xe card = %+v", xeCard)
	}
	if arc.Name != "Intel Arc A380" || arc.Busy != 75 || arc.MemUsed != 128<<20 {
		t.Errorf("i915 card = %+v", arc)
	}
	if got := fmt.Sprint(arc.Engines); got != "[{3D 50} {Copy 0} {Video 75}]" {
		t.Errorf("engines = %s", got)
	}
	use := map[string]float64{}
	for _, p := range snap.Procs {
		use[p.What] = p.GPU
	}
	if use["Container"] != 75 || use["llama service"] != 25 {
		t.Errorf("per group = %v", use)
	}
	for _, p := range m.Snapshot("live", Processes, "cpu").Procs {
		if want := map[int]float64{401: 50, 402: 25, 500: 25}[p.PID]; p.GPU != want {
			t.Errorf("%d: %v%%, want %v%%", p.PID, p.GPU, want)
		}
	}
}

func TestAMDFdinfo(t *testing.T) {
	c, ok := parseFdinfo("drm-driver:\tamdgpu\ndrm-client-id:\t3\ndrm-pdev:\t0000:0b:00.0\ndrm-memory-vram:\t2048 KiB\ndrm-engine-gfx:\t500 ns\ndrm-engine-dec:\t7 ns\n")
	if !ok || c.mem != 2<<20 || c.engines["gfx"].busy != 500 || c.engines["dec"].busy != 7 {
		t.Errorf("client = %+v", c)
	}
	if _, ok := parseFdinfo("pos:\t0\nflags:\t02\n"); ok {
		t.Error("an ordinary file isn't a GPU client")
	}
}

func TestNoGPU(t *testing.T) {
	m := &Monitor{Root: t.TempDir()}
	m.Tick(context.Background())
	if g := m.Snapshot("live", Groups, "").GPUs; g == nil || len(g) != 0 {
		t.Errorf("gpus = %#v, want an empty list", g)
	}
}

func TestTree(t *testing.T) {
	all := []Proc{
		{PID: 1, Name: "systemd", Mem: 5},
		{PID: 2, Name: "kthreadd"},
		{PID: 10, PPID: 1, Name: "idle", Mem: 100},
		{PID: 20, PPID: 1, Name: "shim", Mem: 1},
		{PID: 21, PPID: 20, Name: "a", CPU: 0.26, Mem: 10, gpu: gpuUse{"c|video": 40}},
		{PID: 22, PPID: 20, Name: "b", CPU: 0.26, Mem: 20, gpu: gpuUse{"c|video": 20, "c|render": 50}},
		{PID: 30, PPID: 999, Name: "orphan", Mem: 1},
	}
	show := func(by string) string {
		var out []string
		for _, p := range tree(all, by) {
			out = append(out, strings.Repeat(">", p.Depth)+p.Name)
		}
		return strings.Join(out, " ")
	}
	if got := show("cpu"); got != "systemd >shim >>b >>a >idle orphan kthreadd" {
		t.Errorf("by cpu: %s", got)
	}
	if got := show("mem"); got != "systemd >idle >shim >>b >>a orphan kthreadd" {
		t.Errorf("by memory: %s", got)
	}
	for _, p := range tree(all, "cpu") {
		switch p.Name {
		case "shim": // video 60 together, more than b's render
			if b := p.Branch; b == nil || b.Count != 3 || b.CPU != 0.5 || b.Mem != 31 || b.GPU != 60 {
				t.Errorf("branch = %+v", b)
			}
		case "a":
			if p.Branch != nil {
				t.Error("no children, no branch")
			}
		}
	}
}

func TestDRMFiles(t *testing.T) {
	m := Monitor{Root: t.TempDir()}
	openGPU(t, m.Root, 101, "9", "")
	for i := 10; i < 310; i++ {
		if err := os.Symlink("socket:[123]", m.path("proc/101/fd/"+itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	openGPU(t, m.Root, 101, "311", "")
	if got := strings.Join(m.drmFiles("proc/101"), ","); got != "proc/101/fdinfo/311,proc/101/fdinfo/9" {
		t.Fatal(got)
	}
	if got := m.drmFiles("proc/102"); len(got) != 0 {
		t.Fatal(got)
	}
}
