# Read-only mode

Read-only mode lets Packrat run on a live NAS and show everything it sees, before you trust it to change anything. **A fresh install starts in read-only mode** and stays there until you switch.

In read-only mode:

- Every change is refused twice: by the API, and again by the command runner, which runs a command that changes the system only in managing mode, and only in one of the exact shapes Packrat knows. Even a bug in Packrat can't change a disk in read-only mode.
- Packrat starts no new jobs (nothing scheduled runs, and the **… now** buttons are refused) and leaves existing cron jobs and timers alone. It continues following jobs that were already running. Files' recycle bins aren't emptied either: deleted files stay there until Packrat manages the NAS again.
- **Alerts still work.** Packrat watches for failing disks, degraded pools and the rest, and its [notification settings](notifications.md) can be changed in read-only mode: they are Packrat's own and change nothing on the system.
- **Plans still work.** You can open any import or adopt and see exactly what Packrat *would* run, and `pkr … --dry-run` prints the same plan.
- **Logs still work** ([System logs](logs.md)): reading, following and downloading them changes nothing. Keeping them across restarts is a change, so it's refused.
- **Checking for updates still works** ([Updates](updates.md)), and so it refreshes the system's package lists: `dnf check-update --refresh` updates dnf's metadata cache, and `apt-get update` rewrites `/var/lib/apt/lists` (holding apt's lock while it runs). Checking refreshes package metadata without installing packages.
- A banner across the top of every page says so.

## Switching to managing

[First-run setup](setup.md) offers it at the end (**Finish and start managing**). Later, from the web UI, press **Switch to managing…** in the banner and type `MANAGE` to confirm:

![The Switch to managing dialog](images/read-only-dialog.png)

Or on the NAS:

```sh
sudo pkr mode manage      # asks you to type MANAGE
sudo pkr mode read-only   # back to read-only, no questions asked
pkr mode                  # shows the current mode
```

Switching to managing mode enables host changes and lets the scheduler start work that is due. This includes [pool maintenance](maintenance.md) for pools already configured for it, [backups](backups.md), [sync jobs](sync.md), and [automatic updates](updates.md#automatic-updates) if enabled.

## Forcing read-only

Start `packratd` with `--read-only` to make read-only mode permanent, whatever the config file says (for example while testing a new version):

```sh
packratd --read-only
```

In that case `pkr mode manage` and the banner button are refused.
