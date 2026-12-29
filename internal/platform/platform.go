// Package platform detects the host operating system and holds the
// distro-specific parts of Packrat (packages, firewall, SELinux, paths).
//
// EL10 (AlmaLinux, Rocky Linux) is the first supported platform; Debian
// 13 is second, Fedora 45 third. Other distributions are classified into a
// family but not supported (owner, 2026-12-16). See
// ARCHITECTURE.md.
package platform

import (
	"bufio"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Family groups distributions that share packaging and conventions.
type Family string

const (
	FamilyEL      Family = "el"
	FamilyDebian  Family = "debian"
	FamilyUnknown Family = "unknown"
)

// Info describes the host operating system.
type Info struct {
	ID         string `json:"id"`
	VersionID  string `json:"version_id"`
	PrettyName string `json:"pretty_name"`
	Family     Family `json:"family"`
	// Codename is the release's code name (VERSION_CODENAME: trixie), for
	// packages built per release.
	Codename string `json:"codename,omitempty"`
	// Supported is true for platforms Packrat implements and tests.
	Supported bool `json:"supported"`
}

// DefaultOSRelease is where the host's os-release file lives.
const DefaultOSRelease = "/etc/os-release"

// Detect reads an os-release file and classifies the platform.
func Detect(path string) (Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return Info{Family: FamilyUnknown}, err
	}
	defer f.Close()

	kv := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		kv[k] = strings.Trim(v, `"'`)
	}
	if err := sc.Err(); err != nil {
		return Info{Family: FamilyUnknown}, err
	}
	return classify(kv), nil
}

func classify(kv map[string]string) Info {
	info := Info{
		ID:         kv["ID"],
		VersionID:  kv["VERSION_ID"],
		PrettyName: kv["PRETTY_NAME"],
		Codename:   kv["VERSION_CODENAME"],
		Family:     FamilyUnknown,
	}
	ids := append([]string{kv["ID"]}, strings.Fields(kv["ID_LIKE"])...)
	for _, id := range ids {
		switch id {
		case "rhel", "centos", "fedora", "almalinux", "rocky":
			info.Family = FamilyEL
		case "debian", "ubuntu":
			info.Family = FamilyDebian
		}
		if info.Family != FamilyUnknown {
			break
		}
	}
	major, _, _ := strings.Cut(info.VersionID, ".")
	switch info.Family {
	case FamilyEL:
		// AlmaLinux and Rocky Linux 10; Fedora 45 (Phase 9). RHEL, CentOS
		// Stream, Oracle Linux and other releases aren't tested, so they
		// aren't supported (owner, 2026-12-16)
		switch kv["ID"] {
		case "almalinux", "rocky":
			info.Supported = major == "10"
		case "fedora":
			info.Supported = major == "45"
		}
	case FamilyDebian:
		// Debian 13 is the second platform (Phase 8); Debian-based
		// distros (Ubuntu …) aren't supported (owner, 2026-12-16), nor
		// are other Debian releases
		info.Supported = kv["ID"] == "debian" && major == "13"
	}
	return info
}

// Fedora: the EL family, with Fedora's differences (Phase 9): dnf5, no
// EPEL (restic, borgbackup, rclone and btrfs-progs are in its own repositories),
// OpenZFS's Fedora repository, Docker CE's Fedora repository.
func (i Info) Fedora() bool { return i.ID == "fedora" }

// MDAdmConf is where mdadm keeps its array list.
func (i Info) MDAdmConf() string {
	if i.Family == FamilyDebian {
		return "/etc/mdadm/mdadm.conf"
	}
	return "/etc/mdadm.conf"
}

// InitramfsPath is where a kernel's initramfs is (the boot loader loads
// it with the kernel: without it the kernel can't boot).
func (i Info) InitramfsPath(kver string) string {
	if i.Family == FamilyDebian {
		return "/boot/initrd.img-" + kver
	}
	return "/boot/initramfs-" + kver + ".img"
}

// InitramfsCmd rebuilds the initramfs so it picks up mdadm.conf.
func (i Info) InitramfsCmd() []string {
	if i.Family == FamilyDebian {
		return []string{"update-initramfs", "-u"}
	}
	return []string{"dracut", "-f"}
}

// DefaultKernelCmd prints the boot default kernel's image path (grubby).
// nil: the platform has no such command; see GRUBUpdateCmd.
func (i Info) DefaultKernelCmd() []string {
	if i.Family == FamilyEL {
		return []string{"grubby", "--default-kernel"}
	}
	return nil
}

// SetDefaultKernelCmd makes a kernel the boot default (nil: not with
// grubby).
func (i Info) SetDefaultKernelCmd(version string) []string {
	if i.Family == FamilyEL {
		return []string{"grubby", "--set-default", "/boot/vmlinuz-" + version}
	}
	return nil
}

// GRUBUpdateCmd regenerates grub.cfg on a platform whose boot default is
// set through GRUB's own configuration (Debian: GRUB_DEFAULT, the kernel
// guard's sys.GrubDropIn, then update-grub). nil: not this way.
func (i Info) GRUBUpdateCmd() []string {
	if i.Family == FamilyDebian {
		return []string{"update-grub"}
	}
	return nil
}

// GRUBConfig is the generated GRUB menu the boot default is read from.
const GRUBConfig = "/boot/grub/grub.cfg"

// GRUBEnv holds saved_entry when GRUB_DEFAULT=saved.
const GRUBEnv = "/boot/grub/grubenv"

// Share services (Samba, NFS) and the tools shares need, per family.

// SharePackage is the package that provides a share tool: "smb", "nfs" or "acl".
func (i Info) SharePackage(tool string) string {
	switch tool {
	case "smb":
		return "samba"
	case "nfs":
		if i.Family == FamilyDebian {
			return "nfs-kernel-server"
		}
		return "nfs-utils"
	case "acl":
		return "acl"
	case "avahi": // announces Time Machine shares to Macs (Bonjour)
		if i.Family == FamilyDebian {
			return "avahi-daemon"
		}
		return "avahi"
	}
	return ""
}

// ShareService is the systemd unit serving "smb" or "nfs".
func (i Info) ShareService(tool string) string {
	switch tool {
	case "smb":
		if i.Family == FamilyDebian {
			return "smbd"
		}
		return "smb"
	case "nfs":
		if i.Family == FamilyDebian {
			return "nfs-kernel-server"
		}
		return "nfs-server"
	case "avahi":
		return "avahi-daemon"
	}
	return ""
}

// InstallCmd installs one package without questions.
func (i Info) InstallCmd(pkg string) []string {
	if i.Family == FamilyDebian {
		return AptInstall(pkg)
	}
	return []string{"dnf", "install", "-y", pkg}
}

// InstallSteps installs one package, enabling EPEL first on EL for the
// packages that only EPEL has (restic: a fresh system has no EPEL).
func (i Info) InstallSteps(pkg string) [][]string {
	if i.Family == FamilyEL && !i.Fedora() && slices.Contains([]string{"restic", "borgbackup", "rclone", "btrfs-progs"}, pkg) {
		return [][]string{i.InstallCmd("epel-release"), i.InstallCmd(pkg)}
	}
	return [][]string{i.InstallCmd(pkg)}
}

// SELinux reports whether the family uses SELinux booleans for shares.
func (i Info) SELinux() bool { return i.Family == FamilyEL }

// SSHService is the systemd unit of the OpenSSH server.
func (i Info) SSHService() string {
	if i.Family == FamilyDebian {
		return "ssh"
	}
	return "sshd"
}

// RrsyncPackage provides /usr/bin/rrsync, which limits an rsync key to
// one folder. Debian ships it in the rsync package itself.
func (i Info) RrsyncPackage() string {
	if i.Family == FamilyDebian {
		return "rsync"
	}
	return "rsync-rrsync"
}

// System updates (Phase 5). EL uses dnf; Debian apt (Phase 8, Q17): the
// same flow, apt's history instead of an undo.

// PackageUpdates reports whether Packrat can list and install package
// updates (dnf, apt) on this system.
func (i Info) PackageUpdates() bool { return i.Family == FamilyEL || i.Family == FamilyDebian }

// UpdateTool names the package manager that installs updates.
func (i Info) UpdateTool() string {
	if i.Family == FamilyDebian {
		return "apt"
	}
	return "dnf"
}

// AptSecurityList holds the system's own one-line security-archive
// entries, and AptSecuritySources (in the AptSecurityParts folder) its
// deb822 ones: a security-only upgrade uses them as apt's only sources.
// Packrat writes both from apt's sources before each such upgrade.
const (
	AptSecurityList    = "/etc/packrat/apt-security.list"
	AptSecurityParts   = "/etc/packrat/apt-security.d"
	AptSecuritySources = AptSecurityParts + "/security.sources"
)

// aptSecurityOpts make the security entries apt's only sources.
var aptSecurityOpts = []string{"-o", "Dir::Etc::SourceList=" + AptSecurityList, "-o", "Dir::Etc::SourceParts=" + AptSecurityParts}

// aptUpgradeOpts: no questions, keep changed config files (Packrat and
// the owner edit smb.conf, exports, …).
var aptUpgradeOpts = []string{"-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold"}

// AptSimulateCmd lists what an upgrade would do, changing nothing.
var AptSimulateCmd = []string{"apt-get", "-s", "-o", "Debug::NoLocking=1", "upgrade", "--with-new-pkgs"}

// AptSecuritySimulateCmd lists what a security-only upgrade would do.
var AptSecuritySimulateCmd = append(append([]string{"apt-get", "-s", "-o", "Debug::NoLocking=1"}, aptSecurityOpts...), "upgrade", "--with-new-pkgs")

// RefreshCmd downloads the package lists before an upgrade, as a step of
// its own: the job then checks that the upgrade still installs what was
// reviewed before it runs (#172), so the upgrade itself never downloads
// newer lists (nil: not supported on this family).
func (i Info) RefreshCmd() []string {
	switch i.Family {
	case FamilyDebian:
		return []string{"apt-get", "update"}
	case FamilyEL:
		return []string{"dnf", "makecache", "--refresh"}
	}
	return nil
}

// SystemUpdates reports whether Packrat updates the system here.
func (i Info) SystemUpdates() bool { return i.PackageUpdates() }

// UpgradeCmd installs every update, or only security updates (nil: not
// supported on this family yet).
func (i Info) UpgradeCmd(security bool) []string {
	if i.Family == FamilyDebian {
		// --with-new-pkgs: a new kernel comes as a new package; upgrade
		// never removes one. Security: only the security archive's
		// entries as sources (what unattended-upgrades does by origin).
		c := append([]string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "-y"}, aptUpgradeOpts...)
		if security {
			c = append(c, aptSecurityOpts...)
		}
		return append(c, "upgrade", "--with-new-pkgs")
	}
	if i.Family != FamilyEL {
		return nil
	}
	// no --refresh: the job's refresh step downloaded the metadata it
	// checked the review against
	c := []string{"dnf", "upgrade", "-y"}
	if security {
		c = append(c, "--security")
	}
	if i.Fedora() {
		// resolve with the metadata the review was checked against, so dnf
		// installs the transaction reviewed (#176); packages still download
		// and their signatures are checked
		c = append(c, "--setopt=cacheonly=metadata")
	}
	return c
}

// UndoHint is how to put back the packages an update installed.
func (i Info) UndoHint(id int) string {
	if i.Family != FamilyEL || id <= 0 {
		return ""
	}
	return "dnf history undo " + strconv.Itoa(id)
}

// PackageTransaction identifies commands that must run to completion.
func PackageTransaction(cmd []string) bool {
	if len(cmd) > 0 && cmd[0] == "env" {
		cmd = cmd[1:]
		for len(cmd) > 0 && strings.Contains(cmd[0], "=") {
			cmd = cmd[1:]
		}
	}
	if len(cmd) < 2 {
		return false
	}
	switch cmd[0] {
	case "dnf", "apt-get", "apt", "dpkg", "rpm":
		return !slices.Equal(cmd, AptUpdate)
	}
	return false
}
