package platform

import (
	"path"
	"strconv"

	"packrat/internal/sys"
)

// Storage tools (owner request 2026-12-05): what a fresh system needs for
// each engine, and how this family installs it. The steps are the ones
// the dev VMs are built with (dev/vm/files/guest-provision.sh): EL10, and
// Debian 13 from Phase 8.

// Sources. Packages from the distribution, the OpenZFS repo (EL) and
// Docker's repo (EL) are checked against their signing keys by dnf or apt;
// the mergerfs and SnapRAID packages (unsigned upstream) come over HTTPS
// from their GitHub releases, on Debian too (owner, 2026-12-07): by
// default the versions Packrat is tested with, or upstream's latest when
// asked (owner, 2026-12-06). make bump-tools moves the tested versions to
// upstream's latest everywhere (here, the dev VMs, docs).
const (
	ZFSReleaseRPM = "https://zfsonlinux.org/epel/zfs-release-2-8.el10.noarch.rpm"
	DockerRepo    = "https://download.docker.com/linux/rhel/docker-ce.repo"

	MergerfsVersion = "2.42.0" // tested
	SnapRAIDVersion = "15.2"   // tested

	// MergerfsFedora is the newest Fedora release the tested mergerfs has
	// an upstream RPM for: upstream builds come after a Fedora release,
	// so a newer Fedora installs this one's (make bump-tools updates it).
	MergerfsFedora = 44

	// Fedora (Phase 9): Docker CE's repository; OpenZFS's per release.
	DockerFedoraRepo = "https://download.docker.com/linux/fedora/docker-ce.repo"

	// SnapRAIDBridgeVersion rewrites a content file an older SnapRAID
	// wrote: 15.x reads only what 14.x or later wrote (owner, 2026-12-07).
	SnapRAIDBridgeVersion = "14.10"
	// SnapRAIDBridgeBelow: a SnapRAID older than this major version wrote
	// a content file the tested version can't read.
	SnapRAIDBridgeBelow = 14
)

// ToolDir is where Packrat keeps the upstream .debs it downloads (Debian:
// apt can't install from a URL).
const ToolDir = "/var/lib/packrat/tools"

// DebianContribFile enables Debian's contrib component, where OpenZFS
// is, when the system's sources don't have it.
const DebianContribFile = "/etc/apt/sources.list.d/packrat-contrib.sources"

// DebianContrib is DebianContribFile's content for a release (trixie).
func DebianContrib(codename string) string {
	return "# Debian's contrib component, for OpenZFS. Added by Packrat (Storage tools).\n" +
		"Types: deb\nURIs: http://deb.debian.org/debian\nSuites: " + codename + " " + codename + "-updates\nComponents: contrib\nSigned-By: /usr/share/keyrings/debian-archive-keyring.gpg\n\n" +
		"Types: deb\nURIs: http://security.debian.org/debian-security\nSuites: " + codename + "-security\nComponents: contrib\nSigned-By: /usr/share/keyrings/debian-archive-keyring.gpg\n"
}

// Docker CE on Debian (owner, 2026-12-07): Docker's signing key and
// repository, added unless the system's sources already use it.
const (
	DockerDebianKeyURL = "https://download.docker.com/linux/debian/gpg"
	DockerKeyFile      = "/etc/apt/keyrings/docker.asc"
	DockerSourcesFile  = "/etc/apt/sources.list.d/docker.sources"
)

// DockerDebianSources is DockerSourcesFile's content for a release.
func DockerDebianSources(codename string) string {
	return "# Docker CE, for the Docker page. Added by Packrat (Storage tools).\n" +
		"Types: deb\nURIs: https://download.docker.com/linux/debian\nSuites: " + codename + "\nComponents: stable\nArchitectures: amd64\nSigned-By: " + DockerKeyFile + "\n"
}

// DockerKeyCmd downloads Docker's signing key for apt.
var DockerKeyCmd = []string{"curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", DockerKeyFile, DockerDebianKeyURL}

// ZFSFedoraReleaseRPM is OpenZFS's repository package for a Fedora
// release (VERSION_ID: 45).
func ZFSFedoraReleaseRPM(release string) string {
	return "https://zfsonlinux.org/fedora/zfs-release-3-2.fc" + release + ".noarch.rpm"
}

// MergerfsFedoraURL is a mergerfs release's RPM for Fedora fc (44).
func MergerfsFedoraURL(v string, fc int) string {
	return "https://github.com/trapexit/mergerfs/releases/download/" + v + "/mergerfs-" + v + "-1.fc" + strconv.Itoa(fc) + ".x86_64.rpm"
}

// mergerfsFedora is the Fedora release whose mergerfs RPM this Fedora
// installs: its own, up to MergerfsFedora.
func (i Info) mergerfsFedora() int {
	n, err := strconv.Atoi(i.VersionID)
	if err != nil || n > MergerfsFedora {
		return MergerfsFedora
	}
	return n
}

// MergerfsURL and SnapRAIDURL are a release's EL10 RPM.
func MergerfsURL(v string) string {
	return "https://github.com/trapexit/mergerfs/releases/download/" + v + "/mergerfs-" + v + "-1.el10.x86_64.rpm"
}
func SnapRAIDURL(v string) string {
	return "https://github.com/amadvance/snapraid/releases/download/v" + v + "/snapraid-" + v + "-1.x86_64.rpm"
}

// MergerfsDebURL and SnapRAIDDebURL are a release's Debian package (amd64);
// mergerfs builds one per Debian release (codename: trixie).
func MergerfsDebURL(v, codename string) string {
	return "https://github.com/trapexit/mergerfs/releases/download/" + v + "/mergerfs_" + v + ".debian-" + codename + "_amd64.deb"
}
func SnapRAIDDebURL(v string) string {
	return "https://github.com/amadvance/snapraid/releases/download/v" + v + "/snapraid_" + v + "-1_amd64.deb"
}

// The tested versions' RPMs.
var (
	MergerfsRPM = MergerfsURL(MergerfsVersion)
	SnapRAIDRPM = SnapRAIDURL(SnapRAIDVersion)
)

// ToolURL is the package of SnapRAID or mergerfs (key) at version v that
// this family installs ("" for other tools or families).
func (i Info) ToolURL(key, v string) string {
	switch {
	case i.Family == FamilyEL && key == "snapraid":
		return SnapRAIDURL(v)
	case i.Family == FamilyEL && key == "mergerfs" && i.Fedora():
		return MergerfsFedoraURL(v, i.mergerfsFedora())
	case i.Family == FamilyEL && key == "mergerfs":
		return MergerfsURL(v)
	case i.Family == FamilyDebian && key == "snapraid":
		return SnapRAIDDebURL(v)
	case i.Family == FamilyDebian && key == "mergerfs" && i.Codename != "":
		return MergerfsDebURL(v, i.Codename)
	}
	return ""
}

// AptInstall installs Debian packages (or downloaded .debs) without
// questions.
func AptInstall(pkgs ...string) []string {
	return append([]string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y"}, pkgs...)
}

// AptUpdate refreshes apt's package lists (a fresh system's may be old).
var AptUpdate = []string{"apt-get", "update"}

// ToolVersionSteps install SnapRAID or mergerfs (key) at version v from
// its GitHub release; downgrade goes back to an older one (#142). nil:
// not here.
func (i Info) ToolVersionSteps(key, v string, downgrade bool) [][]string {
	u := i.ToolURL(key, v)
	if u == "" {
		return nil
	}
	if i.Family == FamilyDebian {
		file := ToolDir + "/" + path.Base(u)
		inst := AptInstall(file)
		if downgrade {
			inst = AptInstall("--allow-downgrades", file)
		}
		return [][]string{{"curl", "-fsSL", "--proto", "=https", "--create-dirs", "-o", file, u}, inst}
	}
	if downgrade {
		return [][]string{{"dnf", "downgrade", "-y", u}}
	}
	return [][]string{{"dnf", "install", "-y", u}}
}

// PackageVersionCmd prints an installed package's version (for a tool
// that doesn't print its own: Debian's SnapRAID 12.4 says "vnone").
func (i Info) PackageVersionCmd(pkg string) []string {
	switch i.Family {
	case FamilyDebian:
		return []string{"dpkg-query", "-W", "-f=${Version}", pkg}
	case FamilyEL:
		return []string{"rpm", "-q", "--qf", "%{VERSION}", pkg}
	}
	return nil
}

// ToolsSupported: Packrat installs storage tools here: a supported
// platform (owner, 2026-12-16: not RHEL, CentOS Stream or Oracle Linux,
// though they're in the EL family).
func (i Info) ToolsSupported() bool {
	return i.Supported && (i.Family == FamilyEL || i.Family == FamilyDebian)
}

// ToolManager names the package manager in notes ("dnf", "apt").
func (i Info) ToolManager() string {
	if i.Family == FamilyDebian {
		return "apt"
	}
	return "dnf"
}

// ToolSteps are the commands that install a tool, in order, each run as
// a job step (nil: Packrat doesn't install it here). kernel is the running
// kernel (uname -r), for DKMS.
func (i Info) ToolSteps(key, kernel string) [][]string {
	switch i.Family {
	case FamilyEL:
		return i.elToolSteps(key, kernel)
	case FamilyDebian:
		return i.debianToolSteps(key, kernel)
	}
	return nil
}

// fedoraToolSteps are where Fedora differs from EL10 (Phase 9): no EPEL
// or CRB, OpenZFS's Fedora repository, Btrfs in the kernel, Docker's
// Fedora repository added with dnf5's syntax. nil: as on EL10.
func (i Info) fedoraToolSteps(key, kernel string) [][]string {
	switch key {
	case "zfs":
		if i.VersionID == "" {
			return nil
		}
		return [][]string{
			{"dnf", "install", "-y", "kernel-devel-" + kernel},
			{"dnf", "install", "-y", ZFSFedoraReleaseRPM(i.VersionID)},
			{"dnf", "install", "-y", "zfs"}, // builds the module for the running kernel (DKMS)
			{"modprobe", "zfs"},
		}
	case "restic", "rclone":
		return [][]string{{"dnf", "install", "-y", key}}
	case "borg":
		return [][]string{{"dnf", "install", "-y", "borgbackup"}}
	case "btrfs": // Fedora's kernel has Btrfs (its root is Btrfs)
		return [][]string{{"dnf", "install", "-y", "btrfs-progs"}}
	case "docker":
		return [][]string{
			{"dnf", "install", "-y", "iptables-nft"},
			{"systemctl", "try-restart", "firewalld"},
			{"dnf", "config-manager", "addrepo", "--overwrite", "--from-repofile=" + DockerFedoraRepo},
			{"dnf", "install", "-y", "docker-ce", "docker-ce-cli", "containerd.io", "docker-compose-plugin"},
			{"systemctl", "enable", "--now", "docker"},
		}
	}
	return nil
}

func (i Info) debianToolSteps(key, kernel string) [][]string {
	apt := func(pkgs ...string) [][]string { return [][]string{AptUpdate, AptInstall(pkgs...)} }
	switch key {
	case "zfs": // contrib (tools.Plan adds it when missing), built for the running kernel with DKMS
		if kernel == "" {
			return nil
		}
		// the running kernel's headers, and its flavor's metapackage so
		// each new kernel brings its own headers and DKMS builds ZFS for
		// it (without it the guard keeps the old kernel for good)
		headers := []string{"linux-headers-" + kernel}
		if f := sys.DebianKernelFlavor(kernel); f != "" {
			headers = append(headers, "linux-headers-"+f)
		}
		return [][]string{
			AptUpdate,
			AptInstall(headers...),
			AptInstall("zfs-dkms", "zfsutils-linux"),
			{"modprobe", "zfs"},
		}
	case "mdadm", "gdisk", "xfsprogs", "e2fsprogs", "attr", "ledmon", "rsync", "restic", "rclone":
		return apt(key)
	case "borg":
		return apt("borgbackup")
	case "btrfs": // Debian's kernel has the module
		return apt("btrfs-progs")
	case "smart":
		return apt("smartmontools")
	case "snapraid":
		return i.ToolVersionSteps("snapraid", SnapRAIDVersion, false)
	case "mergerfs": // the .deb depends on fuse3: apt brings it
		return append([][]string{AptUpdate}, i.ToolVersionSteps("mergerfs", MergerfsVersion, false)...)
	case "docker": // Docker CE (its repository: tools.Plan adds it when missing)
		return [][]string{AptUpdate, AptInstall("docker-ce", "docker-ce-cli", "containerd.io", "docker-compose-plugin"), {"systemctl", "enable", "--now", "docker"}}
	}
	return nil
}

func (i Info) elToolSteps(key, kernel string) [][]string {
	if i.Fedora() {
		if s := i.fedoraToolSteps(key, kernel); s != nil {
			return s
		}
	}
	switch key {
	case "zfs":
		return [][]string{
			{"dnf", "install", "-y", "epel-release"}, // DKMS
			{"dnf", "config-manager", "--set-enabled", "crb"},
			{"dnf", "install", "-y", "kernel-devel-" + kernel},
			{"dnf", "install", "-y", ZFSReleaseRPM},
			{"dnf", "install", "-y", "zfs"}, // builds the module for the running kernel (DKMS)
			{"modprobe", "zfs"},
		}
	case "mdadm":
		return [][]string{{"dnf", "install", "-y", "mdadm"}}
	case "snapraid":
		return i.ToolVersionSteps("snapraid", SnapRAIDVersion, false)
	case "smart":
		return [][]string{{"dnf", "install", "-y", "smartmontools"}}
	case "gdisk", "xfsprogs", "e2fsprogs", "attr", "ledmon":
		return [][]string{{"dnf", "install", "-y", key}}
	case "rsync": // rrsync: what limits an rsync key to its folder
		return [][]string{{"dnf", "install", "-y", "rsync"}, {"dnf", "install", "-y", "rsync-rrsync"}}
	case "restic": // EPEL
		return [][]string{{"dnf", "install", "-y", "epel-release"}, {"dnf", "install", "-y", "restic"}}
	case "borg": // EPEL
		return [][]string{{"dnf", "install", "-y", "epel-release"}, {"dnf", "install", "-y", "borgbackup"}}
	case "btrfs": // EPEL (Phase 6); the module comes with AlmaLinux's kernel-modules (#135)
		steps := [][]string{{"dnf", "install", "-y", "epel-release"}, {"dnf", "install", "-y", "btrfs-progs"}}
		if kernel != "" {
			steps = append(steps, []string{"dnf", "install", "-y", "kernel-modules-" + kernel},
				[]string{"depmod", "-a", kernel}, // a module modules.dep doesn't list isn't found
				[]string{"modprobe", "btrfs"})
		}
		return steps
	case "rclone": // EPEL (#115)
		return [][]string{{"dnf", "install", "-y", "epel-release"}, {"dnf", "install", "-y", "rclone"}}
	case "mergerfs":
		return append([][]string{{"dnf", "install", "-y", "fuse3"}}, i.ToolVersionSteps("mergerfs", MergerfsVersion, false)...)
	case "docker":
		return [][]string{
			// firewalld makes Docker's NAT rules through its direct interface,
			// which needs the iptables tools; minimal EL10 installs lack them
			// and docker-ce doesn't pull them in (#124). firewalld notices
			// them only after a restart.
			{"dnf", "install", "-y", "iptables-nft"},
			{"systemctl", "try-restart", "firewalld"},
			{"dnf", "config-manager", "--add-repo", DockerRepo},
			{"dnf", "install", "-y", "docker-ce", "docker-ce-cli", "containerd.io", "docker-compose-plugin"},
			{"systemctl", "enable", "--now", "docker"},
		}
	}
	return nil
}

// ToolSource says where a tool comes from on this family ("" = the
// distribution itself).
func (i Info) ToolSource(key string) string {
	switch key {
	case "snapraid":
		return "its GitHub release (" + SnapRAIDVersion + ", the version Packrat is tested with)"
	case "mergerfs":
		if i.Fedora() {
			return "its GitHub release (" + MergerfsVersion + ", the version Packrat is tested with; its Fedora " + strconv.Itoa(i.mergerfsFedora()) + " RPM)"
		}
		return "its GitHub release (" + MergerfsVersion + ", the version Packrat is tested with)"
	}
	if i.Family == FamilyDebian {
		switch key {
		case "zfs":
			return "Debian's contrib component, built for the running kernel with DKMS"
		case "docker":
			return "Docker's repository (download.docker.com)"
		}
		return ""
	}
	if i.Fedora() {
		switch key {
		case "zfs":
			return "the OpenZFS repository for Fedora (zfsonlinux.org), built for the running kernel with DKMS"
		case "docker":
			return "Docker's repository (download.docker.com)"
		}
		return ""
	}
	switch key {
	case "zfs":
		return "the OpenZFS repository (zfsonlinux.org), built for the running kernel with DKMS; EPEL and CRB for DKMS"
	case "btrfs", "restic", "borg", "rclone":
		return "EPEL"
	case "docker":
		return "Docker's repository (download.docker.com)"
	}
	return ""
}

// DistroName names the distribution's own packages ("AlmaLinux", "Debian").
func (i Info) DistroName() string {
	switch i.ID {
	case "debian":
		return "Debian"
	case "almalinux":
		return "AlmaLinux"
	case "rocky":
		return "Rocky Linux"
	case "rhel":
		return "RHEL"
	case "fedora":
		return "Fedora"
	}
	if i.PrettyName != "" {
		return i.PrettyName
	}
	return "the distribution"
}
