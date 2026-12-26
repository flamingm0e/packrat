#!/usr/bin/env bash
# Dev VM scenario: the Notifications page's screenshots (docs/notifications.md,
# "Screenshots"):
#   a local HTTP sink (packrat-test-sink, port 8099) that answers 200 to
#   anything, standing in for an ntfy server, so nothing reaches ntfy.sh;
#   ntfy on http://127.0.0.1:8099/vault-alerts; email to a relay where
#   nothing listens (127.0.0.1:1025), so its deliveries fail; every event
#   routed to both; quiet hours 23:00-07:00; one test message on each.
# With the connection offsite from wg-site.sh, stopping wg-quick@wg1 (it
# stays enabled) opens "A WireGuard connection to another site is down"
# within a minute: pass --open-alert. Runs as root inside the VM; undo with
# `make vm-reset`, or pkr notify remove ntfy/email and systemctl stop
# packrat-test-sink.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
P=/usr/local/bin/pkr

systemctl is-active -q packrat-test-sink || systemd-run --unit=packrat-test-sink python3 -c '
import http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0) or 0))
        self.send_response(200); self.send_header("Content-Type", "application/json"); self.end_headers(); self.wfile.write(b"{}")
    do_PUT = do_POST
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", 8099), H).serve_forever()' >/dev/null
sleep 1

$P notify set ntfy --url http://127.0.0.1:8099/vault-alerts >/dev/null
$P notify set email --smtp 127.0.0.1:1025 --security none --from 'Packrat <nas@vault.lan>' --to admin@example.net >/dev/null
for e in $($P notify | awk '/^  [a-z_]+ +(critical|warning|info)/ {print $1}'); do
  $P notify route "$e" email,ntfy >/dev/null
done
$P notify quiet 23:00-07:00 >/dev/null
$P notify test ntfy >/dev/null || true
$P notify test email >/dev/null 2>&1 || true

if [ "${1:-}" = --open-alert ]; then
  systemctl stop wg-quick@wg1
  echo "wg1 stopped: the alert opens within a minute"
fi
$P notify | head -6
