# Sync jobs (rsync)

A **sync job** copies a folder between this NAS and another machine with rsync, on a schedule or when you run it:

- **Push** copies a folder on the NAS to the other machine, for example photos to a backup box.
- **Pull** copies a folder from the other machine to the NAS, for example a laptop's home folder, or several folders in one run (see [Pull several folders](#pull-several-folders)). A pull can **keep versions**: a dated folder per run, hard-linked to the one before, like rsnapshot.

The other machine is reached **over SSH** (with Packrat's own key) or through an **rsync daemon** (a module, with an optional password).

## The page

The page lists every sync job, rsync and rclone, on the left. Jobs that failed or need a look come first, then the rest by name. Each shows its status, kind and direction, when it last ran and its schedule. The filters show **All**, **rsync**, **rclone** or **Needs attention**, and the search box finds a job by name, host or folder.

Nothing is opened at first: the right side shows a summary (how many jobs, how many are OK, need attention, or are off or not run yet), the jobs that need attention with their last result, and what runs in the next 24 hours. Times are in the NAS's time zone, as on [Jobs](jobs.md), since schedules run in it. Click a job, on the left or in the summary, to see it on the right; click it again to go back to the summary. **New rsync job**, **New rclone job** and **Edit job** open their form on the right too.

![Sync jobs: nothing picked, the summary](images/sync-summary.png)

![Sync jobs: a pull that keeps versions, picked](images/sync.png)

Packrat's SSH key for sync jobs is folded away at the bottom of the page; click it to see and copy the key. It opens by itself after you create an SSH job.

[Backups](backups.md) lists sync jobs with the backup plans, since they're copies of your data too. A job's row there opens it here (`/sync?job=NAME` for rsync, `/sync?rclone=NAME` for rclone).

## Create a job

**New rsync job** asks for:

| Field | What it means |
|---|---|
| Name | Lowercase letters, digits and `-` |
| Direction | Push (this NAS → there) or Pull (this NAS ← there) |
| Folder on this NAS | A folder in a pool or on a [single disk](single-disk.md), such as `/NASPool/photos`: type it, or press **Browse…** to pick a pool or disk and open its folders. For a pull it's created if it doesn't exist, and the picker offers **New folder here**; a disk mounted read-only is turned off there, and so is an exFAT or FAT disk, which can't keep the files' owners (rsync reports errors). |
| Other machine | SSH: host, port (22), user, folder. rsync daemon: host, port (873), optional user, module, folder inside it, optional password. A pull takes one folder per line. |
| When | Manual, every hour, every 6 hours, or daily at a time |
| Mirror | Remove files from the destination that are gone from the source (`--delete-after`). Off by default: a mirror that deletes isn't a backup on its own. |
| Keep versions | Pulls only. How many to keep, like a snapshot plan: the newest of each of the last N hours, days, weeks, months and years. The form starts at 24 hourly, 7 daily, 4 weekly, 12 monthly and 1 yearly; `pkr` needs `--keep`. |
| Leave out | rsync `--exclude` patterns, one per line |

![Picking the folder on this NAS for a new rsync job](images/sync-new-picker.png)

The plan shows what Packrat will set up and the same thing as a `pkr` command.

rsync and rclone jobs are saved in `/etc/packrat/syncs.toml`. Saving a job writes only that job, so another job saved at the same moment (from another browser, `pkr`, a run finishing its first run, or a pool or dataset change that updated the jobs) stays. If the job you're changing was itself saved by someone else after your review, nothing is saved: "the sync job changed since you reviewed this change; nothing was saved: review it again".

![A new push job to a host Packrat doesn't know yet: check its key](images/sync-new.png)

### SSH: Packrat's key and the host's key

- The first SSH job makes Packrat's key for sync jobs, `/etc/packrat/keys/sync_ed25519`. Its public half is shown on the page and by `pkr sync list`. Add it to `~/.ssh/authorized_keys` of the user the job signs in as, on the other machine.
- Packrat keeps its own list of trusted host keys, `/etc/packrat/known_hosts`. For a host it doesn't know yet, the plan shows the host's key fingerprints. Check one against the other machine (`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` there) and tick it; only then can you save. Only the key you ticked is trusted, not the others the host offered. A host whose key later changes is refused until you sort it out, so nobody can slip in between.
- Every SSH run uses exactly that key and that list (`BatchMode=yes`, `StrictHostKeyChecking=yes`): it never asks for a password and never trusts a new key on its own.

### rsync daemon password

A daemon password is saved in `/etc/packrat/secrets/rsync-<job>`, readable by root only, and never shown again. Leave the field empty when you edit a job to keep the saved password. To connect without one, untick **Use the saved password** (or `pkr sync set <job> --no-password`).

### Pull several folders

A pull can copy several folders from the same machine in one run, like rsnapshot's backup points. Put one folder per line under **Folders there**, or separate them with commas in `pkr` (`--remote user@host:/home/alex/docs,/etc/nginx`).

- With one folder, its contents are copied into the folder on this NAS, as before.
- With two or more, each is copied into its own folder named after it: `/home/alex/docs` and `/etc/nginx` arrive as `docs` and `nginx`. Two folders with the same last name (`/a/docs` and `/b/docs`) are refused; pull them in separate jobs.
- With versions, all the folders go into the same dated version, so one run gives one version and one retention.
- All the folders are on the same machine (and, for an rsync daemon, in the same module). A push still copies one folder.

![Editing a pull of two folders that keeps versions](images/sync-pull-folders.png)

```console
$ sudo pkr sync create laptop --pull --local /NASPool/backups/laptop --remote synctest@localhost:/home/synctest/docs,/home/synctest/config --keep daily=14,weekly=8
Create sync job laptop

Note: Manual · over SSH · keeps versions: copies synctest@localhost:/home/synctest/docs,/home/synctest/config to /NASPool/backups/laptop.

Note: Each of the 2 folders lands in its own folder in each version: docs, config.

Note: Each run makes a dated folder in /NASPool/backups/laptop (like /NASPool/backups/laptop/20261208-1259), hard-linked to the one before, so unchanged files take no space twice. Keeps 14 daily · 8 weekly; older versions are removed.
…
$ sudo pkr sync run laptop --wait
…
  12:59:14  done · Copied synctest@localhost:/home/synctest/docs,/home/synctest/config to a new version, 20261208-1259
$ sudo find /NASPool/backups/laptop/20261208-1259
/NASPool/backups/laptop/20261208-1259
/NASPool/backups/laptop/20261208-1259/config
/NASPool/backups/laptop/20261208-1259/config/app.conf
/NASPool/backups/laptop/20261208-1259/docs
/NASPool/backups/laptop/20261208-1259/docs/notes.md
/NASPool/backups/laptop/20261208-1259/docs/taxes
/NASPool/backups/laptop/20261208-1259/docs/taxes/2025.txt
```

**Test connection** lists each folder in turn.

## Test, run, and what runs

**Before running a push with Mirror enabled**, mount the correct source disk. Packrat records the filesystem when you save the job and checks it again before starting rsync. Saving a deleting push is refused while its source isn't a mounted filesystem ("mount the source filesystem for … before using a deleting push"), and the review warns when the filesystem under the source changed since the job was saved ("The backing filesystem changed. Verify the source before accepting this new mirror source."). If the disk is absent or a different filesystem is mounted there at run time, the job stops before it can delete remote files: its log says the filesystem under the source changed or is missing and nothing was synced. A genuinely empty folder on the expected disk can still empty the mirror.

**A pull needs its destination mounted.** Packrat records the filesystem the folder is on (or will be made on) when you save the job, and checks it before every run. If the pool or disk isn't mounted, the run fails before anything is copied, instead of filling the system disk. A job saved before this check gets its filesystem recorded on its next run. If the folder really belongs on the system disk, open the job and save it once.

After upgrading, open each existing deleting push in **Sync jobs**, choose **Edit job**, verify the source and save it once. In a terminal, review and confirm `pkr sync set photos` for a job named `photos`. Until you save it, the job log reports `review and save photos with the source mounted before running this deleting push`.

**Test connection** lists the folder on the other machine (`rsync --list-only`). It checks the address, the key or password and the path, and changes nothing, so it works in read-only mode too.

**Run now** starts the job. Each run is a job like a scrub: it shows on the [Jobs](jobs.md) page with progress (percent and speed), its log and the result, and alerts on failure. rsync runs in its own systemd unit (`packrat-job-<n>-rsync`), so a long copy keeps going if packratd restarts. A run doesn't wait for scrubs or syncs. **Run now** runs the job as the page shows it: if someone changed the job since you opened it (turned on deletion, say, or changed an end), the run is refused with "the sync job changed or needs a review"; refresh the page, check the job, and press **Run now** again. `pkr sync run` reads the job when you run it, and shows what it runs.

```console
$ sudo pkr sync run photos --wait
Sync · photos

What Packrat will run:
  rsync -a --info=progress2 --mkpath --delete-after -e ssh -i /etc/packrat/keys/sync_ed25519 -p 22 -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=/etc/packrat/known_hosts /NASPool/photos/ synctest@localhost:/home/synctest/photos/

Started job 11. Follow it with: pkr job show 11
  05:03:16  done · Copied /NASPool/photos to synctest@localhost:/home/synctest/photos
```

rsync's exit code is explained in the result, for example "SSH failed: check the address, port, user and that Packrat's key is in authorized_keys". Files that vanish while being copied (exit 24, normal for live data) count as a warning, not a failure. A pull that keeps versions then removes no old ones: see below.

## Versions (rsnapshot style)

A pull that keeps versions writes each run to `<folder>/<YYYYMMDD-HHMM>.incomplete`, with `--link-dest` pointing at the newest finished version, so unchanged files are hard links and take no space twice. When rsync succeeds, the folder is renamed to `<folder>/<YYYYMMDD-HHMM>`, and the versions retention no longer keeps are removed (`rm -rf --one-file-system`, in a second unit). A failed run leaves only its `.incomplete` folder, which is never counted as a version. The next run links to what is in there too (one more `--link-dest` for each), so files that were copied already aren't sent again, and a big first pull gets further with each try. Once a run has copied everything, the folders failed runs left are removed with the old versions. If files vanished while being copied, the new version may lack files an older one has, so the run ends with a warning and every old version stays ("…; old versions were kept (some files vanished while copying)"); the next run that copies everything removes what retention no longer keeps. If files vanish on every run, old versions pile up: leave the folders that change all the time out of the job. When the clocks go back in the fall, an hour happens twice: the second time, the folder's name ends in `b` (`20261101-0100`, then `20261101-0100b` an hour later), so an hourly job's second 01:00 run makes a version of its own beside the first.

```console
$ ls /NASPool/backups/laptop
20261204-0200  20261205-0200
```

Each version is a complete copy of the source as it was, so open the folder of the day you need and copy the files back. Two runs in the same minute are refused (the folder names would collide).

On a ZFS dataset, a mirror pull plus a [snapshot plan](backups.md) on the target dataset gives the same history more cheaply. Versions are most useful on SnapRAID, mergerfs and other non-ZFS pools.

To stop keeping versions, untick **Keep versions** on the job's form, or run `pkr sync set <job> --keep none`. The review says what becomes of the versions already in the folder. A pull of one folder that mirrors deletions (as one that kept versions does) removes them all on its next run, since they aren't part of what it copies, so move anything you want out of them first, or keep a snapshot of the dataset. A pull of [several folders](#pull-several-folders) copies each one into the job's folder and mirrors only inside them, so, like a job that doesn't mirror deletions, it leaves the versions where they are and never removes them: remove the ones you don't want by hand. To save copying everything again, move the newest version's folders up into the job's folder before its next run.

## From the command line

```console
$ sudo pkr sync create laptop --pull --local /NASPool/backups/laptop --remote synctest@localhost:/home/synctest/data --keep daily=14,weekly=8
$ sudo pkr sync create photos --push --local /NASPool/photos --remote backup@backup-02:/data/photos --every 6h --delete
$ sudo pkr sync create music --push --local /mnt/media/music --remote rsync://nas2/music --password
$ sudo pkr sync list
JOB     FROM                                    TO                                        SCHEDULE                                     LAST RUN
photos  /NASPool/photos                         synctest@localhost:/home/synctest/photos  Every hour · over SSH · removes what's gone  5 Dec 05:03 · done
laptop  synctest@localhost:/home/synctest/data  /NASPool/backups/laptop                   Manual · over SSH · keeps versions           5 Dec 05:05 · done

Packrat's SSH key for sync jobs (add it to authorized_keys on the other machine):
  ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIA5lKIO3s59mDgjDrJs9pEcBVNPP09BpUe8LZes6h4Ja packrat-sync
```

For a new SSH host, `pkr` shows its fingerprints and asks you to type the first characters of the one you checked; `--trust SHA256:…` does the same in scripts. All commands are in the [command line reference](cli.md#pkr-sync).

## On a phone

The list comes first and the job you pick opens below it.

![Sync jobs on a phone](images/sync-phone.png)

## rclone jobs

**Run the dry run** and `pkr sync run NAME` use the command you reviewed. If a scheduled run finishes the first dry run or someone changes the command before you submit it, refresh the page or review the job again. API clients must send the rclone job's `revision` from `GET /api/v1/syncs` or `POST /api/v1/jobs/plan` with `POST /api/v1/jobs`.

**New rclone job** copies between a folder on this NAS (in a pool or on a [single disk](single-disk.md)) and an rclone remote ([Storage › Remotes](remotes.md)), either way, or between two remotes, on the same schedules as rsync jobs (manual, every hour, every 6 hours, daily at a time) and in the same job runner: the [Jobs](jobs.md) page shows each run with its progress, the time left and the log.

The log fills in while the job runs: a line for each file copied or deleted (rclone `-v`) and rclone's progress every 30 seconds, for example:

```
17:10:58    progress: 300.086 MiB / 1000 MiB, 30%, 10.002 MiB/s, ETA 1m9s
17:11:58    INFO  : b.bin: Copied (new)
17:12:18    INFO  : a.bin: Copied (new)
17:12:18    progress: 1000 MiB / 1000 MiB, 100%, 10.000 MiB/s, ETA 0s
17:12:18  Done: Copied /NASPool/family/big → archive:bigcopy
```

A big run lists its first 300 files there and counts the rest; the full list is in the journal (`journalctl -u packrat-job-<id>-rsync.service`, as the log says). A job log keeps at most 1,000 lines: its first 30 (what ran) and the newest.

![Sync jobs: the New rclone job form, a sync from a pool folder to a remote](images/sync-rclone.png)

- **From** and **To**: a folder on this NAS (pick the pool or single disk, then the folder inside it) or a remote (pick it, then the path on it). Type the folder, or press **Browse…** to pick it there or on the remote; for **To**, the picker also offers **New folder here**. Between two pool folders, use an rsync job.
- **Copy**: new and changed files go across. Nothing is ever deleted at the destination.
- **Sync**: makes the destination match the source, so files gone from the source are deleted there. Its **first run is a dry run** (`rclone --dry-run`): it changes nothing, and its log lists what would be copied and deleted. Look at it, then run the job again. Every later run **stops before deleting more than the guard allows** (50 files by default, set with **Stop past deletions** or `--guard N`; rclone's `--max-delete`) and fails with a message saying so. Changing a sync job's source, destination or mode starts over with a dry run.
- **Bisync**: two-way. The first run (`--resync`) copies both ways and deletes nothing; a file changed on both sides keeps both copies.
- **The folder's disk must be there**: for a sync from a folder on this NAS, for a bisync, and for a copy or sync into a folder here, Packrat records the filesystem the folder is on when you save the job, and checks it before every run, scheduled or not. If the disk isn't mounted or another one is in its place, the run fails before rclone starts ("the filesystem under /NASPool/photos changed or is missing … Nothing was synced"), so an empty mount point never empties the remote. Mount the disk again, or, if the change is right (the folder moved to a dataset of its own, say), edit the job, read the review's warning and save it; a sync then starts over with a dry run. A job saved by an earlier Packrat has its filesystem recorded on its next run. If its folder is on the system disk, that run is refused until you save the job once. Copies delete nothing and aren't checked.
- **Bandwidth limit** (like `20M`, bytes a second), **transfers** (files at once, default 4), patterns to **leave out**, and a few **options**: `--checksum`, `--fast-list`, `--track-renames`, `--create-empty-src-dirs`, `--ignore-existing`, `--update`. From `pkr` (`--flags`), `--size-only`, `--no-update-modtime`, `--ignore-size`, `--copy-links` and `--skip-links` are accepted too. Other rclone flags aren't.

A job that keeps versions needs a folder of its own: no other rsync or rclone job may write into it, or into a folder around it or inside it, since each run links to the newest version there and removes the ones retention no longer keeps. Only folders named like a version (`20261205-0200`, or `20261101-0100b`) are versions; a file with such a name is left alone.

Keep restic repositories separate from the folders sync jobs write to: a local repository from folders rclone writes to (both sides of a two-way sync) and from folders an rsync pull copies into, and a repository on an rclone remote from the remote folders rclone writes to. A mirroring sync to a repository's folder would delete its files. Packrat checks for overlap when you save either the job or the repository, and again as it writes the settings, so two saves at the same moment can't slip past each other. Renaming a subvolume or dataset is refused when the moved jobs and plans would overlap. A versioned rsync pull may hold a repository beside its dated folders (`desk/repo`), since it writes only into those, but not inside one (`desk/20261203-0200/repo`): retention removes old versions whole. If Packrat cannot read the backup plans, fix the configuration error before editing or deleting an rclone job.

A restic plan can run after an rclone job that copies a remote into a pool folder, to back the remote up ([Backups › Back up a cloud drive or another remote](backups.md#back-up-a-cloud-drive-or-another-remote)). The job's details then show **Then**: the plans that follow it, which run each time it finishes and skip their run when it fails. Editing the job so a plan can't follow it any more, or deleting it, sends those plans back to Manual (the review says so). Moving its destination to another folder warns that the plans still back up the old one; tick **Back up the new folder instead** (`--backup-new-folder`) to move them along.

![An rclone job that a restic plan runs after](images/sync-rclone-then.png)

A remote that a job uses, or that another remote is built on (alias, crypt, union…), can't be removed. From a terminal:

```console
$ pkr sync create photos-offsite --rclone sync --from /NASPool/photos --to b2-backup:nas-photos --every daily --at 02:30 --bwlimit 20M --yes
$ pkr sync run photos-offsite --wait
  …  done · Dry run done: nothing changed. The log lists what would be copied and deleted; run the job again to sync for real
$ pkr sync show photos-offsite
Job       photos-offsite (rclone sync)
From      /NASPool/photos
To        b2-backup:nas-photos
Schedule  Daily 02:30 · rclone sync · stops past 50 deletions
```

`pkr sync set <job>` changes an rclone job with the same flags as `create`; `pkr sync show` adds a `Then` line when a restic plan runs after the job.

## Not yet supported

- Not yet: Syncthing, the live log view, pausing a running job (cancel it from the Jobs page instead), jobs to a USB disk when it's attached, and SSH hosts given as IPv6 addresses.
- Packrat doesn't manage rsnapshot itself. If you use it (for example in a container), move each machine's backup points to one pull job with versions (one folder per line), then stop it.

## Screenshots

The screenshots come from the dev VM after `dev/vm/scenarios/docs-sync.sh` (see `dev/vm/README.md`), in managing mode, with a test account `synctest` on the VM itself standing in for the other machine: the `photos` push and the `laptop` pull (versions; two folders for `sync-pull-folders`) run once each, a `music-to-car` push to an rsync daemon that isn't there (so it fails), a `docs-archive` rclone copy to a `local` remote named `archive`, and a new job to `127.0.0.1` (not trusted yet):

```sh
make docs-screenshots SHOTS="sync sync-summary sync-new sync-new-picker sync-pull-folders sync-phone sync-rclone"
```

`sync-rclone-then` comes from the Backups scenario instead (`docs-backups.sh`: the `drive-copy` job and the `drive` plan that runs after it).
