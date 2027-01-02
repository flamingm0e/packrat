# Destroy a pool

Destroying a pool deletes it and all its data, and gives its disks back. It works for every engine Packrat manages: ZFS, mdadm, SnapRAID + mergerfs and Btrfs. Like every change, it's a plan first: you see what will be lost, what uses the pool and exactly what Packrat will run, and nothing happens until you type the pool's name.

Only pools Packrat manages can be destroyed, and only in managing mode. If you only want Packrat to stop looking after a pool, use [Stop managing](import-and-adopt.md#stop-managing-a-pool) instead: it leaves the pool, its data and its shares exactly as they are.

## From the web UI

On **Storage › Pools**, press **Destroy…** at the bottom of the pool's card (in red; it's there for a pool Packrat manages). The page has three steps.

![Destroying NASPool: what will be lost, what uses it, the disks afterwards](images/pool-destroy.png)

### 1 · What's lost

- **What will be lost:** the data on the pool, and for ZFS every dataset, zvol and snapshot (with the date of the oldest), for Btrfs every subvolume and snapshot, for mdadm the array (and the subvolumes and snapshots of a Btrfs filesystem on it), for SnapRAID the configuration and the content files.
- **What uses the pool**, and what the plan does to each:

  | What | What happens |
  |---|---|
  | A Packrat [share](shares.md) in the pool | Stopped and removed (smb.conf, `/etc/exports` and rsync keys follow). SMB clients using it are disconnected. |
  | A [Docker](docker.md) stack whose compose file is on the pool | Taken down (`docker compose down`), with the containers of services you [renamed or removed](docker.md#renamed-and-removed-services), and, if Packrat manages it, forgotten. A managed stack with no containers is only forgotten. If Docker is installed but stopped and Packrat manages a stack on the pool, the destroy waits: start Docker first, or its containers would come back when Docker starts. A [backup plan](backups.md) that lists a forgotten stack loses it, and is removed when it has nothing else to back up. |
  | A stack that only mounts a folder on the pool | Stopped (`docker compose stop`). Its compose file isn't changed, so it won't start again until you edit that volume. |
  | A [snapshot plan](backups.md) | Removed. A plan that also covers other pools keeps them and only loses this one. |
  | A [restic plan](backups.md) | Removed when all its folders are on the pool (or its repository is). A plan with folders elsewhere keeps those. A repository somewhere else (S3, B2, another pool) is kept, with its snapshots and its password file. |
  | A [replication plan](backups.md#replication-plans) | Removed when its copies are on the pool, or all its datasets or subvolumes are. A plan that also sends others, on other pools, keeps those. Copies on another pool or host stay. |
  | [Another computer's backups](backups.md#other-computers) | Destroyed with the pool. The restic server is turned off first. |
  | A [sync job](sync.md) to or from the pool | Removed. |
  | The pool's [maintenance](maintenance.md) | The schedule is removed. |

  Old schedule lines Packrat turned off when it adopted the pool stay off.
- **Who has files open.** If a program Packrat can't stop has files open on the pool (a process outside Packrat, an NFS export Packrat didn't write, a container that the plan doesn't stop), the page says what it is, and **Review the plan** stays off until you close it.
- **Containers that would keep running on it.** A container that runs with a folder of the pool mounted, and that the steps above don't stop, blocks the plan too, even with no file open: it would go on using the disks after the pool is gone. That can be one made with `docker run`, or one left from a renamed service in a stack that only mounts the pool. The page names it and the `docker stop` command. An mdadm or Btrfs pool that isn't mounted right now is checked the same way at the folder it belongs on, and its `/etc/fstab` line goes too.
- **The disks afterwards.** **Wipe the disks so they're free for a new pool** is on by default:
  - **On:** after the pool is gone, Packrat clears the labels on its partitions and disks (`zpool labelclear`, `mdadm --zero-superblock`, `wipefs -a`). The [pool builder](create-pool.md) offers them as blank disks. For SnapRAID this also erases the files on the data disks.
  - **Off:** Packrat only takes the pool apart, and the disks keep what's on them:
    - **ZFS:** the labels stay (`zpool import -D` could still find the destroyed pool until something overwrites it). The pool builder offers the disks as old disks: type each serial to erase it.
    - **SnapRAID:** each disk keeps its filesystem, and each data disk its files. The pool builder offers them as old disks.
    - **mdadm and Btrfs:** the array or filesystem is still whole on the disks, so it shows on the [Import](import-and-adopt.md) page and could come back, and the pool builder doesn't offer the disks. To use them for something else later, import it and destroy it again with wipe on.

  Only the pool's own partitions are wiped. A disk that also has anything else on it (another partition, formatted or not) keeps it, and keeps its partition table.

  For ZFS, the pool's partitions are the ones whose ZFS label names the pool. The small (8 MiB) partition 9 that ZFS makes beside a whole-disk member counts as the pool's, so such a disk is wiped whole. Any other partition 9 (a large one, or one on a disk with more partitions) is not, and the disk keeps its partition table. If a disk holds ZFS partitions of more than one pool, only the destroyed pool's are wiped. If Packrat can't tell which ZFS partition on a disk is the pool's (two with its name, or one without a label beside another pool's), it won't make the plan, and the page says which disk.

  A SnapRAID disk that's attached but no longer mounted (say a destroy that stopped part-way unmounted it) is still wiped: Packrat finds it by the filesystem UUID it recorded. A recorded disk that isn't attached can't be wiped; the plan names it, and it keeps its filesystem.

### 2 · Review

![The review: commands, files, and the typed pool name](images/pool-destroy-review.png)

The exact commands, every file Packrat will change (system files such as `/etc/fstab` are backed up to `/etc/packrat/backup` first), and the same thing as a `pkr` command. Type the pool's name to turn on **Destroy <pool>**. In read-only mode the plan is shown but can't be applied (as with `pkr pool destroy <pool> --dry-run`).

### 3 · Destroying

Each step as it ran. It takes seconds.

![fastPool destroyed: each step as it ran, and its disks blank](images/pool-destroy-done.png)

Packrat edits the boot files (`/etc/fstab`, mdadm.conf, snapraid.conf) first, then takes the pool apart, and forgets it right away. If a step fails, Packrat stops there and nothing after it runs. The page says where that leaves things:

- **Before the pool was taken apart** (often: something still uses it, so an unmount fails): the pool still has all its data, and the boot files Packrat edited are put back, so it comes up as before (an unmount that already happened comes back at boot, or with `mount -a`). The shares, stacks or plans removed before the failure stay removed. Fix the problem and destroy it again: only what's still mounted is unmounted, so the second run finishes the job.
- **After the pool was taken apart, before Packrat forgot it** (rare: `pools.toml` couldn't be written): finish with **Stop managing** (`pkr pool unmanage <pool>`); the page says what else to run.
- **After Packrat forgot it:** if reloading systemd or rebuilding the initramfs fails, the page names the command to run by hand. If a wipe fails, wipe the rest from the pool builder.

## What Packrat runs, per engine

| Engine | Takes it apart | Boot files | Wipe (when on) |
|---|---|---|---|
| ZFS | `zpool destroy <pool>` (never `-f`: a busy pool stops it) | none | `zpool labelclear -f` on each member, then `wipefs -a` |
| mdadm | `umount <mount>` (with Btrfs, subvolumes mounted on their own first), `mdadm --stop /dev/md/<name>` | the fstab line (with Btrfs, every line for its UUID); the `ARRAY` line in mdadm.conf, then the initramfs is rebuilt | `mdadm --zero-superblock` on each member, then `wipefs -a` |
| SnapRAID + mergerfs | `umount` the mergerfs mount, then each data and parity disk (each checked to be the filesystem Packrat recorded for it) | the mergerfs and disk lines in fstab; `/etc/snapraid.conf` is left empty, so a new SnapRAID pool can be created (the old file is in `/etc/packrat/backup`) | `wipefs -a` |
| Btrfs | `umount` each subvolume mounted on its own, then the filesystem | every fstab line for the filesystem's UUID (subvolume mounts too) | `wipefs -a` |

Packrat only unmounts under `/mnt`, `/srv` and `/media`. A pool mounted anywhere else is refused: unmount it yourself first.

Only the pool's own fstab lines go. A line at one of the pool's mount points for another filesystem (another UUID, or for Btrfs another filesystem type), such as a `noauto` entry you keep for a spare disk, stays.

## From a terminal

```
pkr pool destroy <pool> [--wipe-disks] [--dry-run] [--confirm <pool>]
```

`pkr pool destroy` shows the same plan, then asks you to type the pool's name, even with `--yes`. A script gives the name with `--confirm <pool>`. With `--json`, `--dry-run` prints the plan, and applying needs `--yes --confirm <pool>`.

```console
$ sudo pkr pool destroy NASPool --wipe-disks --dry-run
Destroy NASPool (zfs)

What will be lost:
  Data         3.8 GiB
  Datasets     5: NASPool, apps, backups, documents, photos
  Volumes      2 zvols: swap-vol (256 MiB), vm-disk (1.0 GiB)
  Snapshots    4, the oldest from 2026-12-06

What uses it:
  share        photos: Stopped and removed
  stack        dozzle: Taken down (docker compose down)
  stack        media: Taken down (docker compose down)
  stack        whoami: Taken down (docker compose down) and forgotten
  snapshots    naspool-daily: Removed
  maintenance  Scrub and TRIM: Schedule removed

Its disks:
  sdo    QEMU HARDDISK PRDEV-zfs1 (mirror-0)
  sdk    QEMU HARDDISK PRDEV-zfs2 (mirror-0)
  sdg    QEMU HARDDISK PRDEV-zfs3 (mirror-1)
  sdl    QEMU HARDDISK PRDEV-zfs4 (mirror-1)

What Packrat will run:
  # remove the share photos
    testparm -s /etc/packrat/staging/smb.conf
    smbcontrol all reload-config
    exportfs -ra
    smbcontrol smbd close-share photos
    ~ /etc/samba/smb.conf
    ~ /etc/exports
    ~ /etc/packrat/shares.toml
  docker compose -p dozzle -f /NASPool/apps/dockge/stacks/dozzle/compose.yaml --profile * down --remove-orphans
  docker compose -p media -f /NASPool/apps/dockge/stacks/media/compose.yaml --profile * down --remove-orphans
  docker compose -p whoami -f /NASPool/apps/dockge/stacks/whoami/compose.yaml --profile * down --remove-orphans
  ~ /etc/packrat/stacks.toml
    - stack whoami
  ~ /etc/packrat/backups.toml
    - snapshot plan naspool-daily
  zpool destroy NASPool
  ~ /etc/packrat/pools.toml
    - [[pool]] name = "NASPool"  engine = "zfs"  how = "adopted"
  zpool labelclear -f /dev/disk/by-id/wwn-0x5000dec0de000023-part1
  zpool labelclear -f /dev/disk/by-id/wwn-0x5000dec0de000022-part1
  zpool labelclear -f /dev/disk/by-id/wwn-0x5000dec0de000024-part1
  zpool labelclear -f /dev/disk/by-id/wwn-0x5000dec0de000021-part1
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000023-part1
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000023
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000022-part1
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000022
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000024-part1
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000024
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000021-part1
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000021
  udevadm settle

Note: The disks are wiped: the pool builder offers them as blank disks.

(dry run: nothing was changed)
```

## When it's refused

- **Not managed by Packrat:** adopt it first, or leave it alone.
- **Not running** (exported, not assembled, not mounted): Packrat only destroys a pool it can see whole.
- **A job is running for it** (a scrub, a sync, a disk job): cancel it on the [Jobs](jobs.md) page or let it finish.
- **Mounted outside `/mnt`, `/srv` and `/media`.**
- **In use by something Packrat can't stop** (see step 1).
- **SnapRAID: a disk's mount point holds another filesystem** than the one Packrat recorded for it (a different disk mounted there), or Packrat has no record of it (a pool adopted by an old version: stop managing it and adopt it again, which records its disks).
- **Docker is stopped** and Packrat manages a stack on the pool: start Docker first.
- **Docker doesn't answer**, though it isn't stopped (it's starting, or it failed): its containers may still be using the pool, so Packrat won't go on without checking them. Start Docker again on the [Docker](docker.md) page, then review the destroy again.
