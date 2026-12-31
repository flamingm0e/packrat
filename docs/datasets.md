# Datasets (ZFS)

A ZFS pool holds **datasets**: filesystems with their own settings, quota and snapshots, nested like folders. A **volume** (zvol) is a block device inside the pool, for a VM disk or iSCSI. Give each share its own dataset so it can have its own quota, snapshots and tuning.

Open a pool's datasets from **Storage › Manage datasets** on a ZFS pool card, or go to `/storage/datasets/<pool>`. From the command line, use `pkr dataset …` ([reference](cli.md#pkr-dataset)): `pkr dataset list POOL`, `pkr dataset show POOL/NAME` and `pkr dataset snapshots POOL/NAME` show what this page shows; `create`, `set`, `rename` and `destroy` change it.

![A pool's datasets: tree on the left, the selected dataset's properties and snapshots on the right](images/datasets.png)

The tree on the left shows every dataset and volume with its space used. Pick one to see:

- **Properties**: compression, record size, access times, quota, reservation and mount point. A value in gray is inherited from a parent (or the ZFS default); the hint underneath says where it comes from. Change one to set it on this dataset; type `inherit` (from `pkr`) to go back to the parent's value.
- **Tuned for**: one click sets the properties for a kind of data. Nothing changes until you save.
- **Snapshots**: the dataset's own snapshots, newest first, with the space each one holds on its own (**Unique**). Use [Backups](backups.md) to schedule snapshots or run a snapshot plan on demand. To delete snapshots, tick them and press **Remove…**: a review shows what goes and what stays, and asks you to type the snapshot's name (or, for several, how many there are). See [Remove snapshots](backups.md#remove-snapshots).

![Datasets: three snapshots ticked and the review of removing them](images/datasets-remove-snapshots.png)


Every change shows **What Packrat will run** before anything happens, and the same command for `pkr`. In read-only mode you can open every form and see every plan; the buttons that change something are turned off. See [Read-only mode](read-only-mode.md).

## Presets

| Tuned for | Properties | Use it for |
|---|---|---|
| General files | `compression=lz4` | documents, home folders, anything mixed |
| Photos & media | `compression=lz4 recordsize=1M atime=off` | large files read from start to end |
| Databases & apps | `compression=lz4 recordsize=16K atime=off logbias=throughput` | databases, container data |
| Backups | `compression=zstd recordsize=1M atime=off` | backup targets: smaller on disk, written once |

New filesystems also get `xattr=sa` and `acltype=posixacl`, which Samba and NFS shares use for permissions. New volumes get `compression=lz4` and `volblocksize=16K`.

## Create a dataset

**New dataset** (top right) creates one at the top of the pool; **New dataset inside** creates one inside the selected dataset. Enter a name, pick **Filesystem** or **Volume (zvol)**, a preset, an optional quota, and encryption.

![Creating NASPool/photos/2026 tuned for photos and media](images/datasets-create.png)

Encryption choices:

- **Passphrase**: you enter it when you create the dataset, and again after every restart (on the Storage page or with `pkr pool unlock`). Packrat sends it to `zfs` and never stores or logs it. If the passphrase is lost, so is the data.
- **Key file**: Packrat writes a random 32-byte key to `/etc/packrat/keys/<pool>_<dataset>.key` (readable by root only), and the dataset unlocks by itself at boot. Keep a copy of the key somewhere else: without it the data can't be read. Packrat never replaces a key file. If that name is already taken (by another dataset's key, a key left behind by a renamed or destroyed dataset, or a name like `tank/a_b` next to `tank/a/b`), the new key gets `-2`, `-3` and so on, and the plan shows the exact path.
- Packrat unlocks encrypted datasets but doesn't lock one again while the NAS runs: they lock at every restart, and those with a key file unlock again by themselves.

Encryption can only be chosen when a dataset is created.

```console
$ pkr dataset create NASPool/photos/2026 --preset media --quota 500G --dry-run
Create NASPool/photos/2026

What Packrat will run:
  zfs create -o compression=lz4 -o recordsize=1M -o atime=off -o xattr=sa -o acltype=posixacl -o quota=500G NASPool/photos/2026

(dry run: nothing was changed)
```

## Rename

**Rename…** moves a dataset to a new name in the same pool (`zfs rename`). If its mount point is inherited, its files move to the new path too, so shares and containers that used the old path need updating. The plan warns about this.

The backup plans and sync jobs that use it follow it once it's renamed, and the plan shows each change (under `~ /etc/packrat/backups.toml` and `~ /etc/packrat/syncs.toml`): snapshot and replication plans get the new dataset name (a replication plan's copies too, when they're in it), and restic plans and sync jobs get the new folder. A dataset inside it with a mountpoint of its own stays where it is, and so do the plans that use its folders.

An encrypted dataset's key file keeps its old name after a rename, because ZFS reads the key from the path saved when the dataset was created.

## Destroy

**Destroy…** lists everything that will be lost: the space used, every dataset inside it, and every snapshot with the date of the oldest. Type the dataset's full name to confirm. A dataset with datasets or snapshots inside is destroyed with `zfs destroy -r`. The **Destroy** button stays off until the typed name matches.

![Destroying NASPool/photos: 2.0 GiB and 2 snapshots will be lost](images/datasets-destroy.png)

The backup plans and sync jobs that use it are updated once it's gone, and the plan shows how (under `~ /etc/packrat/backups.toml` and `~ /etc/packrat/syncs.toml`):

- A [snapshot plan](backups.md) or [replication plan](backups.md#replication-plans) loses it, and is removed when nothing else is left in it. A replication plan whose copies were in it is removed (copies on another pool or host stay).
- A [restic plan](backups.md#restic-plans) loses its folders in it, and is removed when it has none left or its repository was in it. A repository elsewhere keeps its snapshots.
- A [sync job](sync.md) whose folder on this NAS was in it is removed.

Packrat checks the full mount path, including spaces. For example, deleting `/tank/family photos` leaves jobs under `/tank/family` alone. If the delete fails, no plan changes.

If a dataset or snapshot changes after review, even a replacement with the same name, review the new plan before trying again. If Packrat cannot verify the configured mount points, it stops before deletion so it can check for shared folders first. [Destroying a ZFS pool](destroy-pool.md) stops for the same reason; a rename's review warns that it couldn't check what uses the dataset.

From `pkr`, destroy always asks you to type the name, even with `--yes`, and needs `--recursive` when there is anything inside. A script gives the name with `--confirm <dataset>` instead of typing it.

### When something uses it

ZFS can't destroy a dataset that is mounted with files open in it: it fails with "pool or dataset is busy". So before you destroy, Packrat shows **In use by**, and lists:

| What | Why it holds the dataset | What to do |
|---|---|---|
| **Share** | Packrat shares the dataset (or a folder in it), also while the dataset is unmounted or locked (by its mount point setting) | **Stop sharing…** right there: it shows the share's plan, then stops it. The destroy waits until no Packrat share uses the dataset, so no share is left pointing at a folder that's gone. |
| **SMB client** | A computer has a file or folder open in it over SMB, with the user and address (Windows Explorer showing the folder is enough) | Stopping the share disconnects it (`smbcontrol smbd close-share`). Or close it on that computer. |
| **NFS export** | It's exported over NFS by something other than a Packrat share (`/etc/exports`) | Remove the export. |
| **Container** | A container has files open in it, with its stack | Stop the stack on the [Docker](docker.md) page. |
| **Process** | A program has a file open or its working folder in it, with its PID and service (a Packrat job links to the Jobs page) | Stop that program or service. Packrat doesn't stop processes for you. |

![Destroying a shared dataset an SMB client has open: In use by, and stopping the share first](images/datasets-destroy-in-use.png)

If Packrat can't read its own share list, it refuses the destroy until that's fixed, rather than guess. **Check again** looks once more. If zfs still says the dataset is busy when you destroy it, the result says what has files open in it at that moment. Packrat reads all this without changing anything: Samba's open files (`smbstatus`), every process's open files and working folder (`/proc`), the NFS exports, and the shares it manages. An NFS client of a kernel export isn't a process, so it can't be named.

From `pkr`, `pkr dataset destroy` prints the same list and refuses while a Packrat share uses the dataset, with the command that stops it:

```console
$ pkr dataset destroy NASPool/busytest2 --confirm NASPool/busytest2
…
In use by:
  share       busytest2 · shared by Packrat over SMB
  SMB client  robin@192.168.122.1 · has 1 file or folder open: /NASPool/busytest2. Stopping the share disconnects it; or close it on that computer
…
pkr: Packrat shares it as busytest2: stop sharing it first, or the share would point at a folder that no longer exists.
  Stop sharing it with: pkr share delete busytest2
```

Renaming lists what uses the dataset too: a share or container using its old path needs updating afterwards.

A pool's top dataset (`NASPool`) can't be destroyed or renamed here.

Destroying a dataset created with **Key file** encryption leaves its key in `/etc/packrat/keys/`. Delete it yourself once you're sure you don't need it, for example to read a backup or replica of that dataset.

## Limits

Packrat refuses some changes outright, in the API and again just before running a command:

- Mount points under system folders (`/etc`, `/usr`, `/boot`, `/var`, …).
- Moving a dataset to another pool, or renaming snapshots.
- Destroying a pool's top dataset, a single snapshot, or with `zfs destroy -R` (which also takes clones elsewhere).
- Changing encryption after creation.

To take a snapshot or recover a file from one, use [Backups](backups.md) (a snapshot plan, run now) and [Files](files.md) (earlier versions and restoring). Not yet supported on the Datasets page: taking, rolling back or deleting a snapshot by hand. Properties other than these can't be set: `compression`, `recordsize`, `atime`, `quota`, `refquota`, `reservation`, `refreservation`, `mountpoint`, `logbias`, `xattr`, `acltype` and `sync` (and, when creating, `volblocksize` and the encryption settings).
