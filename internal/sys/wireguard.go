package sys

import (
	"slices"
	"strconv"
	"strings"
)

// WireGuard (Phase 10, owner 2026-12-12, NetworkWireGuard.dc.html): a
// server on the NAS, wg0, from wg-quick@wg0. Packrat writes its config
// (root only: it holds the NAS's private key) and, when devices may
// reach the LAN, a sysctl file for forwarding; wg-quick's PostUp adds
// the NAT rule for the VPN network and PostDown removes it.

const (
	WireGuardConf   = "/etc/wireguard/wg0.conf"
	WireGuardSysctl = "/etc/sysctl.d/90-packrat-wireguard.conf"
	WireGuardUnit   = "wg-quick@wg0"
)

// WireGuard connections to other sites (#182, NetworkWireGuardClient.dc.html):
// the NAS as a client on wg1 … wg9, each from wg-quick@wgN, with a
// 60-second rollback timer while it isn't kept, and the interface in
// firewalld's drop zone.

// WGClientIface is a connection's interface: wg1 … wg9.
func WGClientIface(s string) bool {
	return len(s) == 3 && s[:2] == "wg" && s[2] >= '1' && s[2] <= '9'
}

// WGClientConf is a connection's config file (root only: its private key).
func WGClientConf(iface string) string { return "/etc/wireguard/" + iface + ".conf" }

// WGClientUnit is a connection's wg-quick unit.
func WGClientUnit(iface string) string { return "wg-quick@" + iface }

// WGRollbackUnit takes a connection down again unless it's kept.
func WGRollbackUnit(iface string) string { return "packrat-" + iface + "-rollback" }

// WGRollbackArgs arms it: systemd-run starts a timer that runs
// `systemctl disable --now wg-quick@wgN` after secs, even if packratd
// stops.
func WGRollbackArgs(iface string, secs int) []string {
	return []string{"--unit=" + WGRollbackUnit(iface), "--on-active=" + strconv.Itoa(secs) + "s", "--timer-property=AccuracySec=1s",
		"--description=Packrat: take the WireGuard connection down again unless it is kept",
		"systemctl", "disable", "--now", WGClientUnit(iface)}
}

// wgClientConfPath: /etc/wireguard/wgN.conf for a connection's interface.
func wgClientConfPath(p string) bool {
	n, ok := strings.CutPrefix(p, "/etc/wireguard/")
	n, ok2 := strings.CutSuffix(n, ".conf")
	return ok && ok2 && WGClientIface(n)
}

// wgClientIfaceArg: --add-interface=wgN or --remove-interface=wgN.
func wgClientIfaceArg(a string) bool {
	for _, op := range []string{"--add-interface=", "--remove-interface="} {
		if v, ok := strings.CutPrefix(a, op); ok {
			return WGClientIface(v)
		}
	}
	return false
}

func wgClientWrite(name string, args []string) bool {
	switch name {
	case "systemctl":
		if len(args) == 2 && (args[0] == "start" || args[0] == "enable" || args[0] == "disable") {
			i, ok := strings.CutPrefix(args[1], "wg-quick@")
			return ok && WGClientIface(i)
		}
		if len(args) == 3 && args[1] == "--now" && args[0] == "disable" {
			i, ok := strings.CutPrefix(args[2], "wg-quick@")
			return ok && WGClientIface(i)
		}
		if len(args) == 2 && args[0] == "reset-failed" {
			u, ok := strings.CutSuffix(args[1], "-rollback.service")
			i, ok2 := strings.CutPrefix(u, "packrat-")
			return ok && ok2 && WGClientIface(i)
		}
		if len(args) == 2 && args[0] == "stop" {
			u, ok := strings.CutSuffix(args[1], "-rollback.timer")
			i, ok2 := strings.CutPrefix(u, "packrat-")
			return ok && ok2 && WGClientIface(i)
		}
	case "systemd-run":
		if len(args) == 8 {
			u, ok := strings.CutPrefix(args[0], "--unit=packrat-")
			i, ok2 := strings.CutSuffix(u, "-rollback")
			return ok && ok2 && WGClientIface(i) && slices.Equal(args, WGRollbackArgs(i, 60))
		}
	case "rm":
		return len(args) == 2 && args[0] == "-f" && wgClientConfPath(args[1])
	case "firewall-cmd":
		a := args
		if len(a) == 3 && a[0] == "--permanent" {
			a = a[1:]
		}
		return len(a) == 2 && a[0] == "--zone=drop" && wgClientIfaceArg(a[1])
	}
	return false
}

func wgClientRead(name string, args []string) bool {
	switch name {
	case "firewall-cmd":
		return slices.Equal(args, []string{"--zone=drop", "--list-interfaces"}) || slices.Equal(args, []string{"--permanent", "--zone=drop", "--list-interfaces"})
	case "wg":
		return len(args) == 3 && args[0] == "show" && WGClientIface(args[1]) && args[2] == "dump"
	case "systemctl":
		if len(args) != 2 || args[0] != "is-active" {
			return false
		}
		if i, ok := strings.CutPrefix(args[1], "wg-quick@"); ok {
			return WGClientIface(i)
		}
		u, ok := strings.CutSuffix(args[1], "-rollback.timer")
		i, ok2 := strings.CutPrefix(u, "packrat-")
		return ok && ok2 && WGClientIface(i)
	}
	return false
}

// WireGuardInstallCmd installs wireguard-tools (and nftables, for the NAT
// rule when devices reach the LAN).
func WireGuardInstallCmd(debian bool) []string {
	if debian {
		return []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "wireguard-tools", "nftables"}
	}
	return []string{"dnf", "install", "-y", "wireguard-tools", "nftables"}
}

// wireguardJobCommand: setting WireGuard up, in a job's units.
func wireguardJobCommand(c []string) bool {
	if name, a := aptCommand(c[0], c[1:]); name == "apt-get" {
		return slices.Equal(a, []string{"install", "-y", "wireguard-tools", "nftables"})
	}
	return slices.Equal(c, WireGuardInstallCmd(false)) || slices.Equal(c, []string{"systemctl", "enable", "--now", WireGuardUnit})
}

// udpPort is N/udp with N from 1024 up.
func udpPort(v string) bool {
	n, ok := strings.CutSuffix(v, "/udp")
	p, err := strconv.Atoi(n)
	return ok && err == nil && p >= 1024 && p <= 65535 && strconv.Itoa(p) == n
}

func wireguardWrite(name string, args []string) bool {
	if wgClientWrite(name, args) {
		return true
	}
	switch name {
	case "systemctl":
		return slices.Equal(args, []string{"reload", WireGuardUnit}) || slices.Equal(args, []string{"enable", "--now", WireGuardUnit}) ||
			slices.Equal(args, []string{"disable", "--now", WireGuardUnit}) || slices.Equal(args, []string{"restart", WireGuardUnit})
	case "sysctl":
		return slices.Equal(args, []string{"-p", WireGuardSysctl})
	case "rm":
		// (and dynamic DNS's token, when it's turned off)
		return slices.Equal(args, []string{"-f", WireGuardConf}) || slices.Equal(args, []string{"-f", WireGuardSysctl}) || slices.Equal(args, []string{"-f", SecretsDir + "/ddns.token"})
	case "firewall-cmd":
		a := args
		if len(a) == 3 && a[0] == "--permanent" {
			a = a[1:]
		}
		if len(a) != 2 || !FirewallZoneArg(a[0]) {
			return false
		}
		for _, op := range []string{"--add-port=", "--remove-port="} {
			if v, ok := strings.CutPrefix(a[1], op); ok {
				return udpPort(v)
			}
		}
	}
	return false
}

func wireguardRead(name string, args []string) bool {
	return wgClientRead(name, args) || name == "wg" && slices.Equal(args, []string{"show", "wg0", "dump"}) ||
		name == "systemctl" && slices.Equal(args, []string{"is-active", WireGuardUnit})
}
