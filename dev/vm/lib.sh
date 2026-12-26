# Shared helpers for the dev VM scripts.
# shellcheck shell=bash
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=config.sh
. "$HERE/config.sh"

say()  { printf '\033[1m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[33m!!\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[31mxx\033[0m %s\n' "$*" >&2; exit 1; }

vsh() { virsh -q -c "$VM_URI" "$@"; }

need() {
  local missing=()
  for c in "$@"; do command -v "$c" >/dev/null 2>&1 || missing+=("$c"); done
  [ ${#missing[@]} -eq 0 ] || die "missing tools: ${missing[*]} (see dev/vm/README.md)"
}

vm_exists() { vsh dominfo "$VM_NAME" >/dev/null 2>&1; }
vm_running() { [ "$(vsh domstate "$VM_NAME" 2>/dev/null)" = "running" ]; }

vm_ip() {
  # The main port's newest lease: a port can hold several (another DHCP
  # client ID, such as after moving Debian's network to NetworkManager),
  # and only the one renewed last is in use.
  local mac
  mac="$(vsh domiflist "$VM_NAME" 2>/dev/null | awk '$2 == "network" {print $5; exit}')"
  [ -n "$mac" ] || return 0
  vsh net-dhcp-leases "$VM_NET" --mac "$mac" 2>/dev/null |
    awk '/ipv4/ {split($5, a, "/"); print $1 " " $2 " " a[1]}' | sort -r | awk 'NR == 1 {print $3}'
}

SSH_OPTS=(-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=5)

wait_ssh() {
  local timeout="${1:-300}" ip="" start=$SECONDS
  say "waiting for $VM_NAME to come up (up to ${timeout}s)"
  while (( SECONDS - start < timeout )); do
    ip="$(vm_ip || true)"
    if [ -n "$ip" ] && ssh "${SSH_OPTS[@]}" "$VM_USER@$ip" true 2>/dev/null; then
      say "$VM_NAME is up at $ip"
      return 0
    fi
    sleep 3
  done
  die "timed out waiting for SSH on $VM_NAME"
}

vm_ssh() {
  local ip; ip="$(vm_ip)"; [ -n "$ip" ] || die "$VM_NAME has no IP address (is it running?)"
  ssh "${SSH_OPTS[@]}" "$VM_USER@$ip" "$@"
}

vm_scp() { # vm_scp <local...> <remote-dir>
  local ip; ip="$(vm_ip)"; [ -n "$ip" ] || die "$VM_NAME has no IP address"
  local dest="${*: -1}"; local srcs=("${@:1:$#-1}")
  scp -q "${SSH_OPTS[@]}" -r "${srcs[@]}" "$VM_USER@$ip:$dest"
}
