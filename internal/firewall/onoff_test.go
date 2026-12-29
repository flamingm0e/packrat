package firewall

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/sys"
)

func smbWant() map[string]string {
	return Want(config.Shares{Shares: []config.Share{{Name: "a", SMB: config.SMBShare{On: true}}}}, nil, config.Computers{})
}

// richFake: firewalld running in public, with rich rules listed (none).
func richFake() *sys.Fake {
	f := fake()
	for _, k := range []string{"firewall-cmd --zone=public --list-rich-rules", "firewall-cmd --permanent --zone=public --list-rich-rules"} {
		f.Commands[k] = "empty.txt"
	}
	f.Commands["ip -j addr show"] = "ip-addr.json"
	return f
}

// LAN only (owner, 2026-12-11): SMB moves from the service for everyone
// (Packrat's rule) to a rich rule per network; the record keeps the
// setting; SSH is left alone.
func TestLANOnly(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	f := richFake()
	f.Commands["firewall-cmd --list-services"] = "services-samba.txt"
	f.Commands["firewall-cmd --zone=public --list-services"] = "services-samba.txt"
	f.Commands["firewall-cmd --permanent --zone=public --list-services"] = "services-samba.txt"
	_ = store.SaveFirewall(config.Firewall{Rules: []config.FirewallRule{{Service: "samba", Zone: "public", Runtime: true, Permanent: true}}})
	on := true
	c, err := PlanChange(ctx, f, el, store, smbWant(), Env{}, Request{Action: "set", LANOnly: &on, Networks: []string{"192.168.1.0/24"}})
	if err != nil {
		t.Fatal(err)
	}
	rr := sys.RichRule("192.168.1.0/24", "samba")
	want := []string{
		"firewall-cmd --zone=public --add-rich-rule=" + rr,
		"firewall-cmd --permanent --zone=public --add-rich-rule=" + rr,
		"firewall-cmd --zone=public --remove-service=samba",
		"firewall-cmd --permanent --zone=public --remove-service=samba",
	}
	if !slices.Equal(c.Commands, want) {
		t.Fatalf("commands:\n%s", strings.Join(c.Commands, "\n"))
	}
	if c.Pkr != "pkr firewall set --lan-only 192.168.1.0/24" || len(c.Warnings) != 0 {
		t.Errorf("pkr %q, warnings %q", c.Pkr, c.Warnings)
	}
	if _, err := PlanChange(ctx, f, el, store, smbWant(), Env{}, Request{Action: "set", LANOnly: &on, Networks: []string{"192.168.1.7/24"}}); err == nil || !strings.Contains(err.Error(), "write the network, 192.168.1.0/24") {
		t.Errorf("an address, not a network: %v", err)
	}
	if _, err := PlanChange(ctx, f, el, store, smbWant(), Env{}, Request{Action: "set", LANOnly: &on}); err == nil {
		t.Error("LAN only with no network")
	}
	// after: the record, and the rule shows as open
	if err := c.fw.Save(store); err != nil {
		t.Fatal(err)
	}
	rec, _ := store.Firewall()
	if !rec.LANOnly || !slices.Equal(rec.Networks, []string{"192.168.1.0/24"}) ||
		!slices.Equal(rec.Rules, []config.FirewallRule{{Service: "samba", Zone: "public", Source: "192.168.1.0/24", Runtime: true, Permanent: true}}) {
		t.Errorf("record = %+v", rec)
	}
	f.Commands["firewall-cmd --zone=public --list-rich-rules"] = "rich-samba.txt"
	f.Commands["firewall-cmd --permanent --zone=public --list-rich-rules"] = "rich-samba.txt"
	f.Commands["firewall-cmd --list-services"] = "services.txt"
	f.Commands["firewall-cmd --zone=public --list-services"] = "services.txt"
	f.Commands["firewall-cmd --permanent --zone=public --list-services"] = "services.txt"
	st, err := Read(ctx, f, el, store, smbWant())
	if err != nil {
		t.Fatal(err)
	}
	if !st.LANOnly || len(st.Needs) != 1 || !st.Needs[0].Open {
		t.Errorf("status = %+v", st)
	}
	if !slices.Equal(st.Local, []LocalNet{{"192.168.1.0/24", "eth0"}, {"192.168.50.0/24", "bond0"}, {TailscaleNet4, "Tailscale"}, {TailscaleNet6, "Tailscale"}}) {
		t.Errorf("local networks = %+v (lo and docker0 left out; Tailscale's ranges)", st.Local)
	}
	// a share plan now keeps it as it is
	pl, _ := MakePlan(ctx, f, el, store, smbWant())
	if len(pl.Steps) != 0 {
		t.Errorf("a later plan changes it: %q", cmds(pl))
	}
}

// Someone else allows samba for everyone: LAN only can't hold, Packrat
// leaves the rule and says so.
func TestLANOnlyOthersRule(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	f := richFake()
	for _, k := range []string{"firewall-cmd --list-services", "firewall-cmd --zone=public --list-services", "firewall-cmd --permanent --zone=public --list-services"} {
		f.Commands[k] = "services-samba.txt"
	}
	on := true
	c, err := PlanChange(ctx, f, el, store, smbWant(), Env{}, Request{Action: "set", LANOnly: &on, Networks: []string{"192.168.1.0/24"}})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(c.Commands, func(s string) bool { return strings.Contains(s, "--remove-service=samba") }) || len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "not by Packrat") {
		t.Errorf("commands %q, warnings %q", c.Commands, c.Warnings)
	}
}

// Turning on (EL, firewalld installed but off): the rollback is armed
// before firewalld starts; SSH, the web UI's port and SMB are allowed,
// SMB from the LAN only when that's asked; applying records the deadline.
func TestTurnOn(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	f := richFake()
	f.Commands["systemctl is-active firewalld"] = "inactive.txt"
	on := true
	c, err := PlanChange(ctx, f, el, store, smbWant(), Env{WebPort: 8484}, Request{Action: "on", LANOnly: &on, Networks: []string{"192.168.1.0/24"}})
	if err != nil {
		t.Fatal(err)
	}
	rr := sys.RichRule("192.168.1.0/24", "samba")
	want := []string{
		"systemd-run --unit=packrat-firewall-rollback --on-active=60s --timer-property=AccuracySec=1s --description=Packrat: turn the firewall off again unless the change is kept systemctl disable --now firewalld",
		"systemctl enable --now firewalld",
		"firewall-cmd --zone=public --add-service=ssh", "firewall-cmd --permanent --zone=public --add-service=ssh",
		"firewall-cmd --zone=public --add-port=8484/tcp", "firewall-cmd --permanent --zone=public --add-port=8484/tcp",
		"firewall-cmd --zone=public --add-rich-rule=" + rr, "firewall-cmd --permanent --zone=public --add-rich-rule=" + rr,
	}
	if !slices.Equal(c.Commands, want) {
		t.Fatalf("commands:\n%s", strings.Join(c.Commands, "\n"))
	}
	for _, cmd := range c.steps {
		if err := sys.AllowedWrite(cmd.Cmd[0], cmd.Cmd[1:]); err != nil {
			t.Errorf("not allowed: %v", err)
		}
	}
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	f.OK = []string{"systemd-run ", "systemctl enable", "firewall-cmd --"}
	res, err := Apply(ctx, f, f, el, store, smbWant(), Env{WebPort: 8484}, Request{Action: "on", LANOnly: &on, Networks: []string{"192.168.1.0/24"}, Revision: c.Revision}, now)
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	rec, _ := store.Firewall()
	if !rec.RollbackUntil.Equal(now.Add(60*time.Second)) || !rec.LANOnly || len(rec.Rules) != 1 || rec.Rules[0].Source != "192.168.1.0/24" {
		t.Errorf("record = %+v", rec)
	}
	// while the timer runs it shows; keep stops it and clears the deadline
	f.Commands["systemctl is-active firewalld"] = "active.txt"
	f.Commands["systemctl is-active packrat-firewall-rollback.timer"] = "active.txt"
	st, _ := Read(ctx, f, el, store, smbWant())
	if st.Rollback == nil || !st.Rollback.Equal(now.Add(60*time.Second)) || st.CanTurnOn {
		t.Errorf("status = %+v", st)
	}
	k, err := PlanChange(ctx, f, el, store, smbWant(), Env{}, Request{Action: "keep"})
	if err != nil || !slices.Equal(k.Commands, []string{"systemctl stop packrat-firewall-rollback.timer"}) {
		t.Fatalf("keep: %v %+v", err, k)
	}
	f.OK = append(f.OK, "systemctl stop")
	if res, err := Apply(ctx, f, f, el, store, smbWant(), Env{}, Request{Action: "keep", Revision: k.Revision}, now); err != nil || !res.OK {
		t.Fatalf("keep: %v %+v", err, res)
	}
	if rec, _ := store.Firewall(); !rec.RollbackUntil.IsZero() {
		t.Error("kept, but the deadline stays")
	}
	// a stale revision is refused
	if _, err := Apply(ctx, f, f, el, store, smbWant(), Env{}, Request{Action: "off", Revision: "old"}, now); err == nil {
		t.Error("a stale revision applied")
	}
}

// Debian without a firewall: firewalld is installed first; the rollback
// is armed after the install (which can take longer than it waits).
func TestTurnOnDebianInstalls(t *testing.T) {
	ctx := context.Background()
	f := richFake()
	delete(f.ModTimes, "/usr/bin/firewall-cmd")
	f.Commands["ufw status verbose"] = "ufw-inactive.txt"
	deb := platform.Info{Family: platform.FamilyDebian}
	c, err := PlanChange(ctx, f, deb, &config.Store{Dir: t.TempDir()}, map[string]string{}, Env{WebPort: 8484}, Request{Action: "on"})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Commands) < 5 || c.Commands[0] != "systemctl mask --runtime firewalld.service" || c.Commands[3] != "systemctl unmask --runtime firewalld.service" || c.Commands[4] != "systemctl enable --now firewalld" || c.Commands[1] != "env DEBIAN_FRONTEND=noninteractive apt-get install -y firewalld" || !strings.HasPrefix(c.Commands[2], "systemd-run --unit=packrat-firewall-rollback") {
		t.Errorf("commands:\n%s", strings.Join(c.Commands, "\n"))
	}
}

func TestReEnableLANOnly(t *testing.T) {
	f := richFake()
	f.Commands["systemctl is-active firewalld"] = "inactive.txt"
	st := &config.Store{Dir: t.TempDir()}
	st.SaveFirewall(config.Firewall{Rules: []config.FirewallRule{{Service: "samba", Zone: "public", Runtime: true, Permanent: true}}})
	yes := true
	c, e := PlanChange(context.Background(), f, el, st, smbWant(), Env{}, Request{Action: "on", LANOnly: &yes, Networks: []string{"192.168.1.0/24"}})
	if e != nil {
		t.Fatal(e)
	}

	if len(c.fw.Rules) != 1 || c.fw.Rules[0].Source == "" || !slices.Contains(c.Commands, "firewall-cmd --permanent --zone=public --remove-service=samba") || !slices.Contains(c.Commands, "firewall-cmd --zone=public --remove-service=samba") {
		t.Fatalf("rules=%v commands=%v", c.fw.Rules, c.Commands)
	}
}

func TestDebianTimerFailure(t *testing.T) {
	f := richFake()
	delete(f.ModTimes, "/usr/bin/firewall-cmd")
	f.Commands["ufw status verbose"] = "ufw-inactive.txt"
	f.OK = []string{"systemctl mask ", "systemctl unmask ", "env DEBIAN_FRONTEND="}
	p := platform.Info{Family: platform.FamilyDebian}
	st := &config.Store{Dir: t.TempDir()}
	q := Request{Action: "on"}
	ctx := context.Background()
	c, err := PlanChange(ctx, f, p, st, nil, Env{}, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = c.Revision
	res, err := Apply(ctx, f, f, p, st, nil, Env{}, q, time.Now())
	if err != nil || res.OK || !strings.Contains(res.Error, "systemd-run") || slices.Contains(f.Calls, "systemctl enable --now firewalld") || !slices.Contains(f.Calls, "systemctl unmask --runtime firewalld.service") {
		t.Fatalf("timer failure: %v %+v %v", err, res, f.Calls)
	}
}

func TestReEnableLeavesExternalRules(t *testing.T) {
	f := richFake()
	f.Commands["systemctl is-active firewalld"] = "inactive.txt"
	f.Commands["firewall-cmd --permanent --zone=public --list-services"] = "services-samba.txt"
	f.OK = []string{"systemd-run ", "systemctl enable", "firewall-cmd --"}
	st := &config.Store{Dir: t.TempDir()}
	q := Request{Action: "on"}
	ctx := context.Background()
	c, err := PlanChange(ctx, f, el, st, smbWant(), Env{}, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = c.Revision
	res, err := Apply(ctx, f, f, el, st, smbWant(), Env{}, q, time.Now())
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	rec, err := st.Firewall()
	if err != nil || len(rec.Rules) != 0 {
		t.Fatalf("claimed external rules: %v %+v", err, rec)
	}
}

// #214: a turn-on that fails after firewalld starts is turned off at once,
// and nothing waits to be kept.
func TestFailedTurnOnRollsBack(t *testing.T) {
	ctx := context.Background()
	store := &config.Store{Dir: t.TempDir()}
	f := richFake()
	f.Commands["systemctl is-active firewalld"] = "inactive.txt"
	q := Request{Action: "on"}
	c, err := PlanChange(ctx, f, el, store, smbWant(), Env{WebPort: 8484}, q)
	if err != nil {
		t.Fatal(err)
	}
	port := "firewall-cmd --zone=public --add-port=8484/tcp"
	f.Commands[port] = ""
	f.Exit = map[string]int{port: 1}
	f.OK = []string{"systemd-run ", "systemctl enable", "systemctl disable", "systemctl stop", "firewall-cmd --"}
	q.Revision = c.Revision
	res, err := Apply(ctx, f, f, el, store, smbWant(), Env{WebPort: 8484}, q, time.Now())
	if err != nil || res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	calls := strings.Join(f.Calls, "\n")
	if !strings.Contains(calls, "systemctl disable --now firewalld") || !strings.Contains(calls, "systemctl stop packrat-firewall-rollback.timer") {
		t.Errorf("not rolled back:\n%s", calls)
	}
	if rec, _ := store.Firewall(); !rec.RollbackUntil.IsZero() {
		t.Error("a failed turn-on waits to be kept")
	}
	f.Commands["systemctl is-active packrat-firewall-rollback.timer"] = "inactive.txt"
	if _, err := PlanChange(ctx, f, el, store, smbWant(), Env{}, Request{Action: "keep"}); err == nil {
		t.Error("keep offered after a failed turn-on")
	}
}

func TestEarlyTurnOnFailures(t *testing.T) {
	for _, cmd := range []string{"systemctl enable --now firewalld", "firewall-cmd --permanent --zone=public --list-services"} {
		ctx := context.Background()
		st := &config.Store{Dir: t.TempDir()}
		f := richFake()
		f.Commands["systemctl is-active firewalld"] = "inactive.txt"
		f.Commands[cmd] = ""
		f.Exit = map[string]int{cmd: 1}
		f.OK = []string{"systemd-run ", "systemctl enable", "systemctl disable", "systemctl stop", "firewall-cmd --"}
		q := Request{Action: "on"}
		c, err := PlanChange(ctx, f, el, st, smbWant(), Env{}, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Revision = c.Revision
		res, err := Apply(ctx, f, f, el, st, smbWant(), Env{}, q, time.Now())
		if err != nil || res.OK || !slices.Contains(f.Calls, "systemctl disable --now firewalld") {
			t.Errorf("no immediate rollback for %s: %v", cmd, err)
		}
	}
}

func TestFirewallCoversManagedTunnels(t *testing.T) {
	st := &config.Store{Dir: t.TempDir()}
	if err := st.SaveWGConnections([]config.WGConnection{{Name: "site", Interface: "wg1", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	f := richFake()
	f.Commands["systemctl is-active firewalld"] = "inactive.txt"
	p, err := PlanChange(context.Background(), f, el, st, nil, Env{}, Request{Action: "on"})
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"", "--permanent "} {
		if !slices.Contains(p.Commands, "firewall-cmd "+prefix+"--zone=drop --add-interface=wg1") {
			t.Errorf("missing %sdrop rule", prefix)
		}
	}
}
