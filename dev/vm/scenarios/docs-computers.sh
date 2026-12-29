#!/usr/bin/env bash
# Dev VM scenario: other computers that back up to this NAS (Phase 24,
# part 2), for the Backups screenshots backups-computers and
# backups-computer-add:
#   robin-laptop  its newest backup is 9 days old: overdue
#   studio-mac    over 90% of its space used
#   web-server    fine
# Their backups are made here, with plain restic over HTTPS, and dated
# back. Runs as root inside the VM, after make vm-deploy. Leaves the VM in
# managing mode. Undo with `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr
$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null
W="$(mktemp -d /var/tmp/docs-computers.XXXXXX)"
trap 'rm -rf "$W"' EXIT
$P computers on --pool NASPool --yes >/dev/null
$P computers certificate --out "$W/nas.crt" >/dev/null
export RESTIC_CACHE_DIR="$W/cache" RESTIC_PASSWORD=docs

# computer NAME SPACE BACKUPS MEGABYTES: a login, then its backups
computer() {
  $P computers list --json | grep -q "\"name\": *\"$1\"" && return
  $P computers add "$1" --space "$2" --overdue 3d --yes --json > "$W/login"
  field() { python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["login"][sys.argv[2]])' "$W/login" "$1"; }
  RESTIC_REPOSITORY="rest:$(field address)" RESTIC_REST_USERNAME="$1" RESTIC_REST_PASSWORD="$(field password)"
  export RESTIC_REPOSITORY RESTIC_REST_USERNAME RESTIC_REST_PASSWORD
  mkdir -p "$W/$1"
  head -c "$4M" /dev/urandom > "$W/$1/files"
  restic --cacert "$W/nas.crt" init -q
  for i in $(seq "$3"); do
    echo "$i" > "$W/$1/note-$i"
    restic --cacert "$W/nas.crt" backup -q "$W/$1"
  done
}
# age NAME HOURS: its snapshots came one a day until HOURS ago
age() {
  local d="/var/lib/packrat-computers/$1" i=0 f
  for f in "$d"/snapshots/*; do
    touch -d "$(($2 + 24 * i)) hours ago" "$f"
    i=$((i + 1))
  done
  touch -d "$2 hours ago" "$d/locks"
}
computer robin-laptop 2G 32 420
computer studio-mac 1G 12 940
computer web-server 1G 20 190
age robin-laptop 219
age studio-mac 3
age web-server 11
$P computers list
echo "done"
