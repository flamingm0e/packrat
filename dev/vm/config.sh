# Dev VM settings. Override any of these in dev/vm/config.local.sh (git-ignored).
# shellcheck shell=bash

# DISTRO picks the dev VM: el10 (AlmaLinux 10, packrat-dev), debian
# (Debian 13, packrat-debian; Phase 8), fedora (Fedora 45,
# packrat-fedora; Phase 9) or rocky (Rocky Linux 10, packrat-rocky;
# Phase 12). make vm DISTRO=debian, and the same DISTRO for every other
# vm-* target.
DISTRO="${DISTRO:-el10}"
case "$DISTRO" in
  el10 | debian | fedora | rocky) ;;
  *) echo "DISTRO must be el10, debian, fedora or rocky, not $DISTRO" >&2; exit 2 ;;
esac

if [ "$DISTRO" = rocky ]; then
  VM_NAME="${VM_NAME:-packrat-rocky}"
  VM_HOSTNAME="${VM_HOSTNAME:-vault-rocky}"
  IMAGE_BASE_URL="${IMAGE_BASE_URL:-https://dl.rockylinux.org/pub/rocky/10/images/x86_64}"
  IMAGE_FILE="${IMAGE_FILE:-Rocky-10-GenericCloud-Base.latest.x86_64.qcow2}"
  IMAGE_SUMS="${IMAGE_SUMS:-Rocky-10-GenericCloud-Base.latest.x86_64.qcow2.CHECKSUM}"
  BASE_VOL="${BASE_VOL:-packrat-rocky10-base.qcow2}"
  # Like Debian's: without a video device the boot never reaches the
  # network (no console output, no DHCP lease), so this VM gets a VGA card.
  VM_VIDEO="${VM_VIDEO:-vga}"
fi

if [ "$DISTRO" = fedora ]; then
  VM_NAME="${VM_NAME:-packrat-fedora}"
  VM_OSINFO="${VM_OSINFO:-fedora-unknown}"
  VM_HOSTNAME="${VM_HOSTNAME:-vault-fed}"
  FEDORA_RELEASE="${FEDORA_RELEASE:-45}"
  IMAGE_BASE_URL="${IMAGE_BASE_URL:-https://dl.fedoraproject.org/pub/fedora/linux/releases/$FEDORA_RELEASE/Cloud/x86_64/images}"
  IMAGE_FILE="${IMAGE_FILE:-Fedora-Cloud-Base-Generic-$FEDORA_RELEASE-1.4.x86_64.qcow2}"
  IMAGE_SUMS="${IMAGE_SUMS:-Fedora-Cloud-$FEDORA_RELEASE-1.4-x86_64-CHECKSUM}"
  BASE_VOL="${BASE_VOL:-packrat-fedora$FEDORA_RELEASE-base.qcow2}"
fi

if [ "$DISTRO" = debian ]; then
  VM_NAME="${VM_NAME:-packrat-debian}"
  VM_OSINFO="${VM_OSINFO:-debian13}"
  VM_HOSTNAME="${VM_HOSTNAME:-vault-deb}"
  VM_ADMIN_GROUP="${VM_ADMIN_GROUP:-sudo}"
  IMAGE_BASE_URL="${IMAGE_BASE_URL:-https://cloud.debian.org/images/cloud/trixie/latest}"
  IMAGE_FILE="${IMAGE_FILE:-debian-13-generic-amd64.qcow2}"
  IMAGE_SUMS="${IMAGE_SUMS:-SHA512SUMS}"
  BASE_VOL="${BASE_VOL:-packrat-debian13-base.qcow2}"
  # Debian's GRUB resets the machine when it has no video device at all
  # (its entry loads video drivers), so this VM gets a VGA card.
  VM_VIDEO="${VM_VIDEO:-vga}"
fi

VM_NAME="${VM_NAME:-packrat-dev}"
VM_URI="${VM_URI:-qemu:///system}"
VM_POOL="${VM_POOL:-default}"
VM_NET="${VM_NET:-default}"
VM_VCPUS="${VM_VCPUS:-4}"
VM_RAM_MB="${VM_RAM_MB:-6144}"
VM_ROOT_SIZE="${VM_ROOT_SIZE:-30G}"
VM_OSINFO="${VM_OSINFO:-linux2022}"
VM_ADMIN_GROUP="${VM_ADMIN_GROUP:-wheel}"
VM_USER="${VM_USER:-packrat}"
VM_HOSTNAME="${VM_HOSTNAME:-vault-dev}"
VM_SSH_KEY="${VM_SSH_KEY:-$HOME/.ssh/id_ed25519.pub}"
VM_SNAPSHOT="${VM_SNAPSHOT:-baseline}"

IMAGE_DIR="${IMAGE_DIR:-$HOME/.cache/packrat/vm}"
IMAGE_BASE_URL="${IMAGE_BASE_URL:-https://repo.almalinux.org/almalinux/10/cloud/x86_64/images}"
IMAGE_FILE="${IMAGE_FILE:-AlmaLinux-10-GenericCloud-latest.x86_64.qcow2}"
IMAGE_SUMS="${IMAGE_SUMS:-CHECKSUM}"   # SHA-256 (AlmaLinux) or SHA-512 (Debian) sums file
BASE_VOL="${BASE_VOL:-packrat-alma10-base.qcow2}"

# Virtual disks, laid out like the reference NAS, a real one,
# at a tiny scale. name:size:wwn:role
#   WWNs use the fake prefix 5000dec0de so provisioning can refuse to touch
#   anything else. They appear in the VM as /dev/disk/by-id/wwn-0x5000dec0de….
VM_DISKS=(
  "d1:4G:5000dec0de000001:snapraid-data"
  "d2:4G:5000dec0de000002:snapraid-data"
  "d3:4G:5000dec0de000003:snapraid-data"
  "d4:4G:5000dec0de000004:snapraid-data"
  "d5:4G:5000dec0de000005:snapraid-data"
  "d6:4G:5000dec0de000006:snapraid-data"
  "parity1:8G:5000dec0de000011:snapraid-parity"
  "parity2:6G:5000dec0de000012:snapraid-parity"
  "zfs1:10G:5000dec0de000021:zfs"
  "zfs2:10G:5000dec0de000022:zfs"
  "zfs3:10G:5000dec0de000023:zfs"
  "zfs4:10G:5000dec0de000024:zfs"
  "docker:8G:5000dec0de000031:docker"
  # Not on the reference NAS: a stopped mdadm RAID1 ("fast") for testing
  # imports. Provisioning creates it and leaves it unassembled.
  "md1:2G:5000dec0de000041:mdadm"
  "md2:2G:5000dec0de000042:mdadm"
  # Not on the reference NAS: spare disks for the pool builder (Phase 5).
  # Four blank ones, and one with an old ext4 filesystem ("backup") that
  # needs its serial typed before it can be used.
  "new1:6G:5000dec0de000051:spare"
  "new2:6G:5000dec0de000052:spare"
  "new3:8G:5000dec0de000053:spare"
  "new4:8G:5000dec0de000054:spare"
  "old1:4G:5000dec0de000055:old"
  # For add/replace screenshots: a 6 GB disk (fits SnapRAID data next to the
  # 6 GB parity) and a 12 GB one (replaces a 10 GB ZFS mirror disk).
  "new5:6G:5000dec0de000056:spare"
  "new6:12G:5000dec0de000057:spare"
  # Not on the reference NAS: a Btrfs raid1 ("fastPool", Phase 6) with
  # subvolumes, mounted at /mnt/fast.
  "bt1:4G:5000dec0de000061:btrfs"
  "bt2:4G:5000dec0de000062:btrfs"
)

# shellcheck disable=SC1091
if [ -f "$(dirname "${BASH_SOURCE[0]}")/config.local.sh" ]; then
  . "$(dirname "${BASH_SOURCE[0]}")/config.local.sh"
fi

# Extra network ports for testing bonds (Network page): MACs on $VM_NET.
# New VMs get them from create.sh; dev/vm/add-nics.sh adds them to an
# existing VM. A second VM of the same DISTRO (another VM_NAME) needs its
# own: VM_NICS="52:54:00:de:c0:31 52:54:00:de:c0:32" (libvirt refuses a MAC
# another VM has, even a stopped one).
if [ -n "${VM_NICS:-}" ]; then
  read -ra VM_EXTRA_NICS <<<"$VM_NICS"
elif [ "$DISTRO" = debian ]; then
  VM_EXTRA_NICS=(52:54:00:de:c0:21 52:54:00:de:c0:22)
elif [ "$DISTRO" = fedora ]; then
  VM_EXTRA_NICS=(52:54:00:de:c0:41 52:54:00:de:c0:42)
elif [ "$DISTRO" = rocky ]; then
  VM_EXTRA_NICS=(52:54:00:de:c0:61 52:54:00:de:c0:62)
else
  VM_EXTRA_NICS=(52:54:00:de:c0:11 52:54:00:de:c0:12)
fi
