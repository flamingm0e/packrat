# System updates

> Installing the storage tools a fresh system lacks (OpenZFS, mdadm, mergerfs, smartmontools, Docker) is on the same page: see [Fresh install](getting-started.md#fresh-install).


Packrat installs system updates (with dnf on AlmaLinux, Rocky Linux and [Fedora](#fedora), and apt on [Debian](#debian)), installs its own releases, and restarts the NAS when an update needs it. It's all on the **System** page and under `pkr update`.

![The System page: updates waiting (with security fixes), the restart notice across the top, and the list beside the summary](images/system-updates.png)

System updates are done carefully:

- **It shows you first.** You see every package, the security advisories and what else happens (a service restarting, a new kernel) before anything is installed.
- **It keeps a way back.** Before every install, Packrat copies `/etc` to `/etc/packrat/backup/update-<date>-<time>.tar.gz` (readable by root only), and dnf keeps a history entry, so `dnf history undo <id>` puts the packages back. A minimal install that has no `tar` gets it first (`dnf install -y tar`, the job's first step), because the copy needs it.
- **It guards the boot.** A new kernel becomes the boot default only once its ZFS module works (see [Kernel and ZFS guard](kernel-guard.md)), so the pools always import after a restart.
- **It runs as a job.** An install keeps going if you close the page or packratd restarts, and it can't be canceled halfway: stopping dnf in the middle could leave the system half updated.
- **It sends an alert when it ends** (see [Notifications](notifications.md)).

Installing, restarting and shutting down need managing mode. Checking for updates and reviewing them work in read-only mode too.

## The System page

The page is laid out like Backups, Jobs and Network: a list on the left in four groups, and what you pick on the right.

- **Updates:** System packages, Packrat (its releases), Automatic updates, History.
- **Platform:** Kernel and ZFS (the guard), Storage tools.
- **Linked:** Systems, the other Packrat systems this one opens and that may open it (see [Linked systems](systems.md)).
- **Look:** Appearance (the default theme and the fonts; see [Themes](web-ui.md#system--appearance)).

A dot shows each row's state (amber: updates waiting, tools missing, a release available, the guard keeping an old kernel). Pick a row to see it on the right; pick it again for the summary: updates waiting, Packrat's version and channel, the guard, tools missing, what needs attention, the OS, kernel, OpenZFS and system disk, what's coming in the next maintenance window, and the latest history. The address follows what you picked (`/system?show=packages`, `?show=tools`).

- **System packages** shows what dnf offers, grouped as Kernel, Security and Bug fixes and others; open a group to see each package, its old and new version, its advisories and what else happens. **Review and install** shows the review; **Only the security updates** installs just those.
- While an update runs, System packages shows its progress and steps: back up `/etc`, install the packages, check the new kernel's ZFS module, restart if needed. **Job log** shows dnf's output.
- **Packrat** shows the release channel (Stable or Beta), a newer release with its notes (their bold, links and code shown as such; in `pkr update` a link reads "text (url)"), **Check for releases**, and the **Release feed** field (see [Packrat releases](#packrat-releases)).
- **Kernel and ZFS** shows the guard: every kernel, which one runs and boots, and whether its ZFS module works.
- **Automatic updates** holds the settings (see below). **History** lists past updates and restarts.
- **Restart…** at the top restarts the NAS now or in the maintenance window, and **Shut down…** turns it off (see [Shut down](#shut-down)). A notice across the top, above the list, says when a restart is needed to finish an update.

![The review: what gets installed and what Packrat runs](images/system-updates-review.png)

On a phone, the list comes first and what you pick opens below it:

![System › Updates on a phone](images/phone-system-updates.png)

## Check for updates

Packrat asks dnf for updates a few minutes after it starts and then every 6 hours. Checking downloads the repositories' metadata only. To check now:

```console
$ pkr update check
Packrat a9ffe61 · AlmaLinux 10.3 (Mauve Lion) · kernel 6.12.0-264.22.1.el10_3.x86_64 · OpenZFS 2.2.12-1 (DKMS) · root on XFS

System packages
  1 update, 1 with security fixes (1 advisory) · checked just now

GROUP     PACKAGE  FROM   TO     WHY
security  pkrtest  1.0-1  1.1-1  PKRTEST-2026:0001 (important)

Install with: pkr update install system   (or only the security fixes: pkr update install security)

Kernel and ZFS: The boot default 6.12.0-264.22.1.el10_3.x86_64 has a working ZFS module.

Settings (change with pkr update set)
Security updates automatically  on
Packrat releases automatically  off (Stable only)
Look for Packrat releases       only when asked (pkr update check)
Restart after an update         ask me (never automatically)
Maintenance window              Sundays 04:00–06:00 (next: Sun 6 Dec 04:00)
Packrat channel                 stable
Release feed                    https://packrat.jmf.tech/releases/feed.json (official)

History
WHEN         JOB  WHAT                          RESULT
6 Dec 01:02  18   Restart                       done: restarted
6 Dec 01:01  17   Security updates (automatic)  done: Installed 1 package (put back with dnf history undo 18)

The last update's packages can be put back with: dnf history undo 18 (copy of /etc: /etc/packrat/backup/update-20261206-010104.tar.gz)
```

`pkr update` shows the same without checking first.

Updates are grouped:

| Group | What's in it |
|---|---|
| kernel | `kernel` and `kernel-*` packages. A new kernel goes beside the old one and needs a restart. |
| security | Packages with a security advisory (dnf's updateinfo), with its ID and severity |
| other | Bug fixes, enhancements and everything else, EPEL included |

## Install updates

Install every update, or only the security fixes (`dnf upgrade --security`: the packages with a security advisory, and anything they need). Packrat shows the review first:

```console
$ pkr update install system
Install 1 update

PACKAGE  FROM   TO
pkrtest  1.0-1  1.1-1

What Packrat will run:
  tar -czf /etc/packrat/backup/update-20261206-010558.tar.gz --exclude=etc/packrat/backup -C / etc
  dnf makecache --refresh
  dnf upgrade -y
  # then the kernel and ZFS guard: a new kernel becomes the boot default only once its ZFS module works

Note: Check the listed replacements and removals. Packrat copies /etc first (root only), and dnf keeps a history entry, so the packages can be put back with dnf history undo.

Note: It runs as a job: you can close the page, and it keeps going if packratd restarts. Packrat sends an alert when it ends.

Install? [y/N] y

Started job 19. It keeps going if you close this. Follow it with: pkr job show 19
```

`--dry-run` only shows the review, `--yes` skips the question and `--wait` follows the job until it ends. The review is tied to what you reviewed: whether it's every update or only the security fixes, and the exact packages and versions. If that changed between the review and the install (another check ran, or you picked the other scope), Packrat refuses and asks you to review again. dnf still installs whatever the reviewed packages need (dependencies), as the transaction in the job log shows.

The job downloads the repository metadata itself (`dnf makecache --refresh`), then asks dnf again what the update would install before it installs anything. If that isn't what you reviewed (a newer version was published after the review, or a package is now excluded), the job stops with nothing installed, names what changed, and the next review shows the new list:

```text
Failed: the package lists changed since the review: cups-filesystem is no longer offered, cups-libs is no longer offered. Review the update again. Nothing was installed; the copy of /etc is /etc/packrat/backup/update-20261211-163755.tar.gz
```

Automatic security updates have no review to compare, so they install what dnf offers then.

The job copies `/etc`, runs dnf in its own systemd unit (`packrat-job-<id>-upgrade.service`), then lets the kernel and ZFS guard look at the kernels. Its result says how many packages were installed and the `dnf history undo` command for them, and whether a restart is needed:

```
Installed 23 packages (put back with dnf history undo 42) · restart needed: kernel 6.12.0-264.30.1 is the new boot default
```

The job also shows on the [Jobs](jobs.md) page with its log.

### When a restart is needed

A restart is needed when the guard made a new kernel the boot default (its ZFS module works), or when `dnf needs-restarting -r` says core libraries or services such as glibc or systemd were updated. A new kernel that is still waiting for its ZFS module needs no restart: the working kernel stays the default, and Packrat switches over automatically once a ZFS update builds a module for the new one.

## Restart

```console
$ pkr update restart now
Restart the NAS now? Shares disconnect and containers stop until it is back. [y/N] y
The NAS restarts now. It is back in a few minutes.
(job 18)
```

**Restart now** is refused while a scrub, TRIM, check, sync, rebuild, backup, replication, rsync job, file copy or SMART test runs, because the restart would stop it. Wait for it, cancel it, or restart in the maintenance window instead:

```console
$ pkr update restart window
The NAS restarts in the next maintenance window (Sun 6 Dec 04:00), once no scrub, sync, rebuild or backup runs.
```

In the window, the restart waits for long jobs to end. If one runs until the window closes, the restart moves to the next window. **Cancel the planned restart** in the **Restart…** dialog (shown while there's one to cancel), or `pkr update restart cancel`, cancels every planned restart: a restart waiting for the window, one waiting for a long job to end, and the restart an update would do after it installs (its packages still install). Once the NAS is actually restarting, cancel says so instead. The restart job ends as **restarted** once the NAS is back.

## Shut down

**Shut down…** at the top of the System page, or in the desktop's account menu, turns the NAS off after you confirm it:

![Shut down: the dialog names the NAS and says how to turn it on again](images/system-shutdown.png)

```console
$ pkr system shutdown
Shut the NAS down now? Shares disconnect, containers stop, and it stays off until you turn it on again. [y/N] y
The NAS shuts down now. It stays off until you turn it on again.
(job 19)
```

- **It stays off** until you turn it on: with its power button, a remote console, or Wake-on-LAN if you set that up in the firmware. Packrat can't turn it on. Scheduled backups, syncs and scrubs don't run while it's off.
- **Refused while a long job runs:** a scrub, TRIM, check, sync, rebuild, backup, replication, rsync job, file copy or SMART test, as for **Restart now**. Wait for it, or cancel it. A shutdown can't be planned for the maintenance window.
- **Once it's under way** it can't be canceled, and no other job starts. The dialog says when the NAS has stopped answering; wait for its power light to go out before you unplug it.
- The shutdown is a job. It ends as **shut down; the NAS is on again** at the next start. A restart that was waiting for the maintenance window is dropped, because turning the NAS on again does the same.
- **A linked system** is shut down from System in its own window, or with `pkr --system NAME system shutdown`; a watch-only link can't. The dialog names the system it shuts down.

## Automatic updates

If the spring clock change moves the start of a maintenance window past its end, Packrat skips that occurrence. For example, a Sunday window from 02:30 to 03:00 stays closed that night. Windows configured to cross midnight still end the next day.

By default Packrat installs **security updates** automatically in the **maintenance window** (Sundays 04:00–06:00), as a job like any other:

- Only packages with a security advisory are installed. Other updates wait for you.
- If a scrub, TRIM, check, sync, rebuild, backup, replication, rsync job, file copy or SMART test is running when the window opens, the run is skipped and the next window tries again. Nothing to install: nothing runs.
- Automatic work starts only inside the window. A window that passed while packratd was down isn't caught up, and a run that couldn't start before the window closed (another update ran long) waits for the next one.
- The kernel and ZFS guard runs after it, as for any install.
- A needed restart follows your restart setting.

Automatic updates and restarts happen only in managing mode.

| Setting | Values | Default |
|---|---|---|
| Install security updates automatically | on, off | on |
| Look for Packrat releases automatically | on, off (only when you ask) | off |
| Install Packrat releases automatically | on, off (Stable only; turns looking on too) | off |
| Restart after an update | **ask** (never automatically), **window** (in the maintenance window, when one is needed) | ask |
| Maintenance window | every day or one weekday, from and to (it may pass midnight) | Sundays 04:00–06:00 |

```console
$ pkr update set --auto-security on --restart window --window "sun 03:00-05:00"
Saved. Security updates automatically: on · restart: window · window: Sundays 03:00–05:00 · channel: stable
```

With **restart: window**, a restart needed after any install (yours or automatic) happens in the next window. With **ask**, Packrat tells you and waits.

Packrat uses its own scheduler for this, so `dnf-automatic` should stay off.

The settings are in [`/etc/packrat/updates.toml`](configuration.md#updatestoml).

## Undo an update

Every update's result names its dnf transaction. To put the packages back, on the NAS:

```console
$ sudo dnf history undo 42
```

The copy of `/etc` from before the update is the newest `/etc/packrat/backup/update-*.tar.gz`; `pkr update` names it. To look inside: `sudo tar -tzf /etc/packrat/backup/update-20261206-010104.tar.gz`.

Boot environments (booting the system as it was before an update) need the system disk on ZFS; until then the copy of `/etc`, the dnf history and the old kernel are the way back.

## Packrat releases

Packrat releases are published on [packrat.jmf.tech](https://packrat.jmf.tech/releases/), each with a manifest (`release.json`: version, channel, notes, and the size and sha256 of every file) signed with the Packrat release key. Packrat lists the releases from the **release feed**. The official feed is the default, so there's nothing to set up:

```
https://packrat.jmf.tech/releases/feed.json
```

Packrat 1.1.2 is the first version to use the public feed by default. From 1.1.4, a feed saved as the old official address (a Gitea releases API, which versions before 0.12.4 wrote into `updates.toml`) is read as the official feed too. Packrat 1.1.1 and earlier use the owner’s Gitea feed by default. If the NAS cannot reach that Gitea instance, install the current package from the [download page](https://packrat.jmf.tech/download/) or set the public feed URL explicitly.

To use another feed, fill in **Release feed** on the Packrat panel, or use `pkr update set --feed`. A feed is a list of releases in the shape of Gitea's releases API: a copy of the official `feed.json` with its folders, or the releases API of a Gitea repository that holds Packrat releases:

```console
$ pkr update set --feed https://gitea.example.net/api/v1/repos/OWNER/packrat/releases --feed-token
Release feed token (empty: none):
Saved. Security updates automatically: on · restart: ask · window: Sundays 04:00–06:00 · channel: stable
```

Leaving the field empty (`--feed official`) goes back to the official feed; `none` turns the feed off. `--feed-token` asks for a token when the feed is private (a Gitea token for a private repository); it's sent only to the feed's own server, and kept in `/etc/packrat/secrets/release-feed.token` and never shown again.

- **When Packrat looks for a release:** only when you ask, by default: **Check for releases** on the Packrat panel, **Check now** on System packages, or `pkr update check`. Turn on **Look for Packrat releases automatically** (`pkr update set --auto-check on`) and it also looks every time you open **System**, a few minutes after packratd starts and every 6 hours after, so the "Packrat release available" alert comes without you looking. Looking for a release reads the feed only; it doesn't run dnf.
- Packrat offers the highest version on your channel whose signature checks, whatever order the feed lists releases in.
- **Stable** gets final releases; **Beta** also gets test builds (pre-releases). The official feed on packrat.jmf.tech lists no test builds, so on it Beta offers what Stable does; a Beta system sees test builds only when its **Release feed** is one that has them. Beta gets every Stable release too; switching back to Stable waits for the next Stable release rather than going back a version. Changing the channel or the feed forgets the last check: the Packrat card shows no release until the next check (right away with automatic checks on, otherwise when you press **Check for releases**), and a review made on the old channel or feed isn't installed.
- Packrat trusts a release only when its manifest's signature checks against the key built into packratd, and installs a file only when its sha256 and size match the manifest. The feed check verifies the manifest signature. The install verifies the size and hash of the downloaded files before using them.
- Installing replaces `packratd` and `pkr` where they are installed and restarts packratd, in seconds and without a reboot. Running jobs carry on in their own units. The programs it replaces are kept as `packratd.previous` and `pkr.previous`.
- On a package install (Packrat installed from its `.rpm` or `.deb`) it installs the release's package instead: see [On a package install](#on-a-package-install).
- `pkr update install packrat` installs the newest release on your channel, and checks the feed first if Packrat doesn't know of a release yet, such as right after it restarted; `pkr update install packrat VERSION` installs that one.

```console
$ pkr update install packrat --yes --wait
Install Packrat 0.10.0

What Packrat will run:
  # download packratd and pkr 0.10.0 from the release feed; check the signature of release.json and each file's sha256
  # replace them where they are installed (the old ones are kept as packratd.previous and pkr.previous)
  systemctl --no-block restart packratd.service   # running jobs carry on in their own units

Note: Packrat checks the release's signature and every file's checksum before it replaces anything. Installing replaces packratd and pkr and restarts packratd, in seconds and without a reboot. Running jobs (scrubs, syncs, backups) carry on.

Note: The programs it replaces are kept, so you can go back to 0.9.0.

Started job 19. It keeps going if you close this. Follow it with: pkr job show 19
  01:12:46  waiting
  01:12:51  running · Starting
  01:13:01  done · Installed Packrat 0.10.0 (was 0.9.0; the old programs are kept to go back) · packratd restarts
```

A release is six files: `packratd` and `pkr`, the `.rpm` and the `.deb` (`make package` builds those with nfpm), the manifest with every file's checksum, and the manifest's signature. Stable releases are published on packrat.jmf.tech, the files first and the feed last, so the feed never lists a file that isn't there yet. A version with a `-` (such as `v1.5.0-beta.1`) is a test build: those are never in the official feed.

While it installs, the Packrat panel shows the job's progress (downloading, checking, installing) and the install buttons wait. packratd then restarts: the page says so and reloads by itself into the new version, and you stay logged in. Any other page that's open reloads by itself when it sees a new version.

![Installing a release: packratd restarting with the new version](images/system-updates-release-installing.png)

You can cancel an install while it downloads and checks the files (`pkr job cancel <id>`): nothing is replaced. Once Packrat starts replacing the programs it can't be canceled, since stopping halfway could leave `packratd` and `pkr` from different releases. Both programs are replaced together: the pair you had becomes the `.previous` pair only once both new ones are in place, and a failure leaves both pairs as they were.

To go back: **Go back to Packrat …** on the page, or `pkr update install packrat-previous`.

### On a package install

When Packrat was installed from its `.rpm` or `.deb`, the Packrat panel and `pkr update` say so (`Running v1.1.1, from its .rpm`), and a release installs as a package, so dnf or apt keep track of every file:

1. Packrat downloads the release's package for this system from the feed and checks it against the signed manifest, as above. It's kept in `/var/lib/packrat/releases/`.
2. dnf (`dnf install -y …rpm`) or apt (`apt-get install -y …deb`) installs it as a job step, in its own unit. This step can't be canceled: stopping a package manager halfway could leave the package half installed.
3. The package restarts packratd. The install carries on in its unit, and the new packratd finishes the job.

![Reviewing a Packrat release on a package install](images/system-updates-release-package.png)

```console
$ sudo pkr update install packrat --yes --wait
Install Packrat v1.1.2

What Packrat will run:
  # download Packrat v1.1.2's .rpm from the release feed; check the signature of release.json and the package's sha256
  dnf install -y /var/lib/packrat/releases/packrat….rpm   # in its own unit
  # the package restarts packratd; running jobs carry on in their own units

Note: Packrat checks the release's signature and the package's checksum before it installs anything. Then dnf installs the .rpm (Packrat came as one), and the package restarts packratd, in seconds and without a reboot. Running jobs (scrubs, syncs, backups) carry on.

Note: To go back to v1.1.1 later, Packrat downloads its package from the release feed again.

Started job 1. It keeps going if you close this. Follow it with: pkr job show 1
  15:09:59  waiting
  15:10:04  running · Installing the package
  15:10:24  done · Installed Packrat v1.1.2 (was v1.1.1; going back installs v1.1.1's package again) · packratd restarts
```

Going back (`pkr update install packrat-previous`) downloads the previous release's package from the feed again and installs it with `dnf downgrade` or apt, so that release must still be on the feed:

```console
$ sudo pkr update install packrat-previous --yes --wait
…
Note: Downloads Packrat v1.1.1's .rpm from the release feed, checks it, and installs it over v1.1.2 with dnf downgrade; the package restarts packratd.

Started job 2. It keeps going if you close this. Follow it with: pkr job show 2
  15:10:42  waiting
  15:10:47  running · Installing the package
  15:11:07  done · Went back to Packrat v1.1.1 (was v1.1.2) · packratd restarts
```

With **Install Packrat releases automatically** on, a newer Stable release installs in the maintenance window. Off (the default), Packrat sends a **Packrat release available** alert once a check finds it, and you install it on the page. A development build is never replaced automatically.

## Debian

On Debian 13 the flow is the same: check, review, a job that copies `/etc` first, the kernel and ZFS guard, the restart setting and automatic security updates in the maintenance window. What differs:

- **Checking** runs `apt-get update` (the package lists; **Check now**) and a simulated upgrade, which installs nothing. The list groups the same way: kernel (`linux-image-…`), security, and the rest.
- **Security updates** are the packages from Debian's security archive: Debian publishes no advisory per package, so the list says **security archive** where AlmaLinux shows an advisory. **Only the security updates** (and the automatic ones) upgrade with the system's own security-archive entries as apt's only sources: Packrat copies them from apt's sources before each run: one-line entries to `/etc/packrat/apt-security.list` as written, and deb822 entries (`.sources` files) to `/etc/packrat/apt-security.d/security.sources` with every option kept (an inline or listed `Signed-By` key, `Architectures`, …), narrowed to their `-security` suites. A system whose sources have no `-security` suite has no security updates to install, and the review says so. The security count, the security review and the automatic run's check come from a second simulated upgrade with those same sources, so they list exactly what the security-only upgrade installs, even when the ordinary archive has a newer version of a package. An apt source line that stops early (`deb` with no address or suite) makes the security review and the security update fail with the file and line to fix.
- **Installing** downloads the package lists, then runs `apt-get upgrade --with-new-pkgs`: it installs a new kernel beside the old one, never removes a package, and keeps your changed config files (Samba, NFS exports, …). Once the lists are downloaded, Packrat asks apt again what the upgrade would install. If that isn't what you reviewed (a newer version arrived, or a package was held), the job stops before installing anything and names what changed; review the update again. For example:

  ```text
  Failed: the package lists changed since the review: libkrb5-3 is no longer offered, … Review the update again. Nothing was installed; the copy of /etc is /etc/packrat/backup/update-20261211-161958.tar.gz
  ```

- **No undo.** apt can't put packages back. Each update's result names its entry in apt's history (`/var/log/apt/history.log`), and the copy of `/etc` is there as on AlmaLinux.
- **A restart is needed** when a newer kernel is installed than the one running, or when a package asked for one (`/run/reboot-required`).
- **unattended-upgrades**, which many Debian installs have on (Debian's cloud images do), installs updates automatically beside Packrat, outside the window. Packrat doesn't use it; the page and `pkr update` say when it's on and how to turn it off (`sudo dpkg-reconfigure -plow unattended-upgrades`, answer No).

On the Debian dev VM (`dev/vm/scenarios/debian-updates.sh` puts these updates in place):

```console
$ sudo pkr update check
Packrat v0.11.23 · Debian GNU/Linux 13 (trixie) · kernel 6.12.121+deb13-amd64 · OpenZFS 2.3.9-0+deb13u1 (DKMS) · root on EXT4

System packages
  6 updates, 5 with security fixes (from the security archive) · checked just now

GROUP     PACKAGE            FROM                        TO                          WHY
kernel    linux-image-amd64  6.12.117-1                  6.12.121-1                  security archive
security  libgssapi-krb5-2   1.21.3-5+deb13u1            1.21.3-5+deb13u2            security archive
security  libk5crypto3       1.21.3-5+deb13u1            1.21.3-5+deb13u2            security archive
security  libkrb5-3          1.21.3-5+deb13u1            1.21.3-5+deb13u2            security archive
security  libkrb5support0    1.21.3-5+deb13u1            1.21.3-5+deb13u2            security archive
other     docker-ce-cli      29.10.0-1~debian.13~trixie  29.10.1-1~debian.13~trixie  Docker restarts its containers

Install with: pkr update install system   (or only the security fixes: pkr update install security)

Note: unattended-upgrades is on: it installs updates automatically, beside Packrat and outside the
maintenance window. Turn it off with: sudo dpkg-reconfigure -plow unattended-upgrades (answer No)

$ sudo pkr update install security --yes --wait
Install 5 security updates
…
What Packrat will run:
  # security updates only: apt upgrades with this system's security-archive entries as its only sources (copied to /etc/packrat/apt-security.list and apt-security.d/security.sources first)
  tar -czf /etc/packrat/backup/update-20261207-163228.tar.gz --exclude=etc/packrat/backup -C / etc
  apt-get update
  env DEBIAN_FRONTEND=noninteractive apt-get -y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold -o Dir::Etc::SourceList=/etc/packrat/apt-security.list -o Dir::Etc::SourceParts=/etc/packrat/apt-security.d upgrade --with-new-pkgs
  # then the kernel and ZFS guard: a new kernel becomes the boot default only once its ZFS module works
…
Started job 1. It keeps going if you close this. Follow it with: pkr job show 1
  16:32:28  waiting
  16:32:33  running · Backing up /etc
  16:32:48  running · Downloading the package lists
  16:33:08  running · Installing updates
  16:33:28  done · Installed 5 packages (apt's history: 2026-12-07 16:33:06, in /var/log/apt/history.log) · restart needed: linux-image-6.12.117+deb13-amd64 asked for a restart
```

The Docker update stayed: it isn't from the security archive. **Review and install** (`pkr update install system`) installs it.

The [kernel and ZFS guard](kernel-guard.md#debian) works through GRUB on Debian: a new kernel without a working ZFS module is kept from becoming the boot default with a pin in `/etc/default/grub.d/packrat-kernel.cfg`.

## Fedora

On Fedora 45 the flow is AlmaLinux's, with dnf5: check, review, a job that copies `/etc`, downloads the metadata (`dnf makecache --refresh`), checks the review again and runs `dnf upgrade -y [--security] --setopt=cacheonly=metadata`, then the kernel and ZFS guard. Fedora's advisories (`FEDORA-2026-…`) show like AlmaLinux's, with their severity. dnf5's history entries work for undo (`dnf history undo N`).

**The review is what dnf will do.** On Fedora, Packrat reads dnf's resolved upgrade (`dnf -q upgrade --assumeno`, and `--security` for security updates only; dnf answers no, so nothing changes), not the list of newest versions. So the review shows everything the upgrade does:

- packages it installs or upgrades, dependencies included
- a package that replaces another (an "obsoletes" in the package), with the one it replaces listed as **removed** ("replaced by …")
- packages it removes, with the exact version being removed even when another kernel version is installed in the same transaction
- packages it skips, under **Held back**

An empty security transaction stays empty when Packrat reloads a saved check. **Only the security updates** shows dnf's security-only transaction, with any dependency it pulls in. After the job downloads the metadata, Packrat resolves the upgrade again from that metadata. If anything differs from the review, such as a new version, a new replacement or a removal, the job stops before installing anything and says what changed. The upgrade then resolves from that same metadata (`cacheonly=metadata`), so it installs the transaction that was checked. Packages still download and their signatures are checked as usual.

**Kernels newer than OpenZFS supports are held back.** OpenZFS's Fedora package conflicts with kernels newer than it supports (`rpm -q --conflicts zfs-dkms`: `kernel-uname-r > 7.3.999` for OpenZFS 2.4.5), and Fedora often ships such a kernel first. dnf then skips it ("Skipping packages with conflicts") and installs everything else, so Packrat lists it under **Held back** rather than as an update: it isn't counted, reviewed or installed. It installs by itself in a later update, once an OpenZFS update supports it. If the repositories also have a newer kernel that OpenZFS does support, dnf installs that one instead, and the review shows it under **Kernel**, beside the held-back one. On the Fedora dev VM, with Rawhide's kernel offered (`dev/vm/scenarios/fedora-kernel-guard.sh too-new`):

```console
$ sudo pkr update check
…
System packages
  0 updates, 0 with security fixes (0 advisories) · checked just now

GROUP  PACKAGE               FROM            TO                                       WHY
held   kernel-core           7.3.8-300.fc45  7.4.0-0.rc6.261210g07aa4b02beee.49.fc46  held back: newer than OpenZFS supports (kernels up to 7.3); it installs once an OpenZFS update supports it
held   kernel-devel          7.3.8-300.fc45  7.4.0-0.rc6.261210g07aa4b02beee.49.fc46  held back: newer than OpenZFS supports (kernels up to 7.3); it installs once an OpenZFS update supports it
…

Nothing to install: what's held back installs once an OpenZFS update supports it.
```

## Screenshots

`system-shutdown` (the dialog, over the System page) comes from the EL10 dev VM. `system-updates`, `system-updates-review` and `phone-system-updates` come from the Fedora dev VM after `dev/vm/scenarios/fedora-updates.sh` (real security and bug-fix updates waiting); `system-tools` from the EL10 dev VM with `ledmon` and `restic` removed (`dnf remove ledmon restic`, put back afterwards with `pkr system tools install ledmon,restic`). `system-updates-release-installing` and `system-updates-release-package` need a VM running an older build (or installed from an older release's package) and a release feed offering a newer one.

```sh
PACKRAT_URL=https://$(DISTRO=fedora dev/vm/ip.sh):8484 make docs-screenshots SHOTS="system-updates system-updates-review phone-system-updates"
make docs-screenshots SHOTS="system-tools system-appearance system-shutdown"
```
