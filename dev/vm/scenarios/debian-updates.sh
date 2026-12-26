#!/usr/bin/env bash
# Debian dev VM (DISTRO=debian): put real updates in front of Packrat by
# installing older versions still in the archive: the Kerberos libraries
# from trixie (the security archive has newer ones: security updates),
# the kernel metapackage from trixie (a kernel update), and Docker CE's
# CLI one release back (a bug-fix update). make vm-reset DISTRO=debian
# undoes it.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
# the oldest binary version of a package in a suite ("trixie/main")
old() { apt-cache madison "$1" | awk -v s="$2" '$0 ~ s && / Packages$/ {print $3}' | sort -V | head -n1; }
krb="$(old libkrb5-3 'trixie/main')"
kern="$(old linux-image-amd64 'trixie/main')"
dockerv="$(apt-cache madison docker-ce-cli | awk '/ Packages$/ {print $3}' | sed -n 2p)"
apt-get install -y -q --allow-downgrades \
  "libkrb5-3=$krb" "libk5crypto3=$krb" "libkrb5support0=$krb" "libgssapi-krb5-2=$krb" \
  "linux-image-amd64=$kern" "docker-ce-cli=$dockerv" >/dev/null
echo "Kerberos libraries at $krb, linux-image-amd64 at $kern, docker-ce-cli at $dockerv"
apt-get -s upgrade --with-new-pkgs | grep '^Inst' || true
