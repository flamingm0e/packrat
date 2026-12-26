package netbird

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/platform"
	"packrat/internal/sys"
)

var el10 = platform.Info{ID: "almalinux", Family: platform.FamilyEL, Supported: true}

// The fixtures are netbird 0.85.1's status --json on the dev VM, against
// a test management server (dev/vm/scenarios/netbird.sh).
func rig(status string) (*Manager, *sys.Fake) {
	f := &sys.Fake{Dir: "testdata", ModTimes: map[string]time.Time{"/usr/bin/netbird": {}},
		Commands: map[string]string{"systemctl is-active netbird": "active.txt", "netbird status --json": status},
		Files:    map[string]string{ProfileFile: "profile.json"}}
	return &Manager{Host: f, Platform: el10, Hostname: func() string { return "Vault-01.lan" }}, f
}

func TestRead(t *testing.T) {
	m, _ := rig("status-needslogin.json")
	st, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.Running || st.State != "NeedsLogin" || st.Hostname != "vault-01" || st.Version != "0.85.1" || st.Address != "" || st.LoginURL != "" || st.DNS || !st.UseRoutes {
		t.Errorf("needs login: %+v", st)
	}
	m, _ = rig("status-idle.json")
	if st, _ = m.Read(context.Background()); st.State != "Idle" || st.ManagementOK || st.Management != "http://192.168.122.213:8090" || len(st.Peers) != 0 {
		t.Errorf("idle: %+v", st)
	}
	m, _ = rig("status-connected.json")
	st, _ = m.Read(context.Background())
	if st.State != "Connected" || st.Address != "100.77.20.146/16" || st.FQDN != "vault-01.netbird.selfhosted" || !st.ManagementOK || !st.SignalOK ||
		st.Relays != 2 || st.RelaysAvailable != 2 || st.Connected != 1 || st.WireGuardPort == 0 {
		t.Errorf("connected: %+v", st)
	}
	// connected first, then by name; direct with its endpoint and latency
	var got []string
	for _, p := range st.Peers {
		got = append(got, fmt.Sprintf("%s %s %s %s %s %.2f %v", p.Name, p.Address, p.Status, p.Connection, p.Endpoint+p.Relay, p.LatencyMS, p.LastHandshake != nil))
	}
	want := []string{"laptop-82-57 100.77.82.57 Connected direct 172.17.0.4:51820 0.45 true", "laptop 100.77.43.198 Idle   0.00 false"}
	if !slices.Equal(got, want) {
		t.Errorf("peers:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Setting up and removing run as jobs, every step allowed in a job's
// unit; the repository differs per platform.
func TestSetupAndRemoveSteps(t *testing.T) {
	for _, p := range []platform.Info{el10, {ID: "fedora", Family: platform.FamilyEL, Supported: true}, {ID: "debian", Family: platform.FamilyDebian, Codename: "trixie", Supported: true}} {
		m, f := rig("status-connected.json")
		delete(f.ModTimes, "/usr/bin/netbird")
		m.Platform = p
		pl, err := m.PlanChange(context.Background(), Request{Action: "setup"})
		if err != nil {
			t.Fatalf("%s: %v", p.ID, err)
		}
		f.ModTimes["/usr/bin/netbird"] = time.Time{}
		st, _ := m.Read(context.Background())
		rm := m.removeSteps(st)
		if rm[0].Cmd[1] != "deregister" {
			t.Errorf("%s: a connected peer is deregistered first: %v", p.ID, rm[0].Cmd)
		}
		for _, s := range append(slices.Clone(pl.steps), rm...) {
			if s.Kind == "file" {
				if err := sys.AllowedFile(s.Dir); err != nil {
					t.Errorf("%s: %v", p.ID, err)
				}
				continue
			}
			args := sys.JobUnitArgs(sys.JobUnit(9, "step"), "test", s.Cmd)
			if err := sys.AllowedWrite("systemd-run", args); err != nil {
				t.Errorf("%s: %v", p.ID, err)
			}
		}
		first := map[string]string{"almalinux": "+ " + sys.NetBirdRepoFile, "fedora": "+ " + sys.NetBirdRepoFile,
			"debian": "curl -fsSL --proto =https --create-dirs -o " + sys.NetBirdKeyFile + " " + sys.NetBirdKeyURL}[p.ID]
		if !strings.HasPrefix(pl.Commands[0], first) || pl.Commands[len(pl.Commands)-1] != "systemctl enable --now netbird" {
			t.Errorf("%s: %q", p.ID, pl.Commands)
		}
	}
	// not signed in: nothing to deregister
	m, _ := rig("status-needslogin.json")
	st, _ := m.Read(context.Background())
	if c := m.removeSteps(st)[0].Cmd; c[0] != "systemctl" {
		t.Errorf("signed out: %v", c)
	}
}

// Connecting: the name, DNS off, routes on; a setup key on standard input
// only, never in the plan or the output; the link otherwise, noted while
// the sign-in waits.
func TestUp(t *testing.T) {
	m, f := rig("status-needslogin.json")
	ctx := context.Background()
	pl, err := m.PlanChange(ctx, Request{Action: "up", Management: "https://nb.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if pl.Commands[0] != "netbird up --hostname=vault-01 --management-url=https://nb.example.com --disable-dns --disable-client-routes=false --no-browser" || pl.Pkr != "pkr netbird up --management-url https://nb.example.com" {
		t.Errorf("up: %q %q", pl.Commands, pl.Pkr)
	}
	off := false
	if pl, _ = m.PlanChange(ctx, Request{Action: "up", DNS: true, UseRoutes: &off}); pl.Commands[0] != "netbird up --hostname=vault-01 --disable-dns=false --disable-client-routes --no-browser" {
		t.Errorf("dns on, routes off: %q", pl.Commands)
	}
	for _, bad := range []string{"ftp://nb.example.com", "https://nb.example.com/x", "https://u@nb.example.com", "nb.example.com"} {
		if _, err := m.PlanChange(ctx, Request{Action: "up", Management: bad}); err == nil {
			t.Errorf("management %q", bad)
		}
	}
	key := "F1A2B3C4-D5E6-4789-ABCD-0123456789AB"
	q := Request{Action: "up", SetupKey: key, Management: "https://nb.example.com"}
	pl, _ = m.PlanChange(ctx, q)
	if strings.Contains(strings.Join(pl.Commands, " ")+pl.Pkr, key) {
		t.Error("the setup key is in the plan")
	}
	up := "netbird " + strings.Join(sys.NetBirdUpArgs(sys.NetBirdUp{Hostname: "vault-01", Management: "https://nb.example.com", SetupKey: true}), " ")
	f.Commands[up] = "up-connected.txt"
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
	if f.Stdin[up] != key {
		t.Errorf("stdin %q", f.Stdin[up])
	}

	// the link: noted while NetBird waits for the sign-in
	link := "netbird up --hostname=vault-01 --disable-dns --disable-client-routes=false --no-browser"
	f.Commands[link] = "up-link.txt"
	q = Request{Action: "up"}
	pl, _ = m.PlanChange(ctx, q)
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q, "admin")
	if err != nil {
		t.Fatal(err)
	}
	// the fake's sign-in ends at once; a real one waits: hold it open
	m.mu.Lock()
	m.login = &login{url: "http://192.168.122.213:8090/oauth2/device?user_code=XHZD-JWFH", started: time.Now(), cancel: func() {}, done: make(chan struct{})}
	m.mu.Unlock()
	st, _ := m.Read(ctx)
	if res.Status == nil || st.LoginURL != "http://192.168.122.213:8090/oauth2/device?user_code=XHZD-JWFH" || st.LoginStarted == nil {
		t.Errorf("link: %+v", st)
	}

	for _, ok := range [][]string{sys.NetBirdUpArgs(sys.NetBirdUp{Hostname: "vault-01", Management: "http://10.0.0.5:8090", DNS: true, NoRoutes: true, Link: true}), {"down"}} {
		if err := sys.AllowedWrite("netbird", ok); err != nil {
			t.Error(err)
		}
	}
	for _, bad := range [][]string{{"up", "--hostname=vault-01", "--allow-server-ssh"}, {"up", "--hostname=vault-01", "--setup-key=abc"}, {"up", "--hostname=vault-01", "--no-browser", "--disable-dns"}, {"deregister"}} {
		if sys.AllowedWrite("netbird", bad) == nil {
			t.Errorf("allowed: %v", bad)
		}
	}
}

func TestDownAndRefusals(t *testing.T) {
	m, _ := rig("status-connected.json")
	ctx := context.Background()
	if _, err := m.PlanChange(ctx, Request{Action: "up"}); err == nil {
		t.Error("up while connected")
	}
	pl, err := m.PlanChange(ctx, Request{Action: "down"})
	if err != nil || pl.Commands[0] != "netbird down" {
		t.Errorf("down: %v %v", pl, err)
	}
	if _, err := m.Apply(ctx, Request{Action: "down", Revision: "stale"}, "admin"); err == nil || !strings.Contains(err.Error(), "review") {
		t.Errorf("stale: %v", err)
	}
	m, _ = rig("status-idle.json")
	if _, err := m.PlanChange(ctx, Request{Action: "down"}); err == nil {
		t.Error("down while idle")
	}
	m.Platform = platform.Info{ID: "arch", Supported: false}
	if _, err := m.PlanChange(ctx, Request{Action: "setup"}); err == nil {
		t.Error("an unsupported platform")
	}
}

type waitingHost struct {
	Host
	stopped chan struct{}
}

func (h waitingHost) Stream(ctx context.Context, _ io.Reader, _ io.Writer, _ string, _ ...string) error {
	<-ctx.Done()
	close(h.stopped)
	return ctx.Err()
}
func TestLoginTimeoutCancelsAttempt(t *testing.T) {
	m, f := rig("status-needslogin.json")
	stopped := make(chan struct{})
	m.Host = waitingHost{f, stopped}
	if _, err := m.startLogin(nil, time.Millisecond); err == nil {
		t.Fatal("expected timeout")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("login still running")
	}
	if m.login != nil {
		t.Fatal("expired login retained")
	}
}
func TestReconnectRestoresSettings(t *testing.T) {
	m, _ := rig("status-idle.json")
	pl, err := m.PlanChange(t.Context(), Request{Action: "up", DNS: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pl.run, "--disable-dns=false") || !slices.Contains(pl.run, "--disable-client-routes=false") {
		t.Fatal(pl.run)
	}
	if err := sys.AllowedWrite("netbird", pl.run); err != nil {
		t.Fatal(err)
	}
}
