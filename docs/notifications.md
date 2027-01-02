# Notifications

Packrat tells you when something needs attention: by email, or as a push message with ntfy, Telegram or Gotify. Open **Notifications** in the side menu, or use `pkr notify`.

The page is laid out like Backups, Jobs and Network: a list on the left in five groups, and what you pick on the right.

- **Open alerts:** each alert that's open now is its own row (a condition such as a degraded pool or a WireGuard connection that's down; it closes by itself when the condition clears).
- **Channels:** the ones you set up, with where they send and their last delivery.
- **If this NAS goes silent:** the [heartbeat](#heartbeat).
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
| The heartbeat gets no answer | Warning | No call of the [heartbeat](#heartbeat) has got through for 30 minutes, while the NAS runs |
| Disk errors in the kernel's log | Warning | Reads or writes that failed, a disk that stopped answering, or a link or controller reset three times in an hour ([From the system's log](#from-the-systems-log)) |
| Filesystem errors | Critical | ext4, XFS or Btrfs reported damage, or stopped accepting changes ([From the system's log](#from-the-systems-log)) |
| Out of memory | Warning | The kernel ended a program to free memory; names the program, and the container or service it was in ([From the system's log](#from-the-systems-log)) |
| A service failed | Warning | A systemd service failed, or failed three times in an hour ([From the system's log](#from-the-systems-log)) |
| A linked system's copies here are overdue | Warning | A linked system that [stores its copies here](backups.md#copies-from-other-systems) hasn't sent a scheduled one, or its settings backup, for over 48 hours |
| Another computer's backup here is overdue | Warning | A [computer that backs up here](backups.md#other-computers) hasn't sent a backup for the days you gave it |
| Another computer's space for backups is almost full | Warning | It uses over 90% of what it may |
| Other computers can't back up here | Warning | The restic server doesn't run, or its dataset or one computer's isn't mounted where it should be |

A pool Packrat manages that isn't imported or assembled (exported, or missing after a restart) raises **Pool … is offline** once it has been so for 3 minutes, and an open degraded alert stays open until the pool is back and healthy. A pool briefly unseen while Packrat or the system starts, or while the storage tools are being updated, is no alert. When a pool type can't be read at all (`zpool` failing for a moment, for example), its pools are left as they are: none is reported offline, and an open alert isn't resolved by it. A degraded pool Packrat doesn't manage (or no longer manages) that is destroyed, renamed or exported has nothing left to watch, so its alert resolves. A disk alert stays open when the disk drops off while a running pool is degraded or a managed pool is offline, and resolves once they are whole again. The pool-full alert opens at 90% and stays open until usage drops below 87%, so a pool hovering around 90% doesn't send a message every minute. A SMART attribute that was below its threshold only in the past means **watch**, not failing.

A pool adopted or imported with alerts turned off (`--no-alerts`) sends no pool alerts and no maintenance alerts. Disk alerts follow the physical disk (its WWN or serial), so a disk that comes back under another name after a restart keeps its alert.

Packrat checks every minute. A condition sends one alert when it starts and a **Resolved** message (at Info level) when it ends; nothing repeats in between. A disk that is spun down keeps its alert as it is, since its SMART values can't be read without waking it. Maintenance problems are one-off alerts.

## From the system's log

Four events come from what the kernel and systemd write to the [system's log](logs.md). Packrat reads what's new there once a minute. All four are on by default, and go where you send them under [Where alerts go](#where-alerts-go).

- **Disk errors in the kernel's log** (`log_disk`): the alert names the disk with its bay, size and pool. A link or controller that's reset once is no alert, since that also happens when a disk wakes up or is plugged in; three times within an hour is. When Packrat can't tell which disk is behind a link, the alert names the link (`ata3`) or controller.
- **Filesystem errors** (`log_filesystem`): any ext4, XFS or Btrfs filesystem, in a pool or not. When a disk fails under a mounted filesystem, one alert tells you both.
- **Out of memory** (`log_memory`): the whole system ran out, or a container or service reached its own limit.
- **A service failed** (`log_service`): a service that failed and isn't running, or that keeps failing while systemd restarts it. One that failed once and runs again is no alert.

![An alert about a disk, with its lines from the system's log](images/alert-disk.png)

**One alert, not hundreds.** More lines about the same disk, filesystem, program or service add to the open alert: its count and its latest lines change, and nothing is sent again. The first three end 24 hours after the last new line, or as soon as you press **Dismiss**; a new line after that opens a new alert. A failed service's alert ends when the service runs again, or when you stop or remove it. If it kept failing, that takes 10 minutes without a failure.

**The lines** are in the alert: the first ones and the latest, or a failed service's own last words. **Open the log** shows everything written around that moment. The lines aren't in the messages Packrat sends, since a log can hold names and addresses; a [linked system](systems.md) that may only watch doesn't get them either.

![A service that keeps failing, with its last lines](images/alert-service.png)

```console
$ pkr alerts
28 Dec 22:00  warning  OPEN     #20 Disk sdj: read errors  [email sent, ntfy sent]
                         sdj · 4 GB · mediaPool (data)
                         14 in the log, 28 Dec 21:59:27 to 28 Dec 21:59:41
                           2026-12-28 21:59:27 ERROR kernel: critical medium error, dev sdj, sector 781422640 op 0x0:(READ) flags 0x80700 phys_seg 4 prio class 2
                           2026-12-28 21:59:28 ERROR kernel: critical medium error, dev sdj, sector 781422648 op 0x0:(READ) flags 0x80700 phys_seg 4 prio class 2
                           … 9 more
                           2026-12-28 21:59:39 ERROR kernel: critical medium error, dev sdj, sector 781422728 op 0x0:(READ) flags 0x80700 phys_seg 4 prio class 2
                           2026-12-28 21:59:40 ERROR kernel: critical medium error, dev sdj, sector 781422736 op 0x0:(READ) flags 0x80700 phys_seg 4 prio class 2
                           2026-12-28 21:59:41 ERROR kernel: critical medium error, dev sdj, sector 781422744 op 0x0:(READ) flags 0x80700 phys_seg 4 prio class 2
                         pkr logs --kernel --boot all --since '2026-12-28 21:59'
```

**What it leaves out:**

- What another alert already says: a disk SMART calls failing, a disk its degraded pool has lost, Btrfs errors its own counters show, Packrat's jobs, a WireGuard connection or the Pangolin tunnel. For a pool's disk Packrat waits a minute to see whether such an alert comes.
- What was in the log before you had this feature. After that, Packrat remembers how far it has read, so stopping or updating it neither misses lines nor reports them twice.
- Filesystems of a pool whose alerts are turned off.

Log lines have no fixed form: they change with the kernel, so this short list will miss things. The alerts that check pools and disks directly remain the main ones. ZFS doesn't report its errors in the kernel's log; its pool's own alert has them. To be told about a text of your own choice isn't possible yet.

## Heartbeat

When this NAS loses power or its internet connection, its own alerts can't get out. The heartbeat covers that from outside: Packrat calls a web address every 5 minutes, and the service behind it tells you when the calls stop. It's off until you set it up.

![The heartbeat, on, with its last call](images/heartbeat.png)

**Set it up:**

1. Get an address from a service that waits for calls. If you run it yourself, put it on another machine: on this NAS it would go silent too.
   - [Healthchecks](https://healthchecks.io), theirs or your own: add a check with a **period** of 5 minutes and a **grace time** of 15 minutes or more, and copy its ping URL.
   - [Uptime Kuma](https://uptime.kuma.pet): add a **Push** monitor, as [below](#uptime-kuma).
   - Anything else that takes a plain web request (GET).
2. Set up there how it reaches you. Packrat's channels play no part in it.
3. In Packrat, open **Notifications › Heartbeat**, paste the address, and press **Send one now** to see what the service answers. Then **Turn on**.

The time the service waits decides how soon you hear of it, and how many false alarms you get. A restart of the NAS takes a few minutes, so let it wait at least 15.

### Uptime Kuma

Run it outside your network, for example on a rented server: then it also notices when your home loses power or its internet connection. In Uptime Kuma, choose **Add New Monitor** and set:

| Field | Value |
|---|---|
| Monitor Type | **Push** |
| Friendly Name | the NAS, for example `vault-01` |
| Heartbeat Interval | **360** seconds |
| Retries | **2** |
| Heartbeat Retry Interval | **300** seconds |

With these, it reports the NAS as down about 16 minutes after the last call. Packrat calls every 300 seconds; an interval of 300 would leave no room for a call that comes a few seconds late, and the monitor would turn to "pending" now and then.

Turn on a notification for the monitor, save it, and copy the whole **Push URL**, with `?status=up&msg=OK&ping=` at its end. Before you paste it in Packrat:

- It has to start with the address Uptime Kuma has from outside, with `https://` if it has that. Packrat doesn't follow a redirect from `http://`.
- If a sign-in page or an address filter stands in front of Uptime Kuma, let `/api/push/` through.

**Send one now** in Packrat should turn the monitor green. To see the alarm work, stop Packrat with `sudo systemctl stop packratd`, wait about 17 minutes, and start it again with `sudo systemctl start packratd`. While it's stopped, it sends no alerts and starts no scheduled jobs.

Give each NAS a monitor of its own.

### What it proves and what it sends

**What it proves:** the NAS has power and gets out to the internet, Packrat runs, and its alert check still works. A call is made only after an alert check that finished well, so when that check hangs or fails, the calls stop too. It says nothing about pools or disks: those problems go out through your channels.

**What the service learns:** that a call came, and the public address it came from, as any website does. Packrat sends no name, no state and no alerts.

**The address is kept like a password**, since whoever has it could make the calls too. It's in `/etc/packrat/notifications.toml`, which only root can read, and the page shows only its end. **Change…** replaces it. **Turn off** ends the calls and removes the address.

**When the calls don't get through** while the NAS runs, the row turns amber and says why: no connection, a wrong address, an error at the service. After 30 minutes there's the alert **The heartbeat gets no answer** (Warning). It can still reach you through a channel on your own network. It ends when a call gets through.

```console
$ sudo pkr notify heartbeat set
The address to call (https://…):
Heartbeat on: a call every 5 minutes. Let the service wait at least 15 minutes, so a restart raises no alarm.
Called now: answered 200 in 180 ms.
$ pkr notify heartbeat
On, https://hc-ping.com/••••41c7, every 5 minutes
last call 28 Dec 14:30:04: answered 200 in 180 ms
$ sudo pkr notify heartbeat off
Heartbeat off: no more calls, and its address was removed.
```

If you have two NAS systems at different places, a [link](systems.md) between them does much the same: each raises an alert when the other hasn't answered for 10 minutes.

## Where alerts go

Pick **Where alerts go**: its table has a row per event and a column per channel. Tick where each event goes, and change its level with the menu in the Level column. By default every event goes to every channel.

![Where alerts go: each event with its level and channels](images/notifications-rules.png)

**Quiet hours** (23:00–07:00 by default, in the NAS's time zone; pick **Quiet hours** to change them): Info and Warning alerts wait until they end, then go out. Critical alerts always send at once. On the day the clocks go forward, a start or end that falls in the skipped hour counts as the moment just after it (02:15 becomes 03:15).

**Pause for 1 hour** mutes everything except Critical, for example while you swap a disk; a note across the top says until when. Muted alerts are kept in the history, not sent later. **Resume now** ends it early.

## Open alerts

Pick an open alert to see when it opened, what was sent where, and its detail, with a button to the page it's about (the job, the disk, Network). **Dismiss** takes it off the open alerts and their count once you've seen it (`pkr alerts dismiss ID`; `pkr alerts` shows an open alert's number). It stays open until its condition clears, and each channel still gets the "Resolved" message then; if the condition comes back later, that's a new alert, and it shows again. An alert [from the system's log](#from-the-systems-log) about a disk, a filesystem or memory ends when you dismiss it.

## Alert history

Every alert is kept for a year, with what was sent on each channel: ✓ sent, failed (with the error), waiting for the end of quiet hours, or muted. Pick **Alert history** for the latest; **Show older** goes further back, 200 at a time, as far as the history goes.

**A message that couldn't be sent** is tried again after 1, 5 and 15 minutes, then every hour for about a day. Retries of Info and Warning alerts wait for the end of quiet hours or a pause. Once an alert is over, only the message that it's resolved is still tried.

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

![An alert from the system's log on a phone](images/phone-alert.png)

## Not yet supported

- Discord, Apprise and the other channels the design lists (Pushover, Slack, Matrix, …).
- More than one channel of a kind (for example two email recipients' servers); one email channel can send to several addresses.
- Reminders for alerts that stay open.

## Screenshots

From the dev VM after `dev/vm/scenarios/wg-site.sh` (the connection `offsite`, connected and kept) and `dev/vm/scenarios/docs-notifications.sh --open-alert`: ntfy to a local sink that stands in for an ntfy server, email to a relay where nothing listens (so it fails), every event routed to both, quiet hours 23:00–07:00, a test on each, and `wg-quick@wg1` stopped so "WireGuard connection offsite is down" is open:

```sh
make docs-screenshots SHOTS="notifications notifications-edit phone-notifications"
```

The heartbeat: after `dev/vm/scenarios/heartbeat.sh on`, which calls a stand-in for Healthchecks inside the VM:

```sh
make docs-screenshots SHOTS="heartbeat phone-heartbeat"
```

The alerts from the system's log: after `docs-notifications.sh`, run `dev/vm/scenarios/docs-log-alerts.sh`, and two minutes later:

```sh
make docs-screenshots SHOTS="alert-disk alert-service phone-alert notifications-rules"
```
