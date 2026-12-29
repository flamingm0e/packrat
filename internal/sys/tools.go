package sys

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// Storage tools (owner request 2026-12-05): the commands that install
// what a fresh system needs for each engine, each run as a step of a job
// (a transient unit). Exact shapes only: these package names, these
// pinned URLs (they must match platform's constants: the test checks).

var toolPackages = map[string]bool{"epel-release": true, "zfs": true, "mdadm": true, "smartmontools": true, "fuse3": true, "rclone": true, "btrfs-progs": true, "iptables-nft": true,
	"gdisk": true, "xfsprogs": true, "e2fsprogs": true, "attr": true, "ledmon": true, "rsync": true, "rsync-rrsync": true, "restic": true, "borgbackup": true}

// ToolURLs are the only remote RPMs Packrat installs by exact URL; SnapRAID
// and mergerfs come from their GitHub releases, any version (the tested one
// by default, upstream's latest when asked), matched by ToolReleaseURL.
var ToolURLs = map[string]bool{
	"https://zfsonlinux.org/epel/zfs-release-2-8.el10.noarch.rpm": true,
}

// zfsFedoraRelease: OpenZFS's repository package for a Fedora release.
var zfsFedoraRelease = regexp.MustCompile(`^https://zfsonlinux\.org/fedora/zfs-release-3-2\.fc[0-9]{2}\.noarch\.rpm$`)

var toolReleaseURLs = []*regexp.Regexp{
	// Fedora (Phase 9): mergerfs builds one RPM per Fedora release
	regexp.MustCompile(`^https://github\.com/trapexit/mergerfs/releases/download/([0-9]{1,4}(\.[0-9]{1,4}){1,3})/mergerfs-([0-9]{1,4}(\.[0-9]{1,4}){1,3})-1\.fc[0-9]{2}\.x86_64\.rpm$`),
	regexp.MustCompile(`^https://github\.com/trapexit/mergerfs/releases/download/([0-9]{1,4}(\.[0-9]{1,4}){1,3})/mergerfs-([0-9]{1,4}(\.[0-9]{1,4}){1,3})-1\.el10\.x86_64\.rpm$`),
	regexp.MustCompile(`^https://github\.com/amadvance/snapraid/releases/download/v([0-9]{1,4}(\.[0-9]{1,4}){1,3})/snapraid-([0-9]{1,4}(\.[0-9]{1,4}){1,3})-1\.x86_64\.rpm$`),
	// Debian (Phase 8, owner 2026-12-07)
	regexp.MustCompile(`^https://github\.com/trapexit/mergerfs/releases/download/([0-9]{1,4}(\.[0-9]{1,4}){1,3})/mergerfs_([0-9]{1,4}(\.[0-9]{1,4}){1,3})\.debian-[a-z]{3,16}_amd64\.deb$`),
	regexp.MustCompile(`^https://github\.com/amadvance/snapraid/releases/download/v([0-9]{1,4}(\.[0-9]{1,4}){1,3})/snapraid_([0-9]{1,4}(\.[0-9]{1,4}){1,3})-1_amd64\.deb$`),
}

// ToolDebDir is where downloaded upstream .debs go (platform.ToolDir).
const ToolDebDir = "/var/lib/packrat/tools"

// toolDebFile: a SnapRAID or mergerfs .deb downloaded into ToolDebDir.
var toolDebFile = regexp.MustCompile(`^` + ToolDebDir + `/(mergerfs_[0-9]{1,4}(\.[0-9]{1,4}){1,3}\.debian-[a-z]{3,16}|snapraid_[0-9]{1,4}(\.[0-9]{1,4}){1,3}-1)_amd64\.deb$`)

// DebianContribFile is the apt sources file Storage tools writes to
// enable contrib (OpenZFS) on Debian (platform.DebianContribFile).
const DebianContribFile = "/etc/apt/sources.list.d/packrat-contrib.sources"

// debToolPackages are the Debian packages Storage tools installs.
var debToolPackages = map[string]bool{"zfs-dkms": true, "zfsutils-linux": true, "mdadm": true, "btrfs-progs": true, "smartmontools": true,
	"gdisk": true, "xfsprogs": true, "e2fsprogs": true, "attr": true, "ledmon": true, "rsync": true, "restic": true, "borgbackup": true, "rclone": true,
	"docker-ce": true, "docker-ce-cli": true, "containerd.io": true, "docker-compose-plugin": true,
	"curl": true, "ca-certificates": true} // curl downloads Docker's key and upstream .debs: a minimal Debian has none

// DebianHeaderFlavors are the kernel flavors whose headers metapackage
// (linux-headers-<flavor>) Packrat installs with OpenZFS: every new
// kernel of that flavor then brings its headers, so DKMS builds ZFS for
// it.
var DebianHeaderFlavors = map[string]bool{"amd64": true, "cloud-amd64": true, "rt-amd64": true, "arm64": true, "cloud-arm64": true, "rt-arm64": true}

var debKernelFlavor = regexp.MustCompile(`\+deb[0-9]+-([a-z0-9-]+)$`)

// DebianKernelFlavor is a Debian kernel release's flavor
// ("6.12.118+deb13-amd64" → "amd64"; "" when it isn't one Packrat knows).
func DebianKernelFlavor(kernel string) string {
	m := debKernelFlavor.FindStringSubmatch(kernel)
	if m == nil || !DebianHeaderFlavors[m[1]] {
		return ""
	}
	return m[1]
}

// HeadersMetaCmd asks dpkg whether a headers metapackage is installed.
func HeadersMetaCmd(flavor string) []string {
	return []string{"dpkg-query", "-W", "-f=${Status}", "linux-headers-" + flavor}
}

// Docker CE on Debian: its signing key and sources file
// (platform.DockerKeyFile, DockerSourcesFile).
const (
	DockerKeyFile     = "/etc/apt/keyrings/docker.asc"
	DockerSourcesFile = "/etc/apt/sources.list.d/docker.sources"
)

// aptCommand strips the environment Packrat runs apt-get with: the
// rest is checked like apt-get on its own.
func aptCommand(name string, args []string) (string, []string) {
	if name == "env" && len(args) > 2 && args[0] == "DEBIAN_FRONTEND=noninteractive" && args[1] == "apt-get" {
		return "apt-get", args[2:]
	}
	return name, args
}

// debToolInstall: apt-get install -y <packages>, or one downloaded .deb
// (with --allow-downgrades to go back to the tested version, #142).
func debToolInstall(a []string) bool {
	if len(a) < 3 || a[0] != "install" || a[1] != "-y" {
		return false
	}
	p := a[2:]
	if len(p) == 2 && p[0] == "--allow-downgrades" {
		return toolDebFile.MatchString(p[1])
	}
	if len(p) == 1 && toolDebFile.MatchString(p[0]) {
		return true
	}
	for _, x := range p {
		if v, ok := strings.CutPrefix(x, "linux-headers-"); ok && (KernelVersion(v) || DebianHeaderFlavors[v]) {
			continue // the running kernel's headers, and its flavor's metapackage, for DKMS
		}
		if !debToolPackages[x] {
			return false
		}
	}
	return len(p) > 0
}

// ToolReleaseURL: a SnapRAID or mergerfs release's EL10 RPM or Debian
// package, the same version in the folder and the file name.
func ToolReleaseURL(u string) bool {
	for _, re := range toolReleaseURLs {
		if m := re.FindStringSubmatch(u); m != nil && m[1] == m[3] {
			return true
		}
	}
	return false
}

const (
	toolDockerRepo       = "https://download.docker.com/linux/rhel/docker-ce.repo"
	toolDockerFedoraRepo = "https://download.docker.com/linux/fedora/docker-ce.repo"
)

// toolCommand reports whether a job unit's command installs a storage tool.
func toolCommand(c []string) bool {
	if len(c) == 0 {
		return false
	}
	if name, a := aptCommand(c[0], c[1:]); name == "apt-get" {
		return slices.Equal(a, []string{"update"}) || debToolInstall(a)
	}
	n := len(c)
	switch {
	case n == 8 && c[0] == "curl" && slices.Equal(c[1:6], []string{"-fsSL", "--proto", "=https", "--create-dirs", "-o"}):
		if c[6] == DockerKeyFile {
			return c[7] == "https://download.docker.com/linux/debian/gpg" // Docker's apt signing key
		}
		// an upstream .deb into Packrat's folder, under its own name
		return ToolReleaseURL(c[7]) && c[6] == ToolDebDir+"/"+path.Base(c[7]) && toolDebFile.MatchString(c[6])
	case n == 4 && c[0] == "dnf" && c[1] == "install" && c[2] == "-y":
		p := c[3]
		if toolPackages[p] || ToolURLs[p] || ToolReleaseURL(p) || zfsFedoraRelease.MatchString(p) {
			return true
		}
		if v, ok := strings.CutPrefix(p, "kernel-devel-"); ok && KernelVersion(v) {
			return true
		}
		if v, ok := strings.CutPrefix(p, "kernel-modules-"); ok && KernelVersion(v) {
			return true // a kernel's modules: Btrfs (#135), Docker on every kernel (Phase 12)
		}
		if v, ok := strings.CutPrefix(p, "kernel-modules-extra-"); ok && KernelVersion(v) {
			return true // Docker's netfilter modules on every kernel (Phase 12: Rocky)
		}
	case n == 4 && c[0] == "dnf" && c[1] == "downgrade" && c[2] == "-y" && ToolReleaseURL(c[3]):
		return true // back to the tested SnapRAID or mergerfs (#142)
	case n == 7 && c[0] == "dnf" && c[1] == "install" && c[2] == "-y" &&
		slices.Equal(c[3:], []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-compose-plugin"}):
		return true
	case n == 4 && c[0] == "dnf" && c[1] == "config-manager" && c[2] == "--set-enabled" && c[3] == "crb":
		return true
	case n == 4 && c[0] == "dnf" && c[1] == "config-manager" && c[2] == "--add-repo" && c[3] == toolDockerRepo:
		return true
	case n == 5 && c[0] == "dnf" && c[1] == "config-manager" && c[2] == "addrepo" && c[3] == "--overwrite" && c[4] == "--from-repofile="+toolDockerFedoraRepo:
		return true // dnf5 (Fedora)
	case n == 4 && c[0] == "dnf" && c[1] == "reinstall" && c[2] == "-y":
		v, ok := strings.CutPrefix(c[3], "kernel-modules-")
		return ok && KernelVersion(v) // the running kernel's modules, files restored (#135)
	case n == 3 && c[0] == "depmod" && c[1] == "-a" && KernelVersion(c[2]):
		return true // index the kernel's modules (#135)
	case n == 2 && c[0] == "modprobe" && (c[1] == "zfs" || c[1] == "btrfs"):
		return true
	case n == 4 && c[0] == "systemctl" && c[1] == "enable" && c[2] == "--now" && c[3] == "docker":
		return true
	case openIPMIOff(c[0], c[1:]): // after Debian's ledmon, without a BMC
		return true
	case n == 3 && c[0] == "systemctl" && c[1] == "try-restart" && c[2] == "firewalld":
		return true // after iptables-nft: firewalld can then make Docker's rules (#124)
	}
	return false
}

// toolsRead: is a tool installed (its version)?
func toolsRead(name string, args []string) bool {
	// every tool in Storage tools needs its --version here or in Allowed's
	// list: a refused probe reads as "not installed" (#127: rclone)
	// an installed SnapRAID's or mergerfs's package version, when the
	// program doesn't print one (Debian's SnapRAID 12.4: "vnone")
	if name == "dpkg-query" && len(args) == 3 && args[0] == "-W" && args[1] == "-f=${Version}" && (args[2] == "snapraid" || args[2] == "mergerfs") {
		return true
	}
	// is Debian's kernel headers metapackage there (new kernels get ZFS)
	if name == "dpkg-query" && len(args) == 3 && args[0] == "-W" && args[1] == "-f=${Status}" && DebianHeaderFlavors[strings.TrimPrefix(args[2], "linux-headers-")] && strings.HasPrefix(args[2], "linux-headers-") {
		return true
	}
	if name == "rpm" && len(args) == 4 && args[0] == "-q" && args[1] == "--qf" && args[2] == "%{VERSION}" && (args[3] == "snapraid" || args[3] == "mergerfs") {
		return true
	}
	if len(args) != 1 {
		return false
	}
	switch args[0] {
	case "--version":
		return slices.Contains([]string{"smartctl", "docker", "iptables", "rclone", "sgdisk", "setfattr", "ledctl", "rsync", "wipefs", "udevadm", "mkfs.btrfs", "tar", "curl", "borg"}, name)
	case "-V":
		return name == "mkfs.xfs" || name == "mkfs.ext4" || name == "mkfs.exfat"
	case "version":
		return name == "restic"
	}
	return false
}
