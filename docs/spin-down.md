# Spin down idle disks

Packrat can let a pool's spinning disks sleep when nothing has used them for a while. It saves power, heat and noise. It's **off unless you turn it on**, for each pool or single disk. A sleeping disk wakes by itself at the next read or write, and nothing on it changes.

It suits a SnapRAID pool best: most of its data disks sit idle most of the day, and parity is only needed for a sync or a scrub.

## Turn it on for a pool

On **Storage › Pools**, each running pool has a **Spin-down** row. **Change…** opens the choices: **Never**, or after 10, 20 or 30 minutes, 1 hour or 2 hours without a read or write. **Save** starts it. The pool must be one Packrat manages (see [Import and adopt](import-and-adopt.md)).

![A pool's spin-down choices](images/spin-down-pool.png)

The row then says how many disks are asleep now, and a sleeping disk is drawn as an outline.

![A pool with sleeping disks](images/spin-down-asleep.png)

| Pool | How its disks sleep |
|---|---|
| SnapRAID | Each disk on its own, parity too |
| ZFS, mdadm, Btrfs | All of them, or none: almost any access needs every disk |

From the command line:

```
$ pkr pool spindown mediaPool --after 20m
mediaPool's disks are spun down after 20 minutes without a read or write
$ pkr pool spindown mediaPool
mediaPool: after 20 min idle · 5 of 8 asleep · woken 11 times in the last 24 hours
```

### On a new or imported SnapRAID pool

When you [create a SnapRAID pool](create-pool.md) or [import one from its disks](import-and-adopt.md), the options have a **Spin down idle disks** box. It isn't ticked. Tick it and choose a time (20 minutes to start with), and the plan shows it like every other change. From the command line, add `--spindown 20m` to `pkr pool create` or `pkr pool import`.

![The spin-down box for a new SnapRAID pool](images/spin-down-new-pool.png)

For the other pool types, and for a pool that is already running, set it on the pool's card.

## One disk

A disk's page has a **Spin-down** card: its pool's setting, and since when it's awake or asleep. A disk in no pool has its own time to choose there.

**Spin down now** at the top puts the disk to sleep at once. In a ZFS, mdadm or Btrfs pool the button says so and puts all of the pool's disks to sleep. It works whether or not a time is set.

![A sleeping disk's page](images/spin-down-disk.png)

```
$ pkr disk spindown sdk
sdk: spun down
$ pkr disk spindown sdt --after 30m
sdt is spun down after 30 minutes without a read or write
```

## What to expect

- **The first access waits** while the disk starts, often 10 seconds or more.
- **Opening a folder can wake every data disk** of a SnapRAID + mergerfs pool, because each may hold part of it.
- **The nightly sync wakes them all.** They go back to sleep after it.
- **A pool with containers, databases or logs on it rarely sleeps**, because it's written all day. The setting is there for a pool that's used now and then, such as a backup pool.
- **Starting and stopping wears a disk too.** That's why the shortest time is 10 minutes. The disk's page shows how often it has started and stopped, and how often its heads were parked, from its SMART data.

## Disks that wake often

Packrat counts how often each disk woke in the last 24 hours, by any program or by itself. The pool's row and the disk's page show it. For a SnapRAID pool the row adds up its disks; for a ZFS, mdadm or Btrfs pool one use wakes them all, which counts once.

When a disk with a time set woke more than 12 times, a note says so: something keeps using it, and a longer time, or **Never**, is kinder to it.

![A pool with a disk that keeps waking](images/spin-down-waking.png)

The count starts when Packrat first sees the disk asleep, and is kept when Packrat restarts. Packrat doesn't know which program woke a disk.

## When Packrat leaves a disk awake

- While a job uses it or its pool: a sync, scrub, check, resilver, rebalance, a disk being replaced.
- While a SMART self-test runs in it.
- While its SMART data can't be read.
- While its pool isn't healthy.
- In [read-only mode](read-only-mode.md): nothing is spun down, and no time can be changed.

**Spin down now** is refused then, and also when something read or wrote the disk in the last few seconds. The page says why.

## Disks that can't be spun down

- the disk the system runs from
- SSDs and NVMe disks: there's nothing to spin down
- USB disks: Packrat can't rely on the adapter to say whether the disk is asleep. Many of them sleep by themselves
- SAS and SCSI disks, for now (SATA disks connected to a SAS controller work)
- a disk whose SMART can't be read

A SnapRAID pool with such a disk can still be set: the others sleep. A ZFS, mdadm or Btrfs pool with a spinning disk that can't be spun down can't be set, since its disks sleep together. SSDs in the pool (a cache, a log) don't matter.

## SMART readings of a sleeping disk

Packrat never wakes a disk just to look at it. While it sleeps, its page shows what its SMART data said when it was last awake, and when that was. A disk that needs watching still shows that while it sleeps.

So that the readings don't get old, a disk Packrat lets sleep is woken **once** to read them if they would otherwise be more than 7 days old. That happens in the [maintenance window](updates.md). The disk goes back to sleep once it has been idle for its time; one with no time set stays awake.

The weekly short self-test skips a sleeping disk; the monthly long test wakes it (see [Maintenance](maintenance.md)).

## If something else already does it

If `hd-idle` runs, or `/etc/hdparm.conf` or a udev rule sets a timer in the drives, Packrat says so, with how to turn it off. Until then no time can be chosen, and Packrat doesn't spin idle disks down: two timers would get in each other's way.

**Some drives sleep by a timer of their own**, built in or set in the drive earlier. Packrat can't read or change it: such a disk shows as asleep even with **Never** chosen, and may sleep sooner than the time you choose. Its wakes are counted all the same.

Other programs can wake disks too. The `smartd` service checks disks every 30 minutes. AlmaLinux's and Debian's own settings skip a sleeping disk, but AlmaLinux's wakes it after 10 skipped checks, about every 5 hours. Packrat reads SMART itself, so it doesn't need `smartd`.

## How it works

Packrat counts the idle time itself, from the kernel's counts of each disk's reads and writes, and puts the disk to sleep with `smartctl -s standby,now`. Nothing is set in the drive, so after turning it off nothing is left behind. After Packrat restarts, the idle time starts at zero.

The times are in `/etc/packrat/spindown.toml`:

```toml
[[pool]]
  id = "snapraid-mediaPool"
  after_minutes = 20

[[disk]]
  disk = "/dev/disk/by-id/ata-EXAMPLE_EX080_EX08B0033"
  after_minutes = 30
```

## Not yet supported

- Finding which program woke a disk.
- USB, SAS and SCSI disks.
- The drives' own power and noise levels (APM, AAM), and spin-down by time of day.
