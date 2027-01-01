# System monitor

The **System monitor** shows what the CPU, memory, GPU, disks and network are doing, and what's using them. It's btop's view, drawn by Packrat, with what only Packrat knows: which pool, job, share or container is behind the load. Open it from the Overview: the **CPU** and **Memory** tiles open a panel in place, and **Open the system monitor →** in that panel opens the full page (`/monitor`). From a terminal: [`pkr top`](cli.md#pkr-top).

It's read-only: it reads `/proc` and `/sys` and runs nothing. It works the same in read-only and managing mode.

When you switch to another browser tab, the monitor and Overview pause their chart requests. They refresh when you return. The NAS keeps collecting samples, and `pkr top` continues to work independently.

![The system monitor](images/monitor.png)

## What it shows

- **CPU:** the share of all threads in use, split into **user**, **system** and **iowait** (waiting for disks; not real work), over time; the load average, temperature and clock speed where the hardware reports them. **Live** updates every 2 seconds and shows the last 4 minutes; **1 h**, **24 h** and **7 d** show minute averages (kept 7 days, also across restarts). The temperature is also on Overview's CPU tile and the desktop's CPU widget.
- **Per thread:** each hardware thread's use. Threads above 60% are drawn in the second chart color.
- **Memory:** apps, the **ZFS ARC** (ZFS's read cache, which gives memory back when apps need it), the page cache and free memory; swap and the ARC hit rate.
- **Disks and network:** read and write speed per pool (its disks added up) and for the system disk, with how busy the busiest disk is; the network interfaces, with their link speed.
- **GPU:** how busy each Intel or AMD GPU is, with a bar per engine (3D, compute, video, copy), its temperature where the driver reports it, and the memory in use on a card that has its own. The figure is the busiest engine, since the engines work side by side: a transcode shows on **Video** while **3D** stays idle. The list below gets a **GPU** column, so a container that transcodes, such as Jellyfin or Plex, shows how much of the GPU it takes. Without a GPU Packrat can read, neither is there.
- **What's using it:** processes grouped by what they are, so the list reads like your NAS rather than like `ps`:

  | Group | Example | Links to |
  |---|---|---|
  | A Packrat job | `snapraid` · Packrat job 41 | Jobs |
  | A container | `jellyfin` · Container · stack media | Docker, that stack |
  | A service | `smbd` · SMB, `sshd` · SSH, `mount.mergerfs` · mergerfs pool | Shares, Network, Storage |
  | ZFS kernel threads | ZFS (kernel), with the ARC as its memory | Storage |
  | Logins | your SSH sessions | Network |

  Untick **Group by service, container and job** to see single processes with their PIDs. Sort by CPU or memory.

  With grouping off, tick **As a tree** to see every process under the one that started it, the busiest branch first. ▾ folds a process: its row then shows the total of everything under it, and how many processes that is. The kernel's own threads (`kthreadd`) start folded.

  ![Processes as a tree](images/monitor-tree.png)

When iowait is high, a line above the charts says which pool's disks are busy and which job is using them, for example: "iowait is 17%: the CPU is mostly waiting for disks, not busy. mediaPool's disks are 77% busy."

Packrat shows processes but doesn't stop them: stop a container on the [Docker](docker.md) page, a job on the [Jobs](jobs.md) page.

## On the Overview

![The CPU panel on the Overview](images/overview-cpu.png)

The **CPU** tile shows the CPU in use now, split into user, system and iowait. Press it to open the panel: the last minutes as a chart, every thread, the five biggest users, and the link to the full page.

The **Memory** tile shows the memory apps use, with a bar split into apps, ZFS ARC and page cache. Its panel shows them and free memory over the last 15 minutes, how much memory apps could still get (free memory plus the caches they can take back), the ARC hit rate (reads served from memory), swap, and the five biggest users of memory.

![The memory panel on the Overview](images/overview-memory.png)

The ZFS ARC is a read cache: ZFS gives its memory back when apps need it, so a large ARC doesn't mean the NAS is out of memory. Watch **apps** and **swap** instead.

The **Network** tile's ▾ opens the network panel: download and upload over the last 30 minutes on the port with the default route (with the peak), every port's rate now and its share of the link speed, and **Connected now**: the SMB, NFS and SSH clients by address, with the machine's name where it says one (SMB, NFSv4), the users, and the SMB shares in use.

![The network panel on the Overview](images/overview-network.png)

Packrat reads the clients from the established connections (`ss`), Samba (`smbstatus`), the NFS server's client list and logind's sessions, all without changing anything. It doesn't show traffic per client: Linux can't measure that cheaply. NFSv3 clients show by address only, and so do SFTP and rsync sessions that don't open a login session. From a terminal: [`pkr net clients`](cli.md#pkr-net).

## On a phone

![The system monitor on a phone](images/phone-monitor.png)

The same page, in one column; the list shows name, what it is and CPU.

## From a terminal

```console
$ pkr top
CPU 5%  (user 3% · system 2% · iowait 0%)  load 0.55 1.51 1.01 on 4 threads
    Intel(R) Core(TM) Ultra 7 165U
    T0   3%  T1   1%  T2  12%  T3   3%
Memory 4.8 GiB of 5.8 GiB: apps 554 MiB · ZFS ARC 2.0 GiB · cache 2.2 GiB · free 1.0 GiB · swap - of -

                     READ/DOWN  WRITE/UP  BUSY
NASPool (4 disks)    0          0         0%
mediaPool (9 disks)  0          0         0%
vda (system)         0          18 KiB/s  1%
eth0                 2 KiB/s    3 KiB/s   0%

NAME                  WHAT IT IS                PROCS  CPU   MEMORY       DISK
…
```

`--processes` lists single processes; `--tree` lists every process under the one that started it, with the kernel's threads as one line; `--range 1h` (or `24h`, `7d`) adds the average and highest CPU over that time; `--json` gives everything the page shows.

## Not yet supported

- NVIDIA GPUs: NVIDIA's driver doesn't share its figures the way Intel's and AMD's do.
- GPU history: the GPU shows its use now, not over 1 h, 24 h or 7 d.
- Per-disk temperatures over time (the Disk page shows the current one), and per-container network traffic.
- Stopping or signaling processes from Packrat (by design: use the Docker and Jobs pages, or a terminal).
