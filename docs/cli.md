# Command line: `pkr`

`pkr` is Packrat's command-line client. It talks to `packratd` through the same API as the web UI, so everything it shows or does is exactly what the UI shows or does.

## Structure

```
pkr [flags] <noun> <verb> [arguments] [flags]
```

- **Nouns** are the things Packrat manages: `disk`, `pool`, `mode`, `admin`. `status`, `version` and `top` stand alone.
- Flags can go before or after the command: `pkr --json pool list` and `pkr pool list --json` are the same.
- Commands that change something show their plan first and ask before applying. `--dry-run` shows the plan only; `--yes` applies without asking. A command that changes something right away, with no plan to show (such as `files rm`, `files edit`, `stack auto-update`, `backup coverage needed`, `notify test`, `mode manage` or `job cancel`), refuses `--dry-run` and sends nothing.

## Connecting

| How | When |
|---|---|
| Local socket `/run/packrat/packratd.sock` (default) | On the NAS. Trusted: no login. Needs root or membership of the `packrat` group, which can therefore do anything Packrat can, like root: add only people you'd give `sudo`. |
| `--addr https://nas:8484` or `PKR_ADDR` | Not usable yet: over the network the API needs a login session, and `pkr` cannot log in yet. Run `pkr` on the NAS (for example over SSH). |

## Global flags

| Flag | Environment | Meaning |
|---|---|---|
| `--socket PATH` | `PKR_SOCKET` | packratd's Unix socket (default `/run/packrat/packratd.sock`) |
| `--addr URL` | `PKR_ADDR` | Use HTTP(S) instead of the socket |
| `--json` | | Print the API's JSON instead of tables, for scripts. A command that changes something needs `--yes` or `--dry-run` with it. What failed ends with an error and a nonzero exit code, as without it |
| `--system NAME` | | Run the command on a [linked system](systems.md), through this NAS |

## pkr computers

[Other computers](backups.md#other-computers) that back up to this NAS with their own restic.

```
pkr computers [list]                    the server, and each computer's newest backup, snapshots and space
pkr computers show NAME                 one computer
pkr computers on --pool POOL [--dataset NAME] [--port 8210] [--cert own|NAME] [--host NAME|ADDRESS]
                                        turn on the restic server, or change it
pkr computers off                       turn it off; the backups and logins stay
pkr computers add NAME --space 500G [--overdue 3d|never]
                                        a login and space of its own; the login is shown once
pkr computers set NAME [--space 1T] [--overdue 7d|never]
pkr computers login NAME                a new login; the old one stops working
pkr computers remove NAME [--confirm NAME]
                                        remove it and delete its backups here (type its name, or give it with --confirm)
pkr computers certificate [--out FILE]  the server's certificate, for a computer's restic --cacert
```

| Flag | Meaning |
|---|---|
| `--pool POOL` | `on`: the ZFS pool the backups go to |
| `--dataset NAME` | `on`: the dataset's name in the pool (default `computers`) |
| `--port N` | `on`: 1024 to 65535 (default 8210) |
| `--host NAME` | `on`: the name or address the computers reach this NAS at. A new one makes a new certificate, which every computer then needs. |
| `--cert own` | `on`: a certificate made for this server (the default), or a name of the [reverse proxy's](network.md#reverse-proxy) that is proved with DNS |
| `--space 500G` | `add`/`set`: the most its backups may take, at least 1G and no less than they take now |
| `--overdue 3d` | `add`/`set`: warn after this long without a backup (default `3d`); `never` for no warning |
| `--dry-run`, `--yes` | Show what would be done, or don't ask |

With `--json`, `add` and `login` answer the login too: the password is in that answer only. The list works in read-only mode; changes need managing mode.

## Commands

| Command | What it does |
|---|---|
| [`pkr status`](#pkr-status) | Summary of this Packrat system |
| [`pkr logs [service]`](#pkr-logs) | The system's log: everything, a service's lines or the kernel's |
| [`pkr logs keep`](#pkr-logs) | Keep the log across restarts |
| [`pkr top`](#pkr-top) | CPU, memory, GPUs, disks and network now, and what's using them |
| [`pkr systems …`](#pkr-systems) | Linked systems: the links both ways, a link code, link, change, remove, allow, revoke, the copies they store here; `--system NAME` on any command |
| [`pkr computers …`](#pkr-computers) | Other computers that back up to this NAS with restic: the server, a login and space for each, the newest backups |
| [`pkr desktop …`](#pkr-desktop) | The desktop: who has one, one person's, reset one, the default desktop |
| [`pkr enclosure …`](#pkr-enclosure) | Where each disk sits: the bays and their disks, the known cases, build a 10-inch rack, save a layout or a case's, remove it |
| [`pkr apps …`](#pkr-apps) | Overview's apps: list, the containers you can add, add, set, remove, order, rename a group |
| [`pkr disk list`](#pkr-disk-list) | All disks with size, pool, temperature and health |
| [`pkr disk show <disk>`](#pkr-disk-show) | One disk: details, SMART and where it is used |
| [`pkr pool list`](#pkr-pool-list) | All storage pools |
| [`pkr pool show <pool>`](#pkr-pool-show) | One pool: members, roles, facts and datasets |
| [`pkr pool disks`](#pkr-pool-disks) | Disks a new pool can use: blank, old (wiped after typing the serial) or in use |
| [`pkr pool create <name>`](#pkr-pool-create) | Create a ZFS pool, mdadm array, SnapRAID + mergerfs array or Btrfs filesystem (plan first) |
| [`pkr pool add-disk <pool>`](#pkr-pool-add-disk) | Add a disk to a managed pool: data, parity, mirror, spare, grow (plan first) |
| [`pkr pool remove-disk <pool> <disk>`](#pkr-pool-remove-disk) | Take a disk out of a Btrfs pool (a job) |
| [`pkr pool destroy <pool>`](#pkr-pool-destroy) | Destroy a managed pool and its data; optionally wipe its disks |
| [`pkr pool replace-disk <pool> <disk>`](#pkr-pool-replace-disk) | Replace a disk: copy it first, or rebuild (plan first; the long part is a job) |
| [`pkr disk mount\|format\|unmount`](#pkr-disk-mount-format-unmount) | Use a disk in no pool on its own |
| [`pkr disk locate <disk>`](#pkr-disk-locate) | Blink the disk's bay LED |
| [`pkr pool spindown <pool>`](#pkr-pool-spindown) | Show or set when a pool's idle disks are spun down |
| [`pkr disk spindown <disk>`](#pkr-disk-spindown) | Spin a disk down now, or set when a disk in no pool is |
| [`pkr pool scan`](#pkr-pool-scan) | Pools Packrat can adopt or import, with their existing schedules |
| [`pkr pool adopt <pool>`](#pkr-pool-adopt) | Let Packrat look after a pool that is already running |
| [`pkr pool mount <pool>`](#pkr-pool-mount) | Mount a running mdadm array Packrat manages that isn't mounted |
| [`pkr pool merge <pool>`](#pkr-pool-merge) | Remove the second record of an mdadm array whose Btrfs filesystem was adopted as a pool of its own |
| [`pkr pool import <pool>`](#pkr-pool-import) | Import an exported ZFS pool, an unassembled mdadm array, a Btrfs filesystem that isn't mounted, or a SnapRAID array found on its disks |
| [`pkr pool unlock <pool> [dataset]`](#pkr-pool-unlock) | Unlock encrypted ZFS datasets (asks for passphrases) |
| [`pkr pool unmanage <pool>`](#pkr-pool-unmanage) | Stop managing a pool |
| [`pkr pool scrub\|trim\|check\|sync <pool>`](#pkr-pool-scrub-trim-check-sync) | Run a pool's maintenance now |
| [`pkr disk test <disk> short\|long`](#pkr-disk-test) | Start a SMART self-test now |
| [`pkr maintenance`](#pkr-maintenance) | Running jobs, what's next, every schedule |
| [`pkr maintenance set …`](#pkr-maintenance-set) | Change a schedule or the sync guard |
| [`pkr job list\|show\|cancel\|dismiss`](#pkr-job) | Jobs and their logs; stop one; take one off Needs attention |
| [`pkr notify …`](#pkr-notify) | Channels, routing, quiet hours, pause, send test |
| [`pkr alerts`](#pkr-alerts) | Alert history; `dismiss` an open alert |
| [`pkr subvolume …`](#pkr-subvolume) | Btrfs subvolumes and snapshots: list, create, set, snapshot, rename, delete |
| [`pkr dataset list\|show\|snapshots`](#pkr-dataset) | A ZFS pool's datasets, one dataset's properties, its snapshots |
| [`pkr dataset create\|set\|rename\|destroy`](#pkr-dataset) | Change datasets (plan first) |
| [`pkr remote …`](#pkr-remote) | rclone remotes: list, add, import an rclone.conf, test, mount, unmount, remove |
| [`pkr snapshot …`](#pkr-snapshot) | ZFS and Btrfs snapshot plans, other tools' snapshot schedules, run a plan now, remove ZFS snapshots |
| [`pkr restic …`](#pkr-restic) | restic backup plans: repositories, snapshots, run, check, unlock |
| [`pkr borg …`](#pkr-borg) | Borg backup plans: the same, with Borg repositories |
| [`pkr replication …`](#pkr-replication) | ZFS and Btrfs replication plans to another pool or host |
| [`pkr sync …`](#pkr-sync) | Sync jobs: rsync and rclone; Packrat's SSH key and host keys |
| [`pkr docker …`, `pkr stack …`](#pkr-docker-and-pkr-stack) | Docker: stacks, containers, logs, images, volumes, networks; new, adopt, start, stop, update, edit a stack |
| [`pkr files …`](#pkr-files) | The file browser: list, download, upload, rename, delete to the recycle bin, earlier versions, restore from snapshots |
| [`pkr share list\|show`](#pkr-share) | Shares Packrat manages, and the ones found in smb.conf and /etc/exports |
| [`pkr share create\|set\|enable\|disable\|delete`](#pkr-share) | Change shares (plan first) |
| [`pkr share check\|apply-access\|undo-access`](#pkr-share) | Find what inside a share refuses its users, and give it the share's access |
| [`pkr share adopt\|unmanage`](#pkr-share) | Take over hand-written shares; put the hand-written files back |
| [`pkr user list\|show`](#pkr-user-and-pkr-group) | NAS users: Packrat's, and the ones found on the system |
| [`pkr user add\|set\|passwd\|adopt\|unmanage\|delete`](#pkr-user-and-pkr-group) | Change users and what they sign in with: SMB, SFTP, rsync (plan first) |
| [`pkr user quota`](#pkr-user-quota) | A user's space in each share, and limits on ZFS shares |
| [`pkr user webdav [list\|add\|remove]`](#pkr-user-webdav) | A user's WebDAV passwords, one per device |
| [`pkr user key list\|add\|remove`](#pkr-user-key) | A user's SSH keys: each one for SFTP or for rsync in one share |
| [`pkr group list\|add\|set\|adopt\|unmanage\|delete`](#pkr-user-and-pkr-group) | NAS groups and their members |
| [`pkr net`](#pkr-net) | Network ports and bonds; change addresses, DNS and MTU, make and take apart bonds (60-second rollback); who is connected (`pkr net clients`) |
| [`pkr wireguard [setup\|peer add\|peer remove\|remove]`](#pkr-wireguard) | The WireGuard server: set it up, add a device (its config, once), remove one |
| [`pkr wireguard connections\|install\|connect\|keep\|undo\|disconnect\|reconnect\|remove-connection`](#pkr-wireguard) | Connections to other sites: the NAS as a WireGuard client, split tunnel only, with a 60-second rollback |
| [`pkr proxy [on\|off\|add\|set\|remove\|dns\|signin\|renew\|root]`](#pkr-proxy) | The reverse proxy (Caddy): names for apps, with certificates and a sign-in in front |
| [`pkr ddns [set\|update\|off]`](#pkr-ddns) | Dynamic DNS: keep a name pointing at the public address |
| [`pkr tailscale [setup\|up\|share\|down\|remove]`](#pkr-tailscale) | Remote access with Tailscale: set it up, sign in (a link or an auth key), share networks or be an exit node, disconnect, remove |
| [`pkr zerotier [peers\|setup\|join\|set\|leave\|remove]`](#pkr-zerotier) | Remote access with ZeroTier: set it up, join networks, their routes and DNS, peers, leave, remove |
| [`pkr netbird [peers\|setup\|up\|down\|remove]`](#pkr-netbird) | Remote access with NetBird: set it up, connect (a sign-in link or a setup key), peers, disconnect, remove |
| [`pkr pangolin [resources\|log\|connect\|take-over\|update\|restart\|disconnect\|key\|publish\|edit\|unpublish]`](#pkr-pangolin) | The NAS as a Pangolin site through Newt: connect, or take over a Newt set up outside Packrat, the tunnel, Newt's log; with an API key, publish apps and change them |
| [`pkr beszel [log\|connect\|containers\|update\|restart\|remove]`](#pkr-beszel) | The Beszel agent: report the NAS to your Beszel hub, whether it's connected and why not, containers on or off |
| [`pkr firewall [on\|off\|keep\|set]`](#pkr-firewall) | The firewall and what shares and SSH need; turn it on (with rollback) or off; SMB and NFS from local networks only |
| [`pkr system`](#pkr-system) | Hostname, time zone, hardware, network ports and file services |
| [`pkr system set …`](#pkr-system) | Change the hostname or time zone; install and start SMB or NFS (plan first); the default theme and the fonts |
| [`pkr system shutdown`](#pkr-system) | Shut the NAS down now |
| [`pkr system tools [install …\|enroll-key]`](#pkr-system) | Storage tools (every program Packrat uses that a fresh install may lack): installed or missing; install them as a job (`all`: every missing one) |
| [`pkr setup code`](#pkr-setup-code) | The one-time code for first-run setup in the web UI (on the NAS only) |
| [`pkr update [check]`](#pkr-update) | System updates, the kernel and ZFS guard, restart, settings, history |
| [`pkr update install system\|security\|packrat`](#pkr-update) | Review, then install system updates or a Packrat release as a job |
| [`pkr update restart now\|window\|cancel`](#pkr-update) | Restart the NAS now or in the maintenance window |
| [`pkr update set …`](#pkr-update) | Automatic security updates, restart policy, maintenance window, release channel |
| [`pkr kernel [check]`](#pkr-kernel) | Kernels, their ZFS module and the boot default |
| [`pkr mode`](#pkr-mode) | Show or change read-only / managing mode |
| [`pkr admin …`](#pkr-admin) | Admin account, password and two-factor login (on the NAS only) |
| `pkr version` | Version of `pkr`, and its license (GPL-3.0-or-later) |
| `pkr help` | The built-in summary |

---

### pkr status

```console
$ pkr status
vault-dev.local · Packrat fcdae92
OS           AlmaLinux 10.3 (Mauve Lion) (el, supported)
Kernel       6.12.0-264.22.1.el10_3.x86_64
Uptime       0h 13m
Mode         read-only
Web UI       https://vault-dev.local:8484
Certificate  SHA-256 9A:87:7D:77:E7:57:F1:B8:CB:9C:11:C8:90:07:8B:2F:56:09:6E:A9:CE:DA:E2:22:BF:16:54:66:E0:8F:2F:38
```

Use the certificate fingerprint to check the browser warning the first time you open the web UI.

### pkr logs

The [system's log](logs.md), the newest line last. Without filters: the last 200 lines since the last start.

| Flag | What it does |
|---|---|
| `--service smb` | One service's lines, systemd's about it, and those of its programs that something else ran (`postfix` finds `postfix/postdrop`, run by cron). Also a program that isn't a service, such as `sudo`. `pkr logs smb` is the same. `smb`, `nfs` and `ssh` work on every system, whatever the service is called there |
| `--kernel` | Only the kernel's lines |
| `--level error\|warning` | Only errors, or warnings and errors |
| `--search TEXT` | Only lines with this text in the message or the program's name, upper or lower case |
| `--boot -1\|all` | From the start before the last one (`-2`: the one before that), or from all of them |
| `--since`, `--until` | A time in the NAS's time zone (`"2026-12-28 14:30"`), or how long ago (`90m`, `24h`, `7d`); looks at every start unless `--boot` says otherwise |
| `--tail N` | How many lines (default 200, at most 1000) |
| `--follow` | Keep showing new lines, until Ctrl+C. Not with `--until`, or a `--boot` other than `all` |
| `--json` | As the API returns it, newest first; with `--follow`, a line of JSON for each |

```console
$ sudo pkr logs --level warning --tail 5
The newest 5 lines; older ones match too: --tail N shows more (at most 1000).
2026-12-28 20:39:19 WARNING chronyd[7550]: Source 203.0.113.9 replaced with 198.51.100.4
2026-12-28 20:39:19 WARNING nut-monitor[7552]: Poll UPS [office@localhost] failed - Driver not connected
2026-12-28 20:39:19 ERROR nut-monitor[7553]: Communications with UPS office@localhost lost
2026-12-28 20:39:19 ERROR kernel: critical medium error, dev sda, sector 781422768 op 0x0:(READ) flags 0x80700 phys_seg 4 prio class 2
2026-12-28 20:39:19 WARNING smbd[7546]: Denied connection from 192.0.2.77 (192.0.2.77)
$ sudo pkr logs --boot -1 --tail 50
There's no log from before the last start: this system keeps its log in memory only.
```

`pkr logs keep` keeps the log across restarts, on a system that loses it. It shows the plan and asks first; `--dry-run` only shows it, `--yes` doesn't ask. Managing mode only.

```console
$ sudo pkr logs keep --dry-run
Keep the system's log across restarts. Nothing restarts, and the log so far is kept too.
It takes at most a tenth of the system disk, never more than 4 GB; the oldest lines go first.

  $ mkdir -p /var/log/journal
  $ systemd-tmpfiles --create --prefix /var/log/journal
  $ journalctl --flush

Dry run: nothing was changed.
```

### pkr top

CPU (user, system, iowait, per thread), memory with the ZFS ARC, GPUs, disk throughput per pool, the network, and processes grouped by service, container and Packrat job, as on the [System monitor](monitor.md) page. Read-only.

| Flag | What it does |
|---|---|
| `--processes` | Single processes with their PIDs, not groups |
| `--tree` | Every process under the one that started it, the busiest branch first; the kernel's threads are one line |
| `--sort cpu\|mem` | Order by CPU (the default) or by memory |
| `--range 1h\|24h\|7d` | Also the average and highest CPU over that time (anything else is refused) |
| `--json` | Everything, as the API returns it |

```console
$ pkr top
CPU 5%  (user 3% · system 2% · iowait 0%)  load 0.55 1.51 1.01 on 4 threads
    Intel(R) Core(TM) Ultra 7 165U
    T0   3%  T1   1%  T2  12%  T3   3%
Memory 4.8 GiB of 5.8 GiB: apps 554 MiB · ZFS ARC 2.0 GiB · cache 2.2 GiB · free 1.0 GiB · swap - of -

                     READ/DOWN  WRITE/UP  BUSY
NASPool (4 disks)    0          0         0%
mediaPool (9 disks)  0          0         0%
vda (system)         0          18 KiB/s  1%
eth0                 2 KiB/s    3 KiB/s   0%
…
```

With an Intel or AMD GPU, its use, temperature and engines follow the memory line, and the list has a GPU column. `--tree` replaces the groups with every process:

```console
$ pkr top --tree
…
NAME                 WHAT IT IS                  PID   CPU   MEMORY    DISK
systemd              -                           1     0.0%  38.6 MiB  -
  packratd           Packrat                     3865  0.1%  37.1 MiB  -
  dockerd            Docker                      2255  0.0%  107 MiB   -
    docker-proxy     Docker                      3531  0.0%  8.5 MiB   -
  containerd-shim    Docker                      3329  0.0%  14.4 MiB  -
    dozzle           Container · stack dozzle    3434  0.0%  53.5 MiB  -
…
kthreadd (+422)      other kernel threads        2     0.0%  -         -
```

### pkr disk list

```console
$ pkr disk list
DISK  SIZE      MODEL          POOL             ROLE    TEMP  HEALTH
sda   4.0 GiB   QEMU HARDDISK  mediaPool        data    -     no SMART
sdc   8.0 GiB   QEMU HARDDISK  mediaPool        parity  -     no SMART
sdi   8.0 GiB   QEMU HARDDISK  /var/lib/docker  ext4    -     no SMART
sdj   10.0 GiB  QEMU HARDDISK  NASPool          mirror  -     no SMART
sdn   2.0 GiB   QEMU HARDDISK  md/fast          member  -     no SMART
vda   30.0 GiB  -              system           system  -     no SMART
```

(Shortened. The examples on this page come from the development VM, whose virtual disks have no SMART data. On real disks TEMP and HEALTH show the temperature and `ok`, `watch` or `failing`, or `asleep` for a sleeping disk, `asleep, watch` if it needed watching when it was last awake.)

### pkr disk show

```
pkr disk show <disk>
```

`<disk>` can be the kernel name (`sdb`), a `/dev/disk/by-id` link, the WWN or the serial number.

```console
$ pkr disk show sdb
sdb · QEMU HARDDISK
Size         4.0 GiB
By ID        /dev/disk/by-id/wwn-0x5000dec0de000006
Serial       PRDEV-d6
Transport    -
Used by      mediaPool · data (snapraid)
Health       no SMART
Temperature  -
Power-on     -
Spin-down    not available: Packrat can't tell yet whether a SAS or SCSI disk is asleep
  note: SMART is not available on this device

Partitions
PART  SIZE     FS   LABEL  MOUNTED          USED
sdb1  4.0 GiB  xfs  d6     /mnt/data/disk6  367 MiB / 3.9 GiB
```

### pkr pool list

```console
$ pkr pool list
POOL       ENGINE    HEALTH        USED      SIZE      USE%  LAYOUT                        MOUNTED AT
NASPool    zfs       healthy       3.8 GiB   18.4 GiB  20%   2 × mirror · 4 disks          /NASPool
md/fast    mdadm     not imported  -         -         -     RAID1 · 2 disks               -
mediaPool  snapraid  healthy       18.3 GiB  23.6 GiB  77%   6 data + 2 parity · mergerfs  /mnt/media
```

### pkr pool show

```
pkr pool show <pool>
```

```console
$ pkr pool show NASPool
NASPool · zfs · healthy
Layout         2 × mirror · 4 disks
Used           3.8 GiB of 18.4 GiB (20%)
Mounted at     /NASPool
State          ONLINE
Errors         No known data errors
Datasets       5 filesystems, 2 volumes
Fragmentation  0%

Members
DISK  ROLE    GROUP     STATE   DEVICE
sdm   mirror  mirror-0  ONLINE  /dev/disk/by-id/wwn-0x5000dec0de000021-part1
sdl   mirror  mirror-0  ONLINE  /dev/disk/by-id/wwn-0x5000dec0de000022-part1
sdk   mirror  mirror-1  ONLINE  /dev/disk/by-id/wwn-0x5000dec0de000023-part1
sdj   mirror  mirror-1  ONLINE  /dev/disk/by-id/wwn-0x5000dec0de000024-part1

Datasets
NAME               TYPE        USED      AVAIL     MOUNTPOINT
NASPool            filesystem  3.8 GiB   14.6 GiB  /NASPool
NASPool/apps       filesystem  124 KiB   14.6 GiB  /NASPool/apps
NASPool/photos     filesystem  2.0 GiB   14.6 GiB  /NASPool/photos
NASPool/vm-disk    volume      1.0 GiB   15.6 GiB  -
```

### pkr pool disks

Every disk and whether the pool builder may use it. **blank** disks are ready; **old** disks have a partition table or filesystem (not mounted, in no pool) and need `--wipe DISK=SERIAL`; **in-use** disks are never offered, with the reason. See [Create a pool](create-pool.md#which-disks-it-offers).

```console
$ pkr pool disks
DISK  SIZE      MODEL          SERIAL         STATE   NOTE
sda   4.0 GiB   QEMU HARDDISK  PRDEV-d1       in-use  in pool mediaPool (data)
…
sdp   6.0 GiB   QEMU HARDDISK  PRDEV-new1     blank   -
sdq   6.0 GiB   QEMU HARDDISK  PRDEV-new2     blank   -
sdr   8.0 GiB   QEMU HARDDISK  PRDEV-new3     blank   -
sds   8.0 GiB   QEMU HARDDISK  PRDEV-new4     blank   -
sdt   4.0 GiB   QEMU HARDDISK  PRDEV-old1     old     ext4 “backup” (wipe with --wipe sdt=PRDEV-old1)
vda   30.0 GiB  -              -              in-use  holds the system

SnapRAID: This system already has a SnapRAID array (mediaPool). SnapRAID runs one array per system: add disks to it instead.
```

### pkr pool create

`pkr pool create <name> --engine zfs|mdadm|snapraid|btrfs --disks DISK,DISK,…`

Creates a pool on blank disks, or old disks named in `--wipe` with their serials. Shows the plan, then asks you to type the pool's name; `--dry-run` only shows the plan, `--yes` skips the question. Needs managing mode. See [Create a pool](create-pool.md).

SnapRAID and mdadm pools are formatted and finished by a job: the command returns once the disks are ready, with the job's number (`job_id` in the plan with `--json`). The pool is there when `pkr job show N` says it's done. Until then `pkr pool list` and `pkr pool disks` say which pool is being created, and no other can be.

| Flag | Engine | What it does |
|---|---|---|
| `--disks sdb,sdc,…` | all | The disks, by name or `/dev/disk/by-id` link |
| `--wipe sdh=SERIAL,…` | all | Old disks to wipe first, each with its serial (from `pkr pool disks`) |
| `--mount DIR` | all | Mount point (default `/mnt/zfs`, `/mnt/mdadm`, `/mnt/btrfs` or `/mnt/snap`; `/mnt/<type>-<name>` when a pool already uses it) |
| `--layout mirror\|raidz1\|raidz2\|raidz3` | ZFS | Default: raidz2 from 4 disks, raidz1 with 3, mirror with 2 |
| `--compression lz4\|zstd\|off` | ZFS | Default lz4 |
| `--encrypt passphrase` | ZFS | Encrypt the pool; asks for the passphrase twice (never stored) |
| `--layout raid1\|raid5\|raid6\|raid10` | mdadm | Default: raid6 from 4 disks, raid5 with 3, raid1 with 2 |
| `--fs xfs\|ext4` | mdadm | Default xfs |
| `--chunk 256K\|512K\|1M` | mdadm | Default 512K (RAID 5, 6, 10) |
| `--parity 1\|2` | SnapRAID | Parity disks (the largest); default 2 from 5 disks, else 1 |
| `--policy POLICY` | SnapRAID | mergerfs create policy; default epmfs |
| `--min-free SIZE` | SnapRAID | mergerfs minfreespace; default 20G (1G on disks under 400 GB) |
| `--spindown 20m` | SnapRAID | [Spin idle disks down](spin-down.md) after `10m`, `20m`, `30m`, `1h` or `2h`; default never |
| `--layout single\|raid1\|raid1c3` | Btrfs | The data profile; default raid1 from 2 disks, single with 1 (RAID5/6 aren't offered) |
| `--metadata PROFILE` | Btrfs | The metadata profile; default raid1 (dup on one disk), or the same as the data |
| `--compression zstd:1\|zstd:3\|lzo\|off` | Btrfs | A mount option; default zstd:1 |
| `--no-maintenance`, `--no-alerts`, `--disable-old-schedule` | all | As for [`pkr pool adopt`](#pkr-pool-adopt) |

```console
$ sudo pkr pool create tank2 --engine zfs --layout mirror --disks sdr,sds
Create tank2 (zfs)

What Packrat will run:
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000053
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000054
  zpool create -o ashift=12 -O compression=lz4 -O xattr=sa -O acltype=posixacl -O atime=off -m /tank2 tank2 mirror /dev/disk/by-id/wwn-0x5000dec0de000053 /dev/disk/by-id/wwn-0x5000dec0de000054
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "tank2"  engine = "zfs"  how = "created"
    +   alerts = true  maintenance = "packrat"

Note: Datasets go inside the pool: add them on its Datasets page.

This erases every disk listed above. Type tank2 to create the pool: tank2

  ok   $ wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000053
  ok   $ wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000054
  ok   $ zpool create -o ashift=12 -O compression=lz4 -O xattr=sa -O acltype=posixacl -O atime=off -m /tank2 tank2 mirror /dev/disk/by-id/wwn-0x5000dec0de000053 /dev/disk/by-id/wwn-0x5000dec0de000054
  ok   ~ /etc/packrat/pools.toml

Done: tank2 is created and managed by Packrat.
```

Refusals name the problem and change nothing, for example:

```console
$ sudo pkr pool create tank2 --engine zfs --layout raidz1 --disks sdp,sdq,sdt
pkr: sdt has old data (ext4 “backup”): type its serial, PRDEV-old1, to wipe it
$ sudo pkr pool create tank2 --engine zfs --layout mirror --disks sdp,sdr
pkr: ZFS needs disks of the same size in a mirror (these range from 6.0 GiB to 8.0 GiB): pick same-size disks, or use SnapRAID for mixed sizes
```

### pkr pool add-disk

`pkr pool add-disk <pool> --for PURPOSE --disks DISK[,DISK]`

Adds a blank disk (or an old one with `--wipe DISK=SERIAL`) to a pool Packrat manages. Shows the plan, then asks you to type the pool's name; `--dry-run` only shows it, `--yes` skips the question. A long part (resilver, reshape) runs as a job. See [Add and replace disks](pool-disks.md).

| `--for` | Engine | What the disk does |
|---|---|---|
| `data` | SnapRAID | Another data disk (ext4), in the mergerfs pool right away |
| `parity` | SnapRAID | The next parity level (up to 2) |
| `vdev` | ZFS | Another mirror or raidz group (`--disks` names as many disks as the existing groups have) |
| `attach` | ZFS | Another copy in the smallest mirror |
| `spare` | ZFS, mdadm | A hot spare |
| `grow` | Btrfs | Another disk, any size; a job spreads the data onto it (balance) |
| `convert` | Btrfs | A pool whose data is single becomes raid1 (the disk joins, a job converts) |
| `grow` | mdadm | RAID 5/6: reshape onto it, then grow the filesystem; RAID 1: another copy |

```console
$ sudo pkr pool add-disk zt --for attach --disks sdr --yes
Add sdr to zt

What Packrat will run:
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000053
  zpool attach zt /dev/disk/by-id/wwn-0x5000dec0de000051-part1 /dev/disk/by-id/wwn-0x5000dec0de000053
  # then as a job (it keeps running without this page; see Jobs):
  # follow zpool status zt until the resilver ends

  Copies in mirror-0 2 → 3
  Usable       5.3 GiB → 5.3 GiB

  ok   $ wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000053
  ok   $ zpool attach zt /dev/disk/by-id/wwn-0x5000dec0de000051-part1 /dev/disk/by-id/wwn-0x5000dec0de000053
  ok   job 3 queued: Follow the resilver

Done. The rest runs as job 3: pkr job show 3
```

### pkr pool replace-disk

`pkr pool replace-disk <pool> <old-disk> --with DISK [--copy|--rebuild]`

`--copy` (the default) copies the old disk while it still works, so the pool stays protected; `--rebuild` rebuilds the new disk from redundancy when the old one failed or is gone. Asks you to type the old disk's name; `--dry-run`, `--yes` and `--wipe` as for add-disk. Follow the job with `pkr job show`.

```console
$ sudo pkr pool replace-disk fast3 sdq --with sds --wipe sds=PRDEV-new4 --yes
…
  ok   $ mdadm /dev/md127 --add /dev/disk/by-id/wwn-0x5000dec0de000054
  ok   $ mdadm /dev/md127 --replace /dev/disk/by-id/wwn-0x5000dec0de000052 --with /dev/disk/by-id/wwn-0x5000dec0de000054
  ok   job 6 queued: Follow the copy, then take the old disk out

Done. The rest runs as job 6: pkr job show 6
```


### pkr pool remove-disk

```
pkr pool remove-disk <pool> <disk>     take a disk out of a Btrfs pool: Btrfs moves its data onto the other disks first (a job)
                                        [--dry-run] [--yes]
```

Refused when the profile needs more disks than would be left, or the data wouldn't fit on the rest. See [Remove a disk](pool-disks.md#remove-a-disk-btrfs).

### pkr pool destroy

```
pkr pool destroy <pool> [--wipe-disks]  destroy a managed pool and its data: what uses it (shares, stacks,
                                        snapshot and backup plans, sync jobs, maintenance) is removed first
                                        [--dry-run] [--confirm <pool>] [--json]
```

Always asks you to type the pool's name, even with `--yes`; a script gives it with `--confirm <pool>`. `--wipe-disks` also clears the disks' labels so the pool builder offers them as blank. With `--json`, `--dry-run` prints the plan, and applying needs `--yes --confirm <pool>`. Refused for a pool Packrat doesn't manage, one that isn't running, one with a job running, and while something Packrat can't stop has files open on it. See [Destroy a pool](destroy-pool.md).

### pkr disk mount, format, unmount

```
pkr disk mount <disk> [--mount DIR] [--read-only] [--once] [--partition P]
                                        mount the filesystem already on a disk in no pool, as it is
pkr disk format <disk> --name NAME [--fs xfs|ext4|exfat] [--mount DIR] [--wipe SERIAL]
                                        one partition and one filesystem on a blank disk (asks you to type NAME)
pkr disk unmount <mount point>          unmount a single disk and remove its /etc/fstab line
                                        each: [--dry-run] [--yes]
```

| Flag | Meaning |
|---|---|
| `--mount DIR` | The mount point (default `/mnt/disk/<label or name>`), an empty folder under `/mnt`, `/srv` or `/media` |
| `--read-only` | `mount`: mount it read-only |
| `--once` | `mount`: only until the next restart (no `/etc/fstab` line) |
| `--partition P` | `mount`: which filesystem, when the disk has several |
| `--name NAME` | `format`: the filesystem's label and the mount point's name |
| `--fs` | `format`: `xfs` (default), `ext4` or `exfat` |
| `--wipe SERIAL` | `format`: a disk with old signatures, after typing its serial |

See [A single disk](single-disk.md).

### pkr disk locate

`pkr disk locate <disk> [--off]` blinks (or stops blinking) the identify LED of the disk's bay with `ledctl`, installing `ledmon` the first time. Needs managing mode.

### pkr pool spindown

`pkr pool spindown <pool>` shows when the pool's idle disks are spun down, how many are asleep, and how often they woke in the last 24 hours. `--after` sets it: `10m`, `20m`, `30m`, `1h`, `2h` or `never` (the default). Setting it needs managing mode and a pool Packrat manages; `--dry-run` checks it and changes nothing.

```
$ pkr pool spindown mediaPool --after 20m
mediaPool's disks are spun down after 20 minutes without a read or write
$ pkr pool spindown mediaPool
mediaPool: after 20 min idle · 5 of 8 asleep · woken 11 times in the last 24 hours
```

A SnapRAID pool's disks sleep one by one; a ZFS, mdadm or Btrfs pool's all together. See [Spin down idle disks](spin-down.md).

### pkr disk spindown

`pkr disk spindown <disk>` spins the disk down now, with the rest of its pool when that is ZFS, mdadm or Btrfs. It wakes by itself at the next read or write. With `--after` it sets the time for a disk in no pool instead (the same times as above). `--dry-run` shows what would run:

```
$ pkr disk spindown sdr --dry-run
Dry run, nothing changed: sdr, sdo, sdp, sdq would be spun down now
  smartctl -s standby,now /dev/disk/by-id/wwn-0x5000dec0de000021
  smartctl -s standby,now /dev/disk/by-id/wwn-0x5000dec0de000022
  smartctl -s standby,now /dev/disk/by-id/wwn-0x5000dec0de000023
  smartctl -s standby,now /dev/disk/by-id/wwn-0x5000dec0de000024
```

It refuses, with the reason, when the disk can't be spun down or is in use:

```
$ pkr disk spindown sdt
pkr: can't spin down now: sdt is in use: something read or wrote it a few seconds ago
$ pkr disk spindown vda
pkr: vda can't be spun down: the system runs from it
```

`pkr disk show` prints the disk's state, how often it woke in the last 24 hours, and its setting.

### pkr pool scan

```
pkr pool scan [--probe]
```

Lists every pool with what Packrat can do with it (`can adopt`, `can import`, or how it is managed) and the schedules that already exist for it. See [Existing schedules](import-and-adopt.md#existing-schedules).

```console
$ pkr pool scan
POOL       ENGINE    STATE          PACKRAT     OLD SCHEDULES
NASPool    zfs       ONLINE         can adopt   2 found, 0 active
md/fast    mdadm     not assembled  can import  1 found, 1 active
mediaPool  snapraid  configured     can adopt   none

md/fast: existing schedules
  [active] check · every array (raid-check.timer)
      /usr/sbin/raid-check
```

`--probe` also looks for SnapRAID arrays on unmounted disks: each unmounted XFS or ext4 filesystem is mounted read-only for a moment (nothing is written) and its top folder read. It wakes the disks, and works in read-only mode. The arrays it finds are listed with their disks and config sources, and can then be imported. See [Importing a SnapRAID array from its disks](import-and-adopt.md#importing-a-snapraid-array-from-its-disks).

### pkr pool adopt

```
pkr pool adopt <pool> [--as NAME] [--mount DIR [--read-only] [--persist]]
               [--no-alerts] [--no-maintenance] [--disable-old-schedule] [--dry-run] [--yes]
```

Records a running pool as managed by Packrat. Runs no commands on the pool, unless `--mount` asks it to mount an mdadm array.

| Flag | Meaning |
|---|---|
| `--as NAME` | mdadm: what Packrat calls the array (the array itself isn't renamed) |
| `--mount DIR` | mdadm, when the array isn't mounted: mount its filesystem at this folder under `/mnt`, `/srv` or `/media` |
| `--read-only` | With `--mount`: mount it read-only, replaying no journal or log |
| `--persist` | With `--mount`: mount it at boot too (an `/etc/fstab` line by UUID) |
| `--no-alerts` | Don't alert about this pool |
| `--no-maintenance` | Packrat runs no maintenance for this pool; existing schedules stay as they are |
| `--disable-old-schedule` | Comment out the pool's cron lines (with a backup) and turn off its timers, so Packrat's maintenance can take over |
| `--dry-run` | Show the plan only |
| `--yes` | Apply without asking |

```console
$ sudo pkr pool adopt NASPool --disable-old-schedule
Adopt NASPool (zfs)

What Packrat will change:
  # no commands on the pool
  ~ /var/spool/cron/root
    - 0 2 1 * * /usr/sbin/zpool scrub NASPool
    + #packrat-disabled(zfs-NASPool) 0 2 1 * * /usr/sbin/zpool scrub NASPool
      backup: /etc/packrat/backup/var_spool_cron_root.20261204-065010
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "NASPool"  engine = "zfs"  how = "adopted"
    +   alerts = true  maintenance = "packrat"

Note: No commands run on the pool. Packrat records it and starts looking after it.

Apply this plan? [y/N] y

  ok   ~ /var/spool/cron/root
  ok   ~ /etc/packrat/pools.toml

Done: NASPool is managed by Packrat.
```

### pkr pool mount

```
pkr pool mount <pool> [--mount DIR] [--read-only] [--persist] [--dry-run] [--yes]
```

Mounts the ext4, XFS or Btrfs filesystem of a running mdadm array that Packrat manages, at `/mnt/<name>` unless `--mount` says otherwise. The other flags are as for [`pkr pool adopt`](#pkr-pool-adopt), which mounts an array Packrat doesn't manage yet. `pkr pool list` shows such an array as `not mounted`. See [Mounting an array that already runs](import-and-adopt.md#mounting-an-array-that-already-runs).

```console
$ sudo pkr pool mount archive --persist --dry-run
Mount archive (mdadm)

What Packrat will run:
  mkdir -p /mnt/archive
  mount -t btrfs /dev/disk/by-uuid/72ac78e1-d3c1-46cc-a35c-e5606bda213e /mnt/archive
  ~ /etc/fstab
    + UUID=72ac78e1-d3c1-46cc-a35c-e5606bda213e /mnt/archive btrfs defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service 0 0
  systemctl daemon-reload
  ~ /etc/packrat/pools.toml
    +   mount = "/mnt/archive"

(dry run: nothing was changed)
```

### pkr pool merge

```
pkr pool merge <pool> [--dry-run] [--yes]
```

For an mdadm array whose Btrfs filesystem was adopted as a pool of its own: removes the second record, and moves its scrub schedule and snapshot plans to the array. Nothing is done to the array or its files. `pkr pool scan` lists such an array as `managed, with a second record`. See [An array recorded twice](import-and-adopt.md#an-array-recorded-twice).

```console
$ sudo pkr pool merge archive --dry-run
Merge the records of archive (mdadm)

What Packrat will change:
  # no commands on the pool
  ~ /etc/packrat/pools.toml
    +   mount = "/mnt/archive"
  ~ /etc/packrat/backups.toml
    ~ snapshot plan daily: archive-fs/photos → archive/photos
  ~ /etc/packrat/pools.toml
    - [[pool]] name = "archive-fs"  engine = "btrfs"

Note: Nothing is done to the array or its files: archive-fs is the Btrfs filesystem on archive, listed a second time.

(dry run: nothing was changed)
```

### pkr pool import

```
pkr pool import <pool> [options] [--dry-run] [--yes]
```

`<pool>` is the name `pkr pool scan` shows (an mdadm array found on disks is named `md/<name>`; a Btrfs filesystem by its label; a SnapRAID array found by `pkr pool scan --probe` is named `snapraid`). A Btrfs import takes `--read-only` and `--mount` ([Importing a Btrfs filesystem](import-and-adopt.md#importing-a-btrfs-filesystem)).

| Flag | ZFS | mdadm | SnapRAID | Meaning |
|---|:-:|:-:|:-:|---|
| `--as NAME` | ✓ | ✓ | ✓ | New pool name / array name (`/dev/md/NAME`) / mergerfs pool name (default `media`) |
| `--read-only` | ✓ | ✓ | ✓ | ZFS: `readonly=on`. mdadm: mount with `-o ro`. SnapRAID: data disks read-only (parity always is, until the first sync) |
| `--force` | ✓ | | | Pool last used by another host and not exported |
| `--upgrade` | ✓ | | | Upgrade pool features after importing (not with `--read-only`) |
| `--load-keys` | ✓ | | | Unlock encrypted datasets after importing: key files at once, then asks for each passphrase |
| `--mount DIR` | | ✓ | ✓ | Mount point under `/mnt`, `/srv` or `/media` (SnapRAID: the pooled mergerfs mount, default `/mnt/<name>`) |
| `--fsck` | | ✓ | | `fsck -n` before mounting (changes nothing) |
| `--persist` | | ✓ | | Remember at boot: `mdadm.conf`, `/etc/fstab` (`nofail`) and the initramfs |
| `--snapraid-config DISK:/snapraid.conf` | | | ✓ | Use the `snapraid.conf` found at the top of that disk |
| `--snapraid-config FILE` | | | ✓ | Use a `snapraid.conf` file on the machine running `pkr` |
| `--from-content` | | | ✓ | Write a new config from the content files on the disks |
| `--map PART=ROLE,…` | | | ✓ | Map disks by hand: PART is a probed partition (`sda1`, as `pkr pool scan --probe` lists them), ROLE a data disk name, `parity`, `2-parity`, … (`--map sda1=d1,sdb1=parity`) |
| `--policy POLICY` | | | ✓ | mergerfs create policy (default `epmfs`) |
| `--min-free SIZE` | | | ✓ | mergerfs `minfreespace` (default `20G`, `1G` when a data disk is under 400 GB) |
| `--spindown 20m` | | | ✓ | [Spin idle disks down](spin-down.md) after `10m`, `20m`, `30m`, `1h` or `2h` (default never) |
| `--diff-first` | | | ✓ | Run `snapraid diff` after mounting; its output is printed |

Use one of `--snapraid-config`, `--from-content` and `--map`; without any, a config found on the disks is used, otherwise the content files. A SnapRAID import always writes `/etc/snapraid.conf` and adds the disks and the pool to `/etc/fstab` (`nofail`).

`--no-alerts`, `--no-maintenance` and `--disable-old-schedule` work as for `adopt`.

```console
$ sudo pkr pool import md/fast --mount /srv/fast --fsck --persist --yes
…
  ok   $ mdadm --assemble /dev/md/fast --uuid=7015473a:efd9ff25:3ae612c8:2e4ccff4 /dev/disk/by-id/wwn-0x5000dec0de000041-part1 /dev/disk/by-id/wwn-0x5000dec0de000042-part1
  ok   $ fsck -n /dev/md/fast
  ok   $ mkdir -p /srv/fast
  ok   $ mount /dev/md/fast /srv/fast
  ok   ~ /etc/mdadm.conf
  ok   ~ /etc/fstab
  ok   $ systemctl daemon-reload
  ok   $ dracut -f
  ok   ~ /etc/packrat/pools.toml

Done: fast is managed by Packrat.
```

If a step fails, `pkr` marks it `FAIL` with the error, stops there and exits with status 1. The steps before it stay done.

`pkr` applies exactly the plan it showed. If the system changed in between, packratd refuses (`the plan changed since you reviewed it`) and nothing runs: run the command again to see the new plan. Long applies have no time limit, and packratd finishes them even if `pkr` is interrupted.

### pkr pool unlock

```
pkr pool unlock <pool> [dataset] [--dry-run] [--yes]
```

Loads the keys of a ZFS pool's locked encrypted datasets (all of them, or one) and mounts them with the datasets under them. Keys in key files load on their own; for a passphrase, `pkr` asks without echo. The passphrase goes to `zfs load-key` on its standard input and is never stored or logged. Needs managing mode. See [Encrypted datasets](import-and-adopt.md#encrypted-datasets).

```console
$ sudo pkr pool unlock NASPool
Unlock NASPool

What Packrat will run:
  zfs load-key NASPool/secure
  zfs mount -R NASPool/secure

Passphrase for NASPool/secure:
  ok   $ zfs load-key NASPool/secure
  ok   $ zfs mount -R NASPool/secure

Done: NASPool is unlocked.
```

A wrong passphrase stops with `FAIL … Incorrect key provided` and leaves the dataset locked. `--json` is refused here, because it asks for passphrases.

### pkr pool unmanage

```
pkr pool unmanage <pool> [--dry-run] [--yes]
```

Packrat forgets the pool and turns its old schedules back on. Nothing is done to the pool itself.

```console
$ sudo pkr pool unmanage NASPool --yes
Stop managing NASPool (zfs)

What Packrat will change:
  # no commands on the pool
  ~ /var/spool/cron/root
    - #packrat-disabled(zfs-NASPool) 0 2 1 * * /usr/sbin/zpool scrub NASPool
    + 0 2 1 * * /usr/sbin/zpool scrub NASPool
  ~ /etc/packrat/pools.toml
    - [[pool]] name = "NASPool"  engine = "zfs"  how = "adopted"
…
Done: Packrat no longer manages NASPool.
```

### pkr pool scrub, trim, check, sync

```
pkr pool scrub|trim|check|sync <pool> [--force] [--wait] [--dry-run]
```

Runs a managed pool's maintenance now, as soon as its disks are free (see [One job per disk](maintenance.md#one-job-per-disk)). Which tasks a pool has depends on its engine: ZFS `scrub` and `trim`, mdadm `check`, SnapRAID `sync` (diff, guard, sync, then the scrub after the sync if it is on) and `scrub` (on its own). Needs managing mode, except `--dry-run`.

| Flag | Meaning |
|---|---|
| `--dry-run` | Show the commands and the disks it needs; start nothing |
| `--wait` | Follow the job until it ends. Exits 1 on failure, cancellation or a skipped run |
| `--force` | `sync` only: override the [sync guard](maintenance.md#the-sync-guard) once |

```console
$ sudo pkr pool sync mediaPool --wait
…
Started job 18. Follow it with: pkr job show 18
  15:38:01  waiting
  15:38:06  running · Checking what changed
  15:38:21  running · Syncing
  15:38:41  running · Scrubbing
  15:39:01  done · 2 changed · scrub 8% ok
```

### pkr disk test

```
pkr disk test <disk> short|long [--wait] [--dry-run]
```

Starts a SMART self-test now (`smartctl -t short|long` on the disk's `/dev/disk/by-id` path). It runs inside the drive; the disk stays usable. A short test skips a disk that is spun down.

### pkr maintenance

Shows running and waiting jobs, the next 7 days, every managed pool's tasks with their last and next run, and the SMART schedule.

```console
$ sudo pkr maintenance
Now
  nothing running

Next 7 days
  Sat 5 Dec 03:00  Sync + scrub 8% · mediaPool
  Sun 6 Dec 02:00  Scrub · NASPool
  Sun 6 Dec 03:00  TRIM · NASPool
  …

NASPool (zfs) · Packrat maintains it
  TASK   ON  WHEN                     LAST                                                   NEXT
  scrub  on  Monthly · 1st Sun 02:00  4 Dec · done · 0 errors · repaired 0B · took 00:00:01  Sun 6 Dec 02:00
  trim   on  Weekly · Sun 03:00       4 Dec · done · 4 disks trimmed                         Sun 6 Dec 03:00

mediaPool (snapraid) · Packrat maintains it
  TASK   ON  WHEN                                             LAST                                    NEXT
  sync   on  Daily 03:00                                      4 Dec · done · 1 changed · scrub 8% ok  Sat 5 Dec 03:00
  scrub  on  After each sync · 8%, blocks older than 10 days  4 Dec · done · scrub 100% ok            -
  sync guard: skip the sync if a data disk is missing or more than 50 files were removed

fast (mdadm) · waiting for the old schedule to be disabled
  TASK   ON  WHEN                     LAST                         NEXT
  check  on  Monthly · 1st Sun 01:00  4 Dec · done · 0 mismatches  -

SMART self-tests (0 disks)
  short  on  Weekly · Mon 02:00
  long   on  Monthly · 1st Sat 03:00
```

### pkr maintenance set

```
pkr maintenance set <pool|smart> <task> [--on|--off] [--daily|--weekly DAY|--monthly DAY] [--at HH:MM]
                                        [--guard N] [--percent N] [--older DAYS]
```

`<task>` is `scrub`, `trim`, `check` or `sync` for a pool, `short` or `long` for `smart`. DAY is `mon` … `sun`; `--monthly DAY` means the first DAY of each month. `--guard` sets a SnapRAID pool's sync guard limit; `--percent` and `--older` set its scrub after the sync. Needs managing mode.

```console
$ sudo pkr maintenance set NASPool scrub --monthly sat --at 01:30
Saved. NASPool scrub: on · Monthly · 1st Sat 01:30
$ sudo pkr maintenance set mediaPool sync --guard 200
Saved. mediaPool sync: on · Daily 03:00 · sync guard 200 removed files
```

### pkr job

```
pkr job list
pkr job show <id>
pkr job cancel <id>
pkr job dismiss <id>
pkr job dismiss --all
```

`list` shows running and waiting jobs, then the last 20 finished ones. `show` prints a job with its full log (and who dismissed it, if someone did). `cancel` stops a running job or drops a waiting one in managing mode. Recovery, reshaping, resilvering, active package transactions and restarts cannot be interrupted. `dismiss` takes a job that failed or warned off **Needs attention** on the Jobs page; it stays in the history. `--all` dismisses every job that needs attention. Dismissing works in read-only mode.

```console
$ sudo pkr job dismiss 3
Job 3 (Sync + scrub 8% · mediaPool) dismissed. It stays in the history with its log.
$ sudo pkr job dismiss 2
pkr: job 2 didn't fail or warn, so there is nothing to dismiss
```

```console
$ sudo pkr job list
ID  JOB                          STARTED      BY              STATE
17  Sync + scrub 8% · mediaPool  4 Dec 15:33  pkr on the NAS  done · 1 changed · scrub 8% ok
14  Check · fast                 4 Dec 15:25  pkr on the NAS  done · 0 mismatches
12  Scrub · NASPool              4 Dec 15:18  schedule        done · 0 errors · repaired 0B · took 00:00:01
```

### pkr notify

```
pkr notify                                   channels, routing, quiet hours, latest alerts
pkr notify set email --smtp HOST[:PORT] [--security starttls|tls|none] [--user NAME] --from ADDR --to ADDR[,ADDR]
pkr notify set ntfy --url https://SERVER/TOPIC [--secret]
pkr notify set telegram --chat CHAT_ID
pkr notify set gotify --url https://SERVER
pkr notify on|off|remove|test <channel>
pkr notify route <event> <channel,…|none> [--level critical|warning|info]
pkr notify quiet HH:MM-HH:MM|off
pkr notify pause [MINUTES|off]               default 60
pkr notify heartbeat [set|test|off]          a call every 5 minutes to an outside service
```

Passwords and tokens are always asked for at a prompt (no echo), never taken as arguments: the SMTP password when `--user` is given, the Telegram bot token, the Gotify application token. A channel that has one keeps it; add `--secret` to enter a new one (and to give ntfy an access token; an empty answer removes an ntfy token). `--security none` drops a saved SMTP password, and a change of `--security` moves the port to the new default when it was the old one's. `set` changes only the settings you pass.

`<event>` is one of `pool_degraded`, `disk_failing`, `disk_watch`, `disk_hot`, `pool_full`, `sync_overdue`, `settings_overdue`, `coverage_lost`, `computer_overdue`, `computer_full`, `computers_down`, `maintenance_problem`, `datasets_locked`, `kernel_zfs`, `kernel_waiting`, `log_disk`, `log_filesystem`, `log_memory`, `log_service` and the others `pkr notify` lists. These commands work in read-only mode. See [Notifications](notifications.md).

`pkr notify heartbeat` shows the [heartbeat](notifications.md#heartbeat) and its last call. `set` asks for the web address at a prompt, turns the heartbeat on and makes a call; `test` makes one now, and fails when it doesn't get through; `off` ends the calls and removes the address.

```console
$ sudo pkr notify
Channels
  CHANNEL  ON  SENDS TO
  email    on  me@example.net via 127.0.0.1:1025 (none)
  ntfy     on  http://127.0.0.1:8090/vault-alerts
  gotify   on  http://127.0.0.1:8070

Where alerts go
  EVENT                LEVEL     CHANNELS
  pool_degraded        critical  ntfy, gotify, email
  …
Quiet hours: 22:30–07:30: Info and Warning wait until they end; Critical always sends
Heartbeat: off. Turn it on with: pkr notify heartbeat set

Open alerts: 0 · sent this week: 12 · failed: 0
  4 Dec 16:06  warning           Sync + scrub 8% · mediaPool was skipped  [ntfy sent, gotify sent, email sent]
  …
```

### pkr alerts

```
pkr alerts [--all]
pkr alerts dismiss <id>
```

The latest 50 alerts (`--all`: the whole history, a year), newest first, with what was sent on each channel and any delivery error. Open alerts older than that come first, so every open alert is listed. An open alert shows its number (`#12`), as `pkr notify` does for each one. `pkr alerts dismiss 12` takes it off the open alerts and their count, as **Dismiss** does on the Notifications page: it stays open until its condition clears, and if it starts again later, that's a new alert and it shows. An open alert [from the system's log](notifications.md#from-the-systems-log) also has its lines and the `pkr logs` command that shows them all; about a disk, a filesystem or memory, dismissing ends it.

### pkr dataset

```
pkr dataset list <pool>                 datasets and volumes with their main properties
pkr dataset show <dataset>              every property, and where its value comes from
pkr dataset snapshots <dataset>         its snapshots, newest first
pkr dataset create <dataset> [--preset general|media|db|backup | --volume SIZE] [--quota SIZE] [--encrypt passphrase|keyfile]
pkr dataset set <dataset> prop=value…   "inherit" as the value drops the local setting
pkr dataset rename <dataset> <new-name> same pool only
pkr dataset destroy <dataset> [--recursive] [--confirm <dataset>]
```

Changes show the plan first and ask before applying; `--dry-run` stops after the plan and `--yes` skips the question. `destroy` stops if it cannot verify mount points and requires a new review if a dataset or snapshot was replaced. It always asks you to type the name, even with `--yes`; in a script, give it with `--confirm <dataset>` instead (a name that doesn't match destroys nothing). `create --encrypt passphrase` asks for the passphrase twice, so it's refused with `--json`. See [Datasets](datasets.md).

```console
$ pkr dataset list NASPool
DATASET            TYPE        USED      AVAIL     COMPRESS  RECORD    QUOTA  SNAPS  MOUNTPOINT
NASPool            filesystem  3.8 GiB   14.6 GiB  lz4       128 KiB   none   0      /NASPool
NASPool/apps       filesystem  124 KiB   14.6 GiB  lz4       128 KiB   none   0      /NASPool/apps
NASPool/backups    filesystem  96.0 KiB  14.6 GiB  lz4       128 KiB   none   0      /NASPool/backups
NASPool/documents  filesystem  512 MiB   14.6 GiB  lz4       128 KiB   none   0      /NASPool/documents
NASPool/photos     filesystem  2.0 GiB   14.6 GiB  lz4       128 KiB   none   2      /NASPool/photos
NASPool/swap-vol   volume      262 MiB   14.9 GiB  lz4       16.0 KiB  none   0      /dev/zvol/NASPool/swap-vol
NASPool/vm-disk    volume      1.0 GiB   15.6 GiB  lz4       16.0 KiB  none   0      /dev/zvol/NASPool/vm-disk

$ pkr dataset show NASPool/photos
NASPool/photos (filesystem) · 2 snapshots

PROPERTY     VALUE            SOURCE
used         2.0 GiB          -
available    14.6 GiB         -
referenced   2.0 GiB          -
mountpoint   /NASPool/photos  inherited from NASPool
compression  lz4              inherited from NASPool
recordsize   128 KiB          default
atime        off              inherited from NASPool
quota        none             default
reservation  none             default
logbias      latency          default
xattr        on               default
acltype      off              default
encryption   off              default
keylocation  none             default
type         filesystem       -
mounted      yes              -

$ pkr dataset set NASPool/photos recordsize=1M --dry-run
Set NASPool/photos

What Packrat will run:
  zfs set recordsize=1M NASPool/photos

(dry run: nothing was changed)

$ pkr dataset destroy NASPool/photos --recursive
Destroy NASPool/photos

What Packrat will run:
  zfs destroy -r NASPool/photos

This destroys for good:
  2.0 GiB of data in NASPool/photos
  2 snapshots

Warning: This deletes the data for good. Snapshots go with it, so nothing can be restored from them.

Type NASPool/photos to destroy it: no
Nothing destroyed.
```


### pkr subvolume

```
pkr subvolume list <pool>              a Btrfs pool's subvolumes: compression, copy-on-write, read-only, snapshots
pkr subvolume snapshots <pool>         its snapshots, newest first
pkr subvolume create <pool>/<path> [--preset general|media|vm|backup]
pkr subvolume set <pool>/<path> compression=none|zstd:1|zstd:3|lzo|inherit read-only=true|false
pkr subvolume snapshot <pool>/<path> [--name NAME]      read-only, into <pool>/.snapshots/<path>/
pkr subvolume rename <pool>/<path> <pool>/<new-path>
pkr subvolume delete <pool>/<path> [--recursive] [--with-snapshots] [--confirm <pool>/<path>]
                                        also a snapshot (<pool>/.snapshots/…); always asks for the name
```

Each shows the plan; `--dry-run` only shows it, `--yes` skips the question (not the name a delete wants). See [Btrfs subvolumes and snapshots](subvolumes.md).

### pkr remote

rclone remotes ([Remotes](remotes.md)), kept in Packrat's root-only `/etc/packrat/secrets/rclone.conf`.

```
pkr remote [list]                       remotes: type, a non-secret detail, the last test, what uses them
pkr remote add NAME TYPE [key=value …]  a new remote of an rclone backend; key=- reads that value from the terminal; tested after
pkr remote import RCLONE.CONF [NAME …]  import from an rclone.conf (all, or the names given); names already here are kept
pkr remote test NAME                    list the remote's top folders; a failure exits nonzero
pkr remote remove NAME                  refused while a job, backup or mount uses it
pkr remote mount NAME [--mount DIR] [--path P] [--cache full|writes|off] [--cache-size 50G] [--cache-on POOL-MOUNT]
                                        mount it with a systemd unit (back after a restart), to share it [--dry-run] [--yes]
pkr remote unmount NAME                 stop the mount and remove its unit
```

### pkr files

The file browser ([Files](files.md)) from a terminal. `pkr` on the NAS acts as an admin: every share. Paths are `SHARE:PATH`. An rclone remote is `remote:NAME:PATH` (`remote:NAME:` is its top); a plain `NAME:PATH` also reaches a remote when no share has that name. A mounted pool is `pool/NAME:PATH` and a disk mounted outside a pool `disk/NAME:PATH` ([Pools and disks](files.md#pools-and-disks-admins)), opened as root; they take `SHARE`'s place in every command below.

```
pkr files                               the places Files can open: the shares (pool, folder, whether it has snapshots),
                                        then the mounted pools (pool/NAME) and disks (disk/NAME, read-only marked)
pkr files ls SHARE[:PATH] [--snapshot ID] [--all]
                                        a folder: mode, owner, size, modified, name (folders end in /); --all: hidden files too
pkr files snapshots SHARE[:FOLDER]      ZFS or Btrfs snapshots that hold the folder, newest first (on ZFS: of the
                                        dataset the folder is on); then the share's restic backups (restic:REPO:ID, admins)
pkr files versions SHARE:PATH [--backups]
                                        the file in each of the newest snapshots: same, different, not there yet
                                        (--backups: in the newest 12 backups of each of the share's plans)
pkr files get SHARE:PATH [LOCAL|-] [--snapshot ID]
                                        download (to ./NAME, LOCAL or stdout); a folder comes as a .zip
pkr files put LOCAL SHARE:PATH [--replace]
                                        upload (a PATH ending in / keeps the file's name)
pkr files edit SHARE:PATH               edit a text file (UTF-8, up to 2 MiB) in $VISUAL or $EDITOR, else vi. It's saved only
                                        if nobody changed it meanwhile; the old version goes to the recycle bin, and the
                                        file keeps its owner and permissions. When it can't be saved, your version is kept
                                        and pkr says where
pkr files cp FROM:PATH… TO:FOLDER       copy to another share, pool or disk, or another folder, as a job (admins): a review
                                        first (size, room, owners, the rsync command). Every FROM is in one place; TO: is its
                                        top [--dry-run] [--yes] [--wait]. A name that's taken is skipped, unless:
                                        --replace newer   replace the files there that are older than the copy
                                        --replace differ  replace every file there that differs
                                        The old files go to the recycle bin. To or from a remote, with rclone: changed
                                        files there are always replaced, and the old ones aren't kept (no --replace)
pkr files mkdir SHARE:PATH              new folder
pkr files mv SHARE:PATH NEW-PATH        rename or move inside the share, at once. NEW-PATH can have the share's name in
                                        front, and a colon in it
pkr files mv FROM:PATH… TO:FOLDER       move to another share, pool or disk, or another dataset, as a job: a review first, like
                                        files cp. It copies, compares both sides, then puts the originals in the recycle bin.
                                        An item moves whole or not at all. Not to or from a remote
                                        [--replace newer|differ] [--dry-run] [--yes] [--wait]
pkr files rm SHARE:PATH [PATH…]         move to the share's recycle bin (.recycle, emptied after 14 days);
                                        on a remote, deleted for good (remotes have no recycle bin); on a pool or disk,
                                        to the bin of the share it's in, else at the top of the pool or disk (its dataset)
pkr files restore SHARE:PATH --snapshot ID [--to FOLDER] [--replace]
                                        copy back from a snapshot, next to the file as "name (restored)" unless --replace;
                                        from a backup (restic:…): a review, then a job, never --replace
pkr files bin SHARE [--user NAME] [--older DAYS]
                                        the recycle bin: each delete, newest first: when, by whom, what, when it's emptied,
                                        its ID (a share user sees their own; an admin everyone's, or --user's: robin, admin-alex)
pkr files bin restore SHARE ID…         put deletes back where they were: nothing is replaced, and an item with
                                        something in its place now stays in the bin
pkr files bin rm SHARE ID…              delete deletes from the bin for good
pkr files bin empty SHARE [--user NAME] [--older DAYS] [--dry-run] [--yes]
                                        empty the bin for good (every delete you can reach, or only --user's, or
                                        only those older than DAYS); lists them and asks first
```

`cp` between shares, pools and disks is **Copy to…** ([Copy to another place](files.md#copy-to-another-place-admins)). `--dry-run` only reviews; a copy that can't be made (too little room, for one) exits with an error and writes nothing.

From a backup (`--snapshot restic:REPO:ID`), `ls` works, `get` downloads one item, and `restore` reviews first, like `pkr restic restore`, with `--dry-run`, `--yes` and `--wait`.

```console
$ pkr files versions family:Finance/budget.ods
SNAPSHOT                  TAKEN             THIS FILE THEN
packrat-daily-2026-12-05  6 Dec 2026 06:58  different (10 B)

$ pkr files bin photos
DELETED            BY           WHAT                                  EMPTIED     ID
19 Dec 2026 18:31  admin-local  inner/scans/receipt-0412.pdf          in 14 days  inner/.recycle/admin-local/20261219-183107
19 Dec 2026 18:31  admin-local  2026/IMG_1042.jpg, 2026/IMG_1043.jpg  in 14 days  .recycle/admin-local/20261219-183107
19 Dec 2026 18:31  admin-local  2026/Trip                             in 14 days  .recycle/admin-local/20261219-183105

Kept 14 days after the delete. Restore: pkr files bin restore photos ID · delete for good: pkr files bin rm photos ID

$ pkr files bin restore photos .recycle/admin-local/20261219-183105
Restored 1 item to where it was

$ pkr files bin empty photos --older 7 --dry-run
photos's recycle bin (deletes older than 7 days) is empty.
```

### pkr share

```
pkr share list                          shares Packrat manages, the ones found on the system, Samba and NFS status
pkr share show <name>                   access, the smb.conf section, the export, connect strings
pkr share space <name>                  each user's use of the share and their limit (ZFS), other accounts' use
pkr share create <name> (--dataset POOL/NAME [--preset P] | --path DIR) [--smb] [--nfs] [--rsync] [access flags] [SMB/NFS flags]
pkr share set <name> [access flags] [SMB/NFS flags] [--smb | --no-smb] [--nfs | --no-nfs] [--rsync | --no-rsync]
pkr share enable|disable <name> smb|nfs|rsync
pkr share delete <name>                 stop sharing; the folder or dataset and its files stay
pkr share check <name>                  who is refused by what was in the folder before; changes nothing
pkr share apply-access <name>           give everything inside the share's access, as a job (only adds; can be undone)
pkr share undo-access <name>            put back the permissions from before the last apply-access
                                        both: [--dry-run] [--yes] [--wait]
pkr share adopt <name>… [--drop-unknown] [--reset-global]
pkr share unmanage                      put the hand-written smb.conf and /etc/exports back
```

| Flag | Meaning |
|---|---|
| `--dataset POOL/NAME` | `create`: a new ZFS dataset for the share, in the pool or in any dataset (`tank/photos/2026`); `--preset general\|media\|db\|backup` tunes it |
| `--path DIR` | `create`: a folder inside a pool (created if missing) |
| `--rw a,@group` / `--ro b` | Users and `@groups` with read-write / read access; `set` replaces the whole list |
| `--everyone none\|r\|rw` | Access for all users |
| `--guest none\|r\|rw` | Access for SMB guests: anyone on the network, no password ([Guests](shares.md#guests-no-password)). On its own with `set`, changes only the guests |
| `--comment TEXT` | A description |
| `--encryption off\|desired\|required` | SMB encryption (default `desired`) |
| `--macos` / `--no-macos` | macOS extras (`vfs_fruit`, `streams_xattr`); on by default |
| `--time-machine` / `--no-time-machine` | Macs can back up to the share with Time Machine (turns the macOS extras on; installs and starts Avahi the first time) |
| `--tm-limit SIZE` | The size Time Machine sees, like `1T` or `500G`; `none` removes the limit |
| `--rsync` / `--no-rsync` | rsync over SSH for the share: users' rsync keys for it work ([`pkr user key`](#pkr-user-key)) |
| `--webdav` / `--no-webdav` | WebDAV for the share at `https://NAS:8484/dav/<share>/`; users sign in with a WebDAV password ([`pkr user webdav`](#pkr-user-webdav)) |
| `--nfs-clients NET=rw,HOST=ro` | NFS clients, each `rw` (the default) or `ro`, nothing else; `set` replaces the list (default: this machine's network, read-write) |
| `--drop-unknown` | `adopt`: convert sections to Packrat's settings and drop options it doesn't know |
| `--reset-global` | `adopt`: write Packrat's `[global]` instead of the old one |

Changes show the plan first and ask before applying; `--dry-run` stops after the plan and `--yes` skips the question. See [Shares](shares.md).

`check`, `apply-access` and `undo-access` are explained in [What was in the folder before](shares.md#what-was-in-the-folder-before). They read every folder in the share, so they take a while in a large one. With `--json`, `check` and `--dry-run` print the whole review.

```console
$ pkr share list
SHARE   PATH             SMB  NFS  RSYNC  ACCESS
family  /NASPool/family  on   on   on     @family read-write
media   /mnt/media       on   on   off    everyone read, robin read-write

Found on this system (not managed by Packrat):
SHARE     PATH                    PROTOCOLS  WHO
homes     -                       SMB        users %S, %D%w%S · read-write
printers  /var/tmp                SMB        read-only
print$    /var/lib/samba/drivers  SMB        write printadmin root · read-only

SMB: running · /etc/samba/smb.conf written by Packrat
NFS: running · /etc/exports written by Packrat

$ pkr share show family
Share   family
Path    /NASPool/family
On      NASPool/family (zfs)
Access  @family read-write

SMB: \\vault-dev\family    smb://vault-dev.local/family
  path = /NASPool/family
  valid users = @family
  read only = yes
  write list = @family
  smb encrypt = desired
  inherit acls = yes
  create mask = 0660
  directory mask = 2770
  vfs objects = catia fruit streams_xattr
  fruit:metadata = stream

NFS: mount -t nfs4 vault-dev.local:/NASPool/family /mnt/family
  /NASPool/family 192.168.122.0/24(rw,sync,no_subtree_check,root_squash)

rsync over SSH: rsync -av USER@vault-dev.local: ./family/
  key backup-02 of robin (read-only)

$ pkr share set family --ro kids --rw @family --dry-run
Change share family

What Packrat will run:
  setfacl -m g:family:rwx,d:g:family:rwx,u:kids:r-x,d:u:kids:r-x,m::rwx,d:m::rwx,d:u::rwx,d:g::rwx,d:o::--- /NASPool/family
  testparm -s /etc/packrat/staging/smb.conf
  smbcontrol all reload-config

~ /etc/samba/smb.conf
  - 	valid users = @family
  + 	valid users = @family kids

(dry run: nothing was changed)
```

### pkr user and pkr group

```
pkr user list                           users Packrat manages, then the ones found on the system
pkr user show <name>                    one user: UID, home, shell, groups, SMB, SFTP, rsync, number of keys
pkr user add <name> [--uid N] [--full-name TEXT] [--service] [--groups a,b] [--smb]
pkr user set <name> [--full-name TEXT] [--groups a,b] [--smb | --no-smb] [--sftp | --no-sftp] [--rsync | --no-rsync]
                    [--service | --person] [--password]
pkr user passwd <name>                  a new SMB password
pkr user adopt <name>…                  record existing accounts; runs nothing
pkr user unmanage <name>                forget a user; the account stays
pkr user delete <name> [--confirm <name>]   delete the account; files stay
pkr group list
pkr group add <name> [--gid N] [--members a,b]
pkr group set <name> --members a,b      the Packrat users in the group (the whole list)
pkr group adopt <name>… | unmanage <name> | delete <name>
```

| Flag | Meaning |
|---|---|
| `--uid N` | `user add`: the UID (default: the next free one from 1000, or from 2000 with `--service`) |
| `--gid N` | `group add`: the GID (default: the next free one from 3000) |
| `--full-name TEXT` | The full name (letters, digits, spaces and `. ' _ -`) |
| `--service` / `--person` | A service account (no home folder) or a person |
| `--groups a,b` | The Packrat groups the user is in; `set` replaces the whole list (`--groups ""` for none) |
| `--members a,b` | The Packrat users in a group; `set` replaces the whole list |
| `--smb` / `--no-smb` | Give SMB access (asks for a Samba password) or remove it |
| `--password` | `user set`: also give a new SMB password |
| `--sftp` / `--no-sftp` | `user set`: SFTP sign-in with the user's SFTP keys on or off |
| `--rsync` / `--no-rsync` | `user set`: rsync over SSH with the user's rsync keys on or off (on: the shell becomes `/bin/bash`; off: the old shell comes back) |

Changes show the plan first and ask before applying; `--dry-run` stops after the plan and `--yes` skips the question. Anything that sets a Samba password asks for it twice instead, so it's refused with `--json`. `user delete` always asks you to type the name, even with `--yes`; in a script, give it with `--confirm <name>` instead. See [Users and groups](users.md).

```console
$ pkr user list
USER      UID   KIND     GROUPS         SMB  SSH         STATUS
robin     1001  person   family         on   sftp,rsync  managed
sam       1002  person   family         on   -           managed
kids      1003  person   family         on   -           managed
alex      1005  person   -              on   -           managed
jellyfin  2000  service  media-ro       off  -           managed
packrat   1000  person   wheel,packrat  off  -           found (not managed)

$ pkr group list
GROUP     GID   MEMBERS         STATUS
family    3000  sam,kids,robin  managed
media-ro  3001  jellyfin        managed

$ pkr user show sam
Name       sam
Full name  Sam Smith
Kind       person
UID / GID  1002 / 1002
Home       /home/sam
Shell      /usr/sbin/nologin
Groups     family
SMB        on (has a Samba password)
SFTP       off
rsync      off
SSH keys   0
Status     managed
```

### pkr user quota

```
pkr user quota <user>                   the user's space in each share they can open, their limits, why a share can't have one
pkr user quota <user> <share> <size>    set a limit: 200G, 1.5T, 500M; none removes it (a plan first; --dry-run, --yes)
```

Limits are ZFS per-user quotas on the share's dataset; other filesystems can't have one yet. See [Space and limits](users.md#space-and-limits).

### pkr user webdav

```
pkr user webdav [list] <user>           the user's WebDAV passwords: device, added, last used
pkr user webdav add <user> <device>     make a password for one device; shown once (--json: { name, password })
pkr user webdav remove <user> <device>  that device can't sign in any more
```

Device names are lowercase letters, digits, `.`, `_` and `-`. See [WebDAV passwords](users.md#webdav-passwords) and [WebDAV](shares.md#webdav).

### pkr user key

```
pkr user key list <user>                the user's SSH keys: type, fingerprint, what each allows, whether it works
pkr user key add <user> <key-name> --sftp (--key-file FILE.pub | <key line>)
pkr user key add <user> <key-name> --share SHARE [--read-only] (--key-file FILE.pub | <key line>)
pkr user key remove <user> <key-name>
```

| Flag | Meaning |
|---|---|
| `--sftp` | The key allows SFTP only |
| `--share SHARE` | The key allows rsync inside that share only (the share needs `--rsync`) |
| `--read-only` | The rsync key can only read (it is read-only anyway when the user can only read the share) |
| `--key-file FILE.pub` | The public key file; or give the key line itself after the name |

Adding a key turns on SFTP or rsync for the user if it was off. Keys are the only way to sign in over SSH: there is no SSH password. See [SFTP and rsync over SSH](users.md#sftp-and-rsync-over-ssh).

```console
$ pkr user key list robin
KEY        TYPE         FINGERPRINT                                         ALLOWS                       ADDED       STATUS
laptop     ssh-ed25519  SHA256:MU+BLC/hgnWL5UBPHy/9QsXgSEGx8tCg3nem3liO6IY  SFTP                         2026-12-04  works
backup-02  ssh-ed25519  SHA256:LKGyI6mY22eeXja+5Kyfp93iXCANOC+Xa86zeoLqDFI  rsync in family (read-only)  2026-12-04  works
```

A key that doesn't work says why, for example `off: rsync is off for robin`.

### pkr settings

The backup of this NAS's own settings to restic repositories and linked systems ([This NAS's settings](backups.md#this-nass-settings)), and bringing them back ([Restore a NAS's settings](restore-settings.md)).

```
pkr settings [list]                     where it goes, when, what's in it, the recovery sheet and the copies
pkr settings backup [--repository NAME[,NAME]|none] [--to-system NAME[,NAME]|none] [--at HH:MM] [--keep KIND=N[,…]]
                    [--dry-run] [--yes] [--wait]
                                        turn it on (and back up now), or change it. Not given: 03:10, daily=14,monthly=12
                                        --to-system: linked systems that allow it; they keep every copy, so --keep is
                                        for the repositories. none: no more there; the copies stay
pkr settings backup [--dry-run] [--wait]   back up now, to each place
pkr settings backup --off [--dry-run] [--yes]   stop; the copies stay
pkr settings sheet [FILE] [--dry-run]   the recovery sheet: each place's address, login and password, and the steps.
                                        Secret. FILE must be new; only its owner can read it
pkr settings restore --repository PLACE [--on-pool POOL] [--region R] [--cacert FILE] [--rclone-conf FILE] [--backup ID]
                     [--leave-out GROUP[,…]] [--answer QUESTION=ANSWER[,…]] [--old-nas-off] [--dry-run] [--yes]
                                        bring back a NAS's settings. PLACE as for pkr restic repo add --repo; a folder needs
                                        --on-pool when there are several pools. Asks for the login and the repository password.
                                        --backup: another than the newest. --old-nas-off: a pool the old NAS never let go of may be read
pkr settings restore --from-system ADDRESS --name OLD-NAME [--code CODE] [--backup ID] [--leave-out …] [--answer …] [--yes]
                                        the same from a linked system: asks for a link code made there, links watch only, waits
                                        until its admin hands the copies over, then asks for the password. With the name of a
                                        system that's linked already it goes on with that link, and takes --dry-run
pkr settings restore [--dry-run] [--yes]   go on with the loaded backup, or with what waited for a pool
pkr settings restore status             what is paused, turned off, waiting, or left to do by hand
pkr settings restore forget             drop the loaded backup; what was restored stays
pkr settings resume [NAME | KIND NAME] [--dry-run] [--yes]   set what a restore paused going again: all that can, or one
pkr settings turn-on [NAME | KIND NAME] --old-nas-off [--dry-run] [--yes]
                                        turn on what must not run on two systems: replication, two-way syncs, remote access
```

`list`, `sheet` and `restore --dry-run` work in read-only mode, though a sheet can't be noted as saved there; restoring switches to managing. `--json` works with all of them; `sheet --json` doesn't note the sheet as saved.

### pkr backup coverage

```
pkr backup coverage                              what has a copy off its pool, where and how old, and what has none
pkr backup coverage show NAME                    one share, stack or dataset: each copy, and what isn't counted
pkr backup coverage needed NAME yes|no           no: it can be lost, so it doesn't count; yes: it counts again
pkr backup coverage offsite DESTINATION yes|no   whether a destination is away from this NAS's building
```

The 3-2-1 check, worked out from Packrat's own plans and jobs. If two things share a name, `pkr` lists what to type instead, such as `share:photos` or `repo:cloud`. `needed` and `offsite` need managing mode. `--json` works with the list and `show`. See [What's covered](backups.md#whats-covered).

### pkr restic

```
pkr restic list                         restic plans, their repositories and snapshots
pkr restic show <plan>                  sources, repository, retention, next and last run, newest snapshots
pkr restic stacks                       the stacks a plan can take: their folders and volumes, sizes, what's taken by default,
                                        and what can be read from a snapshot
pkr restic create <plan> --sources DIR[,…] | --stacks STACK[,…] --repository NAME
                        [--stop STACK[,…]] [--leave-out STACK:FOLDER[,…]] [--take STACK:FOLDER[,…]]
                        [--every manual|hourly|daily [--at HH:MM] | --after RCLONE-JOB]
                        [--exclude A,B] --keep KIND=N[,…] [--test monthly|off] [--off]
pkr restic set <plan> [the same flags] [--on]
pkr restic delete <plan>                stop the plan; its snapshots stay in the repository, which stays set up
pkr restic run <plan> [--wait]          back up now, remove stale locks, then forget the plan's old snapshots, and prune the repository when it's due (not on an append-only server)
pkr restic check <plan|repository> [--full] [--wait]
                                        restic check of the repository, reading 5% of the data (--full: all of it), after removing stale locks
pkr restic test <plan> [--wait]         restore up to 1 GB of the plan's newest snapshot to a scratch folder now, check it and delete it
pkr restic copy [list]                  second copies: which repository is copied to which, when, and the last run
pkr restic copy show <name>             one copy: its repositories, plans, schedule, rule, next and last run
pkr restic copy create <name> --from REPOSITORY --to REPOSITORY [--plans PLAN[,…]]
                        [--after-backups | --every hourly|daily|manual [--at HH:MM]] --keep KIND=N[,…] [--off]
pkr restic copy set <name> [the same flags] [--on]
pkr restic copy delete <name>           stop copying; what was copied stays
pkr restic copy run <name> [--wait]     copy now, then remove what the copy's own rule no longer keeps
pkr restic repo [list]                  restic repositories: where, the plans that use them, last check and prune
pkr restic repo show <name>             one repository: where, plans, last and next check, last prune, its locks (read now),
                                        and the restic command line to run by hand
pkr restic repo add <name> --repo DIR | s3:https://HOST/BUCKET[/PREFIX] | b2:BUCKET[:PREFIX] | rclone:REMOTE:PATH
                        | rest:https://HOST:PORT/PATH/ [--cacert FILE] [--append-only] [--no-login]
                        [--keys] [--region R] [--password] [--existing] [--match REPOSITORY]
pkr restic repo set <name> [the same flags]   change where it is, its keys or password
pkr restic repo remove <name>           stop using it (no plan may use it); the repository and its data stay
pkr restic repo check <name> [--full] [--wait]   the same as pkr restic check
pkr restic repo unlock <name> [--wait]  remove the repository's stale locks as a job (restic unlock: never a running restic's)
pkr restic repo dismiss                 hide the note about plans moved to repositories
pkr restic snapshots <repository> [--plan PLAN|other]
                                        its restore points, newest first (other: another restic client's)
pkr restic ls <repository> <snapshot> [PATH]
                                        a folder in a snapshot, compared with the NAS now (gone, different, same);
                                        no PATH: the snapshot's folder; an error naming them when it has several
                                        (also with --json). pkr restic ls with nothing after it lists plans.
pkr restic get <repository> <snapshot> PATH [LOCAL|-]
                                        download a file, or a folder as a .zip (to ./NAME, LOCAL or stdout)
pkr restic restore <repository> <snapshot> PATH… [--to DIR] [--wait]
                                        restore where they were (or into DIR), after a review; a taken name gets
                                        "(restored)", nothing is overwritten. Runs as a job; needs managing mode.
```

| Flag | Meaning |
|---|---|
| `--sources A,B` | The folders to back up (inside pools) |
| `--stacks A,B` | The managed stacks to back up, with their compose folders, the folders they write to and their Docker volumes. With `--sources`, both. See [Back up stacks](backups.md#back-up-stacks). |
| `--stop A,B` | Of those, the stacks to stop during their backup (none by default) |
| `--leave-out STACK:FOLDER` | Leave a stack's folder or volume out |
| `--take STACK:FOLDER` | Take one that isn't by default, such as a folder several stacks use |
| `--repository NAME` | The repository the plan backs up to (`pkr restic repo list`). Several plans can share one. |
| `--repo` | `repo add`/`set`: where the repository is, as restic writes it |
| `--keys` | `repo add`/`set`: ask for the S3 access key ID and secret, the B2 key ID and application key, or the REST server's user name and password |
| `--cacert FILE` | `repo add`/`set`, REST server: check it against its own certificate, a PEM file (for a self-signed one). `--cacert none` goes back to the system's certificates. |
| `--append-only` | `repo add`/`set`, REST server: it refuses deletes, so runs keep every snapshot and plans need no `--keep`. `--append-only=false` turns that off. |
| `--no-login` | `repo add`/`set`, REST server: connect without a login, dropping a saved one. A saved login is only sent to the server it was given for, so moving a repository to another server needs `--keys` (that server's login) or `--no-login`. |
| `--region R` | `repo add`/`set`: S3 region (optional; Garage uses `garage`). `set` keeps the saved one when it's left out, also with new `--keys`; `none` removes it |
| `--password` | `repo add`/`set`: ask for the repository password (an existing repository's). Without it, `repo add` makes one and prints it once. |
| `--every`, `--at` | `manual`, `hourly` or `daily` (default, at 03:30) |
| `--after JOB` | Instead of `--every`: run each time this rclone job finishes OK, and skip the run when it fails, is canceled or was a dry run. The job must copy or sync from a remote into a pool folder; back that folder up with `--sources`. See [Backups](backups.md#back-up-a-cloud-drive-or-another-remote). |
| `--exclude A,B` | Patterns to leave out |
| `--keep` | `last` (or `frequent`), `hourly`, `daily`, `weekly`, `monthly`, `yearly` |
| `--test monthly` | `create`/`set`: on the 1st of each month, restore a part of the newest snapshot to a scratch folder and check it; `off` stops. Off unless given. See [Test restores](backups.md#test-restores). |
| `--match REPOSITORY` | `repo add`: when it creates the repository, make it to match this one, so a second copy of it stores what snapshots share once |
| `--from`, `--to` | `copy create`/`set`: the repository to copy, and the one that gets the copy (both set up already). A repository takes one copy |
| `--plans A,B` | `copy create`/`set`: only these of the plans that back up to the first repository; `all` (the default) for every one, also those made later |
| `--after-backups` | `copy create`/`set`: copy after each backup to the first repository (the default), instead of `--every` |
| `--plan PLAN` | `snapshots`: only this plan's restore points; `other`, the ones another restic client made |
| `--to DIR` | `restore`: into this folder on a pool or a single disk (it must exist; not exFAT or FAT) instead of where they were |
| `--full` | `check`: read all the data (`restic check --read-data`) instead of 5%. On a cloud repository, that downloads all of it. |

Keys and passwords are only ever asked for, never taken as flags, so they don't end up in your shell history. A plan given `--repo`, `--keys` or another repository flag is refused with a pointer to `pkr restic repo add`. See [Backups](backups.md#restic-plans).

`repo unlock`, `check`, `test` and `copy run` run as jobs and need managing mode; `repo unlock` isn't offered on an append-only server, which refuses the delete. There is no way to remove a running restic's lock from Packrat, and Packrat never runs `restic repair`: see [Locks](backups.md#locks) and [When a check finds problems](backups.md#when-a-check-finds-problems).

```console
$ sudo pkr restic repo show local
Repository  local
Where       /mnt/media/restic-local
restic      /mnt/media/restic-local
Used by     local, drive
Last check  17 Dec 20:21 · failed
Next check  Sun 20 Dec 05:00
Pruned      Thu 17 Dec 03:37
Locks       restic on laptop (root, PID 1365564, shared, refreshed 17 Dec 20:15), live

restic by hand (repairs: see the guide, Backups › When a check finds problems):
  sudo bash -c 'restic -r /mnt/media/restic-local --password-file /etc/packrat/secrets/restic-local.password --cache-dir /var/cache/packrat/restic <command>'
$ sudo pkr restic repo unlock local --wait
…
Started job 189. Follow it with: pkr job show 189
  20:20:19  waiting
  20:20:24  running · Removing stale locks
  20:20:39  done · No stale locks to remove; still locked by restic on laptop (root, PID 1365564, shared, refreshed 17 Dec 20:15): a live lock stays until its restic finishes, or 30 minutes after it was last refreshed
$ sudo pkr restic check damaged --full --wait
…
  20:23:27  running · Removing stale locks
  20:23:37  running · Checking the repository (all the data)
  20:23:57  failed · restic check found problems (exit 1): see the log, and the guide's repair steps (Backups › When a check finds problems)
```

### pkr borg

```
pkr borg list | show | stacks | create | set | delete | run | check | test
pkr borg snapshots | ls | get | restore
                                        as in pkr restic, for Borg's plans and repositories; a restore point is an archive
pkr borg repo [list] | show | set | remove | check
pkr borg repo add <name> --repo DIR | ssh://USER@HOST:PORT/PATH
                        [--existing] [--password] [--append-only] [--trust SHA256:…]
                                        set up a Borg repository; installs Borg if it isn't there
```

| Flag | Meaning |
|---|---|
| `--repo` | A folder, or `ssh://USER@HOST:PORT/PATH`: `/./PATH` is in the user's home, `/PATH` a full path |
| `--existing` | `repo add`: only open a repository that's there, never make one. Asks for its passphrase with `--password`. (Also for `pkr restic repo add`.) |
| `--password` | `repo add`/`set`: ask for the passphrase. Without it, `repo add` makes one and prints it once. |
| `--append-only` | `repo add`/`set`, SSH: that machine only lets this NAS add. Runs keep every archive. `--append-only=false` turns that off. |
| `--trust SHA256:…` | `repo add`/`set`, SSH: the host key fingerprint you checked. Without it, `pkr` shows the keys and asks. |

There's no `copy` and no `repo unlock` for Borg. The other flags are those of [`pkr restic`](#pkr-restic). A plan's name belongs to one program: `pkr restic show` of a Borg plan points to `pkr borg`. See [Borg plans](backups.md#borg-plans).

### pkr replication

```
pkr replication list                    replication plans, their targets and copies there
pkr replication show <plan>             what it sends and where it arrives, target, retention, next and last run, newest copies
pkr replication create <plan> --datasets POOL/DS[,…] [--recursive] --to POOL/DS | USER@HOST:POOL/DS [--port N] | --to-system NAME
                        | --subvolumes POOL/PATH[,…] --to /FOLDER | root@HOST:/FOLDER [--port N]
                        [--trust SHA256:…] [--every manual|hourly|daily [--at HH:MM]] --keep KIND=N[,…] [--off]
pkr replication set <plan> [the same flags] [--on]
pkr replication delete <plan>           stop the plan; the copies and the newest snapshot here stay
pkr replication run <plan> [--wait]     replicate now
pkr replication copies [SYSTEM]         this NAS's copies on linked systems, those no plan here sends included
pkr replication bring-back <plan> | --from SYSTEM [--dataset DS] [--snapshot SNAPSHOT] [--as POOL/NEW] [--wait]
                                        bring one copy back from a linked system, as a new dataset
```

| Flag | Meaning |
|---|---|
| `--datasets A,B` | The ZFS datasets to send; each arrives as the target's dataset plus its last name part |
| `--subvolumes A,B` | Instead, the [Btrfs subvolumes](backups.md#replicate-btrfs-subvolumes) to send, as `POOL/PATH`; each arrives in the target's folder, in a folder with its last name part |
| `--recursive` | Also every dataset inside them (`zfs send -R`; ZFS only) |
| `--to` | A dataset on another pool here (`backup/vault01`), or on another host over SSH (`root@backup-02:rpool/vault01`). For Btrfs, a folder that exists: `/mnt/cold/vault01`, or `root@backup-02:/mnt/cold/vault01` |
| `--to-system NAME` | A [linked system](backups.md#send-copies-to-a-linked-system) that allows this NAS to store copies there; it picks the dataset |
| `--port N` | The other host's SSH port (default 22) |
| `--trust SHA256:…` | The other host's key fingerprint you checked. Without it, `pkr` shows the host's keys and asks for the first 8 characters of one. |
| `--every`, `--at` | `manual`, `hourly` or `daily` (default, at 02:00) |
| `--from SYSTEM` | `bring-back`: a linked system, for copies no plan here sends |
| `--dataset DS` | `bring-back`: the dataset to bring back (needed when there's more than one) |
| `--snapshot SNAPSHOT` | `bring-back`: which copy (default: the newest) |
| `--as POOL/NEW` | `bring-back`: the new dataset (default: the old name with `-from-SYSTEM`). It must not exist |
| `--keep` | How many of the plan's snapshots the target keeps: `last` (or `frequent`), `hourly`, `daily`, `weekly`, `monthly`, `yearly` |

`bring-back` shows its plan and asks first; it takes `--dry-run` and `--yes`. See [Backups](backups.md#replication-plans), and [Bring a copy back](backups.md#bring-a-copy-back).

### pkr sync

```
pkr sync list                           sync jobs, and Packrat's SSH key for them
pkr sync show <job>                     both sides, schedule, next and last run, versions, host key
pkr sync create <job> (--push | --pull) --local DIR --remote USER@HOST:/PATH | rsync://[USER@]HOST[:PORT]/MODULE/PATH
                        [--port N] [--every manual|hourly|6h|daily [--at HH:MM]] [--delete] [--exclude A,B]
                        [--keep KIND=N,…] [--password | --no-password] [--trust SHA256:…] [--off]
pkr sync set <job> [the same flags] [--on]
pkr sync delete <job>                   stop the job; the copied files stay
pkr sync run <job> [--wait]             run it now
pkr sync test <job>                     list the remote folder, or each of them (checks address, key or password, paths)
pkr sync create NAME --rclone copy|sync|bisync --from /POOL/FOLDER|REMOTE:PATH --to … [--every manual|hourly|6h|daily] [--at HH:MM]
                 [--bwlimit 20M] [--transfers N] [--guard N] [--exclude a,b] [--flags --checksum,--fast-list]
                                        an rclone job (sync: the first run is a dry run; later runs stop past --guard deletions)
pkr sync set NAME [the same flags] [--backup-new-folder]
                                        change an rclone job; --backup-new-folder: the restic plans that run after it back up its new --to folder
```

| Flag | Meaning |
|---|---|
| `--push`, `--pull` | Copy the local folder there, or the remote folder here (default `--push` on create) |
| `--local DIR` | The folder on the NAS (inside a pool) |
| `--remote` | `user@host:/path` over SSH, or `rsync://[user@]host[:port]/module/path` for an rsync daemon. A pull may name several folders, comma-separated (`user@host:/home/alex/docs,/etc/nginx`, `rsync://host/module/docs,music`): each is copied into its own folder named after it |
| `--port N` | SSH port (default 22) |
| `--every` | `manual` (default), `hourly`, `6h` or `daily` with `--at HH:MM` (`00:00` to `23:59`) |
| `--delete` | Remove from the destination what's gone from the source |
| `--exclude A,B` | Patterns to leave out |
| `--keep` | Pulls only: keep versions, e.g. `daily=14,weekly=8` (same kinds as snapshot plans). `set --keep none` stops keeping them; the review says what becomes of the versions already in the folder (a pull of one folder that mirrors deletions removes them all on its next run; any other job leaves them) |
| `--password` | Ask for the rsync daemon password (saved root-only) |
| `--no-password` | `set`: connect to the rsync daemon without the saved password |
| `--trust SHA256:…` | The host key fingerprint you checked, for a new SSH host (otherwise `pkr` asks) |
| `--off`, `--on` | Turn the job off or on |

See [Sync jobs](sync.md).

### pkr snapshot

```
pkr snapshot list                       snapshot plans, other tools' snapshot schedules and snapshots
pkr snapshot show <plan>                schedule, retention, next and last run, newest snapshots
pkr snapshot create <plan> --datasets POOL/DS[,…] | --subvolumes POOL/PATH[,…] [--recursive] [--every 15min|hourly|daily [--at HH:MM]]
                        --keep KIND=N[,…] [--off] [--disable-old-schedule]
pkr snapshot set <plan> [the same flags] [--on]
pkr snapshot delete <plan>              stop the plan; its snapshots stay
pkr snapshot remove <dataset>@<snapshot>… [--confirm NAME|COUNT]
                                        delete ZFS snapshots for good, whoever made them: a review, then
                                        type the name (several: how many there are); at most 500 at a time
pkr snapshot remove --group PREFIX [--dataset DS] [--confirm COUNT]
                                        every snapshot of another tool whose name starts with PREFIX (a group
                                        from pkr snapshot list, like autosnap_); --dataset: only that dataset's
pkr snapshot run <plan> [--wait]        take the snapshot now, then prune
```

| Flag | Meaning |
|---|---|
| `--datasets A,B` | The datasets the plan covers |
| `--recursive` | Also every dataset inside them, in one snapshot (`zfs snapshot -r`) |
| `--every` | `15min`, `hourly` (default) or `daily` |
| `--at HH:MM` | The time of a daily plan |
| `--keep` | How many to keep: `frequent` (newest N of any age), `hourly`, `daily`, `weekly`, `monthly`, `yearly`, e.g. `hourly=24,daily=14,weekly=8,monthly=12` |
| `--off`, `--on` | Turn the plan off or on |
| `--disable-old-schedule` | Turn off other tools' snapshot schedules on the plan's pools (they come back when the plan is deleted) |
| `--group PREFIX` | `remove`: every snapshot of another tool whose name starts this way; never a Packrat plan's |
| `--dataset DS` | `remove --group`: only this dataset's |
| `--confirm` | `remove`: what you'd type when asked: the snapshot's name, or for several how many there are. `--yes` doesn't replace it |

`set` starts from the plan as it is and changes only the flags you give. `remove` never takes a snapshot that has a clone or a hold, or one a replication plan continues from; `--dry-run` shows its review. See [Backups](backups.md) and [Remove snapshots](backups.md#remove-snapshots).

### pkr apps

```
pkr apps                                Overview's apps, in page order: group, ID, name, where it opens, state, icon
pkr apps candidates                     running containers you can add, every published port, and which answer as web pages (http/https)
pkr apps add --container NAME [--port N] [--scheme http|https] [--name TEXT] [--group TEXT] [--description TEXT] [--icon auto|letters|ICON]
                                        add a Docker app (default port: the first the LAN can reach; name, group and description
                                        from homepage.* labels, else the service and Uncategorized)
pkr apps add NAME --url URL [--group TEXT] [--description TEXT] [--icon auto|letters|ICON]
                                        add a shortcut (group Shortcuts unless given)
pkr apps set ID [--name TEXT] [--group TEXT] [--description TEXT] [--url URL] [--port N] [--scheme http|https]
                [--icon auto|letters|ICON] [--icon-file FILE]
                                        change a tile; --url "" on a Docker app: back to its port
pkr apps remove ID                      take a tile off the Overview (a container keeps running)
pkr apps order ID ID …                  put the tiles in this order (every app, once)
pkr apps rename-group FROM TO           rename a group (to an existing name: the two merge)
```

`--icon`: `auto` (the default) matches an icon from [dashboard-icons](https://github.com/homarr-labs/dashboard-icons) by the image, a `homepage.icon` label or the name, and downloads it now; `letters` shows the initials; any other word is a dashboard-icons name. `--icon-file` uploads a PNG, JPEG, WebP or GIF up to 512 KB. The apps are Packrat's own settings (`/etc/packrat/apps.toml`), so these work in read-only mode. See [Apps on the Overview](apps.md).

```
$ sudo pkr apps
GROUP      ID              NAME            OPENS AT                     STATE     ICON
Tools      dozzle          Dozzle          http://vault-dev.local:8082  running   dozzle
Tools      whoami          Whoami          http://vault-dev.local:8081  running   initials
Shortcuts  home-assistant  Home Assistant  https://ha.home.lan:8123     shortcut  home-assistant
Shortcuts  router          Router          https://192.168.1.1          shortcut  opnsense
Shortcuts  printer         Printer         http://printer.lan           shortcut  printer
```

### pkr systems

```
pkr systems                             the systems this NAS can open (address, how it's reached, access, status, last contact),
                                        the ones that can open it (access, the most allowed, last used), and a waiting link code
pkr systems code [--watch-only]         a one-time link code for another system: it works once, for 15 minutes (5 wrong tries end it);
                                        --watch-only: a system linking with it gets watch only
pkr systems link ADDRESS --code CODE [--watch-only] [--color 1-6] [--fingerprint SHA256] [--yes]
                                        check the other system, show its fingerprint to compare, then link (asks unless --yes,
                                        or --fingerprint matches); ADDRESS: host, host:port or https://host:port (port 8484)
pkr systems set NAME [--access full|watch] [--color 1-6]
                                        change a link; more access is asked of the other system, which grants at most what it allows
pkr systems remove NAME                 remove a link, here and on the other system when it answers
pkr systems allow NAME full|watch       the most a system that can open this NAS may do (watch: at once; full: it may ask again)
pkr systems revoke NAME                 end a system's link to this NAS: its token stops working at once
pkr systems copies [NAME]               linked systems whose copies are stored here: state, newest copy, space, limit
pkr systems allow-copies NAME --pool POOL [--limit 12T|none] [--always-keep daily=7] [--dry-run] [--yes]
                                        let a linked system store its copies and its settings backup here, or change the limit
                                        and what's always kept
pkr systems stop-copies NAME            take no more copies from it; the ones here stay
pkr systems hand-over NAME --from NAME@DATE [--dry-run] [--yes]
                                        NAME was reinstalled and linked again: give it the copies the old one left here
                                        (DATE: the day the old one was linked, as pkr systems copies NAME shows)
pkr systems refuse-copies NAME          it isn't the one that sent the copies here: they stay, closed to it
pkr systems remove-copies NAME [--settings] [--confirm NAME]
                                        delete its copies here (type its name, or give it with --confirm).
                                        --settings: only the copies of its settings; its next backup starts a new set
pkr --system NAME <command> …           run any command on a linked system, through this NAS (watch-only links refuse changes)
```

The links are kept in `/etc/packrat/systems.toml` (root-only: it holds the tokens), and these work in read-only mode, except `hand-over` and the `-copies` ones that change something: those need managing mode. What a command does on a linked system, that system decides in its own mode; it logs it as `local on THIS-NAS`. See [Linked systems](systems.md).

```
$ sudo pkr systems
This NAS: vault-dev (certificate C7:91:B4:54…EB:23:1C:63)

Systems this NAS can open:
  NAME       ADDRESS              OVER  ACCESS        STATUS  LAST CONTACT
  vault-deb  192.168.122.64:8484  LAN   full control  ok      just now

Systems that can open this NAS:
  none.
```

### pkr desktop

```
pkr desktop                             the default desktop, and who has saved one (admins and share users)
pkr desktop show NAME [--share-user]    one person's desktop as they see it: where sign-in opens, home, icons, wallpaper, dock, pinned apps, their own shortcuts
pkr desktop reset NAME [--share-user]   remove their desktop and picture: they get the default desktop again
pkr desktop default set --from NAME [--share-user]
                                        make a copy of someone's saved desktop (and picture) the default; a share user's own shortcuts are left out
pkr desktop default clear               remove the default: people without their own desktop get the built-in one
```

Without `--share-user`, NAME is an admin. The default is what new accounts, people who haven't changed their desktop and anyone who resets theirs get; nobody's own desktop changes. `reset` and `default` take `--dry-run`. Desktops are kept in `/etc/packrat/desktops/`, pictures in `/var/lib/packrat/wallpapers/`, and these work in read-only mode. A desktop itself is changed on the desktop. See [The desktop](desktop.md).

```
$ sudo pkr desktop
Default desktop: set (home icons, wallpaper dots, dock bottom).

ACCOUNT  KIND        SAVED
admin    admin       2026-12-14 20:31:40
robin    share user  2026-12-14 20:27:35
```

When an admin enables the [desktop enclosure](desktop.md#the-enclosure-on-your-desktop), `sudo pkr desktop show admin` also reports its size and opacity. Change them in Desktop settings. The physical layout is shown by `pkr enclosure`.

```console
$ sudo pkr desktop show admin
admin (an admin): their own desktop.
Sign-in opens  the classic view
Home           both
Icons          Packrat's apps and Apps shortcuts; size m, in a grid
Wallpaper      theme
Dock           bottom; hide on, magnify on
Pinned         files, storage, backups, docker, control, monitor
Widgets        11
Enclosure      size 96%, opacity 88%
```

### pkr enclosure

```
pkr enclosure                           every bay with the disk in it, then the disks in no bay
pkr enclosure set FILE                  save the layout from a TOML file (- for standard input), replacing the one there
pkr enclosure models                    the known cases, each with its bays as a layout to start from
pkr enclosure set --model ID            save a known case's layout, every bay empty, replacing the one there
pkr enclosure clear                     remove the layout
pkr enclosure rack [--units N] MODULE…  build a 10-inch rack from its modules, top to bottom, replacing the layout there
pkr enclosure rack modules              what a rack is built of: each module, its height, its bays and what it takes
```

The enclosure is where each disk sits: groups of bays (Front, M.2, a shelf), each bay with one disk or none. It's drawn once, under Storage › Disks or with `set`, and kept in `/etc/packrat/enclosure.toml`. A disk is named by its `/dev/disk/by-id/…` path (`pkr disk show <disk>` prints it), never by `sdX`, so it stays in its bay when device names change. A bay whose disk isn't in the NAS now shows as `missing`; a bay with no disk as `empty`. `set`, `clear` and `rack` take `--dry-run`, and all of them work in read-only mode: nothing on a disk changes.

The file `set` reads has the same shape as `enclosure.toml`: a `name`, an optional `model` (below), then up to 12 `[[group]]` tables with a `label` and `columns` (bays to a row, 1 to 24), each with 1 to 64 `[[group.slot]]` tables with a `label` and a `disk` (`""` for an empty bay). A disk can be in one bay only.

```
$ cat bays.toml
name = "A layout of my own"

[[group]]
label = "Front"
columns = 4

  [[group.slot]]
  label = "Bay 1"
  disk = "/dev/disk/by-id/wwn-0x5000dec0de000011"

  [[group.slot]]
  label = "Bay 2"
  disk = "/dev/disk/by-id/wwn-0x5000dec0de000099"

  [[group.slot]]
  label = "Bay 3"
  disk = ""

$ sudo pkr enclosure set bays.toml
Saved the enclosure: 3 bays in 1 groups, 2 with a disk.

$ sudo pkr enclosure
A layout of my own

Front
BAY    DISK                    MODEL          SIZE     USED FOR
Bay 1  sda                     QEMU HARDDISK  8.0 GiB  NASPool · mirror
Bay 2  wwn-0x5000dec0de000099  -              -        missing
Bay 3  -                       -              -        empty

In no bay
DISK  MODEL          SIZE      USED FOR
vda   -              20.0 GiB  system
sdq   QEMU HARDDISK  8.0 GiB   unused
```

`pkr enclosure models` lists the cases Packrat knows, and `pkr enclosure set --model ID` saves one's layout with every bay empty. After that, say which disk sits in each bay under Storage › Disks (**Edit enclosure**), or by saving a file with `pkr enclosure set FILE`. `set` takes a FILE or `--model`, not both. A case's groups and bay names are a starting point: change them like any layout.

```
$ pkr enclosure models
ID                    CASE                         BAYS
dell-r620-8           Dell R620, 8 bays            2.5-inch bays: 8
dell-r620-10          Dell R620, 10 bays           2.5-inch bays: 10
dell-r720-8           Dell R720, 8 bays            3.5-inch bays: 8
dell-r720-16          Dell R720, 16 bays           2.5-inch bays: 16
dell-r720xd-12        Dell R720xd, 12 bays         3.5-inch bays: 12, 2.5-inch at the back: 2
dell-r720xd-24        Dell R720xd, 24 bays         2.5-inch bays: 24, 2.5-inch at the back: 2
dell-r730xd-12        Dell R730xd, 12 bays         3.5-inch bays: 12, 2.5-inch at the back: 2
dell-r730xd-24        Dell R730xd, 24 bays         2.5-inch bays: 24, 2.5-inch at the back: 2
dell-r740xd-12        Dell R740xd, 12 bays         3.5-inch bays: 12, Middle tray: 4, Back: 2
dell-r740xd-24        Dell R740xd, 24 bays         2.5-inch bays: 24, 2.5-inch middle tray: 4, 2.5-inch at the back: 4
fractal-node-304      Fractal Design Node 304      3.5-inch bays: 6
fractal-node-804      Fractal Design Node 804      Front cage: 4, Rear cage: 4, On the floor: 2, 2.5-inch: 2
inter-tech-4u-4424    Inter-Tech 4U-4424           Hot-swap bays: 24, 2.5-inch: 2
jonsbo-n1             Jonsbo N1                    3.5-inch bays: 5, 2.5-inch: 1
jonsbo-n2             Jonsbo N2                    3.5-inch bays: 5, 2.5-inch: 1
jonsbo-n3             Jonsbo N3                    3.5-inch bays: 8, 2.5-inch: 1
jonsbo-n4             Jonsbo N4                    Hot-swap bays: 4, Bays: 2, 2.5-inch: 2
jonsbo-n5             Jonsbo N5                    Backplane of 8: 8, Backplane of 4: 4, 2.5-inch: 4
jonsbo-n6             Jonsbo N6                    Bays: 9
netapp-ds4246         NetApp DS4243, DS4246        3.5-inch bays: 24
silverstone-cs380     SilverStone CS380            Hot-swap bays: 8
silverstone-cs381     SilverStone CS381            Left cage: 4, Right cage: 4, 2.5-inch: 4
silverstone-cs382     SilverStone CS382            Hot-swap bays: 8
silverstone-ds380     SilverStone DS380            Hot-swap bays: 8, 2.5-inch: 4
silverstone-rm43-320  SilverStone RM43-320-RS      Hot-swap bays: 20, 2.5-inch: 2
supermicro-sc216      Supermicro SC216             2.5-inch bays: 24
supermicro-sc826      Supermicro SC826             3.5-inch bays: 12
supermicro-sc846      Supermicro SC846             3.5-inch bays: 24
supermicro-sc847      Supermicro SC847, 36 bays    Front bays: 24, Back bays: 12
ugreen-dh2300         UGREEN NASync DH2300         Bays: 2
ugreen-dh4300-plus    UGREEN NASync DH4300 Plus    Bays: 4
ugreen-dxp2800        UGREEN NASync DXP2800        3.5-inch bays: 2, M.2: 2
ugreen-dxp2800-gt     UGREEN NASync DXP2800 GT     3.5-inch bays: 2, M.2: 2
ugreen-dxp4800-plus   UGREEN NASync DXP4800 Plus   3.5-inch bays: 4, M.2: 2
ugreen-dxp4800-pro    UGREEN NASync DXP4800 Pro    3.5-inch bays: 4, M.2: 2
ugreen-dxp4800-gt     UGREEN NASync DXP4800 GT     3.5-inch bays: 4, M.2: 2
ugreen-dxp6800-ultra  UGREEN NASync DXP6800 Ultra  3.5-inch bays: 6, M.2: 2
ugreen-dxp8800-plus   UGREEN NASync DXP8800 Plus   3.5-inch bays: 8, M.2: 2
ugreen-dxp8800-ultra  UGREEN NASync DXP8800 Ultra  3.5-inch bays: 8, M.2: 2
ugreen-idx6011        UGREEN iDX6011               3.5-inch bays: 6, M.2: 2
ugreen-idx6011-pro    UGREEN iDX6011 Pro           3.5-inch bays: 6, M.2: 2
ugreen-dxp480t-plus   UGREEN NASync DXP480T Plus   M.2: 4

Save one with: pkr enclosure set --model ID   (every bay empty; then say which disk sits where under Storage › Disks)

$ sudo pkr enclosure set --model jonsbo-n5
Saved the enclosure: Jonsbo N5, 16 bays in 3 groups, every bay empty.
```

A layout saved from a case says which case it is: `model = "jonsbo-n5"` at the top of `enclosure.toml`. Storage › Disks draws a known case as the case looks, each disk in its real bay; see [A case drawn as the case](disks.md#a-case-drawn-as-the-case). A file you write may carry `model` too, as long as it has the case's groups, each with the case's number of bays; the labels and disks are yours. Otherwise `set` refuses it:

```
$ sudo pkr enclosure set bays.toml
pkr: bays.toml: enclosure: this layout doesn't have the bays of the Jonsbo N5 (Backplane of 8: 8, Backplane of 4: 4, 2.5-inch: 4): leave model out for a layout of your own
```

#### A 10-inch rack

`pkr enclosure rack` builds a 10-inch rack you put together yourself (see [A 10-inch rack you build](disks.md#a-10-inch-rack-you-build)): its modules from the top, each one word. `--units` is the rack's height, 1 to 12; left out, it's what the modules take. U the modules leave free are at the bottom.

```
$ pkr enclosure rack modules
MODULE  NAME                             HEIGHT  BAYS   TAKES
ssd4    4 × 2.5-inch hot-swap            1U      4      -
combo1  2 × 2.5 + 1 × 3.5-inch hot-swap  1U      3      :mirrored
ssd10   10 × 2.5-inch hot-swap           2U      10     =BAYS (10, 9, 6)
combo2  5 × 2.5 + 3 × 3.5-inch hot-swap  2U      8      :mirrored
psu     ATX power supply + 2 × 2.5-inch  2U      2      :mirrored
hdd8    8 × 3.5-inch hot-swap            3U      8      -
itx     Mini-ITX shelf                   2U      0      -
vent    Vented blank                     1U      0      -
plate   Blank plate                      1U      0      =TEXT
custom  Custom module                    1-4U    yours  =HEIGHT,GROUP… (custom=2U,5x2.5:standing:1r,2x3.5:flat:2r)

Build one with: pkr enclosure rack --units 6 itx vent ssd4 ssd4 plate=NASSD   (modules from the top)
```

A module is its name, and what it takes from the TAKES column:

- `combo2:mirrored`: the module with its sides swapped.
- `plate=NASSD`: what a blank plate says (up to 24 characters; quote it if it has spaces).
- `ssd10=9`: the bays of a module printed in several sizes.
- `custom=2U,5x2.5:standing:1r,2x3.5:flat:2r`: a custom module, its height (1U to 4U), then up to four groups of bays from the left, each `COUNTxSIZE`, then `:flat` (the default) or `:standing`, then its rows (`2r`, 1 if left out). A custom module has up to 24 bays.

The rack is laid out by the NAS, which names its bays: 3.5-inch bays are `Bay 1`, `Bay 2`…, 2.5-inch ones `SSD 1`, `SSD 2`…, left to right and top to bottom in each module, the top module first. Each module with bays is a group, named after the U it takes. A module keeps the disks of the first module of its kind, with as many bays, in the rack saved before, wherever it moved; other bays start empty, and a disk left with no bay is named:

```
$ sudo pkr enclosure rack --units 6 itx vent ssd4 ssd4 plate=NASSD
Saved the enclosure: 10-inch rack, 6U: 8 bays in 2 modules, 0 with a disk.
Say which disk sits in each bay under Storage › Disks › Edit enclosure, or with pkr enclosure set FILE.
```

Once each bay's disk is set, `pkr enclosure` lists the rack's modules, then each module's bays:

```
$ sudo pkr enclosure
10-inch rack, 6U

UNITS  MODULE
U6–5   Mini-ITX shelf
U4     Vented blank
U3     4 × 2.5-inch hot-swap
U2     4 × 2.5-inch hot-swap
U1     Blank plate: "NASSD"

U3 · 4 × 2.5-inch hot-swap
BAY    DISK  MODEL          SIZE     USED FOR
SSD 1  sda   QEMU HARDDISK  4.0 GiB  mediaPool · data
SSD 2  sdb   QEMU HARDDISK  8.0 GiB  mediaPool · parity
SSD 3  sdc   QEMU HARDDISK  4.0 GiB  mediaPool · data
SSD 4  sdd   QEMU HARDDISK  4.0 GiB  mediaPool · data

U2 · 4 × 2.5-inch hot-swap
BAY    DISK  MODEL          SIZE     USED FOR
SSD 5  sde   QEMU HARDDISK  4.0 GiB  mediaPool · data
…
```

Dropping the second hot-swap module and adding a custom one:

```
$ sudo pkr enclosure rack --dry-run ssd4 custom=2U,5x2.5:standing:1r,2x3.5:flat:2r
Would save the enclosure (10-inch rack, 3U: 11 bays in 2 modules, 4 with a disk (kept from the rack before)) in /etc/packrat/enclosure.toml, replacing the one there.
In no bay now: sde, sdf, sdg, sdh
Say which disk sits in each bay under Storage › Disks › Edit enclosure, or with pkr enclosure set FILE.

$ sudo pkr enclosure rack --units 2 hdd8
pkr: enclosure: the modules take 3U, more than the rack's 2U
```

In `enclosure.toml` a rack is a `[rack]` table with `units` and its `[[rack.module]]` tables from the top (`kind`, and `text`, `mirror`, `bays`, or a custom module's `units` and `[[rack.module.group]]` tables with `bays`, `size`, `standing` and `rows`), beside the groups holding the disks. A file `pkr enclosure set` reads may carry a rack too, as long as its groups have the rack's bays; `pkr enclosure rack` is the easier way to change one.

### pkr docker and pkr stack

```
pkr docker                              the engine and every Compose stack, managed or found
pkr docker start                        start the Docker engine (and at boot) when it isn't running
pkr docker images | volumes | networks  what's on the engine, what uses each, the space it takes
pkr docker image rm <id>                remove an image nothing uses (the 12-character ID is enough)
pkr docker image prune [--all]          remove untagged images; --all: every image nothing uses
pkr docker volume rm <name> [--confirm <name>]   remove a volume no container or stack uses, and its data (asks you to type the name)
pkr docker network rm <name> | network prune     remove an unused network; every unused one (Docker's own stay)
pkr docker builder prune                clear the build cache
pkr stack show <name>                   containers with CPU and memory, storage and where it lives, devices, warnings, and Open: its web addresses
pkr stack logs <stack> [<service>…]     the last lines a service wrote; without a service, of every container in the stack, in time order
pkr stack logs <stack/service> <stack/>…   the same for containers of several stacks (stack/: the whole stack)
pkr stack check                         ask the registries now whether the managed stacks have newer images; nothing is downloaded
pkr stack check daily on|off            turn the daily check, with its notification, on or off
pkr stack adopt <name>                  manage a stack where it is (nothing runs, its files stay)
pkr stack adopt --dir DIR [name]        the same for a stack Packrat didn't find, by its folder
pkr stack edit <name> --file FILE [--redeploy]   replace a managed stack's first compose file (FILE, or - for stdin), after a check and review;
                                        the version before is kept in /etc/packrat/backup; --redeploy: docker compose up -d
pkr stack edit <name> --env FILE [--redeploy]   the same for its .env (FILE, or - for stdin); the review names what changes, never the values
pkr stack env <name> [--values]         the names of the variables in a managed stack's .env; --values: the file itself, passwords too
pkr stack create <name> --dir DIR --file compose.yaml [--env FILE]
                 [--new-dataset POOL/PATH | --new-subvolume POOL/PATH] [--open-port --port N]
                                        a new stack in a folder on a pool or a single disk: checked, recorded as managed, started
pkr stack create <name> --template dockge|dockhand --dir DIR [--port N] [--stacks-dir DIR] [--open-port] [...]
                                        a Docker manager (Dockge, Dockhand) as a stack
pkr stack move <name> --dir DIR [--new-dataset POOL/PATH | --new-subvolume POOL/PATH] [--wait]
                                        copy a managed stack's folder to a pool or a single disk and start it there; the old folder stays
pkr stack move <dockge> --stacks-folder --dir DIR [...]
                                        the whole folder where Dockge keeps its stacks, and Dockge's own setting
pkr stack delete-old <name> [--confirm <name>] [--wait]
                                        delete the folder a moved stack came from (asks you to type the name)
pkr stack delete <name> [--folder] [--volumes] [--confirm <name>] [--wait]
                                        remove a managed stack's containers and network, and forget it (asks you to type the name)
pkr stack unmanage <name>               stop managing it; it keeps running
                                        for delete and unmanage, remove the stack from backup plans first
pkr stack start|stop|restart <name>     docker compose up -d / stop / restart
pkr stack up <name> [--recreate]        redeploy it: apply its compose file and .env as they are now, without looking for newer images (Redeploy on the Docker page)
pkr stack redeploy <name> [--wait]      update it, as a job: docker compose pull, a snapshot if its folder is a dataset or subvolume
                                        of its own, up -d, then two minutes of watching (Update stack on the Docker page)
pkr stack update <name>… [--wait]       update these, one after the other; one that doesn't come up doesn't stop the rest
pkr stack update --all [--wait]         update every running stack with a newer image
pkr stack auto-update <name> on|off     update it by itself in the maintenance window, or not (off unless turned on)
pkr stack rollback <name> [--wait]      go back to the images from before the last update (the program, not its data)
```

| Flag | Meaning |
|---|---|
| `--dir DIR` | `stack adopt`: the folder with the stack's compose file; `stack create`, `stack move`: the stack's new folder (new or empty, on a pool or a single disk; an empty dataset's own folder too) |
| `--file FILE` | `stack create`: the compose file to use (`-` reads it from stdin); written as `<dir>/compose.yaml`; `stack edit`: the new compose file |
| `--env FILE` | `stack create`: a `.env` to put beside it (root only); `stack edit`: the stack's new `.env` (`-` reads it from stdin) |
| `--values` | `stack env`: the file itself, with its values |
| `--redeploy` | `stack edit`: `docker compose up -d` after saving |
| `--recreate` | `stack up`: make every container again, also those whose settings didn't change (`--force-recreate`) |
| `--new-dataset POOL/PATH` | `stack create`, `stack move`: make a new ZFS dataset for the stack (tuned for apps), in the pool or in any dataset (`tank/docker/notes`); `--dir` must be in it |
| `--new-subvolume POOL/PATH` | `stack create`, `stack move`: make a new Btrfs subvolume (`fastPool/apps/jellyfin`); `--dir` must be in it |
| `--template dockge\|dockhand` | `stack create`: a Docker manager instead of a file |
| `--port N` | `stack create --template`: its web port (default 5001 for Dockge, 3000 for Dockhand) |
| `--stacks-dir DIR` | `stack create --template dockge`: where Dockge keeps its stacks, on a pool or a single disk |
| `--open-port` | `stack create`: open the web port in firewalld (with `--template`, or with `--port` for a file) |
| `--stacks-folder` | `stack move`: `<name>` is Dockge; its whole stacks folder moves, with the stacks in it |
| `--folder` | `stack delete`: its own folder too, with everything in it. A folder that is a ZFS dataset of its own is destroyed, with its snapshots ([Delete a stack](docker.md#delete-a-stack)) |
| `--volumes` | `stack delete`: its Docker volumes too |
| `--confirm <name>` | `stack delete`, `stack delete-old`: the name, given here instead of typed (for scripts, with `--yes`; `--yes` alone isn't enough) |
| `--wait` | `stack move`, `stack delete`, `stack delete-old`: follow the job until it ends |
| `--tail N` | `stack logs`: how many lines (default 200, at most 5000; of several containers, of each: default 100) |
| `--level error\|warning` | `stack logs`: only errors, or warnings and errors. Lines that don't say their level are left out, and it says of which containers |
| `--search TEXT` | `stack logs`: only lines with this text, upper or lower case |
| `--since`, `--until` | `stack logs`: a time in the NAS's time zone (`"2026-12-28 14:30"`), or how long ago (`90m`, `24h`, `7d`); `--since start`: since each container's last start |
| `--follow` | `stack logs`: keep showing new lines until Ctrl+C, honoring `--since` on every read. Incompatible with `--until` |
| `--json` | `stack logs`: as the API returns it, oldest first, with each line's level and a JSON line's fields; with `--follow`, a line of JSON for each |

`start`, `stop`, `restart` and `redeploy` need an adopted stack and managing mode, and show their commands first. `create` shows its check and plan first too. `move`, `delete` and `delete-old` run as jobs, which check again as they start that everything is as reviewed. `delete-old` needs no name when the old folder is gone already: Packrat only forgets it. If a moved stack doesn't start, the job puts it back ([Move a stack to a pool](docker.md#move-a-stack-to-a-pool)). See [Docker](docker.md).

```console
$ sudo pkr stack create whoami2 --dir /NASPool/apps/whoami2 --new-dataset NASPool/apps/whoami2 --file compose.yaml
New stack whoami2

What Packrat will run:
  zfs create -o compression=lz4 -o recordsize=16K -o atime=off -o logbias=throughput -o xattr=sa -o acltype=posixacl NASPool/apps/whoami2   (a new dataset for the stack, tuned for apps)
  ~ /NASPool/apps/whoami2/compose.yaml   (new, as reviewed)
  ~ /etc/packrat/stacks.toml   (+ whoami2, managed by Packrat)
  docker compose -p whoami2 -f /NASPool/apps/whoami2/compose.yaml up -d

Checked with docker compose config:
  web            traefik/whoami  8099→80
  web            /NASPool/apps/whoami2/data → /data   NASPool/apps/whoami2 · ZFS dataset (new)

Note: Packrat manages it from the start: start, stop, restart and update it from the Docker page. Its files stay in /NASPool/apps/whoami2.

Apply this plan? [y/N] y

  $ zfs create -o compression=lz4 -o recordsize=16K -o atime=off -o logbias=throughput -o xattr=sa -o acltype=posixacl NASPool/apps/whoami2
  ~ /NASPool/apps/whoami2/compose.yaml
  ~ /etc/packrat/stacks.toml
  $ docker compose -p whoami2 -f /NASPool/apps/whoami2/compose.yaml up -d

Done.
```

```console
$ pkr docker
Docker 29.10.1 · Compose 5.8.1 · data root /var/lib/docker · 3 stacks · 2 containers

STACK   STATE                     PACKRAT  IMAGES       FOLDER
dozzle  running (1 of 1 running)  managed  up to date   /NASPool/apps/dockge/stacks/dozzle
media   no containers             found    -            /NASPool/apps/dockge/stacks/media
whoami  running (1 of 1 running)  managed  newer image  /NASPool/apps/dockge/stacks/whoami

1 stack has newer images (checked 25 Dec 09:12). Check now: pkr stack check
```

### pkr net

```
pkr net                                 ports and bonds: link, IPv4 (DHCP or static), addresses, MTU,
                                        default route; gateway and DNS; a change waiting to be kept
pkr net set <port> [--dhcp | --static ADDRESS/PREFIX [--gateway GW]] [--dns A,B] [--search DOMAIN] [--mtu N|auto]
pkr net bond <bondN> --ports P1,P2[,…] [--mode lacp|active-backup|balance-alb] (--dhcp | --static ADDRESS/PREFIX [--gateway GW]) [--dns A,B] [--mtu N]
pkr net unbond <bondN>                  delete the bond; its ports get their own profiles back
pkr net vlan <port> --id N (--dhcp | --static ADDRESS/PREFIX [--gateway GW]) [--dns A,B] [--mtu N]
                                        a VLAN (1-4094) on a port or bond, named <port>.<N>
pkr net unvlan <port.N>                 delete the VLAN; its port isn't touched
pkr net move [--static PORT,…]          Debian: move the network from ifupdown or netplan to NetworkManager
                                        (2-minute restore unless kept; --static keeps a DHCP port's address)
pkr net clients                         who is connected now: SMB, NFS and SSH clients, users, SMB shares
pkr net confirm [code]                  keep the change that's waiting (the code pkr or the web UI showed;
                                        without it, as root on the NAS or a logged-in user)
pkr net undo                            put the old settings back now
```

| Flag | Meaning |
|---|---|
| `--dhcp` / `--static ADDRESS/PREFIX` | How the port or bond gets its IPv4 address (`192.168.1.20/24`) |
| `--gateway GW` | The gateway, with `--static` (`none` for none) |
| `--dns A,B` | DNS servers; with DHCP they replace DHCP's (`dhcp`: use DHCP's) |
| `--search DOMAIN` | Search domains, comma-separated (`none` for none) |
| `--mtu N` | 576 to 9216, or `auto` |
| `--ports P1,P2` | `net bond`: the Ethernet ports (at least two, not in a bond) |
| `--id N` | `net vlan`: the VLAN ID (1 to 4094), as set on the switch |
| `--mode` | `net bond`: `lacp` (802.3ad, the default; needs a LACP group on the switch), `active-backup` or `balance-alb` |

`set` starts from the port's settings and changes only what you pass. Every change shows its plan and asks first (`--dry-run` stops there, `--yes` skips the question), then applies with a 60-second rollback: type `keep` to keep it; anything else, or no answer, puts the old settings back. With `--yes --json` nothing is kept unless you run `pkr net confirm <code>` within 60 seconds. Needs managing mode and NetworkManager. See [Network](network.md).


```console
$ pkr net clients
PROTOCOL  CLIENT         NAME  USERS    SHARES
SMB       192.168.122.1  -     robin    media
SSH       192.168.122.1  -     packrat  -
```

### pkr wireguard

```
pkr wireguard                           the server: endpoint, VPN network, devices and when they last connected
pkr wireguard setup --endpoint NAME [--port N] [--network CIDR] [--reach-lan NETS]
                                        set it up (wg0.conf, then a job); --reach-lan: devices reach the LAN too
pkr wireguard peer add NAME [--out FILE]
                                        add a device; its config (with its private key) is printed once,
                                        or written to FILE, readable by you only
pkr wireguard peer remove NAME          remove a device
pkr wireguard remove                    stop the server, delete its config and key
                                        each: [--dry-run] [--yes]; setup: [--wait]

pkr wireguard connections               connections to other sites: interface, other side, networks, state,
                                        last handshake
pkr wireguard install [--wait]          install wireguard-tools, as a job (the server's setup does it too)
pkr wireguard connect NAME --conf FILE  connect with the config the other site made for this NAS (- for
                                        stdin); split tunnel only; up with a 60-second rollback
pkr wireguard keep NAME                 stop the rollback and enable the connection at boot
pkr wireguard undo NAME                 take it down now, before it's kept (one never kept is removed)
pkr wireguard disconnect NAME           take it down, now and at boot; its config stays
pkr wireguard reconnect NAME            recheck the file and networks, then connect with rollback
pkr wireguard remove-connection NAME    take it down and delete its config
                                        each: [--dry-run] [--yes]
```

See [Remote access: WireGuard](network.md#remote-access-wireguard) and [Remote access: connect to another site](network.md#remote-access-connect-to-another-site).

### pkr ddns

```
pkr ddns                                the name, the address it points at, the last check and any problem
pkr ddns set --provider duckdns|cloudflare|url --name NAME
                                        set it up and update now; asks for the token (or the update URL)
pkr ddns update                         check and update now
pkr ddns off                            turn it off and remove the token
```

See [Dynamic DNS](network.md#dynamic-dns).

### pkr proxy

```
pkr proxy                               on or off, who holds ports 80 and 443, the names and their certificates
pkr proxy on [--wait]                   turn it on, as a job: installs Caddy, writes its Caddyfile, starts it;
                                        refused while another program holds port 80 or 443
pkr proxy off                           stop Caddy and close 80 and 443 (the names are kept)
pkr proxy add NAME --to HOST:PORT [--home|--by-dns]
                                        serve NAME from an app (https://HOST:PORT for an app serving HTTPS);
                                        --home: Caddy's own certificate instead of Let's Encrypt;
                                        --by-dns: Let's Encrypt, proved with a DNS record (no open ports)
pkr proxy set NAME [--to HOST:PORT] [--public|--home|--by-dns]
                                        change where a name goes, or its certificate (what's left out stays)
pkr proxy add|set NAME … --signin WHO   ask for a sign-in before the app opens. WHO: group:NAME and email
                                        addresses, with commas between them, or anyone (who can sign in)
      [--tell-user] [--user-header H]   tell the app who signed in; H: the header for the username
                                        (Remote-User if not given)
      [--skip-paths PATHS]              paths that need no sign-in, with commas (/api/webhook/*)
pkr proxy set NAME --no-signin          stop asking for a sign-in
pkr proxy remove NAME                   stop serving a name
pkr proxy signin                        how signing in is set up, and the callback addresses for the provider
pkr proxy signin set URL --client-id ID [--app-client ID|none] [--lasts 24h…30d]
                 [--provider pocket-id|oidc] [--api-key|--no-api-key] [--wait]
                                        set it up or change it, as a job (asks for the client's secret; empty
                                        keeps the saved one); --lasts: how long a sign-in lasts (24h);
                                        --provider oidc: another OpenID Connect provider;
                                        --app-client: a phone app's own client at the provider, whose
                                        tokens count as a sign-in (none: no longer);
                                        --api-key: also ask for a Pocket ID API key, to list groups and people
pkr proxy signin people                 Pocket ID's groups and people (needs the API key)
pkr proxy signin off                    take it away; refused while a name asks for a sign-in
pkr proxy dns cloudflare|duckdns [--same-as-ddns]
                                        the DNS provider that proves names (asks for its token;
                                        --same-as-ddns: use Dynamic DNS's)
pkr proxy dns off                       stop proving names with DNS and remove the token
pkr proxy renew NAME                    get a name's certificate (proved with DNS) now, even after a failure
pkr proxy root [--out FILE]             Caddy's root certificate, for devices to trust the home-only names
                                        on, off, add, set, remove, signin set, signin off: [--dry-run] [--yes]
```

`--signin` replaces the name's whole rule: give the groups, people, `--tell-user` and `--skip-paths` it should have.

See [Reverse proxy](network.md#reverse-proxy) and [Sign-in in front of apps](network.md#sign-in-in-front-of-apps).

### pkr tailscale

```
pkr tailscale                           connected or not, its addresses, name, tailnet, devices online,
                                        and each device on the tailnet: online or last seen, direct or relay
pkr tailscale setup                     install it (Tailscale's repository, the package, tailscaled) as a job
pkr tailscale up [--login-server URL] [--auth-key]
                                        join the tailnet: prints the sign-in link and waits; --auth-key asks
                                        for a key instead; --login-server for your own Headscale
pkr tailscale share [--routes NETWORK,…|none] [--exit-node[=false]]
                                        share networks with the tailnet, or offer the NAS as an exit node;
                                        what you leave out stays as it is
pkr tailscale share --off               stop sharing both
pkr tailscale down                      disconnect (stays signed in)
pkr tailscale remove                    sign out and remove it, as a job
                                        each: [--dry-run] [--yes]; setup and remove: [--wait]
```

See [Remote access: Tailscale](network.md#remote-access-tailscale). CONNECTION is `direct` and the address it talks to, `relay` and a Tailscale relay region, or `idle` (no traffic lately, so no path is picked yet); OFFERS lists an exit node and the networks a device routes. `Shares` is what this NAS offers: `active`, or `waiting for approval` in Tailscale's admin console or Headscale, or `not confirmed` when Headscale may have approved it without telling the NAS ([how](network.md#share-your-network-or-be-an-exit-node)).

```console
$ pkr tailscale
Tailscale       connected
Address         100.64.0.1
Name            vault-dev.tail.test
Tailnet         nas
Devices online  1 of 2
Shares          192.168.1.0/24 (active), exit node (waiting for approval)
Version         1.106.5

DEVICE        OS     ADDRESS     STATUS             CONNECTION                 OFFERS
laptop        linux  100.64.0.3  online             direct 192.168.1.40:41642  -
cabin-router  linux  100.64.0.4  seen 10 Dec 18:04  -                          exit node, 192.168.50.0/24
```

### pkr zerotier

```
pkr zerotier                            online or not, its node ID, port and version, and each network:
                                        status (connected, waiting for approval …), addresses, routes, DNS
pkr zerotier peers                      the peers it talks to: direct (and the address) or relay, latency
pkr zerotier setup [--join ID]          install it (ZeroTier's repository, zerotier-one) as a job; with --join
                                        and --wait, then join that network once the job is done (not if canceled or failed)
pkr zerotier join ID                    join a network (16 characters); approve the NAS in its controller
pkr zerotier set ID                     change a joined network's settings (what's left out stays)
pkr zerotier leave ID                   leave a network
pkr zerotier remove                     leave every network and remove it, as a job
                                        setup, join, set: [--use-routes on|off] [--use-dns on|off]
                                        each: [--dry-run] [--yes]; setup and remove: [--wait]
```

See [Remote access: ZeroTier](network.md#remote-access-zerotier). `--use-routes` (on by default) uses the routes the network's controller hands out, never global or default ones; `--use-dns` (off by default) uses its DNS servers. A network ID is 16 characters, 0-9 and a-f. On EL10, setup uses ZeroTier's EL9 packages (it has none for EL10 yet). Without `--wait`, `setup --join ID` returns once installing has started and prints the join to run afterwards, with the `--use-routes` and `--use-dns` you chose. With `--json --yes`, setup and remove print one JSON object: the job (as it ended, with `--wait`) and, after a join, ZeroTier's state as `status`.

```console
$ pkr zerotier
ZeroTier  online
Node ID   6e515186fb
Port      9993/udp
Version   1.16.2

NETWORK           NAME       STATUS     ADDRESSES        INTERFACE   ROUTES                                           DNS
6e515186fb1ff4de  home-mesh  connected  10.147.17.28/24  zt5cve44rf  10.147.17.0/24, 192.168.50.0/24 via 10.147.17.1  not used
$ pkr zerotier join 1c33c1ced0a8b2f4 --dry-run
What Packrat will run:
  zerotier-cli join 1c33c1ced0a8b2f4
  zerotier-cli set 1c33c1ced0a8b2f4 allowManaged=1
  zerotier-cli set 1c33c1ced0a8b2f4 allowDNS=0
  zerotier-cli set 1c33c1ced0a8b2f4 allowGlobal=0
  zerotier-cli set 1c33c1ced0a8b2f4 allowDefault=0

Note: Then approve this NAS (node 6e515186fb) in the network's controller: ZeroTier Central, or your own. Until then it waits for approval.

Note: The network's routes are used, to reach networks behind it; global and default routes never are.

(dry run: nothing was changed)
```

### pkr netbird

```
pkr netbird                             connected or not, the management server, its address, name,
                                        interface and port, signal and relays, DNS, routes, and the peers
pkr netbird peers                       the peers: connected or idle, direct (and where) or relayed, latency
pkr netbird setup                       install it (NetBird's repository, the package and its service) as a job
pkr netbird up                          connect: prints the sign-in link and waits until you've signed in
                                        [--management-url URL] [--setup-key] [--use-routes on|off] [--use-dns on|off]
pkr netbird down                        disconnect (stays signed in)
pkr netbird remove                      deregister the peer and remove NetBird, as a job
                                        each: [--dry-run] [--yes]; setup and remove: [--wait]
```

See [Remote access: NetBird](network.md#remote-access-netbird). `--management-url` is your own management server (`https://…`); left out, NetBird keeps the one it has (NetBird's cloud the first time). `--setup-key` asks for a setup key (from **Setup Keys** in the NetBird dashboard) and signs in with it instead of a link; the key goes to `netbird` on standard input and isn't kept. `--use-routes` (on by default) uses the networks other peers route; `--use-dns` (off by default) lets NetBird manage the NAS's DNS. Both settings apply on every reconnect. If no link or connection arrives in 30 seconds, Packrat cancels the attempt. A sign-in link works for 15 minutes; `pkr netbird` shows it while it waits, and `pkr netbird up` again makes a new one. With `--json --yes`, setup and remove print one JSON object: the job (as it ended, with `--wait`).

```console
$ pkr netbird
NetBird            connected
Management         http://192.168.122.213:8090
Address            100.75.142.217/16 fd20:6ba9:54c2:a8b2:f982:8182:89ef:6486/64
Name               vault-dev.netbird.selfhosted
Interface          wt0, port 48824
Signal and relays  connected · 2 of 2 relays
Peers connected    1 of 1
DNS                the NAS's own
Routes in use      -
Version            0.85.1

PEER    ADDRESS         STATUS     CONNECTION               LATENCY  ROUTES
laptop  100.75.179.239  connected  direct 172.17.0.4:51820  0.1 ms   -
$ pkr netbird down --dry-run
What Packrat will run:
  netbird down

Note: Disconnects from the NetBird network; the NAS stays signed in, so connecting again needs no new sign-in. Peers that reach it over NetBird lose it until then.

(dry run: nothing was changed)
```


### pkr beszel

```
pkr beszel                              the agent: connected or why not, the hub, the pools it reports
pkr beszel log                          its log (the last 200 lines of packrat-beszel-agent.service)
pkr beszel connect --hub URL            report to a Beszel hub: asks for the hub's public key and the
                                        system's token; [--containers] shows containers too; downloads
                                        the agent from GitHub as a job when it isn't installed
pkr beszel take-over                    run an agent set up outside Packrat as Packrat's own, as the
                                        same system in Beszel; [--containers] shows containers
pkr beszel containers on|off            show containers in Beszel (gives the agent Docker's socket)
pkr beszel update                       install the agent this Packrat brings, as a job
pkr beszel restart                      restart it
pkr beszel remove                       stop and remove it, with its key, token and fingerprint
                                        each change: [--dry-run] [--yes]; connect, take-over and update:
                                        [--wait]
```

See [The Beszel agent](beszel.md). `--hub` is the hub's address (`http://localhost:8090` for a hub in Docker on this NAS); left out, it's the one set up now. The public key and the token come from **Add system** in Beszel and are asked for, never taken on the command line; Enter keeps the saved one for the same hub. Without `--containers`, `connect` leaves containers as they are (off at first).

```console
$ pkr beszel
Beszel agent  connected since Dec 26 08:29
Hub           http://localhost:8090
Containers    not shown
Runs as       packrat-beszel-agent.service
Agent         0.21.2

POOL       PATH
NASPool    /NASPool
mediaPool  /mnt/media
fastPool   /mnt/fast
$ pkr beszel restart --dry-run
What Packrat will do:
  systemctl daemon-reload
  systemctl restart packrat-beszel-agent.service

Note: The agent connects again to localhost:8090 within a few seconds.

(dry run: nothing was changed)
```

### pkr pangolin

```
pkr pangolin                            the site: Newt and its tunnel (up, or down since when and why),
                                        the endpoint, Newt's version; with an API key, the site and its resources
pkr pangolin resources                  what this site publishes: ID, public name, where it goes, sign-in
pkr pangolin log                        Newt's log (the last 200 lines of packrat-newt.service, or of
                                        the Newt service set up outside Packrat)
pkr pangolin connect                    connect to a site: [--endpoint URL --newt-id ID] (asks for the secret),
                                        or, without them, asks for the newt command the dashboard shows;
                                        downloads Newt from GitHub as a job when it isn't installed
pkr pangolin take-over                  run the site of a Newt set up outside Packrat as packrat-newt.service:
                                        its values copied, that service stopped and off at boot (its files stay)
pkr pangolin update                     install the Newt this Packrat brings, as a job
pkr pangolin restart                    restart Newt
pkr pangolin disconnect                 stop and remove Newt, the site's secret and the API key
pkr pangolin key --api-url URL --org ID save an organization API key (asked for); --forget forgets it
pkr pangolin publish NAME --to HOST:PORT [--https] [--host-header NAME] [--sign-in on|off] [--domain ID]
pkr pangolin edit ID [--to HOST:PORT] [--https] [--host-header NAME|-] [--sign-in on|off]
pkr pangolin unpublish ID               stop publishing a resource
                                        each change: [--dry-run] [--yes]; connect, take-over and update: [--wait]
```

See [Pangolin](network.md#pangolin). `--endpoint` is your Pangolin server's address (`https://…`); `--newt-id` and the secret come from the site's page in Pangolin's dashboard (**Sites › Add site**, Newt). The secret is asked for, never taken on the command line; Enter keeps the saved one for the same site. `--api-url` is Pangolin's integration API, ending in `/v1`, and `--org` the organization's ID; changing the API address requires entering the key again. Packrat checks the key, and the plan names the site found with this NAS's Newt ID.

When Newt already runs as a service of your own, `pkr pangolin` shows the site through it (**Runs as** `newt.service (set up outside Packrat: …)`), `key`, `publish`, `edit`, `unpublish` and `restart` work on it, and `connect` to the same site, `update` and `disconnect` are refused. `take-over` asks for nothing: it reads the endpoint, Newt ID and secret from that service. See [A Newt you set up yourself](network.md#a-newt-you-set-up-yourself).

`publish`'s NAME is the public name: `photos` (under `--domain`, or the organization's first domain) or a whole name such as `photos.example.com`. `--to` is where it goes from the NAS (`localhost:2283`), `--https` when the app speaks https, `--host-header` a [reverse proxy](network.md#reverse-proxy) name to ask Caddy for (`--to localhost:443 --https --host-header photos.lan`). `--sign-in` is Pangolin's sign-in first: on by default for new resources. Omitting `--sign-in` during an edit preserves the current setting. Manage resources shared across sites in Pangolin's dashboard. `edit` keeps where a resource goes when `--to` is left out, http or https when `--https` is (`--https=false` goes back to http), and its proxy name when `--host-header` is; `--host-header -` takes it away. With `--json --yes`, connect, take-over and update print one JSON object: the job (as it ended, with `--wait`).

```console
$ pkr pangolin
Pangolin  connected, the tunnel is up since Dec 16 20:16
Endpoint  https://pangolin.example.test:9443
Newt ID   o9aalxylcq1wtd6
Runs as   packrat-newt.service
Newt      1.22.2
API       https://api.example.test:9443/v1 · organization home
Site      vault-01 (ID 2), online

ID  PUBLIC NAME           GOES TO                 SIGN-IN
4   media.example.test    http://localhost:8099   off
3   packrat.example.test  https://localhost:8484  off (Packrat's web UI, open to anyone)
1   photos.example.test   http://localhost:8099   Pangolin
$ pkr pangolin unpublish 4 --dry-run
What Packrat will do:
  DELETE /resource/4

Note: https://media.example.test stops answering; the app on the NAS doesn't change.

(dry run: nothing was changed)
```

### pkr firewall

```
pkr firewall                            firewalld (or an active ufw, on Debian): running or not, the default
                                        zone, what it allows, what Packrat opened, what shares and SSH need
pkr firewall on [--lan-only NETS]       turn firewalld on (installs it if missing), with a 60-second rollback
pkr firewall keep                       keep a firewall you just turned on
pkr firewall off                        turn firewalld off
pkr firewall set --lan-only NETS | --anyone   SMB and NFS from these networks only, or from everyone
                                        each: [--dry-run] [--yes]
```

Packrat turns the firewall on only when asked, after a review, with a 60-second rollback: `pkr firewall keep` keeps it, or it turns off again by itself. While firewalld runs (or ufw is active), share and user plans allow what they need. `--lan-only` takes networks separated by commas (`192.168.1.0/24,10.8.0.0/24`). See [Firewall](network.md#firewall), [Turn the firewall on](network.md#turn-the-firewall-on) and [ufw](network.md#ufw).

```console
$ pkr firewall
Firewall           firewalld, running
Default zone       public
Allowed services   cockpit dhcpv6-client samba ssh
Allowed ports      8484/tcp
Opened by Packrat  samba

What shares and SSH need:
SERVICE  FOR                      STATUS
samba    SMB shares               allowed
ssh      SFTP and rsync over SSH  allowed
```

### pkr system

```
pkr system                                         hostname, time zone, OS, CPU, memory, disks,
                                                   network ports, gateway and DNS, file services
pkr system set [--hostname NAME] [--timezone AREA/CITY] [--start smb,nfs]
                                                   change them; --start installs and starts a service
pkr system set [--theme NAME] [--fonts NAME]       the default theme and the fonts (System › Appearance)
pkr system shutdown                                turn the NAS off now, after a question [--yes]
```

`shutdown` is refused while a scrub, sync, rebuild, backup, file copy or SMART test runs, and needs managing mode. It has no `--dry-run`. The NAS stays off until you turn it on again. See [Shut down](updates.md#shut-down).

`--theme` is the default for the login page and for browsers that haven't picked their own: `aurora`, `ocean`, `ember`, `forest`, `midnight`, `light`, `dark`, `dusk`, `sand` or `contrast` (High contrast). `--fonts` is the font pair for everyone: `inter` (Inter + JetBrains Mono), `plex`, `atkinson` or `source`. Either one alone keeps the other. They're Packrat's own settings (`packrat.toml`), so they change at once, with no plan, also in read-only mode. `pkr system` shows both.

These are the settings [first-run setup](setup.md) asks for. The network is shown only; changing it comes later ([Network](network.md)). A hostname is lowercase letters, digits and hyphens, optionally dotted (`vault` or `vault.lan`); a time zone is a name from `timedatectl list-timezones`. Services you don't name stay as they are.

```console
$ pkr system set --hostname vault --timezone Europe/Berlin --start nfs --dry-run
Change system settings

What Packrat will run:
  hostnamectl set-hostname vault
  timedatectl set-timezone Europe/Berlin
  systemctl enable --now nfs-server

Note: Other devices find the NAS as vault.local once they look it up again. The web UI's certificate keeps the old name until it is renewed.

Note: NFS starts now and at every boot. When firewalld runs, a share's plan opens the firewall for it.

(dry run: nothing was changed)
```

See [Network ports](network.md#ports-and-bonds) for the output of `pkr system`.


```
pkr system tools                        each storage tool: installed (version), missing, or not available here (Btrfs on Rocky), and how to get it
pkr system tools install KEY,KEY…       review, then install them as a job (AlmaLinux and Rocky 10, Debian 13, Fedora 45) [--dry-run] [--yes] [--wait]
pkr system tools install all            the same for every missing tool
pkr system tools install snapraid,mergerfs --latest
                                        upstream's newest release instead of the tested one (untested); also
                                        upgrades an installed copy
pkr system tools install mergerfs --tested
                                        take a copy newer than the tested version back to it
pkr system tools enroll-key             Secure Boot keeps ZFS from loading: queue DKMS's key with a one-time
                                        password, then confirm it at the console at the next boot [--dry-run]
```

Keys: `zfs`, `mdadm`, `btrfs`, `snapraid`, `mergerfs`, `gdisk`, `xfsprogs`, `e2fsprogs`, `attr`, `smart`, `ledmon`, `rsync`, `restic`, `borg`, `rclone`, `docker`. `borg` is optional: `install all` leaves it out.

SnapRAID and mergerfs come from their upstream RPMs, or `.deb`s on Debian (SnapRAID 15.2, mergerfs 2.42.0); upgrading an array from SnapRAID 13 or older goes through 14.10 and a sync. See [Fresh install](getting-started.md#fresh-install). For `enroll-key`, see [ZFS and Secure Boot](getting-started.md#zfs-and-secure-boot).

### pkr setup code

```
pkr setup code       the one-time code first-run setup asks for (on the NAS only, while there is no admin)
```

```console
$ sudo pkr setup code
Setup code: 7KQM-3XWD
Open the web UI and enter it to create the admin account. Or skip the web wizard with: sudo pkr admin init
```

Once an admin account exists there is no code: `pkr: an admin account already exists, so there is no setup code; log in instead`. See [First-run setup](setup.md).

### pkr update

```
pkr update                      what dnf or apt offers (last check), the kernel guard, restart, settings, history
pkr update check                ask dnf or apt now (repository metadata only), then the same
pkr update install system       review, then install every update as a job [--dry-run] [--yes] [--wait]
pkr update install security     only packages with a security advisory (Fedora: dnf's security-only transaction, dependencies included)
pkr update install packrat [V]  install the newest Packrat release on the channel (packratd restarts);
                                from an .rpm or .deb install: the release's package, with dnf or apt
pkr update install packrat-previous   go back to the Packrat programs the last install kept
                                (package install: the previous release's package from the feed)
pkr update restart now          restart now (refused while a scrub, sync, rebuild, backup, file copy or SMART test runs) [--yes]
pkr update restart window       restart in the next maintenance window, once no long job runs
pkr update restart cancel       drop a restart waiting for the window
pkr update set [--auto-security on|off] [--restart ask|window] [--window "DAY HH:MM-HH:MM"]
               [--auto-packrat on|off] [--auto-check on|off] [--channel stable|beta]
               [--feed URL|official|none] [--feed-token]
```

`--auto-check on` looks for Packrat releases automatically (a few minutes after packratd starts, every 6 hours, and when System opens); it's off by default, so releases are checked only by `pkr update check` or **Check for releases**, and by `pkr update install packrat` when none is known yet. `--auto-packrat on` turns it on too, and `--auto-check off` turns `--auto-packrat` off. `--feed official` goes back to the official feed (the default), `none` turns the feed off.

`--window` takes `daily` or a weekday (`sun` … `sat`) and a start and end, such as `"sun 04:00-06:00"`; the end may be past midnight. Installing, restarting and changing settings need managing mode. See [System updates](updates.md).

```console
$ pkr update install security --dry-run
Install 1 security update

PACKAGE  FROM   TO
pkrtest  1.0-1  1.1-1

What Packrat will run:
  tar -czf /etc/packrat/backup/update-20261206-010558.tar.gz --exclude=etc/packrat/backup -C / etc
  dnf makecache --refresh
  dnf upgrade -y --security
  # then the kernel and ZFS guard: a new kernel becomes the boot default only once its ZFS module works

Note: Nothing is erased. Packrat copies /etc first (root only), and dnf keeps a history entry, so the packages can be put back with dnf history undo.

Note: It runs as a job: you can close the page, and it keeps going if packratd restarts. Packrat sends an alert when it ends.

Note: dnf upgrade --security installs only packages with a security advisory (1 here), and what those need.

(dry run: nothing was installed)
```

### pkr kernel

```
pkr kernel           installed kernels, their ZFS module, the boot default, what Packrat changed
pkr kernel check     check now (managing mode: keep a kernel with a working ZFS module as the default)
```

See [Kernel and ZFS guard](kernel-guard.md).

```console
$ pkr kernel
KERNEL                                           ZFS MODULE   NOTE
6.12.0-264.22.1.el10_3.x86_64  running, default  ok 2.2.12-1
6.12.0-264.16.1.el10_3.x86_64                    missing      no ZFS module, DKMS: not built

ZFS tools 2.2.12-1 · ok: The boot default 6.12.0-264.22.1.el10_3.x86_64 has a working ZFS module.
```

### pkr mode

```
pkr mode               # show: read-only or managing
pkr mode manage        # allow changes (asks you to type MANAGE)
pkr mode read-only     # stop all changes
```

See [Read-only mode](read-only-mode.md).

### pkr admin

These work **only on the NAS itself**, over the local socket.

```
pkr admin init                  # create the first admin account
pkr admin passwd [user]         # set a new password (default user: admin); in the web UI, the key button beside Log out
pkr admin totp enable [user]    # turn on two-factor login
pkr admin totp disable [user]   # turn it off
```

Passwords need at least 8 characters.

## Scripting

Every read command takes `--json` and prints the API response. For changes, `--dry-run --json` prints the full plan (each step with its command or file diff, and why), and `--yes --json` applies it and prints the result of each step (`--json` alone is refused for changes, so a script never waits for a question):

```console
$ pkr pool list --json | jq -r '.pools[] | select(.health != "healthy") | .name'
$ sudo pkr pool adopt mediaPool --dry-run --json | jq '.ops[].why'
```

With `--yes --json`, standard output holds only the result's JSON (the plan's text isn't printed), so it can go straight to `jq`.

A few changes want more than `--yes`, and with `--json` they never wait for it: `pkr` stops with an error that says what to add.

| Change | With `--json` |
|---|---|
| `dataset destroy`, `user delete` (the name is always typed) | Add `--confirm <name>` |
| `sync create` or `set` to an SSH host that isn't trusted yet | Add `--trust SHA256:…` (the keys are in the `--dry-run --json` plan) |
| Anything that asks for a passphrase or a Samba password (`dataset create --encrypt passphrase`, `pool create --encrypt passphrase`, `pool unlock`, a new SMB user) | Refused: run it without `--json` |

```console
$ sudo pkr dataset destroy NASPool/scratch --yes --json
pkr: with --json, add --confirm NASPool/scratch (destroy always wants the name)
$ sudo pkr dataset destroy NASPool/scratch --yes --json --confirm NASPool/scratch | jq .ok
true
```

With `--json --yes --wait`, Tailscale setup, WireGuard installation and storage tool installation print one final job as JSON. A canceled, skipped or failed job returns exit status 1. Without `--wait`, the response describes submission. For example, `pkr system tools install smart --yes --json --wait` waits for the installation to finish.

Exit status: `0` on success, `1` on an error, a failed step, or a change that wasn't confirmed (answering anything but `y` at `Apply this plan? [y/N]`, or a typed name that doesn't match), `2` for an unknown command.
