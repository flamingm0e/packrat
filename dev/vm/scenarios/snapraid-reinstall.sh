#!/usr/bin/env bash
# Dev VM scenario: "the system was reinstalled, only the SnapRAID disks are
# left". Unmounts the array and mergerfs, takes their lines out of fstab,
# and moves /etc/snapraid.conf and the system-disk content file away (to
# /root/snapraid-before-reinstall/), so Packrat's disk probe has something
# to find. Runs as root inside the VM. Undo with `make vm-reset`.
#
#   --conf-on-disk   also leave a copy of snapraid.conf at the top of the
#                    first parity disk (the "Found on sdX1" case)
set -euo pipefail
conf_on_disk=0
[ "${1:-}" = "--conf-on-disk" ] && conf_on_disk=1
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }

keep=/root/snapraid-before-reinstall
mkdir -p "$keep"
if [ "$conf_on_disk" = 1 ]; then
  cp /etc/snapraid.conf /mnt/parity/1-parity/snapraid.conf
fi
umount /mnt/media 2>/dev/null || true
for d in /mnt/data/disk{1..6} /mnt/parity/1-parity /mnt/parity/2-parity; do
  umount "$d" 2>/dev/null || true
done
cp /etc/fstab "$keep/fstab"
sed -i '/# packrat-dev snapraid/,/# end packrat-dev snapraid/d' /etc/fstab
systemctl daemon-reload
mv /etc/snapraid.conf "$keep/"
mv /var/snapraid "$keep/var-snapraid"
echo "SnapRAID array unmounted and forgotten (copies in $keep)."
