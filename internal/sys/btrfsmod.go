package sys

import (
	"context"
	"sort"
	"strings"
)

// Btrfs module states (#135): the folder kernel/fs/btrfs can exist
// without its module. On AlmaLinux 10 the folder comes with
// kernel-modules-core and btrfs.ko with kernel-modules, so a system
// without kernel-modules has the folder, mkfs.btrfs works, and mount
// fails with "unknown filesystem type 'btrfs'".
const (
	BtrfsModuleOK        = ""          // loaded, built in, or its file is there
	BtrfsModuleMissing   = "missing"   // this kernel has one, but its file isn't there
	BtrfsModuleUnindexed = "unindexed" // its file is there, but modules.dep doesn't list it (depmod didn't run)
	BtrfsModuleAbsent    = "absent"    // this kernel has none (Rocky Linux, RHEL)
)

// BtrfsModule says whether the running kernel can mount Btrfs, and the
// running kernel's version.
func BtrfsModule(r Runner) (state, kernel string) {
	if fs, err := r.ReadFile("/proc/filesystems"); err == nil && strings.Contains(string(fs), "\tbtrfs\n") {
		return BtrfsModuleOK, ""
	}
	rel, _ := r.ReadFile("/proc/sys/kernel/osrelease")
	kernel = strings.TrimSpace(string(rel))
	if kernel == "" {
		return BtrfsModuleAbsent, ""
	}
	dir := "/lib/modules/" + kernel
	if b, err := r.ReadFile(dir + "/modules.builtin"); err == nil && strings.Contains(string(b), "kernel/fs/btrfs/btrfs.ko") {
		return BtrfsModuleOK, kernel
	}
	if files, _ := r.Glob(dir + "/kernel/fs/btrfs/btrfs.ko*"); len(files) > 0 {
		// modprobe finds a module only through modules.dep: a file it
		// doesn't list is "Module btrfs not found" (#135, on the owner's NAS)
		if dep, err := r.ReadFile(dir + "/modules.dep"); err == nil && !strings.Contains(string(dep), "kernel/fs/btrfs/btrfs.ko") {
			return BtrfsModuleUnindexed, kernel
		}
		return BtrfsModuleOK, kernel
	}
	// No module file. The folder proves nothing: Rocky's kernel-modules-core
	// ships it empty too (#135, on the owner's Rocky test host). What the
	// kernel's packages contain decides:
	if PackageInstalled(r, "kernel-modules", kernel) {
		// installed: does it list btrfs.ko? Then the file was deleted and a
		// reinstall puts it back; if not, this kernel has no Btrfs.
		out, err := r.Run(context.Background(), "rpm", "-ql", "kernel-modules-"+kernel)
		if err == nil && strings.Contains(string(out), "/kernel/fs/btrfs/btrfs.ko") {
			return BtrfsModuleMissing, kernel
		}
		return BtrfsModuleAbsent, kernel
	}
	// not installed: AlmaLinux ships Btrfs in kernel-modules; Rocky Linux,
	// RHEL and CentOS Stream build their kernels without it
	if osr, err := r.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(osr), "\n") {
			if id, ok := strings.CutPrefix(l, "ID="); ok {
				switch strings.Trim(id, `"`) {
				case "rocky", "rhel", "centos":
					return BtrfsModuleAbsent, kernel
				}
			}
		}
	}
	if _, err := r.ModTime(dir + "/kernel/fs/btrfs"); err == nil {
		return BtrfsModuleMissing, kernel
	}
	return BtrfsModuleAbsent, kernel
}

// DockerKernelPackages are the kernel module packages Docker's
// networks need on EL: xt_MASQUERADE and br_netfilter are in
// kernel-modules-extra on Rocky 10, the rest of netfilter in
// kernel-modules (Phase 12).
var DockerKernelPackages = []string{"kernel-modules", "kernel-modules-extra"}

// KernelModulePackages reads which installed kernels (uname -r: those
// with kernel-modules-core) have which of DockerKernelPackages. A cloud
// or minimal install has only -core; a dependency (iptables-nft, for
// Docker) then adds the others for the newest kernel alone, so an older
// kernel the guard falls back to can't start Docker (Phase 12, on Rocky).
// kernels is sorted; has maps a package to the kernels that have it.
func KernelModulePackages(r Runner) (kernels []string, has map[string]map[string]bool) {
	has = map[string]map[string]bool{}
	out, err := r.Run(context.Background(), "rpm", "-qa", "--qf", RPMQueryFormat)
	if err != nil {
		return nil, has
	}
	core := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "|")
		if len(f) != 3 {
			continue
		}
		evr := f[2]
		if i := strings.Index(evr, ":"); i >= 0 {
			evr = evr[i+1:]
		}
		k := evr + "." + f[1]
		if f[0] == "kernel-modules-core" {
			core[k] = true
		}
		for _, p := range DockerKernelPackages {
			if f[0] == p {
				if has[p] == nil {
					has[p] = map[string]bool{}
				}
				has[p][k] = true
			}
		}
	}
	for k := range core {
		kernels = append(kernels, k)
	}
	sort.Strings(kernels)
	return kernels, has
}

// PackageInstalled reports whether an RPM is installed at a version:
// name and "version-release.arch" (a kernel's uname -r for its modules).
func PackageInstalled(r Runner, name, verArch string) bool {
	out, err := r.Run(context.Background(), "rpm", "-qa", "--qf", RPMQueryFormat)
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "|")
		if len(f) == 3 && f[0] == name {
			evr := f[2]
			if i := strings.Index(evr, ":"); i >= 0 {
				evr = evr[i+1:]
			}
			if evr+"."+f[1] == verArch {
				return true
			}
		}
	}
	return false
}
