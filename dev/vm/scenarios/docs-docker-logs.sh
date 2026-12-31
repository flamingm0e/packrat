#!/usr/bin/env bash
# The "logdemo" stack for the screenshots of the Docker log viewer
# (docs/docker.md): lines with a level, colors and JSON, a service with two
# containers, and one that stopped with an error. Uses the busybox image of
# this computer, so the VM needs no Docker Hub.
#   dev/vm/scenarios/docs-docker-logs.sh          make it
#   dev/vm/scenarios/docs-docker-logs.sh remove   take it away
set -euo pipefail
ssh="$(dirname "$0")/../ssh.sh"
if [ "${1:-}" = remove ]; then
	"$ssh" 'if [ -f /opt/logdemo/compose.yaml ]; then cd /opt/logdemo && sudo docker compose down -t 1; sudo rm /opt/logdemo/compose.yaml; sudo rmdir /opt/logdemo; fi' </dev/null
	exit
fi
docker save busybox:latest | "$ssh" 'sudo docker load'
"$ssh" 'sudo mkdir -p /opt/logdemo && sudo tee /opt/logdemo/compose.yaml >/dev/null' <<'Y'
services:
  web:
    image: busybox
    pull_policy: never
    deploy: { replicas: 2 }
    command:
      - sh
      - -c
      - |
        i=0
        while :; do
          i=$$((i+1)); printf '\033[32mINFO\033[0m GET /photos/%s 200\n' $$i
          [ $$((i%6)) = 0 ] && printf '\033[33mWARN\033[0m GET /photos/%s/thumbnail?size=large&format=webp&fit=cover&quality=80 took 4210 ms, referer=https://photos.example.com/albums/holiday agent=Mozilla/5.0 (X11; Linux x86_64)\n' $$i
          sleep 3
        done
  api:
    image: busybox
    pull_policy: never
    command:
      - sh
      - -c
      - |
        i=0
        while :; do
          i=$$((i+1)); echo "{\"level\":\"info\",\"msg\":\"request completed\",\"method\":\"GET\",\"path\":\"/api/albums/$$i\",\"status\":200,\"ms\":14,\"user\":\"alex\"}"
          [ $$((i%4)) = 0 ] && echo "{\"level\":\"warn\",\"msg\":\"request slow\",\"method\":\"POST\",\"path\":\"/api/search\",\"status\":200,\"ms\":4210,\"user\":\"robin\"}"
          [ $$((i%7)) = 0 ] && echo "{\"level\":\"error\",\"msg\":\"search failed\",\"path\":\"/api/search\",\"status\":500,\"err\":\"timeout after 30 s\"}" >&2
          sleep 5
        done
  db:
    image: busybox
    pull_policy: never
    command: ["sh", "-c", "while :; do echo checkpoint complete; sleep 7; done"]
  import:
    image: busybox
    pull_policy: never
    command: ["sh", "-c", "echo Starting import; echo 'ERROR cannot open /import/list.csv: permission denied' >&2; exit 1"]
Y
"$ssh" 'cd /opt/logdemo && sudo docker compose up -d' </dev/null
