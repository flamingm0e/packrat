// Package netstat samples network throughput in the background for the
// Overview's Network tile. It reads /proc/net/dev and /proc/net/route only.
package netstat

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/tz"
)

// Sample is the average throughput over one interval.
type Sample struct {
	Time   time.Time `json:"time"`
	RxBits int64     `json:"rx_bps"` // bits per second received
	TxBits int64     `json:"tx_bps"` // bits per second sent
}

// Throughput is the response of GET /api/v1/network/throughput.
type Throughput struct {
	Interface       string   `json:"interface"`
	LinkSpeedMbps   int      `json:"link_speed_mbps,omitempty"` // 0 when unknown
	IntervalSeconds int      `json:"interval_seconds"`
	Samples         []Sample `json:"samples"`
}

// Sources lets tests point the sampler at fixture files.
type Sources struct {
	NetDev   string // /proc/net/dev
	Route    string // /proc/net/route
	SysClass string // /sys/class/net
}

var DefaultSources = Sources{NetDev: "/proc/net/dev", Route: "/proc/net/route", SysClass: "/sys/class/net"}

// Sampler keeps a rolling window of samples for the default-route interface.
type Sampler struct {
	Src      Sources
	Interval time.Duration // default 10s
	Window   time.Duration // default 30m

	mu      sync.Mutex
	iface   string
	samples []Sample
	last    counters
	lastAt  time.Time
}

type counters struct{ rx, tx int64 }

// Run samples until ctx is canceled.
func (s *Sampler) Run(ctx context.Context) {
	t := time.NewTicker(s.interval())
	defer t.Stop()
	s.Tick(tz.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.Tick(now)
		}
	}
}

func (s *Sampler) interval() time.Duration {
	if s.Interval == 0 {
		return 10 * time.Second
	}
	return s.Interval
}

func (s *Sampler) window() time.Duration {
	if s.Window == 0 {
		return 30 * time.Minute
	}
	return s.Window
}

// Tick takes one reading and records the rate since the previous one.
func (s *Sampler) Tick(now time.Time) {
	iface := DefaultInterface(s.Src.Route)
	stats, err := os.ReadFile(s.Src.NetDev)
	if err != nil || iface == "" {
		return
	}
	c, ok := ParseNetDev(stats)[iface]
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if iface != s.iface { // interface changed: start over
		s.iface, s.samples, s.lastAt = iface, nil, time.Time{}
	}
	if !s.lastAt.IsZero() && c.rx >= s.last.rx && c.tx >= s.last.tx {
		secs := now.Sub(s.lastAt).Seconds()
		if secs > 0 {
			s.samples = append(s.samples, Sample{Time: now.UTC(),
				RxBits: int64(float64(c.rx-s.last.rx) * 8 / secs),
				TxBits: int64(float64(c.tx-s.last.tx) * 8 / secs)})
		}
	}
	s.last, s.lastAt = c, now
	cut := now.Add(-s.window())
	for len(s.samples) > 0 && s.samples[0].Time.Before(cut) {
		s.samples = s.samples[1:]
	}
}

// Snapshot returns the current window.
func (s *Sampler) Snapshot() Throughput {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := Throughput{Interface: s.iface, IntervalSeconds: int(s.interval().Seconds()), Samples: append([]Sample{}, s.samples...)}
	if s.iface != "" {
		if b, err := os.ReadFile(s.Src.SysClass + "/" + s.iface + "/speed"); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 0 {
				t.LinkSpeedMbps = n
			}
		}
	}
	return t
}

// ParseNetDev parses /proc/net/dev into byte counters per interface.
func ParseNetDev(data []byte) map[string]counters {
	out := map[string]counters{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		rx, _ := strconv.ParseInt(f[0], 10, 64)
		tx, _ := strconv.ParseInt(f[8], 10, 64)
		out[strings.TrimSpace(name)] = counters{rx, tx}
	}
	return out
}

// DefaultInterface returns the interface of the default IPv4 route.
func DefaultInterface(routePath string) string {
	data, err := os.ReadFile(routePath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n")[1:] {
		f := strings.Fields(line)
		if len(f) > 2 && f[1] == "00000000" {
			return f[0]
		}
	}
	return ""
}
