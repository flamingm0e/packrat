package notify

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/syslogs"

	_ "modernc.org/sqlite"
)

func TestSendNtfyGotifyTelegram(t *testing.T) {
	var got []*http.Request
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, bodies = append(got, r), append(bodies, string(b))
		if strings.Contains(r.URL.Path, "/botBAD") {
			http.Error(w, `{"ok":false,"description":"Unauthorized"}`, 401)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	m := Message{Level: "critical", Title: "Pool tank is degraded", Body: "ZFS · DEGRADED", Link: "https://nas:8484/storage", Host: "vault"}

	if err := Send(ctx, config.Channel{Kind: "ntfy", URL: srv.URL + "/my-nas", Token: "tk_abc"}, m); err != nil {
		t.Fatal(err)
	}
	r := got[0]
	if r.URL.Path != "/my-nas" || r.Header.Get("Priority") != "5" || r.Header.Get("Title") != "[vault] Pool tank is degraded" ||
		r.Header.Get("Authorization") != "Bearer tk_abc" || r.Header.Get("Click") != m.Link || bodies[0] != "ZFS · DEGRADED" {
		t.Errorf("ntfy request = %v %v %q", r.URL, r.Header, bodies[0])
	}

	if err := Send(ctx, config.Channel{Kind: "gotify", URL: srv.URL, Token: "AppTok"}, Message{Level: "warning", Title: "x", Body: "y"}); err != nil {
		t.Fatal(err)
	}
	var gb map[string]any
	json.Unmarshal([]byte(bodies[1]), &gb)
	if got[1].URL.Path != "/message" || got[1].Header.Get("X-Gotify-Key") != "AppTok" || gb["priority"] != float64(5) {
		t.Errorf("gotify = %v %v", got[1].URL, gb)
	}

	if err := Send(ctx, config.Channel{Kind: "telegram", BotToken: "123:GOOD", ChatID: "-100", APIURL: srv.URL}, Message{Level: "info", Title: "x", Body: "y"}); err != nil {
		t.Fatal(err)
	}
	var tb map[string]any
	json.Unmarshal([]byte(bodies[2]), &tb)
	if got[2].URL.Path != "/bot123:GOOD/sendMessage" || tb["chat_id"] != "-100" || tb["disable_notification"] != true {
		t.Errorf("telegram = %v %v", got[2].URL, tb)
	}
	err := Send(ctx, config.Channel{Kind: "telegram", BotToken: "BAD:secret-token", ChatID: "1", APIURL: srv.URL}, m)
	if err == nil || strings.Contains(err.Error(), "secret-token") {
		t.Errorf("telegram error must not show the token: %v", err)
	}
}

// fakeSMTP accepts one message without TLS or auth.
func fakeSMTP(t *testing.T) (string, func() string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var data strings.Builder
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		rd := bufio.NewReader(c)
		say := func(s string) { c.Write([]byte(s + "\r\n")) }
		say("220 fake ESMTP")
		inData := false
		for {
			l, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if l == ".\r\n" {
					inData = false
					say("250 queued")
					continue
				}
				mu.Lock()
				data.WriteString(l)
				mu.Unlock()
				continue
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(l)); {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				say("250 fake")
			case cmd == "DATA":
				inData = true
				say("354 go ahead")
			case cmd == "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return ln.Addr().String(), func() string { mu.Lock(); defer mu.Unlock(); return data.String() }
}

func TestSendEmail(t *testing.T) {
	addr, data := fakeSMTP(t)
	host, port, _ := net.SplitHostPort(addr)
	var p int
	for _, c := range port {
		p = p*10 + int(c-'0')
	}
	c := config.Channel{Kind: "email", SMTPHost: host, SMTPPort: p, Security: "none", From: "Packrat <nas@example.net>", To: []string{"me@example.net"}}
	if err := Send(context.Background(), c, Message{Level: "critical", Title: "Disk sdf is failing", Body: "8 pending sectors", Host: "vault"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	d := data()
	for _, want := range []string{"Subject: [vault] Disk sdf is failing", "X-Priority: 1", "Critical: 8 pending sectors", "To: me@example.net"} {
		if !strings.Contains(d, want) {
			t.Errorf("message lacks %q:\n%s", want, d)
		}
	}
	// STARTTLS is required when asked for: a server without it is refused.
	addr2, _ := fakeSMTP(t)
	_, port2, _ := net.SplitHostPort(addr2)
	p = 0
	for _, c := range port2 {
		p = p*10 + int(c-'0')
	}
	c.SMTPPort, c.Security = p, "starttls"
	if err := Send(context.Background(), c, Message{Title: "x"}); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("starttls without server support: %v", err)
	}
}

type rig struct {
	n    *Notifier
	inv  *inventory.Inventory
	sent []string
	fail bool
	now  time.Time
}

func setup(t *testing.T) *rig {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	cfg := &config.Store{Dir: t.TempDir()}
	g := &rig{now: time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)}
	temp := 41
	g.inv = &inventory.Inventory{
		Pools: []inventory.Pool{{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true, Health: "healthy", State: "ONLINE", SizeBytes: 100, UsedBytes: 50}},
		Disks: []disks.Disk{{Name: "sdf", Model: "WDC", SMART: &disks.SMART{Available: true, Health: "ok", TemperatureC: &temp}}},
	}
	g.n = &Notifier{DB: db, Config: cfg, Host: "vault", BaseURL: "https://vault:8484",
		Inventory: func(context.Context) (*inventory.Inventory, error) { return g.inv, nil },
		Now:       func() time.Time { return g.now },
		Send: func(_ context.Context, c config.Channel, m Message) error {
			if g.fail {
				return io.ErrUnexpectedEOF
			}
			g.sent = append(g.sent, c.Kind+"|"+m.Level+"|"+m.Title)
			return nil
		}}
	for _, c := range []config.Channel{
		{Kind: "ntfy", Enabled: true, URL: "https://ntfy.sh/vault"},
		{Kind: "telegram", Enabled: false, BotToken: "1:x", ChatID: "5"},
	} {
		if err := g.n.SaveChannel(c); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

func (g *rig) check(t *testing.T) {
	t.Helper()
	if err := g.n.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAlertOpensOnceAndResolves(t *testing.T) {
	g := setup(t)
	g.check(t)
	if len(g.sent) != 0 {
		t.Fatalf("healthy system sent %v", g.sent)
	}
	g.inv.Pools[0].Health, g.inv.Pools[0].State = "degraded", "DEGRADED"
	g.check(t)
	g.check(t)
	if len(g.sent) != 1 || g.sent[0] != "ntfy|critical|Pool tank is degraded" {
		t.Fatalf("sent = %v (telegram is off, and an open alert is sent once)", g.sent)
	}
	g.inv.Pools[0].Health = "healthy"
	g.check(t)
	if len(g.sent) != 2 || g.sent[1] != "ntfy|info|Resolved: Pool tank is degraded" {
		t.Fatalf("sent = %v", g.sent)
	}
	h, _ := g.n.History(10)
	if len(h) != 1 || h[0].State != "resolved" || len(h[0].Deliveries) != 2 || h[0].Link != "https://vault:8484/storage" {
		t.Errorf("history = %+v", h)
	}
}

func TestQuietHoursHoldAndCriticalSends(t *testing.T) {
	g := setup(t)
	g.now = time.Date(2026, 12, 4, 23, 30, 0, 0, time.Local) // quiet hours 23:00–07:00 by default
	hot := 52
	g.inv.Disks[0].SMART.TemperatureC = &hot
	g.inv.Disks[0].SMART.Health = "failing"
	g.check(t)
	if len(g.sent) != 1 || !strings.HasPrefix(g.sent[0], "ntfy|critical|Disk sdf is failing") {
		t.Fatalf("only the critical alert goes out at night: %v", g.sent)
	}
	g.now = time.Date(2026, 12, 5, 7, 1, 0, 0, time.Local)
	g.check(t)
	if len(g.sent) != 2 || g.sent[1] != "ntfy|warning|Disk sdf is at 52 °C" {
		t.Fatalf("held warning sent in the morning: %v", g.sent)
	}
	// Hysteresis: 48 °C keeps the alert open; 46 °C ends it.
	t48 := 48
	g.inv.Disks[0].SMART.TemperatureC = &t48
	g.check(t)
	if len(g.sent) != 2 {
		t.Errorf("48 °C should not resolve: %v", g.sent)
	}
}

func TestPauseMutesAllButCritical(t *testing.T) {
	g := setup(t)
	if err := g.n.Pause(60); err != nil {
		t.Fatal(err)
	}
	g.inv.Pools[0].UsedBytes = 95
	g.check(t)
	if len(g.sent) != 0 {
		t.Fatalf("paused: %v", g.sent)
	}
	h, _ := g.n.History(1)
	if h[0].Deliveries[0].Status != "muted" {
		t.Errorf("delivery = %+v", h[0].Deliveries)
	}
	g.inv.Pools[0].Health = "failed"
	g.check(t)
	if len(g.sent) != 1 || !strings.Contains(g.sent[0], "critical") {
		t.Errorf("critical goes through a pause: %v", g.sent)
	}
}

func TestSleepingDiskKeepsItsAlert(t *testing.T) {
	g := setup(t)
	g.inv.Disks[0].SMART.Health = "watch"
	g.check(t)
	g.inv.Disks[0].SMART = &disks.SMART{Standby: true, Health: "unknown"}
	g.check(t)
	if len(g.sent) != 1 {
		t.Errorf("a disk going to sleep must not resolve its alert: %v", g.sent)
	}
}

func TestRoutingAndFailedDelivery(t *testing.T) {
	g := setup(t)
	if err := g.n.SetRule(config.Rule{Event: "pool_full", Level: "info", Channels: []string{}}); err != nil {
		t.Fatal(err)
	}
	g.inv.Pools[0].UsedBytes = 95
	g.check(t)
	if len(g.sent) != 0 {
		t.Errorf("routed to no channel: %v", g.sent)
	}
	g.fail = true
	g.n.JobFinished(&jobs.Job{ID: 6, Title: "Sync + scrub 8% · media", State: jobs.Skipped, Outcome: "error", Result: "Skipped by the guard: 60 files removed (limit 50)"})
	h, _ := g.n.History(1)
	if h[0].Event != "maintenance_problem" || h[0].Title != "Sync + scrub 8% · media was skipped" || h[0].Deliveries[0].Status != "failed" {
		t.Errorf("job alert = %+v", h[0])
	}
	st, _ := g.n.Stats()
	if st.FailedWeek != 1 || st.Open != 1 {
		t.Errorf("stats = %+v", st)
	}
	if err := g.n.SetRule(config.Rule{Event: "nope"}); err == nil {
		t.Error("unknown events are refused")
	}
}

func TestSecretsStayHidden(t *testing.T) {
	g := setup(t)
	if err := g.n.SaveChannel(config.Channel{Kind: "gotify", Enabled: true, URL: "https://gotify.home.arpa", Token: "SuperSecret123"}); err != nil {
		t.Fatal(err)
	}
	ov, _ := g.n.Overview()
	b, _ := json.Marshal(ov)
	if strings.Contains(string(b), "SuperSecret123") {
		t.Fatal("a token reached the API")
	}
	// Saving the masked value back keeps the real one.
	for _, c := range ov.Channels {
		if c.Kind == "gotify" {
			c.URL = "https://gotify2.home.arpa"
			if err := g.n.SaveChannel(c); err != nil {
				t.Fatal(err)
			}
		}
	}
	cfg, _ := g.n.Config.Notify()
	if ch, _ := cfg.Channel("gotify"); ch.Token != "SuperSecret123" || ch.URL != "https://gotify2.home.arpa" {
		t.Errorf("gotify = %+v", ch)
	}
}

// Issue #7: a managed pool with alerts turned off sends nothing.
func TestPoolWithAlertsOff(t *testing.T) {
	g := setup(t)
	g.n.Config.SavePool(config.ManagedPool{ID: "zfs-tank", Name: "tank", Engine: "zfs", How: "adopted", Alerts: false, Maintenance: "packrat"})
	g.inv.Pools[0].Health = "degraded"
	g.check(t)
	g.n.JobFinished(&jobs.Job{ID: 1, Pool: "zfs-tank", Title: "Scrub · tank", State: jobs.Failed, Result: "x"})
	if len(g.sent) != 0 {
		t.Errorf("alerts off: %v", g.sent)
	}
}

// Issue #30: the same physical disk under a new kernel name keeps its alert.
func TestDiskAlertSurvivesRename(t *testing.T) {
	g := setup(t)
	g.inv.Disks[0].WWN = "0x5000aaaa0000000f"
	g.inv.Disks[0].SMART.Health = "watch"
	g.check(t)
	g.inv.Disks[0].Name = "sdg"
	g.check(t)
	if len(g.sent) != 1 {
		t.Errorf("a rename must not resolve or reopen: %v", g.sent)
	}
}

// Issue #19: an adopted array that Packrat hasn't synced yet still gets an
// overdue alert from its content file's date.
func TestSyncOverdueBeforePackratsFirstSync(t *testing.T) {
	g := setup(t)
	g.n.Config.SavePool(config.ManagedPool{ID: "snapraid-media", Name: "media", Engine: "snapraid", How: "adopted", Alerts: true, Maintenance: "packrat"})
	old := g.now.Add(-72 * time.Hour)
	g.inv.Pools = append(g.inv.Pools, inventory.Pool{ID: "snapraid-media", Name: "media", Engine: "snapraid", Imported: true, Health: "healthy", LastSync: &old})
	g.n.LastSync = func(string) (time.Time, bool) { return time.Time{}, false }
	g.check(t)
	if len(g.sent) != 1 || !strings.Contains(g.sent[0], "SnapRAID sync overdue on media") {
		t.Errorf("sent = %v", g.sent)
	}
}

// First-run setup tests a destination before choosing it: nothing is
// saved, a failed delivery says so, and a saved secret fills a draft that
// leaves it out (issue #36).
func TestDraftIsTestedNotSaved(t *testing.T) {
	g := setup(t)
	ctx := context.Background()
	before, _ := g.n.Config.Notify()
	a, err := g.n.TestDraft(ctx, config.Channel{Kind: "gotify", Enabled: true, URL: "https://gotify.home.arpa", Token: "tok"})
	if err != nil || a.Deliveries[0].Status != "sent" || len(g.sent) != 1 || !strings.HasPrefix(g.sent[0], "gotify|") {
		t.Fatalf("draft = %+v %v %v", a, err, g.sent)
	}
	after, _ := g.n.Config.Notify()
	if _, saved := after.Channel("gotify"); saved || len(after.Channels) != len(before.Channels) {
		t.Errorf("the draft was saved: %+v", after.Channels)
	}
	g.fail = true
	if a, err := g.n.TestDraft(ctx, config.Channel{Kind: "ntfy", URL: "https://ntfy.sh/other"}); err != nil || a.Deliveries[0].Status != "failed" || a.Deliveries[0].Error == "" {
		t.Errorf("failed delivery = %+v %v", a, err)
	}
	if ch, _ := after.Channel("ntfy"); ch.URL != "https://ntfy.sh/vault" {
		t.Errorf("the saved ntfy changed: %+v", ch)
	}
	if _, err := g.n.TestDraft(ctx, config.Channel{Kind: "ntfy", URL: "not a url"}); !errors.Is(err, ErrInput) {
		t.Errorf("an invalid draft: %v", err)
	}
	// telegram's saved token fills a draft that leaves it out
	g.fail = false
	var got config.Channel
	g.n.Send = func(_ context.Context, c config.Channel, _ Message) error { got = c; return nil }
	if _, err := g.n.TestDraft(ctx, config.Channel{Kind: "telegram", ChatID: "9"}); err != nil || got.BotToken != "1:x" || got.ChatID != "9" {
		t.Errorf("telegram draft = %+v %v", got, err)
	}
}

// A degraded managed pool that stops being imported isn't "resolved"; one
// that vanishes is reported offline. A failing disk that drops off keeps
// its alert while a pool is unhealthy (#42).
func TestMissingPoolOrDiskNotResolved(t *testing.T) {
	g := setup(t)
	g.n.Config.SavePool(config.ManagedPool{ID: "zfs-tank", Name: "tank", Engine: "zfs", How: "adopted", Alerts: true, Maintenance: "packrat"})
	g.inv.Pools[0].Health = "degraded"
	g.inv.Disks[0].WWN = "0x5000aaaa0000000f"
	g.inv.Disks[0].SMART.Health = "failing"
	g.check(t)
	if len(g.sent) != 2 {
		t.Fatalf("sent = %v", g.sent)
	}
	g.inv.Pools[0].Imported = false
	g.inv.Disks = nil
	g.check(t)
	if len(g.sent) != 2 {
		t.Errorf("an exported degraded pool or a vanished failing disk resolved: %v", g.sent)
	}
	g.inv.Pools = nil
	g.check(t)
	if len(g.sent) != 2 {
		t.Errorf("a vanished pool resolved: %v", g.sent)
	}
	// back and whole, with the failing disk replaced: both resolve
	g.inv.Pools = []inventory.Pool{{ID: "zfs-tank", Name: "tank", Engine: "zfs", Imported: true, Health: "healthy", State: "ONLINE", SizeBytes: 100, UsedBytes: 50}}
	g.check(t)
	if len(g.sent) != 4 {
		t.Errorf("sent = %v", g.sent)
	}
	// a managed pool that's simply gone gets its own alert, once it has
	// been gone for OfflineGrace
	g.inv.Pools = nil
	g.check(t)
	if len(g.sent) != 4 {
		t.Errorf("offline at once = %v", g.sent)
	}
	g.now = g.now.Add(OfflineGrace)
	g.check(t)
	if len(g.sent) != 5 || g.sent[4] != "ntfy|critical|Pool tank is offline" {
		t.Errorf("offline = %v", g.sent)
	}
}

// A managed pool unseen for a moment (packratd or the system starting,
// zpool failing while it's updated) is no alert: not while its engine
// couldn't be read, nor before OfflineGrace. And an open offline alert
// isn't resolved by a read that failed.
func TestPoolOfflineOnlyWhenSure(t *testing.T) {
	g := setup(t)
	g.n.Config.SavePool(config.ManagedPool{ID: "zfs-tank", Name: "tank", Engine: "zfs", How: "adopted", Alerts: true, Maintenance: "packrat"})
	tank := g.inv.Pools[0]
	g.check(t)
	// zpool fails during an update: no ZFS pools, ZFS unread
	g.inv.Pools, g.inv.Unread = nil, []string{"zfs"}
	for i := 0; i < 5; i++ {
		g.now = g.now.Add(time.Minute)
		g.check(t)
	}
	if len(g.sent) != 0 {
		t.Fatalf("an unread engine made the pool offline: %v", g.sent)
	}
	// read again, the pool there: nothing
	g.inv.Pools, g.inv.Unread = []inventory.Pool{tank}, nil
	g.check(t)
	// gone for two minutes, then back: nothing
	g.inv.Pools = nil
	g.check(t)
	g.now = g.now.Add(2 * time.Minute)
	g.check(t)
	g.inv.Pools = []inventory.Pool{tank}
	g.check(t)
	if len(g.sent) != 0 {
		t.Fatalf("a pool unseen for 2 minutes alerted: %v", g.sent)
	}
	// really gone: offline after the grace
	g.inv.Pools = nil
	g.check(t)
	g.now = g.now.Add(OfflineGrace)
	g.check(t)
	if len(g.sent) != 1 || g.sent[0] != "ntfy|critical|Pool tank is offline" {
		t.Fatalf("offline = %v", g.sent)
	}
	// then ZFS can't be read: the open alert isn't resolved
	g.inv.Unread = []string{"zfs"}
	g.check(t)
	if len(g.sent) != 1 {
		t.Errorf("an unread engine resolved the offline alert: %v", g.sent)
	}
	// back: resolved
	g.inv.Pools, g.inv.Unread = []inventory.Pool{tank}, nil
	g.check(t)
	if len(g.sent) != 2 || g.sent[1] != "ntfy|info|Resolved: Pool tank is offline" {
		t.Errorf("back = %v", g.sent)
	}
}

// Around 90% full, the alert stays open down to 87% (#45).
func TestPoolFullHysteresis(t *testing.T) {
	g := setup(t)
	for _, used := range []int64{90, 89, 90, 88, 87} {
		g.inv.Pools[0].UsedBytes = used
		g.check(t)
	}
	if len(g.sent) != 1 {
		t.Errorf("sent = %v", g.sent)
	}
	g.inv.Pools[0].UsedBytes = 86
	g.check(t)
	if len(g.sent) != 2 {
		t.Errorf("86%% resolves: %v", g.sent)
	}
}

// An emptied secret is removed; a masked one is kept; security "none"
// drops the email password (#44). The port follows the security (#46).
func TestClearSecretsAndPortFollowsSecurity(t *testing.T) {
	g := setup(t)
	if err := g.n.SaveChannel(config.Channel{Kind: "ntfy", Enabled: true, URL: "https://ntfy.sh/vault", Token: "tk_secret"}); err != nil {
		t.Fatal(err)
	}
	if err := g.n.SaveChannel(config.Channel{Kind: "ntfy", Enabled: true, URL: "https://ntfy.sh/vault", Token: "••••cret"}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := g.n.Config.Notify()
	if c, _ := cfg.Channel("ntfy"); c.Token != "tk_secret" {
		t.Errorf("masked keeps: %q", c.Token)
	}
	g.n.SaveChannel(config.Channel{Kind: "ntfy", Enabled: true, URL: "https://ntfy.sh/vault"})
	cfg, _ = g.n.Config.Notify()
	if c, _ := cfg.Channel("ntfy"); c.Token != "" {
		t.Errorf("empty clears: %q", c.Token)
	}
	mail := config.Channel{Kind: "email", Enabled: true, SMTPHost: "smtp.example.net", SMTPPort: 587, Security: "tls", From: "nas@example.net", To: []string{"me@example.net"}, Username: "nas", Password: "pw"}
	if err := g.n.SaveChannel(mail); err != nil {
		t.Fatal(err)
	}
	cfg, _ = g.n.Config.Notify()
	if c, _ := cfg.Channel("email"); c.SMTPPort != 465 {
		t.Errorf("TLS with the STARTTLS default port: %d", c.SMTPPort)
	}
	mail.SMTPPort, mail.Security, mail.Password = 465, "none", "••••pw"
	if err := g.n.SaveChannel(mail); err != nil {
		t.Fatalf("switching to none: %v", err)
	}
	cfg, _ = g.n.Config.Notify()
	if c, _ := cfg.Channel("email"); c.Password != "" || c.SMTPPort != 25 {
		t.Errorf("none: %+v", c)
	}
	// STARTTLS on port 25 by choice stays on 25
	mail.Security, mail.SMTPPort, mail.Password = "starttls", 25, ""
	g.n.RemoveChannel("email")
	g.n.SaveChannel(mail)
	cfg, _ = g.n.Config.Notify()
	if c, _ := cfg.Channel("email"); c.SMTPPort != 25 {
		t.Errorf("starttls on 25: %d", c.SMTPPort)
	}
}

// Parallel rule changes are all kept (#48).
func TestParallelRuleChanges(t *testing.T) {
	g := setup(t)
	var wg sync.WaitGroup
	for _, e := range Events {
		wg.Add(1)
		go func(ev string) {
			defer wg.Done()
			g.n.SetRule(config.Rule{Event: ev, Level: "info", Channels: []string{}})
		}(e.Event)
	}
	wg.Wait()
	cfg, _ := g.n.Config.Notify()
	if len(cfg.Rules) != len(Events) {
		t.Errorf("%d of %d rules kept", len(cfg.Rules), len(Events))
	}
}

// A degraded pool Packrat doesn't manage (any more) that is destroyed,
// renamed or exported has nothing left to watch: its alert resolves, and
// so does a vanished disk's when no running pool is unhealthy (#94).
func TestGonePoolAlertResolves(t *testing.T) {
	g := setup(t)
	g.inv.Pools[0].Health = "degraded"
	g.check(t)
	if len(g.sent) != 1 {
		t.Fatalf("sent = %v", g.sent)
	}
	g.inv.Pools = nil // unmanaged, and gone
	g.check(t)
	g.check(t)
	if len(g.sent) != 2 || !strings.Contains(g.sent[1], "Resolved") {
		t.Errorf("a gone unmanaged pool's alert stays open: %v", g.sent)
	}

	// managed, then no longer managed: resolves once the record is gone
	g2 := setup(t)
	g2.n.Config.SavePool(config.ManagedPool{ID: "zfs-tank", Name: "tank", Engine: "zfs", How: "adopted", Alerts: true, Maintenance: "packrat"})
	g2.inv.Pools[0].Health = "degraded"
	g2.inv.Disks[0].WWN = "0x5000aaaa0000000f"
	g2.inv.Disks[0].SMART.Health = "failing"
	g2.check(t)
	g2.inv.Pools, g2.inv.Disks = nil, nil
	g2.check(t)
	if len(g2.sent) != 2 {
		t.Fatalf("while managed and offline nothing resolves: %v", g2.sent)
	}
	g2.n.Config.RemovePool("zfs-tank")
	// a foreign pool that merely isn't imported doesn't hold the disk alert open
	g2.inv.Pools = []inventory.Pool{{ID: "zfs-other", Name: "other", Engine: "zfs", Imported: false}}
	g2.check(t)
	if len(g2.sent) != 4 {
		t.Errorf("after stop managing, both alerts resolve: %v", g2.sent)
	}
}

// What the setup wizard sends: the test (a draft without the password)
// and the save (the masked value) both end up with the saved secret (#95).
func TestSetupSaveKeepsSecretLikeTheTest(t *testing.T) {
	old := config.Channel{Kind: "email", Enabled: true, SMTPHost: "smtp.example.com", SMTPPort: 587, Security: "starttls", Username: "nas", Password: "pw", From: "nas@example.com", To: []string{"me@example.com"}}
	draft := old
	draft.Password = ""
	tested, err := complete(draft, old, true)
	if err != nil || tested.Password != "pw" {
		t.Fatalf("draft test: %v %q", err, tested.Password)
	}
	draft.Password = "••••"
	saved, err := complete(draft, old, false)
	if err != nil || saved.Password != "pw" {
		t.Errorf("save with the masked value: %v %q", err, saved.Password)
	}
	// a first setup has nothing saved: masked means no password
	if fresh, err := complete(draft, config.Channel{}, false); err != nil || fresh.Password != "" {
		t.Errorf("fresh save: %v %q", err, fresh.Password)
	}
}

// Btrfs device errors (a warning, not degraded) raise their own alert.
func TestBtrfsErrorsAlert(t *testing.T) {
	g := setup(t)
	g.inv.Pools[0].Engine, g.inv.Pools[0].Health, g.inv.Pools[0].Status = "btrfs", "warning", "15 device errors (btrfs device stats)"
	g.check(t)
	if len(g.sent) != 1 || g.sent[0] != "ntfy|warning|Pool tank needs attention" {
		t.Fatalf("sent = %v", g.sent)
	}
	g.inv.Pools[0].Engine = "zfs" // ZFS warnings stay as they were: no new alert
	g.inv.Pools[0].Health = "healthy"
	g.check(t)
	g.inv.Pools[0].Health = "warning"
	g.check(t)
	if len(g.sent) != 2 || !strings.HasPrefix(g.sent[1], "ntfy|info|Resolved") {
		t.Fatalf("sent = %v", g.sent)
	}
}

// Dismissing an open alert (owner, 2026-12-12) takes it off the open alerts
// and their count; it stays open while its condition holds, and when the
// condition comes back after clearing, the new alert shows again.
func TestDismissOpenAlert(t *testing.T) {
	g := setup(t)
	g.inv.Pools[0].Health, g.inv.Pools[0].State = "degraded", "DEGRADED"
	g.check(t)
	ov, err := g.n.Overview()
	if err != nil || len(ov.Open) != 1 || ov.Stats.Open != 1 {
		t.Fatalf("open = %+v %+v %v", ov.Open, ov.Stats, err)
	}
	id := ov.Open[0].ID
	a, err := g.n.Dismiss(id, "admin")
	if err != nil || a.Dismissed == nil || a.DismissedBy != "admin" {
		t.Fatalf("dismiss = %+v %v", a, err)
	}
	g.check(t) // still degraded: the alert stays open, still dismissed
	ov, _ = g.n.Overview()
	if len(ov.Open) != 0 || ov.Stats.Open != 0 || ov.Stats.Dismissed != 1 || len(g.sent) != 1 {
		t.Errorf("after dismiss: open %d, stats %+v, sent %v", len(ov.Open), ov.Stats, g.sent)
	}
	if _, err := g.n.Dismiss(9999, "admin"); !errors.Is(err, ErrInput) {
		t.Errorf("no such alert: %v", err)
	}
	g.inv.Pools[0].Health = "healthy"
	g.check(t)
	if _, err := g.n.Dismiss(id, "admin"); !errors.Is(err, ErrInput) {
		t.Errorf("a resolved alert: %v", err)
	}
	g.inv.Pools[0].Health = "degraded"
	g.check(t)
	ov, _ = g.n.Overview()
	if len(ov.Open) != 1 || ov.Open[0].ID == id || ov.Stats.Open != 1 {
		t.Errorf("a new alert shows: %+v %+v", ov.Open, ov.Stats)
	}
}

// A dismiss made while a check delivers (held alerts going out after quiet
// hours, over a slow network) isn't undone when the check saves (#230): it
// waits for the check, then sticks.
func TestDismissDuringDelivery(t *testing.T) {
	g := setup(t)
	g.now = time.Date(2026, 12, 4, 23, 30, 0, 0, time.Local) // quiet hours 23:00–07:00 by default
	hot := 52
	g.inv.Disks[0].SMART.TemperatureC = &hot
	g.check(t) // the warning opens, its delivery held until morning
	ov, err := g.n.Overview()
	if err != nil || len(ov.Open) != 1 {
		t.Fatalf("open = %+v %v", ov.Open, err)
	}
	id := ov.Open[0].ID

	entered, release := make(chan struct{}), make(chan struct{})
	g.n.Send = func(context.Context, config.Channel, Message) error {
		close(entered)
		<-release // a slow ntfy server
		return nil
	}
	g.now = time.Date(2026, 12, 5, 7, 1, 0, 0, time.Local)
	checked := make(chan error)
	go func() { checked <- g.n.Check(context.Background()) }()
	<-entered
	dismissed := make(chan error)
	go func() { _, err := g.n.Dismiss(id, "admin"); dismissed <- err }()
	select {
	case err := <-dismissed:
		t.Fatalf("dismiss finished while the check was delivering (%v): the check's save would undo it", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-checked; err != nil {
		t.Fatal(err)
	}
	if err := <-dismissed; err != nil {
		t.Fatal(err)
	}
	ov, _ = g.n.Overview()
	if len(ov.Open) != 0 || ov.Stats.Dismissed != 1 {
		t.Errorf("the dismiss was lost: open %+v, stats %+v", ov.Open, ov.Stats)
	}
	h, _ := g.n.History(5)
	if h[0].Deliveries[0].Status != "sent" {
		t.Errorf("the held delivery went out too: %+v", h[0].Deliveries)
	}
}

// An open alert follows what its condition says now: a disk renamed after a
// restart (same WWN, sdf → sdg) gets the new name and link, with its ID,
// opening and deliveries kept and nothing sent again (#232).
func TestOpenAlertFollowsRename(t *testing.T) {
	g := setup(t)
	g.inv.Disks[0].WWN = "0x5000c500aaaa0001"
	g.inv.Disks[0].SMART.Health = "failing"
	g.check(t)
	ov, _ := g.n.Overview()
	if len(ov.Open) != 1 || !strings.Contains(ov.Open[0].Link, "/storage/disks/sdf") {
		t.Fatalf("open = %+v", ov.Open)
	}
	id, opened, sent := ov.Open[0].ID, ov.Open[0].Opened, len(g.sent)
	g.inv.Disks[0].Name = "sdg"
	g.check(t)
	ov, _ = g.n.Overview()
	a := ov.Open[0]
	if len(ov.Open) != 1 || a.ID != id || !a.Opened.Equal(opened) || !strings.Contains(a.Title, "sdg") || !strings.HasSuffix(a.Link, "/storage/disks/sdg") || len(g.sent) != sent || len(a.Deliveries) == 0 {
		t.Errorf("after the rename: %+v, sent %v", a, g.sent)
	}
}

// The week's counts go by delivery time: the resolution, this week, of an
// alert opened ten days ago counts (#239).
func TestWeekCountsLateResolution(t *testing.T) {
	g := setup(t)
	g.inv.Pools[0].Health, g.inv.Pools[0].State = "degraded", "DEGRADED"
	g.check(t)
	g.now = g.now.AddDate(0, 0, 10)
	g.inv.Pools[0].Health = "healthy"
	g.check(t)
	s, err := g.n.Stats()
	if err != nil || s.SentWeek != 1 || s.LastSent == nil || !s.LastSent.Equal(g.now) {
		t.Errorf("stats = %+v %v", s, err)
	}
}

// A channel's newest delivery comes from the whole history: 60 newer alerts
// that never went to ntfy don't hide its last failure (#240).
func TestChannelLastPastUnrelatedAlerts(t *testing.T) {
	g := setup(t)
	g.fail = true
	g.inv.Pools[0].Health, g.inv.Pools[0].State = "degraded", "DEGRADED"
	g.check(t)
	g.fail = false
	if err := g.n.SetRule(config.Rule{Event: "update_done", Level: "info", Channels: []string{}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		g.now = g.now.Add(time.Minute)
		if err := g.n.Event(context.Background(), "update_done", "Updates installed", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	ov, err := g.n.Overview()
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := ov.ChannelLast["ntfy"]; !ok || d.Status != "failed" {
		t.Errorf("ntfy's last delivery = %+v (%v)", d, ok)
	}
	if len(ov.History) != 50 || ov.History[0].Event != "update_done" {
		t.Errorf("history = %d, newest %s", len(ov.History), ov.History[0].Event)
	}
}

// The history pages back past any limit, and an open alert older than the
// newest page is still in the overview's open list (#241).
func TestHistoryPages(t *testing.T) {
	g := setup(t)
	g.inv.Pools[0].Health, g.inv.Pools[0].State = "degraded", "DEGRADED"
	g.check(t)
	for i := 0; i < 25; i++ {
		g.now = g.now.Add(time.Minute)
		if err := g.n.Event(context.Background(), "update_done", "Updates installed", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	var all []*Alert
	var before int64
	for {
		page, err := g.n.HistoryBefore(10, before)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page...)
		if len(page) < 10 {
			break
		}
		before = page[len(page)-1].ID
	}
	if len(all) != 26 || all[25].State != "open" || all[0].ID <= all[25].ID {
		t.Errorf("paged %d alerts, last %+v", len(all), all[len(all)-1])
	}
	ov, _ := g.n.Overview()
	if len(ov.Open) != 1 || ov.Open[0].ID != all[25].ID {
		t.Errorf("open = %+v", ov.Open)
	}
}

// A database from before last_at gets the column, filled in from each
// alert's deliveries, so last week's counts are right after an upgrade.
func TestLastAtAddedToOldTable(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	opened := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	sent := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	a := Alert{ID: 1, Key: "pool_degraded:zfs-tank", Event: "pool_degraded", Level: "critical", Title: "Pool tank is degraded", State: "resolved", Opened: opened,
		Deliveries: []Delivery{{Channel: "ntfy", What: "resolved", Status: "sent", At: &sent}}}
	b, _ := json.Marshal(a)
	if _, err := db.Exec(`CREATE TABLE alerts (id INTEGER PRIMARY KEY AUTOINCREMENT, key TEXT NOT NULL, state TEXT NOT NULL, opened INTEGER NOT NULL, data TEXT NOT NULL);
INSERT INTO alerts(id, key, state, opened, data) VALUES(1, ?, 'resolved', ?, ?)`, a.Key, opened.Unix(), string(b)); err != nil {
		t.Fatal(err)
	}
	n := &Notifier{DB: db, Config: &config.Store{Dir: t.TempDir()}, Now: func() time.Time { return time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC) }}
	s, err := n.Stats()
	if err != nil || s.SentWeek != 1 {
		t.Errorf("stats after the upgrade = %+v %v", s, err)
	}
	var last int64
	db.QueryRow(`SELECT last_at FROM alerts WHERE id=1`).Scan(&last)
	if last != sent.Unix() {
		t.Errorf("last_at = %d, want %d", last, sent.Unix())
	}
}

// logStub is a LogWatcher with what a test puts in it.
type logStub struct {
	found   LogFindings
	err     error
	forgot  []string
	covered map[string]bool
}

func (l *logStub) Check(_ context.Context, _ *inventory.Inventory, covered func(string) bool) (LogFindings, error) {
	l.covered = map[string]bool{"pool_degraded:zfs-tank": covered("pool_degraded:zfs-tank")}
	return l.found, l.err
}

func (l *logStub) Forget(k string) (bool, error) {
	l.forgot = append(l.forgot, k)
	return !strings.HasPrefix(k, "log_service:"), nil
}

// An alert from the log opens once, grows without being sent again, keeps
// its lines off the messages, and ends when it's dismissed (Phase 23).
func TestAlertsFromTheLog(t *testing.T) {
	g := setup(t)
	line := syslogs.Line{ID: "1", Message: "a line only the page shows"}
	cond := func(count int) Condition {
		return Condition{Event: "log_disk", Title: "Disk sde: read errors", Detail: "sde", Link: "/storage/disks/sde", Log: &LogPart{Count: count, Lines: []syslogs.Line{line}}}
	}
	l := &logStub{found: LogFindings{Conditions: map[string]Condition{"log_disk:x": cond(1)}}}
	g.n.Log = l
	send, texts := g.n.Send, ""
	g.n.Send = func(ctx context.Context, c config.Channel, m Message) error {
		texts += m.Title + m.Body
		return send(ctx, c, m)
	}
	g.check(t)
	if len(g.sent) != 1 || strings.Contains(texts, "only the page") || g.sent[0] != "ntfy|warning|Disk sde: read errors" {
		t.Fatalf("sent %+v", g.sent)
	}
	l.found.Conditions["log_disk:x"] = cond(5)
	g.check(t)
	open, _ := g.n.Open()
	if len(open) != 1 || open[0].Log == nil || open[0].Log.Count != 5 || len(open[0].Log.Lines) != 1 || len(g.sent) != 1 {
		t.Fatalf("open %+v, sent %d", open, len(g.sent))
	}
	if w := open[0].WithoutLines(); len(w.Log.Lines) != 0 || !w.Log.Hidden || len(open[0].Log.Lines) != 1 {
		t.Errorf("without lines: %+v; before: %+v", w.Log, open[0].Log)
	}
	// the log can't be judged: it stays
	l.found, l.err = LogFindings{}, errors.New("no database")
	g.check(t)
	if o, _ := g.n.Open(); len(o) != 1 {
		t.Fatal("resolved by an error")
	}
	// dismissed: it ends, and no message says it was solved
	a, err := g.n.Dismiss(open[0].ID, "admin")
	if err != nil || a.State != "resolved" || a.Resolved == nil || !slices.Equal(l.forgot, []string{"log_disk:x"}) {
		t.Fatalf("%+v %v %v", a, err, l.forgot)
	}
	l.err = nil
	g.check(t)
	if len(g.sent) != 1 {
		t.Errorf("sent %+v", g.sent[1:])
	}
	// a disk's alert that becomes part of its filesystem's says so quietly
	l.found = LogFindings{Conditions: map[string]Condition{"log_disk:x": cond(1)}}
	g.check(t)
	l.found = LogFindings{Conditions: map[string]Condition{"log_filesystem:x": {Event: "log_filesystem", Title: "fs", Log: &LogPart{}}}, Folded: map[string]bool{"log_disk:x": true}}
	g.check(t)
	if len(g.sent) != 3 || g.sent[2] != "ntfy|critical|fs" {
		t.Errorf("sent %+v", g.sent)
	}
	// a failed service stays until it runs again
	l.found = LogFindings{Conditions: map[string]Condition{"log_service:x.service": {Event: "log_service", Title: "x failed", Log: &LogPart{}}}}
	g.inv.Pools[0].Health = "degraded"
	g.check(t)
	if !l.covered["pool_degraded:zfs-tank"] {
		t.Error("the degraded pool isn't known to the log's alerts")
	}
	open, _ = g.n.Open()
	for _, o := range open {
		if o.Event == "log_service" {
			if a, err := g.n.Dismiss(o.ID, "admin"); err != nil || a.State != "open" || a.Dismissed == nil {
				t.Errorf("%+v %v", a, err)
			}
		}
	}
}

// A message that couldn't be sent goes out once the channel works again,
// not for an alert that is over, and not for ever (#493).
func TestFailedDeliveryRetried(t *testing.T) {
	g := setup(t)
	after := func(d time.Duration) { g.now = g.now.Add(d); g.check(t) }
	last := func() Delivery { h, _ := g.n.History(1); return h[0].Deliveries[len(h[0].Deliveries)-1] }
	g.fail = true
	g.inv.Pools[0].Health = "degraded"
	g.check(t)
	if d := last(); d.Status != "failed" || d.Tries != 1 {
		t.Fatalf("first = %+v", d)
	}
	after(20 * time.Second)
	if d := last(); d.Tries != 1 {
		t.Errorf("tried again too soon: %+v", d)
	}
	after(time.Minute)
	if d := last(); d.Tries != 2 {
		t.Errorf("not tried again: %+v", d)
	}
	g.fail = false
	n := len(g.sent)
	after(6 * time.Minute)
	if d := last(); d.Status != "sent" || d.Error != "" || d.Tries != 0 || len(g.sent) != n+1 {
		t.Errorf("channel back: %+v %v", d, g.sent)
	}
	after(2 * time.Hour)
	if len(g.sent) != n+1 {
		t.Errorf("sent twice: %v", g.sent)
	}
	// it ends after a day
	g.fail = true
	g.inv.Pools[0].UsedBytes = 95
	g.check(t)
	if d := last(); d.Status != "failed" {
		t.Fatalf("second alert = %+v", d)
	}
	for range 60 { // no tries in quiet hours
		after(time.Hour)
	}
	if d := last(); d.Status != "failed" || d.Tries != 0 {
		t.Errorf("after 60 hours = %+v", d)
	}
}
