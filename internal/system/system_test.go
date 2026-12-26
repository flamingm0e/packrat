package system

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/platform"
	"packrat/internal/sys"
)

func fake() *sys.Fake {
	return &sys.Fake{
		Dir: "testdata",
		Commands: map[string]string{
			"hostnamectl hostname":                   "hostname.txt",
			"timedatectl show -p Timezone --value":   "timezone.txt",
			"timedatectl list-timezones":             "timezones.txt",
			"ip -j addr show":                        "ip-addr.json",
			"ip -j route show default":               "ip-route.json",
			"systemctl is-active sshd":               "active.txt",
			"systemctl is-active smb":                "inactive.txt",
			"hostnamectl set-hostname vault":         "",
			"timedatectl set-timezone Europe/Berlin": "",
			"dnf install -y nfs-utils":               "",
			"systemctl enable --now nfs-server":      "",
			"systemctl enable --now smb":             "",
		},
		Exit: map[string]int{"systemctl is-active smb": 3},
		Files: map[string]string{
			"/proc/cpuinfo": "cpuinfo", "/proc/meminfo": "meminfo", "/etc/resolv.conf": "resolv.conf",
			"/sys/class/net/eth0/operstate": "up", "/sys/class/net/eth0/address": "mac0", "/sys/class/net/eth0/speed": "speed", "/sys/class/net/eth0/device/uevent": "uevent",
			"/sys/class/net/eth1/operstate": "down", "/sys/class/net/eth1/address": "mac1", "/sys/class/net/eth1/speed": "speed-unknown", "/sys/class/net/eth1/device/uevent": "uevent",
		},
		Globs:    map[string][]string{"/sys/class/net/*/device": {"/sys/class/net/eth0/device", "/sys/class/net/eth1/device"}},
		ModTimes: map[string]time.Time{"/usr/sbin/smbd": {}, "/usr/sbin/sshd": {}},
	}
}

func manager(f *sys.Fake) *Manager {
	return &Manager{Host: f, Platform: platform.Info{ID: "almalinux", PrettyName: "AlmaLinux 10.0", Family: platform.FamilyEL},
		Disks: func(context.Context) int { return 13 }}
}

func TestRead(t *testing.T) {
	v, err := manager(fake()).Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v.Hostname != "vault-dev.local" || v.TimeZone != "UTC" || len(v.TimeZones) != 4 {
		t.Errorf("names: %q %q %v", v.Hostname, v.TimeZone, v.TimeZones)
	}
	hw := v.Hardware
	if hw.CPU != "Intel(R) Core(TM) Ultra 7 165U" || hw.CPUs != 2 || hw.MemBytes != 8007452*1024 || hw.Disks != 13 || hw.OS != "AlmaLinux 10.0" {
		t.Errorf("hardware: %+v", hw)
	}
	n := v.Network
	if len(n.Ports) != 2 || n.Gateway != "192.168.122.1" || !slices.Equal(n.DNS, []string{"192.168.122.1"}) {
		t.Fatalf("network: %+v", n)
	}
	e0, e1 := n.Ports[0], n.Ports[1]
	if e0.Name != "eth0" || e0.Link != "up" || e0.SpeedMbps != 2500 || e0.Driver != "igc" || !e0.DHCP || !e0.Default ||
		!slices.Equal(e0.Addresses, []string{"192.168.122.55/24"}) || e0.MAC != "52:54:00:12:34:56" {
		t.Errorf("eth0: %+v", e0)
	}
	if e1.Name != "eth1" || e1.Link != "down" || e1.SpeedMbps != 0 || e1.DHCP || e1.Default || len(e1.Addresses) != 0 {
		t.Errorf("eth1: %+v", e1)
	}
	want := map[string][2]bool{"smb": {true, false}, "nfs": {false, false}, "ssh": {true, true}}
	for _, s := range v.Services {
		if w := want[s.Name]; s.Installed != w[0] || s.Running != w[1] {
			t.Errorf("service %s: %+v", s.Name, s)
		}
		if s.CanStart == (s.Name == "ssh") {
			t.Errorf("service %s can_start = %v", s.Name, s.CanStart)
		}
	}
}

func TestPlanAndApply(t *testing.T) {
	ctx := context.Background()
	f := fake()
	m := manager(f)
	q := Request{Hostname: "vault", TimeZone: "Europe/Berlin", Start: []string{"smb", "nfs"}}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"hostnamectl set-hostname vault", "timedatectl set-timezone Europe/Berlin", "systemctl enable --now smb", "dnf install -y nfs-utils", "systemctl enable --now nfs-server"}
	if !slices.Equal(pl.Commands, want) {
		t.Errorf("commands:\n%s", strings.Join(pl.Commands, "\n"))
	}
	if pl.Pkr != "pkr system set --hostname vault --timezone Europe/Berlin --start smb,nfs" {
		t.Errorf("pkr: %s", pl.Pkr)
	}
	if !strings.Contains(strings.Join(pl.Notes, " "), "vault.local") {
		t.Errorf("notes: %v", pl.Notes)
	}
	if _, err := m.Apply(ctx, Request{Hostname: "vault", Revision: pl.Revision}); !errors.Is(err, ErrStale) {
		t.Errorf("stale revision: %v", err)
	}
	q.Revision = pl.Revision
	res, err := m.Apply(ctx, q)
	if err != nil || !res.OK {
		t.Fatalf("apply: %v %+v", err, res)
	}
	for _, c := range want {
		if !slices.Contains(f.Calls, c) {
			t.Errorf("not run: %s", c)
		}
	}

	// Unchanged values and running services: nothing to do.
	pl, err = m.Plan(ctx, Request{Hostname: "vault-dev.local", TimeZone: "UTC", Start: []string{"smb"}})
	if err != nil || !slices.Equal(pl.Commands, []string{"systemctl enable --now smb"}) {
		t.Errorf("only smb starts: %v %v", err, pl.Commands)
	}
	pl, err = m.Plan(ctx, Request{Hostname: "vault-dev.local", TimeZone: "UTC"})
	if err != nil || len(pl.Commands) != 0 || pl.Pkr != "pkr system set" {
		t.Errorf("nothing: %v %+v", err, pl)
	}

	for _, bad := range []Request{{Hostname: "Vault"}, {Hostname: "-x"}, {TimeZone: "Mars/Olympus"}, {TimeZone: "../etc"}, {Start: []string{"ssh"}}, {Start: []string{"ftp"}}} {
		if _, err := m.Plan(ctx, bad); !errors.Is(err, ErrInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}
