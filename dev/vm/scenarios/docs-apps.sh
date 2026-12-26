#!/usr/bin/env bash
# Runs inside the dev VM as root, after docs-backups.sh: three stacks for the
# guide's "Back up stacks" (Phase 18 part 3) and its screenshot backups-apps.
# notes has its database in a folder on ZFS, tickets in a Docker volume on the
# system disk, and player and whoever else uses /mnt/media share that folder.
set -euo pipefail
export PATH="/usr/local/bin:$PATH"

make_stack() { mkdir -p "$1"; [ -e "$1/compose.yaml" ] || cat > "$1/compose.yaml"; }
make_stack /NASPool/apps/notes <<'Y'
services:
  db:
    image: postgres:17-alpine
    environment: { POSTGRES_PASSWORD: test }
    volumes: [ "./db:/var/lib/postgresql/data" ]
Y
make_stack /NASPool/apps/tickets <<'Y'
services:
  db:
    image: postgres:17-alpine
    environment: { POSTGRES_PASSWORD: test }
    volumes: [ "pgdata:/var/lib/postgresql/data" ]
volumes: { pgdata: {} }
Y
for app in player tagger; do make_stack "/NASPool/apps/$app" <<'Y'
services:
  app:
    image: alpine:3
    stop_grace_period: 1s
    command: sleep infinity
    volumes: [ "./config:/config", "/mnt/media:/media" ]
Y
done
for app in notes tickets player tagger; do
  docker compose -f "/NASPool/apps/$app/compose.yaml" up -d
  pkr stack adopt "$app" --yes || true
done
