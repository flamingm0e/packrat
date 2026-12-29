#!/usr/bin/env bash
# A Btrfs replication plan for the docs' screenshots (docs/backups.md,
# "Replicate Btrfs subvolumes"): media-copy on this dev VM sends shelf/photos
# and shelf/apps to a second dev VM, which it calls backup-02, twice.
#
# Both VMs run Packrat in managing mode and have the Btrfs pools shelf and
# cold (once: echo MANAGE | pkr mode manage; pkr pool create shelf --engine
# btrfs --layout single --disks <a blank disk> --yes; the same for cold).
#
#   DISTRO=el10 BACKUP=debian dev/vm/scenarios/docs-btrfs-replication.sh
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../../.."
BACKUP="${BACKUP:-debian}"
. dev/vm/lib.sh
there() { DISTRO="$BACKUP" bash -c '. dev/vm/lib.sh; vm_ssh "$1"' _ "$1"; }
ip="$(DISTRO="$BACKUP" bash -c '. dev/vm/lib.sh; vm_ip')"

vm_ssh "sudo env PATH=/usr/local/bin:\$PATH bash -s" <<EOF
set -e
grep -q ' backup-02\$' /etc/hosts || echo '$ip backup-02' >> /etc/hosts
M=\$(findmnt -n -o TARGET -t btrfs | while read -r t; do btrfs filesystem label "\$t" | grep -qx shelf && echo "\$t"; done | head -1)
for s in photos apps apps/db; do [ -d "\$M/\$s" ] || pkr subvolume create shelf/\$s --yes >/dev/null; done
[ -e "\$M/photos/2026.raw" ] || head -c 400M /dev/urandom > "\$M/photos/2026.raw"
[ -e "\$M/apps/app.bin" ] || head -c 60M /dev/urandom > "\$M/apps/app.bin"
[ -e "\$M/apps/db/db.bin" ] || head -c 20M /dev/urandom > "\$M/apps/db/db.bin"
sync
EOF
folder="$(there 'findmnt -n -o TARGET -t btrfs | grep cold | head -1')/vault-01"
there "sudo mkdir -p $folder ${folder%1}2" # vault-02 is for the form
create="pkr replication create media-copy --subvolumes shelf/photos,shelf/apps --to root@backup-02:$folder --every daily --at 02:00 --keep daily=14,monthly=6"
run() { vm_ssh "sudo env PATH=/usr/local/bin:\$PATH $1"; }
fp="$(run "$create --dry-run --json" </dev/null | grep -o 'SHA256:[A-Za-z0-9+/]*' | head -1 || true)"
run "$create ${fp:+--trust $fp} --yes" </dev/null
key="$(vm_ssh 'sudo cat /etc/packrat/keys/sync_ed25519.pub')"
there "sudo mkdir -p -m 700 /root/.ssh; sudo grep -qF '$key' /root/.ssh/authorized_keys 2>/dev/null || echo '$key' | sudo tee -a /root/.ssh/authorized_keys >/dev/null"
run "pkr replication run media-copy --wait" </dev/null
vm_ssh 'sudo sh -c "head -c 30M /dev/urandom > $(findmnt -n -o TARGET -t btrfs | grep -v cold | grep btrfs | head -1)/photos/new.raw; sync"'
run "pkr replication run media-copy --wait" </dev/null
