#!/usr/bin/env bash
# Dev VM scenario: what the Copy to… screenshots show (docs/files.md,
# "Copy to another place"). On the pool NASPool a folder old-nas-import
# (documents, 3 GB of pictures, links and hard links), and a second pool,
# archive (mdadm RAID1 with XFS on the blank disks new1 and new2), whose
# folder imports already has another taxes-2025.ods.
# Runs as root inside the VM, after make vm-deploy. Leaves the VM in
# managing mode. Undo with docs-copy.sh --remove, which destroys archive
# and wipes its two disks, or `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
A=/dev/disk/by-id/wwn-0x5000dec0de000051 B=/dev/disk/by-id/wwn-0x5000dec0de000052
[ -e "$A" ] && [ -e "$B" ] || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr S=/NASPool/old-nas-import
if [ "${1:-}" = --remove ]; then
  $P pool destroy archive --wipe-disks --yes --confirm archive | tail -1
  rm -rf "$S"
  rmdir /mnt/archive 2>/dev/null || true
  exit 0
fi
$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null

mkdir -p "$S"/{Documents/Scans,Pictures/2024,Pictures/2025,homes/sam}
cd "$S"
for f in Documents/taxes-2025.ods Documents/letter.odt Documents/todo.txt Documents/Scans/passport.pdf homes/sam/notes.txt import-log.txt; do
  [ -e "$f" ] || head -c $((RANDOM + 4000)) /dev/urandom > "$f"
done
for i in $(seq 1 75); do
  f=Pictures/$((2024 + i % 2))/IMG_$(printf %04d "$i").jpg
  [ -e "$f" ] || head -c 40M /dev/urandom > "$f"
done
[ -e Documents/Scans/passport-copy.pdf ] || ln Documents/Scans/passport.pdf Documents/Scans/passport-copy.pdf
ln -sfn ../Pictures/2025 Documents/newest
chown -R 1000:1000 Documents Pictures homes

if ! $P pool list | grep -q '^archive '; then
  $P pool create archive --engine mdadm --layout raid1 --disks "$A,$B" --mount /mnt/archive --yes --confirm archive | tail -1
  for _ in $(seq 60); do findmnt -rn /mnt/archive >/dev/null && $P files | grep -q '^pool/archive ' && break; sleep 1; done
fi
findmnt -rn /mnt/archive >/dev/null || { echo "archive isn't mounted: see pkr job list" >&2; exit 1; }
mkdir -p /mnt/archive/imports/Documents /mnt/archive/media /mnt/archive/backups
echo "last year's" > /mnt/archive/imports/Documents/taxes-2025.ods
touch -d 2025-04-01 /mnt/archive/imports/Documents/taxes-2025.ods # older than the copy
$P files | grep archive
