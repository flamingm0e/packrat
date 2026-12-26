#!/usr/bin/env bash
# Dev VM scenario: two restic REST servers on the VM itself, for restic
# plans' REST server repositories (owner, 2026-12-10):
#   https://localhost:8000/   HTTPS with a self-signed certificate
#                             (/srv/rest-tls/public_key), login nas
#                             (password in /srv/rest-tls/nas-pass, root
#                             only), append-only; data in /srv/rest-tls
#   http://localhost:8001/    plain HTTP, no login, deletes allowed; data in
#                             /srv/rest-plain
# Both listen on 127.0.0.1 only: the second takes writes and deletes from
# anyone who reaches it.
# The rest-server binary is built on the host and copied in beside this
# script (dev/vm/README.md, "Scenarios"); it isn't packaged for EL10.
# Runs as root inside the VM. Undo with `make vm-reset`.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# Fake-WWN disks only: never run this anywhere else.
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
here=$(dirname "$0")
[ -x "$here/rest-server" ] || { echo "copy a linux-amd64 rest-server binary to $here/rest-server first" >&2; exit 1; }
install -m 0755 "$here/rest-server" /usr/local/bin/rest-server

mkdir -p /srv/rest-tls /srv/rest-plain
if [ ! -s /srv/rest-tls/public_key ]; then
	openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 3650 \
		-subj /CN=localhost -addext subjectAltName=DNS:localhost,IP:127.0.0.1 \
		-keyout /srv/rest-tls/private_key -out /srv/rest-tls/public_key 2>/dev/null
	chmod 600 /srv/rest-tls/private_key
fi
# rest-server takes {SHA} hashes: base64 of the password's SHA-1
[ -s /srv/rest-tls/nas-pass ] || (umask 077; openssl rand -hex 16 > /srv/rest-tls/nas-pass)
echo "nas:{SHA}$(tr -d '\n' < /srv/rest-tls/nas-pass | openssl dgst -sha1 -binary | base64)" > /srv/rest-tls/.htpasswd

for unit in rest-tls rest-plain; do
	systemctl stop "$unit" 2>/dev/null || true
	systemctl reset-failed "$unit" 2>/dev/null || true
done
systemd-run --unit=rest-tls /usr/local/bin/rest-server --path /srv/rest-tls --listen 127.0.0.1:8000 --append-only \
	--tls --tls-cert /srv/rest-tls/public_key --tls-key /srv/rest-tls/private_key >/dev/null
systemd-run --unit=rest-plain /usr/local/bin/rest-server --path /srv/rest-plain --listen 127.0.0.1:8001 --no-auth >/dev/null
sleep 1
systemctl is-active rest-tls rest-plain
echo "certificate: /srv/rest-tls/public_key"
