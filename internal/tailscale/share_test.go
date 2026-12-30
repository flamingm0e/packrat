package tailscale

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/steps"
	"packrat/internal/sys"
)

const getCmd = "tailscale get --json"

func TestReadShare(t *testing.T) {
	m, f := rig(t, "status-shared.json")
	f.Commands[getCmd] = "get-shared.json"
	m.LAN = func() string { return "192.168.1.0/24" }
	st, err := m.Read(context.Background())
	if err != nil || st.Share == nil {
		t.Fatal(st, err)
	}
	if !slices.Equal(st.Share.Routes, []Route{{Network: "10.0.5.0/24", Unsure: true}, {Network: "192.168.1.0/24", Approved: true}}) || !st.Share.ExitNode || st.Share.ExitNodeApproved ||
		!strings.Contains(st.Share.Problem, "forwarding is off") || st.LAN != "192.168.1.0/24" {
		t.Errorf("share: %+v", st.Share)
	}
	// a Tailscale without `tailscale get`: unknown, and refused
	m, _ = rig(t, "status-running.json")
	if st, _ := m.Read(context.Background()); st.Share != nil {
		t.Errorf("share without get: %+v", st.Share)
	}
	if _, err := m.PlanChange(context.Background(), Request{Action: "share", ExitNode: true}); err == nil {
		t.Error("shared without knowing what's shared")
	}
}

// Tailscale's own server tells the NAS what's approved; Headscale may not.
func TestShareUnsure(t *testing.T) {
	g := getJSON{Routes: "192.168.1.0/24", ExitNode: true}
	for _, c := range []struct {
		allowed  []string
		official bool
		want     Route
	}{
		{nil, true, Route{Network: "192.168.1.0/24"}},
		{nil, false, Route{Network: "192.168.1.0/24", Unsure: true}},
		{[]string{"192.168.1.0/24"}, false, Route{Network: "192.168.1.0/24", Approved: true}},
	} {
		if sh := share(g, c.allowed, true, c.official, nil); sh.Routes[0] != c.want || !sh.ExitNodeApproved {
			t.Errorf("%+v: %+v", c, sh)
		}
	}
}

func TestShare(t *testing.T) {
	ctx := context.Background()
	m, f := rig(t, "status-running.json")
	f.Commands[getCmd] = "get.json"
	for _, bad := range []string{"192.168.1.5/24", "0.0.0.0/0", "::/0", "100.64.0.0/16", "nonsense", "127.0.0.0/8", "fe80::/64", "--ssh"} {
		if _, err := m.PlanChange(ctx, Request{Action: "share", Routes: []string{bad}}); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if _, err := m.PlanChange(ctx, Request{Action: "share"}); err == nil {
		t.Error("nothing to change, planned")
	}
	// IPv4 only: IPv6 forwarding stays as it is
	pl, err := m.PlanChange(ctx, Request{Action: "share", Routes: []string{"192.168.1.0/24"}})
	if err != nil || strings.Contains(pl.Commands[0], "ipv6") {
		t.Fatal(pl, err)
	}
	q := Request{Action: "share", Routes: []string{" 192.168.1.0/24", "10.0.5.0/24", "192.168.1.0/24"}, ExitNode: true}
	if pl, err = m.PlanChange(ctx, q); err != nil {
		t.Fatal(err)
	}
	set := "tailscale set --advertise-routes=10.0.5.0/24,192.168.1.0/24 --advertise-exit-node=true"
	sysctl := "sysctl -p " + sys.TailscaleSysctl
	if len(pl.Commands) != 3 || !strings.Contains(pl.Commands[0], "ipv6.conf.all.forwarding = 1") || pl.Commands[1] != sysctl || pl.Commands[2] != set {
		t.Errorf("commands: %q", pl.Commands)
	}
	f.Commands[sysctl], f.Commands[set] = "", ""
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.Written[sys.TailscaleSysctl], "net.ipv4.ip_forward = 1") {
		t.Errorf("written: %v", f.Written)
	}
	// shared some other way since the review: review again
	f.Commands[getCmd] = "get-shared.json"
	if _, err := m.Apply(ctx, Request{Action: "share", Routes: []string{"192.168.1.0/24"}, Revision: "x"}, "admin"); err == nil {
		t.Error("a stale plan applied")
	}
	// stop: forwarding's file goes too
	f.ModTimes[sys.TailscaleSysctl] = time.Time{}
	pl, err = m.PlanChange(ctx, Request{Action: "share"})
	if err != nil || !slices.Equal(pl.Commands, []string{"tailscale set --advertise-routes= --advertise-exit-node=false", "rm -f " + sys.TailscaleSysctl}) {
		t.Errorf("stop: %+v %v", pl, err)
	}
	for _, c := range append(slices.Clone(pl.run), m.runOf(t, q)...) {
		if c.Path != "" {
			if err := sys.AllowedFile(c.Path); err != nil {
				t.Error(err)
			}
		} else if err := sys.AllowedWrite(c.Cmd[0], c.Cmd[1:]); err != nil {
			t.Error(err)
		}
	}
}

// A share that fails leaves no forwarding behind.
func TestShareFails(t *testing.T) {
	ctx := context.Background()
	m, f := rig(t, "status-running.json")
	f.Commands[getCmd] = "get.json"
	set, rm := "tailscale set --advertise-routes= --advertise-exit-node=true", "rm -f "+sys.TailscaleSysctl
	f.Commands["sysctl -p "+sys.TailscaleSysctl], f.Commands[set], f.Commands[rm] = "", "", ""
	f.Exit = map[string]int{set: 1}
	q := Request{Action: "share", ExitNode: true}
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q, "admin"); err == nil || !slices.Contains(f.Calls, rm) {
		t.Errorf("%v, calls %q", err, f.Calls)
	}
}

// Connecting again keeps every setting: tailscale up refuses to run with
// some of them left out (the login server, what's shared).
func TestReconnect(t *testing.T) {
	ctx := context.Background()
	m, f := rig(t, "status-stopped.json")
	f.Commands[getCmd] = "get-shared.json"
	pl, err := m.PlanChange(ctx, Request{Action: "up"})
	if err != nil || !slices.Equal(pl.Commands, []string{"tailscale up"}) {
		t.Fatalf("%+v %v", pl, err)
	}
	m.Hostname = func() string { return "vault-02" }
	pl, _ = m.PlanChange(ctx, Request{Action: "up"})
	if !slices.Equal(pl.Commands, []string{"tailscale set --hostname=vault-02 --accept-dns=false", "tailscale up"}) {
		t.Errorf("renamed: %q", pl.Commands)
	}
	// signing in again: what's shared is given too
	pl, _ = m.PlanChange(ctx, Request{Action: "up", LoginServer: "https://hs.example.com"})
	if pl.Commands[0] != "tailscale up --hostname=vault-02 --accept-dns=false --login-server=https://hs.example.com --advertise-routes=10.0.5.0/24,192.168.1.0/24 --advertise-exit-node --timeout=15s" {
		t.Errorf("sign in: %q", pl.Commands)
	}
	if err := sys.AllowedWrite("tailscale", pl.run[0].Cmd[1:]); err != nil {
		t.Error(err)
	}
}

func TestSetAllowed(t *testing.T) {
	for _, a := range [][]string{{"set", "--ssh"}, {"set", "--advertise-routes=0.0.0.0/0", "--advertise-exit-node=false"}, {"set", "--advertise-routes=10.0.0.1/8", "--advertise-exit-node=false"},
		{"set", "--advertise-routes=", "--advertise-exit-node=true", "--ssh"}, {"up", "--ssh"}} {
		if sys.AllowedWrite("tailscale", a) == nil {
			t.Errorf("%q allowed", a)
		}
	}
}

func (m *Manager) runOf(t *testing.T, q Request) []steps.Step {
	t.Helper()
	pl, err := m.PlanChange(context.Background(), Request{Action: "share", Routes: q.Routes})
	if err != nil {
		t.Fatal(err)
	}
	return pl.run
}
