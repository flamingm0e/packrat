#!/usr/bin/env bash
# Dev VM scenario: locks in a restic repository Packrat has set up (Phase
# 14), for the locks on the Backups page, Unlock and the done-when:
#   restic-locks.sh [both|stale|laptop|clear] [REPOSITORY]
#   stale   a stale lock this NAS left: a backup killed with kill -9 partway
#   laptop  a live lock from "laptop": a backup run with the host name
#           laptop (its own UTS namespace) and stopped with SIGSTOP, so its
#           lock stays and isn't refreshed: stale 30 minutes later
#   both    (the default) both
#   clear   ends the stopped backup, removes the repository's locks, forgets
#           the snapshots these backups made and prunes
# REPOSITORY is a Packrat repository's name (default local, from
# docs-backups.sh). Runs as root inside the VM. Undo with `clear` or
# `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
what=${1:-both} name=${2:-local}
where=$(/usr/local/bin/pkr restic repo show "$name" | awk '$1 == "restic" && $2 != "by" {print $2; exit}')
[ -n "$where" ] || { echo "no restic repository $name" >&2; exit 1; }
R=(-r "$where" --password-file "/etc/packrat/secrets/restic-$name.password" --cache-dir /var/cache/packrat/restic)
env=/etc/packrat/secrets/restic-$name.env
if [ -f "$env" ]; then set -a; . "$env"; set +a; fi
pidfile=/run/packrat-laptop-restic-$name.pid
data=/var/tmp/restic-lock-data-$name

case $what in
clear)
	if [ -s "$pidfile" ]; then
		kill -9 "$(cat "$pidfile")" 2>/dev/null || true
		rm -f "$pidfile"
	fi
	sleep 1
	restic "${R[@]}" unlock --remove-all
	rm -f "$data"
	# backups that finished anyway; then the killed backups' data is unused,
	# and prune frees it
	ids=$(restic "${R[@]}" snapshots --path "$data" --json | python3 -c 'import json,sys; print(" ".join(s["id"] for s in json.load(sys.stdin) or []))')
	[ -z "$ids" ] || restic "${R[@]}" forget $ids -q
	restic "${R[@]}" prune -q
	exit 0 ;;
both|stale|laptop) ;;
*) echo "usage: restic-locks.sh [both|stale|laptop|clear] [REPOSITORY]" >&2; exit 1 ;;
esac

# big enough that the backup is still running when it's stopped
[ -s "$data" ] || head -c 1500M /dev/urandom > "$data"

if [ "$what" != laptop ]; then
	# a backup killed partway: its lock stays, its process is gone
	restic "${R[@]}" backup "$data" -q & pid=$!
	sleep 1.5
	kill -9 "$pid"; wait "$pid" 2>/dev/null || true
fi

if [ "$what" != stale ]; then
	# a "laptop" backing up, stopped: its lock stays live for 30 minutes
	setsid unshare --uts --fork bash -c 'hostname laptop; exec "$@"' _ restic "${R[@]}" backup "$data" -q </dev/null >/dev/null 2>&1 &
	sleep 1.5
	child=""
	for p in $(pgrep -x restic); do
		[ "$(nsenter -t "$p" -u hostname 2>/dev/null)" = laptop ] && child=$p
	done
	[ -n "$child" ] || { echo "the laptop backup didn't start" >&2; exit 1; }
	kill -STOP "$child"
	echo "$child" > "$pidfile"
	echo "laptop's restic is PID $child, stopped; its lock goes stale 30 minutes from now"
fi
sleep 1
restic "${R[@]}" list locks --no-lock
