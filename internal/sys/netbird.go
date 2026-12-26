package sys

import (
	"net/url"
	"slices"
	"strings"
)

// NetBird (owner, 2026-12-16; design canvas/network-services/Main.dc.html):
// installed from NetBird's own package repository on request (dnf checks
// the repository's signed metadata, apt its signed Release file), its
// service started by the package, and signed in with `netbird up`: from
// the link it prints (--no-browser, kept running until the sign-in is
// done) or with a setup key read from standard input, so the key is never
// on a command line. Packrat passes --disable-dns unless asked to use
// NetBird's DNS, and --disable-client-routes when the network's routes
// aren't wanted.

const (
	NetBirdKeyURL      = "https://pkgs.netbird.io/debian/public.key"
	NetBirdRepoKeyURL  = "https://pkgs.netbird.io/yum/repodata/repomd.xml.key"
	NetBirdRepoFile    = "/etc/yum.repos.d/netbird.repo"
	NetBirdKeyFile     = "/usr/share/keyrings/netbird-archive-keyring.asc"
	NetBirdSourcesFile = "/etc/apt/sources.list.d/netbird.list"
	// NetBirdIface is the WireGuard interface NetBird makes.
	NetBirdIface = "wt0"
)

// NetBirdRepo is NetBirdRepoFile's content (EL and Fedora): NetBird signs
// the repository's metadata, not each package.
func NetBirdRepo() string {
	return "# NetBird, for Network > Remote access. Added by Packrat.\n" +
		"[netbird]\nname=NetBird\nbaseurl=https://pkgs.netbird.io/yum/\nenabled=1\ngpgcheck=0\nrepo_gpgcheck=1\ngpgkey=" + NetBirdRepoKeyURL + "\n"
}

// NetBirdSources is NetBirdSourcesFile's content (Debian).
func NetBirdSources() string {
	return "# NetBird, for Network > Remote access. Added by Packrat.\n" +
		"deb [signed-by=" + NetBirdKeyFile + "] https://pkgs.netbird.io/debian stable main\n"
}

// NetBirdManagementURL is a management server: an http or https URL with
// a host (and an optional port), nothing after it.
func NetBirdManagementURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil &&
		(u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" && !strings.ContainsAny(s, " \t\n")
}

// NetBirdUp is how `netbird up` is asked to sign in.
type NetBirdUp struct {
	Hostname   string
	Management string // "": the one it has (NetBird's cloud at first)
	SetupKey   bool   // the key on standard input
	Link       bool   // print the sign-in link and wait (--no-browser)
	DNS        bool   // use NetBird's DNS
	NoRoutes   bool   // --disable-client-routes
}

// NetBirdUpArgs are `netbird up`'s arguments.
func NetBirdUpArgs(u NetBirdUp) []string {
	a := []string{"up", "--hostname=" + u.Hostname}
	if u.Management != "" {
		a = append(a, "--management-url="+u.Management)
	}
	// NetBird persists both options and only updates flags explicitly supplied.
	if u.DNS {
		a = append(a, "--disable-dns=false")
	} else {
		a = append(a, "--disable-dns")
	}
	if u.NoRoutes {
		a = append(a, "--disable-client-routes")
	} else {
		a = append(a, "--disable-client-routes=false")
	}
	switch {
	case u.SetupKey:
		a = append(a, "--setup-key-file=/dev/stdin")
	case u.Link:
		a = append(a, "--no-browser")
	}
	return a
}

func netBirdUp(args []string) bool {
	if len(args) < 2 || args[0] != "up" {
		return false
	}
	u := NetBirdUp{DNS: true}
	host, ok := strings.CutPrefix(args[1], "--hostname=")
	if !ok || !TailscaleHostname(host) {
		return false
	}
	u.Hostname = host
	for _, a := range args[2:] {
		switch {
		case strings.HasPrefix(a, "--management-url="):
			u.Management = strings.TrimPrefix(a, "--management-url=")
			if !NetBirdManagementURL(u.Management) {
				return false
			}
		case a == "--disable-dns=false":
			u.DNS = true
		case a == "--disable-client-routes=false":
			u.NoRoutes = false
		case a == "--disable-dns":
			u.DNS = false
		case a == "--disable-client-routes":
			u.NoRoutes = true
		case a == "--setup-key-file=/dev/stdin":
			u.SetupKey = true
		case a == "--no-browser":
			u.Link = true
		default:
			return false
		}
	}
	return slices.Equal(args, NetBirdUpArgs(u))
}

// netBirdJobCommand: the steps of setting NetBird up or removing it, run
// in a job's units.
func netBirdJobCommand(c []string) bool {
	if name, a := aptCommand(c[0], c[1:]); name == "apt-get" {
		return slices.Equal(a, []string{"install", "-y", "netbird"}) || slices.Equal(a, []string{"remove", "-y", "netbird"})
	}
	switch {
	case slices.Equal(c, []string{"dnf", "install", "-y", "netbird"}),
		slices.Equal(c, []string{"dnf", "remove", "-y", "netbird"}),
		slices.Equal(c, []string{"systemctl", "enable", "--now", "netbird"}),
		slices.Equal(c, []string{"systemctl", "disable", "--now", "netbird"}),
		slices.Equal(c, []string{"netbird", "deregister"}),
		slices.Equal(c, []string{"netbird", "down"}),
		slices.Equal(c, []string{"rm", "-f", NetBirdRepoFile}),
		slices.Equal(c, []string{"rm", "-f", NetBirdSourcesFile}),
		slices.Equal(c, []string{"rm", "-f", NetBirdKeyFile}),
		slices.Equal(c, []string{"curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", NetBirdKeyFile, NetBirdKeyURL}):
		return true
	}
	return false
}

func netBirdWrite(name string, args []string) bool {
	return name == "netbird" && (netBirdUp(args) || slices.Equal(args, []string{"down"}))
}

func netBirdRead(name string, args []string) bool {
	return name == "netbird" && (slices.Equal(args, []string{"status", "--json"}) || slices.Equal(args, []string{"version"})) ||
		name == "systemctl" && slices.Equal(args, []string{"is-active", "netbird"})
}

// netBirdFile: the repository files a setup job writes.
func netBirdFile(p string) bool {
	return p == NetBirdRepoFile || p == NetBirdSourcesFile
}
