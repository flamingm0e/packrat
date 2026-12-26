#!/usr/bin/env bash
# Runs inside the dev VM as root, after docs-backups.sh and docs-apps.sh: what
# the guide's "What's covered" shows (Phase 18 part 4). REMOTE is the address
# of another machine whose root takes this VM's Packrat SSH key (the Debian
# dev VM); here it's called nas-parents.example.net.
#   documents-out  rsync push there, run today, marked offsite
#   team-out       the same for the share team, its run set back 12 days, so
#                  its copy is overdue
#   notes, player  backed up with their stacks by the restic plan apps
# What only tests use is marked as not needed.
set -euo pipefail
export PATH="/usr/local/bin:$PATH"
: "${REMOTE:?the address of the other machine}"
host=nas-parents.example.net
sed -i "/ $host\$/d" /etc/hosts
echo "$REMOTE $host" >> /etc/hosts
ssh-keyscan -t ed25519 "$host" 2>/dev/null > /tmp/hostkey
print=$(ssh-keygen -lf /tmp/hostkey | awk '{print $2}')
rm -f /tmp/hostkey
for x in documents team; do
  pkr sync list | grep -q "$x-out" ||
    pkr sync create "$x-out" --push --local "/NASPool/$x" --remote "root@$host:/srv/from-vault/$x" --every daily --at 01:30 --trust "$print" --yes
  pkr sync run "$x-out" --wait --yes
done
pkr restic list | grep -q '^apps ' ||
  pkr restic create apps --stacks notes,player --repository local --every daily --at 04:30 --keep daily=7,weekly=4 --yes
pkr restic run apps --wait --yes
systemctl stop packratd
python3 - <<'P'
import datetime, json, sqlite3
db = sqlite3.connect('/var/lib/packrat/packrat.db')
back = datetime.timedelta(days=12)
for i, data in db.execute("select id, data from jobs where json_extract(data, '$.pool') = 'rsync-team-out'").fetchall():
    j = json.loads(data)
    for k in ('due', 'started', 'finished'):
        t = datetime.datetime.fromisoformat(j[k][:19]) - back
        j[k] = t.isoformat() + 'Z'
    db.execute('update jobs set finished = finished - ?, data = ? where id = ?', (int(back.total_seconds()), json.dumps(j), i))
db.commit()
P
systemctl start packratd
sleep 5
pkr backup coverage offsite "$host" yes
for x in NASPool/sshcopies NASPool/apps/dset NASPool/swap-vol NASPool/vm-disk tagger toolbox whoami; do
  pkr backup coverage needed "$x" no || true
done
