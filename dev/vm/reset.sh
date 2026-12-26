#!/usr/bin/env bash
# Revert the dev VM to the baseline snapshot.
. "$(dirname "$0")/lib.sh"
vm_exists || die "$VM_NAME does not exist (run 'make vm')"
vsh snapshot-info "$VM_NAME" "$VM_SNAPSHOT" >/dev/null 2>&1 || die "no snapshot $VM_SNAPSHOT (run 'make vm-snapshot')"
vm_running && vsh destroy "$VM_NAME" >/dev/null
say "reverting $VM_NAME to $VM_SNAPSHOT"
vsh snapshot-revert "$VM_NAME" "$VM_SNAPSHOT"
vm_running || vsh start "$VM_NAME"
wait_ssh 300
