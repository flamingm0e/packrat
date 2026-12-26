package tailscale

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

var el10 = platform.Info{ID: "almalinux", Family: platform.FamilyEL, Supported: true}

func rig(t *testing.T, status string) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", ModTimes: map[string]time.Time{"/usr/bin/tailscale": {}},
		Commands: map[string]string{"systemctl is-active tailscaled": "active.txt", "tailscale status --json": status}}
	return &Manager{Host: f, Platform: el10, Store: &config.Store{Dir: t.TempDir()}, Hostname: func() string { return "Vault-01.lan" }}, f
}

func TestRead(t *testing.T) {
	m, _ := rig(t, "status-needslogin.json")
	st, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.Running || st.State != "NeedsLogin" || st.AuthURL != "https://login.tailscale.com/a/0123456789abcdef" || st.Hostname != "vault-01" || !slices.Equal(st.Health, []string{"You are logged out."}) {
		t.Errorf("needs login: %+v", st)
	}
	m, _ = rig(t, "status-running.json")
	st, _ = m.Read(context.Background())
	if st.State != "Running" || !slices.Equal(st.Addresses, []string{"100.101.102.103", "fd7a:115c:a1e0::1"}) || st.DNSName != "vault-dev.tail1b2c3.ts.net" ||
		st.Tailnet != "owner@example.com" || st.Devices != 3 || st.Online != 2 || st.Version != "1.106.5" {
		t.Errorf("running: %+v", st)
	}
	// the peers: online first, then by name; direct, relay, idle
	var got []string
	for _, p := range st.Peers {
		ls := ""
		if p.LastSeen != nil {
			ls = p.LastSeen.Format("2006-01-02")
		}
		got = append(got, fmt.Sprintf("%s %s %s %v %s %s %s %v %v", p.Name, p.OS, strings.Join(p.Addresses, ","), p.Online, ls, p.Connection, p.Endpoint+p.Relay, p.ExitNode, p.Routes))
	}
	want := []string{
		"laptop macOS 100.101.102.111 true  relay dfw false []",
		"phone iOS 100.101.102.110,fd7a:115c:a1e0::a true  direct 192.0.2.44:41641 false []",
		"cabin-router linux 100.101.102.112 false 2026-12-10 idle den true [192.168.50.0/24]",
	}
	if !slices.Equal(got, want) {
		t.Errorf("peers:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Setting up and removing run as jobs, every step allowed in a job's unit;
// the repository differs per platform.
func TestSetupAndRemoveSteps(t *testing.T) {
	for _, p := range []platform.Info{el10, {ID: "fedora", Family: platform.FamilyEL, Supported: true}, {ID: "debian", Family: platform.FamilyDebian, Codename: "trixie", Supported: true}} {
		m, f := rig(t, "status-needslogin.json")
		delete(f.ModTimes, "/usr/bin/tailscale")
		m.Platform = p
		pl, err := m.PlanChange(context.Background(), Request{Action: "setup"})
		if err != nil {
			t.Fatalf("%s: %v", p.ID, err)
		}
		all := append(slices.Clone(pl.steps), m.removeSteps()...)
		for _, s := range all {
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
		repo := map[string]string{"almalinux": "dnf config-manager --add-repo " + sys.TailscaleRepoEL,
			"fedora": "dnf config-manager addrepo --overwrite --from-repofile=" + sys.TailscaleRepoFedora,
			"debian": "curl -fsSL --proto =https --create-dirs -o " + sys.TailscaleKeyFile + " https://pkgs.tailscale.com/stable/debian/trixie.noarmor.gpg"}[p.ID]
		if pl.Commands[0] != repo || pl.Commands[len(pl.Commands)-1] != "systemctl enable --now tailscaled" {
			t.Errorf("%s: %q", p.ID, pl.Commands)
		}
	}
}

// Signing in: the name, no DNS takeover, the timeout; a login server;
// an auth key on standard input only, never in the output.
func TestUp(t *testing.T) {
	m, f := rig(t, "status-needslogin.json")
	ctx := context.Background()
	pl, err := m.PlanChange(ctx, Request{Action: "up", LoginServer: "https://hs.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if pl.Commands[0] != "tailscale up --hostname=vault-01 --accept-dns=false --login-server=https://hs.example.com --timeout=15s" {
		t.Errorf("up: %q", pl.Commands)
	}
	if _, err := m.PlanChange(ctx, Request{Action: "up", LoginServer: "http://hs.example.com"}); err == nil {
		t.Error("an http login server")
	}
	key := "tskey-auth-kAbC123-secret"
	q := Request{Action: "up", AuthKey: key}
	pl, _ = m.PlanChange(ctx, q)
	if strings.Contains(strings.Join(pl.Commands, " "), key) {
		t.Error("the auth key is in the plan")
	}
	up := "tailscale " + strings.Join(sys.TailscaleUpArgs("vault-01", "", true, nil, false), " ")
	f.Commands[up], f.Exit = "empty.txt", map[string]int{up: 1} // times out while it signs in
	f.Stderr = map[string]string{up: `timeout waiting for Tailscale service to enter a Running state; check health with "tailscale status"`}
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if f.Stdin[up] != key || res.Status.State != "NeedsLogin" {
		t.Errorf("stdin %q, status %+v", f.Stdin[up], res.Status)
	}
	if err := sys.AllowedWrite("tailscale", sys.TailscaleUpArgs("vault-01", "https://hs.example.com", true, nil, false)); err != nil {
		t.Error(err)
	}
	if sys.AllowedWrite("tailscale", []string{"up", "--hostname=vault-01", "--ssh"}) == nil {
		t.Error("another up allowed")
	}
}

func TestRunningAfterFailedChange(t *testing.T) {
	m, f := rig(t, "status-running.json")
	ctx := context.Background()
	q := Request{Action: "up", LoginServer: "https://another.example.org"}
	p, e := m.PlanChange(ctx, q)
	if e != nil {
		t.Fatal(e)
	}
	cmd := "tailscale " + strings.Join(p.run[0].Cmd[1:], " ")
	f.Commands[cmd] = "empty.txt"
	f.Exit = map[string]int{cmd: 1}
	f.Stderr = map[string]string{cmd: "server change failed"}
	q.Revision = p.Revision
	if _, err := m.Apply(ctx, q, "admin"); err == nil {
		t.Fatal("failed change treated as a successful sign-in")
	}
}
