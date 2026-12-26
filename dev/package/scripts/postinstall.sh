#!/bin/sh
# Packrat package: after install or upgrade.
#   rpm: $1 = 1 (install) or 2 (upgrade)
#   deb: $1 = configure, $2 = the version before ("" on a first install)
# A first install starts packratd (read-only, as every fresh install) and
# opens the web UI's port in firewalld or an active ufw; an upgrade
# restarts packratd. An
# install after a removal that kept the settings (apt remove, where dpkg
# still passes the old version) counts as a first install: the removal
# left a marker.
set -e
fresh=0
case "$1" in
  1) fresh=1 ;;
  configure) [ -n "$2" ] || fresh=1 ;;
esac
state=${PACKRAT_STATE_DIR:-/var/lib/packrat}
removed=$state/.removed-by-package
if [ -e "$removed" ]; then
  fresh=1
  rm -f "$removed"
fi
if command -v systemd-sysusers >/dev/null 2>&1; then
  systemd-sysusers /usr/lib/sysusers.d/packrat.conf || true
fi
getent group packrat >/dev/null 2>&1 || groupadd --system packrat || true
# no systemd running (a container or a chroot): nothing to start
[ -d /run/systemd/system ] || exit 0
systemctl daemon-reload || true
if [ "$fresh" = 0 ]; then
  systemctl try-restart packratd.service || true
  exit 0
fi
systemctl enable --now packratd.service || true
# The web UI's port: only the copies that aren't there yet are added, and
# each one added is recorded (zone included) so removal takes away just
# those, never a rule the operator had already (#155).
owned=$state/package-firewall
mkdir -p "$state" 2>/dev/null || true
if systemctl is-active -q firewalld 2>/dev/null; then
  zone=$(firewall-cmd --get-default-zone 2>/dev/null || true)
  if [ -n "$zone" ]; then
    if ! firewall-cmd -q --permanent --zone="$zone" --query-port=8484/tcp 2>/dev/null &&
      firewall-cmd -q --permanent --zone="$zone" --add-port=8484/tcp; then
      echo "firewalld $zone permanent" >>"$owned" || true
    fi
    if ! firewall-cmd -q --zone="$zone" --query-port=8484/tcp 2>/dev/null &&
      firewall-cmd -q --zone="$zone" --add-port=8484/tcp; then
      echo "firewalld $zone runtime" >>"$owned" || true
    fi
  fi
elif command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q '^Status: active'; then
  if ! ufw status 2>/dev/null | grep -Eq '^8484(/tcp)? +ALLOW'; then
    if ufw allow 8484/tcp comment 'packrat: web UI' >/dev/null; then
      echo "ufw" >>"$owned" || true
    fi
  fi
fi
host=$(hostname -f 2>/dev/null || hostname)
cat <<MSG

Packrat is running, read-only until you switch it to managing.
  Open https://$host:8484 and accept the certificate.
  First-run setup asks for a code:  sudo pkr setup code
  Status:                           sudo pkr status

MSG
