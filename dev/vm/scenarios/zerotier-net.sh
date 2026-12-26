#!/usr/bin/env bash
# Dev VM scenario: a ZeroTier network for Network › Remote access ›
# ZeroTier, run by the NAS's own zerotier-one (every node has a built-in
# network controller), so no ZeroTier Central account is needed:
#   zerotier-net.sh create     a private network "home-mesh" (10.147.17.0/24,
#                              a route to 192.168.50.0/24 via 10.147.17.1);
#                              prints its ID (also in /root/zt-network)
#   zerotier-net.sh approve    authorize this NAS on it
#   zerotier-net.sh unapprove  take the authorization back (the NAS waits for
#                              approval after leaving and joining again)
# Needs ZeroTier running (pkr zerotier setup --wait). Runs as root inside
# the VM. The network stays in /var/lib/zerotier-one/controller.d, removing
# ZeroTier too; `make vm-reset` clears it.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
command -v zerotier-cli >/dev/null || { echo "ZeroTier missing: pkr zerotier setup --wait" >&2; exit 1; }

tok=$(cat /var/lib/zerotier-one/authtoken.secret)
node=$(zerotier-cli info | awk '{print $3}')
api() { curl -fsS -H "X-ZT1-Auth: $tok" "$@"; }

case "${1:-}" in
create)
	if [ -s /root/zt-network ]; then cat /root/zt-network; exit 0; fi
	api -X POST -d '{"name":"home-mesh","private":true,"v4AssignMode":{"zt":true},"ipAssignmentPools":[{"ipRangeStart":"10.147.17.10","ipRangeEnd":"10.147.17.250"}],"routes":[{"target":"10.147.17.0/24"},{"target":"192.168.50.0/24","via":"10.147.17.1"}]}' \
		"http://127.0.0.1:9993/controller/network/${node}______" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])' > /root/zt-network
	cat /root/zt-network
	;;
approve | unapprove)
	nw=$(cat /root/zt-network)
	auth=$([ "$1" = approve ] && echo true || echo false)
	api -o /dev/null -X POST -d "{\"authorized\":$auth}" "http://127.0.0.1:9993/controller/network/$nw/member/$node"
	echo "$1d $node on $nw"
	;;
*)
	echo "usage: $0 create | approve | unapprove" >&2
	exit 2
	;;
esac
