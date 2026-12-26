#!/usr/bin/env bash
# Install Packrat on a real machine. By default in FORCED read-only mode
# (packratd -read-only): it watches, alerts and shows plans, but can't
# change disks, pools, mounts, schedules or boot settings, and can't be
# switched to managing until this service is replaced. Nothing on the
# target is touched except the files listed below.
#
#   dev/nas/install.sh root@nas                    install or update (forced read-only)
#   dev/nas/install.sh root@nas --allow-managing   install or update without the lock:
#                       Packrat still starts read-only; managing needs `pkr mode manage`
#                       (typing MANAGE) or the setup wizard. Asks you to type the
#                       machine's host name (short or full) or the address you gave.
#   dev/nas/install.sh root@nas --uninstall
#   dev/nas/install.sh root@nas --uninstall --purge   also remove /etc/packrat and /var/lib/packrat
#
# Installs: /usr/local/bin/{packratd,pkr}, /etc/systemd/system/packratd.service,
# the "packrat" group; opens 8484/tcp (the web UI) in firewalld's default zone
# when firewalld runs (--uninstall closes it). packratd creates /etc/packrat (config, TLS
# certificate) and /var/lib/packrat (job and alert history).
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
TARGET="${1:-}"
shift || true
[ -n "$TARGET" ] || { echo "usage: $0 user@host [--uninstall [--purge]]" >&2; exit 2; }
# PACKRAT_SSH_OPTS: extra ssh/scp options (e.g. for a test VM's host key).
read -r -a XOPTS <<<"${PACKRAT_SSH_OPTS:-}"
SSH=(ssh -o BatchMode=yes "${XOPTS[@]}" "$TARGET")

ALLOW=0
if [ "${1:-}" = "--allow-managing" ]; then
  ALLOW=1
  h="${TARGET#*@}"
  # Ask for the machine's own name: it proves you're pointed at the right
  # box (an address alone doesn't). The address you gave works too.
  err="$(mktemp)"
  name="$(ssh -n -o BatchMode=yes "${XOPTS[@]}" "$TARGET" hostname 2>"$err" || true)"
  if [ -z "$name" ]; then
    echo "can't reach $TARGET over SSH: $(tr -d '\r' <"$err" | tail -n1)" >&2
    grep -q "Permission denied" "$err" && echo "This script needs key login (it can't type a password). Copy your key once: ssh-copy-id $TARGET" >&2
    grep -q "Host key verification failed" "$err" && echo "Accept the machine's host key first: ssh $TARGET true" >&2
    rm -f "$err"; exit 1
  fi
  rm -f "$err"
  echo "--allow-managing installs Packrat on $name ($h) WITHOUT the read-only lock."
  echo "It still starts read-only. Once you switch it to managing (pkr mode manage,"
  echo "or the setup wizard), it can change this machine: adopt and import pools,"
  echo "run scrubs and syncs, write smb.conf and /etc/exports, create users,"
  echo "datasets and snapshots, run Docker stacks, backups and sync jobs. Every"
  echo "change shows its plan first."
  printf 'Type its host name (%s) to go on: ' "${name%%.*}"
  read -r typed || typed=""
  lc() { printf '%s' "$1" | tr '[:upper:]' '[:lower:]'; }
  case "$(lc "$typed")" in
    "$(lc "$name")" | "$(lc "${name%%.*}")" | "$(lc "$h")") ;;
    *) echo "not confirmed (expected ${name%%.*}): nothing changed" >&2; exit 1 ;;
  esac
fi

if [ "${1:-}" = "--uninstall" ]; then
  purge=0; [ "${2:-}" = "--purge" ] && purge=1
  "${SSH[@]}" "set -e
    systemctl disable --now packratd 2>/dev/null || true
    # close 8484/tcp only where the install recorded opening it (#155)
    f=/var/lib/packrat/package-firewall
    if [ -f \$f ] && systemctl is-active -q firewalld 2>/dev/null; then
      while read -r kind zone copy; do
        [ \"\$kind\" = firewalld ] || continue
        if [ \"\$copy\" = permanent ]; then firewall-cmd -q --permanent --zone=\"\$zone\" --remove-port=8484/tcp || true
        else firewall-cmd -q --zone=\"\$zone\" --remove-port=8484/tcp || true; fi
      done <\$f
      rm -f \$f
    fi
    rm -f /etc/systemd/system/packratd.service /usr/local/bin/packratd /usr/local/bin/pkr
    systemctl daemon-reload
    if [ $purge = 1 ]; then rm -rf /etc/packrat /var/lib/packrat; echo 'removed Packrat, its config and history'; else echo 'removed Packrat (kept /etc/packrat and /var/lib/packrat)'; fi"
  exit 0
fi

for b in packratd pkr; do
  [ -x "$ROOT/bin/linux-amd64/$b" ] || { echo "missing bin/linux-amd64/$b: run 'make build-linux'" >&2; exit 1; }
done

echo "==> checking $TARGET"
"${SSH[@]}" "ALLOW=$ALLOW"'; . /etc/os-release; echo "    $PRETTY_NAME, kernel $(uname -r)"
  case "$ID $ID_LIKE" in *rhel*|*fedora*|*almalinux*|*debian*) ;; *) echo "    unsupported distribution" >&2; exit 1;; esac
  if [ "$ALLOW" = 0 ] && systemctl is-active -q packratd 2>/dev/null && ! grep -q -- "-read-only" /etc/systemd/system/packratd.service 2>/dev/null; then
    echo "    a packratd without -read-only is running here; refusing to replace it (update it with --allow-managing)" >&2; exit 1
  fi
  for t in smartctl lsblk; do command -v $t >/dev/null || echo "    note: $t not found (needed for disk details)"; done
  true'

if [ $ALLOW = 1 ]; then
  echo "==> installing (managing allowed; starts read-only)"
  FLAG="" DESC="Packrat daemon" WHY="# No -read-only: managing mode is allowed (pkr mode manage switches to it)."
else
  echo "==> installing (forced read-only)"
  FLAG="-read-only " DESC="Packrat daemon (forced read-only)" WHY="# -read-only: Packrat watches and alerts but never changes the system."
fi
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
cat >"$TMP/packratd.service" <<UNIT
[Unit]
Description=$DESC
After=network-online.target local-fs.target zfs.target
Wants=network-online.target

[Service]
Type=simple
$WHY
ExecStart=/usr/local/bin/packratd ${FLAG}-socket /run/packrat/packratd.sock -socket-group packrat
RuntimeDirectory=packrat
RuntimeDirectoryMode=0755
StateDirectory=packrat
StateDirectoryMode=0750
Restart=on-failure
RestartSec=2

[Install]
WantedBy=multi-user.target
UNIT
"${SSH[@]}" 'rm -rf /tmp/packrat-install && mkdir -p /tmp/packrat-install'
scp -q "${XOPTS[@]}" "$ROOT/bin/linux-amd64/packratd" "$ROOT/bin/linux-amd64/pkr" "$TMP/packratd.service" "$TARGET:/tmp/packrat-install/"
"${SSH[@]}" 'set -e; cd /tmp/packrat-install
  install -m 0755 packratd pkr /usr/local/bin/
  install -m 0644 packratd.service /etc/systemd/system/packratd.service
  getent group packrat >/dev/null || groupadd --system packrat
  command -v restorecon >/dev/null && restorecon -F /usr/local/bin/packratd /usr/local/bin/pkr /etc/systemd/system/packratd.service || true
  systemctl daemon-reload
  systemctl enable packratd >/dev/null 2>&1
  systemctl restart packratd
  rm -rf /tmp/packrat-install
  # the web UI: open 8484/tcp in the default zone (now and after a reboot),
  # recording each copy it adds so --uninstall removes only those (#155)
  if systemctl is-active -q firewalld 2>/dev/null; then
    zone=$(firewall-cmd --get-default-zone)
    owned=/var/lib/packrat/package-firewall
    mkdir -p /var/lib/packrat
    if ! firewall-cmd -q --permanent --zone="$zone" --query-port=8484/tcp; then
      firewall-cmd -q --permanent --zone="$zone" --add-port=8484/tcp && echo "firewalld $zone permanent" >>"$owned"
    fi
    if ! firewall-cmd -q --zone="$zone" --query-port=8484/tcp; then
      firewall-cmd -q --zone="$zone" --add-port=8484/tcp && echo "firewalld $zone runtime" >>"$owned"
    fi
    echo "    firewalld: 8484/tcp open in the $zone zone"
  fi
  for i in 1 2 3 4 5 6 7 8 9 10; do [ -S /run/packrat/packratd.sock ] && break; sleep 1; done
  echo; /usr/local/bin/pkr status | sed "s/^/    /"'

host="${TARGET#*@}"
if [ $ALLOW = 1 ]; then
  state="Packrat runs on $host with managing allowed. A fresh install starts read-only:
    see the mode with: ssh $TARGET pkr mode   switch with: ssh -t $TARGET pkr mode manage"
else
  state="Packrat runs read-only on $host and can't be switched to managing."
fi
cat <<EOF

==> done. $state
    Next:
      1. Open https://$host:8484 (accept the certificate; its fingerprint is in pkr status above)
      2. First-run setup asks for this code:  ssh $TARGET pkr setup code
         (or skip the wizard and create the admin account: ssh -t $TARGET pkr admin init)
      3. See what it would do:       ssh $TARGET pkr pool scan
    Remove it again:                 $0 $TARGET --uninstall
EOF
