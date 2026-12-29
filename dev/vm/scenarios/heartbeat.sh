#!/usr/bin/env bash
# Dev VM scenario: the heartbeat (Phase 23, part 3) and its screenshots. A
# stand-in for your own Healthchecks server runs in the VM, writes down each
# call, and answers as Healthchecks does. Run it in the VM as root:
#   dev/vm/ssh.sh 'sudo bash -s -- on' < dev/vm/scenarios/heartbeat.sh
# on: start it and set the heartbeat to it; down: it fails from now on; up:
# it answers again; calls: when it was called, and with what; off: undo.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
ls /dev/disk/by-id/wwn-0x5000dec0de* >/dev/null 2>&1 || { echo "not the Packrat dev VM" >&2; exit 1; }
W=/var/tmp/heartbeat P=/usr/local/bin/pkr
ID=5bf66975-d4c7-4bf5-bcc8-b8d8a82ea278 # the example of Healthchecks' own docs
mkdir -p $W
case ${1:-on} in
on)
	grep -q healthchecks.home.arpa /etc/hosts || echo "127.0.0.1 healthchecks.home.arpa" >>/etc/hosts
	rm -f $W/down
	systemctl is-active -q packrat-test-beats || systemd-run -q --unit=packrat-test-beats python3 -I -c '
import datetime, http.server, os, sys
W, ID = sys.argv[1:]
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        code, body = (503, b"") if os.path.exists(W + "/down") else (200, b"OK" if self.path == "/ping/" + ID else b"OK (not found)")
        with open(W + "/calls", "a") as f:
            f.write("%s %s %s %d %s\n" % (datetime.datetime.now().strftime("%H:%M:%S"), self.command, self.path, code, dict(self.headers)))
        self.send_response(code); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", 8000), H).serve_forever()' $W $ID
	sleep 1
	echo "http://healthchecks.home.arpa:8000/ping/$ID" | $P notify heartbeat set
	;;
down) touch $W/down ;;
up) rm -f $W/down ;;
calls) cat $W/calls ;;
off)
	$P notify heartbeat off
	systemctl stop packrat-test-beats 2>/dev/null || true
	sed -i '/healthchecks.home.arpa/d' /etc/hosts
	rm -rf $W
	;;
*) echo "on, down, up, calls or off" >&2; exit 1 ;;
esac
