# Notifications

Packrat tells you when something needs attention: by email, or as a push message with ntfy, Telegram or Gotify. Open **Notifications** in the side menu, or use `pkr notify`.

The page is laid out like Backups, Jobs and Network: a list on the left in four groups, and what you pick on the right.

- **Open alerts:** each alert that's open now is its own row (a condition such as a degraded pool or a WireGuard connection that's down; it closes by itself when the condition clears).
- **Channels:** the ones you set up, with where they send and their last delivery.
- **Rules:** **Where alerts go** and **Quiet hours**.
- **History:** the alert history.

A dot shows each row's state (amber or red: needs a look; a channel turns amber when its last delivery failed). The filters show one group or **Needs attention**; the search finds an alert, event or channel. Pick a row to see it on the right; pick it again for the summary: open alerts, channels on, what was sent this week, quiet hours, what needs attention, the recent alerts and each channel's last delivery. The address follows what you picked (`/notifications?show=ch:ntfy`, `?show=rules`, `?show=alert:12`).

![The Notifications page: an open alert, two channels (email failing), the rules and the history beside the summary](images/notifications.png)

Notifications work in [read-only mode](read-only-mode.md) too, so you hear about a failing disk while Packrat is only watching. Changing these settings only writes Packrat's own `/etc/packrat/notifications.toml`.

## Channels

| Channel | What you need | Priorities |
|---|---|---|
| **Email** | An SMTP server: host, port, STARTTLS (587) or TLS (465), user and password if it needs a login | Critical mails are marked high importance |
| **ntfy** | A topic URL, e.g. `https://ntfy.sh/<a-long-random-topic>` or your own ntfy server; an access token for a protected topic. Subscribe to the topic in the ntfy app. | Critical 5 · Warning 3 · Info 2 |
| **Telegram** | A bot token from @BotFather and the chat ID (a person, a group, or a channel) | Info arrives without sound |
| **Gotify** | Your Gotify server and an application token | Critical 8 · Warning 5 · Info 2 |

Press **Add channel…**, pick the kind, fill in the form and **Add the channel**, then **Send test**. Each message names the NAS and links to the right Packrat page. Pick a channel in the list to see where it sends and its last delivery, and to change it: **Save**, **Send test**, **Turn off** (its settings stay, and every rule that uses it waits) or **Remove…**.

![The ntfy channel picked: where it sends, its last delivery, and its settings](images/notifications-edit.png)

**Passwords and tokens** are stored in `/etc/packrat/notifications.toml`, which only root can read. Packrat never shows them again: the page shows `••••qzCM`, and leaving the field as it is keeps the saved one; emptying it removes it (an ntfy token you no longer need, for example). `pkr` always asks for them at a prompt, so they never end up in your shell history. Email refuses to send a password over an unencrypted connection: choosing security **None** drops a saved password. Changing the security also changes the port when it's still the old choice's usual port (587, 465, 25).

Turning a channel off keeps its settings; it simply gets nothing until you turn it back on. Discord and Apprise (which reaches 100+ other services) come later.

## What sends an alert

| Event | Default level | When |
|---|---|---|
| Pool degraded or failed | Critical | A pool's health is degraded or failed (a ZFS vdev, an mdadm member, a SnapRAID disk that isn't mounted) |
| Disk SMART failure | Critical | SMART says the disk is failing, or a SMART self-test failed |
| Disk SMART warning | Warning | Values worth watching, such as pending or reallocated sectors |
| Disk over 50 °C | Warning | Ends once the disk is back under 47 °C |
| Pool over 90% full | Warning | |
| Btrfs device or scrub errors | Warning | A Btrfs filesystem's (on its own or on an mdadm array) device error counters aren't zero, its last scrub found errors, a profile conversion was left unfinished, it uses RAID5/6, or its metadata space is nearly full |
| SnapRAID sync overdue | Warning | A pool Packrat maintains hasn't synced successfully for 48 hours (by Packrat's last good sync, or the array's content file before Packrat has synced it) |
| This NAS's settings not backed up | Warning | The [settings backup](backups.md#this-nass-settings) is on, and a place it goes to has had no good copy for 48 hours |
| A backup copy overdue, or gone | Warning | A share, stack or dataset that had a copy off its pool has none now, or a scheduled copy is over 48 hours old ([What's covered](backups.md#the-warning)). One for each plan or job that is behind |
| Maintenance failed, skipped or found errors | Warning | A scrub, check or sync failed or found errors, or the [sync guard](maintenance.md#the-sync-guard) skipped a sync |
| Encrypted datasets locked | Warning | Encrypted ZFS datasets are waiting for their key (after a restart) |
| Boot kernel without a working ZFS module | Critical | After a restart, ZFS pools wouldn't import (see [Kernel and ZFS guard](kernel-guard.md)) |
| New kernel waiting for its ZFS module | Warning | Packrat kept the working kernel as the boot default |
| Updates installed (or a restart needed) | Info | An update job installed packages or restarted the NAS; also when a restart moved to the next window (see [System updates](updates.md)). An automatic run with nothing to install, or skipped because a long job ran, sends nothing |
| Update or restart failed | Warning | dnf failed, copying `/etc` failed, a Packrat release didn't install, or a restart didn't happen |
| Packrat release available | Info | A newer release is on your channel and automatic Packrat releases are off |
| Newer images for Docker stacks | Info | The daily check found newer images for stacks Packrat manages: one message, with only what's new since the last ([Newer images](docker.md#newer-images)) |
| Docker stacks updated by themselves | Info | What the maintenance window updated, in one message ([Automatic updates](docker.md#automatic-updates)) |
| A Docker stack's automatic update failed | Warning | It didn't come up, and whether Packrat went back or left it; or it couldn't be downloaded or started |
| Dynamic DNS can't update its name | Warning | The last check couldn't find the public address, or the provider refused the update ([Dynamic DNS](network.md#dynamic-dns)) |
| The reverse proxy can't get a certificate | Warning | A name proved with DNS has no certificate, or less than 14 days left, and the last attempt failed ([Proving names with DNS](network.md#proving-names-with-dns)) |
| A WireGuard connection to another site is down | Warning | A kept connection isn't running, or has had no handshake with the other side for 10 minutes ([Connect to another site](network.md#remote-access-connect-to-another-site)) |
| The Pangolin tunnel is down for 10 minutes | Warning | Newt hasn't reached the Pangolin server for 10 minutes, so apps published through the site don't answer ([Pangolin](network.md#pangolin)); resolves when the tunnel is up again |
| A linked system isn't answering | Warning | A [linked system](systems.md) hasn't answered for 10 minutes, presents another certificate, or revoked this NAS's link |
| A linked system's copies here are overdue | Warning | A linked system that [stores its copies here](backups.md#copies-from-other-systems) hasn't sent a scheduled one, or its settings backup, for over 48 hours |

A pool Packrat manages that isn't imported or assembled (exported, or missing after a restart) raises **Pool … is offline** once it has been so for 3 minutes, and an open degraded alert stays open until the pool is back and healthy. A pool briefly unseen while Packrat or the system starts, or while the storage tools are being updated, is no alert. When a pool type can't be read at all (`zpool` failing for a moment, for example), its pools are left as they are: none is reported offline, and an open alert isn't resolved by it. A degraded pool Packrat doesn't manage (or no longer manages) that is destroyed, renamed or exported has nothing left to watch, so its alert resolves. A disk alert stays open when the disk drops off while a running pool is degraded or a managed pool is offline, and resolves once they are whole again. The pool-full alert opens at 90% and stays open until usage drops below 87%, so a pool hovering around 90% doesn't send a message every minute. A SMART attribute that was below its threshold only in the past means **watch**, not failing.

A pool adopted or imported with alerts turned off (`--no-alerts`) sends no pool alerts and no maintenance alerts. Disk alerts follow the physical disk (its WWN or serial), so a disk that comes back under another name after a restart keeps its alert.

Packrat checks every minute. A condition sends one alert when it starts and a **Resolved** message (at Info level) when it ends; nothing repeats in between. A disk that is spun down keeps its alert as it is, since its SMART values can't be read without waking it. Maintenance problems are one-off alerts.

More events come with later features (backups, containers).

## Where alerts go

Pick **Where alerts go**: its table has a row per event and a column per channel. Tick where each event goes, and change its level with the menu in the Level column. By default every event goes to every channel.

**Quiet hours** (23:00–07:00 by default, in the NAS's time zone; pick **Quiet hours** to change them): Info and Warning alerts wait until they end, then go out. Critical alerts always send at once. On the day the clocks go forward, a start or end that falls in the skipped hour counts as the moment just after it (02:15 becomes 03:15).

**Pause for 1 hour** mutes everything except Critical, for example while you swap a disk; a note across the top says until when. Muted alerts are kept in the history, not sent later. **Resume now** ends it early.

## Open alerts

Pick an open alert to see when it opened, what was sent where, and its detail, with a button to the page it's about (the job, the disk, Network). **Dismiss** takes it off the open alerts and their count once you've seen it (`pkr alerts dismiss ID`; `pkr alerts` shows an open alert's number). It stays open until its condition clears, and each channel still gets the "Resolved" message then; if the condition comes back later, that's a new alert, and it shows again.

## Alert history

Every alert is kept for a year, with what was sent on each channel: ✓ sent, failed (with the error), waiting for the end of quiet hours, or muted. Pick **Alert history** for the latest; **Show older** goes further back, 200 at a time, as far as the history goes.

```console
$ pkr alerts
4 Dec 16:06  warning           Sync + scrub 8% · mediaPool was skipped  [ntfy sent, gotify sent, email sent]
                         Skipped by the guard: 60 files removed (limit 50) · job 2
4 Dec 16:03  critical resolved Pool NASPool is degraded  [ntfy sent, gotify sent, email sent · resolved: ntfy sent, gotify sent, email sent]
                         ZFS · DEGRADED · One or more devices has been taken offline by the administrator. …
```

## From a terminal

```console
$ sudo pkr notify set ntfy --url https://ntfy.sh/vault-7f3k2-alerts
ntfy saved. Try it: pkr notify test ntfy
$ sudo pkr notify set gotify --url https://gotify.home.arpa
Gotify application token:
gotify saved. Try it: pkr notify test gotify
$ sudo pkr notify set email --smtp smtp.example.net:587 --user nas@example.net --from "NAS <nas@example.net>" --to me@example.net
SMTP password:
email saved. Try it: pkr notify test email
$ sudo pkr notify set telegram --chat -1001234567890
Telegram bot token (from @BotFather):
telegram saved. Try it: pkr notify test telegram
$ sudo pkr notify test ntfy
Test message sent via ntfy.
$ sudo pkr notify route disk_hot ntfy --level info
Saved: disk_hot → ntfy
$ sudo pkr notify quiet 22:30-07:30
Quiet hours 22:30–07:30: Info and Warning wait; Critical always sends.
$ sudo pkr notify pause 120
Paused for 120 minutes: only Critical alerts are sent.
```

`pkr notify` shows the channels, the routing table, quiet hours and the latest alerts. See the [command reference](cli.md#pkr-notify) for every option.

![Notifications on a phone](images/phone-notifications.png)

## Not yet supported

- Discord, Apprise and the other channels the design lists (Pushover, Slack, Matrix, …).
- More than one channel of a kind (for example two email recipients' servers); one email channel can send to several addresses.
- Reminders for alerts that stay open.

## Screenshots

From the dev VM after `dev/vm/scenarios/wg-site.sh` (the connection `offsite`, connected and kept) and `dev/vm/scenarios/docs-notifications.sh --open-alert`: ntfy to a local sink that stands in for an ntfy server, email to a relay where nothing listens (so it fails), every event routed to both, quiet hours 23:00–07:00, a test on each, and `wg-quick@wg1` stopped so "WireGuard connection offsite is down" is open:

```sh
make docs-screenshots SHOTS="notifications notifications-edit phone-notifications"
```
