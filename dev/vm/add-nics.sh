#!/usr/bin/env bash
# Add the extra network ports (VM_EXTRA_NICS) to an existing dev VM, live
# and persistently, for testing bonds on the Network page. New VMs get them
# from create.sh. Safe to run again.
set -euo pipefail
. "$(dirname "$0")/lib.sh"
vm_exists || die "$VM_NAME does not exist"
have="$(vsh domiflist "$VM_NAME" | awk '{print tolower($5)}')"
for mac in "${VM_EXTRA_NICS[@]}"; do
  if grep -qx "$mac" <<<"$have"; then say "$mac already attached"; continue; fi
  flags=(--persistent)
  vm_running && flags+=(--live)
  vsh attach-interface "$VM_NAME" network "$VM_NET" --model virtio --mac "$mac" "${flags[@]}" >/dev/null
  say "attached a port with MAC $mac"
done
