#!/usr/bin/env bash
# Debian dev VM (DISTRO=debian): test the kernel and ZFS guard through GRUB.
# Run as root inside the VM, one step at a time:
#
#   prepare  build ZFS with DKMS for the older kernel too, so there's a
#            working kernel to fall back to (a few minutes)
#   break    hide the newest kernel's ZFS module, as if DKMS had failed
#            for it; the guard pins the older kernel (GRUB_DEFAULT in
#            /etc/default/grub.d/packrat-kernel.cfg, update-grub)
#   fix      put the module back; the guard takes the pin away
#
# Reboot after break and after fix to see GRUB boot the kernel the guard
# chose (uname -r). make vm-reset DISTRO=debian undoes it all.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
mapfile -t kernels < <(ls /boot/vmlinuz-* | sed 's|/boot/vmlinuz-||' | sort -V -r)
newest=${kernels[0]}
older=${kernels[1]:?the VM needs two kernels}
hidden=/root/zfs-module-hidden

case ${1:-} in
prepare)
	apt-get install -y -q "linux-headers-$older" >/dev/null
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
*)
	echo "usage: $0 prepare|break|fix" >&2
	exit 2
	;;
esac
