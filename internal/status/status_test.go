package status

import "testing"

func TestCollect(t *testing.T) {
	s := Collect(Sources{
		OSRelease: "../platform/testdata/os-release-almalinux10",
		Kernel:    "testdata/osrelease",
		Uptime:    "testdata/uptime",
		LoadAvg:   "testdata/loadavg",
		MemInfo:   "testdata/meminfo",
		ARCStats:  "testdata/arcstats",
	})
	if s.Load[0] != 0.42 || s.MemTotal != 48990000*1024 || s.MemAvailable != 37000000*1024 || s.ZFSARC != 19539165184 || s.CPUs < 1 {
		t.Errorf("system stats: %+v", s)
	}
	if s.Kernel != "6.12.0-264.22.1.el10_3.x86_64" {
		t.Errorf("kernel: %q", s.Kernel)
	}
	if s.UptimeSeconds != 81752 {
		t.Errorf("uptime: %d", s.UptimeSeconds)
	}
	if !s.Platform.Supported {
		t.Errorf("platform should be supported: %+v", s.Platform)
	}
}

func TestCollectMissingSources(t *testing.T) {
	s := Collect(Sources{OSRelease: "nope", Kernel: "nope", Uptime: "nope"})
	if s.Kernel != "" || s.UptimeSeconds != 0 {
		t.Errorf("expected empty fields, got %+v", s)
	}
}
