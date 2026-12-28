#!/usr/bin/bash
# Let the dev VM's disks "sleep" (Phase 22). Virtual disks take the standby
# command and stay awake, so this puts a script in front of smartctl that
# remembers the command, and forgets it at the disk's next read or write.
# The disks must be SATA: dev/vm/sata-disks.sh. What it was asked is in
# /run/fakesleep/log.
#   sleeping-disks.sh        on
#   sleeping-disks.sh undo   the real smartctl again
set -euo pipefail
real=/usr/sbin/smartctl.real
if [ "${1:-}" = undo ]; then
  [ -f $real ] && mv $real /usr/sbin/smartctl
  rm -rf /run/fakesleep
  exit
fi
[ -f $real ] || mv /usr/sbin/smartctl $real
cat >/usr/sbin/smartctl <<'EOS'
#!/usr/bin/bash
# dev/vm/scenarios/sleeping-disks.sh
R=/usr/sbin/smartctl.real; D=/run/fakesleep; mkdir -p $D
dev=$(readlink -f "${@: -1}"); n=${dev##*/}
cnt() { awk -v d="$n" '$3==d{print $4+$8+$15}' /proc/diskstats; }
echo "$(date +%T) $n $*" >> $D/log
if [ "$1" = -s ] && [ "$2" = standby,now ]; then "$R" "$@"; c=$?; [ $c = 0 ] && cnt > $D/$n; exit $c; fi
if [ -f $D/$n ] && [ "$(cat $D/$n)" = "$(cnt)" ]; then
  case " $* " in *" -n standby"*) echo '{"json_format_version":[1,0],"smartctl":{"version":[7,4],"exit_status":0,"messages":[{"string":"Device is in STANDBY mode, exit(0)","severity":"information"}]},"device":{"name":"'$dev'","type":"sat","protocol":"ATA"}}'; exit 0;; esac
fi
rm -f $D/$n; exec "$R" "$@"
EOS
chmod 755 /usr/sbin/smartctl
command -v restorecon >/dev/null && restorecon /usr/sbin/smartctl
