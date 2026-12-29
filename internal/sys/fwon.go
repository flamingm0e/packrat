package sys

import (
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Turning the firewall on (owner, 2026-12-11, NetworkFirewall.dc.html):
// an opt-in, reviewed plan that installs firewalld if it's missing (on
// Debian too: firewalld everywhere rather than raw nftables), arms a
// rollback timer that turns it off again unless the change is kept,
// starts it, and allows SSH, the web UI's port and the file services.
// File services for local networks only are rich rules in the default
// zone, one per service and network: a zone bound to source addresses
// would take those clients away from the default zone's SSH and web UI.

// FirewallRollbackUnit turns firewalld off again unless the change is kept.
const FirewallRollbackUnit = "packrat-firewall-rollback"

// FirewallRollbackArgs arms it: systemd-run starts a timer that runs
// `systemctl disable --now firewalld` after secs, even if packratd stops.
// AccuracySec=1s: systemd's default lets a timer fire up to a minute
// late, and the page counts down to the deadline.
func FirewallRollbackArgs(secs int) []string {
	return []string{"--unit=" + FirewallRollbackUnit, "--on-active=" + strconv.Itoa(secs) + "s", "--timer-property=AccuracySec=1s",
		"--description=Packrat: turn the firewall off again unless the change is kept",
		"systemctl", "disable", "--now", "firewalld"}
}

// FirewalldInstallCmd installs firewalld (EL and Fedora, or Debian).
func FirewalldInstallCmd(debian bool) []string {
	if debian {
		return []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "firewalld"}
	}
	return []string{"dnf", "install", "-y", "firewalld"}
}

var reRich = regexp.MustCompile(`^rule family="(ipv4|ipv6)" source address="([0-9A-Fa-f:./]+)" (?:service name="([a-z-]+)"|port port="([0-9]+)" protocol="tcp") accept$`)

// RichRule is Packrat's rich rule allowing a service from one network.
func RichRule(network, service string) string {
	fam := "ipv4"
	if p, err := netip.ParsePrefix(network); err == nil && p.Addr().Is6() {
		fam = "ipv6"
	}
	what := `service name="` + service + `"`
	if n, ok := FirewallPort(service); ok {
		what = `port port="` + n + `" protocol="tcp"`
	}
	return `rule family="` + fam + `" source address="` + network + `" ` + what + ` accept`
}

// PortService names a TCP port where the firewall's code has a service's
// name: "tcp-8210" (the restic server for other computers). It's always
// opened per network, never for everyone.
func PortService(port int) string { return "tcp-" + strconv.Itoa(port) }

// FirewallPort is PortService's port (ok false: a service's name).
func FirewallPort(service string) (port string, ok bool) {
	p, ok := strings.CutPrefix(service, "tcp-")
	if !ok {
		return "", false
	}
	n, err := strconv.Atoi(p)
	return p, err == nil && ComputersPort(n) && strconv.Itoa(n) == p
}

// ParseRichRule reads one of Packrat's rich rules back: its network and
// service (ok false: another kind of rule).
func ParseRichRule(r string) (network, service string, ok bool) {
	m := reRich.FindStringSubmatch(strings.TrimSpace(r))
	if m == nil || !FirewallNetwork(m[2]) {
		return "", "", false
	}
	if m[4] != "" {
		m[3] = "tcp-" + m[4]
		if _, ok := FirewallPort(m[3]); !ok {
			return "", "", false
		}
	} else if !FirewallService(m[3]) {
		return "", "", false
	}
	p, _ := netip.ParsePrefix(m[2])
	if (m[1] == "ipv6") != p.Addr().Is6() {
		return "", "", false
	}
	return m[2], m[3], true
}

// FirewallNetwork is a network written as its prefix (192.168.1.0/24,
// fd00::/64), not an address inside it, and not everything (/0).
func FirewallNetwork(s string) bool {
	p, err := netip.ParsePrefix(s)
	return err == nil && p.Bits() > 0 && p.Masked() == p && p.String() == s
}

func fwOnWrite(name string, args []string) bool {
	full := append([]string{name}, args...)
	if slices.Equal(full, FirewalldInstallCmd(false)) || slices.Equal(full, []string{"apt-get", "install", "-y", "firewalld"}) {
		return true
	}
	switch name {
	case "systemctl":
		return slices.Equal(args, []string{"mask", "--runtime", "firewalld.service"}) || slices.Equal(args, []string{"unmask", "--runtime", "firewalld.service"}) ||
			slices.Equal(args, []string{"enable", "--now", "firewalld"}) || slices.Equal(args, []string{"disable", "--now", "firewalld"}) ||
			slices.Equal(args, []string{"stop", FirewallRollbackUnit + ".timer"}) || slices.Equal(args, []string{"reset-failed", FirewallRollbackUnit + ".service"})
	case "systemd-run":
		if len(args) == 8 && args[0] == "--unit="+FirewallRollbackUnit {
			s, ok := strings.CutPrefix(args[1], "--on-active=")
			n, err := strconv.Atoi(strings.TrimSuffix(s, "s"))
			return ok && err == nil && n >= 30 && n <= 600 && slices.Equal(args, FirewallRollbackArgs(n))
		}
	case "firewall-cmd":
		a := args
		if len(a) == 3 && a[0] == "--permanent" {
			a = a[1:]
		}
		if len(a) != 2 || !FirewallZoneArg(a[0]) {
			return false
		}
		for _, op := range []string{"--add-rich-rule=", "--remove-rich-rule="} {
			if r, ok := strings.CutPrefix(a[1], op); ok {
				_, _, good := ParseRichRule(r)
				return good
			}
		}
	}
	return false
}

func fwOnRead(name string, args []string) bool {
	switch name {
	case "firewall-cmd":
		a := args
		if len(a) == 3 && a[0] == "--permanent" {
			a = a[1:]
		}
		return len(a) == 2 && FirewallZoneArg(a[0]) && a[1] == "--list-rich-rules"
	case "systemctl":
		return slices.Equal(args, []string{"is-active", FirewallRollbackUnit + ".timer"})
	}
	return false
}
