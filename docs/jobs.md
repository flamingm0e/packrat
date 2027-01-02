# Jobs

**Jobs** (in the side menu) lists everything Packrat runs in the background, in one place:

- **Storage:** scrubs, TRIM, mdadm checks, SnapRAID syncs, and SMART tests. Their schedules are on [Storage › Maintenance](maintenance.md).
- **Backups:** [snapshot plans](backups.md), [replication plans](backups.md#replication-plans) and [restic plans](backups.md#restic-plans).
- **Sync:** [sync jobs](sync.md), rsync and rclone.
- **Disks:** [adding, replacing and removing disks](pool-disks.md).
- **Files:** **Copy to…** from [Files](files.md), and [moving](docker.md#move-a-stack-to-a-pool) and [deleting](docker.md#delete-a-stack) Docker stacks and their old folders.
- **System:** [updates](updates.md), installs from **System › Storage tools**, and the network installs (Tailscale, ZeroTier, NetBird, WireGuard, the reverse proxy's Caddy and its sign-in, Pangolin's Newt) and the [Beszel agent](beszel.md).

The number next to **Jobs** in the menu counts the jobs running or waiting now.

## The page

The list on the left has the jobs running or waiting now at the top, then the history, newest first, by day (**Today**, **Yesterday**, then the date). Each shows its kind, its state, when it started and how long it took, and who started it when it wasn't the schedule. A running job shows its progress. **Show older** loads more; every job is kept for a year in `/var/lib/packrat/packrat.db`.

The buttons at the top show one kind at a time, with how many of that kind run now, and **Find** searches by job, pool or plan name.

![The Jobs page with nothing picked: today's jobs, one that failed, and what's coming up](images/jobs.png)

With no job picked, the right side shows how many jobs run and wait, **Needs attention** (below), and **Coming up**: the next 24 hours of every schedule (pool maintenance and SMART tests, snapshot, replication and backup plans, second copies, test restores, repository checks, sync jobs, and the maintenance window for updates). Each upcoming row links to where its schedule is set; change it there.

## Needs attention

**Needs attention** lists the jobs that failed or warned in the last 7 days (a SnapRAID sync the guard skipped, for example), until either:

- **you dismiss it:** **Dismiss** beside the job, or **Dismiss all**. A dismissed job stays in the list on the left with its log, and its details say who dismissed it and when.
- **a later run of the same task goes fine:** the same scrub, sync or backup on the same pool or plan. A SMART retest must pass on the same physical disk and be the same kind of test (short or long). The job leaves the list by itself, and a line says so.

![Needs attention: a skipped SnapRAID sync with Dismiss, and one cleared by a later run](images/jobs-attention.png)

Dismissing changes only Packrat's job history, so it works in read-only mode. Dismissing is shared: every admin sees the same list.

```console
$ sudo pkr job dismiss 7
Job 7 (Sync + scrub 8% · mediaPool) dismissed. It stays in the history with its log.
$ sudo pkr job dismiss --all
Nothing needs attention.
```

## A job

Click a job (on the left, or in the summary) to see it on the right: its kind and number, state, progress and time left while it runs, when it started and how long it took, who started it, the disks it uses, a link to where it was set up, the result and its log. Click it again, or **Close**, to go back to the summary. Other pages link to a job with `/jobs?job=<id>`.

![The Jobs page: a finished job and its log](images/jobs-job.png)

**Cancel** stops a running job (**Skip this run** for a waiting one, **Abort test** for a SMART test). One job per disk at a time: a job whose disks are busy waits, and says for what; jobs on other disks run side by side. A Docker stack's job holds the stack and the folders it copies or deletes instead: another change to that stack, or a move into those folders, is refused until it ends. Jobs keep running when you close the page or packratd restarts.

A SnapRAID sync the [sync guard](maintenance.md#the-sync-guard) skipped offers **Review the removed files and sync anyway…**. A job under Needs attention offers **Dismiss** here too.

From a terminal:

```console
$ sudo pkr job list
ID  JOB                          STARTED      BY              STATE
17  Sync + scrub 8% · mediaPool  4 Dec 15:33  pkr on the NAS  done · 1 changed · scrub 8% ok
14  Check · fast                 4 Dec 15:25  pkr on the NAS  done · 0 mismatches
12  Scrub · NASPool              4 Dec 15:18  schedule        done · 0 errors · repaired 0B · took 00:00:01
$ sudo pkr job show 17
$ sudo pkr job cancel 17
$ sudo pkr job dismiss 17
```

## How jobs run

During a ZFS resilver, md recovery or reshape, package transaction, reboot or shutdown, or once a new pool's disks are formatted, **Jobs** and `pkr job cancel ID` prevent unsafe cancellation. Packrat keeps tracking the operation and reserves the disks through the remaining steps.

If an older version left an incomplete job record, Packrat marks it failed on startup. Check the job history and the actual result before retrying. The original operation may already have run.

ZFS scrubs and TRIM, Btrfs scrubs, mdadm checks and SMART tests run inside the kernel or the drive; Packrat starts them and follows their progress. Long commands (SnapRAID steps, rsync and rclone, restic, formatting the disks of a [new pool](create-pool.md#while-the-pool-is-made), disk copies and Btrfs balances, installs) run as transient systemd units, `packrat-job-<id>-<step>.service`, at low CPU and I/O priority, so they keep going if packratd restarts or is upgraded; packratd picks them up again. Their output is in the journal, for example `journalctl -u packrat-job-6-sync.service`. rsync's progress goes to a file in `/var/lib/packrat` instead, removed when the step ends, because the journal would show it only at the end. Packrat records that it is starting a job before issuing the command. After a restart, it checks for an existing transient unit before starting that step again.

## Screenshots

The screenshots come from the dev VM after `dev/vm/scenarios/docs-sync.sh` (see `dev/vm/README.md`), whose sync jobs give the history and what's coming up:

```sh
make docs-screenshots SHOTS="jobs jobs-job"
```

`jobs-attention` needs a job to attend to: on the dev VM, adopt mediaPool, sync it, delete 60 files from `/mnt/media` and sync again, so the guard skips it.
