package zerotier

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/platform"
	"packrat/internal/sys"
)

var el10 = platform.Info{ID: "almalinux", Family: platform.FamilyEL, Supported: true}

func rig(t *testing.T, networks string) (*Manager, *sys.Fake) {
	t.Helper()
	f := &sys.Fake{Dir: "testdata", ModTimes: map[string]time.Time{"/usr/sbin/zerotier-one": {}},
		Commands: map[string]string{"systemctl is-active zerotier-one": "active.txt", "zerotier-cli -j info": "info.json",
			"zerotier-cli -j listnetworks": networks, "zerotier-cli -j peers": "peers.json", "ip -j addr show": "ip-addr.json"}}
	return &Manager{Host: f, Platform: el10}, f
}

func TestRead(t *testing.T) {
	m, _ := rig(t, "networks.json")
	st, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.Running || !st.Online || st.NodeID != "6e515186fb" || st.Version != "1.16.2" || st.Port != 9993 || len(st.Networks) != 1 {
		t.Fatalf("status: %+v", st)
	}
	n := st.Networks[0]
	if n.ID != "6e515186fb1ff4de" || n.Name != "home-mesh" || n.Status != "OK" || n.Interface != "zt5cve44rf" || !slices.Equal(n.Addresses, []string{"10.147.17.28/24"}) ||
		!n.UseRoutes || n.UseDNS || len(n.Routes) != 2 || n.Routes[1] != (Route{Target: "192.168.50.0/24", Via: "10.147.17.1"}) {
		t.Errorf("network: %+v", n)
	}
	// its route to 192.168.50.0/24 is eth0's own network in ip-addr.json
	if len(n.Warnings) != 1 || !strings.Contains(n.Warnings[0], "192.168.50.0/24 overlaps eth0's network 192.168.50.0/24") {
		t.Errorf("warnings: %q", n.Warnings)
	}
	// leaf peers only (the root servers left out): direct first, by the
	// preferred live path; no path is relayed
	var got []string
	for _, p := range st.Peers {
		got = append(got, fmt.Sprintf("%s %s %s %d %s", p.Node, p.Path, p.Endpoint, p.LatencyMS, p.Version))
	}
	want := []string{"3b1f0e7d22 direct 198.51.100.20/41271 28 1.16.2", "a84ac5c10a direct 192.168.122.51/9993 2 1.16.2", "e7720ab3c8 relay  -1 "}
	if !slices.Equal(got, want) {
		t.Errorf("peers:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	m, _ = rig(t, "networks-denied.json")
	st, _ = m.Read(context.Background())
	if st.Networks[0].Status != "ACCESS_DENIED" || st.Networks[0].Name != "" || len(st.Networks[0].Warnings) != 0 {
		t.Errorf("denied: %+v", st.Networks[0])
	}
}

// Setting up and removing run as jobs, every step allowed in a job's unit;
// EL10 uses ZeroTier's el/9 packages.
func TestSetupAndRemoveSteps(t *testing.T) {
	for _, p := range []platform.Info{el10, {ID: "fedora", Family: platform.FamilyEL, Supported: true}, {ID: "debian", Family: platform.FamilyDebian, Codename: "trixie", Supported: true}} {
		m, f := rig(t, "networks.json")
		delete(f.ModTimes, "/usr/sbin/zerotier-one")
		m.Platform = p
		pl, err := m.PlanChange(context.Background(), Request{Action: "setup", Network: "8056C2E21C000001"})
		if err != nil {
			t.Fatalf("%s: %v", p.ID, err)
		}
		f.ModTimes["/usr/sbin/zerotier-one"] = time.Time{}
		st, _ := m.Read(context.Background())
		all := append(slices.Clone(pl.steps), m.removeSteps(st)...)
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
		first := map[string]string{"almalinux": "baseurl=https://download.zerotier.com/redhat/el/9\n", "fedora": "baseurl=https://download.zerotier.com/redhat/fc/$releasever\n",
			"debian": "curl -fsSL --proto =https --create-dirs -o " + sys.ZeroTierKeyFile + " " + sys.ZeroTierKeyURL}[p.ID]
		if !strings.Contains(pl.Commands[0], first) || pl.Commands[len(pl.Commands)-1] != "systemctl enable --now zerotier-one" {
			t.Errorf("%s: %q", p.ID, pl.Commands)
		}
		if len(pl.Then) != 5 || pl.Then[0] != "zerotier-cli join 8056c2e21c000001" || pl.Then[1] != "zerotier-cli set 8056c2e21c000001 allowManaged=1" || pl.Pkr != "pkr zerotier setup --join 8056c2e21c000001 --wait" {
			t.Errorf("%s then: %q %q", p.ID, pl.Then, pl.Pkr)
		}
		// #334: the reviewed settings go with the equivalent command
		off := false
		delete(f.ModTimes, "/usr/sbin/zerotier-one")
		if pl, err := m.PlanChange(context.Background(), Request{Action: "setup", Network: "8056c2e21c000001", Routes: &off, DNS: true}); err != nil || pl.Pkr != "pkr zerotier setup --join 8056c2e21c000001 --wait --use-routes off --use-dns on" {
			t.Errorf("%s pkr: %+v %v", p.ID, pl, err)
		}
		if p.ID == "debian" && !strings.Contains(strings.Join(pl.Commands, "\n"), "deb [signed-by="+sys.ZeroTierKeyFile+"] https://download.zerotier.com/debian/trixie trixie main") {
			t.Errorf("debian sources: %q", pl.Commands)
		}
	}
}

// Joining runs join and the settings, then reads the state again; a bad
// ID, a network joined already or one not joined is refused.
func TestJoinSetLeave(t *testing.T) {
	m, f := rig(t, "networks.json")
	ctx := context.Background()
	off := false
	q := Request{Action: "join", Network: "1c33c1ced0a8b2f4", Routes: &off, DNS: true}
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"zerotier-cli join 1c33c1ced0a8b2f4", "zerotier-cli set 1c33c1ced0a8b2f4 allowManaged=0", "zerotier-cli set 1c33c1ced0a8b2f4 allowDNS=1",
		"zerotier-cli set 1c33c1ced0a8b2f4 allowGlobal=0", "zerotier-cli set 1c33c1ced0a8b2f4 allowDefault=0"}
	if !slices.Equal(pl.Commands, want) || pl.Pkr != "pkr zerotier join 1c33c1ced0a8b2f4 --use-routes off --use-dns on" {
		t.Errorf("join: %q %q", pl.Commands, pl.Pkr)
	}
	for _, c := range want {
		f.Commands[c] = "empty.txt"
	}
	if _, err := m.Apply(ctx, q, "admin"); err == nil {
		t.Error("applied without the reviewed revision")
	}
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q, "admin")
	if err != nil || res.Status == nil {
		t.Fatal(res, err)
	}
	for _, c := range want {
		if !slices.Contains(f.Calls, c) {
			t.Errorf("not run: %s", c)
		}
	}
	for _, bad := range []Request{{Action: "join", Network: "6e515186fb1ff4de"}, {Action: "join", Network: "nope"}, {Action: "set", Network: "1c33c1ced0a8b2f4"}, {Action: "leave", Network: "1c33c1ced0a8b2f4"}, {Action: "setup"}} {
		if _, err := m.PlanChange(ctx, bad); err == nil {
			t.Errorf("allowed: %+v", bad)
		}
	}
	pl, err = m.PlanChange(ctx, Request{Action: "leave", Network: "6e515186fb1ff4de"})
	if err != nil || !slices.Equal(pl.Commands, []string{"zerotier-cli leave 6e515186fb1ff4de"}) || !strings.Contains(pl.Notes[0], "home-mesh (6e515186fb1ff4de)") {
		t.Errorf("leave: %+v %v", pl, err)
	}
	if sys.AllowedWrite("zerotier-cli", []string{"set", "6e515186fb1ff4de", "allowGlobal=1"}) == nil || sys.AllowedWrite("zerotier-cli", []string{"join", "6e515186fb1ff4de;"}) == nil {
		t.Error("a global route or a bad ID allowed")
	}
}

// zerotier-one that doesn't answer: the error, no networks; joining refused.
func TestNotAnswering(t *testing.T) {
	m, f := rig(t, "networks.json")
	f.Commands["zerotier-cli -j info"] = "empty.txt"
	f.Exit = map[string]int{"zerotier-cli -j info": 1}
	f.Stderr = map[string]string{"zerotier-cli -j info": "Error connecting to the ZeroTier service: connection refused"}
	st, _ := m.Read(context.Background())
	if st.NodeID != "" || len(st.Networks) != 0 || !strings.Contains(st.Error, "connection refused") {
		t.Errorf("%+v", st)
	}
	if _, err := m.PlanChange(context.Background(), Request{Action: "join", Network: "1c33c1ced0a8b2f4"}); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("join: %v", err)
	}
}

// A network whose assigned subnet is the NAS's own LAN, or overlaps it,
// warns once per subnet: the address's subnet and a route to the same one
// are one warning; with the network's routes off, nothing is checked.
func TestLANOverlap(t *testing.T) {
	m, _ := rig(t, "networks-lan.json")
	st, err := m.Read(context.Background())
	if err != nil || len(st.Networks) != 3 {
		t.Fatal(st, err)
	}
	// identical: 192.168.50.28/24 on eth0's 192.168.50.0/24, its route the same subnet
	if w := st.Networks[0].Warnings; len(w) != 1 || !strings.Contains(w[0], "Its network 192.168.50.0/24 (this NAS's address 192.168.50.28/24) overlaps eth0's network 192.168.50.0/24") {
		t.Errorf("identical: %q", w)
	}
	// partial: a /25 inside eth0's /24, and a route to a /16 around it
	if w := st.Networks[1].Warnings; len(w) != 2 || !strings.Contains(w[0], "Its network 192.168.50.128/25 (this NAS's address 192.168.50.200/25) overlaps eth0's network 192.168.50.0/24") ||
		!strings.Contains(w[1], "Its route to 192.168.0.0/16 overlaps eth0's network 192.168.50.0/24") {
		t.Errorf("partial: %q", w)
	}
	if w := st.Networks[2].Warnings; len(w) != 0 {
		t.Errorf("routes off: %q", w)
	}
}

// Removing leaves every network first, so it's refused when which ones
// can't be read: zerotier-one stopped, listnetworks failing or answering
// something that isn't a list. A valid empty list removes with no leave.
func TestRemoveNeedsNetworks(t *testing.T) {
	ctx := context.Background()
	for name, set := range map[string]func(*sys.Fake){
		"stopped": func(f *sys.Fake) { f.Commands["systemctl is-active zerotier-one"] = "empty.txt" },
		"failed": func(f *sys.Fake) {
			f.Exit = map[string]int{"zerotier-cli -j listnetworks": 1}
			f.Stderr = map[string]string{"zerotier-cli -j listnetworks": "Error connecting to the ZeroTier service"}
		},
		"malformed": func(f *sys.Fake) { f.Commands["zerotier-cli -j listnetworks"] = "networks-bad.json" },
		"no answer": func(f *sys.Fake) { f.Commands["zerotier-cli -j listnetworks"] = "empty.txt" },
		"info fails": func(f *sys.Fake) {
			f.Exit = map[string]int{"zerotier-cli -j info": 1}
			f.Stderr = map[string]string{"zerotier-cli -j info": "connection refused"}
		},
	} {
		m, f := rig(t, "networks.json")
		set(f)
		pl, err := m.PlanChange(ctx, Request{Action: "remove"})
		if err == nil || !strings.Contains(err.Error(), "can't read which networks") {
			t.Errorf("%s: %+v %v", name, pl, err)
		}
	}
	m, _ := rig(t, "networks-empty.json")
	pl, err := m.PlanChange(ctx, Request{Action: "remove"})
	if err != nil || pl.Commands[0] != "systemctl disable --now zerotier-one" {
		t.Errorf("empty list: %+v %v", pl, err)
	}
	m, _ = rig(t, "networks.json")
	pl, err = m.PlanChange(ctx, Request{Action: "remove"})
	if err != nil || pl.Commands[0] != "zerotier-cli leave 6e515186fb1ff4de" {
		t.Errorf("joined: %+v %v", pl, err)
	}
}
