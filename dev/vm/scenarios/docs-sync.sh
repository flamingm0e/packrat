#!/usr/bin/env bash
# Dev VM scenario: the sync jobs the Sync jobs and Jobs screenshots show
# (docs/sync.md and docs/jobs.md, "Screenshots"). A test account synctest
# on the VM itself stands in for the other machine:
#   photos        rsync push, hourly, mirror
#   laptop        rsync pull of two folders, keeping versions
#   music-to-car  rsync push to a daemon that isn't there (fails)
#   docs-archive  rclone copy to a local remote named archive
# Each runs once. Runs as root inside the VM, after make vm-deploy (which
# installs rsync and rclone). Leaves the VM in managing mode. Undo with
# `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr
$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null   # the screenshots are in managing mode

id synctest >/dev/null 2>&1 || useradd -m synctest
sudo -u synctest mkdir -p /home/synctest/photos /home/synctest/docs /home/synctest/config /home/synctest/offsite /home/synctest/.ssh
sudo -u synctest sh -c 'echo trip > /home/synctest/docs/notes.txt; echo a=1 > /home/synctest/config/app.conf'
mkdir -p /NASPool/photos/2026/12
for i in 1 2 3; do
  [ -e /NASPool/photos/2026/12/IMG_000$i.jpg ] || dd if=/dev/urandom of=/NASPool/photos/2026/12/IMG_000$i.jpg bs=1M count=2 status=none
done

fp="$(ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub | cut -d' ' -f2)"
have() { $P sync list 2>/dev/null | awk 'NR>1 {print $1}' | grep -qx "$1"; }
have photos || echo y | $P sync create photos --push --local /NASPool/photos --remote synctest@localhost:/home/synctest/photos --every hourly --delete --trust "$fp" >/dev/null
$P sync list 2>/dev/null | grep -o 'ssh-ed25519 [^ ]* packrat-sync' | head -1 > /home/synctest/.ssh/authorized_keys
chown -R synctest: /home/synctest/.ssh; chmod 700 /home/synctest/.ssh; chmod 600 /home/synctest/.ssh/authorized_keys
have laptop || echo y | $P sync create laptop --pull --local /NASPool/backups/laptop --remote synctest@localhost:/home/synctest/docs,/home/synctest/config \
  --every daily --at 02:00 --keep hourly=24,daily=7,weekly=4,monthly=12,yearly=1 >/dev/null
have music-to-car || echo y | $P sync create music-to-car --push --local /NASPool/photos --remote rsync://127.0.0.1:8873/music --every daily --at 03:15 >/dev/null

mkdir -p /srv/archive
$P remote list 2>/dev/null | awk 'NR>1 {print $1}' | grep -qx archive || echo y | $P remote add archive local >/dev/null
have docs-archive || echo y | $P sync create docs-archive --rclone copy --from /NASPool/documents --to archive:/srv/archive/documents --every daily --at 02:30 >/dev/null

for j in photos laptop music-to-car docs-archive; do $P sync run "$j" --wait 2>&1 | tail -1 || true; done
