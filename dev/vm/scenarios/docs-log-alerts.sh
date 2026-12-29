#!/usr/bin/env bash
# Dev VM scenario: alerts from the system's log for the screenshots
# (docs/notifications.md, docs/logs.md): made-up read errors of one of the
# pool's disks, written to the kernel's log, and a service, nut-monitor,
# that really fails. Run it in the VM as root, after docs-notifications.sh:
#   dev/vm/ssh.sh 'sudo bash -s' < dev/vm/scenarios/docs-log-alerts.sh
# Real failures: log-alerts.sh. Undo with make vm-reset.
set -eu
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
disk=$(basename "$(findmnt -rno SOURCE -t ext4,xfs | grep -m1 '^/dev/sd')" | tr -d 0-9)
for i in $(seq 0 8 104); do
	echo "<3>kernel: critical medium error, dev $disk, sector $((781422640 + i)) op 0x0:(READ) flags 0x80700 phys_seg 4 prio class 2" >/dev/kmsg
	sleep 1
done
systemctl reset-failed nut-monitor 2>/dev/null || true
systemd-run -q -u nut-monitor -p Restart=always -p RestartSec=1 -p SyslogIdentifier=upsmon \
	sh -c 'echo "Fatal error: insufficient power configured!" >&2; exit 1' </dev/null
echo "read errors on $disk; nut-monitor fails"
