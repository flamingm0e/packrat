# Packrat user guide

Packrat is a NAS operating layer for homelab servers. It looks after ZFS pools, mdadm arrays, SnapRAID + mergerfs setups and Btrfs filesystems side by side, from a web UI and from the `pkr` command line. Both use the same API. The command reference shows the operations you can script with `pkr`.

> The [public guide](https://packrat.jmf.tech/docs/latest/) keeps a copy for each published stable minor version. **User guide for this page** in the web UI opens the guide for the running stable minor version. Beta and development builds open the latest stable guide.

Packrat is free software under the GNU General Public License, version 3 or later (see [LICENSE](../LICENSE)). The software it includes, under its own licenses, is listed in `third-party-notices.txt`: in `/usr/share/doc/packrat/` with the packages, and linked from System › Packrat.

![The Overview page in the Aurora theme](images/overview.png)

## Contents

| Page | What it covers |
|---|---|
| [Getting started](getting-started.md) | Install, create the admin account, open the web UI, check the certificate |
| [First-run setup](setup.md) | The setup code, the seven steps, finishing managing or read-only |
| [Read-only mode](read-only-mode.md) | How Packrat watches a system without changing it, and how to switch to managing |
| [The web UI](web-ui.md) | Login and two-factor, Overview, Storage, disk details, System, themes, phones |
| [Create a pool](create-pool.md) | The pool builder: ZFS, mdadm, SnapRAID + mergerfs and Btrfs on blank disks, old disks after typing the serial, the plan |
| [A single disk](single-disk.md) | Mount a disk in no pool as it is, or format a blank one on its own (XFS, ext4, exFAT); unmount it |
| [Disks and the enclosure](disks.md) | Every disk with its health and use; draw the enclosure once and each disk shows in its bay; `pkr enclosure` |
| [Spin down idle disks](spin-down.md) | Let idle disks sleep, by pool or single disk; spin one down now; which disks can, and what to expect |
| [Add, replace and remove disks](pool-disks.md) | Add data, parity, mirror or spare disks; replace a failing disk by copying or rebuilding; remove a Btrfs disk; blink a bay LED |
| [Destroy a pool](destroy-pool.md) | Delete a pool and its data: what will be lost, what uses it (removed in the plan), wiping the disks, the typed name |
| [Btrfs subvolumes and snapshots](subvolumes.md) | A Btrfs pool's subvolumes: create with presets, compression, read-only, snapshots, rename, delete |
| [Import and adopt pools](import-and-adopt.md) | Bring existing pools under Packrat's care, existing schedules, undoing it |
| [Linked systems](systems.md) | Open your other Packrat systems from this one's desktop: link codes and fingerprints, full control or watch only, windows in each system's color, alerts from all of them, `pkr systems` and `pkr --system` |
| [The desktop](desktop.md) | A desktop beside the classic view: icons, the dashboard, windows, the dock, wallpapers; saved on the NAS for each person, share users too; the default desktop; `pkr desktop` |
| [Apps on the Overview](apps.md) | Tiles for the Docker containers you pick and for shortcuts, with each app's icon; groups, Edit layout, `pkr apps` |
| [System logs](logs.md) | What the system and its services wrote: filters, following, downloading, and keeping logs across restarts; `pkr logs` |
| [System monitor](monitor.md) | CPU, memory, disks and network, and what's using them by service, container and job; `pkr top` |
| [The Beszel agent](beszel.md) | Report the NAS to your Beszel hub: connect, pools and containers, when it isn't connected, `pkr beszel` |
| [Maintenance](maintenance.md) | Scrubs, checks, syncs and SMART tests: schedules, run now, the sync guard |
| [Jobs](jobs.md) | Everything Packrat runs in the background: now, the next 24 hours, a year of history with logs |
| [Notifications](notifications.md) | Email, ntfy, Telegram and Gotify; which events alert; quiet hours; history |
| [Datasets (ZFS)](datasets.md) | Create, tune, rename and destroy datasets and volumes; snapshots list |
| [Shares](shares.md) | SMB, NFS, WebDAV and rsync over SSH: create, who can access, adopt hand-written shares, stop managing |
| [Remotes (rclone)](remotes.md) | Storage › Remotes: cloud storage and other machines through rclone; add, import rclone.conf, test, mount and share, remove |
| [Files](files.md) | The file browser: shares and rclone remotes, uploads and downloads, the recycle bin, earlier versions, and restoring from ZFS or Btrfs snapshots |
| [Backups](backups.md) | ZFS and Btrfs snapshot plans, ZFS and Btrfs replication to another pool or host, and restic (folder, S3, B2, rclone, REST server) and Borg (folder, SSH) plans: schedules, retention, run now, checks, sync jobs listed with them, and other snapshot tools |
| [Restore a NAS's settings](restore-settings.md) | After a dead system disk or on a new machine: users, shares, plans, keys and passwords from the settings backup, reviewed first |
| [Sync jobs](sync.md) | rsync push and pull, versioned pulls (rsnapshot style), and rclone copy, sync and bisync |
| [Docker](docker.md) | Compose stacks where they live, whatever made them: containers, logs, storage and SnapRAID warnings, start, stop, update |
| [Users and groups](users.md) | NAS accounts with SMB passwords and SSH keys (SFTP, rsync), groups, adopting existing accounts |
| [Network](network.md) | Ports and bonds, addresses, DNS and MTU with a 60-second rollback, the firewall, VPNs, Dynamic DNS and reverse proxy |
| [System updates](updates.md) | The System page: dnf and apt updates as jobs, automatic security updates in the maintenance window, restarts, undo, Packrat releases (Stable, Beta) |
| [Kernel and ZFS guard](kernel-guard.md) | Keeping a kernel with a working ZFS module as the boot default |
| [Command line (`pkr`)](cli.md) | Command structure, every command, flags and examples |
| [Configuration files](configuration.md) | What lives in `/etc/packrat` |

## Principles you will notice

- **Review host changes.** A fresh install starts in read-only mode. Operations like creating a pool or changing a network port show a plan before applying changes. For commands with a plan, `pkr … --dry-run` shows the same preview.
- **Standard tools.** Packrat drives `zpool`, `mdadm`, `snapraid`, `mergerfs`, systemd and cron. A Packrat box still makes sense to anyone who knows Linux.
- **Spun-down disks stay asleep.** Detecting pools never reads a disk without a reason. The disks of a pool that isn't running are read once when Packrat starts, then only when the disks or pools change or you change something in Packrat. If such a read breaks off with an error, it's tried up to three more times, spread over about 35 minutes.
