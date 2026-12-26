#!/bin/sh
# Packrat package: before removal.
#   rpm: $1 = 0 (erase) or 1 (upgrade)
#   deb: $1 = remove, upgrade, deconfigure or failed-upgrade
# Only a real removal stops packratd and closes the web UI's port.
set -e
case "$1" in
  0 | remove) ;;
  *) exit 0 ;;
esac
state=${PACKRAT_STATE_DIR:-/var/lib/packrat}
# the next install starts packratd again (postinstall)
if [ -d "$state" ]; then : >"$state/.removed-by-package" || true; fi
[ -d /run/systemd/system ] || exit 0
systemctl disable --now packratd.service || true
# Close the web UI's port only where the install recorded opening it, in
# the zone it used (#155). A copy that can't be removed now (firewalld
# isn't running) stays recorded.
owned=$state/package-firewall
[ -f "$owned" ] || exit 0
left=""
while read -r kind zone copy; do
  case "$kind" in
    firewalld)
      ok=0
      if systemctl is-active -q firewalld 2>/dev/null; then
        case "$copy" in
          permanent) firewall-cmd -q --permanent --zone="$zone" --remove-port=8484/tcp 2>/dev/null && ok=1 ;;
          runtime) firewall-cmd -q --zone="$zone" --remove-port=8484/tcp 2>/dev/null && ok=1 ;;
        esac
      elif [ "$copy" = runtime ]; then
        ok=1 # firewalld stopped: its runtime rules are gone already
      fi
      [ "$ok" = 1 ] || left="$left$kind $zone $copy
"
      ;;
    ufw)
      if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q "8484/tcp .*# packrat: web UI"; then
        ufw delete allow 8484/tcp >/dev/null || true
      fi
      ;;
  esac
done <"$owned"
if [ -n "$left" ]; then
  printf '%s' "$left" >"$owned" || true
else
  rm -f "$owned"
fi
