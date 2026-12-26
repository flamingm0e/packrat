#!/usr/bin/env bash
# Open a shell in the dev VM, or run a command: dev/vm/ssh.sh pkr status
. "$(dirname "$0")/lib.sh"
vm_ssh -t "$@"
