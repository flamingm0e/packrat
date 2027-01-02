#!/usr/bin/env bash
# Dev VM scenario: what the Files screenshots show (docs/files.md), with
# docs-copy.sh for the files-copy… ones and docs-backups.sh for the photos
# share and its backups:
#   family   a share of /NASPool/family: Finance, in a snapshot taken before
#            mortgage-nov.pdf changed and budget.ods was deleted, and
#            Trip 2026, which Upload folder adds to
#   photos   a dataset inner in it, and four deletes in its recycle bins
#   travel   the blank disk new5 (XFS), mounted read-only
#   archive  an alias remote of /srv/archive-nas
# Runs as root inside the VM, after make vm-deploy and docs-backups.sh.
# Leaves the VM in managing mode. Undo with `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
T=/dev/disk/by-id/wwn-0x5000dec0de000056
[ -e "$T" ] || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr
$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null
has() { $P "$1" list 2>/dev/null | awk 'NR>1 {print $1}' | grep -qx "$2"; }
has share photos || { echo "run docs-backups.sh first" >&2; exit 1; }

F=/NASPool/family
has share family || echo y | $P share create family --path $F --smb --everyone rw >/dev/null
if [ ! -d $F/Finance ]; then
  mkdir -p $F/Finance/Taxes "$F/Trip 2026"
  head -c 21500 /dev/urandom > $F/Finance/budget.ods
  head -c 183000 /dev/urandom > $F/Finance/mortgage-nov.pdf
  head -c 96000 /dev/urandom > $F/Finance/insurance.pdf
  head -c 54000 /dev/urandom > $F/Finance/Taxes/taxes-2025.pdf
  zfs snapshot NASPool/family@packrat-daily-"$(date +%Y-%m-%d)"
  sleep 1
  head -c 191000 /dev/urandom > $F/Finance/mortgage-nov.pdf
  rm $F/Finance/budget.ods
fi

# a picture and a text file that open (files-view, files-edit)
if [ ! -e "$F/Trip 2026/compose.yaml" ]; then
  cp /usr/share/backgrounds/*.jpg "$F/Trip 2026/beach.jpg" 2>/dev/null || [ ! -e /tmp/beach.jpg ] || cp /tmp/beach.jpg "$F/Trip 2026/beach.jpg"
  cat > "$F/Trip 2026/compose.yaml" <<'Y'
services:
  album:
    image: nginx:1.27   # serves the pictures
    restart: unless-stopped
    ports:
      - "8081:80"
    volumes:
      - ./photos:/usr/share/nginx/html:ro
    environment:
      TZ: Europe/Amsterdam
Y
fi

if ! zfs list NASPool/photos/inner >/dev/null 2>&1; then
  zfs create NASPool/photos/inner
  mkdir -p /NASPool/photos/inner/scans /NASPool/photos/2026/Trip
  echo receipt > /NASPool/photos/inner/scans/receipt-0412.pdf
  echo beach > /NASPool/photos/2026/Trip/beach.jpg
  for i in 1 2 3; do head -c 90000 /dev/urandom > /NASPool/photos/2026/IMG_104$i.jpg; done
  $P files rm photos:2026/IMG_1041.jpg --yes
  $P files rm photos:2026/Trip --yes
  $P files rm photos:2026/IMG_1042.jpg photos:2026/IMG_1043.jpg --yes
  $P files rm photos:inner/scans/receipt-0412.pdf --yes
fi

if ! findmnt -rn /mnt/disk/travel >/dev/null; then
  echo y | $P disk format "$(basename "$(readlink -f "$T")")" --name travel --yes | tail -1
  for _ in $(seq 30); do findmnt -rn /mnt/disk/travel >/dev/null && break; sleep 1; done
  mkdir -p /mnt/disk/travel/DCIM
  echo hi > /mnt/disk/travel/readme.txt
  mount -o remount,ro /mnt/disk/travel
fi

mkdir -p /srv/archive-nas/{backup,docs,photos}
has remote archive || echo y | $P remote add archive alias remote=/srv/archive-nas >/dev/null
$P files
