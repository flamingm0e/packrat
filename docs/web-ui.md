# The web UI

Open `https://<your-nas>:8484` in any modern browser. The UI works the same on a phone (see [On a phone](#on-a-phone)).

Changes are planned first: Packrat shows what it will run, and **Apply** (or the button's own name) makes exactly that change. If what the plan changes moved on after you reviewed it (another browser or `pkr` changed it, or a firewall or network change kept or rolled back by itself), nothing is changed: the plan as it is now replaces the old one with the note "This changed since you reviewed it, so nothing was changed", and you check it and apply again. If the change can't be made any more, the plan closes and says why.

Each browser tab is titled with the system's short hostname (without the domain) and then the page, such as `vault-01 | Storage` on `vault-01.lan`, so tabs on several Packrat systems are easy to tell apart.

Pages keep themselves up to date while you look at them. A tab in the background mostly stops asking the NAS for news, and catches up as soon as you go back to it.

## Logging in

Log in with the admin account you created in [first-run setup](setup.md) or with `pkr admin init`. While no admin account exists, the web UI opens first-run setup instead. If two-factor login is on, Packrat asks for the 6-digit code from your authenticator app after the password; each code works once, so wait for the next one to log in again. After 5 failed attempts from one address (for IPv6, one /64 network; through the [reverse proxy](network.md#reverse-proxy), the address of the computer Caddy forwards), each further attempt from that address has to wait, twice as long each time (up to 15 minutes), and only one attempt at a time is checked.

Logging in opens Overview (a share user's: Files), or [the desktop](desktop.md#where-sign-in-opens) for people who picked it in Desktop settings. A page you opened while logged out, such as a bookmark or a link into Files, comes first: logging in takes you back to it.

A login lasts until you log out (the button next to your name at the bottom of the side nav), after 12 hours without using it, or after 7 days at most. It survives a restart of packratd (an upgrade, for example): Packrat keeps a hash of each session in `/var/lib/packrat/packrat.db`, never the session itself, so a copy of that file can't be used to log in. Changing a password ends that user's sessions everywhere, except the one you change it from in the web UI.

### Change your password

The key button next to your name, beside **Log out**, opens **Change your password** on any page. Enter your current password and the new one twice (at least 8 characters), then **Change password**. Your other sessions are logged out, in other browsers and on other devices; you stay logged in where you are. A wrong current password counts like a failed login: after several, Packrat makes you wait before the next try.

![Change your password, from the key button beside Log out](images/password-dialog.png)

[Share users](users.md#signing-in-to-files) have the same button in Files. Their password is their SMB password, so it changes for the shares too: computers that saved the old one ask for the new one. It needs managing mode, as every change to the system does; in read-only mode, ask an admin.

There's no current password to give on the NAS itself, so there `pkr` sets one directly: `sudo pkr admin passwd NAME` for an admin (also the way back in after a forgotten password), `sudo pkr user passwd NAME` for a share user. `pkr` can't log in over the network yet, so it has no command for changing your own password from elsewhere.

A login also ends as soon as its account can no longer log in: an admin account that's gone, or a [share user](users.md#signing-in-to-files) whose SMB access is turned off, who becomes a service account, or who is deleted or no longer managed. Giving a share user a new SMB password logs them out too. A share user's login stays a share user's login: an admin account created later with the same name doesn't turn it into an admin's.

## The desktop

**Desktop** in the side menu opens [the desktop](desktop.md): Packrat's apps and your shortcuts as icons, the screens in windows, a rail of apps, a column of widgets and wallpapers, saved on the NAS for each person. **Classic view** in its account menu comes back here.

## Overview

The Overview is the system at a glance:

- **System line:** host name, OS, uptime and kernel, with the Packrat version on the right.
- **Apps:** tiles for the Docker containers you picked and for shortcuts, each opening its app in a new tab. See [Apps on the Overview](apps.md).
- **This NAS:** everything below, starting with the problems.
- **Tiles:** CPU load, memory (including the ZFS ARC), network throughput for the last 30 minutes, and the hottest disk.
- **Problems:** a banner for each degraded pool or failing disk, with a link to the details.
- **Storage pools:** one card per pool with usage, layout and its disks. Each disk square opens that disk's page.

![Overview](images/overview.png)

The network tile follows the interface that carries your default route. Hover over (or tap) the chart to see the rate at a point in time.

The Overview's **CPU**, **Memory** and **Network** tiles each open a panel in place, one at a time (see [System monitor](monitor.md#on-the-overview)):

- **CPU:** the CPU over the last minutes, every thread and the biggest users.
- **Memory:** apps, ZFS ARC, page cache and free memory over the last 15 minutes, memory available to apps, the ARC hit rate, swap, and what uses the most.
- **Network** (the ▾ in the tile): download and upload over the last 30 minutes, each port's rate and share of its link, and who is connected now over SMB, NFS and SSH.

## Storage

**Storage** has three tabs: **Pools**, **Disks** and **Remotes** (rclone remotes: see [Remotes](remotes.md)). **Pools** lists capacity totals and every pool with its members and facts (last scrub, last sync, mergerfs policy, datasets), then, under **Single disks**, the disks used on their own and any in no pool yet, each with **Format or mount…**. Once [the enclosure is laid out](disks.md#the-enclosure), each pool's disks show the bay they sit in. **Disks** draws the enclosure and lists every disk with its pool, role, temperature and SMART health: see [Disks and the enclosure](disks.md).

Btrfs filesystems show as pools too. A mounted one shows its profile (single, raid1, raid1c3 …) and usable size, its devices with their error counters, its last scrub and how many subvolumes and snapshots it has. It turns **Degraded** when a device is missing, and **Warning** when a device has errors, the last scrub found errors, a profile conversion was left unfinished, it uses RAID5/6, or its metadata space is nearly full; each of those also sends an alert. One that isn't mounted shows as found on attached disks. A Btrfs filesystem on an mdadm array is part of [the array's pool](import-and-adopt.md#btrfs-on-an-mdadm-array), which shows the same details and warnings. Packrat can [create](create-pool.md), [adopt or import](import-and-adopt.md) and [scrub](maintenance.md) Btrfs pools, and manage their [subvolumes and snapshots](subvolumes.md). Btrfs requires kernel support and `btrfs-progs`. See the [installation guide](getting-started.md) for platform details.

![Storage](images/storage.png)

A pool Packrat manages has **Add a disk…** on its card, and a disk's page has **Replace…** and **Blink bay LED** (and, in a Btrfs pool, **Remove from POOL…**). See [Add, replace and remove disks](pool-disks.md). Its card also has **Destroy…** (in red), which deletes the pool after a plan and the typed pool name: see [Destroy a pool](destroy-pool.md).

**New pool…** opens the pool builder: pick an engine and disks, set the options, review the plan, and type the pool's name to create it. See [Create a pool](create-pool.md).

An mdadm array that runs but isn't mounted shows **Not mounted**, isn't counted in the totals, and has **Mount…** (or **Adopt and mount…**) on its card: see [Mounting an array that already runs](import-and-adopt.md#mounting-an-array-that-already-runs).

A pool that is found on the disks but not running on this system shows **Not imported · Import…**, which opens [Import and adopt](import-and-adopt.md). The **Import or adopt…** button at the top opens the same page. A ZFS pool card has **Manage datasets**, which opens [Datasets](datasets.md). A ZFS pool with locked encrypted datasets shows **Locked** and an **Unlock** form on its card (see [Encrypted datasets](import-and-adopt.md#encrypted-datasets)).

Pools Packrat manages have a **Scrub now**, **Check now** or **Sync now** button that shows progress while the job runs, and the **Maintenance** button at the top opens the schedules. Every job, running or past, is on the **Jobs** page in the side menu. See [Maintenance](maintenance.md) and [Jobs](jobs.md).

![Maintenance on a phone](images/phone-maintenance.png)

## Disk details

Click a disk anywhere (a square on a pool card, or a row in the disk table) to see its model, serial, stable `/dev/disk/by-id` path, partitions, which pool uses it and in what role, and its SMART data: health, temperature, power-on time and the key attributes, with anything worth watching highlighted.

![Disk details](images/disk.png)

Packrat reads SMART data without waking disks that are spun down. A sleeping disk shows as **Asleep**, with what its SMART data said when it was last awake. **Spin down now** and the **Spin-down** card, and the **Spin-down** row on a pool's card, are described in [Spin down idle disks](spin-down.md).

A disk in no pool has a **Not in a pool** card (**Format or mount…** on Storage opens it): mount the filesystem on it, or format a blank one, to use it on its own. See [A single disk](single-disk.md).

## Notifications

**Notifications** is a list beside the picked item too: the open alerts (each can be dismissed), the channels (Email, ntfy, Telegram, Gotify: set up, tested and changed in their panel), where each event goes, quiet hours and the alert history, with a summary when nothing is picked. See [Notifications](notifications.md).

## Shares

**Shares** lists the shares, with a tab per protocol (SMB, NFS, rsync, WebDAV), connect strings and who can access each share. **New share** creates one on a new ZFS dataset or a folder; **Review and adopt…** takes over shares a hand-written `smb.conf` and `/etc/exports` already serve. See [Shares](shares.md).

## Users

**Users** lists the NAS users and groups Packrat manages, and the accounts already on the system that it can adopt. Create users with SMB access, change their groups, give new SMB passwords, turn on SFTP and rsync and add their SSH keys. See [Users and groups](users.md).

## Files

**Files** browses the shares (and, for admins, rclone remotes) in the browser: upload, download, move, delete to a recycle bin, earlier versions, and restoring from snapshots. Share users sign in to Files with their SMB password. See [Files](files.md).

## Backups, sync jobs and Docker

**Backups** lists the snapshot, replication, restic and Borg plans with their schedule, retention, last run and restore points, the sync jobs (which open on **Sync jobs**), and the snapshot schedules and snapshots of other tools. See [Backups](backups.md).

**Sync jobs** lists the rsync and rclone jobs with both sides, schedule and last run, tests connections, and shows Packrat's SSH key for them. See [Sync jobs](sync.md).

**Docker** shows every Compose stack with its containers, logs, compose file and storage, and starts, stops, restarts or updates the ones Packrat manages. See [Docker](docker.md).

## Network

**Network** is a list beside the picked item, as on Backups: the interfaces (ports, bonds, VLANs), the firewall, remote access (Tailscale, ZeroTier, NetBird, the WireGuard server, connections to other sites) and services (Dynamic DNS, the reverse proxy), with a summary when nothing is picked and **Add…** for bonds, VLANs, connections, ZeroTier networks, WireGuard devices and proxy names. A network change applies with a 60-second rollback: keep it from the box at the top, or from the link to the NAS's new address when the address moves; `/network/confirm` works without logging in. See [Network](network.md).

## System

**System** is a list beside the picked item, as on Backups and Network: system packages (what dnf or apt offers, with a review before anything installs, the running update as a job), Packrat releases on Stable or Beta, automatic updates with the maintenance window, the history, the kernel and ZFS guard, the storage tools, the [Beszel agent](beszel.md), linked systems ([Linked systems](systems.md)) and the appearance, with a summary when nothing is picked; the header line shows the Packrat version, the OS, the kernel and ZFS, and **Restart…** restarts the NAS. See [System updates](updates.md).

## The user guide

**User guide for this page**, at the bottom of the side nav, opens the page of this guide for the screen you're on, on [packrat.jmf.tech](https://packrat.jmf.tech/docs/latest/), for the version you're running (Beta and development builds open the latest guide).

## Themes

The theme picker sits at the bottom of the side nav. There are ten themes:

- **Aurora** (the default), **Ocean**, **Ember**, **Forest**, **Midnight** and **Dusk**: frosted glass over colored glows.
- **Light**, **Sand** (light and warm) and **Dark**: plain.
- **High contrast**: black, white and yellow, with text at 7:1 contrast or more, for low vision and bright rooms.

![The theme picker](images/theme-picker.png)

Each browser remembers its own choice. Until a browser picks one, and on the login page, Packrat uses the default theme.

### System › Logs

Under **Monitoring** in the System list, **Logs** opens its own page (`/system/logs`): what the kernel and the services wrote, with filters by level, service, time and text. See [System logs](logs.md).

### System › Appearance

Admins set the default theme and the fonts on the **System** page: pick **Appearance** in its list (`/system?show=appearance`). Pick a theme and a font pair, check them in the preview of the login page, then **Save**. Browsers that picked their own theme keep it; the fonts change for everyone. There are four font pairs: **Inter + JetBrains Mono** (the default), **IBM Plex Sans + Mono**, **Atkinson Hyperlegible + JetBrains Mono** (made to be easy to read) and **Source Sans 3 + Source Code Pro**. All of them come with Packrat, so nothing is downloaded from the internet.

![System › Appearance: the default theme, the fonts and a preview of the login page](images/system-appearance.png)

Both are saved in [`packrat.toml`](configuration.md#packrattoml), so they work in read-only mode too. From a terminal:

```console
$ sudo pkr system set --theme sand --fonts atkinson
Appearance: theme sand, fonts atkinson (browsers that picked their own theme keep it)
```

![The Overview in the Light theme](images/overview-light.png)

## On a phone

On narrow screens (below about 760 px wide) the side nav becomes a top bar with the host name and a menu button. Tap the Packrat logo in the top bar to go back to Overview from any page (the logo at the top of the side nav does the same on a wider screen). The menu slides out with the same pages, the theme picker and the log-out button. Tiles stack two per row, disk tables become cards, and dialogs fill the screen.

| Overview | Menu | Storage (Ember) |
|---|---|---|
| ![Overview on a phone](images/phone-overview.png) | ![The menu on a phone](images/phone-menu.png) | ![Storage on a phone](images/phone-storage.png) |

### Add Packrat to the home screen

Packrat can go on a phone's home screen like an app: it opens in its own window, without the browser's address bar, and the status bar takes the theme's color. Its icon is Packrat's, and its name is the NAS's short hostname (`vault-dev`), so several Packrat systems on one phone tell apart.

- **iPhone and iPad (Safari):** Share › **Add to Home Screen**.
- **Android (Chrome):** the menu › **Add to home screen** (or **Install app**).

A full app window needs an address the phone trusts. Packrat's own certificate on port 8484 is self-signed, so Chrome only adds a shortcut that opens in a normal browser tab. Open Packrat through a name with a certificate the phone trusts, then add it: a name on the [reverse proxy](network.md#reverse-proxy) whose **Goes to** is Packrat itself, with **Public** (Let's Encrypt), or **Home only** with Caddy's root certificate installed on the phone. The manifest is at `/manifest.webmanifest`; its icons come from the brand pack (`make brand`).

Not yet supported: push notifications from the home-screen app. Alerts reach a phone through the ntfy, Telegram or Gotify apps ([Notifications](notifications.md)).
