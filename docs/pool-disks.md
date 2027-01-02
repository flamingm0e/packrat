# Add, replace and remove disks

Guided flows change the disks of a pool Packrat manages (and **Remove a disk** for Btrfs, [below](#remove-a-disk-btrfs)): **Add a disk** (from the pool's card on the Storage page, or [`pkr pool add-disk`](cli.md#pkr-pool-add-disk)) and **Replace a disk** (from the disk's page, or [`pkr pool replace-disk`](cli.md#pkr-pool-replace-disk)). The pool has to be managed by Packrat: [adopt or import it](import-and-adopt.md) first, which changes nothing on it.

Both follow the [pool builder](create-pool.md)'s rules for the new disk: a blank disk, or a disk with old data after typing its serial (wiped in the plan). Disks in a pool, mounted, or holding the system are never offered. Both show the plan first, with every command and file change (files are backed up to `/etc/packrat/backup/` first), and run nothing until you type the pool's name (add) or the old disk's name (replace). Both need [managing mode](read-only-mode.md).

The quick steps run straight away. Long ones (copying a disk, rebuilding it, reshaping an array, resilvering) run as a **job**: it keeps going when you close the page or packratd restarts, it's on the [Jobs](jobs.md) page with its progress and log, and Packrat alerts you when it ends. No other job (a scrub, a sync) uses the pool's disks meanwhile.

## Add a disk

![Adding a disk: what it is for](images/disk-add-what.png)

1. **What for.** The choices depend on the pool:

   | Engine | Choices |
   |---|---|
   | SnapRAID + mergerfs | **Data disk**: more space. Formatted ext4, mounted next to the other data disks, added to `snapraid.conf` and to the mergerfs pool at once (no remount). It can't be larger than the smallest parity disk. **Parity disk**: survive one more failure (up to 2 parity disks); at least as large as the largest data disk. |
   | ZFS | **Another mirror** (or raidz group, as the pool has): as many same-size disks as the existing groups, for more space. **Another copy in a mirror**: the disk joins the smallest mirror (a resilver). **Hot spare**. Expanding a raidz needs OpenZFS 2.3 or later and isn't offered yet. |
   | Btrfs | **Add a disk**: any size, for more space. The disk gets one partition and joins with `btrfs device add`; a job then spreads the data onto it (`btrfs balance start --full-balance`, which rewrites everything: hours on a full pool, and the pool stays usable). **Make it raid1** (a pool whose data is single): the disk joins and the job converts data and metadata to raid1 (`-dconvert=raid1 -mconvert=raid1`); the plan checks the data fits. With a device missing, both are off: replace it instead. Only pools mounted under `/mnt`, `/srv` or `/media` are changed. |
   | mdadm | **Grow the array**: RAID 5 and 6 reshape onto the new disk (hours), then Packrat grows XFS, ext4 or Btrfs (`btrfs filesystem resize max`) when the reshape ends; RAID 1 gets another copy. **Spare**. A degraded array (a disk missing) can't grow: the new disk would only fill the empty slot, so **Grow** is off and **Spare** rebuilds onto the disk right away. Changing the RAID level isn't offered (do it from a terminal). |

2. **Disk.** Disks too small or too large for the choice are greyed out with the reason.
3. **Review.** The plan, a before/after of usable space and layout, and the name to type.

![Adding another mirror to a ZFS pool: the review](images/disk-add-review.png)

```console
$ sudo pkr pool add-disk mediaPool --for data --disks sdu --dry-run
Add sdu to mediaPool

What Packrat will run:
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000056
  sgdisk -n1:0:0 -t1:8300 /dev/disk/by-id/wwn-0x5000dec0de000056
  udevadm settle
  mkfs.ext4 -q -U 91dfcd35-b230-45c2-96e8-05ac2635eb61 -L mediaPool-d10 /dev/disk/by-id/wwn-0x5000dec0de000056-part1
  mkdir -p /mnt/data/disk10
  mount -t ext4 /dev/disk/by-id/wwn-0x5000dec0de000056-part1 /mnt/data/disk10
  ~ /etc/snapraid.conf
    + content /mnt/data/disk10/snapraid.content
    + data d10 /mnt/data/disk10/
      backup: /etc/packrat/backup/etc_snapraid.conf.20261205-083429
  ~ /etc/fstab
    + /dev/disk/by-id/wwn-0x5000dec0de000056-part1 /mnt/data/disk10 ext4 defaults,nofail 0 0
      backup: /etc/packrat/backup/etc_fstab.20261205-083429
  systemctl daemon-reload
  setfattr -n user.mergerfs.branches -v +>/mnt/data/disk10 /mnt/media/.mergerfs
  ~ /etc/packrat/pools.toml
    +   disk data disk d10  /mnt/data/disk10  filesystem 91dfcd35-b230-45c2-96e8-05ac2635eb61

  Usable       31.2 GiB → about 37.2 GiB
  Disks        7 data + 2 parity → 8 data + 2 parity

Note: New files can land on d10 straight away. They are protected after the next sync (nightly, or Sync now on the Maintenance page).

(dry run: nothing was changed)
```

The new disk's mount point and name follow its neighbors (`/mnt/data/disk6` → `disk7`, `d6` → `d7`). When the mergerfs line in `/etc/fstab` lists its folders one by one, the new one is added to it; a pattern such as `/mnt/data/*` already takes it in.

If a step fails, the disk steps that ran stay as they are, and `snapraid.conf`, `/etc/fstab` and Packrat's records go back to how they were, so the pool never names a disk that isn't in it.

## Replace a disk

During a ZFS resilver or md recovery, watch **Jobs** or `pkr job show ID`. Packrat keeps the disks reserved until recovery ends. For ZFS it checks the scan result, pool health and replacement disk before reporting success. If verification fails, inspect the pool before removing hardware.

Open the disk's page (from the Storage page) and press **Replace…**. Use it for a disk that's failing (SMART warnings, reallocated sectors) or already gone.

![Replacing a disk: copy it first, or rebuild](images/disk-replace-how.png)

1. **How.**
   - **Copy it first** (the old disk still works; recommended): the pool stays fully protected the whole time.
     - ZFS: `zpool replace` with the old disk still in.
     - mdadm: `mdadm --replace`, which copies the old disk and only then drops it. The job takes the old disk out only when the new one is a working member of the array. If it isn't, the job fails: keep the old disk in place and look at `mdadm --detail`.
     - Btrfs: `btrfs replace start` with the old disk still in; it lets the old disk go when the new one holds its data.
     - SnapRAID: the new disk is formatted and mounted in a temporary place, the old disk's files are copied with rsync in two passes (the disk leaves the mergerfs pool only for the second, short one), then the disks swap places, `/etc/fstab` and Packrat's record are updated. Parity covers the files meanwhile and nothing needs rebuilding. If the disks can't swap places (something has a file open on the old one, say), Packrat goes back: the old disk returns to the pool with all its files, and the job fails and says why. Once the last pass starts, the job can't be canceled. Files deleted while the first pass runs are fine (the second pass evens it out). If a copy fails, the job says where the new disk is still mounted, so you can unmount it and start again.
   - **Rebuild** (the old disk failed or is gone): ZFS resilvers and mdadm rebuilds the new disk from the rest of the pool; SnapRAID rebuilds the disk's files from parity (`snapraid fix`) and then checks them (`snapraid check -a`). Files changed since the last sync can't be rebuilt; the plan says when that was. Parity disks are always rebuilt this way, and their check reads the parity itself (`snapraid -d parity check`). Until a SnapRAID rebuild and its check have ended well, [syncs are skipped](maintenance.md#the-sync-guard). An mdadm disk that still works can't be taken out with a rebuild while the array resyncs, reshapes or recovers.
     - Btrfs: `btrfs replace start -r` reads only from the other copies, not the failing disk; a missing disk is replaced by its device ID.
     - mdadm: you can rebuild onto a new disk while the old one still works only if the array is healthy. In an array that's already degraded, taking a working disk out could lose it, so Packrat asks you to copy instead. A RAID 0 or linear array has no redundancy: its disks can't be replaced.
2. **New disk.** At least as large as the old one; for a SnapRAID data disk, no larger than the parity disks.
3. **Review.** The plan, and the old disk's name to type.
4. **Copy** or **Rebuild**: the job's progress, step by step. When it ends, take the old disk out: it's no longer part of the pool.

![The review on a phone](images/phone-disk-replace.png)

```console
$ sudo pkr pool replace-disk mediaPool sdc --with sdu --dry-run
Replace sdc in mediaPool with sdu (copy)

What Packrat will run:
  wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000056
  sgdisk -n1:0:0 -t1:8300 /dev/disk/by-id/wwn-0x5000dec0de000056
  udevadm settle
  mkfs.ext4 -q -U d72a3556-ce46-49c6-a0ef-de456512712c -L mediaPool-d4 /dev/disk/by-id/wwn-0x5000dec0de000056-part1
  mkdir -p /mnt/data/.new-disk4
  mount -t ext4 /dev/disk/by-id/wwn-0x5000dec0de000056-part1 /mnt/data/.new-disk4
  # then as a job (it keeps running without this page; see Jobs):
  env rsync -aHAX --info=progress2 /mnt/data/disk4/ /mnt/data/.new-disk4/
  setfattr -n user.mergerfs.branches -v -/mnt/data/disk4 /mnt/media/.mergerfs
  env rsync -aHAX --delete --info=progress2 /mnt/data/disk4/ /mnt/data/.new-disk4/
  umount /mnt/data/.new-disk4
  rmdir /mnt/data/.new-disk4
  umount /mnt/data/disk4
  mount -t ext4 /dev/disk/by-id/wwn-0x5000dec0de000056-part1 /mnt/data/disk4
  ~ /etc/fstab
    - /dev/disk/by-id/wwn-0x5000dec0de000004-part1 /mnt/data/disk4 xfs defaults 0 2
    + /dev/disk/by-id/wwn-0x5000dec0de000056-part1 /mnt/data/disk4 ext4 defaults,nofail 0 0
  ~ pools.toml: /mnt/data/disk4 is now filesystem d72a3556-ce46-49c6-a0ef-de456512712c
  setfattr -n user.mergerfs.branches -v +>/mnt/data/disk4 /mnt/media/.mergerfs

  d4           sdc → sdu
  Usable       31.2 GiB → 31.2 GiB

Note: Fully protected the whole time: parity still covers d4's files while they're copied. d4 leaves the mergerfs pool only for the last pass, so nothing new lands on it then.

(dry run: nothing was changed)
```

With `--rebuild` the SnapRAID job is instead:

```console
  # then as a job (it keeps running without this page; see Jobs):
  snapraid -c /etc/snapraid.conf -d d4 fix
  snapraid -c /etc/snapraid.conf -d d4 -a check
```

A step that fails stops the job there ("… failed; the steps after it didn't run"): nothing after it runs, and it isn't tried again by itself.

On Btrfs the new disk gets one partition, and devices are named by btrfs's device ID (`btrfs replace start -B 2 …-part1 /mnt/vault`). When the new disk is larger, the job grows the device to it (`btrfs filesystem resize 2:max`), and it tells udev the old disk is free.

After a ZFS or Btrfs replace, scrub the pool; after a SnapRAID rebuild, run a sync. Both are on the Maintenance page.

## Remove a disk (Btrfs)

A Btrfs pool can give a disk back: Btrfs moves the disk's data onto the others (`btrfs device remove`, a job: hours on a full disk; the pool stays usable), then the disk is blank. Open the disk's page and press **Remove from <pool>…**:

1. **Check.** Packrat shows whether the pool can do without the disk: enough disks left for its profile (raid1 needs 2, raid1c3 needs 3, raid1 metadata needs 2), room for the data on the others with 5% to spare, and nothing else running on the pool. When one fails it says why and offers **Add a disk** or **Replace** instead. The side card compares the pool now and without the disk: disks, profile, usable space, how many failures it survives, and how full it would be.
2. **Review.** The plan, and the disk's name to type.
3. **Moving data.** The job's progress: how much of the disk's data has moved, and the time left. You can close the page; the job is on the [Jobs](jobs.md) page and Packrat alerts you when it ends. Don't pull the disk until then.

![Removing a disk from a Btrfs raid1 of three disks: the checks](images/disk-remove.png)

From a terminal:

```console
$ sudo pkr pool remove-disk vault sdq --dry-run
Remove sdq from vault

What Packrat will run:
  # no commands on the pool
  # then as a job (it keeps running without this page; see Jobs):
  btrfs device remove 1 /mnt/vault
  udevadm trigger --action=change /dev/disk/by-id/wwn-0x5000dec0de000053-part1
  udevadm settle
  systemctl daemon-reload

  Usable       13.7 GiB → about 8.0 GiB
  Disks        3 → 2

Note: Btrfs first moves everything on sdq onto the other disks: hours on a full disk, and the pool stays usable. Then the disk is blank and free for something else.

(dry run: nothing was changed)
```

The disk keeps its empty partition, so the builder offers it as an old disk (type its serial to use it again).

Why the `udevadm` and `systemctl daemon-reload` steps: Btrfs writes and wipes its devices from inside the kernel (replace, add, remove), and udev doesn't notice by itself. Packrat asks udev to look again, so the pool can be mounted again at once, and reloads systemd, so the pool's mount is no longer tied to the disk that left: otherwise wiping or pulling that disk later would make systemd unmount the pool. Replacing and adding a disk do the same.

## Find the disk: blink its bay LED

**Blink bay LED** on a disk's page (and on the replace screens) lights the identify LED of the disk's bay, so you pull the right one. It uses `ledctl` from the `ledmon` package, which Packrat installs the first time (managing mode). Not every backplane or controller has identify LEDs; when the bay has none, Packrat says so and you find the disk by its serial, shown next to the button.

When it works, Packrat answers "The LED of sdc's bay is blinking (serial …)"; turn it off again with `pkr disk locate sdc --off` or the same button. On a machine without identify LEDs (here, the virtual test machine):

```console
$ sudo pkr disk locate sdc
pkr: this disk's bay has no LED Packrat can blink (/dev/disk/by-id/wwn-0x5000dec0de000004: device not supported). Not every backplane or controller has identify LEDs; find the disk by its serial, PRDEV-d4
```

## Not yet supported

- Expanding a raidz one disk at a time (OpenZFS 2.3), removing a vdev, and adding log, cache or special devices.
- Changing an mdadm array's RAID level, and growing RAID 10.
- raid1c3 conversions and balance filters on Btrfs.
- SnapRAID: more than 2 parity disks, split parity, and replacing a disk with one on another filesystem than ext4.
