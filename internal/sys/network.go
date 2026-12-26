package sys

import (
	"net"
	"regexp"
	"strconv"
	"strings"
)

// Network changes (Phase 5): NetworkManager profiles changed with nmcli,
// inside a NetworkManager checkpoint that rolls them back by itself unless
// it's confirmed in time (busctl, from systemd). Profiles are named by
// UUID; new bonds by a bondN name.

var (
	nmUUID    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	ifaceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)
	bondName  = regexp.MustCompile(`^bond[0-9]{1,3}$`)
	nmCkpt    = regexp.MustCompile(`^/org/freedesktop/NetworkManager/Checkpoint/[0-9]{1,6}$`)
	dnsName   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,62}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,62}[A-Za-z0-9])?)*$`)
	bondOpts  = regexp.MustCompile(`^mode=(802\.3ad|active-backup|balance-alb),miimon=100$`)
)

// NMUUID is a NetworkManager profile UUID.
func NMUUID(s string) bool { return nmUUID.MatchString(s) }

// IfaceName is a network device name such as eth0, enp3s0 or bond0.
func IfaceName(s string) bool { return ifaceName.MatchString(s) }

// BondName is a bond Packrat may create: bond0 … bond999.
func BondName(s string) bool { return bondName.MatchString(s) }

// NMCheckpoint is a NetworkManager checkpoint's object path.
func NMCheckpoint(s string) bool { return nmCkpt.MatchString(s) }

// DNSName is a search domain such as home.arpa.
func DNSName(s string) bool { return len(s) <= 253 && dnsName.MatchString(s) }

// IPv4CIDR is an address with its prefix, like 192.168.1.20/24.
func IPv4CIDR(s string) bool {
	ip, _, err := net.ParseCIDR(s)
	return err == nil && ip.To4() != nil && strings.Contains(s, "/")
}

// IPv4 is a plain IPv4 address.
func IPv4(s string) bool {
	ip := net.ParseIP(s)
	return ip != nil && ip.To4() != nil
}

func listOf(v string, ok func(string) bool) bool {
	if v == "" {
		return true // clears the property
	}
	for _, x := range strings.Split(v, ",") {
		if !ok(x) {
			return false
		}
	}
	return true
}

// nmProp checks one property and value Packrat sets on a profile.
func nmProp(k, v string) bool {
	switch k {
	case "ipv4.method":
		return v == "auto" || v == "manual"
	case "ipv4.addresses":
		return listOf(v, IPv4CIDR) && !strings.Contains(v, ",") // one address
	case "ipv4.gateway":
		return v == "" || IPv4(v)
	case "ipv4.dns":
		return listOf(v, IPv4)
	case "ipv4.dns-search":
		return listOf(v, DNSName)
	case "ipv4.ignore-auto-dns", "connection.autoconnect":
		return v == "yes" || v == "no"
	case "802-3-ethernet.mtu":
		if v == "auto" {
			return true
		}
		n, err := strconv.Atoi(v)
		return err == nil && n >= 576 && n <= 9216
	case "connection.autoconnect-ports":
		return v == "1"
	}
	return false
}

func nmProps(a []string) bool {
	if len(a)%2 != 0 {
		return false
	}
	for i := 0; i < len(a); i += 2 {
		if !nmProp(a[i], a[i+1]) {
			return false
		}
	}
	return true
}

func netWrite(name string, a []string) bool {
	n := len(a)
	switch name {
	case "nmcli":
		switch {
		// nmcli connection modify uuid <UUID> <prop> <value>…
		case n >= 6 && a[0] == "connection" && a[1] == "modify" && a[2] == "uuid" && NMUUID(a[3]):
			return nmProps(a[4:])
		// nmcli connection up uuid <UUID> | up id <bondN or bondN-<port>>
		case n == 4 && a[0] == "connection" && a[1] == "up" && a[2] == "uuid":
			return NMUUID(a[3])
		case n == 4 && a[0] == "connection" && a[1] == "up" && a[2] == "id":
			if VLANName(a[3]) {
				return true // a VLAN Packrat made (port.ID)
			}
			b, port, _ := strings.Cut(a[3], "-")
			return BondName(b) && (port == "" || IfaceName(port))
		// nmcli connection add type vlan con-name P.ID ifname P.ID dev P id ID <prop> <value>…
		case n >= 12 && a[0] == "connection" && a[1] == "add" && a[2] == "type" && a[3] == "vlan" &&
			a[4] == "con-name" && VLANName(a[5]) && a[6] == "ifname" && a[7] == a[5] && a[8] == "dev" && a[10] == "id" && a[5] == a[9]+"."+a[11]:
			return nmProps(a[12:])
		// nmcli connection delete uuid <UUID>
		case n == 4 && a[0] == "connection" && a[1] == "delete" && a[2] == "uuid":
			return NMUUID(a[3])
		// nmcli connection add type bond con-name bondN ifname bondN bond.options mode=…,miimon=100 <prop> <value>…
		case n >= 10 && a[0] == "connection" && a[1] == "add" && a[2] == "type" && a[3] == "bond" &&
			a[4] == "con-name" && BondName(a[5]) && a[6] == "ifname" && a[7] == a[5] && a[8] == "bond.options" && bondOpts.MatchString(a[9]):
			return nmProps(a[10:])
		// nmcli connection add type ethernet con-name bondN-<dev> ifname <dev> controller bondN port-type bond
		case n == 12 && a[0] == "connection" && a[1] == "add" && a[2] == "type" && a[3] == "ethernet" &&
			a[4] == "con-name" && a[6] == "ifname" && IfaceName(a[7]) && a[8] == "controller" && BondName(a[9]) &&
			a[5] == a[9]+"-"+a[7] && a[10] == "port-type" && a[11] == "bond":
			return true
		}
	case "busctl":
		// busctl call org.freedesktop.NetworkManager /org/freedesktop/NetworkManager
		//   org.freedesktop.NetworkManager Checkpoint… <signature> <args…>
		if n < 6 || a[0] != "call" || a[1] != "org.freedesktop.NetworkManager" || a[2] != "/org/freedesktop/NetworkManager" || a[3] != "org.freedesktop.NetworkManager" {
			return false
		}
		secs := func(s string) bool { v, err := strconv.Atoi(s); return err == nil && v >= 10 && v <= 600 }
		switch {
		case a[4] == "CheckpointCreate" && n == 9 && a[5] == "aouu" && a[6] == "0":
			// all devices; drop new connections and devices on rollback.
			// Never flag 1 (destroy every other checkpoint): that takes
			// the rollback away from a change still waiting (#75).
			return secs(a[7]) && a[8] == "6"
		case (a[4] == "CheckpointDestroy" || a[4] == "CheckpointRollback") && n == 7 && a[5] == "o":
			return NMCheckpoint(a[6])
		case a[4] == "CheckpointAdjustRollbackTimeout" && n == 8 && a[5] == "ou":
			return NMCheckpoint(a[6]) && secs(a[7])
		}
	}
	return false
}

// netRead is what reading the network may run (read-only mode too).
func netRead(name string, a []string) bool {
	switch name {
	case "nmcli":
		// nmcli -t -f <fields> device | connection show [uuid <UUID>] | device show <dev>
		if len(a) < 3 || a[0] != "-t" || a[1] != "-f" {
			return false
		}
		r := a[3:]
		switch {
		case len(r) == 1 && r[0] == "device":
			return true
		case len(r) == 2 && r[0] == "connection" && r[1] == "show":
			return true
		case len(r) == 4 && r[0] == "connection" && r[1] == "show" && r[2] == "uuid":
			return NMUUID(r[3])
		case len(r) == 3 && r[0] == "device" && r[1] == "show":
			return IfaceName(r[2])
		}
	case "busctl":
		// busctl get-property … Checkpoints: is a change waiting?
		return len(a) == 5 && a[0] == "get-property" && a[1] == "org.freedesktop.NetworkManager" && a[2] == "/org/freedesktop/NetworkManager" &&
			a[3] == "org.freedesktop.NetworkManager" && a[4] == "Checkpoints"
	}
	return false
}

// VLANName is a VLAN interface Packrat makes: <port or bond>.<1–4094>,
// 15 characters at most (Linux's limit).
func VLANName(s string) bool {
	i := strings.LastIndex(s, ".")
	if i <= 0 || len(s) > 15 {
		return false
	}
	id, err := strconv.Atoi(s[i+1:])
	return err == nil && id >= 1 && id <= 4094 && strconv.Itoa(id) == s[i+1:] && (IfaceName(s[:i]) || BondName(s[:i]))
}
