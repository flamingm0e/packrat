# Roadmap

What Packrat does is in the [user guide](https://packrat.jmf.tech/docs/latest/), and what changed in each version on the [releases page](https://packrat.jmf.tech/releases/). This page is about direction. It isn't a promise, and has no dates.

## Done

- **Storage:** detect, adopt, import, create, grow, repair and maintain ZFS, mdadm, SnapRAID with mergerfs, and Btrfs pools, and let idle SATA disks sleep
- **Sharing:** SMB, NFS, SFTP, rsync, WebDAV and Time Machine, with users, groups and quotas
- **Backups:** snapshots, ZFS replication, restic and Borg repositories and restores, Packrat's own settings, and a 3-2-1 check
- **Apps:** Docker Compose stacks, with updates, going back, and backups of their data
- **Network:** interfaces with rollback, firewall, a reverse proxy that can ask for a sign-in first, WireGuard, Tailscale, ZeroTier, NetBird and Pangolin
- **System:** updates, a kernel and ZFS guard, notifications, monitoring, the system's logs and alerts from them, a heartbeat to an outside service, several NAS systems in one place
- **Distributions:** AlmaLinux 10, Rocky Linux 10, Fedora 45 and Debian 13

## May come later

- Discord and Apprise notifications
- iSCSI
- Shares as S3 buckets
- Syncthing folders among the sync jobs
- Push notifications from the installed web app

## Not planned for now

- UPS support: there's no hardware to test it with
- Virtual machines, clustering, or a directory server
- Btrfs RAID5/6
- Other distributions, Ubuntu and RHEL included
- An installer image

An [issue](https://github.com/flamingm0e/packrat/issues) that explains what you need can change this list.
