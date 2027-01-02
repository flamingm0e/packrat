# A single disk

A disk in no pool (**Unassigned**) can be used on its own: an old backup disk you want to copy from, a USB disk to back up to, a scratch disk. On **Storage**, find it under **Single disks** and click **Format or mount…**. The same button is on **Storage › Disks**: beside **Unassigned** in the table, and with the disk's details when you click its bay. It opens the disk's page, where the **Not in a pool** card offers what fits the disk.

![Storage: an unassigned disk under Single disks, with Format or mount…](images/storage-unassigned.png)

A single disk has no redundancy: if it fails, what's on it is lost. For anything you can't lose, make a [pool](create-pool.md).

## Mount a disk that has files on it

When the disk holds a filesystem Packrat mounts (XFS, ext4, ext3, ext2, exFAT or FAT), the card offers to **mount it as it is**. Nothing on the disk changes.

![An unassigned disk with an exFAT filesystem, and the plan to mount it](images/disk-mount.png)

- **Filesystem:** when the disk has several filesystems, pick which one to mount (`pkr disk mount` with `--partition sdj2`).
- **Mount at:** `/mnt/disk/<label>` by default; any empty folder under `/mnt`, `/srv` or `/media` (`--mount DIR`, for `pkr disk format` too).
- **Access:** read-write, or **read-only** to look and copy off without any chance of changing it. Read-only doesn't replay the journal of an XFS or ext3/ext4 filesystem that wasn't cleanly unmounted (`norecovery`, `noload`), since that writes to the disk: such a disk shows its files as they were last written out, which can miss the newest changes. Mount it read-write to replay the journal.
- **At boot:** mount it again at every start (an `/etc/fstab` line by the filesystem's UUID), or **only until restart**. The fstab line has `nofail`, so the NAS still starts when the disk isn't plugged in, and `x-systemd.before=docker.service`, so Docker waits for the disk (up to 10 seconds when it's missing) and a stack on it doesn't start on an empty folder. Disks mounted by an earlier Packrat don't have that second option: unmount and mount the disk again, or add it to the line yourself.
- exFAT and FAT keep no Linux owners: root writes, and everyone who can open it reads.
- Not here: **Btrfs** (it can span several disks, so it comes in through [Import](import-and-adopt.md)), members of an mdadm array or a ZFS pool (also Import), and **NTFS**, which Packrat doesn't mount.

```console
$ sudo pkr disk mount sdp --read-only
Mount /mnt/disk/travel

What Packrat will run:
  $ mkdir -p /mnt/disk/travel
  ~ /etc/fstab
    + UUID=… /mnt/disk/travel exfat defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service,umask=0022,ro 0 0
  $ systemctl daemon-reload
  $ mount /mnt/disk/travel
…
```

If two partitions have the same filesystem UUID, choose **only until restart** (`pkr disk mount` with `--once`) or disconnect the clone before setting up a boot mount. Packrat also recognizes existing `PARTUUID` entries in `/etc/fstab` even when the partition is currently unmounted.

## Format a blank disk

The format review checks persistent fstab entries even for unmounted partitions, including `/dev/disk/by-uuid/` and `/dev/disk/by-label/` paths. If Packrat reports an entry, check what uses that filesystem before repurposing the disk.

When nothing is on the disk, the card offers to **format it** as one filesystem over the whole disk: **XFS** (the default), **ext4**, or **exFAT**, which Windows and macOS read and write too (Packrat installs `exfatprogs` the first time). Give it a name: it becomes the filesystem's label and the mount point, `/mnt/disk/<name>`.

![A blank disk, and the plan to format it as XFS](images/disk-format.png)

The plan makes one partition (with a partition ID Packrat chooses, so the fstab line can name it before it exists), formats it, and mounts it at boot by that ID, with `nofail`. A disk with old signatures on it (an old array member, an old filesystem) is formatted only after you type its serial, as in the pool builder. The disk is always named by its `/dev/disk/by-id` path.

```console
$ sudo pkr disk format sdu --name backups
Format and mount /mnt/disk/backups

What Packrat will run:
  $ wipefs --no-act -q -a /dev/disk/by-id/wwn-0x5000dec0de000051
  $ sgdisk -n1:0:0 -t1:8300 -u1:048cad31-… /dev/disk/by-id/wwn-0x5000dec0de000051
  $ udevadm settle
  $ mkfs.xfs -L backups /dev/disk/by-id/wwn-0x5000dec0de000051-part1
  $ mkdir -p /mnt/disk/backups
  ~ /etc/fstab
    + PARTUUID=048cad31-… /mnt/disk/backups xfs defaults,nofail,x-systemd.device-timeout=10s,x-systemd.before=docker.service 0 0
  $ systemctl daemon-reload
  $ mount /mnt/disk/backups

Warning: Erases everything on sdu. A single disk has no redundancy: if it fails, what's on it is lost.

This erases sdu. Type backups to format it:
```

Packrat checks for the partitioning and formatting tools before erasing anything. For exFAT it checks the formatter after the planned package installation. If a tool is missing, install it and repeat the review.

## Once it's mounted

A mounted single disk shows under **Single disks** on the Storage page, and under **Other** on Storage › Disks. Share a folder on it ([Shares](shares.md); not on exFAT or FAT, which keep no permissions, or a disk mounted read-only), open it in [Files](files.md), or back up to it: **Browse…** in [Backups](backups.md) and [Sync jobs](sync.md) offers it after the pools. Restores from restic go onto it too, but not onto exFAT or FAT. Docker's [New stack](docker.md#new-stack) can keep a stack on it, except on exFAT or FAT.

![A single disk mounted at /mnt/disk/scratch](images/disk-single.png)

Pause any enabled rsync or rclone jobs and restic plans using this disk (a plan that backs it up, or whose repository is on it), and wait for active transfers and backups to finish before unmounting: Packrat refuses until then.

**Unmount…** on its page (or `pkr disk unmount /mnt/disk/scratch`) unmounts it and removes its fstab line; nothing on the disk changes, and the empty mount point stays. The disk shows as Unassigned again, ready to unplug, mount again or use in a pool. Packrat refuses while a share is on it (stop sharing it first) or a stack it manages has its folder there (stop it and stop managing it first), and `umount` refuses while something has files open there. It also refuses while a running container has a folder of the disk mounted, and names it, or when Docker can't be asked.

## Screenshots

On the dev VM, in managing mode: `pkr disk format <new6> --name scratch`; `pkr disk format <new5> --name travel --fs exfat`, then `pkr disk unmount /mnt/disk/travel`; `new1` stays blank (`<newN>` is the disk with serial `PRDEV-newN`). Then `make docs-screenshots SHOTS="storage-unassigned disk-mount disk-format disk-single"`.
