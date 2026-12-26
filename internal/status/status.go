// Package status collects the system summary served at /api/v1/status.
package status

import (
	"os"
	"runtime"
	"strconv"
	"strings"

	"packrat/internal/platform"
	"packrat/internal/version"
)

// Status is the response of GET /api/v1/status. See api/openapi.yaml.
type Status struct {
	Hostname       string        `json:"hostname"`
	Version        string        `json:"version"`
	Commit         string        `json:"commit"`
	Platform       platform.Info `json:"platform"`
	Kernel         string        `json:"kernel"`
	UptimeSeconds  int64         `json:"uptime_seconds"`
	CPUs           int           `json:"cpus"`
	Load           [3]float64    `json:"load"`                      // 1, 5, 15 min
	MemTotal       int64         `json:"mem_total_bytes"`           // from /proc/meminfo
	MemAvailable   int64         `json:"mem_available_bytes"`       //
	ZFSARC         int64         `json:"zfs_arc_bytes"`             // 0 without ZFS
	Mode           string        `json:"mode,omitempty"`            // read-only, managing
	TLSFingerprint string        `json:"tls_fingerprint,omitempty"` // SHA-256 of the HTTPS certificate
	URL            string        `json:"url,omitempty"`             // where the web UI is served
}

// Sources lets tests point the collector at fixture files.
type Sources struct {
	OSRelease string // /etc/os-release
	Kernel    string // /proc/sys/kernel/osrelease
	Uptime    string // /proc/uptime
	LoadAvg   string // /proc/loadavg
	MemInfo   string // /proc/meminfo
	ARCStats  string // /proc/spl/kstat/zfs/arcstats
}

// DefaultSources reads from the live system.
var DefaultSources = Sources{
	OSRelease: platform.DefaultOSRelease,
	Kernel:    "/proc/sys/kernel/osrelease",
	Uptime:    "/proc/uptime",
	LoadAvg:   "/proc/loadavg",
	MemInfo:   "/proc/meminfo",
	ARCStats:  "/proc/spl/kstat/zfs/arcstats",
}

// Collect gathers the status. Missing sources leave fields empty rather
// than failing, so a partial answer is still useful.
func Collect(src Sources) Status {
	s := Status{Version: version.Version, Commit: version.Commit}
	s.Hostname, _ = os.Hostname()
	s.Platform, _ = platform.Detect(src.OSRelease)
	if b, err := os.ReadFile(src.Kernel); err == nil {
		s.Kernel = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(src.Uptime); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			if secs, err := strconv.ParseFloat(f[0], 64); err == nil {
				s.UptimeSeconds = int64(secs)
			}
		}
	}
	s.CPUs = runtime.NumCPU()
	if b, err := os.ReadFile(src.LoadAvg); err == nil {
		f := strings.Fields(string(b))
		for i := 0; i < 3 && i < len(f); i++ {
			s.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	if b, err := os.ReadFile(src.MemInfo); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			switch f[0] {
			case "MemTotal:":
				s.MemTotal = kb * 1024
			case "MemAvailable:":
				s.MemAvailable = kb * 1024
			}
		}
	}
	if b, err := os.ReadFile(src.ARCStats); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if f := strings.Fields(line); len(f) == 3 && f[0] == "size" {
				s.ZFSARC, _ = strconv.ParseInt(f[2], 10, 64)
			}
		}
	}
	return s
}
