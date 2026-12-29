# Restore a NAS's settings

The system disk failed, or you moved your disks to a new machine. Your pools are still on their disks; users, shares, backup plans, keys and passwords come back from the [settings backup](backups.md#this-nass-settings). You need its **recovery sheet**, which has the address, login and password of the place it's in.

The new system doesn't have to be the same distribution: Packrat makes each thing anew with its usual commands, and doesn't copy the old system's files over the new one. A backup from a newer Packrat is refused, with the version to install.

**Nothing is formatted, and nothing starts by itself afterwards.** Every plan, sync job, schedule and automatic update comes back paused until you resume it.

## Before you start

1. Turn the old NAS off, or take its disks out. Two systems using one pool at the same time destroy it.
2. Install the distribution, bring it up to date and restart it. OpenZFS on Debian needs the headers of the running kernel, and Debian offers them only for a current one.
3. Install Packrat ([Getting started](getting-started.md)) and connect the disks.

## Restore from the web UI

Enter the [setup code](setup.md#the-setup-code), then choose **Restore from a backup**. On a NAS that is set up already, use System › **Restore from a backup**: what is there stays as it is, and only what's missing is added.

![Set up as new, or restore](images/restore-start.png)

### Where the backup is

Pick the kind of place and fill in what the sheet says:

- **Pool here:** the backup is on one of this machine's own disks. Packrat mounts the pool read-only for just as long as it takes to read the backup, and writes nothing to it. A pool the old NAS never let go of asks you first to confirm that the old NAS is off. Not for SnapRAID: its folders are spread over several disks, so import the pool under Storage first.
- **Linked system:** the backup is on another Packrat this NAS was linked to. See [below](#from-a-linked-system).
- **REST server**, **S3**, **B2** or **rclone:** the address and keys. For rclone, paste the remote's lines from the sheet.

![Where the backup is](images/restore-connect.png)

To read the backup, Packrat needs restic, and to see your pools it needs their tools (OpenZFS, for example). If something is missing, the page lists it with the exact commands. **Install** installs only that, and switches Packrat from read-only to managing.

**Look for backups** lists the copies by date. With a SnapRAID pool in the backup, Packrat also looks into the unmounted disks read-only to find the pool's, which wakes them.

### From a linked system

The other NAS can't open the backup, and doesn't give it to anyone who knows this NAS's name. So its admin has to say yes.

1. On the other system, make a [link code](systems.md): System › **Systems** › **Make a link code**, **Watch only**.
2. Here, pick **Linked system** and enter its address, the code and **This NAS's old name**, as on the sheet. **Check the system** shows its certificate: compare it with the sheet's. **Link and ask for the backup** links the two, which switches Packrat from read-only to managing.
   ![Linked system: its address, a link code, and the certificate to compare](images/restore-linked.png)
3. The page waits. On the other system, open Backups › **Copies from other systems** › this NAS's old name, compare the certificate of **The one that asks** with the one on the waiting page, and pick [Hand the copies over](backups.md#hand-copies-to-a-reinstalled-system). You can close the page here and come back.
   ![Waiting for the other system's admin](images/restore-linked-waiting.png)
4. Enter the backup's password from the sheet, and pick a date. The rest is as with any other place.
   ![The backup, and the datasets the other system keeps too](images/restore-linked-found.png)

Afterwards the page also lists the datasets the other system keeps, with **Bring back…**: with their pool gone, make a new one with the same name first. The link itself stays, and the settings backup goes on there once you resume it.

![After the restore: pools that are missing, and the datasets vault-deb keeps](images/restore-linked-done.png)

### What comes back

The review shows each group with what happens to it, and nothing has been changed yet:

| | |
|---|---|
| Restored | Made anew here |
| Already here | Nothing to do |
| Differs | Something here has that name but is different. This system's own stays |
| Waits | It needs a pool that isn't here |
| Can't be restored | With the reason |

![The review](images/restore-review.png)

Untick a group to leave it out. **Show the commands** lists every command and file. Files replaced are kept in `/etc/packrat/backup`.

- **Pools** are found by their own IDs and imported as they are. If the old NAS never let go of a ZFS pool, the review asks whether that NAS is off; only with your yes is the pool imported with force.
- **Users** get their old numbers back, because files on the pools belong to numbers, not names. If a number belongs to someone else here, the review asks: move that user to a free number (with their home folder), or leave the restored one out.
- **Shares** are set up with today's Samba and NFS, installed if needed. A share on a missing pool waits. If this system's own `smb.conf` has a share with the same name, remove it there first, then restore again.
- **Backup plans and sync jobs** come back with their repositories, keys and trusted hosts. A mirroring rclone job starts with its careful first run again, which shows what it would delete.
- **Stacks** are listed with their compose files, not started. A stack with a file that can't be written isn't listed yet, and the restore names the file: make room or put the file there yourself, then restore again. Files that are there already are never overwritten.
- **Remote access** (dynamic DNS, the WireGuard server and connections, Pangolin, the reverse proxy) comes back turned off, and so do replication and two-way syncs: they must not run on two systems at once.
- **The network isn't changed.** A wrong address would cut you off. The old settings are shown at the end.
- **Tailscale** can't be restored: sign in again. Linked systems have to be linked again too (except the one the backup came from), and the [Beszel agent](beszel.md) connected again.
- **[Other computers' backups](backups.md#other-computers)** stay on their pool. Turn the restic server on again with the same pool and dataset, then add each computer under its old name; each gets a new login.

### The run

**Restore** runs as a job. It goes on if you close the page. If it stops part way, start it again: what's done is skipped.

![Restoring](images/restore-running.png)

### Afterwards

![The result](images/restore-done.png)

The page lists what is left. Look at your files and shares first, then:

- **Resume** each plan, job or schedule, or **Resume all jobs that can run**. The settings backup resumes to the places that are here. A linked system that isn't linked again, or a repository that isn't here, stays in the list as waiting: link or add it, then resume again. To go on without it, change the settings backup under Backups › **Settings**; the review names what you drop.
- **Turn them on**, for remote access and what else must not run twice, once you've confirmed that the old NAS is off or no longer has these settings. The WireGuard server keeps its keys, so your devices don't need new settings. A connection to another site comes up with the usual 60-second rollback: keep it under Network.
- **Restore what waited**, when a missing pool's disks are in. It uses the same choices.

**Open Packrat** closes the page; sign in with your old admin name and password. System shows what is still paused, turned off or waiting, with a link back.

## From the command line

`--dry-run` shows the review and changes nothing (it does fetch the backup into Packrat's own folder, `/var/lib/packrat/recovery`):

```console
$ sudo pkr settings restore --repository rest:https://backup.example.net:8000/vault/ --dry-run
REST server user name (Enter: none):
Repository password:
   BACKUP    TAKEN              OF               SIZE
*  9c8c68e3  26 Dec 2026 06:37  vault-dev.local  499 KiB
   0c054456  26 Dec 2026 06:28  vault-dev.local  497 KiB
Reading 9c8c68e3 (another one: --backup ID)

From vault-dev.local, 26 Dec 2026 06:37, Packrat v1.9.0 on AlmaLinux 10.3 (Mauve Lion). This system is Debian GNU/Linux 13 (trixie).

GROUP                                   WHAT                                    WHY
Admin login (admin)                     admin                restored           with its password
Pools (pools)                           NASPool              question           last used by the old NAS
                                        mediaPool            restored           imported as it is
                                        fastPool             missing            its 2 disks weren't found
Users and groups (users)                robin                question           its number belongs to sam here
Shares (shares)                         timemachine          restored
                                        photos               restored
                                        team                 restored
Backup plans and sync jobs (jobs)       hourly               restored           paused
                                        cloud                restored           a repository, with its password and keys
                                        vault                restored           turned off: it must not run on two systems
…
? NASPool was last used by the old NAS, which never let go of it
  Two systems using one pool at the same time destroy it. Make sure the old NAS is off, or no longer has these disks, before you go on.
    --answer force:NASPool=yes   The old NAS is off: import NASPool here
    --answer force:NASPool=no   Leave NASPool out for now. What is on it waits

? robin had number 1001, and here it belongs to sam
  Files on your pools belong to numbers, not names. Choose before you go on.
    --answer uid:robin=move:sam:1900   Give sam number 1900 here, with its home folder, and robin 1001 again
    --answer uid:robin=leave   Leave robin out for now. The files keep number 1001, so here they'd belong to sam

(dry run: nothing was changed)
```

From a linked system, `pkr` asks for the link code, waits for the other admin's yes, then asks for the password:

```console
$ sudo pkr settings restore --from-system 192.0.2.40:8484 --name vault-dev
Link code from the other system (System › Systems there, or pkr systems code --watch-only):

vault-deb answered (Debian GNU/Linux 13 (trixie) · Packrat v1.12.2). Its certificate is
  7E:8C:9F:…:47:B6
Check that it's the one on your recovery sheet.

Note: Links this NAS to vault-deb as vault-dev, watch only.

Apply this plan? [y/N] y

Waiting for vault-deb: its admin has to confirm that this is the same NAS as before.
There, open Backups › Copies from other systems › vault-dev, or run: pkr systems copies vault-dev   (it shows the command for your yes)
This NAS's certificate, to compare:
  79:25:57:…:34:C2
If you press Ctrl+C, go on later with: pkr settings restore --from-system vault-deb
vault-deb also keeps 3 datasets of vault-dev. To bring them back after the settings: pkr replication copies vault-deb
Password (on the recovery sheet):
```

Without `--dry-run`, `pkr` asks the review's questions and then restores. Give answers beforehand with `--answer`, as the review shows them. After the restore:

```console
$ sudo pkr settings restore status

Restored from vault-dev.local.

Paused: look at your files and shares first, then pkr settings resume
  Maintenance NASPool
  Snapshot plan hourly
  Backup plan cloud
  Backup of this NAS's settings
  Sync job photos-offsite
  Disk tests
  Automatic updates
…
Turned off, because they must not run twice: when the old NAS is off, pkr settings turn-on --old-nas-off
  Replication plan vault
  WireGuard
  Reverse proxy

Waiting: bring the pool here, then pkr settings restore
  fastPool · its 2 disks weren't found
…
$ sudo pkr settings resume snapshot hourly
$ sudo pkr settings resume
$ sudo pkr settings turn-on --old-nas-off
$ sudo pkr settings restore
```

All of it is in the [command line reference](cli.md#pkr-settings).

## Not yet supported

- Reading the backup from a SnapRAID pool that isn't imported yet.
- Restoring apps' data: it isn't in the settings backup.
- Restoring single files of the settings.

## Screenshots

`restore-*` come from a fresh VM with copies of the dev VM's disks, except its Btrfs pair, and a user `sam` with the number of the dev VM's `robin`. They restore a settings backup of the dev VM from a REST server, so take them in one run, in this order (each time on a fresh VM), with restic and OpenZFS already installed:

```sh
PACKRAT_URL=https://VM:8484 PACKRAT_SETUP_CODE=CODE PACKRAT_RESTORE_REPO=http://SERVER/PATH/ PACKRAT_RESTORE_PASS=PASSWORD \
  node dev/docs/screenshots.mjs restore-start restore-connect restore-review restore-running restore-done
```

`restore-linked*` come from another fresh VM, named as the dev VM, with a watch-only code from the Debian dev VM that keeps its copies. `restore-linked-waiting` links; hand the copies over there before `restore-linked-found`, which needs `PACKRAT_RESTORE_PASS`. `restore-linked-done` is after the restore, with the restored admin's password in `PACKRAT_PASS`:

```sh
PACKRAT_URL=https://VM:8484 PACKRAT_SETUP_CODE=CODE PACKRAT_LINK_URL=HOST:8484 PACKRAT_LINK_CODE=CODE PACKRAT_RESTORE_NAME=vault-dev \
  node dev/docs/screenshots.mjs restore-linked restore-linked-waiting
```
