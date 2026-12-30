package apps

import (
	"context"
	"sync"
	"time"

	"packrat/internal/tz"
)

// Prober is ProbePort for pages that read often (the Docker page, the
// reverse proxy's app list): it keeps what each address answered, asks each
// one once at a time, and never holds a page up for long. A port that stays
// silent takes ProbePort seconds; its answer is there for the next read.
type Prober struct {
	Ask func(ctx context.Context, addr string) string // nil: ProbePort (tests)

	mu    sync.Mutex
	known map[string]*answer
}

type answer struct {
	scheme string
	until  time.Time     // kept until then
	asking chan struct{} // closed when the running probe ends; nil: none runs
	asked  bool          // a probe has ended: scheme is an answer
}

const (
	probeKeep     = time.Minute      // how long an answer is kept
	probeKeepNone = 15 * time.Second // and no answer: the app may be starting
	probeFirst    = time.Second      // how long a read waits for the first answer
	probeAgain    = 300 * time.Millisecond
)

// Probe says whether addr answers "http" or "https"; "": neither, or not
// known yet.
func (p *Prober) Probe(ctx context.Context, addr string) string {
	p.mu.Lock()
	if p.known == nil {
		p.known = map[string]*answer{}
	}
	a := p.known[addr]
	if a == nil {
		a = &answer{}
		p.known[addr] = a
	}
	if a.asked && tz.Now().Before(a.until) {
		defer p.mu.Unlock()
		return a.scheme
	}
	if a.asking == nil {
		a.asking = make(chan struct{})
		go p.ask(addr, a)
	}
	done, wait := a.asking, probeFirst
	if a.asked {
		wait = probeAgain
	}
	p.mu.Unlock()

	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	case <-ctx.Done():
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return a.scheme
}

// ask probes addr on its own time: the page that asked may be gone.
func (p *Prober) ask(addr string, a *answer) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f := p.Ask
	if f == nil {
		f = ProbePort
	}
	s := f(ctx, addr)
	keep := probeKeep
	if s == "" {
		keep = probeKeepNone
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	a.scheme, a.until, a.asked = s, tz.Now().Add(keep), true
	close(a.asking)
	a.asking = nil
}
