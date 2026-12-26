#!/usr/bin/env bash
# Install bin/linux-amd64/{packratd,pkr} in the dev VM and (re)start packratd.
. "$(dirname "$0")/lib.sh"
ROOT="$(cd "$HERE/../.." && pwd)"
for b in packratd pkr; do [ -x "$ROOT/bin/linux-amd64/$b" ] || die "missing bin/linux-amd64/$b (run 'make build-linux')"; done
vm_running || die "$VM_NAME is not running"
say "installing packratd and pkr in $VM_NAME"
vm_ssh 'rm -rf /tmp/packrat-deploy && mkdir -p /tmp/packrat-deploy'
vm_scp "$ROOT/bin/linux-amd64/packratd" "$ROOT/bin/linux-amd64/pkr" "$HERE/files/packratd.service" /tmp/packrat-deploy/
vm_ssh 'set -e; cd /tmp/packrat-deploy
  sudo install -m 0755 packratd pkr /usr/local/bin/
  sudo install -m 0644 packratd.service /etc/systemd/system/packratd.service
  getent group packrat >/dev/null || sudo groupadd --system packrat
  sudo usermod -aG packrat "$USER"
  command -v restorecon >/dev/null && sudo restorecon -F /usr/local/bin/packratd /usr/local/bin/pkr /etc/systemd/system/packratd.service
  sudo systemctl daemon-reload
  sudo systemctl enable packratd >/dev/null 2>&1
  sudo systemctl restart packratd
  sleep 1; systemctl is-active packratd'

# The web admin login: the password lives on the host, next to the cached
# VM images (never in the repo), and is set in the VM when it differs.
# make docs-screenshots reads it from there.
PASS_FILE="$IMAGE_DIR/admin-pass"
if [ ! -s "$PASS_FILE" ]; then
  mkdir -p "$IMAGE_DIR"
  (umask 077; head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' > "$PASS_FILE")
fi
pw="$(cat "$PASS_FILE")"
sum="$(printf '%s' "$pw" | sha256sum | cut -d' ' -f1)"
vm_ssh "set -e; for _ in \$(seq 20); do sudo /usr/local/bin/pkr system tools >/dev/null 2>&1 && break; sleep 1; done
  sudo mkdir -p /var/lib/packrat-dev
  if [ \"\$(sudo cat /var/lib/packrat-dev/admin-pass.sha256 2>/dev/null)\" != '$sum' ]; then
    if sudo grep -q '^\[\[user\]\]' /etc/packrat/users.toml 2>/dev/null; then
      printf '%s\n%s\n' '$pw' '$pw' | sudo /usr/local/bin/pkr admin passwd admin >/dev/null
    else
      printf 'admin\n%s\n%s\n' '$pw' '$pw' | sudo /usr/local/bin/pkr admin init >/dev/null
    fi
    echo '$sum' | sudo tee /var/lib/packrat-dev/admin-pass.sha256 >/dev/null
    echo 'set the web admin password (admin, from $PASS_FILE)'
  fi"

# Every tool Packrat knows (internal/tools), so each feature can be tried
# without a detour. Set VM_KEEP_MISSING_TOOLS=1 to test an install flow.
if [ "${VM_KEEP_MISSING_TOOLS:-0}" != 1 ] && vm_ssh 'sudo /usr/local/bin/pkr system tools' | grep -q ' missing · '; then
  say "installing the tools Packrat uses that the VM lacks"
  # installs need managing mode; the mode the VM was in comes back after
  vm_ssh 'set -eo pipefail; P="sudo /usr/local/bin/pkr"
    was=$($P mode | grep -qi managing && echo manage || echo read-only)
    [ "$was" = manage ] || echo MANAGE | $P mode manage >/dev/null
    rc=0; $P system tools install all --yes --wait | tail -3 || rc=$?
    [ "$was" = manage ] || $P mode read-only >/dev/null
    exit $rc'
fi
say "done. Web UI: https://$(vm_ip):8484  (admin, password in $PASS_FILE; try: make vm-status)"
