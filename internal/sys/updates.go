package sys

import (
	"regexp"
	"slices"
	"strings"
)

// System updates (Phase 5, owner decisions 2026-12-05, questions 12–16).
//
// Reading: what dnf would update, the advisories, what is installed, the
// dnf history and whether a restart is needed. `dnf check-update
// --refresh` downloads repository metadata into dnf's cache and installs
// nothing, so it counts as reading.
//
// Changing (managing mode only), each as a job's transient unit:
//
//	tar -czf /etc/packrat/backup/update-<stamp>.tar.gz --exclude=etc/packrat/backup -C / etc
//	dnf makecache --refresh
//	dnf upgrade -y [--security]
//	dnf upgrade -y [--security] --setopt=cacheonly=metadata   (Fedora)
//
// Fedora (dnf5) reads what an upgrade would do from dnf's resolved
// transaction, `dnf -q upgrade --assumeno [--security]` (installs, upgrades,
// replacements, removals, and the packages it skips; it answers no, so
// nothing changes), and installs with the metadata that review was
// checked against (cacheonly=metadata), so dnf resolves the same
// transaction (#176).
//
// and `systemctl reboot` to finish an update, `systemctl poweroff` when
// the owner shuts the NAS down.
//
// Debian (Phase 8, Q17): reading is `apt-get update` (the package lists,
// like dnf's --refresh) and a simulated upgrade; the job runs apt-get
// update and the upgrade (AptUpgradeCmd), security-only with the
// security-archive entries in AptSecurityList as apt's only sources.

// AptSecurityList and AptSecuritySources are where those entries go,
// one-line and deb822 (platform.AptSecurityList, AptSecuritySources).
const (
	AptSecurityList    = "/etc/packrat/apt-security.list"
	AptSecurityParts   = "/etc/packrat/apt-security.d"
	AptSecuritySources = AptSecurityParts + "/security.sources"
)

var aptSecurityOpts = []string{"-o", "Dir::Etc::SourceList=" + AptSecurityList, "-o", "Dir::Etc::SourceParts=" + AptSecurityParts}

// AptUpgradeCmd is apt's upgrade (platform.Info.UpgradeCmd on Debian).
func AptUpgradeCmd(security bool) []string {
	c := []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "-y", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold"}
	if security {
		c = append(c, aptSecurityOpts...)
	}
	return append(c, "upgrade", "--with-new-pkgs")
}

// AptSimulateArgs: apt-get's arguments for the simulated upgrade that
// lists what an upgrade would install.
var AptSimulateArgs = []string{"-s", "-o", "Debug::NoLocking=1", "upgrade", "--with-new-pkgs"}

// RPMQueryFormat is what `rpm -qa --qf` prints per installed package.
const RPMQueryFormat = `%{NAME}|%{ARCH}|%{EVR}\n`

// EtcBackupDir is where the copy of /etc made before an update goes.
const EtcBackupDir = "/etc/packrat/backup"

const etcBackupExclude = "etc/packrat/backup"

var etcBackupName = regexp.MustCompile(`^/etc/packrat/backup/update-[0-9]{8}-[0-9]{6}\.tar\.gz$`)

// EtcBackupFile names the copy of /etc for an update started at stamp
// (YYYYMMDD-HHMMSS).
func EtcBackupFile(stamp string) string { return EtcBackupDir + "/update-" + stamp + ".tar.gz" }

// EtcBackupCmd is the command that copies /etc before an update. Its unit
// runs with UMask=0077: the archive holds /etc/shadow and Packrat's
// secrets, so only root may read it.
func EtcBackupCmd(file string) []string {
	// members are named etc/… (relative to -C /), so the pattern has no
	// leading slash: tar must not read its own archive
	return []string{"tar", "-czf", file, "--exclude=" + etcBackupExclude, "-C", "/", "etc"}
}

// TarInstallCmd installs tar, which copies /etc, on a minimal install
// that lacks it (#137). EL: dnf (Debian always has tar).
var TarInstallCmd = []string{"dnf", "install", "-y", "tar"}

// DnfRefreshCmd downloads dnf's metadata before an upgrade
// (platform.Info.RefreshCmd on EL).
var DnfRefreshCmd = []string{"dnf", "makecache", "--refresh"}

// UpgradeCmd is the dnf command that installs updates. It doesn't refresh:
// the job's refresh step did, and the review was checked against that.
func UpgradeCmd(security bool) []string {
	c := []string{"dnf", "upgrade", "-y"}
	if security {
		c = append(c, "--security")
	}
	return c
}

// DnfCachedOpt makes dnf resolve with the metadata it has (Fedora: the
// metadata the review was checked against) and still download packages.
const DnfCachedOpt = "--setopt=cacheonly=metadata"

// Dnf5UpgradeCmd is Fedora's: UpgradeCmd from the checked metadata.
func Dnf5UpgradeCmd(security bool) []string { return append(UpgradeCmd(security), DnfCachedOpt) }

// Dnf5ResolveArgs is what dnf5 would do for an upgrade, answered no:
// refresh downloads the metadata first, cached resolves with what dnf has.
func Dnf5ResolveArgs(security, refresh, cached bool) []string {
	a := []string{"-q", "upgrade", "--assumeno"}
	if security {
		a = append(a, "--security")
	}
	if refresh {
		a = append(a, "--refresh")
	} else if cached {
		a = append(a, DnfCachedOpt)
	}
	return a
}

// RPMZFSArgs asks rpm for the OpenZFS packages only (the About line:
// DKMS or kmod, and the version), in RPMQueryFormat: a whole rpm -qa on
// every view of the System page kept rpm busy (#181).
var RPMZFSArgs = []string{"-q", "--qf", RPMQueryFormat, "zfs-dkms", "kmod-zfs", "zfs"}

func updatesRead(name string, args []string) bool {
	n := len(args)
	switch name {
	case "dnf":
		switch {
		case n == 2 && args[0] == "-q" && args[1] == "check-update":
		case n == 3 && args[0] == "-q" && args[1] == "check-update" && args[2] == "--refresh":
		case n >= 3 && args[0] == "-q" && args[1] == "upgrade" && args[2] == "--assumeno" && dnf5Resolve(args):
		case n == 4 && args[0] == "-q" && args[1] == "updateinfo" && args[2] == "list" && args[3] == "--updates":
		case n == 2 && args[0] == "history" && args[1] == "list":
		case n == 2 && args[0] == "needs-restarting" && args[1] == "-r":
		default:
			return false
		}
		return true
	case "apt-get":
		// the package lists (like dnf --refresh), and what an upgrade would do
		if slices.Equal(args, []string{"update"}) || slices.Equal(args, AptSimulateArgs) {
			return true
		}
		sec := append(append([]string{"-s", "-o", "Debug::NoLocking=1"}, aptSecurityOpts...), "upgrade", "--with-new-pkgs")
		return slices.Equal(args, sec)
	case "dpkg-query":
		// is ZFS built with DKMS (the About line)
		return slices.Equal(args, []string{"-W", "-f=${Version}", "zfs-dkms"})
	case "rpm":
		if n == 3 && args[0] == "-q" && args[1] == "--conflicts" && args[2] == "zfs-dkms" {
			return true // the newest kernel OpenZFS supports (Fedora: it conflicts with newer ones)
		}
		if n == 2 && args[0] == "-ql" {
			// the running kernel's modules package: does it ship Btrfs? (#135)
			v, ok := strings.CutPrefix(args[1], "kernel-modules-")
			return ok && KernelVersion(v)
		}
		return (n == 3 && args[0] == "-qa" && args[1] == "--qf" && args[2] == RPMQueryFormat) || slices.Equal(args, RPMZFSArgs)
	}
	return false
}

// updateJobCommand reports whether a job unit's command is one of an
// update's steps.
func updateJobCommand(inner []string) bool {
	if slices.Equal(inner, TarInstallCmd) {
		return true // before the copy of /etc, when tar is missing (#137)
	}
	if len(inner) == 7 && inner[0] == "tar" && inner[1] == "-czf" && etcBackupName.MatchString(inner[2]) &&
		inner[3] == "--exclude="+etcBackupExclude && inner[4] == "-C" && inner[5] == "/" && inner[6] == "etc" {
		return true
	}
	if slices.Equal(inner, DnfRefreshCmd) || slices.Equal(inner, UpgradeCmd(false)) || slices.Equal(inner, UpgradeCmd(true)) ||
		slices.Equal(inner, Dnf5UpgradeCmd(false)) || slices.Equal(inner, Dnf5UpgradeCmd(true)) {
		return true
	}
	// Debian: the package lists, then apt's upgrade
	if slices.Equal(inner, []string{"apt-get", "update"}) || slices.Equal(inner, AptUpgradeCmd(false)) || slices.Equal(inner, AptUpgradeCmd(true)) {
		return true
	}
	return packageInstallCommand(inner) // a Packrat release on a package install
}

func updatesWrite(name string, args []string) bool {
	if name == "mkdir" && len(args) == 2 && args[0] == "-p" && args[1] == EtcBackupDir {
		return true // where the copy of /etc goes; a fresh install lacks it (#137)
	}
	if name == "systemctl" && len(args) == 1 && (args[0] == "reboot" || args[0] == "poweroff") {
		return true
	}
	// restart packratd after a Packrat release was installed
	if name == RestartSelfCmd[0] && len(args) == len(RestartSelfCmd)-1 {
		same := true
		for i, a := range args {
			same = same && a == RestartSelfCmd[i+1]
		}
		if same {
			return true
		}
	}
	if name == "systemd-run" {
		if inner, ok := jobUnit(args); ok && updateJobCommand(inner) {
			return true
		}
	}
	return false
}

// JobUnitArgsPrivate is JobUnitArgs for a step whose files only root may
// read (UMask=0077): the copy of /etc.
func JobUnitArgsPrivate(unit, desc string, cmd []string) []string {
	a := JobUnitArgs(unit, desc, cmd)
	return append([]string{a[0], a[1], "-p", "UMask=0077"}, a[2:]...)
}

// dnf5Resolve: one of Dnf5ResolveArgs' forms.
func dnf5Resolve(args []string) bool {
	for _, sec := range []bool{false, true} {
		for _, mode := range [][2]bool{{false, false}, {true, false}, {false, true}} {
			if slices.Equal(args, Dnf5ResolveArgs(sec, mode[0], mode[1])) {
				return true
			}
		}
	}
	return false
}
