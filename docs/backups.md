# Backups: snapshot, replication, restic and Borg plans

Packrat has three kinds of backup plan:

- **Snapshot plans** for ZFS datasets and Btrfs subvolumes (below).
- **[Replication plans](#replication-plans)**, which copy ZFS datasets or [Btrfs subvolumes](#replicate-btrfs-subvolumes) to another pool on this NAS or to another host, with the filesystem's own send and receive.
- **[restic plans](#restic-plans)**, which copy folders and [stacks](#back-up-stacks) to a repository in a folder, on S3-compatible storage, on Backblaze B2, on any rclone remote or on a restic REST server, encrypted. [Borg](#borg-plans) can do it too, to a folder or to another machine over SSH.

Packrat can also back up [its own settings](#this-nass-settings), for when the system disk fails.

## The page

**Run now**, **Check** and **Unlock** run what the page shows. If someone edits the plan or its repository before you press the button, nothing starts: Packrat says so and shows the new settings, and you press it again. `pkr snapshot run`, `pkr replication run`, `pkr restic run`, `pkr restic check`, `pkr restic test`, `pkr restic copy run` and `pkr restic repo unlock` do the same with the plan they print. A script that calls the API sends the `revision` it was shown: from `POST /api/v1/jobs/plan`, or from the plan or repository in `GET /api/v1/snapshots`, `/replication` or `/restic`. Without it the run is refused. Schedules don't need one.

A queued snapshot stops if its datasets, subvolumes, recursion or retention changed. Review the new selection before running the plan again. Jobs queued by older versions without a recorded revision also need a new run.

An unreadable backup or sync configuration raises a scheduling alert. Other schedules continue. After repair, Packrat checks missed slots within its [catch-up period](maintenance.md#one-job-per-disk).

The list on the left has every plan under **Backup plans**, the ones that failed or need a look first, then the rest by name, and your [sync jobs](sync.md) (rsync and rclone) under **Sync jobs**, since they're copies of your data as well. Each shows its status, kind, when it last ran and its schedule. The filters show **All**, **Snapshots**, **Replication**, **Backups** (restic and Borg), **Repositories**, **Sync jobs** or **Needs attention**, and the search box finds a plan by name, dataset, folder or kind.

Nothing is opened at first: the right side shows a summary (how many plans and sync jobs, how many are OK, need attention, or are off or not run yet), the ones that need attention with their last result, what runs in the next 24 hours, and [other snapshots on this system](#another-tool-already-takes-snapshots). Times are in the NAS's time zone, as on [Jobs](jobs.md). Click a plan, on the left or in the summary, to see it on the right with its restore points; click it again to go back to the summary. A sync job shows a short summary there and **Open on Sync jobs**, where it's edited. Links from other pages open a plan with `/backups?plan=NAME`.

![Backups: nothing picked, the summary](images/backups-summary.png)

**A repository or target that doesn't answer** never holds the page. A restic plan's restore points come from its repository, and a replication plan's from its target, which may be in the cloud or on another machine. Packrat keeps the last list it read and shows that; it waits about three seconds for a first answer (25 after **Refresh**), then shows the page without it. The plan says "The repository hasn't answered yet" (or the target), and the page asks again every few seconds and fills it in. Packrat gives up on a repository after 90 seconds: the plan then shows **Repository?** with "the repository didn't answer within 90 seconds: is it running and reachable from this NAS?", and it's tried again about two minutes later, and each time after that. In [Files](files.md), a repository that hasn't answered within two seconds is left out of **View as of** that time, so the share's own snapshots aren't held up. From a terminal, `pkr restic list` and `pkr replication list` show `? (the repository hasn't answered yet: ask again in a moment)`.

**New plan** asks which kind: a snapshot plan, a replication plan or a backup plan (with [restic](#restic-plans) or [Borg](#borg-plans)). Its form opens on the right. [Other computers](#other-computers) that back up to this NAS are set up there too.

All three kinds are saved in `/etc/packrat/backups.toml`. Saving one plan never drops another saved at the same moment (from another browser, `pkr`, or a pool or dataset change that updated the plans). If plans of the same kind changed after you reviewed your change, nothing is saved and Packrat asks you to review it again: `the plans changed since you reviewed this change; nothing was saved: review it again`.

![Backups: New plan asks which kind](images/backups-choose.png)

![Backups: the vault replication plan picked, with its restore points on the target](images/backups-replication.png)

A **snapshot plan** takes snapshots of ZFS datasets and Btrfs subvolumes on a schedule and keeps a sensible number of them, such as 24 hourly, 14 daily, 8 weekly and 12 monthly. A snapshot is instant and takes no space until files change, so it's the cheapest protection against deleted or overwritten files and ransomware. It isn't a copy on other disks: a replication plan or a restic plan makes those.

![Backups: the hourly plan with its schedule, retention, last run and restore points](images/backups.png)

## How a plan works

- **Schedule:** every 15 minutes, every hour (on the hour), or daily at a time you choose.
- **Datasets:** one or more ZFS datasets. With **Also every dataset inside them**, one recursive snapshot (`zfs snapshot -r`) covers each dataset and everything below it at the same moment.
- **Btrfs subvolumes** (`<pool>/<path>`): each gets a read-only snapshot, `btrfs subvolume snapshot -r`, into `<pool>/.snapshots/<path>/packrat-<plan>-<date>-<time>`, pruned by the same rules with `btrfs subvolume delete`. Subvolumes inside a subvolume aren't part of its snapshot: tick them too. See [Btrfs subvolumes and snapshots](subvolumes.md).
- **Names:** `<dataset>@packrat-<plan>-<YYYYMMDD-HHMM>`, in the NAS's time zone, for example `NASPool/photos@packrat-hourly-20261205-1400`. When the clocks go back in the fall, an hour happens twice: the second time, names end in `b` (`…-20261101-0100`, then `…-20261101-0100b` an hour later), so that hour's runs take snapshots of their own, and retention counts it as an hour of its own.
- **Keep:** the newest snapshot of each of the last N hours, days, weeks, months and years. **Most recent** keeps the newest N of any age, which is useful for a 15-minute plan. The newest snapshot is always kept.
- **Pruning** happens right after each snapshot, and only ever removes snapshots named after that plan. Snapshots you made by hand, or that another tool made, are never touched by a run: they go only when [you remove them](#remove-snapshots). A run refuses to destroy any other snapshot.
- **A snapshot that can't be removed** doesn't stop the rest: Packrat removes every other snapshot that's due, in every dataset, and the run ends with a warning naming what's left, for example "Took @packrat-hourly-20261217-1700 of …; removed 13 old snapshots; couldn't remove 1: NASPool/photos@packrat-hourly-20261216-1500 (dataset is busy: mounted inside the Docker container immich_server (restart it to let go; it's tried again next run))". It's tried again at the next run. "Dataset is busy" means the snapshot is mounted somewhere. Packrat looks for where: often a container, which keeps its own copy of a snapshot that was open (in Files, or Previous Versions over SMB, say) when the container was made, long after ZFS closed it everywhere else. Restarting that container lets it go.

Each run is a job, like a scrub: it shows on the [Jobs](jobs.md) page with its log (every `zfs` command it ran) and alerts on failure. Snapshot runs don't wait for a scrub or sync on the same disks.

## Create a plan

**New plan** › **Snapshot plan** opens the form:

![A new daily plan for NASPool/apps](images/backups-new.png)

Pick a name, how often, the datasets and how many to keep. The plan shows what Packrat will do and the same thing as a `pkr` command before you create it.

```console
$ sudo pkr snapshot create hourly --datasets NASPool/photos,NASPool/family --every hourly \
    --keep hourly=24,daily=14,weekly=8,monthly=12
Create snapshot plan hourly

Note: Every hour: snapshots of NASPool/photos, NASPool/family named @packrat-hourly-<date>-<time>. Keeps 24 hourly · 14 daily · 8 weekly · 12 monthly. Only this plan's snapshots are ever removed.

Apply this plan? [y/N] y

  ~ /etc/packrat/backups.toml

Done.
```

**Run now** takes the plan's snapshot straight away (and prunes):

```console
$ sudo pkr snapshot run hourly --wait
Snapshots · hourly

What Packrat will run:
  zfs snapshot NASPool/photos@packrat-hourly-20261205-0433 NASPool/family@packrat-hourly-20261205-0433
  zfs destroy <dataset>@packrat-hourly-…   (the ones the plan no longer keeps: 24 hourly · 14 daily · 8 weekly · 12 monthly)

Started job 1. Follow it with: pkr job show 1
  04:33:15  done · Took @packrat-hourly-20261205-0433 of NASPool/photos, NASPool/family
```

**Edit plan** changes the schedule, datasets or retention (`pkr snapshot set`). Turn a plan off without deleting it with `--off` (and back on with `--on`), or untick **Plan on**.

**Delete plan…** stops it. Its snapshots stay; [remove them](#remove-snapshots) when you no longer need them.

A plan on a Btrfs subvolume, from a terminal:

```console
$ sudo pkr snapshot create btr --subvolumes fastPool/photos --every hourly --keep hourly=2 --yes
$ sudo pkr snapshot run btr --wait
  15:41:16  done · Took @packrat-btr-20261206-1541 of fastPool/photos
$ sudo pkr snapshot run btr --wait
  15:42:18  done · Took @packrat-btr-20261206-1542 of fastPool/photos; removed 1 old snapshot
```

## Restore points

The plan shows its newest snapshots. Every snapshot is also visible, read-only, in the dataset's hidden `.zfs/snapshot` folder, for example `/NASPool/photos/.zfs/snapshot/packrat-hourly-20261205-1400/`. Copy a file out of it to restore it. To browse a snapshot or restore from it in the web UI, use [Files](files.md#earlier-versions-and-snapshots-zfs-and-btrfs): **Earlier versions** for one file, or view a folder as of a snapshot and restore from it.

## Another tool already takes snapshots

Two schedulers taking and pruning snapshots of the same datasets get in each other's way, so Packrat looks for other snapshot schedules: cron lines and enabled systemd timers that run `zfs snapshot`, zfs-auto-snapshot, sanoid, znapzend, zrepl or pyznap.

- While such a schedule is active for a pool, a plan on that pool **waits**: it's shown as Waiting and takes no snapshots.
- Tick **Turn it off** when you create or edit the plan (`--disable-old-schedule` in `pkr`). Packrat comments out the cron line (with a backup in `/etc/packrat/backup/`) or disables the timer, and the plan starts.
- Deleting the plan turns that schedule back on.
- A script in `/etc/cron.hourly` and similar folders can't be turned off automatically: Packrat names it, and you remove it yourself.

### sanoid

For sanoid, Packrat reads `/etc/sanoid/sanoid.conf` to learn which datasets it snapshots: every dataset section whose `autosnap` is on (set in the section, or in a template it uses), and with `recursive = yes` everything inside it too. Only plans on those datasets wait; plans on other datasets run while sanoid keeps doing its part.

Turning sanoid off disables its timer, which stops it for **every** dataset in `sanoid.conf`, and the plan warns about that. Either move all of sanoid's datasets into Packrat plans, or keep sanoid and pick other datasets for Packrat. Packrat doesn't edit `sanoid.conf`.

```console
$ sudo pkr snapshot set hourly --disable-old-schedule
Change snapshot plan hourly

~ /var/spool/cron/root   (backup: /etc/packrat/backup/var_spool_cron_root.20261205-0431)
  - 0 * * * * zfs-auto-snapshot --quiet --label=hourly --keep=24 //
  + #packrat-disabled(snapshots-hourly) 0 * * * * zfs-auto-snapshot --quiet --label=hourly --keep=24 //
```

A tool that runs in a container doesn't show up as a schedule. **Other snapshots on this system** lists every snapshot that isn't Packrat's, grouped by name (`autosnap_…`, `zfs-auto-snap_…`), with the newest one, so you can tell when another tool is still active. Stop it there before you rely on a Packrat plan. Once it's stopped, **Remove…** on a group deletes its snapshots: see [Remove snapshots](#remove-snapshots).

## Remove snapshots

A plan's run removes only the plan's own snapshots, by its **Keep**. Every other ZFS snapshot stays until you remove it: the ones another tool made (sanoid's `autosnap_…`, say, after its schedule was turned off), the ones you made by hand, and the ones a deleted plan left. There are two places to do it:

- **A whole group of another tool's:** on Backups, under **Other snapshots on this system**, each group has **Remove…**. It covers every snapshot whose name starts that way, in every dataset.
- **Single snapshots, Packrat's included:** on a pool's [Datasets](datasets.md) page, tick snapshots in a dataset's **Snapshots** list and press **Remove…**.

Both open the same review. Nothing is removed until you confirm it:

![Backups: the review of removing every autosnap_ snapshot, with what stays](images/backups-remove-snapshots.png)

- **What goes**, per dataset: how many, from when to when, and **Unique**, the space only those snapshots hold. The total is the least that is freed: space that only the removed snapshots share between them is freed too, so the real figure is usually higher.
- **What stays**, and why. Packrat never removes a snapshot that a clone was made from, one with a hold (`zfs hold`), or one a replication plan made and still continues from.
- **What Packrat will run:** `zfs destroy` with each snapshot named, and no `-r`, `-R` or `-d`. Only the snapshots in the review go: nothing inside them, and nothing that depends on them.
- **The confirmation:** type the snapshot's name for one, or the number of snapshots for several. If snapshots were taken or removed since the review, the removal stops ("the plan changed since you reviewed it") and shows the new review.

This can't be undone: files that exist only in the removed snapshots are gone for good. A snapshot ZFS refuses to destroy doesn't stop the others; the result names each one left and why (often "dataset is busy": it's mounted somewhere, such as inside a container). Removing needs managing mode; the review works in read-only mode. Removing a snapshot of a running plan is fine: the plan keeps going, with fewer to go back to until it has taken more.

From a terminal, `--dry-run` shows the review and changes nothing. `--yes` doesn't skip the confirmation; scripts give it with `--confirm`:

```console
$ sudo pkr snapshot remove --group autosnap_ --dry-run
Remove 12 snapshots, at least 0 B freed

DATASET            SNAPSHOTS  OLDEST             NEWEST             UNIQUE
NASPool/documents  6          18 Dec 2026 19:25  18 Dec 2026 19:25  0 B
NASPool/photos     6          18 Dec 2026 19:25  18 Dec 2026 19:25  0 B

These stay:
  NASPool/documents@autosnap_2026-11-07_00:00:00_daily: it has a hold (zfs holds NASPool/documents@autosnap_2026-11-07_00:00:00_daily): release it first

What Packrat will run:
  zfs destroy NASPool/documents@autosnap_2026-11-01_00:00:00_daily,…,autosnap_2026-11-06_00:00:00_daily    (6 snapshots, named one by one)
  zfs destroy NASPool/photos@autosnap_2026-11-01_00:00:00_daily,…,autosnap_2026-11-06_00:00:00_daily    (6 snapshots, named one by one)

Note: Frees at least 0 B: the space no other snapshot and no live file shares. Space that only the removed snapshots share between them is freed too.

Note: 1 picked snapshot stays, listed with why.

(dry run: nothing was changed)

$ sudo pkr snapshot remove --group autosnap_ --dataset NASPool/family
…
Type 6 to remove all 6 (the number of snapshots): 6

  $ zfs destroy NASPool/family@autosnap_2026-11-01_00:00:00_daily,…,autosnap_2026-11-06_00:00:00_daily    (6 snapshots)

Removed 6 snapshots.

$ sudo pkr snapshot remove NASPool/documents@before-upgrade
…
Type NASPool/documents@before-upgrade to remove it: NASPool/documents@before-upgrade

  $ zfs destroy NASPool/documents@before-upgrade

Removed 1 snapshot.
```

Btrfs snapshots are removed on the pool's [subvolumes](subvolumes.md) page (`pkr subvolume delete`).

## From the command line

```console
$ sudo pkr snapshot list
PLAN    DATASETS                        SCHEDULE    KEEP                                          SNAPSHOTS  LAST RUN
hourly  NASPool/photos, NASPool/family  Every hour  24 hourly · 14 daily · 8 weekly · 12 monthly  2          5 Dec 04:33 · done

Snapshot schedules of other tools:
  snapshots (zfs-auto-snapshot) · every ZFS pool  root crontab  turned off by plan hourly

Other snapshots (not Packrat's), by name:
  before-upgrade…  1 snapshot of 1 dataset  newest 5 Dec 04:31
```

`pkr snapshot show <plan>` adds the next run, the last result and the newest snapshots. All commands are in the [command line reference](cli.md#pkr-snapshot).

## On a phone

![Backups on a phone](images/backups-phone.png)

## Replication plans

This part is about ZFS datasets. For Btrfs, see [Replicate Btrfs subvolumes](#replicate-btrfs-subvolumes).

A **replication plan** sends ZFS datasets to a dataset on another pool here, on a [linked system](#send-copies-to-a-linked-system), or on another host over SSH, with `zfs send` and `zfs receive`. Each dataset arrives under the target's dataset with its own last name part: `NASPool/photos` sent to `backup/vault01` becomes `backup/vault01/photos`. Tick **With every dataset inside them** to send the datasets inside too (`zfs send -R`).

### How a run works

1. Packrat takes a snapshot of each dataset, named `@packrat-repl-<plan>-<date>-<time>` (with a `b` at the end in the hour the clocks repeat in the fall).
2. It sends it. The first run sends everything. Each later run sends only what changed since the newest snapshot both sides have (`zfs send -i`). The send is **raw** (`zfs send -w`): an encrypted dataset arrives encrypted, and its keys stay here.
3. Here, only the newest of the plan's snapshots stays: the next run starts from it. On the target, the plan's **keep** rules apply (the same rules as snapshot plans: most recent, hourly, daily, weekly, monthly, yearly; the newest is always kept).

A run only ever removes snapshots it named for the plan. Other snapshots of the datasets, here or there, are never touched by it.

The copies are received **read-only** and not mounted by the run (`zfs receive -u`). They take the target's own mountpoint, not the source's, and the source's NFS and SMB sharing properties are left out (`-x mountpoint -x sharenfs -x sharesmb`), so a copy never mounts over the original or shares itself.

- **A dataset already at the target** that isn't the plan's copy is never written to: the run stops and says so. Packrat never uses `zfs receive -F`, which would roll the target back.
- **An interrupted run** (Cancel, a dropped connection, a restart) keeps what arrived (`zfs receive -s`). The next run resumes it first, then sends what changed since. With every dataset inside them, the next run also brings each dataset the interruption left behind up to date before it goes on.
- **A target that's full** ends the run with the reason, and also keeps what arrived: make room, and the next run goes on from there.
- **Each run is a job** on the [Jobs](jobs.md) page, with its progress and log. It runs in its own systemd unit, so it keeps going if packratd restarts. Runs of plans that write the same copy take turns.
- **A run uses the plan as it was when queued.** If you change the datasets, the target or the keep rules before a queued run starts, it fails with "the plan changed after this run was queued: run it again to use the new settings". Changing only the schedule doesn't affect it.
- **With every dataset inside them:** the first run also copies the snapshots those datasets already have. Packrat never removes those on the target.

### Create one

![The New replication plan form, sending NASPool/photos to another host, with its host keys to check](images/backups-replication-new.png)

**New plan** › **Replication plan** asks for:

- a name;
- the datasets;
- where to send them: **Another pool here**, with the dataset there (it must exist), **A linked system** ([below](#send-copies-to-a-linked-system)), or **Another host (SSH)**, with the user, host, port and dataset there;
- when (manual, every hour, or daily at a time);
- how many copies the target keeps.

A copy on the same pool as its source protects against mistakes, not a failed pool; the plan warns about it.

To reach another host, Packrat uses the same SSH key and trusted host keys as [sync jobs](sync.md). The first time, the plan shows the host's key fingerprints. Check one against what that machine shows (`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`) and pick it. Then add Packrat's public key, shown in the plan and on the plan's card, to `~<user>/.ssh/authorized_keys` there. Until then, runs fail with "can't reach the target over SSH … (is Packrat's key in the user's authorized_keys?)". The user needs zfs rights on the target dataset. Root has them. Another user needs them delegated, for example `zfs allow -u backup create,mount,receive,destroy,readonly,mountpoint rpool/vault01`.

```console
$ sudo pkr replication create backup-02 --datasets NASPool/photos --to root@backup-02:rpool/vault01 \
    --every daily --at 01:30 --keep daily=14,monthly=6
Create replication plan backup-02

What Packrat will run:
  zfs snapshot NASPool/photos@packrat-repl-backup-02-<date>-<time>
  zfs send -w -P -v [-i @<the previous run's snapshot>] NASPool/photos@packrat-repl-backup-02-<date>-<time> | ssh -i /etc/packrat/keys/sync_ed25519 -p 22 -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=/etc/packrat/known_hosts root@backup-02 zfs receive -s -u -x mountpoint -x sharenfs -x sharesmb -o readonly=on rpool/vault01/photos
  zfs destroy NASPool/photos@packrat-repl-backup-02-…   (the older ones: the newest stays, the next run starts from it)
  ssh … root@backup-02 zfs destroy rpool/vault01/photos@packrat-repl-backup-02-…   (the ones the plan no longer keeps: 14 daily · 6 monthly)
…
backup-02's host keys:
  ED25519  SHA256:dwt4DbMzSdzQzN4Y5c3WB4/+TQmwJyVy7hcZcwHuVw8
…
Does backup-02's key match what that machine shows? Type its fingerprint's first 8 characters after SHA256: to trust it:
```

### Replicate Btrfs subvolumes

![The New replication plan form with Btrfs subvolumes picked: shelf/photos and shelf/apps go to a folder on backup-02](images/backups-btrfs-new.png)

A replication plan can send [Btrfs subvolumes](subvolumes.md) instead, with `btrfs send` and `btrfs receive`, to a folder on another Btrfs pool here or on another host over SSH. In the form, pick **Btrfs subvolumes** under **What to replicate**. A plan sends one kind or the other: make two plans for both.

The schedule, the keep rules, the jobs and the host keys work as they do for ZFS. Each run takes a read-only snapshot of every subvolume, in `<pool>/.snapshots/<subvolume>/`, and sends what changed since the previous run. A copy arrives as `<folder>/<the subvolume's name>/packrat-repl-<plan>-<date>-<time>`: a read-only subvolume with all the files in it, which you can open like any folder.

What's different from ZFS:

- **The folder must exist.** Packrat makes only the folders inside it. If the folder is missing, or isn't on Btrfs, the run stops before it writes anything: its disk may not be mounted.
- **A subvolume inside another one isn't part of its copy.** The form says which ones there are: pick those too if you need them.
- **A run that breaks off starts again from the beginning** the next time, not from where it stopped. What had arrived is removed first, and the older copies stay whole. The same goes for a target that was full: make room, and the next run sends it again.
- **There's no encryption.** Whoever runs the target can read the copies.
- **Over SSH, the user is `root`:** `btrfs receive` works for no other. The other host needs `btrfs-progs`, but not Packrat.
- **Linked systems store ZFS copies only.** To send Btrfs to a NAS that runs Packrat, use **Another host (SSH)**.

The sizes in the form are measured in the background, because Btrfs has to look at every file, so on a large pool they take a while to appear. You don't have to wait for them.

While a copy is arriving, an empty folder with the copy's name and `.unfinished` stands next to it. Packrat removes it once the target has written everything to its disk. A copy that still has one may have missing or empty files, for example after a power cut: don't use it. The next run replaces it.

```console
$ sudo pkr replication create media-copy --subvolumes shelf/photos,shelf/apps \
    --to root@backup-02:/mnt/btrfs-cold/vault-01 --every daily --at 02:00 --keep daily=14,monthly=6
…
Note: Daily 02:00: sends shelf/photos, shelf/apps to backup-02, into /mnt/btrfs-cold/vault-01/photos, /mnt/btrfs-cold/vault-01/apps. The first run sends 790.0 MiB, so keep both sides on until it's done; each later run only what changed since the previous one. The target keeps 14 daily · 6 monthly of this plan's snapshots; here only the newest of each stays, for the next run to start from.
…
Warning: Not part of shelf/apps's copy: shelf/apps/db. A Btrfs snapshot stops at the subvolumes inside it. Add them to the plan if you need them.
…
$ sudo pkr replication run media-copy --wait
  17:40:52  waiting
  17:40:57  running · Replicating
  17:41:12  done · Replicated 2 subvolumes to root@backup-02:/mnt/btrfs-cold/vault-01: 30.0 MiB sent (snapshot packrat-repl-media-copy-20261229-174052)
```

![A Btrfs replication plan: what it sends, where to, its last run and the restore points on the target](images/backups-btrfs.png)

**To get files back,** copy them out of a copy with any tool, here or there. To get a whole subvolume back, send the copy the other way, then make a writable subvolume of it:

```sh
ssh root@backup-02 btrfs send /mnt/btrfs-cold/vault-01/photos/packrat-repl-media-copy-20261229-174052 | sudo btrfs receive /mnt/btrfs
sudo btrfs subvolume snapshot /mnt/btrfs/packrat-repl-media-copy-20261229-174052 /mnt/btrfs/photos-restored
sudo btrfs subvolume delete /mnt/btrfs/packrat-repl-media-copy-20261229-174052
```

**Don't make a copy itself writable.** Packrat then treats it as yours: it never deletes it, and can't send changes on top of it. If it was the newest one, the next run stops and says that the copies come from none of the snapshots here. Take a writable snapshot of the copy instead, as above.

The same goes for the snapshots this NAS keeps under `.snapshots`: Packrat only deletes, or sends changes on top of, ones that are still read-only. On the target, a writable subvolume counts as a broken transfer only when Packrat's own marker (`<name>.unfinished`) stands beside it. Anything else with a matching name is left alone, and the run's log names it.

### Send copies to a linked system

If the other NAS runs Packrat and is [linked](systems.md) to this one, there's no address, user or key to type. The link sets it all up. A watch-only link is enough, and is the safer choice for a backup box: someone who takes over this NAS then can't use the link to change the other one.

1. **On the NAS that will keep the copies,** allow this one: **System › Systems › May store backup copies here**, with a pool and a limit ([how](systems.md#let-a-linked-system-store-its-copies-here)).
2. **On this NAS,** make a replication plan and pick **A linked system**. Each linked system is listed with its pool and the space left, or the reason it can't be picked.

![The New replication plan form with A linked system picked: vault-deb, its pool and free space](images/backups-linked-new.png)

Both systems need ZFS and Packrat 1.12 or newer. The copies travel over SSH, so SSH has to be on there (System › Services) and open to this NAS (Network › Firewall). The plan tries the connection before anything is saved, and says what to open.

What's different from another host:

- **The other NAS picks the place:** `POOL/replicas/THIS-NAS/…`, so copies from two systems never clash.
- **The key can only add this NAS's copies, and [bring them back](#bring-a-copy-back).** It's made for this one linked system, and there it can do nothing else: no shell, no other system's copies, no other dataset, no changing and no deleting.
- **The other NAS removes the old copies,** by the plan's keep rules, but never below what it always keeps (7 daily, unless it was set differently). So a mistake or a break-in here can't empty the backups.
- **It warns too.** If this NAS is off or broken, its own alerts can't tell you. The other one notices that no copies come ([below](#copies-from-other-systems)).
- **An encrypted dataset** arrives encrypted, and its key stays here. Keep a copy of that key somewhere else as well: without it the copies can't be read.

![The photos-backup plan, with its restore points on vault-deb](images/backups-linked.png)

```console
$ sudo pkr replication create photos-backup --datasets NASPool/documents,NASPool/team \
    --to-system vault-deb --every daily --at 02:00 --keep daily=14,monthly=6

$ sudo pkr replication run photos-backup --wait
  04:07:55  done · Replicated 2 datasets to vault-deb (linked) · NASPool/replicas/vault-dev: 515.9 MiB sent (snapshot packrat-repl-photos-backup-20261227-040730)
```

When a run fails, its message says which side to look at:

| Message | What to do |
|---|---|
| can't reach vault-deb over SSH … | On vault-deb, turn SSH on and open it to this NAS |
| this NAS's copies reached the limit vault-deb set for them | Raise the limit there, or keep fewer copies. What arrived is kept |
| the connection to vault-deb was lost | Nothing: the next run resumes from there |
| vault-deb no longer accepts this NAS's link | It was revoked there: link again, and allow the copies again |
| the ZFS on vault-deb is older and can't take this copy | Update ZFS there |

Removing the link here turns off the plans that use it, and says which. The copies there stay.

### Bring a copy back

A copy on a linked system comes back as a **new dataset** here. It never goes over one that exists: look at the files first, then decide.

1. Open the plan in Backups. Under **Restore points on …**, click **Bring back…** next to a copy.
2. Pick the dataset and the copy (the newest, unless you choose another), and the pool and name for the new dataset. The name starts as `documents-from-vault-deb`.
3. **Bring it back** starts a job.

![Bring back NASPool/documents from vault-deb: the copy, the pool, the new dataset's name, and the commands](images/backups-bring-back.png)

```console
$ sudo pkr replication bring-back photos-backup --dataset NASPool/documents --wait
  04:41:25  waiting
  04:41:30  running · Bringing back
  04:41:45  done · Brought back documents from vault-deb as NASPool/documents-from-vault-deb: 512.9 MiB sent
```

- **It arrives read-only and in no share.** To write to it, run `sudo zfs set readonly=off NASPool/documents-from-vault-deb`. To use it in place of the old dataset, rename the two under Storage; Packrat doesn't swap them by itself.
- **If the connection is lost,** the job tries again and goes on from what arrived. If it still fails, or you cancel it, what arrived is kept: bring the same copy back under the same name to go on, or destroy the dataset under Storage.
- **An encrypted dataset arrives locked.** Unlock it under Storage with the passphrase or key it has always had. The other NAS never had that key.
- The datasets inside it come back too, if the plan sent them.
- Both systems need Packrat 1.12.1 or newer.

**If the other NAS allowed this one before version 1.12.1,** it only takes copies until its admin allows reading them back: there, in System › Systems, open **Change…** and save, or run `pkr systems allow-copies` for this NAS again.

**Copies no plan here sends** are listed in Backups under **Your copies on linked systems**: from a plan you deleted, or from before this NAS was reinstalled. `pkr replication copies` lists every copy of this NAS's on the linked systems:

```console
$ sudo pkr replication copies
On vault-deb:
  DATASET    SENT AS            PLAN HERE      COPIES  NEWEST        SIZE
  documents  NASPool/documents  photos-backup  1       27 Dec 04:07  512 MiB
  family     -                  -              1       27 Dec 04:13  104 KiB
  team       NASPool/team       photos-backup  1       27 Dec 04:07  3.0 MiB

$ sudo pkr replication bring-back --from vault-deb --dataset family
```

### After a reinstall

When this NAS is lost, its copies on the linked system are still there. The new installation has to be given them, because a system's name proves nothing.

1. Install Packrat, with the **same name** for the NAS as before, and [link](systems.md) the other system again.
2. **On the NAS that keeps the copies,** its admin [says that it's the same NAS](#hand-copies-to-a-reinstalled-system). Until then, the new one can't read them or add to them.
3. Here, the copies are in Backups under **Your copies on linked systems**. Bring back the ones you need, with their old dataset names if you like.
4. To carry on with the copies there, bring back the **newest** one of each dataset, make it writable, and create a replication plan with the **old plan's name** and the same datasets. Its first run sends only what changed.

![Backups on the reinstalled NAS: its old copies on vault-dev, each with Bring back…](images/backups-held.png)

A [settings backup](#this-nass-settings) brings the plans back, but not this permission. With one on the same linked system, first-run setup links it and asks for that permission: [Restore a NAS's settings](restore-settings.md#from-a-linked-system).

### Copies from other systems

On the NAS that keeps the copies, Backups lists each sender under **Copies from other systems**: its schedule, the newest copy, how many are kept, the space used of its limit, its [settings backup](#on-a-linked-system) and each dataset.

![Backups on vault-deb: the copies vault-dev stores there](images/backups-copies.png)

- **Overdue:** when a scheduled copy is more than 48 hours late, its state says so and an alert goes out, **A linked system's copies here are overdue** ([Notifications](notifications.md)). Nothing is removed while none arrive.
- **Stopped:** the link or the permission has ended. The copies stay until you remove them.
- **Its settings** are encrypted: this NAS can't open them, only keep them, and every copy stays. They're overdue like the others, after 48 hours. **Remove the settings copies…** deletes only them, and its next backup starts a new set.
- **Remove these copies…** deletes them all, settings included, and ends the permission. It asks you to type the system's name.
- They're read-only, not mounted and in no share. Destroying the pool says whose copies are on it. The dataset that holds them all can't be destroyed or renamed under Storage: use **Remove these copies…**.

#### Hand copies to a reinstalled system

When a system links again under the name of one whose copies are here, Backups asks: **Is this the same vault-deb?** It shows when each of the two was linked and last seen, its address and its certificate, and what's here. Nothing is allowed until you answer.

![Is this the same vault-deb? The old system and the one that asks, side by side](images/backups-takeover.png)

- **Hand the copies over** only if you reinstalled that NAS yourself. A reinstalled one has another certificate, so compare it with the one that NAS shows: the first line of `sudo pkr systems` there, or in full beside a link code. It can then read the copies and bring them back, and its plans continue them. The old one's key stops working for good.
- **Not mine: refuse** keeps the copies here, closed to the new system. You can still hand them over later.

```console
$ sudo pkr systems copies vault-deb                                  # both, side by side
$ sudo pkr systems hand-over vault-deb --from vault-deb@2026-12-27   # the day the old one was linked
$ sudo pkr systems refuse-copies vault-deb
```

`pkr systems copies` shows them all:

```console
$ sudo pkr systems copies
FROM       DATASET                     STATE  NEWEST     USED     LIMIT  ALWAYS KEPT
vault-dev  NASPool/replicas/vault-dev  ok     2 min ago  516 MiB  8G     7 daily
```

### From the command line

```console
$ sudo pkr replication list
PLAN   SENDS                              TARGET                      SCHEDULE     COPIES THERE  LAST RUN
vault  NASPool/photos, NASPool/documents  NASPool/backups (this NAS)  Daily 02:00  1             7 Dec 23:23 · done

$ sudo pkr replication run vault --wait
  23:18:10  waiting
  23:18:15  running · Replicating
  23:18:20  done · Replicated 2 datasets to NASPool/backups (this NAS): 2.5 GiB sent (snapshot packrat-repl-vault-20261207-231810)
```

`pkr replication show <plan>` adds the newest copies on the target. Deleting a plan stops it. The copies on the target stay, and so does the newest of the plan's snapshots here: destroy them yourself when you no longer need them. All commands are in the [command line reference](cli.md#pkr-replication).

## restic plans

A **restic plan** backs folders up with [restic](https://restic.net) to a **restic repository**. A repository is set up once, with its password and keys, and plans pick it by name. Several plans can share one: restic stores what they have in common only once, and each plan's snapshots are tagged with its name (`packrat-<plan>`), so a plan's **Keep** removes only its own, and only those this NAS made. A repository can be a folder (another disk, or a mount), any **S3-compatible** storage (AWS, Garage, MinIO, Wasabi…), **Backblaze B2**, any **rclone remote** from [Storage › Remotes](remotes.md) (Google Drive, OneDrive, SFTP, WebDAV …: pick the remote and a folder on it, like `restic-nas`; restic starts rclone itself with Packrat's remotes, so there are no keys to give: `rclone:REMOTE:PATH`), or a **REST server** ([rest-server](https://github.com/restic/rest-server) or a service that speaks its protocol; see [below](#a-rest-server)). Everything in the repository is encrypted with its password, and restic stores only what changed since the last backup.

![A restic plan to an rclone remote with its last run and restore points](images/backups-restic.png)

### Repositories

Repositories are listed under the plans. [**Copy to another repository…**](#a-second-copy) keeps a second copy of it. Selecting one shows where it is, which plans use it, when it was last checked and pruned, when it's checked next, and its [locks](#locks), read when you open it. **Check now…** checks it, quickly (restic reads 5% of the data) or in full (see [Runs, retention and checks](#runs-retention-and-checks)). **Unlock…** removes stale locks. **Edit** changes where it is, its keys or its password. **Remove…** stops using it, but only when no plan uses it any more: the repository, its snapshots, its password and keys stay where they are.

![The repository local, shared by the plans local and drive](images/backups-repo.png)

**New plan** › **restic repository** sets one up: a name, where it is, its keys and its password. For a **Folder** or an **rclone remote**, **Browse…** opens a folder picker on the pools or on the remote, and **New folder here** names a folder that restic makes when it creates the repository. A new plan can also add a repository right in its form (**Add a repository…** under **Where it goes**).

![A new restic repository on Backblaze B2](images/backups-repo-new.png)

![Browsing an rclone remote for a new repository's folder](images/backups-restic-remote.png)

Setting a repository up:

1. installs restic if it isn't there yet (from EPEL on EL10);
2. writes the **repository password** to `/etc/packrat/secrets/restic-<repository>.password`, and the **S3 or B2 keys** to `/etc/packrat/secrets/restic-<repository>.env`, both readable by root only and never shown again;
3. opens the repository, or creates it (`restic init`) if it doesn't exist yet. An existing repository, one you made with restic yourself or with another tool, is used as it is: give its password.

Leave the password empty and Packrat makes one and shows it **once**. Without the password, nothing can be restored: keep a copy away from the NAS. If the repository can't be reached within 90 seconds (a wrong address, bucket or key), or the password is wrong, nothing is saved, the password and keys that were saved before are put back, and the change says why. The same happens if writing a secret or saving `backups.toml` fails partway: the repository keeps its working password, keys and certificate. A new repository with the name of a deleted one (or of a plan from before repositories) uses the password left in `/etc/packrat/secrets/` instead of making a new one; if you give the new repository its own password, the old one is kept next to it as `restic-<name>.password.kept-<date>`, dated when the old password was written (you need it to restore from the old repository), and the change says so. A kept copy is never written over: if that name already holds another password, the next free `-2`, `-3`, … is used. If a saved password, key or login can't be read (for example, its permissions changed), nothing is changed and the change says which file: Packrat never replaces a secret it couldn't copy first. Changing only the S3 or B2 keys opens the repository with the new keys first, the same way: mistyped keys are refused and the working ones stay.

```console
$ sudo pkr restic repo add usb --repo /mnt/media/restic-usb --dry-run
Add restic repository usb

What Packrat will run:
  make a repository password in /etc/packrat/secrets/restic-usb.password (root only; shown once)
  restic -r /mnt/media/restic-usb cat config   (the repository exists: use it; it doesn't: restic init)

Note: Sets up usb at /mnt/media/restic-usb. Plans pick it under Where it goes, and share it: restic stores what they have in common once.

(dry run: nothing was changed)

Warning: A repository on this NAS protects against deleted files and mistakes, not against losing the NAS. Keep a copy elsewhere too (S3 or B2, or a sync job).
$ sudo pkr restic repo
REPOSITORY  WHERE                                       PLANS         LAST CHECK           PRUNED
local       /mnt/media/restic-local                     local, drive  17 Dec 03:38 · done  17 Dec 03:37
cloud       rclone remote · cloud:srv/cloud/restic-nas  cloud         -                    -
$ sudo pkr restic repo show local
Repository  local
Where       /mnt/media/restic-local
restic      /mnt/media/restic-local
Used by     local, drive
Last check  17 Dec 03:38 · done
Next check  Sun 20 Dec 05:00
Pruned      Thu 17 Dec 03:37
Locks       none

restic by hand (repairs: see the guide, Backups › When a check finds problems):
  sudo bash -c 'restic -r /mnt/media/restic-local --password-file /etc/packrat/secrets/restic-local.password --cache-dir /var/cache/packrat/restic <command>'
```

Repositories are written the way restic writes them: a folder (`/mnt/backup-disk/restic`), `s3:https://host[:port]/bucket[/folder]`, `b2:bucket[:folder]`, `rclone:remote:folder` or `rest:https://host:port/path/`. For B2, use a bucket-specific application key: its key ID goes in **Account ID or key ID**.

**Upkeep.** Plans that share a repository run one at a time. Each run backs up and then removes the plan's own old snapshots (`restic forget`). Once a day, after the last plan that uses the repository, its run also prunes the repository (`restic prune`), which frees the space old snapshots held; a repository that wasn't pruned for 26 hours is pruned after the next run, so manual plans and plans that run after a sync job get pruned too. A repository that an enabled plan uses is checked every Sunday at 05:00, unless it's on an append-only server. Snapshots that another restic client made in the repository are never forgotten or pruned by Packrat.

**Plans saved before repositories.** When Packrat updates from a version without repositories, each restic plan's repository becomes a repository named after the plan, with the plan's password and keys. Plans that wrote to the same place share one repository, with the first plan's password (both passwords open it), and the Backups page says so until you press **Got it** (`pkr restic repo dismiss`). Nothing in the repositories themselves changes.

### Create a plan

**New plan** › **Backup plan** asks for the **Backup program** (restic, or [Borg](#borg-plans)), the folders, the [stacks](#back-up-stacks), what to **leave out** (patterns; `--exclude` from `pkr`), **Where it goes** (a repository), how often and how many snapshots to keep. **Add a folder…** opens a folder picker on the pools: pick a pool, open folders, and press **Back up this folder**; or type a path and press **Add**. Keep counts go from 0 to 10000 each. **Test a restore every month** is ticked for a new plan ([Test restores](#test-restores)).

![Picking a folder to back up: the pools, then the folders in NASPool](images/backups-restic-picker.png)

![The New backup plan form, with the repository cloud picked](images/backups-restic-new.png)

```console
$ sudo pkr restic create photos-usb --sources /NASPool/photos --repository local --every daily --at 05:00 --keep daily=7,weekly=4 --dry-run
Create restic plan photos-usb

Note: Daily 05:00: backs up /NASPool/photos to local (/mnt/media/restic-local), tagged packrat-photos-usb. Keeps 7 daily · 4 weekly; restic forget removes the rest, of this plan only.

Note: The repository is pruned once a day, after the last plan that uses it (it frees the space old snapshots held).

Note: The repository local is shared with the plans local, drive: plans on the same repository run one at a time.

(dry run: nothing was changed)
```

`pkr restic create` takes `--repository NAME`; where the repository is, its keys and password are given once, to `pkr restic repo add`.

### Back up stacks

A restic plan can take the [stacks](docker.md) Packrat manages, beside folders or instead of them. Under **Stacks to back up**, tick a stack to back up everything it needs to run again:

- its **compose folder**, with everything in it;
- the **folders its containers write to**;
- its **Docker volumes**.

Each is listed with its size, and can be ticked or left out. These start unticked: a folder that several stacks use (a media library, usually), one the containers only read, and one that another plan backs up already.

![A new restic plan with three stacks, one of them stopped during its backup](images/backups-apps.png)

**The containers keep running.** Where the files are on ZFS or Btrfs, Packrat takes a snapshot of them all, restic reads the snapshot, and Packrat deletes it afterward. The files of one pool are caught at one moment, so a database is saved as after a power cut, which the usual ones are built to recover from. The paths in the backup are the original ones.

**A folder or volume that can't be in a snapshot** (on ext4 or XFS, such as `/var/lib/docker` on most system disks, or on a SnapRAID pool) is read while it changes. A database there may not be usable from that copy. The form says so for each such stack, and doesn't refuse it. A folder is also read this way, all of it, when a Btrfs subvolume inside it has a space or another character in its name that a snapshot can't be used with.

**Stop the stack during its backup** is off for every stack until you turn it on. The form says how long the stack will be down:

- everything in snapshots: only while the snapshot is taken, usually seconds to a minute;
- something that can't be in one: until its files are backed up.

Only the services that were running are stopped and started again. They start again whatever happens to the backup: when it fails or is canceled, and after packratd or the NAS restarts. If a stack doesn't start, Packrat tries again for about five minutes, and then the job ends with an error that names it. Until the stacks run again, the job stays open and nothing else works on them.

Each run reads the compose file again, so a folder or volume you add to a stack is backed up from the next run, unless it's one of the kinds that start unticked. The job's log says what was added.

Before deleting a stack or stopping management, edit each plan that includes it. Clear the stack under **Stacks to back up** and save the plan. If it was the only source, choose another source or remove the plan.

**A run fails, and removes no old snapshots, when something is missing:** a stack Packrat doesn't manage any more, a compose file it can't read, or a folder whose disk isn't mounted. Otherwise an empty folder would slowly push the good backups out.

Not backed up: volumes without a name (Docker makes a new one with each container: name it in the compose file), volumes on a network share or from a volume plugin, and images, which Docker downloads again. The form names those volumes.

```console
$ sudo pkr restic stacks
STACK    FOLDER OR VOLUME                    SIZE      TAKEN                 SNAPSHOT
notes    /NASPool/apps/notes                 38.4 MiB  yes                   yes
player   /NASPool/apps/player                148 B     yes                   yes
         /mnt/media                          20.4 GiB  no: used by 3 stacks  no: /mnt/media has no snapshots
tickets  /NASPool/apps/tickets               166 B     yes                   yes
         tickets_pgdata                      38.4 MiB  yes                   no: /var/lib/docker has no snapshots

$ sudo pkr restic create apps --stacks notes,tickets,player --stop tickets --repository cloud --keep daily=7,weekly=4
```

`--leave-out STACK:FOLDER` leaves a folder or volume out, and `--take STACK:FOLDER` takes one that starts unticked. To bring a stack back, see [Restore a stack's data](#restore-a-stacks-data).

### A REST server

Pick **REST server** for a new repository and give the **Server address**: `https://host:port/` and the repository's path on the server, like `https://backup.lan:8000/nas/`. On a server run with `--private-repos`, the path starts with your user name. Packrat adds the closing `/` and refuses a user name in the address.

- **User name and password** (optional): the server's login, for a server with an `.htpasswd` file. They go in `/etc/packrat/secrets/restic-<repository>.env` (root only, never shown again) and reach restic as `RESTIC_REST_USERNAME` and `RESTIC_REST_PASSWORD`, never on a command line. Spaces, quotes, `\` and `$` can't be used in them. Leave both empty for a server without a login. On an existing repository, empty fields keep the saved login, but only on the same server: Packrat sends a saved login only to the server (`https://` or `http://`, host and port) it was given for. Moving a repository to another server needs that server's login, or **No login** (`--no-login`): "the server changed from https://backup.lan:8000 to https://new.lan:8000, so the saved login isn't sent to it: give the login for https://new.lan:8000, or choose No login". **No login** on an existing repository also drops a saved login. A new repository never takes the login a deleted one of the same name left.
- **The server uses its own certificate (self-signed)**: for an `https://` server whose certificate the system doesn't trust, such as one made with `openssl` for rest-server. Paste the server's certificate (rest-server's `public_key`, never its private key) or press **Load from a file…**. Packrat keeps it as `/etc/packrat/secrets/restic-<repository>.cacert`, and restic checks the server against it instead of the system's certificates. Leave it off for a certificate from a public authority, such as Let's Encrypt.
- **The server is append-only (it refuses deletes)**: for `rest-server --append-only`, which keeps a NAS that's broken into from deleting its own backups. Runs back up and stop: there is no `forget` or `prune`, which the server would refuse, so a plan's **Keep** says "Everything (the server is append-only)", and the repository isn't checked on a schedule (a check would leave its lock there). Remove old snapshots on the server itself, or from a machine allowed to delete.

Plain `http://` works too, with a warning: restic encrypts the backups, but a login can be read on the way. A wrong login fails with "the server refused the login (401 Unauthorized)", and a self-signed certificate without **The server uses its own certificate** fails, after 90 seconds of restic retrying, with "the server's certificate isn't one the system trusts (self-signed?)". As with keys, nothing is saved and the working settings are put back.

![A new restic repository on an append-only REST server with its own certificate](images/backups-restic-rest-new.png)

![A restic plan on an append-only REST server](images/backups-restic-rest.png)

```console
$ sudo pkr restic repo add offsite-rest --repo rest:https://localhost:8000/nas/ --cacert /srv/rest-tls/public_key --append-only --keys --dry-run
REST server user name: nas
REST server password:
Add restic repository offsite-rest

What Packrat will run:
  make a repository password in /etc/packrat/secrets/restic-offsite-rest.password (root only; shown once)
  write the server's certificate to /etc/packrat/secrets/restic-offsite-rest.cacert
  write the REST server's login and where its certificate is to /etc/packrat/secrets/restic-offsite-rest.env (root only)
  restic -r rest:https://localhost:8000/nas/ cat config   (the repository exists: use it; it doesn't: restic init)

Note: Sets up offsite-rest at REST server · https://localhost:8000/nas/. Plans pick it under Where it goes, and share it: restic stores what they have in common once.

Note: The server is append-only: the plans that use it keep every snapshot, and Packrat never runs forget or prune there.

(dry run: nothing was changed)
```

`pkr restic repo set NAME --cacert none` goes back to the system's certificates, and `--append-only=false` turns forgetting and pruning back on (give the plans a `--keep` too).

### Back up a cloud drive or another remote

restic backs up folders on the NAS, so a remote (Google Drive, OneDrive, a bucket, an SFTP server …) is backed up in two steps:

1. an [rclone job](sync.md#rclone-jobs) copies (or syncs) the remote into a folder on a pool, such as `/NASPool/drive-copy`;
2. a restic plan backs that folder up, with **When** set to **After a sync job**.

**Runs after** lists the rclone jobs that copy or sync from a remote into a pool folder (not bisync jobs, and not copies the other way). Picking one adds its folder to the folders to back up. Switching jobs replaces the suggested folder. Folders you added yourself stay. The folder may not exist yet: the job's first run makes it. The plan has no schedule of its own. It runs each time the job finishes, whether from the job's schedule, **Run now** or `pkr sync run`. If that run fails, is canceled, or is only a dry run (an rclone sync's first run copies nothing), the plan's run is **skipped**, so a snapshot never holds a half-copied folder. Changing the mode, source or destination during a run also skips the linked backup. The next run of that job waits for its linked backups to finish, even if they are waiting for another backup to release the repository. The plan shows **Skipped** with the reason, and **Open drive-copy** takes you to the job. Packrat sends no second alert, because the job's failure already sent one. **Back up now anyway…** backs the folder up as it is, after asking, and so does **Run now**: neither runs the job first.

![The New restic plan form with When set to After a sync job](images/backups-restic-after-new.png)

![A plan that runs after an rclone job, whose last run was skipped because the job failed](images/backups-restic-after.png)

On [Sync jobs](sync.md#rclone-jobs) the job shows **Then**: the plans that run after it. Editing the job so that a plan can't follow it any more (a bisync, or a remote as the destination) sends those plans back to **Manual**, and so does deleting the job; the review says so, and their snapshots stay. If you move the job's destination to another folder, the review warns that the plan still backs up the old one. Tick **Back up the new folder instead** (`pkr sync set … --backup-new-folder`) to change the plan too. A pool or dataset deleted with the job in it also sends the plan back to Manual.

```console
$ sudo pkr restic create drive --sources /NASPool/drive-copy --repository local --after drive-copy --keep daily=7,weekly=4,monthly=24
Create restic plan drive
…
Note: After drive-copy: backs up /NASPool/drive-copy to local (/mnt/media/restic-local), tagged packrat-drive. Keeps 7 daily · 4 weekly · 24 monthly; restic forget removes the rest, of this plan only.

Note: Runs each time drive-copy finishes, from its schedule or when someone starts it. If that run fails, is canceled or is only a dry run, this plan's run is skipped and the plan shows why, so a snapshot never holds a half-copied folder.
$ sudo pkr jobs
ID  JOB                        STARTED       BY                STATE
16  Backup · drive             -             after drive-copy  canceled · Skipped: drive-copy failed (rclone failed (exit 3): INFO+2: Failed to copy: directory not found)
15  Sync · drive-copy          12 Dec 23:34  pkr on the NAS    failed · rclone failed (exit 3): INFO+2: Failed to copy: directory not found
14  Backup · drive             12 Dec 23:34  after drive-copy  done · Backed up: 2 new and 0 changed files, 3.0 MiB added (snapshot f684fb41)
```

`pkr restic set drive --every daily --at 03:30` puts the plan back on a schedule. In `backups.toml` the plan has `every = "after"` and `after = "drive-copy"`.

### Runs, retention and checks

- **Run now** (`pkr restic run`) and each scheduled run (manual, hourly, daily at a time, or after an rclone job) appear on the [Jobs](jobs.md) page with progress, the time left and a summary: "Backed up: 2 new and 0 changed files, 2.0 GiB added (snapshot d35b1ecd)". restic runs in its own systemd unit, so it keeps going if packratd restarts.
- After each backup, `restic forget --tag packrat-<plan> --host <this NAS> --keep-…` removes the snapshots the plan no longer keeps (the same rules as snapshot plans: most recent, hourly, daily, weekly, monthly, yearly). Only the plan's snapshots made under this NAS's host name are ever removed, so other backups in the same repository are safe, also those of another Packrat system whose plan has the same name. Two systems that share a repository need different host names, or they count as one. After you rename the NAS, snapshots made under the old name stay until you remove them with restic. Up to v1.11.7 the host name wasn't checked: a plan also thinned out the snapshots of a plan with the same name on another system. Runs and checks of this NAS's plans that share a repository take turns (the second waits for the first, like jobs that share a disk; two systems don't wait for each other, so schedule them well apart), because restic locks the repository for removing snapshots and for checks.
- **Check now…** (`pkr restic check`) runs `restic check --read-data-subset=5%` (**Quick**): it verifies the repository's structure and reads 5% of the data. That's the weekly check too. **Full** (`pkr restic check --full`) runs `restic check --read-data`, which reads all the data and finds damage the quick check can miss. A full check of a cloud repository downloads all of it, which takes hours and may cost download fees, so it only runs when you start it. Plans on the repository wait while a check runs.
- Before removing old snapshots, pruning or checking, a run or check removes [stale locks](#locks) (`restic unlock`), and its result says so: "…; removed 1 stale lock first". This keeps a run that was killed (the NAS restarted during a backup, say) from stopping every run after it.
- On an **append-only** REST server, a run ends after the backup: "…; old snapshots stay: the server is append-only". Nothing is removed.
- **The folders' disks must be there.** Packrat records the filesystem each folder is on when you save the plan, and checks it before every backup. If a disk isn't mounted or another one is in its place, the run fails before restic starts ("the filesystem under /mnt/disk/photos changed or is missing … Nothing was backed up, and the old snapshots stay"), so snapshots of an empty mount point never push the good ones out. Mount the disk again, or, if the change is right (the folder moved to a dataset of its own, say), edit the plan, read the review's warning and save it. A plan saved by an earlier Packrat has its filesystems recorded on its next run. If one of its folders is on the system disk (outside `/home`), that run is refused until you save the plan once.
- Files restic can't read (exit 3) make the run a warning, not a failure: the snapshot is made without them, and the log names them. Because that snapshot is incomplete, the run skips `forget` and keeps every older snapshot: "…; some files couldn't be read (see the log), so old snapshots were kept".
- A run uses the plan as it was when the run was queued. If you edit the plan's repository, folders, excludes or retention before a queued run starts, the run fails with "the plan changed after this run was queued: run it again to use the new settings". If you edit them while the backup is running, the backup finishes but `forget` (and a prune) is skipped, with a warning: "old snapshots weren't removed: the plan changed during the backup". Changing only the schedule doesn't affect a run.

### Locks

restic locks a repository while it works on it. A backup takes a shared lock, so several backups can run together; removing old snapshots, pruning and checking take an exclusive lock, which waits for no one: if another restic holds any lock, restic stops with "the repository is locked" (exit 11). A restic that's running refreshes its lock every 5 minutes. A restic that was killed, or a computer that went to sleep during a backup, leaves its lock behind.

A lock is **stale** when its process is gone from this NAS, or when it hasn't been refreshed for 30 minutes (restic's own rule). Stale locks are safe to remove, and Packrat removes them on its own before each run's cleanup and each check. A **live** lock belongs to a restic that may still be working, such as a laptop backing up to the same repository: Packrat never removes it.

A repository's details list its locks: who holds each (the user and computer, or this NAS), its process, whether it's shared or exclusive, when it was last refreshed, and **Stale** or **Live**. **Read again** reads them again. If a lock is there but can't be read (the repository didn't answer in time, say), the list says how many couldn't be read and why, and the repository still shows **Locked**: it never shows "None" for locks it couldn't look at. A job that stops on a lock names who holds it:

```
failed · restic check couldn't start (exit 11): the repository is locked by restic on laptop (root, PID 1365564, shared, refreshed 17 Dec 20:15)
```

Backups still run while a repository is locked; old snapshots aren't removed until it's unlocked.

**Unlock…** shows which locks it removes and which stay, then runs `restic unlock` as a job (`pkr restic repo unlock <repository>`). It removes stale locks only, so it can't break a running backup; a lock that's still live afterward is named in the result: "No stale locks to remove; still locked by restic on laptop (…): a live lock stays until its restic finishes, or 30 minutes after it was last refreshed". Unlock needs managing mode, and waits for runs and checks of the repository. It isn't offered on an append-only REST server, which refuses the delete: remove locks there on the server.

![A repository with a stale lock, and Unlock reviewed](images/backups-locks.png)

To remove a lock that's still live, from a restic you know has stopped for good (a laptop that won't come back, say), run `restic unlock --remove-all` by hand (see the next section for the command line). Don't use it while that restic might still be running: it can damage its backup.

### When a check finds problems

(For a Borg repository, see [Repair a Borg repository](#repair-a-borg-repository).)

A failed check means restic found damage in the repository: a pack file that can't be read, a snapshot that points at missing data, an index that doesn't match. The check's log on the [Jobs](jobs.md) page says which, and restic suggests the commands that fix it. The repository's details say so, with the command line to start from.

Packrat doesn't repair a repository. `restic repair` rewrites the index or the snapshots, and `repair snapshots --forget` removes broken snapshots for good: the right step depends on what the check found, and a wrong one loses backups. Run it by hand on the NAS:

1. Stop the plans on the repository from starting meanwhile (**Edit plan**, clear **Plan on**; or `pkr restic set <plan> --off`), and wait for any running job.
2. Start from the command line `pkr restic repo show <repository>` prints, which uses Packrat's password, keys and cache. Run it from a folder with room: `repair packs` saves a copy of each damaged pack there (`pack-<id>`).
3. Run the repair the check asked for:
   - A damaged pack: `restic repair packs <pack ID>`, then `restic repair snapshots --forget`.
   - A broken index: `restic repair index`.
   - Snapshots that point at missing data: `restic repair snapshots --forget`.
4. Check again with **Check now…** › **Full**, then turn the plans back on (`--on`). Delete the saved `pack-<id>` copies once the check passes. The next backup stores again any file whose data was lost.

For example, with a pack file damaged on purpose in the dev VM:

```console
$ sudo pkr restic check damaged --full --wait
…
  20:23:57  failed · restic check found problems (exit 1): see the log, and the guide's repair steps (Backups › When a check finds problems)
$ sudo pkr job show 193
…
            pack d942ec272d15996ee87b9b3b5779bc88efde9e8636afe3de76c103f8b762039b contains 2 errors: [blob 301fc477…: decrypting blob <data/301fc477> from pack d942ec27… failed: ciphertext verification failed …]
            The repository contains damaged pack files. These damaged files must be removed to repair the repository. …
            restic repair packs d942ec272d15996ee87b9b3b5779bc88efde9e8636afe3de76c103f8b762039b
            restic repair snapshots --forget
$ cd /var/tmp
$ sudo bash -c 'restic -r /mnt/media/restic-damage --password-file /etc/packrat/secrets/restic-damaged.password --cache-dir /var/cache/packrat/restic repair packs d942ec272d15996ee87b9b3b5779bc88efde9e8636afe3de76c103f8b762039b'
saving backup copies of pack files to current folder
salvaging intact data from specified pack files
…
Use `restic repair snapshots --forget` to remove the corrupted data blobs from all snapshots
$ sudo bash -c 'restic -r /mnt/media/restic-damage --password-file /etc/packrat/secrets/restic-damaged.password --cache-dir /var/cache/packrat/restic repair snapshots --forget'
snapshot 261b819f of [/NASPool/team] at 2026-12-17 20:22:12 +0000 UTC by root@vault-dev.local
  file "/NASPool/team/media/clip.bin": removed missing content
saved new snapshot 0da4006a
removed old snapshot 261b819f
$ sudo pkr restic check damaged --full --wait
…
  done · The repository is fine (all the data read)
```

The repaired snapshot keeps its plan's tag, so it stays under that plan's restore points. For a repository in the cloud, add the line `set -a; . /etc/packrat/secrets/restic-<repository>.env; set +a;` before `restic`, as `pkr restic repo show` prints it.

### A second copy

**Copy to another repository…** on a repository copies its snapshots to a second one with `restic copy`. The folders aren't read again: what goes to the second repository comes from the first. If the first one breaks or is lost, the second restores without it.

![Copying the repository main to usb](images/backups-second-new.png)

- **Copy it to** a repository you have set up, or **A new repository…**, set up right there. A new one is made to match the first, so what two snapshots share is stored once there too (`pkr restic repo add offsite --repo … --match main`). One that wasn't made to match works as well, but the first copy can take up to twice the space of files it has already.
- **Its own password.** The second repository doesn't share the first one's password or keys. Keep its password away from the NAS too.
- **Which snapshots:** those of every plan on the repository, also plans you add later, or only the plans you pick. Only plans' snapshots made by this NAS are copied, not another restic client's.
- **Not inside what it copies.** A second repository on this NAS can't be in a folder those plans back up, or each backup would hold the copies of the ones before. Packrat checks this when you set up the copy and when you change a plan or add one. If the settings say so anyway, the copy's run fails and copies nothing.
- **When:** after each backup to the first repository, every hour, daily, or only by hand. A copy waits for backups and checks of either repository.
- **Keep** is the copy's own rule, so it can keep more or fewer than the first. It counts for each plan on its own: two plans of the same folders both keep theirs. Snapshots the first has already removed stay until this rule removes them, and it only ever removes copies. On an append-only server nothing is removed.

A repository takes one copy, of one other repository, in the web UI and with `pkr`. The one that gets the copy says so (**second copy**), with the last copy's result and, for each restore point, whether it's **also in** the first repository. **Copy now** runs it, **Edit the copy** changes it, and **Stop copying…** ends it: what was copied stays. The second repository is checked weekly and pruned like any other, and [browsing and restoring](#restore) work the same. Neither repository can be removed while the copy exists.

![The repository offsite, a second copy of main: two restore points are no longer in main](images/backups-second.png)

If the first repository is damaged, a copy stops at the first part it can't read, removes nothing from the second, and an [alert](notifications.md) says so.

From S3 to another S3 account, and from B2 to another B2 account, restic can only hold one set of keys, so Packrat reads the first repository through rclone, which has to be installed. Nothing is saved for that: rclone gets the keys only while the copy runs.

```console
$ sudo pkr restic repo add offsite --repo rclone:cloud:/srv/cloud/restic-offsite --match main
$ sudo pkr restic copy create main-offsite --from main --to offsite --after-backups --keep daily=7,weekly=8,monthly=12,yearly=2
$ sudo pkr restic copy
COPY          FROM  TO       PLANS             WHEN                       LAST RUN
main-offsite  main  offsite  all (docs, apps)  After each backup to main  29 Dec 16:29 · done
$ sudo pkr restic copy show main-offsite
Copy      main-offsite
From      main · /mnt/media/restic-main
To        offsite · rclone remote · cloud:srv/cloud/restic-offsite
Plans     all (docs, apps)
When      After each backup to main
Keep      7 daily · 8 weekly · 12 monthly · 2 yearly
Last run  29 Dec 16:29 · done

Copied 12 snapshots to offsite; pruned offsite
$ sudo pkr restic copy run main-offsite --wait
…
  16:30:31  done · Nothing new to copy: offsite has everything it keeps
```

### Test restores

A backup that ran isn't yet a backup that restores. With **Test a restore every month**, Packrat restores a part of the plan's newest snapshot on the 1st of each month at 04:10: up to 1 GB and 250 files, picked at random, so it's a different part each time. The files go to a scratch folder only root can read, restic checks each one against the snapshot, and the folder is deleted. Nothing of yours is touched. **Test a restore now** (`pkr restic test`) does it at once, also for a plan without the monthly test.

![The plan docs with its test restores](images/backups-test.png)

New plans made on the page have it ticked; plans you had before, and plans made with `pkr`, don't, until you turn it on (**Edit plan**, or `--test monthly`). From a cloud repository, a test downloads what it restores, which may cost a little.

A test that can't restore every file fails, and sends an [alert](notifications.md). The plan then says **Test restore failed** and lists the files. The backups themselves can go through for months in that state, because restic doesn't read old data again. Then:

1. run a full check (**Check all of…**), and follow [When a check finds problems](#when-a-check-finds-problems);
2. if you need those files, try them from the [second copy](#a-second-copy), if you have one (**Restore from…**).

A test covers a sample, so one that passes makes damage less likely but doesn't rule it out. The weekly check and a full check look at the repository itself.

```console
$ sudo pkr restic set docs --test monthly
$ sudo pkr restic test docs --wait
…
  16:30:51  done · Restored 66 files, 21.1 MB, from snapshot 9ea2df7a: every one is as it was backed up
```

### Restore

A repository's details show its **restore points**: every snapshot in it, newest first, with the plan that made it, its folders and the data it added. The chips above the table show one plan's. Snapshots another restic client made in the same repository (a laptop, say) are under **Other**: Packrat can browse and restore them, and never removes them. The table shows the newest 50; `pkr restic snapshots` lists them all.

![A restic repository's details with its restore points](images/backups-repo.png)

**Browse** opens a restore point read-only. Click a folder to open it; the breadcrumbs go back up, and **Restore point** switches to another snapshot. In a cloud repository each folder is read when you open it (a few seconds) and then kept on the NAS, so going back is instant; nothing else is downloaded until you download or restore. **Now** compares each item with the same path on the NAS today: **Gone** (deleted since), **Different**, or **Same**.

![A restore point browsed into a folder, one file picked and Restore… reviewed](images/backups-restore.png)

Pick items with their boxes, then:

- **Download** one item: a file as itself, a folder as a `.zip`. Downloads work in read-only mode too. Several items are downloaded one at a time.
- **Restore…** reviews the restore first: the size, where the data comes from (and that a cloud provider may charge to download it), whether there's room, and the commands. Restore **where they were**, or into **another folder on a pool or a [single disk](single-disk.md)** (not exFAT or FAT, which can't keep the files' owners, or one mounted read-only). A name that's taken gets "(restored)", for example `IMG_0002 (restored).jpg`, so **nothing is overwritten**. **Restore** then starts a job on the [Jobs](jobs.md) page; you can leave the page.

How a restore works: restic restores into a staging folder on the same filesystem, `.packrat-restore/job-<id>` (only root can open it), keeping owners, permissions and ACLs; then each item moves into place, and the staging folder is removed. Restored files take the SELinux label of where they land. Items must all go to one filesystem (a ZFS dataset is one): restore items from two datasets in two goes. A folder that isn't there any more is refused in the review, before anything is downloaded: restore the folder itself instead, or pick another folder. Restoring needs managing mode; it waits its turn behind runs and checks of the same repository.

What a restore guarantees:

- **Room is checked where the data lands.** The review counts the free space of the filesystem the items go to: a dataset with a quota may have less room than its pool, and a restore that doesn't fit is refused before anything is downloaded.
- **Nothing is overwritten**, even a file that someone creates in the folder while the restore is moving items in: the restored item takes the next free name, `photo (restored).jpg`.
- **Canceling removes what was downloaded.** The staging folder goes when a restore is canceled, fails, or can't start. If it can't be removed, the job's result names it so you can remove it by hand.
- **It restores from the repository you reviewed.** If the repository's location is edited while the restore waits, the job fails with "the repository changed after this restore was reviewed" and downloads nothing: review it again.
- **A restore that places nothing fails.** When no item could be moved into place, the job ends failed ("Nothing was restored: …", with each item's reason), and `pkr restic restore --wait` exits 1. When some items were placed, it ends with a warning that names the rest.

#### Restore a stack's data

A restore never writes over what's there, so it puts a copy beside it and you swap the two.

- **A compose folder or another folder on a pool:** restore it where it was. It arrives as `notes (restored)`. Stop the stack, rename the folder in use, give the restored one its name, and start the stack.
- **A Docker volume on the system disk:** Packrat restores into pools and single disks only, so restore it into another folder. A volume's files are in `/var/lib/docker/volumes/<volume>/_data`, and arrive as `_data`. For the volume `tickets_pgdata` of the stack `tickets`, restored into `/NASPool/restored`:

```console
$ sudo pkr stack stop tickets
$ sudo mv /var/lib/docker/volumes/tickets_pgdata/_data /var/lib/docker/volumes/tickets_pgdata/_data.old
$ sudo cp -a /NASPool/restored/_data /var/lib/docker/volumes/tickets_pgdata/_data
$ sudo restorecon -RF /var/lib/docker/volumes/tickets_pgdata   # AlmaLinux and Fedora only
$ sudo pkr stack start tickets
```

Check the app before you delete `_data.old`. On a new installation, start the stack once first, so that Docker makes the volume.

Admins can also see a share's backups in [Files](files.md#backups-admins), next to its snapshots.

Without Packrat (with the repository's env file loaded first for S3, B2 and REST servers: `sudo bash -c 'set -a; . /etc/packrat/secrets/restic-cloud.env; restic -r … snapshots'`):

```console
$ sudo restic -r /NASPool/backups/restic --password-file /etc/packrat/secrets/restic-local.password restore latest --target /tmp/restore
```

### From the command line

```console
$ sudo pkr restic list
PLAN   SOURCES                           REPOSITORY                                        SCHEDULE     SNAPSHOTS  LAST RUN
local  /NASPool/photos                   /NASPool/backups/restic                           Manual       2          5 Dec 05:26 · done
cloud  /NASPool/photos, /NASPool/family  S3 · s3:http://127.0.0.1:3900/packrat-test/vault  Daily 04:00  1          5 Dec 05:40 · done
```

`pkr restic show <plan>` adds the newest snapshots. Browsing and restoring from a terminal:

```console
$ sudo pkr restic snapshots local --plan local
SNAPSHOT  TAKEN              PLAN   FOLDERS          ADDED
6948a7ba  17 Dec 2026 03:36  local  /NASPool/photos  -
10cea998  17 Dec 2026 03:30  local  /NASPool/photos  -
7a645955  16 Dec 2026 03:30  local  /NASPool/photos  +348 B

$ sudo pkr restic ls local 6948a7ba /NASPool/photos/2026/12
MODE        OWNER  SIZE     MODIFIED           NOW   NAME
-rw-r--r--  0:0    2.0 MiB  12 Dec 2026 23:31  same  IMG_0001.jpg
-rw-r--r--  0:0    2.0 MiB  12 Dec 2026 23:31  gone  IMG_0002.jpg
-rw-r--r--  0:0    2.0 MiB  12 Dec 2026 23:31  same  IMG_0003.jpg

$ sudo pkr restic get local 6948a7ba /NASPool/photos/2026
Saved 2026.zip (6.0 MiB)

$ sudo pkr restic restore local 6948a7ba /NASPool/photos/2026/12/IMG_0002.jpg
Restore 1 item · 2.0 MiB from local (snapshot 6948a7ba)
  /NASPool/photos/2026/12/IMG_0002.jpg → /NASPool/photos/2026/12

What Packrat will run:
  restic -r /mnt/media/restic-local restore 6948a7ba --target /NASPool/photos/.packrat-restore/job-<id> --exclude-xattr security.selinux --include /NASPool/photos/2026/12/IMG_0002.jpg
  move /NASPool/photos/.packrat-restore/job-<id>/NASPool/photos/2026/12/IMG_0002.jpg into /NASPool/photos/2026/12 (as IMG_0002.jpg, or IMG_0002 (restored).jpg if that's taken)
  remove /NASPool/photos/.packrat-restore/job-<id>

Note: Needs 2.1 MB on /NASPool/photos: 13.0 GB free.
…
Apply this plan? [y/N] y

Started job 150. Follow it with: pkr job show 150
```

All commands are in the [command line reference](cli.md#pkr-restic).

## Borg plans

A backup plan can use [Borg](https://www.borgbackup.org) in place of restic. Pick **Borg** under **Backup program**. Everything around it is the same: folders and [stacks](#back-up-stacks), schedules, what to keep, weekly checks, [test restores](#test-restores), browsing and [restoring](#restore), and [What's covered](#whats-covered).

**Which one?** If you have no backups yet, take restic: it can store in more places. Take Borg if you have Borg repositories already, or a backup host that offers Borg over SSH. The program can't be changed later, because one can't read the other's repository. A new plan can use the other one, and both can run side by side.

| | restic | Borg |
|---|---|---|
| Where to | Folder, S3, B2, rclone remote, REST server | Folder, another machine with Borg over SSH |
| [A second copy](#a-second-copy) made from the repository | Yes | No: make a second plan to another repository |
| [This NAS's settings](#this-nass-settings) | Yes | No |
| Backups are called | Snapshots | Archives |

![The plan papers, which backs up with Borg to another machine](images/backups-borg.png)

![A new backup plan with Borg picked](images/backups-borg-new.png)

Borg isn't on a NAS until you want it: setting up the first Borg repository installs it (from EPEL on AlmaLinux and Rocky, from the distribution on Debian and Fedora), and the review says so. **System › Storage tools** lists it as **Not installed**, which isn't counted as a missing tool.

### Borg repositories

**New plan** › **Borg repository** sets one up, or **Add a repository…** in a new plan's form. Say where it is:

- **Folder:** on a pool, or another disk mounted on this NAS.
- **Another machine (SSH):** `ssh://USER@HOST:PORT/PATH`. `/./nas` is the folder `nas` in the user's home there, and `/srv/borg/nas` a full path. That machine needs Borg installed.

and whether it's there already:

- **Make a new one:** in a folder that's empty or isn't there yet; one with anything else in it is refused. Packrat makes a passphrase and shows it **once**, or takes yours. Keep a copy away from the NAS: without it, nothing can be restored. It's encrypted (`repokey-blake2`).
- **It already exists:** give its passphrase. Nothing is made if the address is wrong. Archives that other Borg clients made there stay as they are: they're listed under **Other**, can be browsed and restored, and no plan ever removes them.

![Opening a Borg repository that's already there, on another machine](images/backups-borg-repo-new.png)

**SSH.** Packrat signs in with its own key, the one its [sync jobs](sync.md) use. The first time, it shows that machine's host keys: compare one with what the machine itself shows, and confirm it. Add Packrat's public key, which the form shows, to the user's `~/.ssh/authorized_keys` there. If the key isn't there yet, the change fails, says so and shows the key: add it, then press the button again.

```console
$ sudo pkr borg repo add borg-host --repo ssh://borg@vault-02.lan:22/./nas
$ sudo pkr borg repo add old-nas --repo ssh://borg@vault-02.lan:22/./old --existing --password
$ sudo pkr borg repo
REPOSITORY  WHERE                          PLANS    LAST CHECK  PRUNED
borg-attic  /mnt/media/borg-attic          letters  -           29 Dec 18:52
borg-host   SSH · borg@vault-02.lan:./nas  papers   -           29 Dec 18:53
$ sudo pkr borg create photos --sources /NASPool/photos --repository borg-host --every daily --at 05:00 --keep daily=7,weekly=4 --dry-run
Create Borg plan photos

Note: Daily 05:00: backs up /NASPool/photos to borg-host (SSH · borg@vault-02.lan:./nas), in archives called packrat-photos.<this NAS>.<date>-<time>. Keeps 7 daily · 4 weekly; borg prune removes the rest, of this plan only.

Note: The space they took is freed once a day, after the last plan that uses the repository (borg compact).

Note: The repository borg-host is shared with the plan papers: plans on the same repository run one at a time.

(dry run: nothing was changed)
```

![The repository borg-host: its restore points, one of them another computer's](images/backups-borg-repo.png)

**Not every repository can be opened:** Packrat refuses one without encryption, and one whose key is in a file on the machine that made it (`keyfile`), and says which it is.

### Append-only

On the other machine, a line like this in `authorized_keys` lets the NAS's key into one folder only, and keeps it from really deleting anything:

```
command="borg serve --append-only --restrict-to-path /home/borg/nas",restrict ssh-ed25519 AAAA… packrat-sync
```

Tick **The server is append-only** (`--append-only`) for such a repository. Packrat then keeps every archive and removes none: "…; old archives stay: the server is append-only".

This is weaker than a restic REST server's append-only mode. Borg **accepts** a delete there and only marks the archive as deleted. Someone with a stolen key could make the archives vanish from the list, and Borg says nothing. The data is still there until something writes to the repository without that limit. So if archives are missing, first stop every `borg` that uses that repository on that machine without the limit, `borg compact` above all, then follow "Append-only mode" in [Borg's manual](https://borgbackup.readthedocs.io/en/stable/usage/notes.html#append-only-mode-forbid-compaction).

### Runs, checks and locks with Borg

- **A run** is `borg create`, then `borg prune` for this plan's own archives, and once a day `borg compact`, which frees the space.
- **Files that couldn't be read, or changed while they were read,** make the run a warning. If any couldn't be read, no old archives are removed. A folder that's missing is a failure before Borg starts, as with restic.
- **What's kept:** Borg counts a bit differently from restic. An archive that one rule keeps isn't counted again by the next, so 7 daily and 4 weekly reach back 7 days and then 4 more weeks.
- **The weekly check** reads for up to an hour and goes on next week from where it stopped, so a large repository is read bit by bit. **Full** reads and decrypts everything (`borg check --verify-data`). A backup doesn't notice old damage and still says OK: only a check or a test restore finds it.
- **Locks:** a run waits up to 10 minutes for another Borg to finish, then fails with "the repository is locked by another borg". A lock that a killed run on this NAS left is removed by the next run. One that another machine left stays. There's no **Unlock** for Borg: when you're sure that no Borg uses the repository, remove it by hand with `borg break-lock` (the command line is below).

### Repair a Borg repository

When a check finds damage, Packrat says so and changes nothing. `pkr borg repo show` prints a command line with the repository's passphrase:

```console
$ sudo pkr borg repo show borg-host
Repository  borg-host
Where       SSH · borg@vault-02.lan:./nas
borg        ssh://borg@vault-02.lan:22/./nas
Used by     papers
Last check  -
Next check  Sun 3 Jan 05:00
Compacted   Tue 29 Dec 18:53

Borg by hand (repairs: see the guide, Backups › When a check finds problems):
  sudo bash -c 'set -a; . /etc/packrat/secrets/borg-borg-host.env; set +a; borg <command> ssh://borg@vault-02.lan:22/./nas'
```

1. Turn off the plans on the repository (`pkr borg set <plan> --off`), wait for running jobs, and check the disk it's on: damage often means a failing disk.
2. If you can, copy the repository's folder first. `borg check --repair` can lose data, and asks you to type `YES`.
3. Run `borg check --repair` with that command line. A file that lost a part stays in its archive, with zeros in place of that part, and Borg names it.
4. Turn the plans on again and run them. If the original file hasn't changed, the backup stores the lost part again, and a second `borg check --repair` puts it back into the older archives too.
5. Run a **Full** check.

### From the command line: Borg

`pkr borg` has the commands of `pkr restic`, for Borg's plans and repositories: `list`, `show`, `create`, `set`, `delete`, `run`, `check`, `test`, `snapshots`, `ls`, `get`, `restore` and `repo`. See the [command line reference](cli.md#pkr-borg).

```console
$ sudo pkr borg snapshots borg-host
ARCHIVE   TAKEN              PLAN                             FOLDERS
09d0a977  29 Dec 2026 18:57  papers                           /NASPool/documents/papers
e5f9f9b0  29 Dec 2026 18:51  other (robin-laptop-2026-12-28)  /NASPool/documents/letters
2a15786d  28 Dec 2026 03:30  papers                           /NASPool/documents/papers
…
$ sudo pkr borg ls borg-host 09d0a977 /NASPool/documents/papers/taxes
MODE        OWNER      SIZE     MODIFIED           NOW   NAME
-rw-r--r--  root:root  684 KiB  29 Dec 2026 18:51  same  2024.pdf
-rw-r--r--  root:root  684 KiB  29 Dec 2026 18:51  same  2025.pdf
-rw-r--r--  root:root  684 KiB  29 Dec 2026 18:51  same  2026.pdf
$ sudo pkr borg test papers --wait
…
  18:53:54  done · Restored 49 files, 21.1 MB, from archive d496d79a: every one is as it was backed up
```

## Other computers

Laptops and servers can back up **to** this NAS, with their own [restic](https://restic.net). Each gets a login and space of its own. A computer can add backups and restore them, but never delete any, so one that's broken into can't take its old backups with it. It can't see other computers' backups either.

The backups are encrypted on the computer, with a password that never comes here. This NAS can't read them, and nobody can restore them if that password is lost.

![Other computers on Backups: robin-laptop is overdue, studio-mac almost full](images/backups-computers.png)

### Turn it on for other computers

You need a ZFS pool (each computer gets a dataset with a limit) and rclone, which runs the server: install it under [Storage tools](getting-started.md) if it isn't there. Press **New plan** › **Other computers**, and pick:

- **Pool** and **Dataset**: where the backups go. The dataset is new, in no share.
- **Port**: 8210 unless something else uses it.
- **Certificate**: **This NAS's own** is one Packrat makes for this server only, and each computer needs a copy of it. **From the reverse proxy** uses the certificate of a name [proved with DNS](network.md#proving-names-with-dns), which computers trust already.
- **Name or address**: where the computers reach this NAS. The certificate is made for it.

**Review the plan** shows the commands. The server runs as a user of its own that can reach nothing but these backups. The firewall lets in this NAS's own networks and Tailscale, or the networks you picked for the file services ([Firewall](network.md#firewall)); never everyone.

![The settings of the restic server, reviewed](images/backups-computers-setup.png)

### Add a computer

Press **New plan** › **Another computer** (or **Add a computer**), and give it a name, the most **space** its backups may take (1 GiB or more), and after how many days without a backup Packrat should warn.

**The login is shown once.** Copy the commands, download the certificate, and run them on the computer:

![A new computer's address, login and commands](images/backups-computer-add.png)

`restic init` asks for a second password: that one encrypts the backups. Write it down somewhere other than that computer. Then have the computer run `restic backup` on a schedule (cron, a systemd timer, or Task Scheduler on Windows).

To restore, on that computer or on a new one with the same login and password:

```sh
restic --cacert vault-01.crt restore latest --target ~/restored
```

Lost the login? **New login…** makes another, and the old one stops working. The backups stay, and so does the time Packrat counts from while no backup has arrived.

### What Packrat watches

| State | Meaning |
|---|---|
| **No backup yet** | It was added, and nothing has arrived |
| **OK** | A backup arrived within the days you gave |
| **Overdue** | None did. This raises a [notification](notifications.md) |
| **Almost full** | Over 90% of its space is used. This raises one too |
| **Can't be read** | Its dataset isn't mounted, is gone, or has another mount point, so it can't back up. This raises one too, and a warning about its space stays |

Packrat counts restic's snapshot files and their dates: it can't look inside. **Last seen** is the day and time of its last backup or restore, without the address it came from.

**Every backup is kept.** `restic forget` and `prune` fail on the computer with "403 Forbidden", and Packrat can't choose old ones as it can't read them. When the space is full, the next backups fail and the old ones stay. Give it more space (**Edit**), or remove the computer and add it again to start empty.

**Remove…** deletes a computer's backups here for good, after you type its name. **Settings** › **Turn the server off…** closes the port and keeps the backups and logins.

Packrat changes or removes a computer only while its dataset is mounted where the server keeps its backups. If someone gave the dataset another mount point, or made datasets of their own inside it, Packrat says so and changes nothing.

A dataset or its parent can't be destroyed or renamed while it holds these backups. Destroying the whole pool lists the computers first.

After a reinstall, turn the server on again with the same pool and dataset, then add each computer under its old name: it finds its backups there, and gets a new login. Skip `restic init` then.

### From a terminal: other computers

```console
$ sudo pkr computers on --pool tank --host vault-01.lan
$ sudo pkr computers add robin-laptop --space 500G --overdue 3d
$ sudo pkr computers
Server        on, https://vault-01.lan:8210/
Dataset       tank/computers, 1.5 GiB used
Reached from  LAN only
Certificate   its own (pkr computers certificate > vault-01.crt)

COMPUTER      STATE        NEWEST BACKUP  SNAPSHOTS  USED     SPACE
robin-laptop  overdue      20 Dec 14:04   32         424 MiB  2G
studio-mac    almost full  14:04          12         944 MiB  1G
web-server    ok           06:04          20         192 MiB  1G
```

Every command is in the [CLI reference](cli.md#pkr-computers).

![Other computers on a phone](images/backups-computers-phone.png)

## This NAS's settings

If the system disk fails, your pools can be imported again, but users, shares, backup plans, notifications, keys and passwords can't: they are only on that disk. Packrat can keep a copy of them every day, in a restic repository, on a [linked system](systems.md), or both. It's off until you pick a place: click **Settings** under **This NAS** at the top of the list, or follow the link at the end of [first-run setup](setup.md).

**In it:**

- `/etc/packrat`: Packrat's settings with their secrets (repository passwords, tokens), dataset keys and the certificate, without its `backup` and `staging` folders.
- Samba's users and their passwords.
- WireGuard's keys (`/etc/wireguard`), and the reverse proxy's Caddyfile and certificates (`/etc/caddy`) and its own authority for home-only names, so your devices keep trusting them.
- Your own wallpapers and app icons.
- The compose files of [stacks](docker.md) Packrat manages whose folder is on the system disk: the files in the folder itself, up to 1 MiB each, `.env` included. Not the apps' data, and not subfolders.
- A description of the machine (`machine.json`): its name, distribution, Packrat version, pools with their disks and IDs, SnapRAID's configuration, and network settings.

**Not in it:** the operating system, home folders, job history and graphs, Docker volumes, the certificates Caddy gets again by itself, and the sign-ins of Tailscale, ZeroTier and NetBird.

### Turn it on

**Set up…** shows your [linked systems](#on-a-linked-system) and the restic repositories Packrat knows, and what a copy in each one helps against:

- **On a pool here: helps if the system disk fails.**
- **Away from this NAS: helps if the whole machine is lost.**
- **On this NAS, or Packrat can't tell: helps only if the disk that keeps the copy survives.** A server with this NAS's own address, or an rclone remote whose storage can't be found.
- **On the system disk:** lost together with the settings, so it can't be the only one.

An rclone remote built on another one (alias, crypt, union…) is followed to where it really keeps its files. An alias of a folder on one of your pools counts as on a pool here.

Pick one or more. **Add a repository…** makes one without leaving the form; if there's none on a pool yet, it's filled in with a folder on one of yours. Then the time (03:10 unless you change it) and how many copies to keep (14 daily and 12 monthly). **Turn on and back up now** saves it and starts the first run.

![Setting up the settings backup, to a linked system and a repository on a pool](images/backups-settings-setup.png)

**The copy holds every secret of this NAS.** Whoever can open the repository can read them. The review says so, and names the plans and the other computers known to use the same repository. A repository only this NAS uses is the safest.

Each place gets its own job, one after the other, and a place that can't be reached doesn't stop the others. When nothing changed, the job says so and almost nothing is stored. **Settings** shows where they go, the last run to each, what's in it and the copies. A failed run sends the notification other backups do, and so does [no good copy for 48 hours](notifications.md).

![The settings backup: where it goes, its last runs and its copies](images/backups-settings.png)

**Turn off…** stops it; the copies stay where they are. While it's on, a repository it uses can't be removed. The copies are listed with the repository's snapshots as **Settings**: their files can't be downloaded or restored one by one there, because they hold the secrets. Copies are kept per host name: after renaming the NAS, the older ones count as another computer's, and are no longer thinned out.

### On a linked system

A NAS that already sends its copies to a [linked system](#send-copies-to-a-linked-system) can keep its settings there too, so nothing else is needed to get it back.

1. **On the other system,** its admin allows it: [May store backup copies here](systems.md#let-a-linked-system-store-its-copies-here), saved with version 1.12.2 or newer. It needs a ZFS pool there. A watch-only link is enough.
2. **Here,** pick it under **Linked systems**, alone or beside repositories. A system that can't be picked says why.

- **The other system can't read them.** They're encrypted here first, with a password that stays here and on the [recovery sheet](#the-recovery-sheet). Without the sheet, nobody can open them.
- **Every copy is kept** until the other system's admin removes them, so nobody on this NAS can delete them there. **Keep daily** and **Keep monthly** are for the repositories only. A day without changes adds almost nothing.
- **They count toward the space** the other system allows this NAS. With less than 64 MiB left, the run stops before it sends anything: "vault-deb has no room for this NAS: its copies there have reached their limit (8G), or the pool is full." The copies already there stay.
- If the other admin removes the copies, the next run starts a new set by itself, with the same password.

What the other system shows is under [Copies from other systems](#copies-from-other-systems).

### The recovery sheet

The password of each place is itself in the settings, so you need it from somewhere else when the system disk is gone. The **recovery sheet** has what opens each repository (its address, login or keys, and password) or linked system (its address and certificate, this NAS's name there, and the password), and the steps to bring the NAS back. Until you've saved one, the page asks you to.

**Recovery sheet…** asks for your admin password, and the two-factor code if it's on; the log notes that it was shown. **Print** it or **Save as a file**, and keep it away from this NAS: whoever has it can read every secret in the backup. Keep it off the linked system that has the copies, too. If a place, its login or its password changes later, the page says that the sheet no longer matches and asks you to save a new one.

![The recovery sheet, with example passwords](images/backups-settings-sheet.png)

A [linked system](systems.md) can't show it: open that NAS's own page.

### Bring it back

On a fresh install, first-run setup offers **Restore from a backup**: see [Restore a NAS's settings](restore-settings.md).

### From the command line

```console
$ sudo pkr settings backup --repository local,cloud --dry-run
Back up this NAS's settings
…
Note: In it: Packrat's settings, secrets and dataset keys, SMB passwords, WireGuard's and the reverse proxy's files, and the compose files kept on the system disk. Not in it: the operating system, home folders, job history, and apps' data.

(dry run: nothing was changed)

Warning: This copy holds every secret of this NAS: whoever can open the repository can read them. local is also used by the plans local, drive. cloud is also used by the plans cloud, dwc.
$ sudo pkr settings list
PLACE      WHERE                                       USED  HELPS IF                LAST RUN
vault-deb  Linked system                               no    the whole NAS is lost   -
local      /mnt/media/restic-local                     yes   the system disk fails   26 Dec 05:49 · done
cloud      rclone remote · cloud:srv/cloud/restic-nas  yes   the whole NAS is lost   26 Dec 05:50 · done

Schedule        Daily 03:10
Keep            14 daily · 12 monthly
Next run        Sun 27 Dec 03:10
In it           Packrat's settings, secrets and dataset keys (2); SMB passwords (1); compose files of whoami
Recovery sheet  not saved yet: pkr settings sheet FILE

COPY      TAKEN              PLACE  SIZE
3a79b662  26 Dec 2026 05:49  cloud  494 KiB
9eeae43e  26 Dec 2026 05:49  local  494 KiB
$ sudo pkr settings backup --to-system vault-deb --yes
```

`--to-system none` or `--repository none` stops sending them to linked systems, or to repositories; the copies there stay.

Without `--repository`, `--to-system`, `--at` or `--keep`, `pkr settings backup` backs up now. `pkr settings sheet` prints the sheet, and `pkr settings sheet FILE` saves it in a new file only its owner can read. `pkr` on the NAS doesn't ask for a password: whoever may use it is trusted already. All of it is in the [command line reference](cli.md#pkr-settings).

## What's covered

The card at the top of **Backups** says how many of your shares, stacks and datasets need a look. **See what's covered** opens the whole list: what has a copy somewhere else, how old it is, and what is only on its own pool. It answers the 3-2-1 rule: three copies, on two devices, one of them away from home.

![Backups: what's covered, with an overdue copy opened](images/backups-coverage.png)

It lists each [share](shares.md) and each [stack](docker.md) Packrat manages, and each ZFS dataset and volume in neither of them. Click one to see its copies, the plan or job that makes each, and when it last did. Packrat works this out from its own plans and jobs and their last good runs; nothing is read from the repositories. The filters show **Need a look**, **No offsite copy** and **Not needed**.

| It says | Meaning |
|---|---|
| **3 copies, 1 offsite** | The original counts as one |
| **2 copies, none offsite** | Safe from a dead pool, not from a fire or a thief. Shown, but never a warning |
| **Only on NASPool** | Nothing off its pool has it |
| **Only a part has a copy** | A plan has some of its folders, or its dataset without the ones inside |
| **Offsite copy is 12 days old** | A plan or job with a schedule hasn't made its copy for over 48 hours, failed or turned off. Those you run by hand are never overdue |
| **Can't tell** | Its pool isn't there now, or a stack's compose file can't be read |

**What counts as a copy:** replication, a restic plan, and an rsync or rclone job that sends it somewhere else.

- Snapshots and a pool's redundancy don't count: they are on the same disks. Neither does a copy on the same pool, or one through a server on this NAS (`localhost`), because Packrat can't tell which disk it's on. These are shown as **Not counted**.
- A copy on another pool of this NAS counts as another device, never as offsite.
- A copy counts only if the plan's last good run had that folder, and went where the plan goes now. The same server at another port counts as another place. A folder you added to a plan this morning has no copy until it runs.
- A job that brings files here from another place (a pull, or rclone from a remote) shows as **Comes from**: the other place has them too.
- A [second copy](#a-second-copy) of a restic repository counts as a copy of its own, as old as the newest backup in it: a new backup here doesn't count until it's copied. It's overdue when the copying stops, and also when the backups it copies stop. A daily copy gets a day more for that, as the backup it takes can be a day old already.
- Two copies in one place count once. So do two on one cloud account, also when one goes there through an encrypted (crypt) or alias remote.
- A job that mirrors without keeping versions counts, with a note: a file deleted here is deleted there too.
- A stack needs all its parts copied: its compose folder, its folders and its volumes. Folders several stacks share, or that it only reads, aren't asked for. What you left out of the plan that backs it up is noted.

**Back it up…** opens a new restic plan with the share or the stack filled in (for a ZFS volume, a replication plan). **Not needed** marks something you can lose, such as downloads; **Count it again** takes the mark away.

### Offsite

Packrat can't know where a server or a disk stands. Under **Where the copies are**, turn on **Offsite** for the ones away from this NAS's building. Cloud storage starts as offsite; everything else doesn't, including an S3 server at a private address. A USB disk you take elsewhere can be offsite too; a pool of this NAS can't. Each repository also shows its last [check](#restic-plans).

### The warning

When something that had a copy no longer has one, or a copy is overdue, Packrat sends one [notification](notifications.md), **A backup copy overdue, or gone**, and says when it's resolved. Something that never had a copy, or has none offsite, is only shown in the list. After a start Packrat waits an hour first, so that missed runs can catch up.

### From the command line

```console
$ sudo pkr backup coverage
3 of 15 need a look
tickets: only on NASPool and the disk docker · timemachine: only on NASPool · team: offsite copy is 12 days old

NAME               KIND     SIZE      COPIES                               HOW
tickets            stack    38.8 MiB  Only on NASPool and the disk docker  Nothing else has it
timemachine        share    5.4 MiB   Only on NASPool                      Nothing else has it
team               share    3.0 MiB   Offsite copy is 12 days old          rsync → nas-parents.example.net
photos             share    2.0 GiB   3 copies, none offsite               restic → local, restic → cloud
NASPool/documents  dataset  512 MiB   2 copies, 1 offsite                  rsync → nas-parents.example.net
…
$ sudo pkr backup coverage show team
team  (share)
Offsite copy is 12 days old

Original     NASPool
Not counted  restic plan team → rest  (on this NAS, and Packrat can’t tell on which disk)
Offsite      Sync job team-out → nas-parents.example.net  (14 Dec 2026 07:53; due daily)
$ sudo pkr backup coverage needed tagger no
$ sudo pkr backup coverage offsite nas-parents.example.net yes
```

### What it doesn't know

- **Whether a copy can be restored,** except a restic plan's with [test restores](#test-restores): it says when one last went well ("restores tested"), or that the last one failed. For the other copies it only sees that they were made: open a file from them now and then.
- **Backups made by other programs,** and what a computer on your network copies from a share.
- **Patterns a plan leaves out** (`*.tmp`): the copy counts as whole, with a note.
- **Btrfs subvolumes, and folders on pools without ZFS,** that are in no share and no stack aren't listed.
- A renamed share or dataset counts again: mark it once more if it isn't needed.

## Not yet supported

- Making a dataset that was brought back writable, or swapping it with the old one, from the web UI: use `zfs set readonly=off`, and rename the two under Storage.
- Handing copies to a system linked under another name than the one that sent them.
- Btrfs subvolumes to a linked system, and bringing a Btrfs copy back from the web UI: [use the commands](#replicate-btrfs-subvolumes).
- Not yet: replicating to a host that only takes `sudo zfs`, pulling a replica from another host, and Time Machine status.
- Borg: a second copy made from the repository, the backup of this NAS's settings, repositories without encryption or with a key file, and removing a lock from Packrat.
- Restoring a restic or Borg backup over what's there now (a restore never overwrites: compare and replace by hand), restoring to another computer, and downloading several items from a backup as one `.zip`.
- Deleting a plan's snapshots together with the plan (remove them afterward: [Remove snapshots](#remove-snapshots)), and removing a group of snapshots as a background job: a removal runs while the page waits, so keep it open until it answers.

## Screenshots

The screenshots come from the dev VM after `dev/vm/scenarios/docs-sync.sh`, `dev/vm/scenarios/rest-server.sh` and `dev/vm/scenarios/docs-backups.sh` (see `dev/vm/README.md`), in managing mode: the `offsite-rest` restic plan on the append-only REST server, run once; the `hourly` snapshot plan on `NASPool/photos` and `NASPool/family` run once, with a zfs-auto-snapshot cron line it turned off and one hand-made snapshot (`before-upgrade`); the restic repositories `local` (a folder) and `cloud` (on a `local`-type rclone remote called `cloud`), with the `local` and `cloud` restic plans on them, each run once; the `vault` replication plan (`NASPool/photos` and `NASPool/documents` to `NASPool/backups`, run twice); the `photos-offsite` rsync job (not run) beside the sync jobs from `docs-sync.sh`; the `drive-copy` rclone job (`cloud:/srv/cloud/drive` to `NASPool/drive-copy`) and the `drive` restic plan that runs after it, sharing the repository `local`, run once after it and then skipped after a run that failed; the `photos` share of `/NASPool/photos` (everyone may read), for Files' backups; the stacks of `dev/vm/scenarios/docs-apps.sh`; an empty `NASPool/sshcopies` dataset and the folders `/srv/cloud/restic-nas` and `/srv/cloud/archive`:

```sh
make docs-screenshots SHOTS="backups-remove-snapshots datasets-remove-snapshots backups backups-summary backups-choose backups-new backups-restic backups-restic-new backups-repo backups-repo-new backups-restic-picker backups-restic-remote backups-restic-after-new backups-restic-after backups-replication backups-replication-new backups-phone"
```

`backups-borg*` need Borg installed (`pkr system tools install borg`) and `dev/vm/scenarios/docs-borg.sh`:

```sh
make docs-screenshots SHOTS="backups-borg backups-borg-new backups-borg-repo backups-borg-repo-new"
```

`backups-btrfs` and `backups-btrfs-new` need a second dev VM, and `DISTRO=el10 BACKUP=debian dev/vm/scenarios/docs-btrfs-replication.sh` run first (its first lines say what both VMs need).

`backups-linked` and `backups-linked-new` also need the Debian dev VM linked as `vault-deb` and allowing copies, and the `photos-backup` plan to it, run once. `backups-copies` and `systems-copies` are taken there: set `PACKRAT_URL` to that VM.

`backups-settings*` are taken after `pkr settings backup --repository local --to-system vault-deb --yes`, a run to both, and `pkr settings sheet FILE`:

```sh
make docs-screenshots SHOTS="backups-settings-setup backups-settings backups-settings-sheet"
```

`backups-coverage` and `backups-coverage-phone` need `dev/vm/scenarios/docs-apps.sh`, then `dev/vm/scenarios/docs-coverage.sh` with `REMOTE` set to another machine that takes the dev VM's SSH key (the Debian dev VM):

```sh
make docs-screenshots SHOTS="backups-coverage backups-coverage-phone"
```

`backups-second-new`, `backups-second` and `backups-test` are taken on a VM without the plans above, after `dev/vm/scenarios/docs-second-copy.sh`:

```sh
make docs-screenshots SHOTS="backups-second-new backups-second backups-test"
```

`backups-computers*` and `backups-computer-add` are taken after `dev/vm/scenarios/docs-computers.sh`. The last one adds `alex-laptop` and shows a made-up password; take it last, and remove the computer afterward:

```sh
make docs-screenshots SHOTS="backups-computers backups-computers-setup backups-computers-phone backups-computer-add"
```

`backups-locks` needs the locks from `dev/vm/scenarios/restic-locks.sh` (run `restic-locks.sh clear` before the others, so `backups-repo` shows none):

```sh
make docs-screenshots SHOTS="backups-locks"
```

The REST server form needs a copy of the server's certificate:

```sh
dev/vm/ssh.sh 'sudo cat /srv/rest-tls/public_key' > /tmp/rest-cert.pem
PACKRAT_REST_CERT=/tmp/rest-cert.pem make docs-screenshots SHOTS="backups-restic-rest-new backups-restic-rest"
```
