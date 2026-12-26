#!/usr/bin/env bash
# Dev VM scenario: a stand-in for another site's WireGuard server, for the
# WireGuard client (Network › Remote access › Connect to another site):
#   netns "site", reached over a veth pair (NAS 10.99.0.1/30, site
#   10.99.0.2/30), with its own WireGuard server wgsite (10.20.0.1/24,
#   UDP 51820) and a host behind it, 10.50.0.10 (on the site's lo).
# Writes the configs the site "made for this NAS" to /root/site/:
#   offsite.conf  split tunnel: 10.20.0.0/24 and 10.50.0.0/24
#   full.conf     the same with AllowedIPs = 0.0.0.0/0, ::/0 (refused)
# Then: pkr wireguard connect offsite --conf /root/site/offsite.conf
# Needs wireguard-tools (pkr wireguard install). Runs as root inside the VM;
# undo with `ip netns del site; ip link del vs0` or `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
command -v wg >/dev/null || { echo "wireguard-tools missing: pkr wireguard install --wait" >&2; exit 1; }

ip netns list | grep -qw site && { echo "site exists already"; exit 0; }
mkdir -p /root/site && chmod 700 /root/site
cd /root/site
umask 077
wg genkey > site.key; wg pubkey < site.key > site.pub
wg genkey > nas.key;  wg pubkey < nas.key > nas.pub

ip netns add site
ip link add vs0 type veth peer name vs1
ip link set vs1 netns site
ip addr add 10.99.0.1/30 dev vs0 && ip link set vs0 up
ip -n site addr add 10.99.0.2/30 dev vs1 && ip -n site link set vs1 up
ip -n site link set lo up && ip -n site addr add 10.50.0.10/32 dev lo
ip -n site link add wgsite type wireguard
ip netns exec site wg set wgsite listen-port 51820 private-key site.key peer "$(cat nas.pub)" allowed-ips 10.20.0.2/32
ip -n site addr add 10.20.0.1/24 dev wgsite && ip -n site link set wgsite up

cat > offsite.conf <<EOF
[Interface]
PrivateKey = $(cat nas.key)
Address = 10.20.0.2/32
DNS = 10.20.0.1

[Peer]
PublicKey = $(cat site.pub)
Endpoint = 10.99.0.2:51820
AllowedIPs = 10.20.0.0/24, 10.50.0.0/24
PersistentKeepalive = 25
EOF
sed 's#^AllowedIPs = .*#AllowedIPs = 0.0.0.0/0, ::/0#' offsite.conf > full.conf
echo "site up: configs in /root/site (offsite.conf, full.conf)"
