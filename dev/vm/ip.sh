#!/usr/bin/env bash
. "$(dirname "$0")/lib.sh"
ip="$(vm_ip)"; [ -n "$ip" ] || die "$VM_NAME has no IP address"; echo "$ip"
