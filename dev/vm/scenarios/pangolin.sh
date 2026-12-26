#!/usr/bin/env bash
# Dev VM scenario: a test Pangolin server for the Pangolin panel's checks
# and screenshots (docs/network.md, "Screenshots"):
#   Pangolin, Gerbil and Traefik (fosrl's Compose layout) in /srv/pangolin,
#   on ports Packrat doesn't use: https 9443, http 9080, WireGuard UDP
#   51830. Names under example.test, in /etc/hosts, with a certificate from
#   a test authority this script makes and the VM trusts:
#     https://pangolin.example.test:9443   the dashboard (and Newt's endpoint)
#     https://api.example.test:9443/v1     the integration API
#   The owner account admin@example.com (its password in
#   /srv/pangolin/admin-pass, root only), an
#   organization "home", a Newt site "vault-01" and an organization API
#   key; their values are printed at the end (and kept in
#   /srv/pangolin/test.env, root only) for pkr pangolin connect and
#   pkr pangolin key.
# Runs as root inside the EL10 dev VM (Docker running). Undo with
# `make vm-reset`, or: pkr pangolin disconnect; docker compose -f
# /srv/pangolin/docker-compose.yml down; rm -rf /srv/pangolin.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
D=/srv/pangolin
PV=1.28.3 GV=1.6.1
IP=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')  # the default route's address (eth0, enp3s0)
DASH=pangolin.example.test API=api.example.test
NAMES="$DASH $API photos.example.test media.example.test files.example.test packrat.example.test"
mkdir -p $D/config/traefik $D/tls
chmod 700 $D
# the test account's password: this VM's own, made once; Pk- for
# Pangolin's rules (an uppercase letter and a special character)
[ -s $D/admin-pass ] || (umask 077; echo "Pk-$(openssl rand -hex 16)" > $D/admin-pass)

# a test certificate authority, trusted by the VM, and a certificate for
# *.example.test
if [ ! -f $D/tls/ca.pem ]; then
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 365 \
    -subj "/CN=Packrat test CA" -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" -addext "subjectKeyIdentifier=hash" \
    -keyout $D/tls/ca.key -out $D/tls/ca.pem 2>/dev/null
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=*.example.test" \
    -keyout $D/tls/cert.key -out $D/tls/cert.csr 2>/dev/null
  printf 'subjectAltName=DNS:*.example.test,DNS:example.test\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\nauthorityKeyIdentifier=keyid\nsubjectKeyIdentifier=hash\n' > $D/tls/ext
  openssl x509 -req -in $D/tls/cert.csr -CA $D/tls/ca.pem -CAkey $D/tls/ca.key -CAcreateserial \
    -days 365 -extfile $D/tls/ext -out $D/tls/cert.pem 2>/dev/null
fi
if ! cmp -s $D/tls/cert.pem $D/config/traefik/cert.pem; then
  cp $D/tls/cert.pem $D/tls/cert.key $D/config/traefik/
  docker restart traefik >/dev/null 2>&1 || true  # it reads the certificate when it starts
fi
if [ -d /etc/pki/ca-trust/source/anchors ]; then
  cp $D/tls/ca.pem /etc/pki/ca-trust/source/anchors/packrat-test-ca.pem && update-ca-trust
else
  cp $D/tls/ca.pem /usr/local/share/ca-certificates/packrat-test-ca.crt && update-ca-certificates >/dev/null
fi
# packratd reads the trusted authorities once: a new one needs a restart
if [ "$(systemctl show packratd -p ActiveEnterTimestampMonotonic --value)" -lt "$(($(stat -c %Y $D/tls/ca.pem) - $(date +%s) + $(cut -d. -f1 /proc/uptime)))000000" ]; then
  systemctl restart packratd && sleep 3
fi
grep -q "$DASH" /etc/hosts || echo "$IP $NAMES" >> /etc/hosts

if [ ! -f $D/config/config.yml ]; then
  cat > $D/config/config.yml <<EOF
gerbil:
    start_port: 51830
    base_endpoint: "$DASH"
app:
    dashboard_url: "https://$DASH:9443"
    log_level: "info"
    telemetry:
        anonymous_usage: false
domains:
    domain1:
        base_domain: "example.test"
        cert_resolver: "letsencrypt"
server:
    secret: "$(openssl rand -hex 24)"
    integration_port: 3003
    cors:
        origins: ["https://$DASH:9443"]
        methods: ["GET", "POST", "PUT", "DELETE", "PATCH"]
        allowed_headers: ["X-CSRF-Token", "Content-Type"]
        credentials: false
flags:
    require_email_verification: false
    disable_signup_without_invite: true
    disable_user_create_org: false
    allow_raw_resources: true
    enable_integration_api: true
EOF
fi
cat > $D/config/traefik/traefik_config.yml <<'EOF'
api:
  insecure: true
  dashboard: false
providers:
  http:
    endpoint: "http://pangolin:3001/api/v1/traefik-config"
    pollInterval: "5s"
  file:
    filename: "/etc/traefik/dynamic_config.yml"
experimental:
  plugins:
    badger:
      moduleName: "github.com/fosrl/badger"
      version: "v1.8.0"
log:
  level: "INFO"
certificatesResolvers:
  letsencrypt:
    acme:
      httpChallenge:
        entryPoint: web
      email: "admin@example.test"
      storage: "/letsencrypt/acme.json"
      caServer: "https://127.0.0.1:1/directory"
entryPoints:
  web:
    address: ":80"
  websecure:
    address: ":443"
    http:
      tls: {}
serversTransport:
  insecureSkipVerify: true
EOF
cat > $D/config/traefik/dynamic_config.yml <<EOF
tls:
  stores:
    default:
      defaultCertificate:
        certFile: /etc/traefik/cert.pem
        keyFile: /etc/traefik/cert.key
http:
  middlewares:
    badger:
      plugin:
        badger:
          disableForwardAuth: true
  routers:
    next-router:
      rule: "Host(\`$DASH\`) && !PathPrefix(\`/api/v1\`)"
      service: next-service
      entryPoints: [websecure]
      middlewares: [badger]
      tls: {}
    api-router:
      rule: "Host(\`$DASH\`) && PathPrefix(\`/api/v1\`)"
      service: api-service
      entryPoints: [websecure]
      middlewares: [badger]
      tls: {}
    ws-router:
      rule: "Host(\`$DASH\`)"
      service: api-service
      entryPoints: [websecure]
      middlewares: [badger]
      tls: {}
    integration-router:
      rule: "Host(\`$API\`)"
      service: integration-service
      entryPoints: [websecure]
      tls: {}
  services:
    next-service:
      loadBalancer:
        servers: [{url: "http://pangolin:3002"}]
    api-service:
      loadBalancer:
        servers: [{url: "http://pangolin:3000"}]
    integration-service:
      loadBalancer:
        servers: [{url: "http://pangolin:3003"}]
EOF
cat > $D/docker-compose.yml <<EOF
name: pangolin
services:
  pangolin:
    image: docker.io/fosrl/pangolin:$PV
    container_name: pangolin
    restart: unless-stopped
    volumes: [./config:/app/config]
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:3001/api/v1/"]
      interval: "5s"
      timeout: "10s"
      retries: 30
  gerbil:
    image: docker.io/fosrl/gerbil:$GV
    container_name: gerbil
    restart: unless-stopped
    depends_on: {pangolin: {condition: service_healthy}}
    command: [--reachableAt=http://gerbil:3004, --generateAndSaveKeyTo=/var/config/key, --remoteConfig=http://pangolin:3001/api/v1/]
    volumes: [./config/:/var/config]
    cap_add: [NET_ADMIN, SYS_MODULE]
    ports: ["$IP:51830:51830/udp", "$IP:9443:443", "$IP:9080:80"]
  traefik:
    image: docker.io/traefik:v3.7.20
    container_name: traefik
    restart: unless-stopped
    network_mode: service:gerbil
    depends_on: {pangolin: {condition: service_healthy}}
    command: [--configFile=/etc/traefik/traefik_config.yml]
    volumes: [./config/traefik:/etc/traefik:ro, ./config/letsencrypt:/letsencrypt]
networks:
  default:
    name: pangolin_frontend
EOF
docker compose -f $D/docker-compose.yml up -d --quiet-pull 2>&1 | tail -3
for _ in $(seq 90); do curl -sf https://$DASH:9443/api/v1/ >/dev/null && break; sleep 2; done
curl -sf https://$DASH:9443/api/v1/ >/dev/null || { docker logs pangolin 2>&1 | tail -30; exit 1; }
echo "Pangolin is up at https://$DASH:9443"

# its owner, the organization home, the site vault-01 and an API key
# (pangolin-setup.py, beside this script), then Packrat connected as that
# site with the key saved, and a test web app on port 8099 to publish
T=$(docker logs pangolin 2>&1 | sed -n 's/^Token: //p' | tail -1)
python3 -I "$(dirname "$0")/pangolin-setup.py" "$T"
. $D/test.env
docker inspect pgtest-web >/dev/null 2>&1 || docker run -d --name pgtest-web --restart unless-stopped -p 127.0.0.1:8099:80 docker.io/library/nginx:alpine >/dev/null
P=/usr/local/bin/pkr
if ! $P pangolin | grep -q "tunnel is up"; then
  printf '%s\n' "$NEWT_SECRET" | $P pangolin connect --endpoint https://$DASH:9443 --newt-id "$NEWT_ID" --yes --wait >/dev/null
fi
printf '%s\n' "$API_KEY" | $P pangolin key --api-url https://$API:9443/v1 --org home --yes >/dev/null
$P pangolin
