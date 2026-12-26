package wireguard

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

var el10 = platform.Info{ID: "almalinux", Family: platform.FamilyEL, Supported: true}

func rig(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", Commands: map[string]string{"systemctl is-active wg-quick@wg0": "inactive.txt"}, Files: map[string]string{}}
	return &Manager{Host: f, Platform: el10, Store: &config.Store{Dir: t.TempDir()}, Now: func() time.Time { return time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC) },
		FirewallZone: func(context.Context) string { return "public" }}, f
}

func TestKeys(t *testing.T) {
	priv, pub, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	if p, err := PublicOf(priv); err != nil || p != pub || len(priv) != 44 {
		t.Errorf("key pair: %s %s %v", priv, pub, err)
	}
}

func TestParseDump(t *testing.T) {
	b, _ := os.ReadFile("testdata/dump.txt")
	seen := parseDump(string(b))
	if len(seen) != 1 || !seen["UEVFUjE="].Equal(time.Unix(1797040000, 0).UTC()) {
		t.Errorf("seen = %v (a peer never seen has no time)", seen)
	}
}

// Setup: wg0.conf and the forwarding file are written before the job; the
// job only installs, starts and opens the port; no private key in any
// command, job step or the job's commands.
func TestSetup(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	q := Request{Action: "setup", Endpoint: "home.duckdns.org", ReachLAN: []string{"192.168.1.0/24"}}
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	for _, want := range []string{"~ /etc/sysctl.d/90-packrat-wireguard.conf", "sysctl -p /etc/sysctl.d/90-packrat-wireguard.conf", "~ /etc/wireguard/wg0.conf", "dnf install -y wireguard-tools nftables", "systemctl enable --now wg-quick@wg0", "firewall-cmd --permanent --zone=public --add-port=51820/udp"} {
		if !strings.Contains(all, want) {
			t.Errorf("plan lacks %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "PrivateKey") {
		t.Errorf("a key in the plan:\n%s", all)
	}
	ch, err := m.plan(ctx, q, false)
	if err != nil {
		t.Fatal(err)
	}
	if ch.plan.Revision != pl.Revision {
		t.Error("the plan and the change differ (new keys each time)")
	}
	for _, s := range ch.job {
		if strings.Contains(s.Text()+s.New, "PrivateKey") || s.Kind == "file" {
			t.Errorf("the job carries a file or a key: %+v", s)
		}
		if s.Kind == "unit" {
			if err := sys.AllowedWrite("systemd-run", sys.JobUnitArgs(sys.JobUnit(4, "s"), "x", s.Cmd)); err != nil {
				t.Error(err)
			}
		} else if err := sys.AllowedWrite(s.Cmd[0], s.Cmd[1:]); err != nil {
			t.Error(err)
		}
	}
	var conf string
	for _, s := range ch.steps {
		if s.Path == sys.WireGuardConf {
			conf = string(s.Data)
		}
		if s.Path != "" {
			if err := sys.AllowedFile(s.Path); err != nil {
				t.Error(err)
			}
		}
	}
	priv := ""
	for _, l := range strings.Split(conf, "\n") {
		if v, ok := strings.CutPrefix(l, "PrivateKey = "); ok {
			priv = v
		}
	}
	if pub, _ := PublicOf(priv); pub == "" || pub != ch.save.PublicKey || !strings.Contains(conf, "Address = 10.8.0.1/24") || !strings.Contains(conf, "ListenPort = 51820") || !strings.Contains(conf, "masquerade") {
		t.Errorf("wg0.conf:\n%s\nrecord %+v", conf, ch.save)
	}
	_ = f
}

// A device: the next free address, its public key in the server's config,
// its private key in the config handed back once and nowhere else.
func TestPeers(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	priv, pub, _ := NewKey()
	_ = m.Store.SaveWireGuard(&config.WireGuard{Port: 51820, Network: "10.8.0.0/24", ReachLAN: []string{"192.168.1.0/24"}, Endpoint: "home.duckdns.org", PublicKey: pub,
		Peers: []config.WGPeer{{Name: "alex-phone", Address: "10.8.0.2", PublicKey: "UEVFUjE="}}})
	f.Dir = t.TempDir()
	os.WriteFile(filepath.Join(f.Dir, "inactive.txt"), []byte("inactive\n"), 0o644)                       //nolint:errcheck
	os.WriteFile(filepath.Join(f.Dir, "wg0.conf"), []byte("[Interface]\nPrivateKey = "+priv+"\n"), 0o600) //nolint:errcheck
	f.Files[sys.WireGuardConf] = "wg0.conf"
	f.OK = []string{"systemctl reload"}
	q := Request{Action: "peer-add", Peer: "alex-desktop"}
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q, "admin")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := m.Store.WireGuard()
	if len(c.Peers) != 2 || c.Peers[1].Address != "10.8.0.3" {
		t.Fatalf("peers = %+v", c.Peers)
	}
	dpriv := ""
	for _, l := range strings.Split(res.PeerConfig, "\n") {
		if v, ok := strings.CutPrefix(l, "PrivateKey = "); ok {
			dpriv = v
		}
	}
	if p, _ := PublicOf(dpriv); p != c.Peers[1].PublicKey || !strings.Contains(res.PeerConfig, "Endpoint = home.duckdns.org:51820") ||
		!strings.Contains(res.PeerConfig, "AllowedIPs = 10.8.0.0/24, 192.168.1.0/24") || !strings.Contains(res.PeerConfig, "PublicKey = "+pub) {
		t.Errorf("client config:\n%s", res.PeerConfig)
	}
	written := f.Written[sys.WireGuardConf]
	if !strings.Contains(written, "AllowedIPs = 10.8.0.3/32") || strings.Contains(written, dpriv) || !strings.Contains(written, "PrivateKey = "+priv) {
		t.Errorf("wg0.conf:\n%s", written)
	}
	if strings.Contains(strings.Join(res.Log, "\n"), priv) {
		t.Error("a key in the log")
	}
	// remove: the server forgets it
	q = Request{Action: "peer-remove", Peer: "alex-phone"}
	pl, _ = m.PlanChange(ctx, q)
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
	if c, _ := m.Store.WireGuard(); len(c.Peers) != 1 || c.Peers[0].Name != "alex-desktop" {
		t.Errorf("after remove: %+v", c.Peers)
	}
}

// The web UI reads the config by these names (it showed blanks without).
func TestConfigJSON(t *testing.T) {
	b, _ := json.Marshal(Status{Config: &config.WireGuard{Endpoint: "e", Network: "n", Port: 1, ReachLAN: []string{"l"}, Peers: []config.WGPeer{}}})
	for _, k := range []string{`"endpoint":"e"`, `"network":"n"`, `"port":1`, `"reach_lan":["l"]`, `"peers":[]`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("%s lacks %s", b, k)
		}
	}
}

func TestUnmanagedAndPeerIdentity(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	f.Written = map[string]string{sys.WireGuardConf: "[Interface]\n# preexisting unmanaged\n"}
	_, e := m.plan(ctx, Request{Action: "setup", Endpoint: "home.example.org"}, false)
	if e == nil {
		t.Fatal("accepted unmanaged config")
	}
	m.Store.SaveWireGuard(&config.WireGuard{Port: 51820, Network: "10.8.0.0/24", Peers: []config.WGPeer{{Name: "one", Address: "10.8.0.2"}, {Name: "two", Address: "10.8.0.3"}}})
	var previous string
	for _, n := range []string{"one", "two"} {
		p, e := m.PlanChange(ctx, Request{Action: "peer-remove", Peer: n})
		if e != nil {
			t.Fatal(e)
		}
		if previous == p.Revision {
			t.Fatal("removing two different peers has the same revision")
		}
		previous = p.Revision
	}
}

func TestCleanupFailedInstall(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	if err := m.Store.SaveWireGuard(&config.WireGuard{Port: 51820, Network: "10.8.0.0/24"}); err != nil {
		t.Fatal(err)
	}
	f.OK = []string{"rm -f "}
	q := Request{Action: "remove"}
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q, "admin"); err != nil {
		t.Fatal(err)
	}
	if c, err := m.Store.WireGuard(); err != nil || c != nil {
		t.Fatalf("after removal: %+v %v", c, err)
	}
}

func TestRejectedPeerReload(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	priv, pub, _ := NewKey()
	c := &config.WireGuard{Port: 51820, Network: "10.8.0.0/24", Endpoint: "home.example.org", PublicKey: pub}
	if err := m.Store.SaveWireGuard(c); err != nil {
		t.Fatal(err)
	}
	old := serverConf(c, priv)
	f.Written = map[string]string{sys.WireGuardConf: old}
	cmd := "systemctl reload " + sys.WireGuardUnit
	f.Commands[cmd] = ""
	f.Exit = map[string]int{cmd: 1}
	q := Request{Action: "peer-add", Peer: "tablet"}
	p, err := m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = p.Revision
	if _, err := m.Apply(ctx, q, "admin"); err == nil {
		t.Fatal("failed reload succeeded")
	}
	saved, err := m.Store.WireGuard()
	if err != nil || len(saved.Peers) != 0 || f.Written[sys.WireGuardConf] != old {
		t.Fatal("rejected peer persisted")
	}
}

// #212: when a step after the claim fails, wg0.conf and the record are
// undone, so setting up again isn't refused.
func TestSetupStepFailsUnclaims(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	st, err := jobs.OpenStore(t.TempDir() + "/jobs.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m.Jobs = &jobs.Runner{Store: st}
	sysctl := "sysctl -p " + sys.WireGuardSysctl
	f.Commands[sysctl] = ""
	f.Exit = map[string]int{sysctl: 1}
	f.OK = []string{"rm -f "}
	q := Request{Action: "setup", Endpoint: "home.duckdns.org", ReachLAN: []string{"192.168.1.0/24"}}
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.Apply(ctx, q, "admin"); err == nil {
		t.Fatal("a failed step reported success")
	}
	if c, err := m.Store.WireGuard(); err != nil || c != nil {
		t.Errorf("record after the failure: %+v %v", c, err)
	}
	calls := strings.Join(f.Calls, "\n")
	for _, want := range []string{"rm -f " + sys.WireGuardConf, "rm -f " + sys.WireGuardSysctl} {
		if !strings.Contains(calls, want) {
			t.Errorf("didn't run %q:\n%s", want, calls)
		}
	}
	if act, _ := st.Active(); len(act) != 0 {
		t.Errorf("queued %+v", act)
	}
}
