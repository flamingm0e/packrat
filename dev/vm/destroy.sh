#!/usr/bin/env bash
# Delete the dev VM, its snapshots and all its disks. The cached cloud image
# and the shared base volume are kept.
. "$(dirname "$0")/lib.sh"
vm_exists || { say "$VM_NAME does not exist"; exit 0; }
read -r -p "Delete VM $VM_NAME and all its virtual disks? [y/N] " ok
[ "$ok" = y ] || [ "$ok" = Y ] || die "canceled"
vm_running && vsh destroy "$VM_NAME" >/dev/null
for s in $(vsh snapshot-list "$VM_NAME" --name 2>/dev/null); do vsh snapshot-delete "$VM_NAME" "$s" --metadata >/dev/null || true; done
vsh undefine "$VM_NAME" --remove-all-storage --nvram >/dev/null 2>&1 || vsh undefine "$VM_NAME" --remove-all-storage >/dev/null
say "$VM_NAME deleted"
