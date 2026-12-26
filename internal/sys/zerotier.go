package sys

import (
	"regexp"
	"slices"
	"strings"
)

// ZeroTier (Phase 10, owner 2026-12-14, NetworkZeroTier.dc.html):
// installed from ZeroTier's own package repository on request (dnf and
// apt check its packages against ZeroTier's signing key), started, and
// joined to networks by their ID. ZeroTier publishes no EL10 packages:
// EL10 uses its EL9 repository (owner, 2026-12-14: checked on the
// AlmaLinux 10 dev VM). zerotier-cli talks to zerotier-one's local API
// with its root-only token.

const (
	ZeroTierKeyURL      = "https://download.zerotier.com/contact%40zerotier.com.gpg"
	ZeroTierRepoFile    = "/etc/yum.repos.d/zerotier.repo"
	ZeroTierKeyFile     = "/usr/share/keyrings/zerotier-archive-keyring.asc"
	ZeroTierSourcesFile = "/etc/apt/sources.list.d/zerotier.list"
	zeroTierBase        = "https://download.zerotier.com/"
)

// ZeroTierRepo is ZeroTierRepoFile's content: EL (its el/9 packages, as
// ZeroTier has none for EL10) or Fedora (fc/$releasever).
func ZeroTierRepo(fedora bool) string {
	url := zeroTierBase + "redhat/el/9"
	if fedora {
		url = zeroTierBase + "redhat/fc/$releasever"
	}
	return "# ZeroTier, for Network > Remote access. Added by Packrat.\n" +
		"[zerotier]\nname=ZeroTier\nbaseurl=" + url + "\nenabled=1\ngpgcheck=1\ngpgkey=" + ZeroTierKeyURL + "\n"
}

// ZeroTierSources is ZeroTierSourcesFile's content for a Debian release.
func ZeroTierSources(codename string) string {
	return "# ZeroTier, for Network > Remote access. Added by Packrat.\n" +
		"deb [signed-by=" + ZeroTierKeyFile + "] " + zeroTierBase + "debian/" + codename + " " + codename + " main\n"
}

var ztNetRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ZeroTierNetwork is a network ID: 16 lowercase hex digits.
func ZeroTierNetwork(s string) bool { return ztNetRe.MatchString(s) }

// ZeroTierSettings are the settings Packrat sets on a joined network.
var zeroTierSettings = []string{"allowManaged=0", "allowManaged=1", "allowDNS=0", "allowDNS=1", "allowGlobal=0", "allowDefault=0"}

func zeroTierChange(args []string) bool {
	switch {
	case len(args) == 2 && (args[0] == "join" || args[0] == "leave"):
		return ZeroTierNetwork(args[1])
	case len(args) == 3 && args[0] == "set":
		return ZeroTierNetwork(args[1]) && slices.Contains(zeroTierSettings, args[2])
	}
	return false
}

// zeroTierJobCommand: the steps of setting ZeroTier up or removing it,
// run in a job's units (joining the first network is one of them).
func zeroTierJobCommand(c []string) bool {
	if name, a := aptCommand(c[0], c[1:]); name == "apt-get" {
		return slices.Equal(a, []string{"install", "-y", "zerotier-one"}) || slices.Equal(a, []string{"remove", "-y", "zerotier-one"})
	}
	if c[0] == "zerotier-cli" {
		return zeroTierChange(c[1:])
	}
	switch {
	case slices.Equal(c, []string{"dnf", "install", "-y", "zerotier-one"}),
		slices.Equal(c, []string{"dnf", "remove", "-y", "zerotier-one"}),
		slices.Equal(c, []string{"systemctl", "enable", "--now", "zerotier-one"}),
		slices.Equal(c, []string{"systemctl", "disable", "--now", "zerotier-one"}),
		slices.Equal(c, []string{"rm", "-f", ZeroTierRepoFile}),
		slices.Equal(c, []string{"rm", "-f", ZeroTierSourcesFile}),
		slices.Equal(c, []string{"rm", "-f", ZeroTierKeyFile}),
		slices.Equal(c, []string{"curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", ZeroTierKeyFile, ZeroTierKeyURL}):
		return true
	}
	return false
}

func zeroTierWrite(name string, args []string) bool {
	return name == "zerotier-cli" && zeroTierChange(args)
}

func zeroTierRead(name string, args []string) bool {
	return name == "zerotier-cli" && len(args) == 2 && args[0] == "-j" && slices.Contains([]string{"info", "peers", "listnetworks"}, args[1]) ||
		name == "systemctl" && slices.Equal(args, []string{"is-active", "zerotier-one"})
}

// zeroTierFile: the repository files a setup job writes.
func zeroTierFile(p string) bool {
	return p == ZeroTierRepoFile || p == ZeroTierSourcesFile
}

// ZeroTierIface is a ZeroTier network's interface (zt…).
func ZeroTierIface(name string) bool { return strings.HasPrefix(name, "zt") }
