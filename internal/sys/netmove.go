package sys

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// Moving Debian's network to NetworkManager (Phase 8, Q19 as extended
// 2026-12-07). Every command the move, Keep, Undo and the restore run,
// in its exact shape.

var (
	netBackup   = regexp.MustCompile(`^/etc/packrat/backup/network-[0-9]{8}-[0-9]{6}\.tar\.gz$`)
	netplanFile = regexp.MustCompile(`^/etc/netplan/[A-Za-z0-9._-]{1,64}\.yaml$`)
)

// NMConf, CloudNetConf and InterfacesFile are the files the move writes.
const (
	NMConf         = "/etc/NetworkManager/conf.d/10-packrat.conf"
	CloudNetConf   = "/etc/cloud/cloud.cfg.d/99-packrat-network.cfg"
	InterfacesFile = "/etc/network/interfaces"
	moveRestore    = "packrat-netmove-restore"
)

// MoveRestoreTimer starts the timer that runs packratd -restore-network
// after secs seconds unless the move is kept.
func MoveRestoreTimer(secs, selfDir, backup, from string, ports []string) []string {
	// RemainAfterElapse=no: once it has fired the timer unloads, so a
	// later move can set its own
	// AccuracySec=1s: on time, as the page counts down (systemd's default
	// lets a timer fire up to a minute late)
	// Type=oneshot: `systemctl start` (Undo) waits for the restore and
	// fails when it does (#149)
	return []string{"systemd-run", "--unit=" + moveRestore, "--on-active=" + secs, "--timer-property=RemainAfterElapse=no", "--timer-property=AccuracySec=1s",
		"--property=Type=oneshot", "--description=Packrat: put the old network setup back unless the move is kept", "--",
		path.Join(selfDir, "packratd"), "-restore-network", backup, "-from", from, "-ports", strings.Join(ports, ",")}
}

// MoveRetireCmd turns the old setup's service off for good once the move
// is kept.
func MoveRetireCmd(from string) []string {
	if from == "ifupdown" {
		return []string{"systemctl", "disable", "networking"}
	}
	return []string{"systemctl", "disable", "systemd-networkd.socket", "systemd-networkd.service"}
}

// NetworkdStopCmd and NetworkdStartCmd: during the move systemd-networkd
// stops before NetworkManager takes the ports (two daemons on one port
// fight over its address); the restore starts it again.
var (
	NetworkdStopCmd  = []string{"systemctl", "stop", "systemd-networkd.socket", "systemd-networkd.service"}
	NetworkdStartCmd = []string{"systemctl", "enable", "--now", "systemd-networkd.socket", "systemd-networkd.service"}
)

func moveFrom(s string) bool { return s == "netplan" || s == "ifupdown" }

// MovedProfile is the keyfile NetworkManager writes for a moved port's
// profile (named after the port).
func MovedProfile(port string) string {
	return "/etc/NetworkManager/system-connections/" + port + ".nmconnection"
}

// moveWrite: the move's, Keep's, Undo's and the restore's commands.
func moveWrite(name string, args []string) bool {
	c := append([]string{name}, args...)
	n := len(c)
	switch {
	case n == 6 && name == "tar" && args[0] == "-czf" && netBackup.MatchString(args[1]) && args[2] == "-C" && args[3] == "/" && (args[4] == "etc/netplan" || args[4] == "etc/network"):
		return true // the copy of the old setup
	case n == 5 && name == "tar" && args[0] == "-xzf" && netBackup.MatchString(args[1]) && args[2] == "-C" && args[3] == "/":
		return true // the restore puts it back
	case slices.Equal(c, []string{"systemctl", "enable", "--now", "NetworkManager"}), slices.Equal(c, []string{"systemctl", "disable", "--now", "NetworkManager"}),
		slices.Equal(c, []string{"systemctl", "stop", moveRestore + ".timer"}), slices.Equal(c, []string{"systemctl", "start", moveRestore + ".service"}),
		slices.Equal(c, MoveRetireCmd("ifupdown")), slices.Equal(c, MoveRetireCmd("netplan")),
		slices.Equal(c, NetworkdStopCmd), slices.Equal(c, NetworkdStartCmd), slices.Equal(c, []string{"systemctl", "restart", "networking"}),
		slices.Equal(c, []string{"systemctl", "restart", "NetworkManager"}),
		slices.Equal(c, []string{"netplan", "apply"}), slices.Equal(c, []string{"rm", "-f", CloudNetConf}):
		return true
	case slices.Equal(c, []string{"apt-get", "install", "-y", "network-manager"}):
		return true // the move installs NetworkManager (env DEBIAN_FRONTEND=noninteractive …)
	case n == 3 && name == "rm" && args[0] == "-f" && netplanFile.MatchString(args[1]):
		return true // netplan's files, after their copy
	case n == 6 && name == "ip" && args[0] == "-4" && args[1] == "addr" && args[2] == "flush" && args[3] == "dev" && IfaceName(args[4]):
		return true // the restore clears what NetworkManager left on a port
	case n == 3 && name == "ifdown" && args[0] == "--force" && IfaceName(args[1]):
		return true
	case n == 6 && name == "nmcli" && args[0] == "device" && args[1] == "set" && IfaceName(args[2]) && args[3] == "managed" && args[4] == "yes":
		return true
	case n == 3 && name == "rm" && args[0] == "-f" && strings.HasPrefix(args[1], "/etc/NetworkManager/system-connections/") &&
		args[1] == MovedProfile(strings.TrimSuffix(strings.TrimPrefix(args[1], "/etc/NetworkManager/system-connections/"), ".nmconnection")) &&
		IfaceName(strings.TrimSuffix(strings.TrimPrefix(args[1], "/etc/NetworkManager/system-connections/"), ".nmconnection")):
		return true // the restore removes the profile the move wrote
	case n >= 12 && name == "nmcli" && slices.Equal(args[:4], []string{"connection", "add", "type", "ethernet"}) && args[4] == "con-name" && IfaceName(args[5]) && args[6] == "ifname" && args[7] == args[5] && args[8] == "connection.autoconnect" && args[9] == "yes":
		return moveProps(args[10:])
	case name == "systemd-run" && n == 15 && args[0] == "--unit="+moveRestore && strings.HasPrefix(args[1], "--on-active=") && args[2] == "--timer-property=RemainAfterElapse=no" &&
		args[3] == "--timer-property=AccuracySec=1s" && args[4] == "--property=Type=oneshot" && args[5] == "--description=Packrat: put the old network setup back unless the move is kept" && args[6] == "--" &&
		args[7] == path.Join(SelfDir(), "packratd") && SelfDir() != "" && args[8] == "-restore-network" && netBackup.MatchString(args[9]) &&
		args[10] == "-from" && moveFrom(args[11]) && args[12] == "-ports" && listOf(args[13], IfaceName) && args[13] != "":
		return true
	}
	return false
}

// moveProps: the properties a moved port's profile gets (nmProp's, and
// the DHCP client ID that keeps systemd-networkd's lease).
func moveProps(a []string) bool {
	if len(a)%2 != 0 {
		return false
	}
	for i := 0; i < len(a); i += 2 {
		if !(nmProp(a[i], a[i+1]) || (a[i] == "ipv4.dhcp-client-id" && a[i+1] == "duid") || (a[i] == "connection.uuid" && NMUUID(a[i+1]))) {
			return false
		}
	}
	return true
}

// moveRead: what the move reads about the old setup.
func moveRead(name string, args []string) bool {
	c := append([]string{name}, args...)
	switch {
	case slices.Equal(c, []string{"ip", "-j", "-d", "link", "show"}), slices.Equal(c, []string{"ip", "-j", "-4", "addr", "show"}),
		slices.Equal(c, []string{"ip", "-j", "-4", "route", "show", "default"}):
		return true
	case len(c) == 3 && name == "resolvectl" && args[0] == "dns" && IfaceName(args[1]):
		return true
	case len(c) == 3 && name == "systemctl" && args[0] == "is-active" && (args[1] == "systemd-networkd" || args[1] == "NetworkManager"):
		return true
	}
	return false
}
