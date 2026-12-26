#!/usr/bin/env bash
# Dev VM scenario: a test Beszel hub in Docker for the Beszel agent's
# checks and screenshots (docs/monitor.md, "The Beszel agent"):
#   the hub at http://localhost:PORT (8090, or the port given; only from
#   the VM itself), with the account admin@example.com (its password, made
#   here, is in /srv/beszel/admin-pass, root only) and a system NAME
#   ("vault-dev", or the name given). Prints HUB, KEY and TOKEN for
#   pkr beszel connect (and keeps them in /srv/beszel/test.env, root only).
# Usage, as root inside a dev VM with Docker: beszel-hub.sh [PORT [NAME]]
# What the hub has of the system: beszel-hub.sh show [PORT]
# Undo with: docker rm -f beszel-hub; rm -rf /srv/beszel.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not a Packrat dev VM" >&2; exit 1; }
D=/srv/beszel EMAIL=admin@example.com VERSION=0.21.2
mkdir -p $D/data; chmod 700 $D
# the test account's password: this VM's own, made once
[ -s $D/admin-pass ] || (umask 077; openssl rand -hex 16 > $D/admin-pass)
PASS=$(cat $D/admin-pass)
show=; [ "${1:-}" = show ] && { show=1; shift; }
PORT=${1:-8090} NAME=${2:-vault-dev}
API=http://localhost:$PORT/api
field() { python3 -c 'import json,sys
d = json.load(sys.stdin)
for k in sys.argv[1].split("."): d = d[int(k)] if k.isdigit() else d[k]
print(d)' "$1"; }
login() { curl -fsS "$API/collections/users/auth-with-password" --json "{\"identity\":\"$EMAIL\",\"password\":\"$PASS\"}"; }

if [ -n "$show" ]; then
  T=$(login | field token)
  curl -fsS -H "Authorization: $T" "$API/collections/systems/records" | python3 -c 'import json,sys
for s in json.load(sys.stdin)["items"]: print(s["id"], s["name"], s["status"], s["updated"])'
  curl -fsS -H "Authorization: $T" "$API/collections/system_stats/records?sort=-created&perPage=1&filter=type%3D%271m%27" | python3 -c 'import json,sys
for r in json.load(sys.stdin)["items"]:
    s = r["stats"]; print(r["created"]); print("root", s.get("d"), "GB, used", s.get("du"))
    for k, v in sorted((s.get("efs") or {}).items()): print("disk", k, json.dumps(v))
    for k, v in sorted((s.get("z") or {}).items()): print("pool", k, json.dumps(v))
    print("keys", " ".join(sorted(s)))'
  curl -fsS -H "Authorization: $T" "$API/collections/containers/records?perPage=100" | python3 -c 'import json,sys
print("containers", " ".join(c["name"] for c in json.load(sys.stdin)["items"]) or "none")'
  exit 0
fi

docker inspect beszel-hub >/dev/null 2>&1 ||
  docker run -d --name beszel-hub --restart unless-stopped -p "127.0.0.1:$PORT:8090" -e USER_EMAIL=$EMAIL -e USER_PASSWORD=$PASS \
    -v $D/data:/beszel_data "henrygd/beszel:$VERSION" >/dev/null
for _ in $(seq 40); do curl -fsS "$API/health" >/dev/null 2>&1 && break; sleep 1; done
L=$(login); T=$(field token <<<"$L"); U=$(field record.id <<<"$L")
auth=(-H "Authorization: $T")
KEY=$(curl -fsS "${auth[@]}" "$API/beszel/info" | field key)
sys=$(curl -fsS "${auth[@]}" "$API/collections/systems/records" | python3 -c 'import json,sys
print(next((s["id"] for s in json.load(sys.stdin)["items"] if s["name"] == sys.argv[1]), ""))' "$NAME")
[ -n "$sys" ] || sys=$(curl -fsS "${auth[@]}" "$API/collections/systems/records" --json "{\"name\":\"$NAME\",\"host\":\"$NAME\",\"port\":\"45876\",\"users\":[\"$U\"]}" | field id)
fp() { curl -fsS "${auth[@]}" "$API/collections/fingerprints/records" | python3 -c 'import json,sys
print(next((f["token"] for f in json.load(sys.stdin)["items"] if f["system"] == sys.argv[1]), ""))' "$sys"; }
TOKEN=$(fp)
if [ -z "$TOKEN" ]; then
  curl -fsS "${auth[@]}" "$API/collections/fingerprints/records" --json "{\"system\":\"$sys\"}" >/dev/null
  TOKEN=$(fp)
fi
(umask 077; printf "HUB=http://localhost:%s\nKEY='%s'\nTOKEN=%s\n" "$PORT" "$KEY" "$TOKEN" > $D/test.env)
cat $D/test.env
