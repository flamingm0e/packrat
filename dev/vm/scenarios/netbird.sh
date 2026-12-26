#!/usr/bin/env bash
# Dev VM scenario: NetBird connected to a test management server, for the
# NetBird panel's screenshots (docs/network.md, "Screenshots") and checks:
#   netbirdio/netbird-server (management, signal, relay and its own sign-in
#   in one container) on http://<the VM's address>:8090, its owner account
#   (admin@example.com, its password in /srv/netbird/admin-pass, root
#   only), a reusable setup key; then
#   pkr netbird setup and pkr netbird up --management-url … --setup-key;
#   then a second peer, "laptop": a netbird client in a container on
#   Docker's bridge, pinged so its connection shows as direct.
#   netbird.sh link   instead: sign the NAS out again, so pkr netbird up
#                     (or the panel) shows a sign-in link; sign in there as
#                     admin@example.com.
# Runs as root inside the EL10 dev VM (Docker running). Undo with
# `make vm-reset`, or: pkr netbird remove; docker rm -f netbird-server nb-laptop.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr
D=/srv/netbird
V=0.85.1
IP=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')  # the default route's address (eth0, enp3s0)
URL=http://$IP:8090
EMAIL=admin@example.com
mkdir -p $D/data; chmod 700 $D
# the test account's password: this VM's own, made once
[ -s $D/admin-pass ] || (umask 077; openssl rand -hex 16 > $D/admin-pass)
PASS=$(cat $D/admin-pass)

if [ ! -f $D/config.yaml ]; then
  cat > $D/config.yaml <<EOF
server:
  listenAddress: ":80"
  exposedAddress: "$URL"
  stunPorts: [3478]
  metricsPort: 9090
  healthcheckAddress: ":9000"
  logLevel: "warn"
  logFile: "console"
  authSecret: "$(openssl rand -hex 16)"
  dataDir: "/var/lib/netbird"
  auth:
    issuer: "$URL/oauth2"
    signKeyRefreshEnabled: true
    sessionCookieEncryptionKey: "$(openssl rand -base64 32)"
    dashboardRedirectURIs: ["$URL/nb-auth"]
    cliRedirectURIs: ["http://localhost:53000/"]
  store:
    engine: "sqlite"
    encryptionKey: "$(openssl rand -base64 32)"
EOF
fi
docker inspect netbird-server >/dev/null 2>&1 || docker run -d --name netbird-server --restart unless-stopped \
  -p "$IP:8090:80" -p "$IP:3478:3478/udp" -v $D/config.yaml:/etc/netbird/config.yaml -v $D/data:/var/lib/netbird \
  netbirdio/netbird-server:$V --config /etc/netbird/config.yaml >/dev/null
for _ in $(seq 60); do curl -sf $URL/api/instance >/dev/null && break; sleep 1; done
curl -sf $URL/api/instance >/dev/null || { docker logs netbird-server | tail -20; exit 1; }
if curl -sf $URL/api/instance | grep -q '"setup_required":true'; then
  curl -sf -X POST $URL/api/setup -H 'Content-Type: application/json' -d "{\"email\":\"$EMAIL\",\"password\":\"$PASS\",\"name\":\"Admin\"}" >/dev/null
fi

# an access token: sign in to its embedded identity provider as the
# dashboard does (authorization code with PKCE)
token() {
  python3 - "$URL" "$EMAIL" "$PASS" <<'PY'
import base64, hashlib, html, http.cookiejar, json, os, re, sys, urllib.error, urllib.parse, urllib.request
base, email, pw = sys.argv[1:4]
class NoRedir(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k): return None
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()), NoRedir)
def go(url, data=None):
    try:
        r = op.open(urllib.request.Request(url, data=urllib.parse.urlencode(data).encode() if data else None))
        return r.status, r.headers, r.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, e.headers, e.read().decode()
ver = base64.urlsafe_b64encode(os.urandom(32)).rstrip(b'=').decode()
ch = base64.urlsafe_b64encode(hashlib.sha256(ver.encode()).digest()).rstrip(b'=').decode()
redir = base + '/nb-auth'
url = base + '/oauth2/auth?' + urllib.parse.urlencode({'client_id': 'netbird-dashboard', 'redirect_uri': redir, 'response_type': 'code',
    'scope': 'openid profile email groups', 'code_challenge': ch, 'code_challenge_method': 'S256', 'state': 'x'})
for _ in range(10):
    if url.startswith(redir):
        break
    st, h, body = go(url)
    if st in (301, 302, 303):
        url = urllib.parse.urljoin(url, h['Location'])
        continue
    form = re.search(r'<form[^>]*action="([^"]*)"', body)
    if st == 200 and form and 'password' in body:
        act = urllib.parse.urljoin(url, html.unescape(form.group(1)))
        st, h, body = go(act, {'login': email, 'password': pw})
        if st in (301, 302, 303):
            url = urllib.parse.urljoin(act, h['Location'])
            continue
    if st == 200 and 'approval' in body:
        req = re.search(r'name="req" value="([^"]*)"', body)
        st, h, body = go(url, {'req': req.group(1) if req else '', 'approval': 'approve'})
        url = urllib.parse.urljoin(url, h['Location'])
        continue
    sys.exit('sign-in stuck at %s (%d)' % (url, st))
code = urllib.parse.parse_qs(urllib.parse.urlparse(url).query)['code'][0]
st, h, body = go(base + '/oauth2/token', {'grant_type': 'authorization_code', 'code': code, 'redirect_uri': redir, 'client_id': 'netbird-dashboard', 'code_verifier': ver})
print(json.loads(body)['access_token'])
PY
}
T=$(token)
api() { curl -sf -H "Authorization: Bearer $T" -H 'Content-Type: application/json' "$@"; }
key=$(api -X POST $URL/api/setup-keys -d '{"name":"packrat-test","type":"reusable","expires_in":86400,"auto_groups":[],"usage_limit":0}' |
  python3 -c 'import json,sys; print(json.load(sys.stdin)["key"])')

$P mode | grep -qi managing || echo MANAGE | $P mode manage >/dev/null
command -v netbird >/dev/null || echo y | $P netbird setup --wait | tail -1

if [ "${1:-}" = link ]; then
  netbird down >/dev/null 2>&1 || true
  netbird deregister >/dev/null 2>&1 || true
  echo "Signed out. Now: pkr netbird up --management-url $URL (sign in as $EMAIL; the password is in $D/admin-pass)"
  exit 0
fi

if ! $P netbird --json | grep -q '"state": "Connected"'; then
  printf '%s\ny\n' "$key" | $P netbird up --management-url "$URL" --setup-key | tail -2
fi

# the second peer, on Docker's bridge so its traffic crosses a network
docker rm -f nb-laptop >/dev/null 2>&1 || true
docker run -d --name nb-laptop --hostname laptop --cap-add NET_ADMIN --cap-add SYS_ADMIN --cap-add SYS_RESOURCE \
  -e NB_SETUP_KEY="$key" -e NB_MANAGEMENT_URL="$URL" -e NB_HOSTNAME=laptop netbirdio/netbird:$V >/dev/null
for _ in $(seq 30); do
  ip=$(netbird status --json | python3 -c 'import json,sys; d=json.load(sys.stdin); print(next((p["netbirdIp"] for p in d["peers"]["details"] or [] if p["fqdn"].startswith("laptop")), ""))')
  [ -n "$ip" ] && break
  sleep 2
done
[ -n "$ip" ] || { echo "laptop never joined" >&2; exit 1; }
ping -c 3 -q "$ip" | tail -1
$P netbird peers
