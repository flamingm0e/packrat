# Btrfs subvolumes and snapshots

A Btrfs pool's folders can be **subvolumes** (an mdadm array [with Btrfs on it](import-and-adopt.md#btrfs-on-an-mdadm-array) counts as one): each one can be snapshotted, made read-only, and get its own compression. Open a Btrfs pool's **Subvolumes and snapshots** from its card on the Storage page, or use [`pkr subvolume`](cli.md#pkr-subvolume). Like ZFS [datasets](datasets.md), every change shows its plan first, with the commands, and runs only when you apply it; changes need [managing mode](read-only-mode.md) and a pool Packrat manages, mounted under `/mnt`, `/srv` or `/media` from the top of the filesystem (as Packrat creates and imports them).

![A Btrfs pool's subvolumes: settings and snapshots of photos](images/subvolumes.png)

The tree shows every subvolume and how many snapshots it has. Btrfs can't show a subvolume's size without quotas (not yet supported), so the page shows the pool's total.

## Settings

- **Compression**: the mount's (gray, from the pool's `compress=` option), or `none`, `zstd:1`, `zstd:3` or `lzo` set on the subvolume (`btrfs property set … compression`). It applies to files written from then on.
- **Copy-on-write**: on for most subvolumes (checksums, snapshots). It's turned off only when the subvolume is created with the **VM images & databases** preset (`chattr +C`).
- **Read-only**: a read-only subvolume refuses every write, from shares and containers too.

## New subvolume

**New subvolume** (at the top of the pool) or **New subvolume inside** the one selected. **Tuned for** picks what's set after `btrfs subvolume create`:

| Preset | What it sets |
|---|---|
| General files | nothing: compressed like the rest of the pool |
| Photos & media | `compression none`: already-compressed files aren't tried again |
| VM images & databases | copy-on-write off (`chattr +C`): files rewritten in place don't fragment. This also turns off checksums and compression for them: a scrub can't find or repair damage in them (raid1 still keeps two copies) |
| Backups | `compression zstd:3` |

Tick **Share it over the network** to go on to [New share](shares.md) with the subvolume filled in; **Share it…** does the same for an existing one.

![New subvolume inside photos, tuned for photos and media](images/subvolumes-new.png)

## Snapshots

Take them on a schedule with a [snapshot plan](backups.md) (tick the subvolume under **Btrfs subvolumes**); browse and restore them in [Files](files.md). **Snapshot now** takes a read-only snapshot into `<pool>/.snapshots/<subvolume>/<name>` (by default `manual-<date>-<time>`). It takes no time and no space at first, and grows as the files change. Subvolumes inside it aren't part of it: Btrfs snapshots stop at subvolumes. The snapshot's files can be read at the path shown in the list.

## Rename and delete

**Rename…** moves the subvolume inside the pool (`mv`), and everything of Packrat's follows it:

- **Shares** in it point at the new path (`smb.conf`, `/etc/exports` and rsync keys are rewritten; connected clients may need to reconnect).
- **Snapshot plans**, **restic plans** (sources, and a repository in it) and **sync jobs** (rsync folders, rclone pool ends) that name it are updated.
- Its snapshots move along to `.snapshots/<new name>`, keep their names, and stay part of their plans.

The plan lists each change before you apply it. If updating the shares or settings fails, Packrat moves the subvolume back and puts the settings back. Containers using the old path are named in the plan but not changed: edit their compose files.

```console
$ sudo pkr subvolume rename fastPool/photos fastPool/album --dry-run
Rename fastPool/photos

What Packrat will run:
  mv -T /mnt/fast/photos /mnt/fast/album
  # then the shares follow it:
  testparm -s /etc/packrat/staging/smb.conf
  smbcontrol all reload-config
  ~ /etc/packrat/shares.toml
      ~ [[share]] bphotos: path /mnt/fast/photos → /mnt/fast/album
  ~ /etc/samba/smb.conf
      - 	path = /mnt/fast/photos
      + 	path = /mnt/fast/album
  ~ /etc/packrat/backups.toml
      snapshot plan btr: fastPool/photos → fastPool/album
```

**Delete…** deletes the subvolume and the subvolumes inside it, for good, after you type `<pool>/<path>`. Its snapshots stay unless you tick **delete them too** (`--with-snapshots`). A Packrat share on it blocks the delete: **Stop sharing…** in the plan first. A snapshot can be deleted from a terminal (`pkr subvolume delete <pool>/.snapshots/…`), except one a [replication plan](backups.md#replicate-btrfs-subvolumes) made here: the plan's next run starts from it, and the plan removes its own.

The backup plans and sync jobs that use it are updated once it's gone (not when you delete only a snapshot), and the plan shows how (under `~ /etc/packrat/backups.toml` and `~ /etc/packrat/syncs.toml`):

- A [snapshot plan](backups.md) or [replication plan](backups.md#replication-plans) loses it, and is removed when nothing else is left in it. A replication plan whose copies were in it is removed (copies on another pool or host stay).
- A [restic plan](backups.md#restic-plans) loses its folders in it, and is removed when it has none left or its repository was in it. A repository elsewhere keeps its snapshots.
- A [sync job](sync.md) whose folder on this NAS was in it is removed.

If the delete fails, no plan changes.

## From the command line

```console
$ sudo pkr subvolume list fastPool
fastPool · raid1 · 2 devices · mounted at /mnt/fast · compression -

SUBVOLUME    COMPRESSION  COPY-ON-WRITE  READ-ONLY  SNAPSHOTS  NEWEST
machines     - (mount)    on             no         0          -
photos       zstd:3       on             no         2          6 Dec 15:31
projects     - (mount)    on             no         0          -
projects/db  - (mount)    off            no         0          -

$ sudo pkr subvolume create fastPool/projects/db --preset vm --yes
  $ btrfs subvolume create /mnt/fast/projects/db
  $ chattr +C /mnt/fast/projects/db
Done.
$ sudo pkr subvolume set fastPool/photos compression=zstd:3 --yes
$ sudo pkr subvolume snapshot fastPool/photos --name before-cleanup --yes
  $ mkdir -p /mnt/fast/.snapshots/photos
  $ btrfs subvolume snapshot -r /mnt/fast/photos /mnt/fast/.snapshots/photos/before-cleanup
$ sudo pkr subvolume rename fastPool/vms fastPool/machines --yes
$ sudo pkr subvolume delete fastPool/projects --recursive --confirm fastPool/projects
  $ btrfs subvolume delete /mnt/fast/projects/db
  $ btrfs subvolume delete /mnt/fast/projects
Done.
```

`pkr subvolume snapshots <pool>` lists a pool's snapshots, newest first. `pkr subvolume set` also takes `read-only=true` or `read-only=false`.

## Not yet supported

- Quotas and sizes per subvolume (Btrfs qgroups).
