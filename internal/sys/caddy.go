package sys

import (
	"slices"
	"strings"
)

// The reverse proxy (Phase 10, owner 2026-12-12, NetworkVLANProxy.dc.html):
// Caddy from the distribution's repositories (EPEL on EL), with the
// Caddyfile Packrat writes. Off until turned on, and never turned on
// while another program holds port 80 or 443.

const (
	CaddyFile = "/etc/caddy/Caddyfile"
	CaddyUnit = "caddy"
	// CaddyData is Caddy's data folder as the packages run it (the caddy
	// user's home, /var/lib/caddy): certificates and its own authority.
	CaddyData = "/var/lib/caddy/.local/share/caddy"
	// CaddyRoot is the root certificate of Caddy's own authority, which
	// signs the home-only names.
	CaddyRoot = CaddyData + "/pki/authorities/local/root.crt"
	// CaddyCertDir holds the certificates Packrat gets itself, for names
	// proved with DNS (owner, 2026-12-13): NAME.pem, the key and the
	// chain in one file, readable by root and the caddy group.
	CaddyCertDir = "/etc/caddy/packrat"
	// ProxyDNSToken is the reverse proxy's own DNS provider token.
	ProxyDNSToken = SecretsDir + "/proxy-dns.token"
	// ACMEAccountKey is Packrat's Let's Encrypt account key.
	ACMEAccountKey = SecretsDir + "/acme-account.key"
)

// CaddyForceReload reloads Caddy's config and certificate files.
var CaddyForceReload = []string{"reload", "--config", CaddyFile, "--force"}

// CaddyCertFile is where a name's certificate (proved with DNS) goes.
func CaddyCertFile(name string) string { return CaddyCertDir + "/" + name + ".pem" }

// CaddyCertPath reports whether p is one of those files.
func CaddyCertPath(p string) bool {
	name, ok := strings.CutPrefix(p, CaddyCertDir+"/")
	if !ok {
		return false
	}
	name, ok = strings.CutSuffix(name, ".pem")
	return ok && strings.Contains(name, ".") && Hostname(name)
}

// CaddyInstallCmds installs Caddy: EPEL first on EL (not Fedora).
func CaddyInstallCmds(debian, epel bool) [][]string {
	if debian {
		return [][]string{{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "caddy"}}
	}
	if epel {
		return [][]string{{"dnf", "install", "-y", "epel-release"}, {"dnf", "install", "-y", "caddy"}}
	}
	return [][]string{{"dnf", "install", "-y", "caddy"}}
}

// CaddyKeepPKI gives a new Caddy the authority a restore brought back (Phase
// 18), so devices keep trusting the home-only names. Its files are copied by
// root's commands: a job's history never holds a key.
var CaddyKeepPKI = [][]string{
	{"install", "-d", "-o", "caddy", "-g", "caddy", "-m", "0700", CaddyData},
	{"cp", "--recursive", "--no-target-directory", HeldDir + "/caddy-pki", CaddyPKI},
	{"chown", "--recursive", "caddy:caddy", CaddyPKI},
	{"rm", "-rf", HeldDir + "/caddy-pki"},
}

// caddyJobCommand: turning the proxy on, in a job's units.
func caddyJobCommand(c []string) bool {
	if slices.ContainsFunc(CaddyKeepPKI, func(k []string) bool { return slices.Equal(c, k) }) {
		return true
	}
	if name, a := aptCommand(c[0], c[1:]); name == "apt-get" {
		return slices.Equal(a, []string{"install", "-y", "caddy"})
	}
	return slices.Equal(c, []string{"dnf", "install", "-y", "caddy"}) || slices.Equal(c, []string{"dnf", "install", "-y", "epel-release"})
}

func caddyWrite(name string, args []string) bool {
	switch name {
	case "caddy":
		// validate; reload --force: Caddy reads certificate files again
		// even when the Caddyfile is the same (EL's unit reloads without)
		return slices.Equal(args, []string{"validate", "--config", CaddyFile}) || slices.Equal(args, CaddyForceReload)
	case "systemctl":
		for _, a := range [][]string{{"enable", CaddyUnit}, {"restart", CaddyUnit}, {"reload", CaddyUnit}, {"disable", "--now", CaddyUnit}} {
			if slices.Equal(args, a) {
				return true
			}
		}
	case "rm":
		// a removed name's certificate; the proxy's own DNS token
		return len(args) == 2 && args[0] == "-f" && (CaddyCertPath(args[1]) || args[1] == ProxyDNSToken)
	case "firewall-cmd":
		// firewall-cmd [--permanent] --zone=Z --add-service=http|https, --remove-service=…
		a := args
		if len(a) == 3 && a[0] == "--permanent" {
			a = a[1:]
		}
		if len(a) != 2 || !FirewallZoneArg(a[0]) {
			return false
		}
		return slices.Contains([]string{"--add-service=http", "--add-service=https", "--remove-service=http", "--remove-service=https"}, a[1])
	}
	return false
}

func caddyRead(name string, args []string) bool {
	// who listens on TCP ports, with the program (ports 80 and 443 taken?)
	return name == "ss" && slices.Equal(args, []string{"-Hltnp"}) ||
		name == "systemctl" && slices.Equal(args, []string{"is-active", CaddyUnit})
}
