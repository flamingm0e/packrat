# Import and adopt pools

Packrat only maintains pools you hand over to it. Until then it shows them, and nothing more. There are two ways to hand a pool over:

| | When | What Packrat does |
|---|---|---|
| **Adopt** | The pool is already running on this system (imported and mounted), as on most existing NAS boxes | Records it in Packrat's config. **No commands run on the pool**; fstab, mount units and `snapraid.conf` are not touched. The exception is an mdadm array that runs but isn't mounted, which adopting can [mount](#mounting-an-array-that-already-runs). |
| **Import** | A ZFS pool that is exported, an mdadm array that is not assembled, a SnapRAID array whose disks are not mounted, or a Btrfs filesystem that isn't mounted, for example disks moved from another machine or a fresh reinstall | Runs the import commands you review first, then records the pool. |

Open **Storage › Import or adopt…** in the web UI, or use `pkr pool scan`, `pkr pool adopt` and `pkr pool import`. Both show the same plan.

**What you review is what runs.** Each plan has a revision covering its exact commands and file changes. Apply runs only that plan: if something changed in between (a cron file edited, a disk gone), nothing runs and you get the new plan to review instead. Once started, an apply runs to its end even if the browser or `pkr` goes away, so it never stops halfway.

> In [read-only mode](read-only-mode.md) you can open everything on this page and see every plan, but the Import and Adopt buttons stay off. Switch to managing to apply.

## Adopting a running pool

![Adopting a ZFS pool](images/import-adopt.png)

Pick the pool on the left. The panel shows its disks, three options and, if there are any, the schedules that already exist for it:

- **Alert me about this pool:** degraded disks, errors, low space, scrub and sync results.
- **Let Packrat run maintenance:** scrubs, checks and syncs on Packrat's schedule.
- **Disable the old schedule when Packrat takes over:** ticked by default when the pool has active schedules (with `pkr`, add `--disable-old-schedule`); see [Existing schedules](#existing-schedules).

**What Packrat will change** lists exactly what will be written. For an adopt that is Packrat's own `pools.toml`, plus any cron file you asked it to edit. The line under it is the same thing as a `pkr` command.

```console
$ sudo pkr pool adopt mediaPool --dry-run
Adopt mediaPool (snapraid)

What Packrat will change:
  # no commands on the pool
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "mediaPool"  engine = "snapraid"  how = "adopted"
    +   alerts = true  maintenance = "packrat"

Note: No commands run on the pool. Packrat records it and starts looking after it.

(dry run: nothing was changed)
```

Without `--dry-run`, `pkr` shows the plan and asks `Apply this plan? [y/N]`. Add `--yes` to skip the question in scripts.

## Mounting an array that already runs

After a reinstall, or when disks move from another machine, Linux often assembles mdadm arrays by itself but doesn't mount them. The array is healthy, yet its files are nowhere to be seen. Storage and `pkr pool list` say **Not mounted** for such an array, and leave it out of the totals:

![Storage with an array that isn't mounted](images/storage-not-mounted.png)

- An array Packrat doesn't manage yet has **Adopt and mount…** on its card.
- One it already manages has **Mount…**, which keeps its settings.

![Adopting and mounting an array](images/import-mount-array.png)

The options are:

- **Name in Packrat:** what Packrat calls the array (adopting only). The array itself isn't renamed: Linux still calls it `md127`.
- **Mount it now:** ticked. Without it, Packrat looks after the array, but its files stay out of reach.
- **Mount point:** an empty folder under `/mnt`, `/srv` or `/media`, `/mnt/<name>` unless you change it. Packrat makes it if it isn't there.
- **Mount it at boot:** ticked. Adds an `/etc/fstab` line by the filesystem's UUID, because `md126` and `md127` can swap at a restart. A missing array never stops the system booting, and Docker waits for the mount.
- **Mount read-only first:** browse and check your files before anything can be written. No journal or log is replayed, so changes from just before an unclean shutdown may be missing. Packrat's maintenance waits until the array is read-write: unmount it, take the read-only options out of its `/etc/fstab` line, and mount it again.

With `pkr`, nothing is mounted by `adopt` unless you give `--mount`:

```console
$ sudo pkr pool adopt md127 --as photos --mount /mnt/photos --persist --dry-run
Adopt photos (mdadm)

What Packrat will run:
  mkdir -p /mnt/photos
  mount -t btrfs /dev/disk/by-uuid/57407e5a-4a6f-4a48-b6b4-ff03b7eec6d7 /mnt/photos
  ~ /etc/fstab
    + UUID=57407e5a-4a6f-4a48-b6b4-ff03b7eec6d7 /mnt/photos btrfs defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service 0 0
  systemctl daemon-reload
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "photos"  engine = "mdadm"  how = "adopted"
    +   alerts = true  maintenance = "waiting"  # until the old schedules are disabled
    +   mount = "/mnt/photos"

Note: Packrat maintenance stays off until the existing schedules are disabled, so the pool is never maintained by two schedulers.

(dry run: nothing was changed)
```

For an array Packrat already manages, use `sudo pkr pool mount archive --persist`.

The filesystem has to be ext4, XFS or Btrfs, directly on the array. The array is never stopped, reassembled or renamed, and nothing is formatted. If the filesystem already has an `/etc/fstab` line, that line is used and none is added. If a step fails, the array is unmounted again and the file changes are undone. Packrat refuses to mount when:

- the folder isn't empty, or something else is mounted there or has an `/etc/fstab` line for it; This goes for SnapRAID too: the pool's folder and each disk's;
- the array has failed (a degraded one can be mounted, with a warning);
- another device has a filesystem with the same UUID, such as a copy;
- the filesystem is Btrfs and the kernel can't mount it.

## Btrfs on an mdadm array

A Btrfs filesystem whose only device is an mdadm array is part of the array's pool: one entry on Storage, with the array's name, Btrfs's size and use, and both layers' health. The card has **Check now** and **Scrub now**, and **Subvolumes and snapshots**. Disks are [added and replaced](pool-disks.md) through the array.

![An mdadm array with Btrfs on it, with a scrub's finding](images/storage-btrfs-array.png)

A Btrfs filesystem over several devices, even several arrays, is a pool of its own.

### An array recorded twice

Before this, the filesystem was listed as a second pool, and you may have adopted both. Import and adopt then says **Managed · recorded twice** for the array. The array's record counts from now on: the check and the scrub both run on it, once. **Merge** (or `pkr pool merge`) removes the second record:

![Removing the second record of an array](images/import-merge.png)

- The filesystem's scrub schedule and the old schedules Packrat turned off for it move to the array's record.
- Snapshot plans that name its subvolumes by the old name (`archive-fs/photos`) get the array's (`archive/photos`). Until then the old name keeps working.
- Nothing is done to the array or its files, and snapshots already taken stay in their plans.

Mounting the array with **Mount…**, adopting it, or destroying it takes the second record away too.

## Importing a ZFS pool

Exported ZFS pools are found with `zpool import` (Packrat only runs that scan when the disks show ZFS members that aren't in an imported pool). The options are:

- **Pool name:** change it to rename the pool on import.
- **Import read-only first:** browse and check your files before anything can be written. Packrat's maintenance waits until the pool is read-write (`zpool set readonly=off` isn't possible on an imported pool: export it and import it again without read-only).
- **Force import:** needed when the pool was last used by another host and not exported. Packrat warns you; make sure the other machine is off.
- **Upgrade pool features:** off by default. An upgraded pool may not import on the old system again.

```console
$ sudo pkr pool import tank --as archive --read-only --dry-run
Import archive (zfs)

What Packrat will run:
  zpool import -d /dev/disk/by-id -o readonly=on tank archive
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "archive"  engine = "zfs"  how = "imported"
    +   alerts = true  maintenance = "packrat"
```

When the exported pool has the same name as one already running (an old NAS's `tank` next to this one's), its ID gets the pool's numeric id (`zfs-tank-1234567890`), `pkr pool import tank` picks the one that isn't running, and Packrat imports it by that numeric id. It has to get another name (`--as`). Two exported pools with the same name, with none of that name running, also get their numeric ids in their IDs; import either by that ID (`pkr pool import zfs-vault-1234567890`), with or without `--as`.

Datasets, snapshots and properties come across as they are, with their own mount points. ZFS remembers the pool at boot through its cache file.

### Encrypted datasets

With **Ask for keys for encrypted datasets** on (`--load-keys`), Packrat unlocks encrypted datasets right after the import:

- datasets whose key is in a key file (`keylocation=file://…`) are unlocked straight away;
- for datasets with a passphrase, the result shows an **Unlock** form, and `pkr` asks for each passphrase.

Encrypted datasets also lock again whenever the system restarts. A pool with locked datasets shows **Locked** on the Storage page, with the same form:

![A pool with a locked encrypted dataset](images/storage-locked.png)

Unlocking runs `zfs load-key <dataset>` and then `zfs mount -R <dataset>`, which mounts the dataset and the ones under it. The passphrase goes straight to `zfs` on its standard input. Packrat never stores it, logs it or sends it back. A wrong passphrase leaves the dataset locked. From a terminal:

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

Add a dataset name (`pkr pool unlock NASPool NASPool/secure`) to unlock only that one. Unlocking needs managing mode.

## Importing an mdadm array

![Importing an mdadm array](images/import-mdadm.png)

Packrat finds unassembled arrays from the superblocks of `linux_raid_member` partitions that are in no running array, and assembles them **from those member devices only**, by their stable `/dev/disk/by-id` paths, so no other disk is read. A member with no `/dev/disk/by-id` name stops the plan with an error naming it: Packrat never names a disk as `/dev/sdX`, which can point at another disk after a reboot. The options are:

- **Array name:** the array becomes `/dev/md/<name>`, so it keeps a stable name instead of `md127`.
- **Mount point:** where to mount it (under `/mnt`, `/srv` or `/media`). Leave it empty to only assemble.
- **Check the filesystem before mounting:** `fsck -n`, which reports problems but changes nothing.
- **Mount read-only first:** mounts with `-o ro,norecovery` (and the same in `/etc/fstab` when remembered at boot), so not even the filesystem's journal is replayed. If the array wasn't shut down cleanly, the most recent changes in the journal aren't visible until you mount it read-write. ext4, XFS and Btrfs can mount this way; any other filesystem fails to mount instead of being written to.
- **Remember this array at boot:** adds an `ARRAY` line to `mdadm.conf` and a `nofail` line to `/etc/fstab` (a missing array never stops the system booting), then rebuilds the initramfs.

```console
$ sudo pkr pool import md/fast --mount /srv/fast --fsck --persist --disable-old-schedule --dry-run
Import fast (mdadm)

What Packrat will run:
  mdadm --assemble /dev/md/fast --uuid=7015473a:efd9ff25:3ae612c8:2e4ccff4 /dev/disk/by-id/wwn-0x5000dec0de000042-part1 /dev/disk/by-id/wwn-0x5000dec0de000041-part1
  fsck -n /dev/md/fast
  mkdir -p /srv/fast
  mount /dev/md/fast /srv/fast
  ~ /etc/mdadm.conf
    + ARRAY /dev/md/fast UUID=7015473a:efd9ff25:3ae612c8:2e4ccff4
  ~ /etc/fstab
    + /dev/md/fast /srv/fast auto defaults,nofail 0 0
  systemctl daemon-reload
  dracut -f
  systemctl disable --now raid-check.timer
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "fast"  engine = "mdadm"  how = "imported"
    +   alerts = true  maintenance = "packrat"
    +   mount = "/srv/fast"

(dry run: nothing was changed)
```

When you apply, Packrat runs the steps in order and **stops at the first one that fails**. The result lists every step with ✓ or ✗; the steps before a failure stay done.

![The result of an mdadm import](images/import-done.png)

## Importing a Btrfs filesystem

![Importing a Btrfs filesystem](images/import-btrfs.png)

A Btrfs filesystem on attached disks that isn't mounted shows as **Not mounted**. Packrat knows it from the disks' labels (lsblk), without reading the disks. Importing mounts it by its UUID (`/dev/disk/by-uuid/…`), and the kernel brings in all its devices. The options are:

- **Mount point:** where to mount it (under `/mnt`, `/srv` or `/media`; `/mnt/<label>` by default). The folder must be empty, and nothing else may mount there.
- **Mount read-only first:** mounts with `-o ro,rescue=nologreplay` (and the same in `/etc/fstab` when it's remembered at boot). `ro` alone isn't enough on Btrfs: it would still replay a pending tree log, which writes to the disks; with `rescue=nologreplay` nothing is written.
- **Mount it at boot:** adds an `/etc/fstab` line by UUID with `nofail`, so a missing disk never stops the system booting.

If a device is missing, the mount fails and nothing changes: Packrat never mounts a Btrfs filesystem degraded. Subvolumes and snapshots come across as they are.

The plan first loads the kernel's Btrfs module (`modprobe btrfs`) and registers every Btrfs device with it (`btrfs device scan`): when the module is loaded after the disks appeared (for example right after installing it), the kernel hasn't seen the other devices of a raid1 yet, and the mount would fail with a device "missing". If the running kernel has no Btrfs module installed (on AlmaLinux it comes with `kernel-modules`), the import is refused with what to install; [Storage tools](getting-started.md) adds it.

```console
$ sudo pkr pool import fastPool --mount /mnt/fast --persist --dry-run
Import fastPool (btrfs)

What Packrat will run:
  modprobe btrfs
  btrfs device scan
  mkdir -p /mnt/fast
  mount -t btrfs /dev/disk/by-uuid/0b41b9f9-cd2e-4236-afa6-9d90b88f24b4 /mnt/fast
  ~ /etc/fstab
    + UUID=0b41b9f9-cd2e-4236-afa6-9d90b88f24b4 /mnt/fast btrfs defaults,nofail 0 0
  systemctl daemon-reload
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "fastPool"  engine = "btrfs"  how = "imported"
    +   alerts = true  maintenance = "packrat"
    +   mount = "/mnt/fast"

Note: Subvolumes and snapshots come across as they are, under /mnt/fast. If a device is missing, the mount fails and nothing changes: Packrat doesn't mount a Btrfs filesystem degraded.

(dry run: nothing was changed)
```

A mounted Btrfs filesystem is adopted like any running pool. Packrat recognizes it by its UUID, so relabeling it doesn't lose the record. Its maintenance is a monthly scrub (see [Maintenance](maintenance.md)).

## Importing a SnapRAID array from its disks

After a reinstall, or with disks from another machine, a SnapRAID array is just a set of unmounted disks. Packrat can find it there.

**1. Look on the disks.** The Import page says how many unmounted disks could hold an array. Press **Look on disks**, or run `pkr pool scan --probe`. Packrat looks into every unmounted XFS or ext4 filesystem that is in no other pool and not on the system disk. For each one it:

- mounts it read-only for a moment in `/run/packrat/probe/`, with journal replay off (`ro,norecovery` for XFS, `ro,noload` for ext4), so not one block is written;
- lists its top folder, reading `snapraid.conf` if there is one and the first 64 KiB of a `*.content` file;
- unmounts it.

This works in read-only mode too. It wakes spun-down disks, so it only runs when you ask. The kernel log notes each XFS mount "in no-recovery mode"; that is expected.

SnapRAID's content file lists every data disk's name and filesystem UUID, and every parity disk's UUID. So Packrat can tell which disk is which even when no `snapraid.conf` survived:

```console
$ sudo pkr pool scan --probe
…
Unmounted disks looked into (2026-12-04 14:20)
PARTITION  FS   LABEL    SIZE     FOUND
sda1       xfs  d1       4.0 GiB  snapraid.content
sdb1       xfs  parity1  8.0 GiB  snapraid.parity
…

snapraid (6 data + 2 parity). Config sources: From content files · Upload file · Map by hand
  data     d1         sda    content ✓
  data     d2         sde    content ✓
  …
  parity   parity     sdb    snapraid.parity ✓
  parity   2-parity   sdh    snapraid.parity ✓
```

**2. Choose where the config comes from.**

| Source | When | Mount points |
|---|---|---|
| **Found on sdX1** | A `snapraid.conf` was at the top of one of the disks | The ones in that config (they must be under `/mnt`, `/srv` or `/media`) |
| **From content files** | No config on the disks (the usual case: it lived in `/etc`) | `/mnt/disks/<name>` for data, `/mnt/parity/<level>` for parity |
| **Upload file** | You kept a copy of the old `snapraid.conf` | The ones in that file |
| **Map by hand** | No content files, or you want other names | `/mnt/disks/<name>`, `/mnt/parity/<level>` |

![A SnapRAID array found on its disks](images/import-snapraid.png)

With **Map by hand**, pick each disk's role (data with a name, parity, 2-parity, …, or not in the array). It starts from what the probe found:

![Mapping SnapRAID disks by hand](images/import-snapraid-map.png)

When Packrat writes a new `snapraid.conf` (from content files or a hand mapping), your old exclude rules are gone: they are not stored on the disks. Add them before the first sync.

**3. Options.**

- **Pool name** and **Pooled mount point:** the mergerfs pool (default `media` at `/mnt/media`).
- **mergerfs create policy** and **Keep free per disk:** default `epmfs`, and Keep free left empty (`--min-free` left out from `pkr`): `20G`, or `1G` when a data disk is under 400 GB, as for a new pool (20G would leave no small disk able to take a file). The plan shows the value it uses.
- **Spin down idle disks** (`--spindown 20m`), off unless you tick it: see [Spin down idle disks](spin-down.md).
- **Run snapraid diff before the first sync** (`--diff-first`): lists what changed since the last sync, so you can spot missing or deleted files first. Its output appears in the result.
- **Mount data disks read-only first** (`--read-only`): `-o ro,norecovery`, also in fstab, so not even the journal is replayed. Maintenance waits until the data disks are mounted read-write (remove `ro,norecovery` from their fstab lines and remount them).

**Parity disks are always mounted read-only** until Packrat's first sync, which switches them to read-write.

**4. What it does.** The plan mounts every disk by its `/dev/disk/by-id` name, pools the data disks with mergerfs (with `posix_acl=true`, so share access by user and group applies), writes `/etc/snapraid.conf`, and adds the disks and the pool to `/etc/fstab` with `nofail` (a missing disk never blocks booting):

```console
$ sudo pkr pool import snapraid --as media --mount /mnt/media --from-content --diff-first --dry-run
Import media (snapraid)

What Packrat will run:
  mkdir -p /mnt/disks/d1
  …
  mount -t xfs /dev/disk/by-id/wwn-0x5000dec0de000001-part1 /mnt/disks/d1
  …
  mount -o ro -t xfs /dev/disk/by-id/wwn-0x5000dec0de000011-part1 /mnt/parity/1
  mount -o ro -t xfs /dev/disk/by-id/wwn-0x5000dec0de000012-part1 /mnt/parity/2
  mkdir -p /mnt/media
  ~ /etc/snapraid.conf
    + parity /mnt/parity/1/snapraid.parity
    + 2-parity /mnt/parity/2/snapraid.parity
    + content /var/snapraid/snapraid.content
    + content /mnt/disks/d1/snapraid.content
    …
    + data d1 /mnt/disks/d1/
    …
  mkdir -p /var/snapraid
  ~ /etc/fstab
    + # Packrat: SnapRAID media
    + /dev/disk/by-id/wwn-0x5000dec0de000001-part1 /mnt/disks/d1 xfs defaults,nofail 0 0
    …
    + /dev/disk/by-id/wwn-0x5000dec0de000011-part1 /mnt/parity/1 xfs defaults,nofail,ro 0 0
    …
    + /mnt/disks/d1:…:/mnt/disks/d6 /mnt/media mergerfs cache.files=off,…,fsname=media,nofail 0 0
  systemctl daemon-reload
  systemctl start mnt-media.mount
  snapraid diff
  ~ /etc/packrat/pools.toml
    + [[pool]] name = "media"  engine = "snapraid"  how = "imported"
    +   alerts = true  maintenance = "packrat"
    +   mount = "/mnt/media"

Warning: The last sync was 3 days ago. Files changed since then are not covered by parity until the next sync.
```

The other config sources, from a terminal:

```console
$ sudo pkr pool import snapraid --snapraid-config sdb1:/snapraid.conf     # found on that disk
$ sudo pkr pool import snapraid --snapraid-config ./old-snapraid.conf     # a file on this machine
$ sudo pkr pool import snapraid --map sda1=d1,sde1=d2,sdb1=parity          # by hand
```

mergerfs starts from its fstab entry under systemd's mount unit (`systemctl start mnt-media.mount`), so restarting Packrat never unmounts the pool.

Packrat handles one SnapRAID array per system: if `/etc/snapraid.conf` already exists, adopt that array instead. Every disk named in the config must be found. A disk the content file knows is found only by its filesystem UUID, never by its label, so a replacement disk that carries the old label is not taken for it. If one is missing, connect it or map the disks by hand. No two disks may be mounted on the same or nested folders. Content files with their own names (not `snapraid.content`) keep those names in a rebuilt config. The probe result is kept until the import mounts the disks or packratd restarts; after that, look again.

## A managed pool that isn't running

A pool Packrat manages can stop running: an mdadm array or a Btrfs filesystem that wasn't set to come up at boot, or a ZFS pool someone exported. Storage shows it as **Not imported**, and on Import and adopt it says **Managed · not running**. **Import** brings it back the same way as a first import (the same options for that engine), but keeps its record: its name, alerts, maintenance, and the old schedules Packrat turned off stay as they were; only what the import decides (where it's mounted) is updated. The plan says so. **Stop managing instead** is there if you'd rather let it go. From a terminal, `pkr pool scan` lists it as `managed, not running`, and `pkr pool import <pool>` brings it back (add `--persist` so an mdadm array or a Btrfs filesystem comes up at boot from then on). A managed pool that is running can't be imported again.

## Existing schedules

Many NAS boxes already scrub or sync from cron or a systemd timer. Packrat finds them, so a pool is **never maintained by two schedulers at once**. It looks in:

- root's crontab, `/etc/crontab` and `/etc/cron.d/*`
- the scripts cron runs: `/etc/cron.hourly`, `daily`, `weekly`, `monthly`, and any folder a cron line passes to `run-parts` (for example `/etc/periodic/daily`)
- enabled systemd timers (following each timer to the service it starts)

and recognizes `zpool scrub` / `zpool trim` (for one pool, several, or all of them with `-a`), `btrfs scrub start` on the filesystem's folder or device (also for Btrfs on an mdadm array, and folders with spaces in their name), Debian's `/usr/lib/zfs-linux/scrub` and `trim` scripts, `snapraid sync|scrub|…` (with options such as `-c /etc/snapraid.conf`), `snapraid-runner`, and mdadm's `raid-check`, `checkarray` and `mdcheck`.

Packrat never edits scripts. If one of them maintains the pool, **Disable the old schedule** leaves it alone and says so; Packrat's maintenance waits until you remove those lines, then starts by itself within a minute.

Each schedule shows its state:

| State | Meaning |
|---|---|
| active | It runs today. |
| never runs: script missing | It points at a script that doesn't exist on this system (for example a Debian path on AlmaLinux). |
| → disabled | It will be turned off when you press Adopt or Import. |
| disabled by Packrat | Packrat turned it off earlier. |

If a pool has active schedules and you leave **Disable the old schedule** off, Packrat records the pool with maintenance **waiting**: it alerts, but runs no maintenance until the old schedule is gone. With the option on:

- cron lines are commented out with a marker, `#packrat-disabled(<pool>) …`, and the whole file is first copied to `/etc/packrat/backup/`;
- timers are turned off with `systemctl disable --now`.

One line or timer can cover several pools, such as `zpool scrub tank archive`. Turning it off for one pool turns it off for all of them, so the plan names the others Packrat doesn't maintain: adopt those too, or schedule them yourself. When you stop managing a pool, a shared schedule stays off while Packrat still maintains another pool it covers. A pool you adopted with maintenance off doesn't count: the schedule comes back.

```console
$ sudo pkr pool scan
POOL       ENGINE    STATE          PACKRAT     OLD SCHEDULES
NASPool    zfs       ONLINE         can adopt   2 found, 0 active
md/fast    mdadm     not assembled  can import  1 found, 1 active
mediaPool  snapraid  configured     can adopt   none

NASPool: existing schedules
  [never runs: script missing] scrub · every ZFS pool (root crontab)
      24 0 8-14 * * if [ $(date +\%w) -eq 0 ] && [ -x /usr/lib/zfs-linux/scrub ]; then /usr/lib/zfs-linux/scrub; fi
  [never runs: script missing] trim · every ZFS pool (root crontab)
      24 0 1-7 * * if [ $(date +\%w) -eq 0 ] && [ -x /usr/lib/zfs-linux/trim ]; then /usr/lib/zfs-linux/trim; fi

md/fast: existing schedules
  [active] check · every array (raid-check.timer)
      /usr/sbin/raid-check
```

## If a step fails

Packrat stops at the first step that fails and undoes, newest first, what it can: old timers go back on (or off), edited files (crontabs, and `fstab` or `mdadm.conf` when no storage came up) get their earlier content back, and the pool record is taken back. A file someone changed in the meantime is left alone and marked. Storage that already came up (an imported pool, an assembled array, mounted disks) is **not** taken down: it keeps running, with its `fstab` and `mdadm.conf` lines so it comes up at boot, and the result says to **adopt** it to finish. A wrong passphrase at the end of a ZFS import leaves the pool imported and managed, with the datasets locked.

```console
$ sudo pkr pool adopt NASPool --disable-old-schedule --yes
…
  ok   ~ /var/spool/cron/root
  FAIL ~ /etc/packrat/pools.toml
       open /etc/packrat/.pools.toml.700237024: operation not permitted

Undone:
  ok   restore /var/spool/cron/root

pkr: Stopped at the failure. The steps done before it were undone: nothing is left changed.
```

The Import page shows the same: the steps, what was undone, and where it leaves the system.

## Stop managing a pool

To hand a pool back, select it on the Import page (it shows **Managed by Packrat**) and press **Stop managing**, or run:

```console
$ sudo pkr pool unmanage NASPool
```

Nothing is done to the pool: it stays imported and mounted. Packrat forgets it, and the schedules it turned off come back: the cron lines are uncommented and the timers re-enabled. If another pool Packrat manages relies on the same schedule being off (for example a "scrub every ZFS pool" line or timer), it stays off and passes to that pool; the plan says so. A pool you adopt after another one already turned such a timer off takes it over too, so the timer comes back only when the last pool it covers is let go.

To mount a filesystem on a disk outside a pool, see [Mount a single disk](single-disk.md).

## Not yet supported

- SnapRAID: split parity (several files per parity level), and disks with filesystems other than XFS and ext4 in the disk probe.
- Btrfs: mounting degraded (with a device missing), and renaming (relabeling) on import.
