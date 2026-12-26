package sys

import (
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Tailscale (Phase 10, owner 2026-12-12, NetworkTailscale.dc.html):
// installed from Tailscale's own signed package repository on request,
// started, and signed in from the link Tailscale gives (or an auth key,
// read from standard input so it's never on a command line). Packrat
// passes --accept-dns=false: Tailscale would otherwise take over the
// NAS's DNS settings.

const (
	TailscaleRepoEL      = "https://pkgs.tailscale.com/stable/rhel/10/tailscale.repo"
	TailscaleRepoFedora  = "https://pkgs.tailscale.com/stable/fedora/tailscale.repo"
	TailscaleRepoFile    = "/etc/yum.repos.d/tailscale.repo"
	TailscaleKeyFile     = "/usr/share/keyrings/tailscale-archive-keyring.gpg"
	TailscaleSourcesFile = "/etc/apt/sources.list.d/tailscale.list"
	// TailscaleSysctl turns forwarding on while the NAS shares networks or
	// is an exit node. Its own file: the WireGuard server has another, so
	// removing one leaves the other's forwarding on.
	TailscaleSysctl       = "/etc/sysctl.d/90-packrat-tailscale.conf"
	tailscaleDebianPrefix = "https://pkgs.tailscale.com/stable/debian/"
)

// TailscaleKeyURL is Tailscale's apt signing key for a Debian release.
func TailscaleKeyURL(codename string) string {
	return tailscaleDebianPrefix + codename + ".noarmor.gpg"
}

// TailscaleSources is TailscaleSourcesFile's content for a release.
func TailscaleSources(codename string) string {
	return "# Tailscale, for Network > Remote access. Added by Packrat.\n" +
		"deb [signed-by=" + TailscaleKeyFile + "] " + strings.TrimSuffix(tailscaleDebianPrefix, "/") + " " + codename + " main\n"
}

var (
	codenameRe = regexp.MustCompile(`^[a-z]{3,16}$`)
	tsHostRe   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// TailscaleHostname is a name Tailscale accepts for this machine.
func TailscaleHostname(s string) bool { return tsHostRe.MatchString(s) }

// TailscaleLoginServer is a Headscale (or other control) server: an
// https URL with a host and nothing after the path.
func TailscaleLoginServer(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && !strings.ContainsAny(s, " \t\n")
}

// TailscaleUpArgs are `tailscale up`'s: the name, no DNS takeover, the
// login server if one is set, what the NAS shares already (up refuses to
// run when a setting that isn't the default is left out), an auth key from
// standard input if one is given, and a timeout so it returns while the
// sign-in waits.
func TailscaleUpArgs(hostname, loginServer string, authKey bool, routes []string, exitNode bool) []string {
	a := []string{"up", "--hostname=" + hostname, "--accept-dns=false"}
	if loginServer != "" {
		a = append(a, "--login-server="+loginServer)
	}
	if len(routes) > 0 {
		a = append(a, "--advertise-routes="+strings.Join(routes, ","))
	}
	if exitNode {
		a = append(a, "--advertise-exit-node")
	}
	if authKey {
		a = append(a, "--auth-key=file:/dev/stdin")
	}
	return append(a, "--timeout=15s")
}

// TailscaleShareArgs are `tailscale set`'s for what the NAS offers the
// tailnet: the whole list each time, empty for none.
func TailscaleShareArgs(routes []string, exitNode bool) []string {
	return []string{"set", "--advertise-routes=" + strings.Join(routes, ","), "--advertise-exit-node=" + strconv.FormatBool(exitNode)}
}

// TailscaleNameArgs put back the name and DNS setting Packrat gives
// Tailscale, before a plain `tailscale up`.
func TailscaleNameArgs(hostname string) []string {
	return []string{"set", "--hostname=" + hostname, "--accept-dns=false"}
}

// TailscaleRoute is a network to share: its network address and length,
// never everything (that's an exit node).
func TailscaleRoute(s string) bool {
	p, err := netip.ParsePrefix(s)
	return err == nil && p.Bits() > 0 && p.Masked() == p && p.String() == s
}

// tailscaleRoutes reads a --advertise-routes= value.
func tailscaleRoutes(v string) ([]string, bool) {
	if v == "" {
		return nil, true
	}
	l := strings.Split(v, ",")
	for _, r := range l {
		if !TailscaleRoute(r) {
			return nil, false
		}
	}
	return l, true
}

func tailscaleSet(args []string) bool {
	if len(args) != 3 || args[0] != "set" {
		return false
	}
	if h, ok := strings.CutPrefix(args[1], "--hostname="); ok {
		return TailscaleHostname(h) && slices.Equal(args, TailscaleNameArgs(h))
	}
	v, ok := strings.CutPrefix(args[1], "--advertise-routes=")
	if !ok {
		return false
	}
	routes, ok := tailscaleRoutes(v)
	return ok && (slices.Equal(args, TailscaleShareArgs(routes, false)) || slices.Equal(args, TailscaleShareArgs(routes, true)))
}

func tailscaleUp(args []string) bool {
	if slices.Equal(args, []string{"up"}) {
		return true // connect again, with every setting as it is
	}
	if len(args) < 4 || args[0] != "up" {
		return false
	}
	host, ok := strings.CutPrefix(args[1], "--hostname=")
	if !ok || !TailscaleHostname(host) {
		return false
	}
	server, exitNode := "", slices.Contains(args, "--advertise-exit-node")
	var routes []string
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--advertise-routes="); ok {
			if routes, ok = tailscaleRoutes(v); !ok {
				return false
			}
		}
		if v, ok := strings.CutPrefix(a, "--login-server="); ok {
			if !TailscaleLoginServer(v) {
				return false
			}
			server = v
		}
	}
	return slices.Equal(args, TailscaleUpArgs(host, server, false, routes, exitNode)) || slices.Equal(args, TailscaleUpArgs(host, server, true, routes, exitNode))
}

// tailscaleJobCommand: the steps of setting Tailscale up or removing it,
// run in a job's units.
func tailscaleJobCommand(c []string) bool {
	if name, a := aptCommand(c[0], c[1:]); name == "apt-get" {
		return slices.Equal(a, []string{"install", "-y", "tailscale"}) || slices.Equal(a, []string{"remove", "-y", "tailscale"})
	}
	switch {
	case slices.Equal(c, []string{"dnf", "config-manager", "--add-repo", TailscaleRepoEL}),
		slices.Equal(c, []string{"dnf", "config-manager", "addrepo", "--overwrite", "--from-repofile=" + TailscaleRepoFedora}),
		slices.Equal(c, []string{"dnf", "install", "-y", "tailscale"}),
		slices.Equal(c, []string{"dnf", "remove", "-y", "tailscale"}),
		slices.Equal(c, []string{"systemctl", "enable", "--now", "tailscaled"}),
		slices.Equal(c, []string{"systemctl", "disable", "--now", "tailscaled"}),
		slices.Equal(c, []string{"tailscale", "logout"}),
		slices.Equal(c, []string{"rm", "-f", TailscaleRepoFile}),
		slices.Equal(c, []string{"rm", "-f", TailscaleSourcesFile}),
		slices.Equal(c, []string{"rm", "-f", TailscaleSysctl}),
		slices.Equal(c, []string{"rm", "-f", TailscaleKeyFile}):
		return true
	case len(c) == 8 && c[0] == "curl" && slices.Equal(c[1:7], []string{"-fsSL", "--proto", "=https", "--create-dirs", "-o", TailscaleKeyFile}):
		code, ok := strings.CutSuffix(strings.TrimPrefix(c[7], tailscaleDebianPrefix), ".noarmor.gpg")
		return ok && strings.HasPrefix(c[7], tailscaleDebianPrefix) && codenameRe.MatchString(code)
	}
	return false
}

func tailscaleWrite(name string, args []string) bool {
	switch name {
	case "tailscale":
		return tailscaleUp(args) || tailscaleSet(args) || slices.Equal(args, []string{"down"})
	case "sysctl":
		return slices.Equal(args, []string{"-p", TailscaleSysctl})
	case "rm":
		return slices.Equal(args, []string{"-f", TailscaleSysctl})
	}
	return false
}

func tailscaleRead(name string, args []string) bool {
	return name == "tailscale" && (slices.Equal(args, []string{"status", "--json"}) || slices.Equal(args, []string{"get", "--json"}) || slices.Equal(args, []string{"version"})) ||
		name == "systemctl" && slices.Equal(args, []string{"is-active", "tailscaled"})
}
