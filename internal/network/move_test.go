package network

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

// The Debian dev VM (testdata: its ip output): netplan with
// systemd-networkd, enp3s0 on DHCP, two spare ports without settings.
func moveFake() *sys.Fake {
	return &sys.Fake{Dir: "testdata", Commands: map[string]string{
		"nmcli -t -f DEVICE,TYPE,STATE,CONNECTION,CON-UUID device": "missing-command",
		"systemctl is-active systemd-networkd":                     "active.txt",
		"systemctl is-active NetworkManager":                       "inactive.txt",
		"ip -j -d link show":                                       "move-link.json",
		"ip -j -4 addr show":                                       "move-addr.json",
		"ip -j -4 route show default":                              "move-route.json",
		"resolvectl dns enp3s0":                                    "move-resolvectl.txt",
	}, Missing: map[string]bool{"nmcli": true},
		Globs:    map[string][]string{"/etc/netplan/*.yaml": {"/etc/netplan/50-cloud-init.yaml"}},
		ModTimes: map[string]time.Time{"/etc/cloud": {}}}
}

func TestMovePlanFromNetplan(t *testing.T) {
	sys.SetSelfDir("/usr/bin")
	t.Cleanup(func() { sys.SetSelfDir("") })
	m := &Manager{Host: moveFake(), Now: func() time.Time { return time.Date(2026, 12, 7, 17, 0, 0, 0, time.UTC) }}
	ov, err := m.Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ov.Handled || ov.Move == nil || ov.Move.From != "netplan" || len(ov.Move.Ports) != 1 {
		t.Fatalf("overview = %+v %+v", ov, ov.Move)
	}
	p := ov.Move.Ports[0]
	if p.Name != "enp3s0" || p.Mode != "dhcp" || p.Address != "192.168.122.64/24" || p.Gateway != "192.168.122.1" || !slices.Equal(p.DNS, []string{"192.168.122.1"}) || p.AddressMayChange {
		t.Errorf("port = %+v", p)
	}
	pl, err := m.Plan(context.Background(), Request{Action: "move"})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	for _, want := range []string{"nmcli connection add type ethernet con-name enp3s0 ifname enp3s0 connection.autoconnect yes connection.uuid " + MoveUUID("enp3s0") + " ipv4.method auto ipv4.dhcp-client-id duid",
		"nmcli connection up uuid " + MoveUUID("enp3s0"),
		"rm -f /etc/netplan/50-cloud-init.yaml", "~ /etc/cloud/cloud.cfg.d/99-packrat-network.cfg", "netplan apply", "-restore-network /etc/packrat/backup/network-20261207-170000.tar.gz -from netplan -ports enp3s0"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
	// every step is one the allowlist takes, in this order: the restore
	// timer before anything switches
	armed := false
	for _, o := range pl.mops {
		if o.path != "" {
			if err := sys.AllowedFile(o.path); err != nil {
				t.Error(err)
			}
			continue
		}
		name, args := o.cmd[0], o.cmd[1:]
		if err := sys.AllowedWrite(name, args); err != nil && sys.Allowed(name, args) != nil {
			t.Errorf("%v: %v", o.cmd, err)
		}
		if name == "systemd-run" {
			armed = true
		}
		if (name == "rm" || name == "netplan") && !armed {
			t.Errorf("%v runs before the restore timer", o.cmd)
		}
	}
	// the restore's own commands
	for _, c := range [][]string{{"rm", "-f", sys.MovedProfile("enp3s0")}, {"nmcli", "connection", "up", "uuid", MoveUUID("enp3s0")}, {"systemctl", "disable", "--now", "NetworkManager"},
		{"tar", "-xzf", "/etc/packrat/backup/network-20261207-170000.tar.gz", "-C", "/"}, {"rm", "-f", sys.CloudNetConf}, {"netplan", "apply"},
		sys.NetworkdStartCmd, sys.NetworkdStopCmd, {"systemctl", "restart", "networking"}, {"ip", "-4", "addr", "flush", "dev", "enp3s0"}, {"systemctl", "stop", RestoreUnit + ".timer"},
		{"systemctl", "start", RestoreUnit + ".service"}, sys.MoveRetireCmd("netplan"), sys.MoveRetireCmd("ifupdown")} {
		if err := sys.AllowedWrite(c[0], c[1:]); err != nil {
			t.Error(err)
		}
	}
	if _, err := m.Plan(context.Background(), Request{Action: "move", StaticPorts: []string{"enp4s0"}}); err == nil {
		t.Error("a port without DHCP made static")
	}
	for _, c := range [][]string{{"rm", "-f", "/etc/passwd"}, {"rm", "-f", "/etc/netplan/../shadow.yaml"}, {"rm", "-f", "/etc/NetworkManager/system-connections/../../shadow.nmconnection"},
		{"nmcli", "connection", "delete", "id", "enp3s0"}, {"tar", "-xzf", "/tmp/x.tar.gz", "-C", "/"},
		{"nmcli", "connection", "add", "type", "ethernet", "con-name", "enp3s0", "ifname", "enp3s0", "connection.autoconnect", "yes", "ipv4.method", "auto", "ipv4.dhcp-client-id", "01:02"}} {
		if sys.AllowedWrite(c[0], c[1:]) == nil {
			t.Errorf("%v allowed", c)
		}
	}
}

// ifupdown (Debian's server installer): DHCP may change the address, so
// the review warns and offers static; static turns the address into one.
func TestMovePlanFromIfupdown(t *testing.T) {
	sys.SetSelfDir("/usr/bin")
	t.Cleanup(func() { sys.SetSelfDir("") })
	f := moveFake()
	f.Globs = map[string][]string{}
	f.Commands["systemctl is-active systemd-networkd"] = "inactive.txt"
	f.Files = map[string]string{"/etc/network/interfaces": "interfaces-dhcp"}
	m := &Manager{Host: f, Now: func() time.Time { return time.Date(2026, 12, 7, 17, 0, 0, 0, time.UTC) }}
	pl, err := m.Plan(context.Background(), Request{Action: "move"})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	if !strings.Contains(all, "ifdown --force enp3s0\n~ /etc/network/interfaces\nsystemctl restart NetworkManager") || strings.Contains(all, "dhcp-client-id") || !pl.Moves || !strings.Contains(strings.Join(pl.Warnings, " "), "different address") {
		t.Errorf("dhcp:\n%s\n%v", all, pl.Warnings)
	}
	pl, err = m.Plan(context.Background(), Request{Action: "move", StaticPorts: []string{"enp3s0"}})
	if err != nil {
		t.Fatal(err)
	}
	if !sys.NMUUID(MoveUUID("enp3s0")) || MoveUUID("enp3s0") == MoveUUID("enp4s0") {
		t.Error("MoveUUID isn't a UUID per port")
	}
	if all = strings.Join(pl.Commands, "\n"); !strings.Contains(all, "ipv4.method manual ipv4.addresses 192.168.122.64/24 ipv4.gateway 192.168.122.1 ipv4.dns 192.168.122.1") || pl.Moves {
		t.Errorf("static:\n%s", all)
	}
	for _, o := range pl.mops {
		if o.path == "" && sys.AllowedWrite(o.cmd[0], o.cmd[1:]) != nil && sys.Allowed(o.cmd[0], o.cmd[1:]) != nil {
			t.Errorf("%v refused", o.cmd)
		}
	}
}

// A restore whose saved files can't be put back fails, and NetworkManager
// comes back with the move's profiles instead of leaving the NAS with no
// network service (#149).
func TestRestoreMoveFails(t *testing.T) {
	backup := "/etc/packrat/backup/network-20261207-170000.tar.gz"
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{"tar -xzf " + backup + " -C /": 2}, Commands: map[string]string{"tar -xzf " + backup + " -C /": ""},
		OK: []string{"systemctl ", "rm ", "netplan ", "ip "}}
	log, err := RestoreMove(context.Background(), f, backup, "netplan", []string{"enp3s0"})
	if err == nil || !strings.Contains(err.Error(), "NetworkManager was started again") {
		t.Fatalf("err = %v\n%s", err, strings.Join(log, "\n"))
	}
	if !slices.Contains(f.Calls, "systemctl enable --now NetworkManager") || slices.Contains(f.Calls, "rm -f "+sys.MovedProfile("enp3s0")) || slices.Contains(f.Calls, "netplan apply") {
		t.Errorf("calls = %v", f.Calls)
	}
	// the files come back but the old service doesn't start
	delete(f.Exit, "tar -xzf "+backup+" -C /")
	f.Exit["netplan apply"] = 1
	f.Commands["netplan apply"] = ""
	f.Calls = nil
	if _, err := RestoreMove(context.Background(), f, backup, "netplan", []string{"enp3s0"}); err == nil || !strings.Contains(err.Error(), "netplan apply") {
		t.Errorf("err = %v", err)
	}
	delete(f.Exit, "netplan apply")
	if _, err := RestoreMove(context.Background(), f, backup, "netplan", []string{"enp3s0"}); err != nil {
		t.Errorf("a good restore = %v", err)
	}
}

// Undo of a move whose restore unit fails doesn't say it rolled back (#149).
func TestUndoMoveRestoreFails(t *testing.T) {
	start := "systemctl start " + RestoreUnit + ".service"
	f := &sys.Fake{Dir: "testdata", Exit: map[string]int{start: 1}, Commands: map[string]string{start: ""}, OK: []string{"systemctl "}}
	m := &Manager{Host: f, Now: func() time.Time { return time.Date(2026, 12, 7, 17, 0, 0, 0, time.UTC) }}
	p := &pending{Pending: Pending{State: "waiting"}, move: true, moveFrom: "netplan"}
	m.restoreNow(context.Background(), p, "rolled-back", "Undone: the old network setup is being put back.")
	if p.State != "failed" || !strings.Contains(p.Error, "Putting the old network setup back failed") {
		t.Errorf("pending = %+v", p.Pending)
	}
	if slices.Contains(f.Calls, "systemctl stop "+RestoreUnit+".timer") {
		t.Error("the timer was stopped after a failed restore")
	}
	delete(f.Exit, start)
	p = &pending{Pending: Pending{State: "waiting"}, move: true, moveFrom: "netplan"}
	m.restoreNow(context.Background(), p, "rolled-back", "Undone: the old network setup is being put back.")
	if p.State != "rolled-back" || !slices.Contains(f.Calls, "systemctl stop "+RestoreUnit+".timer") {
		t.Errorf("good undo = %+v", p.Pending)
	}
}
