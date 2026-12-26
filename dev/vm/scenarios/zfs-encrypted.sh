#!/usr/bin/env bash
# Dev VM scenario: encrypted datasets in NASPool. NASPool/secure (and
# NASPool/secure/finance) use a passphrase, "correct horse battery";
# NASPool/keyed uses a key file in /root/keyed.key. NASPool/secure is left
# locked (key unloaded), as after a reboot. Runs as root inside the VM.
#   --export   also export NASPool, to test importing with --load-keys
# Undo with `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
echo "correct horse battery" | zfs create -o encryption=on -o keyformat=passphrase -o keylocation=prompt NASPool/secure
zfs create NASPool/secure/finance
echo "ledger" >/NASPool/secure/finance/ledger.txt
dd if=/dev/urandom of=/root/keyed.key bs=32 count=1 status=none
zfs create -o encryption=on -o keyformat=raw -o keylocation=file:///root/keyed.key NASPool/keyed
zfs unmount NASPool/secure
zfs unload-key NASPool/secure
if [ "${1:-}" = "--export" ]; then
  systemctl stop docker docker.socket 2>/dev/null || true
  zpool export NASPool
fi
echo "Encrypted datasets ready; NASPool/secure is locked (passphrase: correct horse battery)."
