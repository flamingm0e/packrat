#!/usr/bin/env bash
# Runs as root INSIDE the dev VM. Builds a small-scale copy of the reference
# NAS (a real one):
#   - SnapRAID: 6 XFS data disks + 2 parity disks, pooled by mergerfs at
#     /mnt/media with the same options (category.create=lfs, …)
#   - ZFS pool NASPool: two mirrors, child datasets, two zvols
#   - ext4 disk for /var/lib/docker, Docker with Dockge-style stacks
#   - a stopped mdadm RAID1 "fast" (not on the reference NAS) to test imports
#   - firewalld off, SELinux enforcing, the same (Debian-path) scrub crontab
# On Debian 13 (DISTRO=debian, Phase 8) the same layout, with Debian's
# packages (OpenZFS from contrib), SnapRAID and mergerfs from their
# upstream .debs, Docker CE's Debian repository, no firewall, no SELinux.
# On Fedora (DISTRO=fedora, Phase 9) the EL layout with dnf5: no EPEL,
# OpenZFS's Fedora repo, Docker CE's Fedora repo, mergerfs from the newest
# upstream Fedora RPM.
# On Rocky Linux 10 (DISTRO=rocky, Phase 12) the EL layout without the
# Btrfs pool: Rocky's kernel has no Btrfs module.
# Each stage leaves a marker in /var/lib/packrat-dev so re-runs skip it.
# Exit code 100 asks the host to reboot the VM and run this again.
set -euo pipefail
# sudo on EL resets PATH without /usr/local/bin, where mergerfs and snapraid go.
export PATH="/usr/local/sbin:/usr/local/bin:$PATH"

SRC="$(cd "$(dirname "$0")" && pwd)"
STATE=/var/lib/packrat-dev
WWN_PREFIX=5000dec0de          # only disks with this fake WWN prefix are touched
MERGERFS_VERSION="${MERGERFS_VERSION:-2.42.0}"
SNAPRAID_VERSION="${SNAPRAID_VERSION:-15.2}"
. /etc/os-release
case " $ID ${ID_LIKE:-} " in *" debian "*) OS=debian ;; *) OS=el ;; esac
FEDORA=0; [ "$ID" = fedora ] && FEDORA=1   # OS=el, with Fedora's differences
ROCKY=0; [ "$ID" = rocky ] && ROCKY=1      # OS=el, without Btrfs
if [ "$OS" = el ] && [ "$FEDORA" = 1 ]; then
  ZFS_RELEASE_RPM="${ZFS_RELEASE_RPM:-https://zfsonlinux.org/fedora/zfs-release-3-2$(rpm --eval '%{dist}').noarch.rpm}"
elif [ "$OS" = el ]; then
  ZFS_RELEASE_RPM="${ZFS_RELEASE_RPM:-https://zfsonlinux.org/epel/zfs-release-2-8$(rpm --eval '%{dist}').noarch.rpm}"
fi
export DEBIAN_FRONTEND=noninteractive
pkg() { # pkg <package...>: install with the distro's package manager
  if [ "$OS" = debian ]; then apt-get -y -q -o Dpkg::Use-Pty=0 install "$@" >/dev/null; else dnf -y -q install "$@"; fi
}

mkdir -p "$STATE"
say()  { printf '\033[1m[guest]\033[0m %s\n' "$*"; }
die()  { printf '\033[31m[guest] %s\033[0m\n' "$*" >&2; exit 1; }
done_stage() { touch "$STATE/$1.done"; }
stage() { # stage <name>  → returns 1 (skip) if already done
  if [ -f "$STATE/$1.done" ]; then say "skip $1 (done)"; return 1; fi
  say "stage: $1"
}
disk() { # disk <nn> → by-id path of the fake-WWN disk ending in nn
  local p="/dev/disk/by-id/wwn-0x${WWN_PREFIX}0000$1"
  [ -b "$p" ] || die "disk $p not found"
  echo "$p"
}
part1() { # part1 <by-id path>: GPT with one partition; echo the partition path
  local d="$1"
  case "$d" in /dev/disk/by-id/wwn-0x${WWN_PREFIX}*) ;; *) die "refusing to touch $d";; esac
  if [ ! -b "$d-part1" ]; then
    wipefs -aq "$d"
    parted -s "$d" mklabel gpt mkpart primary 1MiB 100%
    udevadm settle
  fi
  echo "$d-part1"
}

# --- 1. OS update (may need a reboot) ----------------------------------------
if [ "$OS" = debian ] && stage upgrade; then
  if [ "$OS" = debian ]; then
    # contrib holds OpenZFS
    sed -i 's/^Components: main$/Components: main contrib/' /etc/apt/sources.list.d/debian.sources
    apt-get -q update >/dev/null
    apt-get -y -q -o Dpkg::Use-Pty=0 full-upgrade >/dev/null
    done_stage upgrade
    running="$(uname -r)"; newest="$(ls /boot/vmlinuz-* | sed 's|/boot/vmlinuz-||' | sort -V | tail -n1)"
    if [ "$running" != "$newest" ]; then say "kernel $newest installed (running $running)"; exit 100; fi
  fi
fi
if [ "$OS" = el ] && stage upgrade; then
  dnf -y -q upgrade
  done_stage upgrade
  # kernel-core: Fedora's Cloud image has no "kernel" metapackage
  running="$(uname -r)"; newest="$(rpm -q --last kernel-core | awk 'NR == 1 {print $1}' | sed -E 's/^kernel-core-//')"
  if [ "$running" != "$newest" ]; then say "kernel $newest installed (running $running)"; exit 100; fi
fi

# --- 2. Packages --------------------------------------------------------------
if [ "$OS" = debian ] && stage packages; then
  pkg xfsprogs parted gdisk mdadm smartmontools samba smbclient nfs-kernel-server rsync cron \
    fuse3 gcc make tar curl jq ca-certificates "linux-headers-$(uname -r)"
  done_stage packages
fi
if [ "$OS" = el ] && stage packages; then
  if [ "$FEDORA" = 0 ]; then
    dnf -y -q install epel-release
    dnf config-manager --set-enabled crb
  fi
  dnf -y -q install xfsprogs parted gdisk mdadm smartmontools samba samba-client nfs-utils rsync cronie \
    fuse3 gcc make tar curl jq firewalld "kernel-devel-$(uname -r)"
  # firewalld installed but off, like the reference NAS
  systemctl disable --now firewalld 2>/dev/null || true
  done_stage packages
fi

if [ "$OS" = debian ] && stage zfs; then
  pkg zfs-dkms zfsutils-linux   # contrib; DKMS builds against the running kernel
  modprobe zfs
  echo zfs >/etc/modules-load.d/zfs.conf
  done_stage zfs
fi
if [ "$OS" = el ] && stage zfs; then
  dnf -y -q install "$ZFS_RELEASE_RPM" || die "could not install the OpenZFS repo RPM ($ZFS_RELEASE_RPM); set ZFS_RELEASE_RPM"
  dnf -y -q install zfs      # DKMS build against the running kernel
  modprobe zfs
  echo zfs >/etc/modules-load.d/zfs.conf
  done_stage zfs
fi

# mergerfs and SnapRAID from their upstream RPMs, as Packrat's Storage
# tools install them (the reference NAS runs SnapRAID 15.2). On Debian,
# their upstream .debs (owner 2026-12-07: Debian's archive is behind).
if [ "$OS" = debian ] && stage mergerfs; then
  d="$(mktemp -d)"
  curl -fsSL -o "$d/mergerfs.deb" "https://github.com/trapexit/mergerfs/releases/download/$MERGERFS_VERSION/mergerfs_$MERGERFS_VERSION.debian-${VERSION_CODENAME}_amd64.deb"
  curl -fsSL -o "$d/snapraid.deb" "https://github.com/amadvance/snapraid/releases/download/v$SNAPRAID_VERSION/snapraid_$SNAPRAID_VERSION-1_amd64.deb"
  pkg "$d/mergerfs.deb" "$d/snapraid.deb"
  rm -rf "$d"
  mergerfs --version | head -n1; snapraid --version | head -n1
  done_stage mergerfs; done_stage snapraid
fi
if stage mergerfs; then
  dist="$(rpm --eval '%{dist}')"
  if [ "$FEDORA" = 1 ]; then
    # upstream builds lag Fedora's newest release: the newest .fcNN there is
    for v in $(seq "$VERSION_ID" -1 $((VERSION_ID - 3))); do
      if curl -fsSLI -o /dev/null "https://github.com/trapexit/mergerfs/releases/download/$MERGERFS_VERSION/mergerfs-$MERGERFS_VERSION-1.fc$v.x86_64.rpm"; then dist=".fc$v"; break; fi
    done
  fi
  dnf -y -q install "https://github.com/trapexit/mergerfs/releases/download/$MERGERFS_VERSION/mergerfs-$MERGERFS_VERSION-1$dist.x86_64.rpm"
  mergerfs --version | head -n1
  done_stage mergerfs
fi

if stage snapraid; then
  dnf -y -q install "https://github.com/amadvance/snapraid/releases/download/v$SNAPRAID_VERSION/snapraid-$SNAPRAID_VERSION-1.x86_64.rpm"
  snapraid --version | head -n1
  done_stage snapraid
fi

# --- 3. SnapRAID + mergerfs array --------------------------------------------
if stage snapraid-disks; then
  sed -i '/# packrat-dev snapraid/,/# end packrat-dev snapraid/d' /etc/fstab
  { echo "# packrat-dev snapraid"
    for n in 1 2 3 4 5 6; do
      p="$(part1 "$(disk 0$n)")"
      blkid "$p" | grep -q 'TYPE="xfs"' || mkfs.xfs -q -f -L "d$n" "$p"
      mkdir -p "/mnt/data/disk$n"
      echo "$p /mnt/data/disk$n xfs defaults 0 2"
    done
    for n in 1 2; do
      p="$(part1 "$(disk 1$n)")"
      blkid "$p" | grep -q 'TYPE="xfs"' || mkfs.xfs -q -f -L "parity$n" "$p"
      mkdir -p "/mnt/parity/$n-parity"
      echo "$p /mnt/parity/$n-parity xfs defaults 0 2"
    done
    # Same options as the reference NAS, except minfreespace (20G there; the
    # dev disks are only 4G).
    echo "/mnt/data/* /mnt/media mergerfs direct_io,category.create=lfs,moveonenospc=true,minfreespace=200M,fsname=mediaPool 0 0"
    echo "# end packrat-dev snapraid"
  } >>/etc/fstab
  mkdir -p /mnt/media
  systemctl daemon-reload
  mount -a
  install -m 0644 "$SRC/snapraid.conf" /etc/snapraid.conf
  mkdir -p /var/snapraid
  done_stage snapraid-disks
fi

if stage snapraid-data; then
  # Fill the data disks like the real ones: d1–d4 nearly full, d5 ~56%, d6 ~8%.
  fill() { # fill <disk n> <percent>
    local mnt="/mnt/data/disk$1" total want i=0
    total="$(df -B1M --output=size "$mnt" | tail -n1 | tr -d ' ')"
    want=$(( total * $2 / 100 ))
    mkdir -p "$mnt/media/movies" "$mnt/media/tv"
    while (( $(df -B1M --output=used "$mnt" | tail -n1 | tr -d ' ') < want )); do
      i=$((i+1)); fallocate -l 256M "$mnt/media/movies/film-d$1-$(printf %03d $i).mkv"
    done
  }
  for n in 1 2 3 4; do fill $n 93; done
  fill 5 56
  fill 6 8
  mkdir -p /mnt/data/disk1/downloads   # excluded in snapraid.conf, like the real box
  say "first snapraid sync (small, a minute or two)"
  snapraid -q sync
  # A few changes after the sync, so 'snapraid diff' shows pending work
  # ("sync due"), as on the real NAS.
  for i in 1 2 3; do fallocate -l 64M "/mnt/media/media/tv/new-episode-$i.mkv"; done
  done_stage snapraid-data
fi

# --- 4. ZFS pool NASPool ------------------------------------------------------
if stage zfs-pool; then
  if ! zpool list NASPool >/dev/null 2>&1; then
    zpool create -f -o ashift=12 -O compression=lz4 -O atime=off -m /NASPool NASPool \
      mirror "$(disk 21)" "$(disk 22)" mirror "$(disk 23)" "$(disk 24)"
  fi
  for ds in apps photos documents backups; do zfs list "NASPool/$ds" >/dev/null 2>&1 || zfs create "NASPool/$ds"; done
  zfs list NASPool/vm-disk  >/dev/null 2>&1 || zfs create -V 1G   NASPool/vm-disk    # like zd0 (1 TiB on the NAS)
  zfs list NASPool/swap-vol >/dev/null 2>&1 || zfs create -V 256M NASPool/swap-vol   # like zd16 (32 GiB)
  # Real (incompressible) data: ZFS doesn't count fallocate'd space as used.
  head -c 2G /dev/urandom >/NASPool/photos/library.bin
  head -c 512M /dev/urandom >/NASPool/documents/archive.bin
  # Two snapshots for the Datasets page (snapshots list, destroy impact).
  for sn in before-cleanup auto-1; do zfs list "NASPool/photos@$sn" >/dev/null 2>&1 || zfs snapshot "NASPool/photos@$sn"; done
  systemctl enable zfs-import-cache zfs-mount zfs.target >/dev/null 2>&1 || true
  done_stage zfs-pool
fi

# --- 5. Docker on its own ext4 disk, Dockge-style stacks ---------------------
if stage docker; then
  p="$(part1 "$(disk 31)")"
  blkid "$p" | grep -q 'TYPE="ext4"' || mkfs.ext4 -q -L docker "$p"
  mkdir -p /var/lib/docker
  grep -q "$p" /etc/fstab || echo "$p /var/lib/docker ext4 defaults 0 2" >>/etc/fstab
  systemctl daemon-reload; mount -a
  if [ "$OS" = debian ]; then
    install -m 0755 -d /etc/apt/keyrings
    curl -fsSL https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc
    echo "deb [arch=amd64 signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian $VERSION_CODENAME stable" >/etc/apt/sources.list.d/docker.list
    apt-get -q update >/dev/null
    pkg docker-ce docker-ce-cli containerd.io docker-compose-plugin
  elif [ "$FEDORA" = 1 ]; then
    dnf config-manager addrepo --overwrite --from-repofile=https://download.docker.com/linux/fedora/docker-ce.repo   # dnf5's syntax
    dnf -y -q install docker-ce docker-ce-cli containerd.io docker-compose-plugin
  else
    dnf config-manager --add-repo https://download.docker.com/linux/rhel/docker-ce.repo
    dnf -y -q install docker-ce docker-ce-cli containerd.io docker-compose-plugin
  fi
  systemctl enable --now docker
  for stack in whoami dozzle; do
    mkdir -p "/NASPool/apps/dockge/stacks/$stack"
    install -m 0644 "$SRC/stacks/$stack.yaml" "/NASPool/apps/dockge/stacks/$stack/compose.yaml"
    docker compose -f "/NASPool/apps/dockge/stacks/$stack/compose.yaml" up -d --quiet-pull || say "warning: could not start $stack"
  done
  mkdir -p /NASPool/apps/dockhand
  install -m 0644 "$SRC/stacks/dockhand.yml" /NASPool/apps/dockhand/compose.yml   # present but not started
  done_stage docker
fi

# --- 5a. A stopped stack that writes to the SnapRAID pool --------------------
if stage docker-media; then
  mkdir -p /NASPool/apps/dockge/stacks/media /mnt/media/downloads
  install -m 0644 "$SRC/stacks/media.yaml" /NASPool/apps/dockge/stacks/media/compose.yaml
  done_stage docker-media
fi

# --- 5b. A stopped mdadm RAID1 to import (not on the reference NAS) ----------
if stage mdadm; then
  a="$(part1 "$(disk 41)")"; b="$(part1 "$(disk 42)")"
  if ! mdadm --examine "$a" >/dev/null 2>&1; then
    # (yes || true): mdadm stops reading early, and pipefail would count yes's SIGPIPE
    { yes || true; } | mdadm --create /dev/md/fast --level=1 --raid-devices=2 --metadata=1.2 --name=fast \
      --bitmap=none --assume-clean "$a" "$b"
  fi
  [ -b /dev/md/fast ] || mdadm --assemble /dev/md/fast "$a" "$b"
  blkid /dev/md/fast 2>/dev/null | grep -q 'TYPE="ext4"' || mkfs.ext4 -q -L fast /dev/md/fast
  # Only arrays listed in mdadm.conf assemble at boot, so "fast" stays
  # stopped like an array from another system until Packrat imports it.
  if [ "$OS" = debian ]; then
    grep -q '^AUTO' /etc/mdadm/mdadm.conf 2>/dev/null || echo 'AUTO -all' >>/etc/mdadm/mdadm.conf
    # Debian's initramfs hook lists every array it finds when mdadm.conf
    # has no ARRAY line (and drops AUTO), so name this one and ignore it
    uuid="$(mdadm --examine --export "$a" | sed -n 's/^MD_UUID=//p')"
    grep -q "^ARRAY <ignore> UUID=$uuid" /etc/mdadm/mdadm.conf || echo "ARRAY <ignore> UUID=$uuid" >>/etc/mdadm/mdadm.conf
    update-initramfs -u
  else
    grep -q '^AUTO' /etc/mdadm.conf 2>/dev/null || echo 'AUTO -all' >>/etc/mdadm.conf
    dracut -f
  fi
  mdadm --stop /dev/md/fast 2>/dev/null || true
  done_stage mdadm
fi

# --- 5c. Spare disks for the pool builder (not on the reference NAS) ---------
# new1-new4 stay blank. old1 gets an old ext4 filesystem, not mounted, so
# the builder offers it only after its serial is typed.
if stage spares; then
  p="$(part1 "$(disk 55)")"
  # a filesystem type, not just blkid's answer: a new GPT partition has a
  # PARTUUID, so blkid succeeds on it and the ext4 was never made
  if [ -z "$(blkid -s TYPE -o value "$p" 2>/dev/null)" ]; then
    mkfs.ext4 -q -L backup "$p"
    m="$(mktemp -d)"; mount "$p" "$m"; echo "old backup" >"$m/README"; umount "$m"; rmdir "$m"
  fi
  done_stage spares
fi

# --- 5d. A Btrfs raid1, fastPool (not on the reference NAS; Phase 6) ---------
# Two 4 GB disks, one partition each, data and metadata raid1, mounted at
# /mnt/fast by UUID with subvolumes like a homelab would make.
if [ "$ROCKY" = 1 ]; then
  say "skip btrfs (Rocky's kernel has no Btrfs module)"
elif stage btrfs; then
  pkg btrfs-progs
  a="$(part1 "$(disk 61)")"; b="$(part1 "$(disk 62)")"
  if ! blkid -t TYPE=btrfs "$a" >/dev/null 2>&1; then
    mkfs.btrfs -q -f -L fastPool -d raid1 -m raid1 "$a" "$b"
    udevadm settle
  fi
  uuid="$(blkid -s UUID -o value "$a")"
  mkdir -p /mnt/fast
  grep -q "^UUID=$uuid " /etc/fstab || echo "UUID=$uuid /mnt/fast btrfs defaults,noatime 0 0" >>/etc/fstab
  systemctl daemon-reload
  mountpoint -q /mnt/fast || mount /mnt/fast
  for sv in projects vms photos; do [ -d "/mnt/fast/$sv" ] || btrfs -q subvolume create "/mnt/fast/$sv"; done
  [ -f /mnt/fast/projects/README ] || { echo "fast projects" >/mnt/fast/projects/README; head -c 50M /dev/urandom >/mnt/fast/vms/disk.img; }
  mkdir -p /mnt/fast/.snapshots
  [ -d /mnt/fast/.snapshots/photos-initial ] || btrfs -q subvolume snapshot -r /mnt/fast/photos /mnt/fast/.snapshots/photos-initial
  btrfs filesystem show /mnt/fast
  done_stage btrfs
fi

# --- 6. Services, firewall, cron (mirroring the reference NAS) ---------------
if stage services; then
  if [ "$OS" = debian ]; then
    systemctl enable --now smbd nfs-server cron
  else
    systemctl enable --now smb nfs-server crond
    systemctl disable --now firewalld 2>/dev/null || true   # inactive on the real NAS
  fi
  crontab "$SRC/root.crontab"
  getent group packrat >/dev/null || groupadd --system packrat
  mkdir -p /etc/packrat
  done_stage services
fi

say "summary"
df -h --output=target,size,used,pcent /mnt/data/* /mnt/parity/* /mnt/media /var/lib/docker | sed 's/^/  /'
zpool list NASPool | sed 's/^/  /'
if command -v getenforce >/dev/null; then say "SELinux: $(getenforce)"; fi
