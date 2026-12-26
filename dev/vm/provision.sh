#!/usr/bin/env bash
# Provision the dev VM: packages, the SnapRAID + mergerfs array, the ZFS pool,
# Docker with a Dockge-style stacks folder. Runs files/guest-provision.sh as
# root inside the VM. Safe to re-run: finished stages are skipped.
. "$(dirname "$0")/lib.sh"
vm_running || die "$VM_NAME is not running"
wait_ssh 120

for attempt in 1 2 3; do
  vm_ssh 'rm -rf /tmp/packrat-provision && mkdir -p /tmp/packrat-provision'
  vm_scp "$HERE/files/." /tmp/packrat-provision/
  set +e
  vm_ssh 'sudo bash /tmp/packrat-provision/guest-provision.sh'
  rc=$?
  set -e
  case $rc in
    0)   say "provisioning complete"; exit 0 ;;
    100) say "the VM needs a reboot (kernel update); rebooting and continuing"
         vm_ssh 'sudo systemctl reboot' || true
         # On the first reboot after virt-install --cloud-init, the live
         # domain is set to power off instead of restarting. Start it again.
         for _ in $(seq 30); do
           sleep 2
           state="$(vsh domstate "$VM_NAME" 2>/dev/null || true)"
           if [ "$state" = "shut off" ]; then say "VM powered off on reboot; starting it"; vsh start "$VM_NAME" >/dev/null; break; fi
         done
         wait_ssh 300 ;;
    *)   die "provisioning failed (exit $rc). Fix and re-run: make vm-provision" ;;
  esac
done
die "provisioning did not finish after 3 attempts"
