# Create a pool

The pool builder makes a new pool on disks nothing uses: a **ZFS** pool (mirror or raidz), an **mdadm** array (RAID 1, 5, 6 or 10) with XFS or ext4 on top, a **SnapRAID + mergerfs** array of ext4 disks, or a **Btrfs** filesystem (single, raid1 or raid1c3). Open it from **Storage › New pool…**, or use [`pkr pool create`](cli.md#pkr-pool-create).

Like every change in Packrat it's a plan first: you see every command and file change before anything is written, and nothing is erased until you type the pool's name. Creating a pool needs [managing mode](read-only-mode.md); in read-only mode you can still walk through the builder and see the plan.

To bring a pool that already exists under Packrat's care, [import or adopt it](import-and-adopt.md) instead: that never formats anything.

## Which disks it offers

Every disk falls into one of three groups:

- **Blank:** no partition table and no filesystem. Ready to use.
- **Old data:** a partition table or a filesystem that isn't mounted and isn't part of any pool (a disk from an old machine, a stopped array whose superblocks are still there). You can use it, but only after typing the disk's **serial**: that proves you mean this disk and not its neighbor. The plan then wipes it first (`wipefs -a` on its partitions and the disk, `sgdisk --zap-all`).
- **In use:** never offered. The disk holds the system, is mounted, has something built on it (an LVM volume, an opened LUKS volume, an md array), is listed in `/etc/fstab` even while it isn't mounted, is a member of a pool (running, exported or unassembled), belongs to a pool Packrat manages, or has no stable `/dev/disk/by-id` name. The builder says which, under the disk list. If Packrat couldn't read one of the storage engines (a warning on the Storage page), the disks that engine could own aren't offered until that's sorted out, because Packrat can't tell whose they are: ZFS can't be read, so no disk with a `zfs_member` signature; mdadm, no `linux_raid_member`; SnapRAID or mergerfs, no XFS or ext4 disk; and with any of them, no disk with nothing Packrat recognizes on it. A disk whose filesystem another engine can't own (a Btrfs disk while ZFS can't be read) is still offered. To reuse a disk that's still in `/etc/fstab`, remove its line there first. One exception to "member of a pool": an unmounted Btrfs filesystem on a system whose kernel has no Btrfs module (Rocky Linux, RHEL) can never be imported or destroyed there, so its disks are offered as old disks (type each serial), named after the filesystem. Where Btrfs works, import such a pool and [destroy](destroy-pool.md) it instead.

Every command names disks by their `/dev/disk/by-id` link, never by `sdX`. When you create the pool, Packrat looks at the disks again first, so a disk that became busy since you picked it stops the plan. The plan's first steps open every disk you picked the way `wipefs` does to erase it, without erasing (`wipefs --no-act -q -a`): if anything is using one of them, the plan stops there, with every disk untouched. The plan also stops before it starts if the tools the pool needs aren't installed (`zpool` for ZFS; `mdadm` and `mkfs.xfs` or `mkfs.ext4` for mdadm; `snapraid`, `mergerfs`, `sgdisk` and `mkfs.ext4` for SnapRAID; `sgdisk` and `mkfs.btrfs` for Btrfs; and `wipefs` and `sgdisk` when disks are wiped first).

## The four steps

![The engine step of the pool builder](images/pool-new-engine.png)

1. **Engine.** ZFS, mdadm, SnapRAID + mergerfs, or Btrfs. SnapRAID runs one array per system, so it's off when the system already has one ([add disks to that one](pool-disks.md#add-a-disk) instead).
2. **Disks.** Tick the disks. The side panel shows what you get as you pick: usable space, how many disks can fail, the layout, the filesystem, how to grow it later and the maintenance it gets.

   ![Picking two disks for a ZFS mirror](images/pool-new-disks.png)

3. **Options.** The name and mount point, the layout, and the engine's own settings (below). The layout is a card for each one the engine has: the space it gives with the disks you picked, its protection (None, Medium or High) and what it survives. The card you pick also lists its pros and cons. A layout that needs more disks than you picked says how many, and can't be chosen. A disk with old data asks for its serial here, in the side panel. The mount point must be free: Packrat refuses one that `/etc/fstab` already uses, one where something is mounted now (at it or inside it), one any ZFS dataset mounts at (mounted or not: ZFS datasets mount without fstab), and a folder that already has files in it (the empty disk folders an earlier SnapRAID pool of the same name left don't count). It checks again when you apply, before any disk is touched.

   ![The options step, with a disk that has old data](images/pool-new-options.png)

4. **Review.** A red line lists the disks that get erased. Under it: every command, every file change (each file is backed up to `/etc/packrat/backup/` first) and the same thing as a `pkr` command. Type the pool's name, then press **Create … and erase N disks**.

   ![The review step: the plan and the typed confirmation](images/pool-new-review.png)

The results show each step as it ran. A SnapRAID or mdadm pool is then finished [by a job](#while-the-pool-is-made). Afterwards, the pool is managed by Packrat: it gets alerts and maintenance like an imported pool.

### While the pool is made

Formatting takes minutes on large disks, so for **SnapRAID** and **mdadm** the checks, the wiping and the partitioning (or `mdadm --create`) run right away, and a job does the rest: it formats the disks one after the other, mounts them, writes the config files and records the pool. **New pool** shows the job's progress. You can leave the page: the job goes on, also if packratd restarts, and **New pool**, **Storage** and [Jobs](jobs.md) all show it. The pool appears on the Storage page when the job is done.

![New pool while a SnapRAID pool is made: the job and its progress](images/pool-new-progress.png)

Until then:

- The disks show as **being set up** for the pool, not as unassigned, and nothing else can use them.
- No other pool can be created. **New pool** shows the one being made instead.
- **Cancel**, on the Jobs page, works while a disk is being formatted. The disks stay as far as they got, with nothing else changed. Once the disks are formatted, the job finishes the pool in a moment and can't be canceled halfway.

ZFS and Btrfs pools take one command and a few seconds, so they're made without a job.

## Engines and their options

### ZFS

| Option | Choices | Default |
|---|---|---|
| Layout | mirror (2+ disks), raidz1 (3+), raidz2 (4+), raidz3 (5+) | raidz2 from 4 disks, raidz1 with 3, mirror with 2 |
| Compression | lz4, zstd, off | lz4 |
| Encryption | none, or a passphrase | none |
| Mounted at | `/<name>`, or a folder under `/mnt`, `/srv` or `/media` | `/mnt/zfs` (`/mnt/zfs-<name>` if a pool already uses `/mnt/zfs`) |

The pool is made with `ashift=12`, `xattr=sa`, `acltype=posixacl` and `atime=off`. All disks in a mirror or raidz must be the same size (ZFS allows 16 MiB of difference): the builder won't continue with mixed sizes. Use SnapRAID for those.

With a passphrase, it goes to `zpool create` on its standard input only; Packrat never stores or logs it. After each restart the pool stays locked until you unlock it on the Storage page or with [`pkr pool unlock`](cli.md#pkr-pool-unlock). Datasets go inside the pool: add them on its [Datasets](datasets.md) page.

```console
$ sudo pkr pool create tank2 --engine zfs --layout mirror --disks sdr,sds --mount /tank2 --dry-run
Create tank2 (zfs)

What Packrat will run:
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000053
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000054
  zpool create -o ashift=12 -O compression=lz4 -O xattr=sa -O acltype=posixacl -O atime=off -m /tank2 tank2 mirror /dev/disk/by-id/wwn-0x5000dec0de000053 /dev/disk/by-id/wwn-0x5000dec0de000054
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "tank2"  engine = "zfs"  how = "created"
    +   alerts = true  maintenance = "packrat"

Note: Datasets go inside the pool: add them on its Datasets page.

(dry run: nothing was changed)
```

### mdadm

| Option | Choices | Default |
|---|---|---|
| RAID level | RAID 1 (2+ disks), RAID 5 (3+), RAID 6 (4+), RAID 10 (4+) | RAID 6 from 4 disks, RAID 5 with 3, RAID 1 with 2 |
| Filesystem | XFS, ext4 | XFS |
| Chunk size | 256K, 512K, 1M (RAID 5, 6 and 10) | 512K |
| Mounted at | a folder under `/mnt`, `/srv` or `/media` | `/mnt/mdadm` (`/mnt/mdadm-<name>` if taken) |

The builder names a new array after its RAID level (`raid1`, `raid5`, `raid6`, `raid10`; `raid6-2` when that name is taken) and keeps the name in step with the level until you type your own. The array is `/dev/md/<name>` with metadata 1.2. Packrat adds it to `mdadm.conf` and `/etc/fstab` (with `nofail`, so a missing array never blocks booting) and rebuilds the initramfs, so it keeps its name after restarts. The kernel runs it under a name of its own (`md127`), which `/proc/mdstat` and commands on the array show; Packrat shows the pool's name everywhere, and `pkr` takes both. It can be used right away; it builds its redundancy in the background (resync), and is slower until that's done. Mixed sizes work, but every disk counts as the smallest one.

```console
$ sudo pkr pool create fast2 --engine mdadm --layout raid5 --disks sdp,sdq,sdt --wipe sdt=PRDEV-old1 --dry-run
Create fast2 (mdadm)

What Packrat will run:
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000051
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000052
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000055
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000055-part1
  wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000055
  sgdisk --zap-all /dev/disk/by-id/wwn-0x5000dec0de000055
  udevadm settle
  mdadm --create /dev/md/fast2 --run --metadata=1.2 --level=5 --raid-devices=3 --chunk=512K --uuid=a036aaac:357b36dd:3474fedd:0c7804a3 /dev/disk/by-id/wwn-0x5000dec0de000051 /dev/disk/by-id/wwn-0x5000dec0de000052 /dev/disk/by-id/wwn-0x5000dec0de000055
  # then as a job (it keeps running without this page; see Jobs):
  wipefs -a /dev/md/fast2
  mkfs.xfs -L fast2 /dev/md/fast2
  mkdir -p /mnt/mdadm
  mount /dev/md/fast2 /mnt/mdadm
  ~ /etc/mdadm.conf
    + ARRAY /dev/md/fast2 metadata=1.2 UUID=a036aaac:357b36dd:3474fedd:0c7804a3
      backup: /etc/packrat/backup/etc_mdadm.conf.20261205-073412
  ~ /etc/fstab
    + /dev/md/fast2 /mnt/mdadm xfs defaults,nofail 0 0
      backup: /etc/packrat/backup/etc_fstab.20261205-073412
  systemctl daemon-reload
  dracut -f
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "fast2"  engine = "mdadm"  how = "created"
    +   alerts = true  maintenance = "waiting"  # until the old schedules are disabled
    +   mount = "/mnt/mdadm"

Note: The array can be used right away. It builds its redundancy in the background (resync), and is slower until that ends; the Storage page shows the progress.

Note: Packrat maintenance stays off until the existing schedules are disabled, so the pool is never maintained by two schedulers.

Warning: The disks differ in size: every disk counts as the smallest (4.0 GiB), so the larger ones waste space.

Warning: Wipes the old data on sdt. It can't be recovered afterwards.

(dry run: nothing was changed)
```

Here the system already had an mdadm check schedule that covers every array, so Packrat's own maintenance waits. In the Options step, **Turn off the old schedules that already cover this pool** is ticked by default, so Packrat takes over; from `pkr`, add `--disable-old-schedule`; see [Existing schedules](import-and-adopt.md#existing-schedules).

### SnapRAID + mergerfs

| Option | Choices | Default |
|---|---|---|
| Parity | 1 or 2 parity disks | 2 from 5 disks, else 1 |
| mergerfs create policy | epmfs, mfs, lfs (the API and `pkr` take any mergerfs policy) | epmfs |
| Keep free on each disk | 1G, 5G, 20G, 50G, 100G | 20G, or 1G on disks under 400 GB |
| [Spin down idle disks](spin-down.md) | off, or after 10, 20 or 30 minutes, 1 or 2 hours | off |
| Mounted at | a folder under `/mnt`, `/srv` or `/media` | `/mnt/snap` (`/mnt/snap-<name>` if taken) |

The largest disks hold parity, so every parity disk is at least as large as the largest data disk; mixed sizes are fine. Each disk gets one partition and ext4 (labels `<name>-d1`, `<name>-p1`; parity disks with no reserved blocks and few inodes, as SnapRAID recommends), mounted under `/mnt/disks/<name>/`. mergerfs pools the data disks at the mount point, with `posix_acl=true` so the per-user and per-group access of [shares](shares.md) applies there too (without it, mergerfs checks only the folders' mode bits). Packrat writes `/etc/snapraid.conf` with a content file on every data disk and one at `/var/snapraid/<name>.content`, and adds all the mounts to `/etc/fstab` with `nofail`. The pool's name is at most 12 characters, because it's part of the filesystem labels.

mergerfs runs under systemd's mount unit for the pool (`systemctl start mnt-<name>.mount`), not under packratd, so restarting Packrat never unmounts it.

Files are protected once the first sync has built the parity. Run it from [Maintenance](maintenance.md) (**Sync now**, or `pkr pool sync <name>`), or let the nightly sync do it.

### Btrfs

![The builder's Options step for a Btrfs raid1 on two disks of different sizes](images/pool-new-btrfs.png)

| Option | Choices | Default |
|---|---|---|
| Profile (data) | single (1+ disks), raid1 (2+), raid1c3 (3+) | raid1 from 2 disks, single with 1 |
| Metadata | single: raid1, dup or single · raid1: raid1 or raid1c3 · raid1c3: raid1c3 or raid1c4 | raid1 (dup on one disk), or the same as the data |
| Compression | zstd:1, zstd:3, lzo, off | zstd:1 |
| Mounted at | a folder under `/mnt`, `/srv` or `/media` | `/mnt/btrfs` (`/mnt/btrfs-<name>` if taken) |

**raid1** keeps two copies of every block on two different disks, so the pool survives any one disk failing; **raid1c3** keeps three. **single** keeps one copy of your files: checksums still find damage, but nothing can repair it, and a failed disk loses the files on it. RAID5 and RAID6 aren't offered: on Btrfs they can lose data after a crash. Mixed sizes are fine: each disk counts in full, unless the largest disk is bigger than all the others together (in raid1, the builder shows the space you get).

Each disk gets one partition. `mkfs.btrfs` makes the filesystem across them, labeled with the pool's name (at most 16 characters) and with a UUID Packrat picks, so `/etc/fstab` can mount it by UUID with the compression you chose, `noatime` and `nofail`. Packrat scrubs it monthly ([Maintenance](maintenance.md)). It needs the running kernel's Btrfs module and `btrfs-progs` ([Storage tools](getting-started.md), from EPEL). On AlmaLinux the module comes with the `kernel-modules` package, which some minimal installs leave out: the builder then says so, and installing Btrfs from Storage tools adds it. Storage tools also repairs a module that's installed but can't load: it reinstalls `kernel-modules` when the module's file was deleted, and runs `depmod` when the kernel's module index doesn't list it. Rocky Linux and RHEL build their kernels without Btrfs (an empty `kernel/fs/btrfs` folder doesn't change that): the builder says Btrfs isn't available there, and Storage tools shows btrfs-progs as **Not available**, with nothing to install (`pkr system tools install all` leaves it out). The plan starts with `modprobe btrfs`, so a kernel that can't load it stops the create before any disk is touched.

```console
$ sudo pkr pool create vault --engine btrfs --disks sdq,sdr --mount /mnt/vault --dry-run
Create vault (btrfs)

What Packrat will run:
  modprobe btrfs
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000053
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000056
  sgdisk -n1:0:0 -t1:8300 /dev/disk/by-id/wwn-0x5000dec0de000053
  sgdisk -n1:0:0 -t1:8300 /dev/disk/by-id/wwn-0x5000dec0de000056
  udevadm settle
  mkfs.btrfs -q -U b3d1c1c0-8f9a-45bf-a9ee-c946f672e0f3 -L vault -d raid1 -m raid1 /dev/disk/by-id/wwn-0x5000dec0de000053-part1 /dev/disk/by-id/wwn-0x5000dec0de000056-part1
  udevadm settle
  mkdir -p /mnt/vault
  ~ /etc/fstab
    + UUID=b3d1c1c0-8f9a-45bf-a9ee-c946f672e0f3 /mnt/vault btrfs compress=zstd:1,noatime,nofail 0 0
      backup: /etc/packrat/backup/etc_fstab.20261206-150243
  systemctl daemon-reload
  systemctl start mnt-vault.mount
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "vault"  engine = "btrfs"  how = "created"
    +   alerts = true  maintenance = "packrat"
    +   mount = "/mnt/vault"

Note: Subvolumes go inside the pool: add them from its Subvolumes and snapshots link on the Storage page.

(dry run: nothing was changed)
```

## From the command line

`pkr pool disks` lists the disks a new pool can use: blank ones, old ones (with the `--wipe DISK=SERIAL` each needs) and the ones in use, with why. `pkr pool create NAME --engine zfs|mdadm|snapraid|btrfs --disks sdb,sdc,…` takes the same options as the builder:

```
ZFS:      [--layout mirror|raidz1|raidz2|raidz3] [--compression lz4|zstd|off] [--encrypt passphrase] [--mount DIR]
mdadm:    [--layout raid1|raid5|raid6|raid10] [--fs xfs|ext4] [--chunk 256K|512K|1M] [--mount DIR]
SnapRAID: [--parity 1|2] [--policy POLICY] [--min-free SIZE] [--spindown 20m] [--mount DIR]
Btrfs:    [--layout single|raid1|raid1c3] [--metadata PROFILE] [--compression zstd:1|zstd:3|lzo|off] [--mount DIR]
all:      [--no-maintenance] [--no-alerts] [--disable-old-schedule] [--dry-run] [--yes]
```

It shows the plan, then asks you to type the pool's name; `--dry-run` only shows it, `--yes` skips the question. See [`pkr pool create`](cli.md#pkr-pool-create).

## If a step fails

The plan stops at the first failed step. Packrat's own records are undone, but disk steps that already ran stay as they are: a wiped disk stays wiped, and a ZFS pool or mdadm array that came up stays up (adopt it from **Import or adopt**, or clear the disks and create the pool again). What came up keeps the lines it needs at boot in `/etc/fstab` and `mdadm.conf`; other file changes are undone. A SnapRAID array that fails after its disks are formatted is taken back as far as it can be: its disks are unmounted again and `/etc/snapraid.conf` and `/etc/fstab` are put back, so you can fix the problem and create it again. A Btrfs pool that fails before it's mounted is taken back too: the new, empty filesystem is wiped off its disks and `/etc/fstab` is put back, so the disks are blank again and nothing is left to import. The summary under the results says which files were kept.

When the step that fails is part of the job, the job ends as **failed**, and its result says which step it was, why, and where that leaves the system. If the NAS restarts while a disk is being formatted, the job fails too: create the pool again.

## Not yet supported

- ZFS encryption with a key file (only a passphrase), and ZFS stripes or pools with several vdevs at creation (add more vdevs afterwards with [Add a disk](pool-disks.md#add-a-disk)).
- SnapRAID with more than 2 parity disks, or split parity.
