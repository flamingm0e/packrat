#!/usr/bin/env bash
# Dev VM scenario: Borg plans (Phase 24), for the Backups screenshots
# backups-borg*:
#   borg-attic  Borg repository, a folder on mediaPool: the plan letters
#   borg-host   Borg repository over SSH on "vault-02.lan" (this VM itself,
#               user borg): the plan papers, with archives of the last days,
#               and one another computer made
# and one test restore of papers. Runs as root inside the VM, after make
# vm-deploy, with borgbackup installed (pkr tools install borg). Leaves the
# VM in managing mode. Undo with `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr
$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null
repo() { $P borg repo list 2>/dev/null | awk '{print $1}' | grep -qx "$1"; }
plan() { $P borg list 2>/dev/null | awk '{print $1}' | grep -qx "$1"; }
D=/NASPool/documents/papers L=/NASPool/documents/letters
mkdir -p "$D/taxes" "$L"
for i in $(seq 40); do [ -e "$D/scan-$i.pdf" ] || head -c $((RANDOM * 20 + 50000)) /dev/urandom > "$D/scan-$i.pdf"; done
for y in 2024 2025 2026; do [ -e "$D/taxes/$y.pdf" ] || head -c 700000 /dev/urandom > "$D/taxes/$y.pdf"; done
[ -e "$L/letter-1.odt" ] || head -c 90000 /dev/urandom > "$L/letter-1.odt"

# the machine with Borg: this one, under another name
grep -q vault-02.lan /etc/hosts || echo "127.0.0.1 vault-02.lan" >> /etc/hosts
id borg >/dev/null 2>&1 || useradd -m -s /bin/bash borg
repo borg-attic || $P borg repo add borg-attic --repo /mnt/media/borg-attic --yes >/dev/null
plan letters || $P borg create letters --sources "$L" --repository borg-attic --every daily --at 03:00 --keep daily=7 --yes >/dev/null
if ! repo borg-host; then
  FP=$(ssh-keyscan -t ed25519 vault-02.lan 2>/dev/null | ssh-keygen -lf - | awk '{print $2}')
  # the first try makes Packrat's SSH key, and is refused
  $P borg repo add borg-host --repo ssh://borg@vault-02.lan:22/./nas --trust "$FP" --yes >/dev/null 2>&1 || true
  install -d -m 700 -o borg -g borg ~borg/.ssh
  install -m 600 -o borg -g borg /etc/packrat/keys/sync_ed25519.pub ~borg/.ssh/authorized_keys
  command -v restorecon >/dev/null && restorecon -R ~borg/.ssh
  $P borg repo add borg-host --repo ssh://borg@vault-02.lan:22/./nas --trust "$FP" --yes >/dev/null
fi
plan papers || $P borg create papers --sources "$D" --repository borg-host --every daily --at 03:30 --keep daily=7,weekly=4,monthly=6 --exclude '*.tmp' --test monthly --yes >/dev/null

# the days before, as the plan would have made them, and another computer's
export BORG_PASSPHRASE BORG_RELOCATED_REPO_ACCESS_IS_OK=yes BORG_UNKNOWN_UNENCRYPTED_REPO_ACCESS_IS_OK=no
BORG_PASSPHRASE="$(cat /etc/packrat/secrets/borg-borg-host.password)"
B=~borg/nas
if [ "$(borg list --short "$B" | wc -l)" = 0 ]; then
  for d in 6 5 4 3 2 1; do
    head -c 400000 /dev/urandom > "$D/receipt-$d.pdf"
    borg create --timestamp "$(date -u -d "$(date -d "-$d days" +%F) 03:30:0$d" +%FT%T)" "$B::packrat-papers.$(hostname).$(date -d "-$d days" +%Y%m%d)-03300$d" "$D"
  done
  borg create "$B::robin-laptop-$(date -d '-1 day' +%F)" "$L"
  chown -R borg:borg "$B"
fi
$P borg run letters --wait | tail -1
$P borg run papers --wait | tail -1
$P borg test papers --wait | tail -1
echo "done"
