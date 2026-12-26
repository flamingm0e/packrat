#!/bin/sh
# Packrat package: after removal.
#   rpm: $1 = 0 (erase) or 1 (upgrade)
#   deb: $1 = remove, purge, upgrade, …
# Removing keeps /etc/packrat (settings) and /var/lib/packrat (history);
# purging a .deb (apt purge packrat) removes them too.
set -e
if [ -d /run/systemd/system ]; then
  systemctl daemon-reload || true
fi
if [ "$1" = purge ]; then
  rm -rf /etc/packrat /var/lib/packrat
fi
