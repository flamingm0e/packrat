#!/usr/bin/env bash
# Dev VM scenario: a repository copied to a second one, and test restores
# (Phase 24), for the Backups screenshots backups-second-new,
# backups-second and backups-test:
#   main     restic repository, a folder on mediaPool: the plans docs and
#            apps, with snapshots of the last days; its two oldest of docs
#            are removed again after they were copied
#   offsite  its second copy, on the rclone remote cloud (a local-type
#            remote over /srv/cloud), made to match main
#   usb      a repository nothing uses yet, for the form
# and one test restore of docs. Runs as root inside the VM, after make
# vm-deploy. Leaves the VM in managing mode. Undo with `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr
$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null
repo() { $P restic repo list 2>/dev/null | awk '{print $1}' | grep -qx "$1"; }
plan() { $P restic list 2>/dev/null | awk '{print $1}' | grep -qx "$1"; }
D=/NASPool/documents/house A=/NASPool/apps/notes
mkdir -p "$D" "$A" /srv/cloud/restic-offsite
for i in $(seq 60); do [ -e "$D/scan-$i.pdf" ] || head -c $((RANDOM * 20 + 50000)) /dev/urandom > "$D/scan-$i.pdf"; done
[ -e "$A/notes.db" ] || head -c 900000 /dev/urandom > "$A/notes.db"

$P remote list 2>/dev/null | awk 'NR>1 {print $1}' | grep -qx cloud || $P remote add cloud local --yes >/dev/null
repo main || $P restic repo add main --repo /mnt/media/restic-main --yes >/dev/null
repo offsite || $P restic repo add offsite --repo rclone:cloud:/srv/cloud/restic-offsite --match main --yes >/dev/null
repo usb || $P restic repo add usb --repo /mnt/fast/restic-usb --yes >/dev/null
plan docs || $P restic create docs --sources "$D" --repository main --every daily --at 03:30 --keep daily=7,weekly=4 --test monthly --yes >/dev/null
plan apps || $P restic create apps --sources "$A" --repository main --every daily --at 04:00 --keep daily=7 --yes >/dev/null

# the days before, as the plans would have made them
R="restic -r /mnt/media/restic-main --password-file /etc/packrat/secrets/restic-main.password --cache-dir /var/cache/packrat/restic"
if [ "$($R snapshots --json | grep -o '"id"' | wc -l)" = 0 ]; then
  for d in 6 5 4 3 2 1; do
    head -c 400000 /dev/urandom > "$D/letter-$d.pdf"; head -c 90000 /dev/urandom >> "$A/notes.db"
    $R backup -q --tag packrat-docs --host "$(hostname)" --time "$(date -d "-$d days" +%F) 03:30:0$d" "$D"
    $R backup -q --tag packrat-apps --host "$(hostname)" --time "$(date -d "-$d days" +%F) 04:00:0$d" "$A"
  done
fi
$P restic copy list | grep -q '^main-offsite' || $P restic copy create main-offsite --from main --to offsite --after-backups --keep daily=7,weekly=8,monthly=12,yearly=2 --yes >/dev/null
$P restic run apps --wait | tail -1
$P restic run docs --wait | tail -1
for _ in $(seq 30); do $P job list | grep -q 'running\|waiting' || break; sleep 2; done
$P restic copy run main-offsite --wait | tail -1
# main keeps fewer: its two oldest of docs go
old="$($R snapshots --json --tag packrat-docs | python3 -c 'import json, sys; print(" ".join(s["id"] for s in sorted(json.load(sys.stdin), key=lambda s: s["time"])[:-4]))')"
# shellcheck disable=SC2086
[ -z "$old" ] || $R forget -q $old
$P restic test docs --wait | tail -1
echo "done"
