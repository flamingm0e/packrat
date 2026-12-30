package apps

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// An answer is kept, and a silent port doesn't hold a page up: its answer
// is there for a later read, from the one probe.
func TestProber(t *testing.T) {
	ctx := context.Background()
	var asked atomic.Int32
	release := make(chan struct{})
	p := &Prober{Ask: func(_ context.Context, addr string) string {
		asked.Add(1)
		if addr == "slow" {
			<-release
		}
		return "https"
	}}
	for range 3 {
		if got := p.Probe(ctx, "fast"); got != "https" {
			t.Fatalf("fast: %q", got)
		}
	}
	if asked.Load() != 1 {
		t.Errorf("asked %d times", asked.Load())
	}
	start := time.Now()
	if got := p.Probe(ctx, "slow"); got != "" {
		t.Errorf("slow, not known yet: %q", got)
	}
	if d := time.Since(start); d > 4*probeFirst {
		t.Errorf("waited %s", d)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	p.Probe(gone, "slow")
	close(release)
	if got := p.Probe(ctx, "slow"); got != "https" {
		t.Errorf("slow, answered: %q", got)
	}
	if asked.Load() != 2 {
		t.Errorf("asked %d times, not once per address", asked.Load())
	}
}
