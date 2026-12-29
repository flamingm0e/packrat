#!/usr/bin/env bash
# What the alerts from the system's log look for, made to happen in a dev VM
# (Phase 23, part 2): a fake disk that fails, damaged scratch filesystems, a
# program ended for memory and services that fail. Run it in the VM as root:
#   dev/vm/ssh.sh 'sudo bash -s' < dev/vm/scenarios/log-alerts.sh          everything once
#   dev/vm/ssh.sh 'sudo bash -s -- again' < dev/vm/scenarios/log-alerts.sh  more of the same, and the disk goes
#   dev/vm/ssh.sh 'sudo bash -s -- clean' < dev/vm/scenarios/log-alerts.sh  services run again, nothing is left
# Only virtual things are touched: a disk made by scsi_debug, files, and
# services started for it.
set -u
[ "$(systemd-detect-virt)" = kvm ] || { echo "only in the dev VM" >&2; exit 1; }
W=/var/tmp/log-alerts
mkdir -p $W/m && cd $W || exit 1
fake() { lsblk -dno NAME,MODEL | awk '/scsi_debug/ { print $1; exit }'; }
bad_reads() { # $1 disk: three reads that fail
	echo 2 >/sys/bus/pseudo/drivers/scsi_debug/opts
	for i in 1 2 3; do dd if="/dev/$1" of=/dev/null bs=512 skip=4660 count=8 iflag=direct 2>/dev/null; done
	echo 0 >/sys/bus/pseudo/drivers/scsi_debug/opts
}
memory() { systemd-run -q --wait -u la-memory -p MemoryMax=30M -p MemorySwapMax=0 python3 -c 'x=bytearray(200*1024*1024)' </dev/null; systemctl reset-failed la-memory 2>/dev/null; }

case ${1:-once} in
once)
	modprobe scsi_debug dev_size_mb=64 num_tgts=1 opts=0 && sleep 3
	D=$(fake); [ -n "$D" ] || { echo "no fake disk" >&2; exit 1; }
	echo "fake disk: $D"
	bad_reads "$D"
	for f in ext4 xfs btrfs; do
		command -v mkfs.$f >/dev/null || { echo "no mkfs.$f"; continue; }
		mkdir -p "$W/$f"; truncate -s 400M $f.img; O=; [ $f = ext4 ] && O="-b 4096"; mkfs.$f $O $f.img >/dev/null 2>&1 || { echo "mkfs.$f failed"; continue; }
		L=$(losetup -f --show $f.img); mount "$L" $f; mkdir $f/d
		for i in $(seq 300); do echo "$i" >$f/d/file$i; done
		head -c 3M /dev/urandom >$f/big; sync
		I=$(stat -c %i $f/d)
		[ $f = btrfs ] && P=$(filefrag -v $f/big | awk '$1 == "0:" { gsub(/\./, "", $4); print $4 }')
		umount $f
		case $f in
		ext4) B=$(debugfs -R "bmap <$I> 0" "$L" 2>/dev/null); dd if=/dev/urandom of="$L" bs=4096 seek="$B" count=1 conv=notrunc 2>/dev/null ;;
		xfs) B=$(xfs_db -r -c "inode $I" -c "dblock 0" -c daddr "$L" | awk '{ print $NF }'); dd if=/dev/urandom of="$L" bs=512 seek="$B" count=8 conv=notrunc 2>/dev/null ;;
		btrfs) head -c 65536 /dev/zero | tr '\0' 'x' >x; python3 -I - "$P" <<'P'
import mmap, os, re, sys
# the data's first bytes, found in the image wherever Btrfs put them
import subprocess
out = subprocess.run(["btrfs", "inspect-internal", "dump-tree", "-t", "chunk", "btrfs.img"], capture_output=True, text=True).stdout
logical = int(sys.argv[1]) * 4096
for m in re.finditer(r"CHUNK_ITEM (\d+)\).*?\n\s+length (\d+).*?stripe 0 devid 1 offset (\d+)", out, re.S):
    start, length, phys = map(int, m.groups())
    if start <= logical < start + length:
        with open("btrfs.img", "r+b") as f:
            f.seek(phys + logical - start); f.write(b"x" * 65536)
P
			;;
		esac
		blockdev --flushbufs "$L"; echo 3 >/proc/sys/vm/drop_caches
		mount "$L" $f; ls $f/d >/dev/null 2>&1; cat $f/big >/dev/null 2>&1
		echo "damaged: $f on $L"
	done
	memory
	if docker image inspect busybox >/dev/null 2>&1 || docker pull -q busybox >/dev/null 2>&1; then
		docker run --name la-photos --memory 20m --memory-swap 20m busybox tail /dev/zero </dev/null >/dev/null 2>&1
	else echo "no container"; fi
	# one that restarts and gives up, one that restarts for good, one that fails once
	systemd-run -q -u la-gives-up -p Restart=always -p RestartSec=100ms sh -c 'echo "no power configured" >&2; exit 1' </dev/null
	systemd-run -q -u la-restarts -p Restart=always -p RestartSec=5 -p StartLimitIntervalSec=0 /bin/false </dev/null
	systemd-run -q -u la-once /bin/false </dev/null
	;;
again)
	D=$(fake); [ -n "$D" ] || { echo "no fake disk" >&2; exit 1; }
	bad_reads "$D"; memory
	mkfs.ext4 -qF "/dev/$D" && mount "/dev/$D" m
	echo 1 >"/sys/block/$D/device/delete"
	(echo x >m/f; sync) 2>/dev/null; ls m >/dev/null 2>&1; sleep 6
	;;
clean)
	systemctl stop la-restarts 2>/dev/null; systemctl reset-failed 'la-*' 2>/dev/null
	docker rm -f la-photos >/dev/null 2>&1
	umount -l m ext4 xfs btrfs 2>/dev/null
	for l in $(losetup -a | awk -F: '/log-alerts/ { print $1 }'); do losetup -d "$l"; done
	rmmod scsi_debug 2>/dev/null
	cd / && rm -rf $W
	;;
esac
exit 0
