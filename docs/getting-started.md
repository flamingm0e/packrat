# Getting started

## What you need

- A server running **AlmaLinux 10** or **Rocky Linux 10** (the first supported platform), **Debian 13**, or **Fedora 45**: see each page for what differs there. Other distributions aren't supported, including RHEL, CentOS Stream, Oracle Linux, Ubuntu and Alpine. Packrat may start on them, but it doesn't install storage tools, remote access or the reverse proxy there (**System › Storage tools** says which systems it installs them on).
- The tools for the pools you have or want (OpenZFS, mdadm, btrfs-progs, SnapRAID and mergerfs, and gdisk to partition disks), plus smartmontools for disk health, rsync and restic for sync jobs and backups, and Docker for the Docker page. Packrat uses what is installed and never replaces it. On a system you already run, they're there; on a fresh install, see [Fresh install](#fresh-install).

## Fresh install

The package (or the install script) installs Packrat only. Packrat installs Samba and NFS and starts their services when you turn them on (first-run setup's Services step, `pkr system set --start smb,nfs`, or your first share), and a few packages the first time a feature needs them (`acl`, `rsync-rrsync`, restic, `ledmon`). Everything else it runs is listed under **System › Storage tools**. On a fresh AlmaLinux 10, Debian 13 or Fedora 45 install, install those first, or let Packrat do it once it runs in managing mode: **System › Storage tools**, or `pkr system tools install …` ([below](#from-packrat)).

| Tool | Needed for | Comes from |
|---|---|---|
| OpenZFS | ZFS pools | The OpenZFS repository, built for your kernel with DKMS (needs EPEL and CRB) |
| mdadm | mdadm arrays | AlmaLinux |
| SnapRAID | SnapRAID arrays | Its GitHub release (an RPM; no EL10 package) |
| mergerfs | Pooling SnapRAID's disks into one folder | Its GitHub release (an EL10 RPM) |
| smartmontools | Disk health, temperatures, SMART self-tests | AlmaLinux |
| Docker | The Docker page | Docker's repository, plus `iptables-nft` (AlmaLinux): firewalld needs it to make Docker's network rules |
| rclone | Storage › Remotes, rclone jobs, remotes in Files | EPEL |
| btrfs-progs | Btrfs pools (the kernel module comes with AlmaLinux's `kernel-modules`, which Storage tools adds when it's missing). Rocky Linux builds its kernel without Btrfs: Storage tools shows it as **Not available** there and offers nothing to install | EPEL |
| gdisk (`sgdisk`) | Partitioning disks for Btrfs and SnapRAID pools, and clearing a disk's old partitions before any new pool | AlmaLinux (not in a minimal install) |
| xfsprogs | Formatting mdadm arrays with XFS | AlmaLinux (usually installed) |
| e2fsprogs | Formatting SnapRAID disks and ext4 arrays | AlmaLinux (usually installed) |
| attr (`setfattr`) | Adding a disk to a SnapRAID pool's mergerfs folder without a remount | AlmaLinux |
| ledmon (`ledctl`) | Blinking a disk's bay light | AlmaLinux |
| rsync | rsync jobs, rsync over SSH, copying a disk's files when it's replaced (with `rsync-rrsync`) | AlmaLinux |
| restic | Backups | EPEL |
| Borg (optional) | [Borg plans](backups.md#borg-plans); installed with the first Borg repository | EPEL |

By hand, as root (the same steps Packrat runs):

```sh
# OpenZFS (DKMS: builds the module for the running kernel, a few minutes)
dnf install -y epel-release
dnf config-manager --set-enabled crb
dnf install -y kernel-devel-$(uname -r)
dnf install -y https://zfsonlinux.org/epel/zfs-release-2-8.el10.noarch.rpm
dnf install -y zfs
modprobe zfs

# mdadm, disk tools, smartmontools, the disk bay light and rsync
dnf install -y mdadm gdisk xfsprogs e2fsprogs attr smartmontools ledmon rsync rsync-rrsync

# SnapRAID and mergerfs
dnf install -y https://github.com/amadvance/snapraid/releases/download/v15.2/snapraid-15.2-1.x86_64.rpm
dnf install -y fuse3 https://github.com/trapexit/mergerfs/releases/download/2.42.0/mergerfs-2.42.0-1.el10.x86_64.rpm

# btrfs-progs and restic (EPEL), for Btrfs pools and backups, and the
# running kernel's modules (Btrfs's module is in kernel-modules)
dnf install -y btrfs-progs restic kernel-modules-$(uname -r)

# Docker (iptables-nft first: firewalld makes Docker's network rules with it).
# iptables-nft brings the newest kernel's kernel-modules and kernel-modules-extra
# (Docker's netfilter modules); every other installed kernel needs them too, or
# Docker won't start if the NAS boots it (the kernel guard may): see rpm -q kernel-modules-core
dnf install -y iptables-nft
dnf install -y kernel-modules-<older-kernel> kernel-modules-extra-<older-kernel>
systemctl try-restart firewalld
dnf config-manager --add-repo https://download.docker.com/linux/rhel/docker-ce.repo
dnf install -y docker-ce docker-ce-cli containerd.io docker-compose-plugin
systemctl enable --now docker
```

Install only what you'll use: a NAS with ZFS pools alone needs OpenZFS and smartmontools.

#### Debian 13

On Debian most tools come from Debian. OpenZFS is in Debian's **contrib** component, which a default install leaves off: Storage tools adds it in its own file, `/etc/apt/sources.list.d/packrat-contrib.sources` (contrib only; your sources stay as they are). SnapRAID and mergerfs come from their upstream `.deb`s at the versions Packrat is tested with, because Debian's own are older (SnapRAID 12.4, mergerfs 2.40). Docker is Docker CE from Docker's repository, as on AlmaLinux: Packrat downloads Docker's signing key to `/etc/apt/keyrings/docker.asc` and adds `/etc/apt/sources.list.d/docker.sources`, unless your sources already use download.docker.com.

OpenZFS is built for each kernel with DKMS, which needs that kernel's headers. Besides the running kernel's headers, Packrat installs the headers **metapackage** for its flavor (`linux-headers-amd64`, or `linux-headers-cloud-amd64` on a cloud kernel), so every new kernel brings its own headers and DKMS builds ZFS for it when it's installed. Without the metapackage a new kernel never gets a ZFS module, and the [kernel guard](kernel-guard.md#debian) keeps the old kernel for good. Storage tools shows OpenZFS as **Incomplete** when it's missing (as on systems where an earlier Packrat installed OpenZFS); install OpenZFS again to add it.

By hand, as root (the same steps Packrat runs):

```sh
apt-get update

# curl and the CA certificates, for the downloads below (a minimal Debian has neither)
apt-get install -y curl ca-certificates

# OpenZFS (contrib; DKMS builds the module for the running kernel, a few minutes)
apt-get install -y linux-headers-$(uname -r) linux-headers-amd64   # the metapackage: new kernels get their headers
apt-get install -y zfs-dkms zfsutils-linux
modprobe zfs

# mdadm, disk tools, smartmontools, the disk bay light, rsync, Btrfs, restic and rclone
apt-get install -y mdadm gdisk xfsprogs e2fsprogs attr smartmontools ledmon rsync btrfs-progs restic rclone

# SnapRAID and mergerfs (apt can't install from a URL: download first)
curl -fsSLO https://github.com/amadvance/snapraid/releases/download/v15.2/snapraid_15.2-1_amd64.deb
curl -fsSLO https://github.com/trapexit/mergerfs/releases/download/2.42.0/mergerfs_2.42.0.debian-trixie_amd64.deb
apt-get install -y ./snapraid_15.2-1_amd64.deb ./mergerfs_2.42.0.debian-trixie_amd64.deb

# Docker CE (Docker's repository and signing key)
curl -fsSL --create-dirs -o /etc/apt/keyrings/docker.asc https://download.docker.com/linux/debian/gpg
cat >/etc/apt/sources.list.d/docker.sources <<EOF
Types: deb
URIs: https://download.docker.com/linux/debian
Suites: trixie
Components: stable
Architectures: amd64
Signed-By: /etc/apt/keyrings/docker.asc
EOF
apt-get update
apt-get install -y docker-ce docker-ce-cli containerd.io docker-compose-plugin
systemctl enable --now docker
```

From Packrat, the review shows the apt steps. When curl isn't installed, Packrat installs it (with ca-certificates) before the first download, and the review says so.

```console
$ sudo pkr system tools install ledmon,restic,rclone --yes --wait
Install storage tools

What Packrat will run:
  apt-get update
  env DEBIAN_FRONTEND=noninteractive apt-get install -y ledmon
  systemctl disable openipmi
  env DEBIAN_FRONTEND=noninteractive apt-get install -y restic
  env DEBIAN_FRONTEND=noninteractive apt-get install -y rclone
…
  16:10:13  running · ledmon (ledctl): refresh the package lists
  16:10:23  running · ledmon (ledctl): install ledmon
  16:10:41  running · ledmon (ledctl): turn the openipmi service off
  16:10:43  running · restic: install restic
  16:11:03  running · rclone: install rclone
  16:11:23  done · All steps done
```

Debian's ledmon brings the `openipmi` package, whose service talks to a server board's management chip (a BMC). On a system without one the service fails at every boot, and `systemctl is-system-running` says `degraded`. Packrat turns it off after installing ledmon when the system has no BMC and didn't have `openipmi` already; ledmon works without it. If you installed ledmon by hand, or with Packrat v1.7.12 or earlier, turn it off yourself (not on a server with a BMC):

```sh
systemctl disable openipmi
systemctl reset-failed openipmi   # only if it has failed since the last boot
```

#### Rocky Linux 10

Rocky Linux works like AlmaLinux, with the same steps, except:

- **No Btrfs.** Rocky builds its kernel without the Btrfs module, so Storage tools shows btrfs-progs as **Not available** and installs everything else; the pool builder doesn't offer Btrfs.
- **Docker on every kernel.** Rocky's cloud and minimal images ship a kernel with only `kernel-modules-core`. Installing Docker adds `kernel-modules` and `kernel-modules-extra` (where `xt_MASQUERADE` and `br_netfilter` are) for each installed kernel, so Docker also starts on an older kernel the [kernel guard](kernel-guard.md) boots. A Docker installed before this shows as **Incomplete** in Storage tools until you install it again.
- Rocky's default firewall zone allows Cockpit (port 9090). Packrat leaves it as it is.

#### Fedora 45

**Update Fedora first** (`sudo dnf upgrade --refresh`, then restart). Installing the tools brings in the newest libraries, and OpenZFS the newest kernel, next to the old ones; on a system that isn't up to date, Fedora's dracut can then fail without a word (its `zstd` and `libzstd` no longer match), and a kernel installed then has no initramfs and can't boot. Storage tools' review warns when updates are waiting, and the [kernel guard](kernel-guard.md) never keeps a kernel without an initramfs as the boot default.

Fedora works like AlmaLinux, with dnf (dnf5), but without EPEL or CRB: restic, rclone, btrfs-progs and `rsync-rrsync` are in Fedora's own repositories, and Btrfs is in Fedora's kernel (its root filesystem is Btrfs). OpenZFS comes from its repository for Fedora (`zfs-release-3-2.fc45`), built with DKMS. mergerfs isn't in Fedora: Packrat installs its upstream Fedora RPM, and upstream builds come after each Fedora release, so a Fedora newer than the newest one with an RPM (Fedora 44 for mergerfs 2.42.0) gets that one's; it installs and runs the same. Docker CE comes from Docker's Fedora repository.

By hand, as root (the same steps Packrat runs):

```sh
# OpenZFS (DKMS: builds the module for the running kernel, a few minutes)
dnf install -y kernel-devel-$(uname -r)
dnf install -y https://zfsonlinux.org/fedora/zfs-release-3-2$(rpm --eval '%{dist}').noarch.rpm
dnf install -y zfs
modprobe zfs

# mdadm, disk tools, smartmontools, the disk bay light, rsync, Btrfs, restic and rclone
dnf install -y mdadm gdisk xfsprogs e2fsprogs attr smartmontools ledmon rsync rsync-rrsync btrfs-progs restic rclone

# SnapRAID and mergerfs
dnf install -y https://github.com/amadvance/snapraid/releases/download/v15.2/snapraid-15.2-1.x86_64.rpm
dnf install -y fuse3 https://github.com/trapexit/mergerfs/releases/download/2.42.0/mergerfs-2.42.0-1.fc44.x86_64.rpm

# Docker CE (dnf5's config-manager syntax)
dnf install -y iptables-nft
dnf config-manager addrepo --overwrite --from-repofile=https://download.docker.com/linux/fedora/docker-ce.repo
dnf install -y docker-ce docker-ce-cli containerd.io docker-compose-plugin
systemctl enable --now docker
```

**OpenZFS and new kernels.** OpenZFS's Fedora package says which kernels it supports: it conflicts with newer ones (`rpm -q --conflicts zfs-dkms` shows `kernel-uname-r > 7.3.999` for OpenZFS 2.4.5). Fedora ships new kernels before OpenZFS supports them, so a system update skips such a kernel ("Skipping packages with conflicts") and installs the rest; it installs once an OpenZFS update supports it. Packrat lists it **held back** instead of as an update ([System updates](updates.md#fedora)).

The root filesystem's own Btrfs (Fedora's default) is never shown as a pool: Packrat doesn't offer to adopt, import or destroy it.

### From Packrat

![System › Storage tools picked: ledmon and restic missing (the installed tools folded away), Select all missing, reviewed](images/system-tools.png)

Once Packrat runs in managing mode, **System › Storage tools** lists the tools that need something: missing ones, ones with a newer release to offer, and ZFS while its Secure Boot key waits to be enrolled. Tools that are installed and fine fold away under **Show N installed tools** (folded again each time the page opens). Tick the missing ones (or **Select all missing**), review the commands, and **Install**: it runs as a job ([Jobs](jobs.md) page), and never at the same time as a system update. Creating a pool, or adding or replacing a disk, when a tool it needs is missing stops before anything changes and names what to install. `pkr system tools install all` installs every missing tool.

```console
$ pkr system tools
TOOL             FOR                                                                                                        STATE
OpenZFS          ZFS pools                                                                                                  installed · zfs-2.2.12-1
mdadm            mdadm arrays                                                                                               installed
btrfs-progs      Btrfs pools                                                                                                installed · btrfs-progs v6.12
SnapRAID         SnapRAID arrays (with mergerfs)                                                                            installed · SnapRAID CLI v15.2 by Andrea Mazzoleni, https://www.snapraid.it
mergerfs         pooling SnapRAID's disks into one folder                                                                   installed · mergerfs v2.42.0
gdisk (sgdisk)   partitioning disks for Btrfs and SnapRAID pools, and clearing a disk's old partitions before any new pool  missing · pkr system tools install gdisk
xfsprogs         formatting mdadm arrays with XFS                                                                           installed · mkfs.xfs version 6.16.0
e2fsprogs        formatting SnapRAID disks and ext4 arrays                                                                  installed
attr (setfattr)  adding a disk to a SnapRAID pool's mergerfs folder without a remount                                       installed · setfattr 2.6.0
smartmontools    disk health, temperatures and SMART self-tests                                                             missing · pkr system tools install smart
ledmon (ledctl)  blinking a disk's bay light to find it                                                                     installed · Intel(R) Enclosure LED Control Application 1.1.0
rsync            rsync jobs, rsync over SSH, and copying a disk's files when it's replaced                                  installed · rsync  version 3.5.0-g9839f3d2  protocol version 32
restic           Backups (restic repositories)                                                                              installed · restic 0.19.1 compiled with go1.26.5 (Red Hat 1.26.5-1.el10) on linux/amd64
rclone           Storage › Remotes, rclone jobs and remotes in Files                                                        installed · rclone v1.75.2
Docker           the Docker page (Compose stacks)                                                                           installed · Docker version 29.10.1, build c48360f

$ pkr system tools install smart --yes --wait
…
Started job 28. Follow it with: pkr job show 28
  03:51:20  waiting
  03:51:25  running · smartmontools: install smartmontools
  03:51:55  done · All steps done
```

Packages from the OpenZFS and Docker repositories are checked against those repositories' signing keys; the SnapRAID and mergerfs RPMs (not signed by their authors) come over HTTPS from their GitHub releases, by default at the versions Packrat is tested with: SnapRAID 15.2 and mergerfs 2.42.0. When upstream has a newer release, Storage tools says so ("Upstream has 2.43.0 (Packrat is tested with 2.42.0)") and offers **Install 2.43.0 (untested)**, which also upgrades an installed copy; from a terminal, `pkr system tools install mergerfs --latest`. Until then the row on the System page says "mergerfs 2.43.0 available". Once you've installed it, it counts as installed like any other tool, and Packrat doesn't mention it again. A new release can change what Packrat reads from these tools: if something stops working, **Show … installed tools** has **Go back to 2.42.0** beside a copy newer than the tested version (a reviewed `dnf downgrade` to the tested release); from a terminal, `pkr system tools install mergerfs --tested`. Packrat asks GitHub for the newest releases at most twice a day. On Debian the same goes for the upstream `.deb`s: going back is a reviewed `apt-get install --allow-downgrades`.

For an upgrade that needs a parity rewrite, Packrat must be able to verify the managed array and its recorded disk UUIDs. It reserves the array and package manager together. If a mount check or the removal guard fails, inspect the job log and array before continuing. The intermediate version can remain installed.

Older SnapRAID 12.x keeps working with Packrat. But SnapRAID 15 can't read the content file SnapRAID 13 or older wrote, so upgrading an array from it takes a step in between, and Packrat does it in the same job: it installs SnapRAID 14.10, runs one sync with it (which rewrites the content file and updates parity: it can take hours), then installs the tested version. The review says so before anything runs. Debian's own SnapRAID 12.4 doesn't print its version (`snapraid vnone`), so Packrat reads it from the package. On the Debian dev VM, with an array made by Debian's SnapRAID 12.4:

```console
$ sudo pkr system tools install snapraid --latest --yes --wait
Install storage tools

What Packrat will run:
  apt-get update
  curl -fsSL --proto =https --create-dirs -o /var/lib/packrat/tools/snapraid_14.10-1_amd64.deb https://github.com/amadvance/snapraid/releases/download/v14.10/snapraid_14.10-1_amd64.deb
  env DEBIAN_FRONTEND=noninteractive apt-get install -y /var/lib/packrat/tools/snapraid_14.10-1_amd64.deb
  snapraid -c /etc/snapraid.conf diff
  snapraid -c /etc/snapraid.conf --gui --log ">&1" sync   (only if no data disk is missing and at most 50 files were removed)
  curl -fsSL --proto =https --create-dirs -o /var/lib/packrat/tools/snapraid_15.2-1_amd64.deb https://github.com/amadvance/snapraid/releases/download/v15.2/snapraid_15.2-1_amd64.deb
  env DEBIAN_FRONTEND=noninteractive apt-get install -y /var/lib/packrat/tools/snapraid_15.2-1_amd64.deb

Warning: SnapRAID 12.4 wrote this array's content file in a format SnapRAID 15.2 can't read. Packrat first installs SnapRAID 14.10 and runs a sync with it (/etc/snapraid.conf), which rewrites the content file, then installs the new version. The sync reads every changed file and updates parity: it can take hours, and the job waits for it.
…
  …  running · Checking what changed
  …  running · Syncing
  16:14:35  running · SnapRAID: download snapraid_15.2-1_amd64.deb
  16:14:55  running · SnapRAID: install /var/lib/packrat/tools/snapraid_15.2-1_amd64.deb
  16:15:15  done · All steps done
```

### ZFS and Secure Boot

With Secure Boot on, the kernel only loads modules signed by a key it trusts. DKMS builds the ZFS module and signs it with its own key (`/var/lib/dkms/mok.pub`), which the firmware doesn't know until it's enrolled as a Machine Owner Key. Until then ZFS can't load: Storage tools shows ZFS as installed with **Enroll the key…** beside it (`pkr system tools` says **installed, can't load (Secure Boot)**), the Storage page says why, and Packrat stops asking for ZFS (each try would make the kernel log "Loading of module with unavailable key is rejected" on the console).

On a system that has Secure Boot on before ZFS is installed (a new system built from scratch), Storage tools says so before you install anything: ZFS still installs with the other tools (**Select all missing** included), but the install doesn't try to load its module, which the kernel would refuse, failing the whole job. Once it's installed, **Enroll the key…** appears under ZFS.

Two ways out:

- **Enroll the key.** In Storage tools, press **Enroll the key…** under ZFS (or run `sudo pkr system tools enroll-key`), and set a one-time password: 8 to 64 plain characters, since you type it again before any keyboard layout is loaded. Packrat queues the key (`mokutil --import`, with the password's hash; the password itself is never stored or shown). Then restart the NAS with a screen and keyboard (or its remote console): a blue **MOK Manager** screen appears before the system starts; press a key, choose **Enroll MOK**, **Continue**, **Yes**, type the password, and reboot. From then on ZFS loads, and so does every ZFS module DKMS builds later (it keeps the same key).
- **Turn Secure Boot off** in the firmware setup. Then any module loads.

Packrat can't do the console step or change the firmware: that's Secure Boot's point.

```console
$ sudo pkr system tools enroll-key
Enroll the ZFS module's signing key (Secure Boot)

What Packrat will run:
  mokutil --generate-hash   (the one-time password on its input, never on a command line)
  ~ /run/packrat/mok.hash   (its hash, root only; emptied right after)
  mokutil --import /var/lib/dkms/mok.pub --hash-file /run/packrat/mok.hash

Note: This queues DKMS's signing key (/var/lib/dkms/mok.pub): the key the ZFS module was signed with when DKMS built it. Secure Boot only lets it in once someone confirms it at the console at the next boot, with the one-time password.

Then, at the console:
  1. Restart the NAS, with a keyboard and screen attached (or its remote console).
  2. A blue MOK Manager screen appears before the system starts: press a key within 10 seconds.
  3. Choose Enroll MOK, then Continue, then Yes.
  4. Type the one-time password you set here (the keyboard is US layout), then choose Reboot.
  5. After that boot the kernel loads ZFS, and Packrat shows the pools again.

One-time password (8-64 characters, typed again at the console):
Repeat it:
  ok   $ mokutil --generate-hash
  ok   ~ /run/packrat/mok.hash
  ok   $ mokutil --import /var/lib/dkms/mok.pub --hash-file /run/packrat/mok.hash

Queued. Now restart the NAS and confirm the key at the console (steps above).
```

## Install

Packrat comes as an `.rpm` (AlmaLinux and Rocky 10, Fedora 45) and a `.deb` (Debian 13), on the [download page](https://packrat.jmf.tech/download/), with the files of every release on the [releases page](https://packrat.jmf.tech/releases/). Download the one for your system onto the NAS (the download page has the `curl` command for the newest release) and install it with the package manager.

### AlmaLinux and Rocky 10 (dnf)

```console
$ sudo dnf install ./packrat-1.1.2-1.x86_64.rpm
…
  Running scriptlet: packrat-1.1.2-1.x86_64                                1/1
Created symlink '/etc/systemd/system/multi-user.target.wants/packratd.service' → '/usr/lib/systemd/system/packratd.service'.

Packrat is running, read-only until you switch it to managing.
  Open https://vault-dev.local:8484 and accept the certificate.
  First-run setup asks for a code:  sudo pkr setup code
  Status:                           sudo pkr status

Installed:
  packrat-1.1.2-1.x86_64

Complete!
```

### Fedora 45 (dnf)

```sh
sudo dnf install ./packrat-1.1.2-1.x86_64.rpm
```

The same `.rpm` as for AlmaLinux. On Fedora, Packrat installs the storage tools and updates with dnf5, without EPEL ([Fedora 45](#fedora-45) above), and keeps a kernel with ZFS booting through grubby, as on AlmaLinux ([Kernel and ZFS guard](kernel-guard.md#fedora)).

### Debian 13 (apt)

```sh
sudo apt install ./packrat_1.1.2-1_amd64.deb
```

On Debian, Packrat installs the storage tools and system updates with apt, works with firewalld or ufw, moves the network to NetworkManager once ([Network](network.md#debian-moving-to-networkmanager)), and keeps a kernel with ZFS booting through GRUB ([Kernel and ZFS guard](kernel-guard.md#debian)). Each page says what differs on Debian.

### What the package does

It installs `/usr/bin/packratd` and `/usr/bin/pkr`, the `packratd` systemd service and a `packrat` group (members may use `pkr` without sudo). A first install enables and starts the service and, when firewalld or ufw runs, opens the web UI's port 8484/tcp (in firewalld's default zone), unless a rule allows it already; it records what it opened in `/var/lib/packrat/package-firewall`, and removing the package closes only that. Packrat starts **read-only**, as every fresh install does: it shows what it finds, sends alerts and shows plans, but changes nothing until you switch it to managing (first-run setup ends with that choice; see [Read-only mode](read-only-mode.md)).

Warning: the `packrat` group is as powerful as root. `pkr` talks to packratd over its local socket, `/run/packrat/packratd.sock`, which trusts whoever can open it, with no login and no two-factor code: a member can switch Packrat to managing, create and destroy pools, change users, shares and the network, and install updates. Add only people you'd give `sudo`.

Packrat releases then install from **System › Packrat** (or `pkr update install packrat`), which installs the release's package with dnf or apt: see [Packrat releases](updates.md#packrat-releases). An upgrade you install yourself with `dnf install` or `apt install` works too; it restarts packratd.

### Remove it

```sh
sudo dnf remove packrat          # AlmaLinux, Rocky
sudo apt remove packrat          # Debian
```

Removing stops and disables packratd, closes port 8484/tcp where the install opened it (only the rules it added, in the zone it added them to; a rule you had before stays), and keeps your settings (`/etc/packrat`) and history (`/var/lib/packrat`). On Debian, `sudo apt purge packrat` deletes them too. Your pools, shares and their data are never touched.

### With the install script (development)

From the Packrat repository on your workstation, the install script copies a build to the NAS. It builds nothing itself: build first, then point it at the NAS (it needs SSH as root):

```sh
make build-linux                       # builds bin/linux-amd64/packratd and pkr
dev/nas/install.sh root@nas            # install, or update an earlier install
```

It installs `/usr/local/bin/packratd` and `pkr` (use it on a system without the package), a systemd service and a `packrat` group (members may use `pkr` without sudo), and starts it with **`-read-only`**: Packrat shows what it finds, sends alerts and shows plans, but changes nothing, and can't be switched to managing until the service is started without that flag (see [Read-only mode](read-only-mode.md)). It refuses to replace a packratd that runs without `-read-only`.

```console
$ dev/nas/install.sh root@nas
==> checking root@nas
    AlmaLinux 10.3 (Mauve Lion), kernel 6.12.0-264.22.1.el10_3.x86_64
==> installing (forced read-only)

    vault-dev.local · Packrat 74a54d5
    …
    Mode         read-only
    Web UI       https://vault-dev.local:8484
    Certificate  SHA-256 9A:87:7D:…

==> done. Packrat runs read-only on nas and can't be switched to managing.
    Next:
      1. Open https://nas:8484 (accept the certificate; its fingerprint is in pkr status above)
      2. First-run setup asks for this code:  ssh root@nas pkr setup code
      …
```

#### Let Packrat manage the NAS

Once you've checked what Packrat sees, install it again with `--allow-managing`. It asks the machine for its name and has you type it (short or full, any case; the address you gave works too), so you know you're pointed at the right box. Then it installs the service without `-read-only`. Packrat still starts read-only; it manages only after you switch it with `pkr mode manage` (typing MANAGE), the banner in the web UI, or the end of first-run setup. The same option updates an install that already allows managing (without it, the script refuses to replace one).

```console
$ dev/nas/install.sh root@192.168.1.20 --allow-managing
--allow-managing installs Packrat on nas.lan (192.168.1.20) WITHOUT the read-only lock.
…
Type its host name (nas) to go on: nas
==> checking root@nas
==> installing (managing allowed; starts read-only)
…
==> done. Packrat runs on nas with managing allowed. A fresh install starts read-only:
    see the mode with: ssh root@nas pkr mode   switch with: ssh -t root@nas pkr mode manage
```

To remove it: `dev/nas/install.sh root@nas --uninstall` (add `--purge` to also delete `/etc/packrat` and `/var/lib/packrat`).

## Create the admin account

Open the web UI (next section). On a fresh install it starts [first-run setup](setup.md), which asks for a one-time code that only the NAS shows, so nobody else on your network can claim it:

```sh
sudo pkr setup code
```

Setup then creates the admin account and walks you through the hostname, time zone, storage, services and alerts.

Prefer the terminal? Create the admin account on the NAS itself, over the local socket, and the web UI skips the wizard:

```sh
sudo pkr admin init
```

`pkr` asks for a username (default `admin`) and a password of at least 8 characters. To turn on two-factor login with an authenticator app:

```sh
sudo pkr admin totp enable
```

It prints a secret and an `otpauth://` link for your app, then asks for a code to confirm.

## Open the web UI

Packrat serves the web UI and API over HTTPS on port **8484**, on every network interface, so you can reach it from anywhere on your LAN:

```
https://<your-nas>:8484
```

When firewalld runs, the install script opens 8484/tcp in its default zone (`firewall-cmd --permanent --add-port=8484/tcp`) unless it's open already, and records what it added in `/var/lib/packrat/package-firewall`; `--uninstall` closes just that again, so a rule you had before stays. With another firewall, open 8484/tcp yourself.

Packrat makes its own certificate on first start, so your browser warns about it once. Before you accept it, check that the fingerprint matches what the NAS reports:

```sh
pkr status
```

```
vault-dev.local · Packrat fcdae92
OS           AlmaLinux 10.3 (Mauve Lion) (el, supported)
Kernel       6.12.0-264.22.1.el10_3.x86_64
Uptime       0h 13m
Mode         read-only
Web UI       https://vault-dev.local:8484
Certificate  SHA-256 9A:87:7D:77:E7:57:F1:B8:CB:9C:11:C8:90:07:8B:2F:56:09:6E:A9:CE:DA:E2:22:BF:16:54:66:E0:8F:2F:38
```

The login page shows the same fingerprint at the bottom. Plain `http://` on port 8484 redirects to HTTPS.

![The login page](images/login.png)

## Next steps

1. Go through [first-run setup](setup.md), or skip it.
2. Look around: the [Overview](web-ui.md#overview) and [Storage](web-ui.md#storage) pages show every disk and pool Packrat found.
3. Check that Packrat sees your system correctly while it is still read-only.
4. When you are happy, [switch to managing](read-only-mode.md#switching-to-managing) and [adopt or import your pools](import-and-adopt.md).
