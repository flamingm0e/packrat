# System logs

**System › Logs** shows what the system and its services wrote to their log, the systemd journal: the kernel, Samba, NFS, Docker, SSH, Packrat itself. Open it when a service won't start, a disk acts up, or the NAS restarted and you want to know why. From a terminal: [`pkr logs`](cli.md#pkr-logs).

It only reads, so it works the same in read-only and managing mode.

![System › Logs with an error from the kernel open, naming the disk, its bay and its pool](images/system-logs.png)

## Who sees them

Logs can hold names, addresses and file names, so only admins see them. A [linked system](systems.md) shows its logs over a link with full control, and refuses them over a watch-only one. Share users never see them.

## Finding a line

The newest line is at the top; **Show older** goes further back. Times are in the NAS's time zone. The page starts with warnings and errors since the last start:

- **Level:** **Errors**, **Warnings and errors**, or **Everything**.
- **Service:** one service's lines, with what systemd says about it (started, stopped, failed) and those of its programs that something else ran, such as cron; a program that isn't a service, such as `sudo`; or **Kernel**, where disk and controller trouble shows up.
- **Time:** since the last start, before it (what led up to a crash), the last hour, the last 24 hours, or **From, to…**.
- **Find text:** only lines with that text in the message or in the program's name, upper or lower case. In a big log this can take several seconds; the page says so, and **Stop** ends the search.

The page's address keeps the filters, so you can bookmark a view.

Pick a line for its details. When the kernel names a disk that's in the NAS now, the line also shows its bay and pool, with **Open the disk**. That's only for lines since the last start, because names such as `sda` can go to another disk after a restart. **Lines around it** shows everything written in the minute before and after, from every service, which is often where the cause is.

**Follow** adds new lines at the top as they're written, every 2 seconds, until you pick **Pause**.

On a phone, the message sits under the time, level and service:

![System › Logs on a phone](images/phone-logs.png)

Other pages link straight to the right lines: **Docker**, a share on **Shares** (Samba's or the NFS server's log), Tailscale, ZeroTier, NetBird and the reverse proxy on **Network**, and a disk's page (what the kernel wrote about it).

## Downloading

**Download…** saves every line the filters match as a text file, oldest first: at most the newest 50,000 lines or 20 MB. Look through the file before you share it.

## Keeping logs across restarts

Some systems, AlmaLinux among them, keep the log in memory only: after a restart or a crash it's gone, with whatever would have explained it. The page then says **These logs are lost at every restart**. Debian keeps them.

![These logs are lost at every restart, and the plan to keep them](images/system-logs-lost.png)

**Keep logs across restarts…** shows the plan, and **Keep logs** carries it out (in managing mode). It makes the folder `/var/log/journal`; from then on the log is written there, on the system disk. Nothing restarts, and the log so far is kept too. The log takes at most a tenth of the system disk and never more than 4 GB; the oldest lines go first.

If the settings of systemd's log say to keep it in memory (`Storage=volatile` in `journald.conf`), somebody chose that. Packrat names the file and leaves it alone.

## Alerts from the log

Packrat reads what's new in the log once a minute and tells you about four things: disk errors, filesystem errors, programs ended because memory ran out, and services that fail. The alert shows its lines, and **Open the log** shows everything written around that moment. See [From the system's log](notifications.md#from-the-systems-log).

## Other logs

- What a job did: [Jobs](jobs.md).
- What a container or a stack writes: [Docker](docker.md).
