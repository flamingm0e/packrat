package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
)

const secret = "3f1c2d4e-0000-4000-8000-00000000b41c"

type memKV map[string]string

func (k memKV) Value(n string) (string, error) { return k[n], nil }
func (k memKV) SetValue(n, v string) error     { k[n] = v; return nil }

// service stands in for Healthchecks: it counts the calls.
type service struct {
	*httptest.Server
	calls  atomic.Int32
	answer atomic.Pointer[func(w http.ResponseWriter, r *http.Request)]
}

func (s *service) will(f func(w http.ResponseWriter, r *http.Request)) { s.answer.Store(&f) }

func newService(t *testing.T) *service {
	s := &service{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls.Add(1)
		if b, _ := io.ReadAll(r.Body); r.Method != http.MethodGet || r.URL.Path != "/"+secret || len(b) > 0 || r.Header.Get("Referer") != "" {
			t.Errorf("called with %s %s, %q, %v", r.Method, r.URL, b, r.Header)
		}
		if f := s.answer.Load(); f != nil {
			(*f)(w, r)
			return
		}
		io.WriteString(w, "OK") //nolint:errcheck
	}))
	t.Cleanup(s.Close)
	return s
}

// minute is one round of Run.
func (g *rig) minute(t *testing.T) {
	t.Helper()
	if err := g.n.Check(context.Background()); err == nil {
		g.n.beatIfDue(context.Background())
	}
	g.now = g.now.Add(time.Minute)
}

func (g *rig) heartbeat(t *testing.T) Heartbeat {
	t.Helper()
	ov, err := g.n.Overview()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(ov)
	if strings.Contains(string(b), secret) {
		t.Errorf("the address is in the answer: %s", b)
	}
	return ov.Heartbeat
}

func TestHeartbeatEveryFiveMinutes(t *testing.T) {
	g, s := setup(t), newService(t)
	kv := memKV{}
	g.n.KV = kv
	for range 6 {
		g.minute(t)
	}
	if h := g.heartbeat(t); h.On || s.calls.Load() != 0 {
		t.Fatalf("off: %+v, %d calls", h, s.calls.Load())
	}
	if err := g.n.SetHeartbeat(" " + s.URL + "/" + secret + "\n"); err != nil {
		t.Fatal(err)
	}
	if h := g.heartbeat(t); !h.On || h.Last != nil || h.Address != s.URL+"/••••b41c" {
		t.Errorf("just turned on: %+v", h)
	}
	for i := range 31 { // checks don't come at the very second
		g.now = g.now.Add(time.Duration(i%3-1) * 4 * time.Second)
		g.minute(t)
	}
	if n := s.calls.Load(); n != 7 {
		t.Errorf("%d calls in half an hour", n)
	}
	h := g.heartbeat(t)
	if h.Last == nil || !h.Last.OK || h.Last.Status != 200 || h.Answered == nil || h.Failing != nil || h.Next == nil || h.Next.Sub(h.Last.At) != BeatEvery {
		t.Errorf("%+v", h)
	}
	if strings.Contains(kv[beatKey], secret) {
		t.Errorf("the address is kept outside notifications.toml: %s", kv[beatKey])
	}

	// the clock is set back: the calls go on
	g.now = g.now.Add(-48 * time.Hour)
	g.minute(t)
	if n := s.calls.Load(); n != 8 {
		t.Errorf("after the clock was set back: %d calls", n)
	}

	// packratd starts again: it knows the last call, and makes one at once
	g.n = &Notifier{DB: g.n.DB, Config: g.n.Config, Inventory: g.n.Inventory, Now: g.n.Now, Send: g.n.Send, KV: kv}
	if h := g.heartbeat(t); h.Last == nil || !h.Last.OK {
		t.Errorf("after a restart: %+v", h)
	}
	g.minute(t)
	if n := s.calls.Load(); n != 9 {
		t.Errorf("after a restart: %d calls", n)
	}

	if err := g.n.HeartbeatOff(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(g.n.Config.Dir, "notifications.toml"))
	if err != nil || strings.Contains(string(b), secret) {
		t.Errorf("off, and the address is still there: %s %v", b, err)
	}
	for range 6 {
		g.minute(t)
	}
	if h := g.heartbeat(t); h.On || h.Last != nil || s.calls.Load() != 9 {
		t.Errorf("off: %+v, %d calls", h, s.calls.Load())
	}
}

// What it proves: no call while the alert check fails or hangs.
func TestHeartbeatNeedsTheCheck(t *testing.T) {
	g, s := setup(t), newService(t)
	if err := g.n.SetHeartbeat(s.URL + "/" + secret); err != nil {
		t.Fatal(err)
	}
	good := g.n.Inventory
	g.n.Inventory = func(context.Context) (*inventory.Inventory, error) { return nil, errors.New("no") }
	for range 12 {
		g.minute(t)
	}
	if n := s.calls.Load(); n != 0 {
		t.Errorf("%d calls while the check fails", n)
	}
	g.n.Inventory = good
	g.minute(t)
	if n := s.calls.Load(); n != 1 {
		t.Errorf("%d calls once it works", n)
	}

	// Run itself, with a check that hangs
	hang, ctx := make(chan struct{}), context.Background()
	entered := make(chan struct{}, 1)
	g.n.Inventory = func(context.Context) (*inventory.Inventory, error) {
		entered <- struct{}{}
		<-hang
		return g.inv, nil
	}
	g.now = g.now.Add(time.Hour)
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { g.n.Run(ctx); close(done) }()
	<-entered
	time.Sleep(50 * time.Millisecond)
	if n := s.calls.Load(); n != 1 {
		t.Errorf("%d calls while the check hangs", n)
	}
	close(hang)
	for i := 0; s.calls.Load() != 2 && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if n := s.calls.Load(); n != 2 {
		t.Errorf("%d calls once it finished", n)
	}
	stop()
	<-done
	if h := g.heartbeat(t); h.Stalled {
		t.Errorf("%+v", h)
	}
	g.now = g.now.Add(16 * time.Minute)
	if h := g.heartbeat(t); !h.Stalled {
		t.Errorf("no check for 16 minutes: %+v", h)
	}
}

func TestHeartbeatAnswers(t *testing.T) {
	g, s := setup(t), newService(t)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { t.Errorf("followed a redirect: %v", r.Header) }))
	defer other.Close()
	say := func(code int, body string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", other.URL)
			w.WriteHeader(code)
			io.WriteString(w, body) //nolint:errcheck
		}
	}
	for _, c := range []struct {
		code       int
		body, want string // "": it got through
	}{
		{200, "OK", ""}, {200, `{"ok":true}`, ""}, {204, "", ""},
		{200, "OK (not found)", "doesn't know this address"},
		{200, "OK (rate limited)", "too many"},
		{404, `{"ok":false}`, "doesn't know this address"},
		{301, "", "redirect"},
		{502, "", "502 Bad Gateway"},
	} {
		s.will(say(c.code, c.body))
		b, err := g.n.TestHeartbeat(context.Background(), s.URL+"/"+secret)
		if err != nil || b.OK != (c.want == "") || !strings.Contains(b.Error, c.want) || b.Status != c.code || strings.Contains(b.Error, secret) {
			t.Errorf("%d %q: %+v %v", c.code, c.body, b, err)
		}
	}
	if h := g.heartbeat(t); h.On {
		t.Error("a try saved the address")
	}
	// nobody there: the error doesn't have the address either
	s.Close()
	if b, err := g.n.TestHeartbeat(context.Background(), s.URL+"/"+secret); err != nil || b.OK || b.Error == "" || strings.Contains(b.Error, secret) {
		t.Errorf("%+v %v", b, err)
	}
	was := beatClient.Timeout
	beatClient.Timeout = 50 * time.Millisecond
	defer func() { beatClient.Timeout = was }()
	slow := newService(t)
	slow.will(func(http.ResponseWriter, *http.Request) { time.Sleep(200 * time.Millisecond) })
	if b, _ := g.n.TestHeartbeat(context.Background(), slow.URL+"/"+secret); b.Error != "the connection timed out" {
		t.Errorf("%+v", b)
	}

	for _, a := range []string{"hc-ping.com/x", "ftp://example.com/x", "https:///x", "https://example.com", "https://example.com/", "https://exa mple.com/" + secret, ""} {
		if err := g.n.SetHeartbeat(a); !errors.Is(err, ErrInput) || strings.Contains(err.Error(), secret) {
			t.Errorf("%q: %v", a, err)
		}
	}
	if _, err := g.n.TestHeartbeat(context.Background(), ""); !errors.Is(err, ErrInput) {
		t.Error(err)
	}
}

func TestHeartbeatAlert(t *testing.T) {
	g, s := setup(t), newService(t)
	g.n.KV = memKV{}
	if err := g.n.SetQuiet(config.QuietHours{}); err != nil { // it runs through a night
		t.Fatal(err)
	}
	if err := g.n.SetHeartbeat(s.URL + "/" + secret); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		g.minute(t)
	}
	answered := g.heartbeat(t).Last.At
	s.will(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	for g.now.Sub(answered) < 30*time.Minute {
		g.minute(t)
	}
	if len(g.sent) != 0 {
		t.Fatalf("sent early: %v", g.sent)
	}
	g.minute(t)
	const title = "The heartbeat gets no answer"
	if !slices.Equal(g.sent, []string{"ntfy|warning|" + title}) {
		t.Fatalf("after 30 minutes: %v", g.sent)
	}
	if h := g.heartbeat(t); h.Failing == nil || !h.Failing.Equal(answered) || h.Last.OK {
		t.Errorf("%+v", h)
	}
	open, _ := g.n.Open()
	if len(open) != 1 || strings.Contains(open[0].Detail, secret) || !strings.Contains(open[0].Detail, "503") || !strings.HasSuffix(open[0].Link, "/notifications?show=heartbeat") {
		t.Errorf("%+v", open)
	}

	// the NAS was off for a night, and it still fails: the same alert
	g.now = g.now.Add(8 * time.Hour)
	for range 10 {
		g.minute(t)
	}
	if len(g.sent) != 1 {
		t.Errorf("sent again: %v", g.sent)
	}
	s.will(func(http.ResponseWriter, *http.Request) {})
	for range 6 {
		g.minute(t)
	}
	if len(g.sent) != 2 || g.sent[1] != "ntfy|info|Resolved: "+title {
		t.Errorf("answered again: %v", g.sent)
	}

	// off for a night, and the first call after it fails: that's no half hour
	g.now = g.now.Add(8 * time.Hour)
	s.will(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	for range 25 {
		g.minute(t)
	}
	if len(g.sent) != 2 {
		t.Errorf("it was off, not failing: %v", g.sent)
	}
	for range 10 {
		g.minute(t)
	}
	if len(g.sent) != 3 {
		t.Errorf("half an hour later: %v", g.sent)
	}
	// turned off: nothing left to warn about
	if err := g.n.HeartbeatOff(); err != nil {
		t.Fatal(err)
	}
	g.minute(t)
	if open, _ := g.n.Open(); len(open) != 0 {
		t.Errorf("off, still open: %+v", open)
	}
}

func TestHeartbeatAddress(t *testing.T) {
	g := setup(t)
	for a, want := range map[string]string{
		"https://hc-ping.com/" + secret:                                       "https://hc-ping.com/••••b41c",
		"https://hc-ping.com/pingkey1234567890/nas":                           "https://hc-ping.com/••••",
		"https://kuma.example.com/api/push/abcdefgh12?status=up&msg=OK&ping=": "https://kuma.example.com/••••gh12",
		"http://alex:pass@10.0.0.5:3001/push/abc":                             "http://10.0.0.5:3001/••••",
		"https://example.com/?token=abcdefghijkl":                             "https://example.com/••••",
	} {
		if err := g.n.SetHeartbeat(a); err != nil {
			t.Errorf("%s: %v", a, err)
		}
		// as it's shown, or empty: it stays, also when a channel is saved
		for _, same := range []string{want, ""} {
			if err := g.n.SetHeartbeat(same); err != nil {
				t.Error(err)
			}
		}
		if err := g.n.SetQuiet(config.QuietHours{}); err != nil {
			t.Error(err)
		}
		if cfg, _ := g.n.Config.Notify(); cfg.Heartbeat == nil || cfg.Heartbeat.Address != a || g.heartbeat(t).Address != want {
			t.Errorf("%s: shown as %s, want %s", a, g.heartbeat(t).Address, want)
		}
	}
}
