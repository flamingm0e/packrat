#!/usr/bin/env bash
# Dev VM scenario: what docs/shares.md, "What was in the folder before",
# shows: a share family of a folder that already held files of another
# account, which refuse robin and kids.
# Runs as root inside the VM, after make vm-deploy. Leaves the VM in
# managing mode. Undo with `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr
$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null
for u in robin kids; do
  id -u $u >/dev/null 2>&1 || printf 'demo-Pw-1234\ndemo-Pw-1234\n' | $P user add $u --smb --yes >/dev/null
done
F=/NASPool/family
zfs list NASPool/family >/dev/null 2>&1 || zfs create NASPool/family
if [ ! -d $F/Documents ]; then
  mkdir -p $F/Documents/Taxes $F/Photos/2025 $F/Music
  for n in $(seq 12); do echo "$n" > $F/Documents/Taxes/receipt-$n.txt; echo "$n" > $F/Photos/2025/img-$n.jpg; done
  chown -R 1999:1999 $F/Documents $F/Photos
  chmod 750 $F/Documents $F/Documents/Taxes
fi
$P share list | grep -q '^family ' || $P share create family --path $F --smb --rw robin --ro kids --yes >/dev/null
