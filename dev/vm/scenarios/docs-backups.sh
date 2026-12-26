#!/usr/bin/env bash
# Dev VM scenario: the plans the Backups screenshots show (docs/backups.md,
# "Screenshots"):
#   hourly         ZFS snapshots of NASPool/photos and NASPool/family, run
#                  once; it turned off a zfs-auto-snapshot cron line
#   before-upgrade a hand-made snapshot of NASPool/photos
#   autosnap_…     another tool's snapshots, for removing snapshots: six of
#                  NASPool/photos and of NASPool/documents, and a seventh
#                  of documents with a hold (it stays)
#   restic repositories (Phase 13): local (a folder), cloud (the rclone
#   remote cloud, a local-type remote over /srv/cloud) and, after
#   rest-server.sh, offsite-rest
#   local          restic plan to the repository local, run once
#   cloud          restic plan to the repository cloud, run once
#   vault          replication of NASPool/photos and NASPool/documents to
#                  NASPool/backups, run twice
#   photos-offsite rsync push to root@localhost:/root/photos-copy, not run
#   drive-copy     rclone copy of cloud:/srv/cloud/drive (a stand-in for a
#                  cloud drive) to NASPool/drive-copy
#   drive          restic plan to the repository local (shared with the
#                  plan local), after drive-copy (#215): run once
#                  after it, then skipped after a run that failed (the
#                  remote's folder moved away, and back afterwards)
#   offsite-rest   restic plan to the HTTPS, append-only REST server from
#                  rest-server.sh (its certificate, login nas), run once;
#                  only when rest-server.sh ran first
#   photos         a share of /NASPool/photos (everyone may read), which the
#                  plans local and cloud back up: Files' backups
# plus an empty NASPool/sshcopies and /srv/cloud/archive for the pickers.
# Runs as root inside the VM, after make vm-deploy (which installs restic and
# rclone). Leaves the VM in managing mode. Undo with `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr
$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null
yes_() { echo y | "$@" >/dev/null; }
listed() { $P "$1" list 2>/dev/null | awk 'NR>1 {print $1}' | grep -qx "$2"; }
repo() { $P restic repo list 2>/dev/null | awk '{print $1}' | grep -qx "$1"; }

for ds in NASPool/family NASPool/sshcopies; do zfs list "$ds" >/dev/null 2>&1 || zfs create "$ds"; done
mkdir -p /NASPool/photos/2026/12 /NASPool/family/recipes
for i in 1 2 3; do [ -e /NASPool/photos/2026/12/IMG_000$i.jpg ] || dd if=/dev/urandom of=/NASPool/photos/2026/12/IMG_000$i.jpg bs=1M count=2 status=none; done
echo "Grandma's bread" > /NASPool/family/recipes/bread.txt
zfs list -t snapshot NASPool/photos@before-upgrade >/dev/null 2>&1 || zfs snapshot NASPool/photos@before-upgrade
for ds in NASPool/photos NASPool/documents; do
	for d in 01 02 03 04 05 06; do
		s="$ds@autosnap_2026-11-${d}_00:00:00_daily"
		zfs list -t snapshot "$s" >/dev/null 2>&1 || zfs snapshot "$s"
	done
done
held=NASPool/documents@autosnap_2026-11-07_00:00:00_daily
zfs list -t snapshot "$held" >/dev/null 2>&1 || { zfs snapshot "$held"; zfs hold keepme "$held"; }

# another tool's schedule, for the plan to turn off
crontab -l 2>/dev/null | grep -q zfs-auto-snapshot || { crontab -l 2>/dev/null; echo '0 * * * * /usr/sbin/zfs-auto-snapshot --quiet --syslog --label=hourly --keep=24 //'; } | crontab -
listed snapshot hourly || yes_ $P snapshot create hourly --datasets NASPool/photos,NASPool/family --every hourly \
  --keep hourly=24,daily=14,weekly=8,monthly=12 --disable-old-schedule
$P snapshot run hourly --wait | tail -1

mkdir -p /mnt/media/restic-local /srv/cloud/restic-nas /srv/cloud/archive
repo local || yes_ $P restic repo add local --repo /mnt/media/restic-local
listed restic local || yes_ $P restic create local --sources /NASPool/photos --repository local --keep last=10
$P remote list 2>/dev/null | awk 'NR>1 {print $1}' | grep -qx cloud || yes_ $P remote add cloud local
repo cloud || yes_ $P restic repo add cloud --repo rclone:cloud:/srv/cloud/restic-nas
listed restic cloud || yes_ $P restic create cloud --sources /NASPool/photos,/NASPool/family --repository cloud \
  --every daily --at 04:00 --exclude .cache/ --keep daily=7,weekly=4,monthly=12
$P restic run local --wait | tail -1
$P restic run cloud --wait | tail -1
if systemctl is-active -q rest-tls; then
  repo offsite-rest || printf 'nas\n%s\ny\n' "$(cat /srv/rest-tls/nas-pass)" | $P restic repo add offsite-rest --repo rest:https://localhost:8000/nas/ \
    --cacert /srv/rest-tls/public_key --append-only --keys >/dev/null
  listed restic offsite-rest || yes_ $P restic create offsite-rest --sources /NASPool/photos --repository offsite-rest --every daily --at 02:00
  $P restic run offsite-rest --wait | tail -1
fi

mkdir -p /srv/cloud/drive/Documents
echo "tax return 2025" > /srv/cloud/drive/Documents/taxes-2025.txt
[ -e /srv/cloud/drive/Documents/scan.pdf ] || dd if=/dev/urandom of=/srv/cloud/drive/Documents/scan.pdf bs=1M count=3 status=none
$P sync list 2>/dev/null | grep -q '^drive-copy\b' || yes_ $P sync create drive-copy --rclone copy --from cloud:/srv/cloud/drive --to /NASPool/drive-copy --every daily --at 02:30
listed restic drive || yes_ $P restic create drive --sources /NASPool/drive-copy --repository local --after drive-copy --keep daily=7,weekly=4,monthly=24
$P sync run drive-copy --wait | tail -1
for _ in $(seq 60); do $P restic show drive | grep -q '^Last run .* done' && break; sleep 2; done
mv /srv/cloud/drive /srv/cloud/drive.away
$P sync run drive-copy --wait | tail -1 || true
mv /srv/cloud/drive.away /srv/cloud/drive
$P restic show drive | grep '^Last run'

# a share the backups cover, for Files' backups (Phase 13)
$P share list 2>/dev/null | awk 'NR>1 {print $1}' | grep -qx photos || yes_ $P share create photos --path /NASPool/photos --smb --everyone r

listed replication vault || yes_ $P replication create vault --datasets NASPool/photos,NASPool/documents --to NASPool/backups \
  --every daily --at 03:00 --keep daily=7,weekly=4,monthly=6
$P replication run vault --wait | tail -1
$P replication run vault --wait | tail -1

fp="$(ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub | cut -d' ' -f2)"
listed sync photos-offsite || yes_ $P sync create photos-offsite --push --local /NASPool/photos --remote root@localhost:/root/photos-copy --every daily --at 01:30 --trust "$fp"
echo "done"
