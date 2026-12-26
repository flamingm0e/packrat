#!/usr/bin/env bash
# Debian dev VM (DISTRO=debian): set the network up the way Debian's server
# installer does (ifupdown with dhcpcd, /etc/network/interfaces) instead of
# the cloud image's netplan with systemd-networkd, to test moving it to
# NetworkManager (pkr net move). Reboot afterwards (the host's ssh.sh comes
# back at the same address). make vm-reset DISTRO=debian undoes it.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get install -y -q ifupdown dhcpcd-base >/dev/null
mkdir -p /etc/network/interfaces.d
cat >/etc/network/interfaces <<'IF'
# This file describes the network interfaces available on your system
# and how to activate them. For more information, see interfaces(5).

source /etc/network/interfaces.d/*

# The loopback network interface
auto lo
iface lo inet loopback

# The primary network interface
allow-hotplug enp3s0
iface enp3s0 inet dhcp
IF
rm -f /etc/netplan/*.yaml
mkdir -p /etc/cloud/cloud.cfg.d
echo 'network: {config: disabled}' >/etc/cloud/cloud.cfg.d/99-disable-network-config.cfg
systemctl disable systemd-networkd.service systemd-networkd.socket systemd-networkd-wait-online.service 2>/dev/null || true
systemctl enable networking
echo "ifupdown set up: reboot now (sudo systemctl reboot)"
