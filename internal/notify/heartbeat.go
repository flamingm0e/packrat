package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/tz"
)

// The heartbeat (Phase 23, part 3): a call to an outside service, which
// tells when the calls stop. It's made after an alert check that finished
// well, never apart from one: when the check hangs or fails, the calls stop
// too, and that's what the service then reports.

const (
	// BeatEvery is the time between two calls.
	BeatEvery = 5 * time.Minute
	// beatFails: no call got through for this long: an alert.
	beatFails = 30 * time.Minute
	// beatGap: tries further apart than this aren't one failure. The NAS or
	// packratd was off in between.
	beatGap = 3 * BeatEvery
	beatKey = "heartbeat"
	// BeatFailed is the event, and its alert's key.
	BeatFailed = "heartbeat_failed"
)

// Beat is one call and what came of it.
type Beat struct {
	At     time.Time `json:"at"`
	OK     bool      `json:"ok"`
	Status int       `json:"status,omitempty"` // HTTP
	MS     int64     `json:"ms"`
	Error  string    `json:"error,omitempty"`
}

// Heartbeat is the heartbeat as the page shows it.
type Heartbeat struct {
	On      bool   `json:"on"`
	Address string `json:"address,omitempty"` // masked
	Server  string `json:"server,omitempty"`
	Last    *Beat  `json:"last,omitempty"`
	// Answered is the last call that got through.
	Answered *time.Time `json:"answered,omitempty"`
	// Failing: no call got through since then.
	Failing *time.Time `json:"failing,omitempty"`
	Next    *time.Time `json:"next,omitempty"`
	// Stalled: no call is made, because the alert check doesn't finish.
	Stalled bool `json:"stalled,omitempty"`
}

// beatState is kept across restarts of packratd.
type beatState struct {
	For      string    `json:"for"` // the address it's about, hashed
	Last     *Beat     `json:"last,omitempty"`
	Answered time.Time `json:"answered,omitzero"`
	Failing  time.Time `json:"failing,omitzero"`
}

func beatFor(address string) string {
	h := sha256.Sum256([]byte(address))
	return hex.EncodeToString(h[:8])
}

// beats is what is known of the calls to this address; nothing when what's
// kept is about another one. n.beatMu is held.
func (n *Notifier) beats(address string) beatState {
	k := beatFor(address)
	if n.beat == nil {
		n.beat = &beatState{}
		if n.KV != nil {
			if v, err := n.KV.Value(beatKey); err == nil && v != "" {
				_ = json.Unmarshal([]byte(v), n.beat) // unreadable: known from the next call on
			}
		}
	}
	if n.beat.For != k {
		return beatState{For: k}
	}
	return *n.beat
}

// keepBeats saves what is known. n.beatMu is held.
func (n *Notifier) keepBeats(st beatState) {
	n.beat = &st
	if n.KV == nil {
		return
	}
	b, err := json.Marshal(st)
	if err == nil {
		err = n.KV.SetValue(beatKey, string(b))
	}
	if err != nil {
		slog.Warn("heartbeat: keeping the last call", "err", err)
	}
}

// forgetBeats starts over: with another address, or off.
func (n *Notifier) forgetBeats() {
	n.beatMu.Lock()
	defer n.beatMu.Unlock()
	n.keepBeats(beatState{})
	n.beatAt = time.Time{}
}

// beatIfDue calls the service when it's time to. Run does it after each
// alert check that finished well.
func (n *Notifier) beatIfDue(ctx context.Context) {
	cfg, err := n.Config.Notify()
	if err != nil || cfg.Heartbeat == nil {
		return
	}
	n.beatMu.Lock()
	// the checks are a minute apart, give or take: half a minute early
	// rather than a minute late. Less than nothing: the clock was set back
	since := n.now().Sub(n.beatAt)
	due := n.beatAt.IsZero() || since >= BeatEvery-30*time.Second || since < 0
	n.beatMu.Unlock()
	if due {
		n.callHeartbeat(ctx, *cfg.Heartbeat)
	}
}

// callHeartbeat makes a call to the saved address and remembers it.
func (n *Notifier) callHeartbeat(ctx context.Context, h config.Heartbeat) Beat {
	b := n.call(ctx, h.Address)
	if ctx.Err() != nil {
		return b // stopped from here: it says nothing about the service
	}
	n.beatMu.Lock()
	defer n.beatMu.Unlock()
	if cfg, err := n.Config.Notify(); err != nil || cfg.Heartbeat == nil || cfg.Heartbeat.Address != h.Address {
		return b // changed meanwhile
	}
	st := n.beats(h.Address)
	was := st.Failing
	switch {
	case b.OK:
		st.Answered, st.Failing = b.At, time.Time{}
	case st.Failing.IsZero() && !st.Answered.IsZero() && b.At.Sub(st.Answered) <= beatGap:
		st.Failing = st.Answered
	case st.Failing.IsZero() || st.Last == nil || b.At.Sub(st.Last.At) > beatGap:
		st.Failing = b.At
	}
	st.Last, n.beatAt = &b, b.At
	n.keepBeats(st)
	if b.OK && !was.IsZero() {
		slog.Info("heartbeat: answered again", "server", h.Server())
	} else if !b.OK && was.IsZero() {
		slog.Warn("heartbeat: no answer", "server", h.Server(), "err", b.Error)
	}
	return b
}

// beatClient doesn't follow a redirect: the call would name the address it
// came from, a secret, to whoever is there.
var beatClient = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// call makes one call. It sends nothing but the call itself.
func (n *Notifier) call(ctx context.Context, address string) Beat {
	b := Beat{At: n.now()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		b.Error = "the address can't be used"
		return b
	}
	began := tz.Now()
	resp, err := beatClient.Do(req)
	b.MS = time.Since(began).Milliseconds()
	if err != nil {
		b.Error = callError(err)
		return b
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	b.Status = resp.StatusCode
	said := strings.ToLower(strings.TrimSpace(string(body)))
	switch {
	case resp.StatusCode/100 == 3:
		b.Error = fmt.Sprintf("it answered %d, a redirect: use the address that leads to", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		b.Error = "it answered 404: the service doesn't know this address"
	case resp.StatusCode/100 != 2:
		b.Error = strings.TrimSpace(fmt.Sprintf("it answered %d %s", resp.StatusCode, http.StatusText(resp.StatusCode)))
	// Healthchecks answers these with 200 (healthchecks.io/docs/http_api)
	case strings.HasPrefix(said, "ok (not found)"):
		b.Error = "the service doesn't know this address"
	case strings.HasPrefix(said, "ok (rate limited)"):
		b.Error = "the service ignored this call: too many in one minute"
	default:
		b.OK = true
	}
	return b
}

// callError is why a call failed, without the address, which Go's errors
// have in them.
func callError(err error) string {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "the connection timed out"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}

// heartbeatView is the heartbeat for the page.
func (n *Notifier) heartbeatView(cfg config.Notify) Heartbeat {
	if cfg.Heartbeat == nil {
		return Heartbeat{}
	}
	h := Heartbeat{On: true, Address: cfg.Heartbeat.Masked(), Server: cfg.Heartbeat.Server()}
	n.beatMu.Lock()
	defer n.beatMu.Unlock()
	st := n.beats(cfg.Heartbeat.Address)
	h.Last = st.Last
	if !st.Answered.IsZero() {
		h.Answered = &st.Answered
	}
	if !st.Failing.IsZero() {
		h.Failing = &st.Failing
	}
	if !n.beatAt.IsZero() {
		t := n.beatAt.Add(BeatEvery)
		h.Next = &t
	}
	from := n.running
	if n.beatAt.After(from) {
		from = n.beatAt
	}
	h.Stalled = !n.running.IsZero() && n.now().Sub(from) > beatGap
	return h
}

// beatCondition: no call got through for half an hour. An alert that's open
// stays until one does.
func (n *Notifier) beatCondition(open bool) (Condition, bool) {
	cfg, err := n.Config.Notify()
	if err != nil || cfg.Heartbeat == nil {
		return Condition{}, false
	}
	n.beatMu.Lock()
	defer n.beatMu.Unlock()
	st := n.beats(cfg.Heartbeat.Address)
	if st.Failing.IsZero() || st.Last == nil || !open && n.now().Sub(st.Failing) < beatFails {
		return Condition{}, false
	}
	return Condition{Event: BeatFailed, Title: "The heartbeat gets no answer",
		Detail: fmt.Sprintf("No call to %s has got through since %s: %s. The service may report this NAS as down, although it's running.",
			cfg.Heartbeat.Server(), st.Failing.In(tz.Local()).Format("2 Jan 15:04"), st.Last.Error),
		Link: "/notifications?show=heartbeat"}, true
}

// hidden: an address as the page shows it, or none: the saved one is meant.
func hidden(address string) bool { return address == "" || strings.Contains(address, "••••") }

// SetHeartbeat turns the heartbeat on, or changes its address.
func (n *Notifier) SetHeartbeat(address string) error {
	address = strings.TrimSpace(address)
	n.cfgMu.Lock()
	defer n.cfgMu.Unlock()
	cfg, err := n.Config.Notify()
	if err != nil {
		return err
	}
	if hidden(address) {
		if cfg.Heartbeat == nil {
			return inputErr(errors.New("give the address to call"))
		}
		return nil // as it is
	}
	h := config.Heartbeat{Address: address}
	if err := h.Valid(); err != nil {
		return inputErr(err)
	}
	if cfg.Heartbeat != nil && cfg.Heartbeat.Address == address {
		return nil
	}
	cfg.Heartbeat = &h
	if err := n.Config.SaveNotify(cfg); err != nil {
		return err
	}
	n.forgetBeats()
	return nil
}

// HeartbeatOff ends the calls and forgets the address.
func (n *Notifier) HeartbeatOff() error {
	n.cfgMu.Lock()
	defer n.cfgMu.Unlock()
	cfg, err := n.Config.Notify()
	if err != nil || cfg.Heartbeat == nil {
		return err
	}
	cfg.Heartbeat = nil
	if err := n.Config.SaveNotify(cfg); err != nil {
		return err
	}
	n.forgetBeats()
	return nil
}

// TestHeartbeat makes a call now: to the saved address (none given), which
// counts as one of its calls, or to one that isn't saved.
func (n *Notifier) TestHeartbeat(ctx context.Context, address string) (Beat, error) {
	cfg, err := n.Config.Notify()
	if err != nil {
		return Beat{}, err
	}
	address = strings.TrimSpace(address)
	if hidden(address) || cfg.Heartbeat != nil && cfg.Heartbeat.Address == address {
		if cfg.Heartbeat == nil {
			return Beat{}, inputErr(errors.New("the heartbeat is off: give an address to try"))
		}
		return n.callHeartbeat(ctx, *cfg.Heartbeat), nil
	}
	if err := (config.Heartbeat{Address: address}).Valid(); err != nil {
		return Beat{}, inputErr(err)
	}
	return n.call(ctx, address), nil
}
