# Architecture

```
┌──────────────┐   ┌──────────────┐
│   Web UI     │   │  pkr (CLI)   │      both are clients of one API
└──────┬───────┘   └──────┬───────┘
       │  HTTPS + JSON    │  local Unix socket
       └────────┬─────────┘
        ┌───────▼────────┐
        │   packratd     │  API, sign-in, plans, job runner, scheduler,
        │                │  health checks and alerts
        └───────┬────────┘
   ┌────────────▼───────────────────────────────┐
   │ internal/sys: the only way to run a        │
   │ command or write a file (allowlisted)      │
   └────────────┬───────────────────────────────┘
   zfs · mdadm · snapraid/mergerfs · btrfs · smartctl · samba · nfs
   sshd · docker · rclone · restic · firewalld · NetworkManager · dnf/apt
```

## Principles

- **Never lose data by surprise.** Anything that could destroy data is explicit, named and confirmed.
- **The UI and `pkr` are equals.** Both use the same API, described by `api/openapi.yaml`. Neither has a back door.
- **Use the standard tools.** Packrat drives `zfs`, `mdadm`, `snapraid`, Samba, Docker and the rest. It doesn't replace them, and the box still makes sense to someone who knows Linux.
- **Homelab-sized.** One box and a handful of users, not a cluster.

## Data safety

- **Plan, then apply.** Every change starts as a plan: the exact commands, the file changes and the matching `pkr` command. The UI shows it for review, and `pkr` with `--dry-run`. Applying works the plan out again and refuses if it isn't the one that was reviewed. Destructive changes need a name typed.
- **Read-only and managing.** A fresh install starts read-only. That's enforced twice: the API refuses changes, and `internal/sys` allows only commands that read.
- **The allowlist.** `internal/sys` accepts exact command shapes only. Disks are named by `/dev/disk/by-id`, never `/dev/sdX`.
- **Sleeping disks stay asleep.** Detection never reads a disk without a reason.
- **Rollback.** Network changes undo themselves after 60 seconds unless they're kept. A new kernel becomes the boot default only once its ZFS module loads.

## packratd

Go, one static binary, the standard library first. It serves HTTPS on port 8484 (with a certificate it makes itself) and a Unix socket for `pkr`.

- **Config files:** TOML in `/etc/packrat`, the source of truth. The files Packrat manages elsewhere (`smb.conf`, `/etc/exports`, `snapraid.conf`…) are generated from it, and a hand-written original is kept the first time. Secrets are readable by root only.
- **History:** SQLite in `/var/lib/packrat`: jobs and their logs, alerts, samples, sessions. Never settings.
- **Jobs:** long work runs as jobs with progress, a log and cancel. Long steps are transient systemd units, so they survive a restart of packratd. One job per disk at a time.
- **Sign-in:** web admins, with optional TOTP, and share users, who see only their files.
- **Platform layer:** what differs between distributions (packages, firewall, SELinux, paths) is behind `internal/platform`.
- **Releases:** a manifest signed with ed25519, listing each file's size and sha256. The feed it's found through isn't trusted.

## Web UI

SvelteKit with the static adapter, built into `web/build` and embedded in packratd. It polls the API. Colors, fonts, radii and chart series come from design tokens in `web/src/app.css`, so a theme is a set of tokens; a test checks every theme's contrast.

## Dependencies

Few, on purpose. Go: a TOML parser, SQLite in pure Go, and `x/crypto`'s ACME client; a YAML parser in tests. nfpm, which builds the packages, runs at build time only.

## Testing

- `make ci` runs formatting checks, `go vet`, a syntax check of the development scripts, the unit tests, and the application and site builds.
- Unit tests run against a fake host with recorded or made-up command output (`internal/**/testdata/`). A test checks that every served route is in the OpenAPI spec.
- Everything that touches real disks runs in a virtual machine with virtual disks ([dev/vm/](dev/vm/README.md)).
