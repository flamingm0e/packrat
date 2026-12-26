#!/usr/bin/env bash
# Take the baseline snapshot with the VM shut off, so 'make vm-reset' can
# return to a known-good state in seconds.
. "$(dirname "$0")/lib.sh"
vm_exists || die "$VM_NAME does not exist"
if vm_running; then
  say "shutting down $VM_NAME"
  vsh shutdown "$VM_NAME"
  for _ in $(seq 60); do vm_running || break; sleep 2; done
  vm_running && die "$VM_NAME did not shut down"
fi
# Remove any cloud-init CD left attached; internal snapshots need qcow2-only disks.
for dev in $(vsh domblklist "$VM_NAME" --details | awk '$2=="cdrom" {print $3}'); do
  vsh detach-disk "$VM_NAME" "$dev" --config || true
done
if vsh snapshot-info "$VM_NAME" "$VM_SNAPSHOT" >/dev/null 2>&1; then
  say "replacing snapshot $VM_SNAPSHOT"
  vsh snapshot-delete "$VM_NAME" "$VM_SNAPSHOT"
fi
vsh snapshot-create-as "$VM_NAME" "$VM_SNAPSHOT" "Provisioned baseline" --atomic
say "snapshot $VM_SNAPSHOT taken; starting $VM_NAME"
vsh start "$VM_NAME"
wait_ssh 300
