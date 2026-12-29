#!/usr/bin/env bash
# Lines for System › Logs in the dev VM (docs/logs.md, the screenshots): what
# a NAS could have written, made up, written 3 seconds after this ends so
# that they're the newest. Run it in the VM as root:
#   dev/vm/ssh.sh 'sudo bash -s' < dev/vm/scenarios/logs.sh
set -eu
disk=$(lsblk -dno NAME,TYPE | awk '$2 == "disk" && $1 != "vda" { print $1; exit }')
setsid bash -c "exec >/dev/null 2>&1 </dev/null
sleep 3
logger -t systemd -p daemon.info 'Started snapshots of tank.'
logger -t chronyd -p daemon.warning 'Source 203.0.113.9 replaced with 198.51.100.4'
logger -t sshd-session -p auth.info 'Accepted publickey for alex from 192.0.2.20 port 51514 ssh2'
logger -t nut-monitor -p daemon.warning 'Poll UPS [office@localhost] failed - Driver not connected'
logger -t nut-monitor -p daemon.err 'Communications with UPS office@localhost lost'
echo '<6>kernel: sd 4:0:0:0: [$disk] tag#12 Add. Sense: Unrecovered read error' >/dev/kmsg
echo '<3>kernel: critical medium error, dev $disk, sector 781422768 op 0x0:(READ) flags 0x80700 phys_seg 4 prio class 2' >/dev/kmsg
logger -t dockerd -p daemon.info 'Container 4be1c0 health status changed from starting to healthy'
logger -t smbd -p daemon.warning 'Denied connection from 192.0.2.77 (192.0.2.77)'" &
