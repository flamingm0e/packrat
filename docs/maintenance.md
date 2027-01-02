# Maintenance

Packrat scrubs, checks, syncs and tests the pools it manages, on a schedule you can change, and whenever you press **Scrub now**, **Check now** or **Sync now**. Open **Storage › Maintenance** for the schedules, or use `pkr maintenance`. The jobs themselves, with their logs and history, are on the [Jobs](jobs.md) page with every other kind of job.

![The Maintenance page with a SnapRAID sync running](images/maintenance.png)

## What runs

| Pool | Task | Default schedule | What it does |
|---|---|---|---|
| ZFS | Scrub | Monthly · 1st Sunday 02:00 | `zpool scrub`: reads every block and repairs from redundancy |
| Btrfs | Scrub | Monthly · 1st Sunday 02:00 | `btrfs scrub start`: reads every block, checks its checksum and repairs it from the other copy (raid1, raid1c3, dup). The result counts the errors found and those it couldn't repair. |
| ZFS | TRIM | Weekly · Sunday 03:00 | `zpool trim`: tells SSDs which blocks are free. On hard disks it reports "Not needed". |
| mdadm | Check | Monthly · 1st Sunday 01:00 | Starts an mdadm check (`echo check > /sys/block/mdX/md/sync_action`): compares the copies or the parity. It never repairs. |
| mdadm with Btrfs on it | Scrub | Monthly · 1st Sunday 02:00 | `btrfs scrub start` on the array's filesystem, beside the check. The check compares the disks with each other; the scrub checks the files' checksums. With one copy of the data (`single`, usual on an array) it finds damaged files but can't repair them. |
| SnapRAID | Sync | Daily 03:00 | `snapraid diff`, the [sync guard](#the-sync-guard), then `snapraid sync` |
| SnapRAID | Scrub after the sync | After each sync · 8%, blocks older than 10 days | `snapraid scrub -p 8 -o 10`: checks part of the array, oldest blocks first, so the whole array is checked about every two weeks |
| Every disk | SMART short test | Weekly · Monday 02:00 | `smartctl -t short`. A disk that is [spun down](spin-down.md) is not woken for it. |
| Every disk | SMART long test | Monthly · 1st Saturday 03:00 | `smartctl -t long` |

Times are in the NAS's time zone, and the web UI shows every time in it. When the time zone changes (in setup, with `pkr system set --timezone`, or by hand), schedules follow within a minute. On the day clocks go forward, a time that doesn't exist that night (02:30 where 02:00 jumps to 03:00) runs just after the jump (03:30; or 01:30 for 00:30 where the clocks jump at midnight), that day only; on the day they go back, a time that happens twice runs once, the first time. SMART tests run on the disks of the pools Packrat maintains, if the disk has SMART. A test passes when the drive reports it finished without error. A test Packrat never saw running (a fast SSD can finish a short test between two checks) passes only if the drive's self-test log shows it; otherwise it ends as **Not confirmed**, since an ATA drive that never started a test reports the same status as one that passed.

**Which pools.** Only pools Packrat manages ([adopted or imported](import-and-adopt.md)) with maintenance on. A pool whose old cron lines or timers are still active shows **Waiting for the old schedule**: Packrat runs nothing there, so a pool is never maintained by two schedulers. Remove or disable those entries yourself (or stop managing the pool and adopt it again with **Disable the old schedule**); within a minute Packrat notices they are gone and starts its own schedule. A pool [imported read-only first](import-and-adopt.md) shows **Waiting until read-write**: nothing that writes runs on it (a SnapRAID sync would switch its parity to read-write and then fail on the read-only data disks), and Packrat starts its schedule within a minute after it's mounted read-write. The **… now** buttons (**Scrub now**, **Check now**, **Sync now**, **TRIM now**) work for every managed pool, except a SnapRAID sync or scrub on a pool that is still read-only.

**Stop managing** waits while one of the pool's jobs is running: cancel it or let it finish first. Jobs that were still waiting are dropped, so they never run next to the old schedule.

**A check that's cut short** by a restart, by a disk that drops out or by a rebuild fails and says so, since the array wasn't checked: run it again. ZFS carries on with a scrub after a restart by itself. A SnapRAID scrub that's cut short ends with a warning, and the next one goes on with the oldest blocks.

**Read-only mode.** Nothing is scheduled or started. Jobs that are already running are still followed.

## One job per disk

A job lists the disks it reads. While a job runs, no other job may use any of those disks, so a scrub never competes with a sync or a SMART test on the same drive. A job whose disks are busy waits, and the page says what it is waiting for ("Waiting for sdf: SMART long test · sdf"). Jobs on different disks run side by side, so a long ZFS scrub doesn't hold up a SnapRAID sync on other drives.

If packratd was down when a run was due, the run still starts when it comes back, as long as it was due less than 12 hours ago. If Packrat cannot read `maintenance.toml`, `backups.toml` or `syncs.toml`, it raises **Some jobs could not be scheduled**. Healthy schedules continue. After repair, Packrat catches up the latest missed run for each plan within the same 12-hour limit.

A Btrfs scrub shows its progress and time left from `btrfs scrub status`. If it finds errors it repaired, the job ends with a warning; errors it couldn't repair (no good copy) end it with an error, and the pool's card and alerts show them too. Canceling runs `btrfs scrub cancel`. On an array that keeps one copy of the data, restore the damaged files from a backup; the kernel's log (`dmesg`) names them. The check and the scrub of one array use the same disks, so one waits for the other.

A ZFS scrub stopped by a resilver (a hot spare kicking in, a disk replaced) ends as **Canceled** with the reason; scrub again when the resilver has finished. A job whose progress can't be read for about 10 minutes (the pool is gone) ends as **Failed** instead of holding its disks.

[Adding and replacing disks](pool-disks.md) runs its long part (a copy, a rebuild, a reshape, a resilver) as a job too ("Add a disk · tank", "Replace a disk · media"), listed here with its steps, progress and log. It holds the pool's disks and the new disk, so the pool's scrub or sync waits until it ends.

## Running something now

On the **Storage** page, a managed pool's card has **Scrub now**, **Check now** or **Sync now**, and shows progress while the job runs. The **Maintenance** page has a button for every task.

![Storage with Scrub now, Check now and Sync now on the pool cards](images/storage-maintenance.png)

From a terminal, `--dry-run` shows the exact commands first:

```console
$ sudo pkr pool sync mediaPool --dry-run
Sync + scrub 8% · mediaPool

What Packrat will run:
  snapraid -c /etc/snapraid.conf diff
  snapraid -c /etc/snapraid.conf --gui --log ">&1" sync   (only if no data disk is missing and at most 50 files were removed)
  snapraid -c /etc/snapraid.conf --gui --log ">&1" scrub -p 8 -o 10

It waits while any of its disks is busy with another job: sda sdh sdf sde sdd sdc sdb sdg

(dry run: nothing was started)
```

`--wait` follows the job until it ends:

```console
$ sudo pkr pool sync mediaPool --wait
…
Started job 18. Follow it with: pkr job show 18
  15:38:01  waiting
  15:38:06  running · Checking what changed
  15:38:21  running · Syncing
  15:38:41  running · Scrubbing
  15:39:01  done · 2 changed · scrub 8% ok
```

On a longer run the line also shows the percentage, speed and time left (for example `running · Scrubbing · 69% · 3584 MB/s`).

**Cancel** stops a running job: `zpool scrub -s`, an mdadm check set back to idle, `smartctl -X`, or for SnapRAID a stop of its unit, which interrupts snapraid cleanly (it saves its state). A waiting job is dropped.

## The sync guard

A SnapRAID sync makes the parity match the disks as they are now. If files vanished because a disk failed or didn't mount, a sync would throw away the parity you need to bring them back. So every sync first runs `snapraid diff`, and **skips the sync** if:

- a data or parity disk is not mounted, or
- the rebuild of a [replaced disk](pool-disks.md#replace-a-disk) didn't finish (it failed or was canceled): a sync would lose the files that aren't back yet. Syncs run again once a rebuild and its check have ended well, or
- a different filesystem is mounted on a disk's folder than the one Packrat recorded (checked by filesystem UUID, before the diff and again just before the sync), or
- more files were removed than the limit (50 by default; change it per pool on the Maintenance page or with `pkr maintenance set <pool> sync --guard N`).

The counts come from `snapraid diff`'s own log file (`/var/lib/packrat/snapraid-diff.log`, rewritten by each run), so they're exact however many files changed. If `snapraid diff` reports differences and the counts still can't be read, the run **fails** and nothing is synced; it never counts as "nothing to sync". **Review the removed files and sync anyway…** on the job (`pkr pool sync <pool> --force`) goes ahead without them.

Packrat records each disk's filesystem UUID when you adopt or import the array (`[[pool.disk]]` in [`pools.toml`](configuration.md#poolstoml)). For an array managed before Packrat recorded them, the first sync records them and says so in its log. If you replace a disk on purpose, stop managing the array and adopt it again, so Packrat records the new disk.

```console
$ sudo pkr job list
ID  JOB                          STARTED      BY              STATE
1   Sync + scrub 8% · mediaPool  4 Dec 18:16  pkr on the NAS  skipped · data disk d3 (/mnt/data/disk3) is a different filesystem than expected (/dev/loop0, UUID aac5f8bb-dec8-4f6c-91b8-4870a3b7f355; expected UUID 6752ecc0-54bf-48a4-8bc4-6fbe22d2faac): skipped to protect the parity
```

The skipped run shows in the history in red, with the list of removed files in its log:

```console
$ sudo pkr job show 6
Job       6 · Sync + scrub 8% · mediaPool
State     skipped · Skipped by the guard: 60 files removed (limit 50)
…
Log
  15:04:35  $ snapraid -c /etc/snapraid.conf --log /var/lib/packrat/snapraid-diff.log diff   (unit packrat-job-6-diff.service)
            Comparing...
            remove guardtest/f1
            …
                  73 equal
                   0 added
                  60 removed
  15:04:52  Skipped by the guard: 60 files removed (limit 50)
```

If you deleted those files on purpose, press **Review the removed files and sync anyway…** under that run, or run `pkr pool sync <pool> --force`. That overrides the guard once; the next runs are guarded again.

## Parity after a SnapRAID import

A SnapRAID array [imported from its disks](import-and-adopt.md#importing-a-snapraid-array-from-its-disks) has its parity disks mounted read-only. The first sync switches them to read-write: it remounts them (`mount -o remount,rw`), takes `ro` out of their `/etc/fstab` lines (keeping a backup in `/etc/packrat/backup/`) and clears `parity_read_only` in `pools.toml`. The job's log shows each step.

## Changing a schedule

On the Maintenance page, each task has an on/off switch, **Daily / Weekly / Monthly**, a day (monthly means the first such day of the month), and a 24-hour time. Changes save at once and need managing mode. The SnapRAID scrub has a percentage and an age instead of a time, because it runs after each sync.

```console
$ sudo pkr maintenance set NASPool scrub --monthly sat --at 01:30
Saved. NASPool scrub: on · Monthly · 1st Sat 01:30
$ sudo pkr maintenance set mediaPool sync --guard 200
Saved. mediaPool sync: on · Daily 03:00 · sync guard 200 removed files
$ sudo pkr maintenance set smart long --off
Saved. smart long: off · Monthly · 1st Sat 03:00
```

Schedules are kept in [`/etc/packrat/maintenance.toml`](configuration.md#maintenancetoml).

## Jobs running now, and the history

**Storage jobs now** at the top lists the scrubs, checks, syncs and SMART tests running or waiting, with **Cancel**. Their logs, and the history of every job, are on the [Jobs](jobs.md) page; **Last** on each task links to that run's log there. A sync the guard skipped is reviewed there too.

## Not yet supported

- A SMART schedule for one disk only, set from its Disk page.
- Imports still run directly, not as jobs.
