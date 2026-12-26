#!/usr/bin/env bash
# Create the dev VM: download the cloud image (AlmaLinux 10, or Debian 13
# with DISTRO=debian), create the root
# disk and the virtual data disks, and boot it with cloud-init.
. "$(dirname "$0")/lib.sh"

need virsh virt-install curl qemu-img sha256sum sha512sum
command -v xorriso >/dev/null || command -v genisoimage >/dev/null \
  || die "virt-install needs xorriso or genisoimage for cloud-init (see dev/vm/README.md)"
[ -f "$VM_SSH_KEY" ] || die "SSH public key not found: $VM_SSH_KEY (set VM_SSH_KEY)"
vm_exists && die "$VM_NAME already exists. Use 'make vm-reset' or 'make vm-destroy' first."

vsh pool-info "$VM_POOL" >/dev/null 2>&1 || die "libvirt storage pool '$VM_POOL' not found (see dev/vm/README.md)"
vsh net-info "$VM_NET" >/dev/null 2>&1 || die "libvirt network '$VM_NET' not found (see dev/vm/README.md)"
netinfo="$(vsh net-info "$VM_NET")"
if ! grep -q 'Active:.*yes' <<<"$netinfo"; then say "starting network $VM_NET"; vsh net-start "$VM_NET"; fi

# 1. Cloud image (cached, checksum-verified)
mkdir -p "$IMAGE_DIR"
img="$IMAGE_DIR/$IMAGE_FILE"
say "downloading $IMAGE_FILE (cached in $IMAGE_DIR)"
curl -fL --progress-bar -C - -o "$img" "$IMAGE_BASE_URL/$IMAGE_FILE" || [ -s "$img" ]
curl -fsSL -o "$IMAGE_DIR/$IMAGE_SUMS" "$IMAGE_BASE_URL/$IMAGE_SUMS"
want="$(grep -F "$IMAGE_FILE" "$IMAGE_DIR/$IMAGE_SUMS" | grep -oE '[0-9a-f]{64,128}' | head -n1)"
[ -n "$want" ] || die "no checksum for $IMAGE_FILE in $IMAGE_SUMS"
if [ ${#want} = 128 ]; then got="$(sha512sum "$img" | cut -d' ' -f1)"; else got="$(sha256sum "$img" | cut -d' ' -f1)"; fi
if [ "$want" != "$got" ]; then
  rm -f "$img"; die "checksum mismatch for $IMAGE_FILE (deleted; run again)"
fi
say "image checksum OK"

# 2. Base volume (uploaded once into the pool, shared read-only by root disks)
if ! vsh vol-info --pool "$VM_POOL" "$BASE_VOL" >/dev/null 2>&1; then
  size="$(qemu-img info --output=json "$img" | python3 -c 'import json,sys; print(json.load(sys.stdin)["virtual-size"])')"
  say "uploading base image to pool $VM_POOL as $BASE_VOL"
  vsh vol-create-as "$VM_POOL" "$BASE_VOL" "$size" --format qcow2
  vsh vol-upload --pool "$VM_POOL" "$BASE_VOL" "$img"
fi

# 3. Root disk (copy-on-write over the base) and data disks
say "creating disks"
vsh vol-create-as "$VM_POOL" "$VM_NAME-root.qcow2" "$VM_ROOT_SIZE" --format qcow2 \
  --backing-vol "$BASE_VOL" --backing-vol-format qcow2
disk_args=()
for spec in "${VM_DISKS[@]}"; do
  IFS=: read -r name size wwn _role <<<"$spec"
  vsh vol-create-as "$VM_POOL" "$VM_NAME-$name.qcow2" "$size" --format qcow2
  disk_args+=(--disk "vol=$VM_POOL/$VM_NAME-$name.qcow2,bus=scsi,serial=PRDEV-$name,wwn=$wwn")
done

# 4. cloud-init: one sudo user with your SSH key
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
cat >"$tmp/user-data" <<UD
#cloud-config
hostname: $VM_HOSTNAME
fqdn: $VM_HOSTNAME.local
users:
  - name: $VM_USER
    groups: [$VM_ADMIN_GROUP]
    sudo: "ALL=(ALL) NOPASSWD:ALL"
    shell: /bin/bash
    ssh_authorized_keys:
      - $(cat "$VM_SSH_KEY")
ssh_pwauth: false
UD

say "creating VM $VM_NAME"
virt-install --connect "$VM_URI" \
  --name "$VM_NAME" --memory "$VM_RAM_MB" --vcpus "$VM_VCPUS" --cpu host-passthrough \
  --osinfo "$VM_OSINFO" --import \
  --disk "vol=$VM_POOL/$VM_NAME-root.qcow2,bus=virtio" \
  --controller type=scsi,model=virtio-scsi \
  "${disk_args[@]}" \
  --network "network=$VM_NET,model=virtio" \
  $(for m in "${VM_EXTRA_NICS[@]}"; do printf -- '--network network=%s,model=virtio,mac=%s ' "$VM_NET" "$m"; done) \
  --graphics none --console pty,target_type=serial \
  ${VM_VIDEO:+--video "$VM_VIDEO"} \
  --cloud-init "user-data=$tmp/user-data" \
  --noautoconsole

wait_ssh 300
say "VM created. Next: dev/vm/provision.sh (or 'make vm' does everything)"
