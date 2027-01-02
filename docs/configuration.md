# Configuration files

Packrat keeps its settings as plain files in `/etc/packrat`. `packratd` writes them atomically (a new file, then a rename), so a crash never leaves a half-written file. Use the web UI or `pkr` to change them; you can read them any time.

| File | Contents |
|---|---|
| `packrat.toml` | Mode, web listener, appearance |
| `updates.toml` | Automatic updates, restart policy, maintenance window, release channel (see below) |
| `users.toml` | The web admin login (password hash, two-factor secret) and the NAS users and groups Packrat manages (mode 0600) |
| `pools.toml` | Pools Packrat manages, and the old schedules it turned off |
| `shares.toml` | Shares Packrat manages, and what it keeps from the hand-written `smb.conf` and `/etc/exports` (see below) |
| `stacks.toml` | Docker Compose stacks Packrat manages, adopted where they are (see below) |
| `backups.toml` | Backup plans: snapshot plans, replication, restic and Borg plans (see below) |
| `syncs.toml` | Sync jobs: rsync and rclone (see below) |
| `maintenance.toml` | Scrub, check, sync and SMART test schedules for each pool and disk (see below) |
| `notifications.toml` | Where alerts go, the rules and quiet hours (mode 0600; see below) |
| `firewall.toml` | The firewall rules Packrat added, and who may reach the file services (see below) |
| `setup.toml` | How far first-run setup got (see below) |
| `apps.toml` | The apps on Overview: picked Docker containers and shortcuts (see below) |
| `enclosure.toml` | Where each disk sits: groups of bays, each bay with a disk's `/dev/disk/by-id/…` path or none, and the known case the layout is, if it is one, or the 10-inch rack it was built as; the format is in [`pkr enclosure`](cli.md#pkr-enclosure) |
| `spindown.toml` | When idle disks are spun down: minutes for each pool, and for disks in no pool by their `/dev/disk/by-id/…` path. Nothing in it means never; see [Spin down idle disks](spin-down.md) |
| `desktops/` | Each person's desktop: `default.toml` (the default desktop), `admins/<name>.toml` and `users/<name>.toml`; the file format is in [The desktop](desktop.md#saved-on-the-nas) |
| `systems.toml` | Linked systems: the links this NAS holds and the systems that may open it, with their tokens (mode 0600; see below) |
| `copies.toml` | Linked systems that store their ZFS copies here (mode 0600; see [Linked systems](systems.md#let-a-linked-system-store-its-copies-here)): pool, dataset, limit, what's always kept, the account and public key, the plans each one sends, whether it may read its copies back (`read_back`), and its link when last seen (`[sender.link]`: date, address, certificate), to compare when a system of the same name links again |
| `computers.toml` | Other computers that back up here with restic (mode 0600; see [Other computers](backups.md#other-computers)): the server's pool, dataset, port, host and certificate, and each computer's name, space, days until it's overdue and a hash of its password |
| `computers.htpasswd` | The restic server's logins, written from `computers.toml` |
| `proxy.toml` | The reverse proxy: names for apps and how each gets its certificate (see below) |
| `ddns.toml` | Dynamic DNS: the provider and the name kept pointing at the public address (see below) |
| `beszel.toml` | The Beszel agent: the hub it reports to, and whether it shows containers (see below) |
| `pangolin.toml` | Pangolin: the site's endpoint and Newt ID (and the service, for a Newt set up outside Packrat), and the API's address, organization and site (see below) |
| `wireguard.toml` | The WireGuard server: port, VPN network, devices (see below) |
| `wireguard-connections.toml` | Connections to other sites (the NAS as a WireGuard client): name, interface, the other side, networks, state. Public data only: each private key is in `/etc/wireguard/wgN.conf`, root only |
| `known_hosts` | SSH host keys trusted for sync jobs |
| `known_hosts.d/` | A linked system's SSH host keys, from the link, one file for each system this NAS sends copies to |
| `secrets/` | Everything secret, never in the files above (folder 0700, files 0600): rsync daemon passwords (`rsync-<job>`), restic repository passwords and keys (`restic-<repository>.password`, `.env`, `.cacert`), Borg repository passphrases and settings (`borg-<repository>.password`, `.env`), the rclone remotes (`rclone.conf`), the Dynamic DNS token (`ddns.token`), the reverse proxy's DNS token and Let's Encrypt account key (`proxy-dns.token`, `acme-account.key`), the sign-in in front of apps (`proxy-signin.secret`: the client's secret; `proxy-signin.cookie`: encrypts the session cookies; `proxy-signin.key`: Pocket ID's API key; `proxy-signin.cfg`: oauth2-proxy's settings and `proxy-signin.html`: its page for a sign-in that fails, both written by Packrat), the Pangolin site's endpoint, ID and secret for Newt (`pangolin.env`) and Pangolin's API key (`pangolin-api.key`), the Beszel hub's key and the system's token for the agent (`beszel.env`), the release feed token (`release-feed.token`) |
| `staging/smb.conf` | The next `smb.conf`, checked with `testparm` before it replaces the real one |
| `tls/cert.pem`, `tls/key.pem` | The HTTPS certificate Packrat made on first start |
| `keys/` | Encryption keys for datasets created with **Key file** encryption, one per dataset (folder 0700, files 0400; see [Datasets](datasets.md#create-a-dataset)); keep a copy elsewhere. Also `sync_ed25519`, the SSH key sync jobs and replication use, and `copies_<system>`, one for each linked system this NAS sends copies to |
| `backup/` | Copies of files Packrat edited outside `/etc/packrat` (crontabs, and the hand-written `smb.conf` and `/etc/exports` it took over), taken before the edit; the last 10 versions of each compose file and `.env` edited on the Docker page (`stack-<name>-<file>.<time>`; a `.env`'s are root only); and a copy of all of `/etc` before every system update (`update-<date>-<time>.tar.gz`, root only) |

## packrat.toml

```toml
mode = "read-only"          # or "managing"; see read-only-mode.md

[web]
listen = ":8484"            # default; all interfaces
# tls_cert = "/etc/packrat/tls/cert.pem"
# tls_key  = "/etc/packrat/tls/key.pem"

[appearance]
theme = "aurora"            # default theme: aurora, ocean, ember, forest, midnight, light, dark, dusk, sand, contrast
fonts = "inter"             # fonts for everyone: inter, plex, atkinson, source
```

Restart `packratd` after editing it by hand. `packratd --read-only` overrides `mode`. The appearance is easier to change on System › Appearance, or with `pkr system set --theme … --fonts …`; neither needs a restart.

An older `login_background` key is still read, as the name `theme` had before.

## users.toml

Readable by root only (0600). It holds two different kinds of account:

- `[[user]]`: the **web admin login**, with its password hash and two-factor secret. Change it with `pkr admin …`.
- `[[account]]` and `[[group]]`: the **NAS users and groups** Packrat manages ([Users and groups](users.md)). Packrat creates and changes the Linux accounts and Samba passwords from these records. No password is stored here: the Linux password stays locked and the Samba password lives in Samba's own database.

```toml
[[account]]
  name = "sam"
  uid = 1002
  gid = 1002
  full_name = "Sam Smith"
  smb = true          # has a Samba password
  groups = ["family"] # Packrat groups only; others (wheel) are left alone

[[account]]
  name = "robin"
  uid = 1001
  gid = 1001
  groups = ["family"]
  sftp = true         # SFTP sign-in with the SFTP keys below
  rsync = true        # rsync over SSH with the rsync keys below
  shell = "/usr/sbin/nologin"   # the shell before Packrat gave it bash for rsync
  [[account.key]]
    name = "laptop"
    key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIENpGcoFIVHsx7s5Li7jMpH1zDo/k8LSvRfrBTj/0i44"
    use = "sftp"
    added = "2026-12-04"
  [[account.key]]
    name = "backup-02"
    key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHKfAiFT9xoozDPIDg3xKw3sYD4eo7mFNybwhdCcFUyF"
    use = "rsync"
    share = "family"
    read_only = true
    added = "2026-12-04"

[[account]]
  name = "jellyfin"
  uid = 2000
  gid = 2000
  service = true      # no home folder

[[account]]
  name = "alex"
  uid = 1005
  gid = 1005
  smb = true
  adopted = true      # existed before Packrat; recorded, not recreated

[[group]]
  name = "family"
  gid = 3000
```

The admin login is `[[user]]` with `name`, `role`, `password_hash` (PBKDF2-SHA256) and `totp_secret` (only with two-factor login on). An account's WebDAV passwords ([WebDAV passwords](users.md#webdav-passwords)) are `[[account.webdav]]` entries with `name` (the device), `hash` and `added`; the passwords themselves are never kept.

## shares.toml

Packrat writes `/etc/samba/smb.conf` and `/etc/exports` from this file ([Shares](shares.md)). Don't edit those two files by hand once Packrat manages them: it rewrites them.

```toml
smb_managed = true    # Packrat writes smb.conf
nfs_managed = true    # Packrat writes /etc/exports
smb_backup = "/etc/packrat/backup/etc_samba_smb.conf.20261204-204507"   # the hand-written file it replaced
smb_global = ["workgroup = SAMBA", "security = user"]                   # the [global] it keeps (empty: Packrat's own)

[[share]]
  name = "family"
  path = "/NASPool/family"
  dataset = "NASPool/family"     # created for the share
  permissions = true             # Packrat set the folder's mode and ACLs
  [share.access]
    "@family" = "rw"             # everyone, @group or a user → r or rw
    kids = "r"
  [share.smb]
    on = true
    encryption = "desired"       # off, desired, required (default: no line, as adopted)
    macos = true
    extra = []                   # options Packrat doesn't know, word for word
  rsync = true                   # rsync keys for this share work
  [share.nfs]
    on = true
    [[share.nfs.clients]]
      host = "192.168.122.0/24"
      options = "rw,sync,no_subtree_check,root_squash"

[[kept_smb]]                     # kept from before: written as it was
  name = "homes"
  lines = ["\tcomment = Home Directories", "\tvalid users = %S, %D%w%S"]
```

An adopted share has `adopted = true`, and its section (`smb.raw`) or export line (`nfs.raw`) is written exactly as it was until you change it in Packrat.

A share may also have `comment`, `webdav = true` ([WebDAV](shares.md#webdav)), and under `[share.smb]` `time_machine` and `tm_limit` ([Time Machine](shares.md#time-machine)); under `[share.nfs]`, `fsid` is the export's fixed ID. An adopted share also records where it came from (`smb.from_registry` for a share from Samba's registry, `nfs.from` for its export's file). At the top of the file, `nfs_backup` and `registry_backup` name Packrat's copies of the hand-written files, and `kept_nfs` holds the export lines it keeps as they were.

## pools.toml

Written when you adopt, import or create a pool, and when you stop managing or [destroy](destroy-pool.md) it:

```toml
[[pool]]
  id = "zfs-NASPool"
  name = "NASPool"
  engine = "zfs"
  how = "adopted"                 # or "imported", "created"
  since = 2026-12-04T06:50:10Z
  by = "admin"
  alerts = true
  maintenance = "packrat"         # packrat, waiting (until old schedules are off) or off
  # mount = "/mnt/media"         # mdadm and SnapRAID imports: where it is mounted
  # parity_read_only = true       # SnapRAID import: parity mounted read-only until the first sync

  # SnapRAID: each disk's folder and the filesystem expected there.
  # Maintenance skips the array when another filesystem is mounted there.
  # [[pool.disk]]
  #   label = "data disk d1"
  #   dir = "/mnt/data/disk1"
  #   uuid = "627598bb-c5d4-4351-992a-2bcb201c847c"
  #   rebuilding = true           # its rebuild from parity hasn't ended well: no syncs until it has

  [[pool.disabled_schedule]]
    kind = "cron"
    file = "/var/spool/cron/root"
    text = "0 2 1 * * /usr/sbin/zpool scrub NASPool"
    backup = "/etc/packrat/backup/var_spool_cron_root.20261204-065010"
    engine = "zfs"
    pool = "NASPool"                # "" or missing: the schedule covered every pool of the engine
```

An mdadm array also has `uuid`, its array UUID.

## maintenance.toml

When Packrat runs maintenance. Written when you change a schedule (Maintenance page or `pkr maintenance set`); a pool without an entry uses its engine's defaults. See [Maintenance](maintenance.md).

```toml
[smart.short]
  enabled = true
  freq = "weekly"          # daily, weekly, monthly (the first <day> of the month)
  day = "mon"
  time = "02:00"           # 24-hour, NAS time zone

[smart.long]
  enabled = true
  freq = "monthly"
  day = "sat"
  time = "03:00"

[[pool]]
  id = "snapraid-mediaPool"
  guard_removed = 50       # skip a sync when more files were removed

  [[pool.task]]
    task = "sync"
    enabled = true
    freq = "daily"
    time = "03:00"

  [[pool.task]]
    task = "scrub"
    enabled = true
    freq = "after-sync"    # SnapRAID: runs after each sync
    percent = 8
    older_days = 10
```

## notifications.toml

Where alerts go. Mode 0600: it holds the SMTP password and the tokens. Written by the Notifications page and `pkr notify`; see [Notifications](notifications.md).

```toml
paused_until = 2026-12-04T17:03:00Z   # only while paused

[quiet]
  enabled = true
  start = "23:00"
  end = "07:00"

[[channel]]
  kind = "ntfy"
  enabled = true
  url = "https://ntfy.sh/vault-7f3k2-alerts"

[[channel]]
  kind = "email"
  enabled = true
  smtp_host = "smtp.example.net"
  smtp_port = 587
  security = "starttls"       # starttls, tls or none
  username = "nas@example.net"
  password = "…"
  from = "NAS <nas@example.net>"
  to = ["me@example.net"]

[[rule]]                      # events without a rule go to every channel at their default level
  event = "disk_hot"
  level = "info"
  channels = ["ntfy"]
```

An ntfy or Gotify channel may have a `token` (an ntfy access token, a Gotify app token); a Telegram channel has `bot_token` and `chat_id`, and `api_url` for a server other than `https://api.telegram.org`.

## syncs.toml

Sync jobs ([Sync jobs](sync.md)): `[[rsync]]` and `[[rclone]]`. The SSH key rsync jobs use is `keys/sync_ed25519`, the trusted host keys are in `known_hosts`, and a daemon password is in `secrets/rsync-<job>`.

```toml
[[rsync]]
  name = "laptop"
  direction = "pull"
  local = "/NASPool/backups/laptop"
  every = "manual"
  enabled = true
  delete = true
  created = "2026-12-05T04:57:08Z"
  [rsync.remote]
    kind = "ssh"
    host = "localhost"
    port = 0
    user = "synctest"
    path = "/home/synctest/data"
  [rsync.versions]
    frequent = 0
    hourly = 0
    daily = 2
    weekly = 0
    monthly = 0
    yearly = 0
```

`port = 0` means the default (22 for SSH, 873 for a daemon). A job that keeps versions always has `delete = true`: each version is a full copy of the source as it was. An rsync job may also have `excludes` (patterns), `time` (for a daily job), and, for an rsync daemon (`kind = "daemon"`), `module`, `paths` and `password` (whether one is set; the password itself is in `secrets/`).

Packrat writes `source_fs` for rsync pushes that mirror deletions: it identifies the mounted filesystem and its root, so a push never runs from an empty mount point. Let Packrat record it by saving the job with the source mounted. See [Sync jobs](sync.md#test-run-and-what-runs). An `[[rclone]]` sync from a folder on this NAS, and a bisync, get a `source_fs` the same way ([rclone jobs](sync.md#rclone-jobs)). Don't copy or edit it: edit and save the job instead.

An `[[rclone]]` job copies between a pool folder and an rclone remote ([Remotes](remotes.md)):

```toml
[[rclone]]
  name = "drive-copy"
  mode = "sync"              # copy, sync or bisync
  from = "gdrive:Photos"     # remote:path, or a folder in a pool
  to = "/NASPool/drive-copy"
  every = "daily"            # manual, hourly, 6h or daily (with time)
  time = "03:00"
  enabled = true
  bwlimit = "20M"            # optional
  transfers = 4              # optional; 4 when not set
  excludes = ["*.tmp"]
  flags = ["--checksum"]     # known flags only
  guard = 50                 # sync stops before deleting more files than this; 0 means 50
  checked = true             # a sync's first run (a dry run) has happened
  created = "2026-12-12T23:30:02Z"
```

A bisync job also records `resynced`, once its first run (`--resync`) has happened.

## backups.toml

Backup plans ([Backups](backups.md)). Each `[[snapshot]]` is a ZFS snapshot plan; `disabled` records other tools' snapshot schedules the plan turned off, so deleting the plan turns them back on.

```toml
[[snapshot]]
  name = "hourly"
  datasets = ["NASPool/photos", "NASPool/family"]
  recursive = false
  every = "hourly"
  enabled = true
  created = "2026-12-05T04:33:10Z"
  [snapshot.keep]
    frequent = 0
    hourly = 24
    daily = 14
    weekly = 8
    monthly = 12
    yearly = 0

  [[snapshot.disabled]]
    kind = "cron"
    file = "/var/spool/cron/root"
    text = "0 * * * * zfs-auto-snapshot --quiet --label=hourly --keep=24 //"
    backup = "/etc/packrat/backup/var_spool_cron_root.20261205-0433"
    engine = "zfs"
```

Each `[[replication]]` is a replication plan: the ZFS datasets it sends, to another pool here (`kind = "local"`) or another host over SSH (`kind = "ssh"`, with `host`, `port`, `user`), or to a linked system (`kind = "linked"`, with `system`), how often, and how many snapshots to keep:

```toml
[[replication]]
  name = "offsite"
  datasets = ["NASPool/photos"]
  recursive = false
  every = "daily"
  time = "02:00"
  enabled = true
  created = "2026-12-08T22:10:41Z"
  [replication.target]
    kind = "ssh"
    host = "backup.example.net"
    port = 0                 # 22
    user = "zfsrecv"
    dataset = "tank/replicas"
  [replication.keep]
    daily = 14
```

A plan for Btrfs has `subvolumes = ["shelf/photos"]` (`<pool>/<path>`) instead, `datasets` is empty, and its target has `path`, the folder there, in place of `dataset`. Its `kind` is `local` or `ssh`, with `user = "root"`.

Each `[[restic_repo]]` is a restic repository: its `name` and, in `[restic_repo.repo]`, where it is: `kind = "local"` with `path`; `s3` with `endpoint`, `bucket` and `prefix`; `b2` with `bucket` and `prefix`; `rclone` with `remote` and `path`; or `rest` with `url`, and optionally `cacert` and `append_only`. Its password and keys are in `/etc/packrat/secrets` (`restic-<repository>.password`, the S3 or B2 keys in `restic-<repository>.env`, a REST server's certificate in `restic-<repository>.cacert`), never here. Each `[[restic]]` is a restic plan, and its `repository` names the repository it backs up to; several plans can name the same one. A plan saved by a Packrat from before repositories has its own `[restic.repo]` instead: Packrat moves it to a `[[restic_repo]]` named after the plan when it starts, and `restic_note` says what it did until it's dismissed. `every` is `manual`, `hourly`, `daily` (with `time`) or `after`: with `after`, the plan runs each time that rclone job finishes OK and has no schedule of its own ([Back up a cloud drive or another remote](backups.md#back-up-a-cloud-drive-or-another-remote)).

```toml
[[restic_repo]]
  name = "drive"
  [restic_repo.repo]
    kind = "local"
    path = "/mnt/media/restic-drive"

[[restic]]
  name = "drive"
  sources = ["/NASPool/drive-copy"]
  every = "after"
  after = "drive-copy"
  enabled = true
  repository = "drive"
  created = "2026-12-12T23:33:53Z"
  [restic.keep]
    frequent = 0
    hourly = 0
    daily = 7
    weekly = 4
    monthly = 24
    yearly = 0
```

A Borg repository has `program = "borg"` in `[restic_repo.repo]`, with `kind = "local"` and `path`, or `kind = "ssh"` with `user`, `host`, `port` and `path`; `append_only` works as for a REST server. Its plans are `[[restic]]` tables too, and the repository they name says which program they use.

```toml
[[restic_repo]]
  name = "borg-host"
  [restic_repo.repo]
    program = "borg"
    kind = "ssh"
    user = "borg"
    host = "vault-02.lan"
    port = 22
    path = "./nas"
```

`test = "monthly"` on a plan turns its [test restores](backups.md#test-restores) on; without it there are none.

Each `[[restic_copy]]` copies a repository to a [second one](backups.md#a-second-copy): `from` and `to` name two repositories above, `every` is `after` (each backup to `from`), `hourly`, `daily` (at `time`) or `manual`, and `plans` limits it to some of the plans that back up to `from` (without it, all of them). `[restic_copy.keep]` is the copy's own rule. A copy whose repository isn't there any more is dropped at the next save.

```toml
[[restic_copy]]
  name = "main-offsite"
  from = "main"
  to = "offsite"
  every = "after"
  enabled = true
  [restic_copy.keep]
    daily = 7
    weekly = 8
    monthly = 12
```

Packrat also writes `[restic.source_fs]`: for each folder the plan backs up, the filesystem it was on when the plan was saved. A backup runs only while they are the same ([Runs, retention and checks](backups.md#runs-retention-and-checks)). Don't copy or edit it: after a change that is right, edit and save the plan instead.

`[coverage]` has the marks of [What's covered](backups.md#whats-covered): what needs no copy, and the destinations you switched. One that isn't in `offsite` keeps its default.

```toml
[coverage]
  not_needed = ["dataset:NASPool/downloads", "stack:tagger"]
  [coverage.offsite]
    "host:nas-parents.example.net" = true
```

## stacks.toml

The Docker Compose stacks Packrat manages ([Docker](docker.md)). Each records the project name, its folder and its compose files; Packrat runs `docker compose -p <name> -f <file>` with them, and moves the files only when you ask ([Move a stack to a pool](docker.md#move-a-stack-to-a-pool)). `moved_from` is the folder a moved stack came from, until you delete it.

```toml
[[stack]]
  name = "whoami"
  dir = "/NASPool/apps/dockge/stacks/whoami"
  files = ["/NASPool/apps/dockge/stacks/whoami/compose.yaml"]
  adopted = "2026-12-05T04:31:10Z"
```

A stack made with **New stack** that opened a port in the firewall records it in `ports`, with its zone (like `["5001/tcp@public"]`).

`auto_update = true` in a stack updates it by itself in the maintenance window ([Automatic updates](docker.md#automatic-updates)).

`no_update_check = true`, above the first `[[stack]]`, turns off the daily check for [newer images](docker.md#newer-images) (**Check daily** on the Docker page).

## firewall.toml

The firewall rules Packrat added for shares and SSH ([Firewall](network.md#firewall)), one per service and zone. With ufw, the zone is `ufw` (ufw has no zones), and the rules are its ports for that service, tagged `packrat: <service>`. `runtime` and `permanent` say which copies Packrat added: the rule in effect now, the saved rule that survives a reload or restart, or both. When nothing needs a service any more, Packrat removes only those copies, and only in that zone.

```toml
[[rule]]
  service = "samba"
  zone = "public"
  runtime = true
  permanent = true
```

With **only local networks** for the file services ([Firewall](network.md#firewall)), `lan_only = true` and `networks` lists them; each rule that allows a service from one network only has its `source`. While a firewall Packrat just turned on waits to be kept, `rollback_until` says until when.

A firewall.toml from before zones were recorded (`opened = ["samba"]`) is read as rules in today's default zone and rewritten in this form by the next change.

## apps.toml

The apps on Overview ([Apps on the Overview](apps.md)), in page order: a picked Docker container (`container`, `port`, `scheme`) or a shortcut (`url`). `icon` is empty (the initials), `di:<name>` (an icon from dashboard-icons, downloaded to `/var/lib/packrat` when the app was picked) or `upload:<ext>` (a picture you uploaded).

```toml
[[app]]
  id = "jellyfin"
  name = "Jellyfin"
  group = "media"
  container = "jellyfin"
  port = 8096
  scheme = "http"
  icon = "di:jellyfin"

[[app]]
  id = "router"
  name = "Router"
  group = "Shortcuts"
  url = "https://192.168.1.1"
```

## systems.toml

Linked systems ([Linked systems](systems.md)). Mode 0600: it holds the tokens. Each `[[link]]` is a system this NAS opens (its address, the fingerprint of its certificate, checked on every connection, the token it gave, `access` as it allows it, `full` or `watch`, and the window color, 1–6); each `[[peer]]` is a system that may open this one (a hash of its token, never the token; what it may do, `access`, and the most this NAS allows, `cap`; when it last connected, and from where).

## proxy.toml

The reverse proxy ([Network](network.md)): whether it's `on`, and each `[[route]]`, a name and where it goes (`to`: `host:port`, or `https://host:port` for an app that serves HTTPS itself), with how it gets its certificate (`cert`: `public`, `dns` or `home`). `[dns]` is how names are proved with a DNS record (`provider`: `cloudflare` or `duckdns`; `same_as_ddns` uses Dynamic DNS's token). The token is in `secrets/proxy-dns.token`.

`[signin]` is the provider for the [sign-in in front of apps](network.md#sign-in-in-front-of-apps): `provider` (`pocket-id` or `oidc`), `issuer` (its address), `client_id` and `hours`, how long a sign-in lasts. `[route.signin]` makes a name ask for it: `groups` and `people` (email addresses), or `anyone = true`; `tell` tells the app who signed in, with the username in `header`; `skip` lists the paths that need no sign-in. A route without it is open to whoever reaches the name.

```toml
on = true
[[route]]
  name = "jellyfin.home.example.org"
  to = "127.0.0.1:8096"
  cert = "dns"
  added = 2026-12-13T19:02:11Z
  [route.signin]
    groups = ["family"]
    people = ["robin@example.com"]
[signin]
  provider = "pocket-id"
  issuer = "https://id.example.com"
  client_id = "9c7bdef1-8bcf-42e4-af3d-39aff3e63d62"
  hours = 24
[dns]
  provider = "cloudflare"
```

## ddns.toml

Dynamic DNS ([Network](network.md)): `provider` (`duckdns`, `cloudflare` or `url`) and `name`, the name kept pointing at the public address. The token is in `secrets/ddns.token`. No file: Dynamic DNS is off.

## beszel.toml

The [Beszel agent](beszel.md): `hub`, the Beszel hub's address, and `containers` (`true`: the agent gets Docker's socket and reports containers). The hub's public key, the token and the list of pools to report are in `secrets/beszel.env`, which Packrat rewrites when the pools change. No file: not connected.

## pangolin.toml

The Pangolin site ([Network](network.md#pangolin)): `endpoint` (the Pangolin server) and `newt_id`; `unit` when the site runs through a Newt set up outside Packrat (`newt.service`: Packrat reads the endpoint and Newt ID from it, and keeps no secret for it); with an API key, `[api]`: `url` (the integration API), `org` and the `site_id` and `site_name` found with this NAS's Newt ID. The secret is in `secrets/pangolin.env` and the key in `secrets/pangolin-api.key`. No file: not connected.

## wireguard.toml

The WireGuard server on the NAS ([Network](network.md)): its `port`, the VPN `network`, the LAN networks devices may reach too (`reach_lan`), the `endpoint` devices dial, the NAS's public key, and each device (`[[peer]]`: name, VPN address, public key). Public data only: the private keys are in `/etc/wireguard/`, root only, and a device's own private key is shown once when it's added and never kept.

## setup.toml

How far [first-run setup](setup.md) got. `started` is set when setup creates the admin account; until `done`, logging in opens setup again. An admin made with `pkr admin init` has no setup.toml and never sees the wizard. The setup code itself is never stored.

```toml
started = true
done = true
finished = "2026-12-04T21:40:12Z"
```

## updates.toml

How Packrat updates the system ([System updates](updates.md)). Missing means the defaults below.

```toml
channel = "stable"         # Packrat releases: stable or beta
feed = ""                  # the release feed URL (https): a feed like the official one or a Gitea releases API;
                           # "" = the official feed (https://packrat.jmf.tech/releases/feed.json), "none" = no feed
auto_check = false         # look for Packrat releases automatically (at start, every 6 hours,
                           # when System opens); false: only when asked
auto_security = true       # install security updates automatically in the window
auto_packrat = false       # install Packrat releases automatically (Stable only; needs auto_check)
restart = "ask"            # after an update: ask (never automatically) or window

[window]                   # the maintenance window
days = "sun"               # daily, or sun … sat
start = "04:00"
end = "06:00"              # past midnight when before start
```

If the file can't be read, Packrat installs nothing automatically until it's fixed.

Installing a Packrat release replaces `packratd` and `pkr` in the folder packratd runs from (normally `/usr/local/bin`) and keeps the old ones there as `packratd.previous` and `pkr.previous`. When Packrat was installed from its `.rpm` or `.deb` (marked by `/usr/lib/packrat/install.conf`), a release is installed as its package with dnf or apt instead; the downloaded package is kept in `/var/lib/packrat/releases/`.

## Job and alert history: /var/lib/packrat/packrat.db

An SQLite database with every maintenance job (state, result, log) and every alert (with what was sent where), kept for a year, the kernel guard's memory of which kernel it held back, and the web logins (a SHA-256 hash of each session token, never the token, with its user and times; expired ones are dropped). The database also holds the system monitor's CPU history (a week, a point a minute; see [System monitor](monitor.md)) and tracks queued and running jobs and the scheduling checkpoint. Removing it discards that state and signs users out. The daemon’s `--state-dir` option sets the directory for the database and other local state.

## Files Packrat may edit outside /etc/packrat

Some host files that reviewed operations may edit are listed below. The feature guides describe additional changes such as [network settings](network.md), [shares](shares.md), and [package updates](updates.md). Packrat still saves its own state and refreshes package metadata in [read-only mode](read-only-mode.md).

- cron files holding old schedules: root's crontab, `/etc/crontab`, `/etc/cron.d/*`
- `/etc/fstab` and `mdadm.conf`, when you import an mdadm array with "Remember this array at boot"
- `/etc/fstab` once more for an imported SnapRAID array: its first sync takes `ro` out of the parity disks' lines (backup in `/etc/packrat/backup/`)
- `/etc/fstab` and `/etc/snapraid.conf`, when you import a SnapRAID array from its disks (Packrat refuses if `/etc/snapraid.conf` already exists)
- `/etc/samba/smb.conf` and `/etc/exports`, once you create or adopt a share (the hand-written files are backed up first)
- `/etc/ssh/sshd_config.d/51-packrat-copies.conf` and `/etc/ssh/packrat-copies/<account>`, once a linked system may store copies here: rules for the accounts `packrat-copies-N` only, and their keys.
- `/etc/ssh/sshd_config.d/50-packrat.conf` and `/etc/ssh/packrat/<user>`, once a user has SFTP or rsync: a `Match User` block for those users only, and their keys. `sshd -t` checks the settings before the SSH server reloads; if it fails, the old file goes back

While the NAS shares networks with your tailnet or is a Tailscale exit node, Packrat keeps `/etc/sysctl.d/90-packrat-tailscale.conf`, which turns on IP forwarding ([Tailscale](network.md#share-your-network-or-be-an-exit-node)); it removes the file when you stop.

Share folders get their mode and ACLs with `chmod` and `setfacl`, never recursive. Only [Apply to everything inside…](shares.md#what-was-in-the-folder-before) changes the permissions of what is in them, after its own review; it keeps those from before in `/var/lib/packrat/share-access/`, for the last 3 times of each share. Firewall rules are not edited as files: Packrat runs `firewall-cmd` (or `ufw`) to add and remove the services and ports it needs, for shares, SSH, the ports a new Docker stack publishes, and the rules that keep file services to local networks, and records them in `firewall.toml` ([Firewall](network.md#firewall)). The hostname and time zone are not edited as files: Packrat runs `hostnamectl set-hostname` and `timedatectl set-timezone` ([first-run setup](setup.md), `pkr system set`). For shares, services are started with `systemctl enable --now`: `smb` and `nfs-server`; features you set up start their own (Caddy for the reverse proxy, Tailscale, ZeroTier, NetBird, WireGuard, Docker), as their pages say. For [Pangolin](network.md#pangolin), Packrat writes `/etc/systemd/system/packrat-newt.service` and keeps Newt in `/usr/local/libexec/packrat/newt`. Users and groups are not edited as files: Packrat runs `groupadd`, `useradd`, `usermod --comment` and `--shell` (bash for rsync, and back), `gpasswd`, `smbpasswd`, `userdel` and `groupdel`, and only on accounts from UID/GID 1000 up that it manages.
