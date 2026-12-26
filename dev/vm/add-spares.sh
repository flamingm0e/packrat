#!/usr/bin/env bash
# Add the spare disks (VM_DISKS roles spare/old/btrfs) to an existing dev VM,
# live and persistently, and put the old ext4 filesystem on old1. New VMs
# get them from create.sh and provisioning; this is for a VM made before
# they existed. Safe to run again.
set -euo pipefail
. "$(dirname "$0")/lib.sh"
vm_exists || die "$VM_NAME does not exist"
have="$(vsh domblklist "$VM_NAME" --details | awk '{print $4}')"
used="$(vsh domblklist "$VM_NAME" --details | awk '{print $3}')"
for spec in "${VM_DISKS[@]}"; do
  IFS=: read -r name size wwn role <<<"$spec"
  case "$role" in spare|old|btrfs) ;; *) continue ;; esac
  vol="$VM_NAME-$name.qcow2"
  path="$(vsh vol-path --pool "$VM_POOL" "$vol" 2>/dev/null || true)"
  if [ -z "$path" ]; then
    vsh vol-create-as "$VM_POOL" "$vol" "$size" --format qcow2 >/dev/null
    path="$(vsh vol-path --pool "$VM_POOL" "$vol")"
  fi
  if grep -qx "$path" <<<"$have"; then say "$name already attached"; continue; fi
  target=""
  for t in sd{n..x}; do grep -qx "$t" <<<"$used" || { target="$t"; break; }; done
  [ -n "$target" ] || die "no free sdX target for $name"
  used="$used"$'\n'"$target"
  flags=(--persistent)
  vm_running && flags+=(--live)
  vsh attach-disk "$VM_NAME" "$path" "$target" --targetbus scsi --subdriver qcow2 \
    --serial "PRDEV-$name" --wwn "$wwn" "${flags[@]}" >/dev/null
  say "attached $name as $target"
done
if vm_running; then
  # old1: an ext4 filesystem with a file on it, not mounted.
  vm_ssh sudo bash -s <<'EOS'
set -e
d=/dev/disk/by-id/wwn-0x5000dec0de000055
udevadm settle
for _ in $(seq 20); do [ -b "$d" ] && break; sleep 1; done
if [ ! -b "$d-part1" ]; then
  sgdisk -n1:0:0 -t1:8300 "$d" >/dev/null
  udevadm settle
  mkfs.ext4 -q -L backup "$d-part1"
  m="$(mktemp -d)"; mount "$d-part1" "$m"; echo "old backup" >"$m/README"; umount "$m"; rmdir "$m"
  echo "old1: ext4 \"backup\" made"
fi
EOS
fi
