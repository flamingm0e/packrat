#!/usr/bin/env bash
# Dev VM scenario: Tailscale connected to a test Headscale, for the
# Tailscale panel's screenshot (docs/network.md, "Screenshots") and checks:
#   a throwaway CA and a certificate for 127.0.0.1 (the CA added to the
#   system's trust, so tailscaled accepts it), headscale/headscale:0.26 in
#   Docker on https://127.0.0.1:8443, a user "nas" and a pre-authorized key,
#   then pkr tailscale setup and pkr tailscale up --login-server … --auth-key;
#   then a second device, "laptop": another tailscaled in userspace mode
#   (unit packrat-test-ts-laptop, its own socket and port), so the Devices
#   list has a peer, pinged so its connection shows as direct; then the NAS
#   shares its network (approved) and offers an exit node (not approved).
# Runs as root inside the EL10 dev VM (Docker running). Undo with
# `make vm-reset`, or: systemctl stop packrat-test-ts-laptop;
# pkr tailscale remove; docker rm -f headscale.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr
D=/srv/headscale
mkdir -p $D/config $D/lib
cd $D/config

if [ ! -f ca.crt ]; then
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=Packrat test CA" -keyout ca.key -out ca.crt 2>/dev/null
  openssl req -newkey rsa:2048 -nodes -subj "/CN=127.0.0.1" -keyout server.key -out server.csr 2>/dev/null
  printf 'subjectAltName=IP:127.0.0.1\nbasicConstraints=CA:FALSE\nextendedKeyUsage=serverAuth\n' > ext.cnf
  openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 30 -extfile ext.cnf -out server.crt 2>/dev/null
  cp ca.crt /etc/pki/ca-trust/source/anchors/packrat-test-headscale.crt
  update-ca-trust
fi

cat > config.yaml <<'EOF'
server_url: https://127.0.0.1:8443
listen_addr: 0.0.0.0:8443
metrics_listen_addr: 127.0.0.1:9090
grpc_listen_addr: 127.0.0.1:50443
tls_cert_path: /etc/headscale/server.crt
tls_key_path: /etc/headscale/server.key
noise:
  private_key_path: /var/lib/headscale/noise_private.key
prefixes:
  v4: 100.64.0.0/10
  allocation: sequential
derp:
  server:
    enabled: false
  urls:
    - https://controlplane.tailscale.com/derpmap/default
  auto_update_enabled: false
database:
  type: sqlite
  sqlite:
    path: /var/lib/headscale/db.sqlite
dns:
  magic_dns: true
  base_domain: tail.test
  nameservers:
    global: [1.1.1.1]
log:
  level: warn
EOF

docker inspect headscale >/dev/null 2>&1 || docker run -d --name headscale --restart unless-stopped \
  -v $D/config:/etc/headscale -v $D/lib:/var/lib/headscale -p 127.0.0.1:8443:8443 headscale/headscale:0.26 serve >/dev/null
for _ in $(seq 30); do curl -sf https://127.0.0.1:8443/health >/dev/null && break; sleep 1; done
curl -sf https://127.0.0.1:8443/health >/dev/null || { docker logs headscale | tail -20; exit 1; }

docker exec headscale headscale users list -o json 2>/dev/null | python3 -c 'import json,sys; sys.exit(0 if any(u["name"] == "nas" for u in json.load(sys.stdin)) else 1)' ||
  docker exec headscale headscale users create nas >/dev/null
uid="$(docker exec headscale headscale users list -o json | python3 -c 'import json,sys; print(next(u["id"] for u in json.load(sys.stdin) if u["name"] == "nas"))')"
key="$(docker exec headscale headscale preauthkeys create --user "$uid" --expiration 1h | tail -1)"

$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null
command -v tailscale >/dev/null || echo y | $P tailscale setup --wait | tail -1
systemctl restart tailscaled   # it reads the system's trust at start
sleep 2
printf '%s\ny\n' "$key" | $P tailscale up --login-server https://127.0.0.1:8443 --auth-key | tail -2
$P tailscale | head -4

# the second device (state on disk so a restart keeps it; a new key each run)
L=/var/lib/packrat-test-ts-laptop
mkdir -p $L
if ! systemctl is-active -q packrat-test-ts-laptop; then
  systemctl reset-failed packrat-test-ts-laptop 2>/dev/null || true
  systemd-run --unit=packrat-test-ts-laptop tailscaled --tun=userspace-networking --statedir=$L --socket=$L/ts.sock --port=41642 >/dev/null
  sleep 3
fi
key="$(docker exec headscale headscale preauthkeys create --user "$uid" --expiration 1h | tail -1)"
tailscale --socket=$L/ts.sock up --login-server https://127.0.0.1:8443 --authkey "$key" --hostname laptop --accept-dns=false >/dev/null
sleep 3
tailscale ping -c 3 laptop | tail -1
$P tailscale | tail -2

# what the NAS shares: its network, approved, and an exit node, waiting
lan="$($P tailscale --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["lan"])')"
$P tailscale share --routes "$lan" --exit-node --yes >/dev/null
id="$(docker exec headscale headscale nodes list -o json | python3 -c 'import json,socket,sys; print(next(n["id"] for n in json.load(sys.stdin) if n["given_name"] == socket.gethostname().split(".")[0]))')"
docker exec headscale headscale nodes approve-routes --identifier "$id" --routes "$lan" >/dev/null
$P tailscale | grep Shares
