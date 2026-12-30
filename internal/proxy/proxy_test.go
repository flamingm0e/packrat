package proxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

var el10 = platform.Info{ID: "almalinux", Family: platform.FamilyEL, Supported: true}

func rig(t *testing.T, ss string) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{"systemctl is-active caddy": "inactive.txt", "ss -Hltnp": ss, "systemctl reload caddy": "", "caddy validate --config " + sys.CaddyFile: ""}, Files: map[string]string{}}
	return &Manager{Host: f, Platform: el10, Store: &config.Store{Dir: t.TempDir()}, Now: func() time.Time { return time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC) },
		FirewallZone: func(context.Context) string { return "public" }, SelfPort: 8484}, f
}

// allowed checks every command of a plan's job and steps passes the
// allowlist, as the job runner and steps.Run would run it.
func allowed(t *testing.T, ch *change) {
	t.Helper()
	for _, s := range ch.job {
		switch s.Kind {
		case "unit":
			if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(4, "s"), "x", s.Cmd)); err != nil {
				t.Error(err)
			}
		case "file":
			if err := sys.AllowedFile(s.Dir); err != nil {
				t.Error(err)
			}
		default:
			if err := sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]); err != nil {
				t.Error(err)
			}
		}
	}
	for _, s := range ch.steps {
		if s.Path != "" {
			if err := sys.AllowedFile(s.Path); err != nil {
				t.Error(err)
			}
		} else if err := sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]); err != nil {
			t.Error(err)
		}
	}
}

// Turning on: refused while another program (or a container) holds 80 or
// 443, and named; otherwise a job installing Caddy from EPEL, writing the
// Caddyfile, starting it and opening http and https.
func TestOn(t *testing.T) {
	ctx := context.Background()
	m, _ := rig(t, "ss-busy.txt")
	if _, err := m.PlanChange(ctx, Request{Action: "on"}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "port 80 or 443: nginx on port 80, nginx on port 443") {
		t.Errorf("busy: %v", err)
	}
	m, _ = rig(t, "ss-free.txt")
	m.Containers = func(context.Context) ([]App, []Holder) {
		return nil, []Holder{{Port: 443, Service: "app", Stack: "npm"}, {Port: 8096, Service: "jellyfin", Stack: "media"}}
	}
	if _, err := m.PlanChange(ctx, Request{Action: "on"}); err == nil || !strings.Contains(err.Error(), "app (a container in the stack npm) on port 443") {
		t.Errorf("a container on 443: %v", err)
	}
	m.Containers = nil
	ch, err := m.plan(ctx, Request{Action: "on"})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(ch.plan.Commands, "\n")
	for _, want := range []string{"dnf install -y epel-release", "dnf install -y caddy", "~ /etc/caddy/Caddyfile", "systemctl enable caddy", "systemctl restart caddy", "firewall-cmd --permanent --zone=public --add-service=https"} {
		if !strings.Contains(all, want) {
			t.Errorf("plan lacks %q:\n%s", want, all)
		}
	}
	allowed(t, ch)
	if !ch.save.On || ch.plan.Pkr != "pkr proxy on" {
		t.Errorf("save %+v pkr %s", ch.save, ch.plan.Pkr)
	}
	// Debian: from its own archive, no EPEL
	m.Platform = platform.Info{ID: "debian", Family: platform.FamilyDebian, Supported: true}
	ch, _ = m.plan(ctx, Request{Action: "on"})
	if strings.Contains(strings.Join(ch.plan.Commands, "\n"), "epel") {
		t.Error("EPEL on Debian")
	}
	allowed(t, ch)
}

// Names: public or home-only, checked; the Caddyfile has a site block per
// name, sorted; an app serving HTTPS itself isn't checked; reload after.
func TestRoutes(t *testing.T) {
	ctx := context.Background()
	m, _ := rig(t, "ss-caddy.txt")
	if _, err := m.PlanChange(ctx, Request{Action: "add", Name: "a.example.org", To: "127.0.0.1:80"}); err == nil {
		t.Error("a name while off")
	}
	if err := m.Store.SaveProxy(&config.Proxy{On: true}); err != nil {
		t.Fatal(err)
	}
	st, _ := m.Read(ctx)
	if len(st.Holders) != 0 {
		t.Errorf("Packrat's own Caddy counted as in the way: %+v", st.Holders)
	}
	if len(st.Apps) != 1 || st.Apps[0].To != "https://127.0.0.1:8484" {
		t.Errorf("apps = %+v", st.Apps)
	}
	for _, q := range []Request{
		{Action: "add", Name: "jellyfin.home.example.org", To: "127.0.0.1:8096"},
		{Action: "add", Name: "ha.lan", To: "192.168.1.30:8123", Cert: "home"},
		{Action: "add", Name: "files.home.example.org", To: "https://127.0.0.1:8484"},
	} {
		ch, err := m.plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		allowed(t, ch)
		pl, _ := m.PlanChange(ctx, q)
		q.Revision = pl.Revision
		if _, err := m.Apply(ctx, q, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	f := m.Host.(*sys.Fake)
	want := `
files.home.example.org {
	reverse_proxy https://127.0.0.1:8484 {
		transport http {
			tls_insecure_skip_verify
		}
	}
}

ha.lan {
	tls internal
	reverse_proxy 192.168.1.30:8123
}

jellyfin.home.example.org {
	reverse_proxy 127.0.0.1:8096
}
`
	if got := f.Written[sys.CaddyFile]; !strings.HasSuffix(got, want) {
		t.Errorf("Caddyfile =\n%s", got)
	}
	// Caddy leaves the system's trusted certificates alone
	if g := caddyGlobal([]byte(f.Written[sys.CaddyFile])); !strings.Contains(g, "\n\tskip_install_trust\n") {
		t.Errorf("global options: %q", g)
	}
	for _, bad := range []Request{
		{Action: "add", Name: "jellyfin.home.example.org", To: "127.0.0.1:8096"},       // twice
		{Action: "add", Name: "nas.lan", To: "127.0.0.1:8096"},                         // public, not a public name
		{Action: "add", Name: "a.example.org", To: "127.0.0.1"},                        // no port
		{Action: "add", Name: "a.example.org", To: "127.0.0.1:99999"},                  // bad port
		{Action: "add", Name: "a.example.org", To: "1.2.3.4:80 { respond hi }"},        // Caddyfile injection
		{Action: "add", Name: "a.example.org {\n}\nb.example.org", To: "127.0.0.1:80"}, // and in the name
		{Action: "add", Name: "*.example.org", To: "127.0.0.1:80"},
		{Action: "add", Name: "a.example.org", To: "127.0.0.1:80", Cert: "self"},
		{Action: "remove", Name: "nope.example.org"},
	} {
		if _, err := m.PlanChange(ctx, bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	pl, err := m.PlanChange(ctx, Request{Action: "remove", Name: "ha.lan"})
	if err != nil || !strings.Contains(strings.Join(pl.Commands, "\n"), "systemctl reload caddy") {
		t.Errorf("remove: %v %+v", err, pl)
	}
}

func TestUpstream(t *testing.T) {
	for in, want := range map[string]string{"127.0.0.1:8096": "127.0.0.1:8096", "http://nas.lan:80": "nas.lan:80", "https://127.0.0.1:8484": "https://127.0.0.1:8484", "[::1]:3000": "[::1]:3000", "localhost:9000": "localhost:9000"} {
		if got, ok := upstream(in); !ok || got != want {
			t.Errorf("upstream(%q) = %q %v", in, got, ok)
		}
	}
}

func TestListeners(t *testing.T) {
	m, _ := rig(t, "ss-busy.txt")
	b, _ := m.Host.(*sys.Fake).Run(context.Background(), "ss", "-Hltnp")
	hs := listeners(string(b))
	if len(hs) != 2 || hs[0] != (Holder{Port: 80, Program: "nginx"}) || hs[1] != (Holder{Port: 443, Program: "nginx"}) {
		t.Errorf("listeners = %+v", hs)
	}
}

func TestDockerListenerAndRejectedReload(t *testing.T) {
	ctx := context.Background()
	m, f := rig(t, "ss-test")
	f.Dir = t.TempDir()
	os.WriteFile(filepath.Join(f.Dir, "ss-test"), []byte("LISTEN 0 400 127.0.0.1:443 0.0.0.0:* users:((\"docker-proxy\",pid=32,fd=2))\n"), 0600)
	p, e := m.PlanChange(ctx, Request{Action: "on"})
	if e == nil {
		t.Fatal("missed docker-proxy on loopback")
	}
	f.Written = map[string]string{sys.CaddyFile: "previous"}
	m.Store.SaveProxy(&config.Proxy{On: true})
	f.Exit = map[string]int{"systemctl reload caddy": 1}
	q := Request{Action: "add", Name: "media.lan", To: "127.0.0.1:8000", Cert: "home"}
	p, e = m.PlanChange(ctx, q)
	if e != nil {
		t.Fatal(e)
	}
	q.Revision = p.Revision
	_, e = m.Apply(ctx, q, "admin")
	c, _ := m.Store.Proxy()
	if e == nil || f.Written[sys.CaddyFile] != "previous" || len(c.Routes) > 0 {
		t.Fatalf("failed reload: %v %+v", e, c)
	}
}
func TestCleanupAfterFailedInstallation(t *testing.T) {
	ctx := context.Background()
	m, f := rig(t, "ss-free.txt")
	st, err := jobs.OpenStore(t.TempDir() + "/jobs.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m.Jobs = &jobs.Runner{Store: st}
	q := Request{Action: "on"}
	p, err := m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = p.Revision
	res, err := m.Apply(ctx, q, "admin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	res.Job.State = jobs.Failed
	res.Job.Finished = &now
	res.Job.Outcome = "error"
	if err := st.Save(res.Job); err != nil {
		t.Fatal(err)
	}

	q = Request{Action: "off"}
	p, err = m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = p.Revision
	f.Commands["systemctl disable --now caddy"] = ""
	f.Exit = map[string]int{"systemctl disable --now caddy": 1}
	_, err = m.Apply(ctx, q, "admin")
	c, _ := m.Store.Proxy()
	if err != nil || c.On {
		t.Fatalf("cleanup: %v %+v", err, c)
	}
	if _, err := m.PlanChange(ctx, Request{Action: "on"}); err != nil {
		t.Fatal(err)
	}
}

// Editing a name: where it goes (the certificate kept), then its
// certificate; nothing to change, or no such name, is refused; the
// Caddyfile follows and Caddy reloads.
func TestSetRoute(t *testing.T) {
	ctx := context.Background()
	m, f := rig(t, "ss-caddy.txt")
	m.Store.SaveProxy(&config.Proxy{On: true}) //nolint:errcheck
	apply := func(q Request) {
		t.Helper()
		ch, err := m.plan(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		allowed(t, ch)
		q.Revision = ch.plan.Revision
		if _, err := m.Apply(ctx, q, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	apply(Request{Action: "add", Name: "ha.lan", To: "192.168.1.30:8132", Cert: "home"})
	pl, err := m.PlanChange(ctx, Request{Action: "set", Name: "ha.lan", To: "192.168.1.30:8123"})
	if err != nil || pl.Pkr != "pkr proxy set ha.lan --to 192.168.1.30:8123 --home" || !strings.Contains(strings.Join(pl.Notes, " "), "instead of 192.168.1.30:8132") {
		t.Fatalf("plan: %v %+v", err, pl)
	}
	apply(Request{Action: "set", Name: "ha.lan", To: "192.168.1.30:8123"})
	c, _ := m.Store.Proxy()
	if r := c.Routes[0]; r.To != "192.168.1.30:8123" || r.Cert != "home" || !strings.Contains(f.Written[sys.CaddyFile], "reverse_proxy 192.168.1.30:8123") {
		t.Errorf("after set: %+v\n%s", r, f.Written[sys.CaddyFile])
	}
	for _, bad := range []Request{
		{Action: "set", Name: "ha.lan", To: "192.168.1.30:8123"}, // nothing changes
		{Action: "set", Name: "nope.lan", To: "127.0.0.1:1"},
		{Action: "set", Name: "ha.lan", Cert: "public"}, // not a public name
		{Action: "set", Name: "ha.lan", To: "1.2.3.4:80 { respond hi }"},
	} {
		if _, err := m.PlanChange(ctx, bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// a stale review of the old target doesn't apply over a newer edit
	old, _ := m.PlanChange(ctx, Request{Action: "set", Name: "ha.lan", To: "192.168.1.31:8123"})
	apply(Request{Action: "set", Name: "ha.lan", To: "192.168.1.32:8123"})
	q := Request{Action: "set", Name: "ha.lan", To: "192.168.1.31:8123", Revision: old.Revision}
	if _, err := m.Apply(ctx, q, "admin"); !errors.Is(err, ErrStale) {
		t.Errorf("stale edit applied: %v", err)
	}
}

// #318: when saving proxy.toml fails after Caddy reloaded the change, the
// previous Caddyfile goes back and Caddy reloads it, for an added, an
// edited and a removed name; the store keeps what it had.
func TestSaveFailurePutsCaddyBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	ctx := context.Background()
	for _, q := range []Request{
		{Action: "add", Name: "media.lan", To: "127.0.0.1:8000", Cert: "home"},
		{Action: "set", Name: "ha.lan", To: "192.168.1.31:8123"},
		{Action: "remove", Name: "ha.lan"},
	} {
		m, f := rig(t, "ss-caddy.txt")
		m.Store.SaveProxy(&config.Proxy{On: true}) //nolint:errcheck
		first := Request{Action: "add", Name: "ha.lan", To: "192.168.1.30:8123", Cert: "home"}
		pl, err := m.PlanChange(ctx, first)
		if err != nil {
			t.Fatal(err)
		}
		first.Revision = pl.Revision
		if _, err := m.Apply(ctx, first, "admin"); err != nil {
			t.Fatal(err)
		}
		before, saved := f.Written[sys.CaddyFile], func() []config.ProxyRoute { c, _ := m.Store.Proxy(); return c.Routes }()
		pl, err = m.PlanChange(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = pl.Revision
		if err := os.Chmod(m.Store.Dir, 0o500); err != nil {
			t.Fatal(err)
		}
		f.Calls = nil
		_, err = m.Apply(ctx, q, "admin")
		os.Chmod(m.Store.Dir, 0o700) //nolint:errcheck
		if err == nil || !strings.Contains(err.Error(), "put back") {
			t.Errorf("%s: %v", q.Action, err)
		}
		if f.Written[sys.CaddyFile] != before {
			t.Errorf("%s: Caddyfile not put back:\n%s", q.Action, f.Written[sys.CaddyFile])
		}
		reloads := 0
		for _, c := range f.Calls {
			if c == "systemctl reload caddy" {
				reloads++
			}
		}
		if reloads != 2 || f.Calls[len(f.Calls)-1] != "systemctl reload caddy" {
			t.Errorf("%s: calls %v", q.Action, f.Calls)
		}
		c, _ := m.Store.Proxy()
		if len(c.Routes) != len(saved) || c.Routes[0] != saved[0] {
			t.Errorf("%s: store %+v", q.Action, c.Routes)
		}
	}
}

// HTTP/3 off (owner, 2026-12-21): the Caddyfile offers HTTP/1.1 and HTTP/2
// only, and one an earlier release wrote is brought up to date by the next
// look, with no certificate due. Caddy restarts for it: a reload keeps the
// listeners it has (HTTP/3's UDP socket). A change to sites alone reloads.
func TestCaddyfileUpdatedAfterUpgrade(t *testing.T) {
	ctx := context.Background()
	m, f := rig(t, "ss-caddy.txt")
	c := &config.Proxy{On: true, Routes: []config.ProxyRoute{{Name: "nas.example.org", To: "https://127.0.0.1:8484"}}}
	if err := m.Store.SaveProxy(c); err != nil {
		t.Fatal(err)
	}
	next := Caddyfile(c, nil)
	if !strings.Contains(next, "{\n\tskip_install_trust\n\tservers {\n\t\tprotocols h1 h2\n\t}\n}\n") {
		t.Fatalf("no protocols:\n%s", next)
	}
	reload := "caddy reload --config " + sys.CaddyFile + " --force"
	restart := "systemctl restart caddy"
	f.Commands[reload], f.Commands[restart] = "", ""
	ran := func(from int) []string {
		var out []string
		for _, c := range f.Calls[from:] {
			if strings.HasPrefix(c, "caddy") || strings.HasPrefix(c, "systemctl") {
				out = append(out, c)
			}
		}
		return out
	}
	old := "# an earlier release's\n\nnas.example.org {\n\treverse_proxy https://127.0.0.1:8484\n}\n"
	f.Written = map[string]string{sys.CaddyFile: old}
	n := len(f.Calls)
	m.Renew(ctx)
	if got := f.Written[sys.CaddyFile]; got != next {
		t.Errorf("not brought up to date:\n%s", got)
	}
	if got := ran(n); !slices.Equal(got, []string{"caddy validate --config " + sys.CaddyFile, restart}) {
		t.Errorf("ran %q, want validate and a restart", got)
	}
	// up to date: nothing more is written, reloaded or restarted
	n = len(f.Calls)
	m.Renew(ctx)
	if got := ran(n); len(got) != 0 {
		t.Errorf("ran %q with the Caddyfile up to date", got)
	}
	// the same global options, another site: a reload
	f.Written[sys.CaddyFile] = strings.Replace(next, "nas.example.org", "old.example.org", 1)
	n = len(f.Calls)
	m.Renew(ctx)
	if got := ran(n); !slices.Equal(got, []string{"caddy validate --config " + sys.CaddyFile, reload}) {
		t.Errorf("sites alone: ran %q, want validate and a reload", got)
	}
	// the restart fails: the old Caddyfile goes back and Caddy starts with it
	f.Written[sys.CaddyFile] = old
	f.Exit = map[string]int{restart: 1}
	m.Renew(ctx)
	if got := f.Written[sys.CaddyFile]; got != old {
		t.Errorf("a failed restart kept the new Caddyfile:\n%s", got)
	}
	if c := f.Calls[len(f.Calls)-1]; c != restart {
		t.Errorf("Caddy not started again with the old Caddyfile: last ran %q", c)
	}
}

// A change made while the Caddyfile is an earlier release's restarts
// Caddy too, for the new global options.
func TestRouteChangeRestartsForNewGlobals(t *testing.T) {
	ctx := context.Background()
	m, f := rig(t, "ss-caddy.txt")
	if err := m.Store.SaveProxy(&config.Proxy{On: true}); err != nil {
		t.Fatal(err)
	}
	f.Written = map[string]string{sys.CaddyFile: "# an earlier release's\n"}
	q := Request{Action: "add", Name: "jellyfin.home.example.org", To: "127.0.0.1:8096"}
	ch, err := m.plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	allowed(t, ch)
	if last := ch.steps[len(ch.steps)-1].Cmd; !slices.Equal(last, []string{"systemctl", "restart", "caddy"}) {
		t.Errorf("last step %q, want a restart", last)
	}
	// up to date already: a reload, as before
	f.Written[sys.CaddyFile] = Caddyfile(&config.Proxy{On: true}, nil)
	ch, _ = m.plan(ctx, q)
	if last := ch.steps[len(ch.steps)-1].Cmd; !slices.Equal(last, []string{"systemctl", "reload", "caddy"}) {
		t.Errorf("last step %q, want a reload", last)
	}
}

// The apps offered start with what they answer, not what their port number
// suggests (Frigate serves HTTPS on 8971); no answer keeps the guess. Off,
// they aren't asked.
func TestAppSchemes(t *testing.T) {
	ctx := context.Background()
	m, _ := rig(t, "ss-caddy.txt")
	m.Containers = func(context.Context) ([]App, []Holder) {
		return []App{{Label: "frigate · 8971", To: "127.0.0.1:8971"}, {Label: "plain · 8443", To: "https://127.0.0.1:8443"}, {Label: "starting · 9443", To: "https://127.0.0.1:9443"}, {Label: "jellyfin · 8096", To: "127.0.0.1:8096"}}, nil
	}
	var asked atomic.Int32
	m.Probe = func(_ context.Context, addr string) string {
		asked.Add(1)
		return map[string]string{"127.0.0.1:8971": "https", "127.0.0.1:8443": "http", "127.0.0.1:8096": "http"}[addr]
	}
	if _, err := m.Read(ctx); err != nil || asked.Load() != 0 {
		t.Fatalf("off: %v, asked %d times", err, asked.Load())
	}
	if err := m.Store.SaveProxy(&config.Proxy{On: true}); err != nil {
		t.Fatal(err)
	}
	want := []string{"https://127.0.0.1:8484", "https://127.0.0.1:8971", "127.0.0.1:8443", "https://127.0.0.1:9443", "127.0.0.1:8096"}
	st, err := m.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range st.Apps {
		got = append(got, a.To)
	}
	if !slices.Equal(got, want) {
		t.Errorf("apps: %v", got)
	}
}
