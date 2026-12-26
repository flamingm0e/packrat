package netstat

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeDev(t *testing.T, path string, rx, tx int64) {
	t.Helper()
	data := fmt.Sprintf(`Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0
enp39s0f0: %d 500 0 0 0 0 0 0 %d 400 0 0 0 0 0 0
docker0: 5 1 0 0 0 0 0 0 5 1 0 0 0 0 0 0
`, rx, tx)
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSampler(t *testing.T) {
	dir := t.TempDir()
	dev := filepath.Join(dir, "dev")
	os.MkdirAll(filepath.Join(dir, "class", "enp39s0f0"), 0o755)
	os.WriteFile(filepath.Join(dir, "class", "enp39s0f0", "speed"), []byte("2500\n"), 0o644)
	s := &Sampler{Src: Sources{NetDev: dev, Route: "testdata/route", SysClass: filepath.Join(dir, "class")}, Interval: 10 * time.Second, Window: time.Minute}

	t0 := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	writeDev(t, dev, 0, 0)
	s.Tick(t0)
	// 10 s later: 50 MB received, 5 MB sent → 40 Mb/s and 4 Mb/s.
	writeDev(t, dev, 50_000_000, 5_000_000)
	s.Tick(t0.Add(10 * time.Second))

	snap := s.Snapshot()
	if snap.Interface != "enp39s0f0" || snap.LinkSpeedMbps != 2500 || snap.IntervalSeconds != 10 {
		t.Fatalf("snapshot: %+v", snap)
	}
	if len(snap.Samples) != 1 || snap.Samples[0].RxBits != 40_000_000 || snap.Samples[0].TxBits != 4_000_000 {
		t.Fatalf("samples: %+v", snap.Samples)
	}
	// Counter reset (e.g. interface restarted): no negative sample.
	writeDev(t, dev, 100, 100)
	s.Tick(t0.Add(20 * time.Second))
	if len(s.Snapshot().Samples) != 1 {
		t.Errorf("a counter reset must not add a sample")
	}
	// Samples older than the window are dropped.
	writeDev(t, dev, 200, 200)
	s.Tick(t0.Add(2 * time.Minute))
	for _, x := range s.Snapshot().Samples {
		if x.Time.Before(t0.Add(time.Minute)) {
			t.Errorf("old sample kept: %v", x.Time)
		}
	}
}

func TestDefaultInterface(t *testing.T) {
	if got := DefaultInterface("testdata/route"); got != "enp39s0f0" {
		t.Errorf("got %q", got)
	}
	if got := DefaultInterface("testdata/missing"); got != "" {
		t.Errorf("missing file: %q", got)
	}
}
