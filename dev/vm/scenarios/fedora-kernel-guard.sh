#!/usr/bin/env bash
# Fedora dev VM (DISTRO=fedora): test the kernel and ZFS guard through
# grubby (BLS entries; /boot is a Btrfs subvolume of the root). Run as
# root inside the VM, one step at a time:
#
#   prepare  build ZFS with DKMS for the older kernel too, so there's a
#            working kernel to fall back to (a few minutes)
#   break    hide the newest kernel's ZFS module, as if DKMS had failed
#            for it; the guard makes the older kernel the boot default
#   fix      put the module back; the guard makes the newest the default
#   too-new  offer Rawhide's kernel (newer than OpenZFS supports) to a
#            plain dnf upgrade: zfs-dkms conflicts with it, so dnf skips
#            it ("Skipping packages with conflicts") and installs the rest
#            (--assumeno: nothing is installed). Packrat's check shows it
#            held back. --nogpgcheck: Rawhide is signed with the next
#            release's key; only ever on this disposable test VM.
#
# Reboot after break and after fix to see the kernel the guard chose
# (uname -r). make vm-reset DISTRO=fedora undoes it all.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
mapfile -t kernels < <(rpm -q --qf '%{version}-%{release}.%{arch}\n' kernel-core | sort -V -r)
newest=${kernels[0]}
older=${kernels[1]:?the VM needs two kernels}
hidden=/root/zfs-module-hidden
RAWHIDE="${RAWHIDE:-https://dl.fedoraproject.org/pub/fedora/linux/development/rawhide/Everything/x86_64/os/}"

case ${1:-} in
prepare)
	dnf -y -q install "kernel-devel-$older" >/dev/null
	dkms install zfs/"$(dkms status zfs | sed -n 's|^zfs/\([^,]*\),.*|\1|p' | head -1)" -k "$older"
	dkms status zfs
	;;
break)
	mod=$(modinfo -k "$newest" -F filename zfs)
	mkdir -p "$hidden"
	mv "$mod" "$hidden/"
	echo "$mod" >"$hidden/path"
	depmod "$newest"
	echo "hid $mod; the guard acts within about a minute (or: pkr kernel check)"
	;;
fix)
	mv "$hidden"/zfs.ko* "$(dirname "$(cat "$hidden/path")")/"
	rm -rf "$hidden"
	depmod "$newest"
	echo "restored the module for $newest"
	;;
too-new)
	dnf upgrade --assumeno --nogpgcheck --repofrompath=rawhide,"$RAWHIDE" --setopt=rawhide.includepkgs='kernel*' 2>&1 | sed -n '/^Skipping/,/^$/p' || true
	;;
*)
	echo "usage: $0 prepare|break|fix|too-new" >&2
	exit 2
	;;
esac
