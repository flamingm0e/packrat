#!/usr/bin/env bash
# Fedora dev VM (DISTRO=fedora): put real updates in front of Packrat by
# going back to older versions still in the repositories: c-ares, curl
# and SQLite from Fedora's release repository (the updates repository has
# newer ones with security advisories: security updates), and Docker CE's
# CLI one release back (a bug-fix update). make vm-reset DISTRO=fedora
# undoes it.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
dnf -y -q downgrade --repo=fedora c-ares libcurl curl sqlite-libs >/dev/null
prev="$(dnf -q repoquery --qf '%{evr}\n' docker-ce-cli 2>/dev/null | sort -V | tail -n2 | head -n1)"
dnf -y -q downgrade "docker-ce-cli-$prev" >/dev/null
echo "c-ares $(rpm -q --qf '%{version}-%{release}' c-ares), curl $(rpm -q --qf '%{version}-%{release}' curl), sqlite-libs $(rpm -q --qf '%{version}-%{release}' sqlite-libs), docker-ce-cli $prev"
dnf -q check-update || true
