# Dev VM (libvirt)

A disposable AlmaLinux 10 VM that copies the reference NAS layout at a tiny scale, and a Debian 13 one with the same disks (`DISTRO=debian`, below). **All storage-changing commands run here, never on real disks** (see `AGENTS.md`).

## What you get

| Real NAS | Dev VM |
|---|---|
| AlmaLinux 10.3, SELinux, firewalld off | AlmaLinux 10 cloud image, SELinux enforcing, firewalld off |
| SnapRAID: 6 × 10 TB XFS data, 16 TB + 12 TB XFS parity | 6 × 4 GiB XFS data, 8 GiB + 6 GiB XFS parity |
| mergerfs `/mnt/data/*` → `/mnt/media`, `lfs`, `moveonenospc`, `minfreespace=20G` | Same, with `minfreespace=200M` |
| Data disks 1–4 full, 5 at 56%, 6 at 8% | Same fill pattern; one sync done, then a few changes so a sync is due |
| ZFS `NASPool`: 2 × mirror of 20 TB, datasets, zvols 1 TiB + 32 GiB | 2 × mirror of 10 GiB, datasets `apps photos documents backups`, zvols 1 GiB + 256 MiB |
| Docker on its own ext4 SSD, stacks in `/NASPool/apps/dockge/stacks` | ext4 disk at `/var/lib/docker`, stacks `whoami` and `dozzle` in the same folder layout |
| Root crontab with Debian-path scrub/TRIM entries | Same entries (useful for "detect existing schedules") |

Disks are attached with fake WWNs (`/dev/disk/by-id/wwn-0x5000dec0de…`), so Packrat sees stable by-id names like on the real box. The provisioning script refuses to touch any disk without that prefix.

## One-time host setup (Arch / Omarchy)

```sh
sudo pacman -S --needed libvirt virt-install qemu-full dnsmasq libisoburn
sudo systemctl enable --now libvirtd.socket
sudo usermod -aG libvirt "$USER"        # then log out and back in

# default NAT network and storage pool, if they don't exist yet
sudo virsh net-autostart default && sudo virsh net-start default
sudo virsh pool-define-as default dir --target /var/lib/libvirt/images
sudo virsh pool-build default && sudo virsh pool-start default && sudo virsh pool-autostart default
```

Check: `virsh -c qemu:///system list --all` works without sudo.

### Host firewall (ufw and Docker)

If the VM can reach the host (`ping 192.168.122.1`) but not the internet, the host is dropping forwarded traffic. On Omarchy both ufw and Docker are active:

```sh
# ufw: allow the VM bridge
sudo ufw allow in on virbr0
sudo ufw route allow in on virbr0
sudo ufw route allow out on virbr0

# Docker sets the iptables FORWARD policy to DROP and ufw's forward rules are
# not consulted, so also let virbr0 through Docker's DOCKER-USER chain
# (persistent across reboots and Docker restarts):
sudo install -m 0644 dev/vm/host/packrat-vm-forward.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now packrat-vm-forward.service
```

Check from the VM: `make vm-ssh`, then `curl -sI https://repo.almalinux.org | head -1`.

The VM uses your `~/.ssh/id_ed25519.pub` (override with `VM_SSH_KEY`). Other settings live in `config.sh`. Put local overrides in `config.local.sh` (git-ignored), for example `VM_RAM_MB=8192`.

## Everyday use

```sh
make vm          # create + provision + deploy + baseline snapshot (first time: ~10–20 min)
make vm-deploy   # build packratd/pkr for linux and install them in the VM (see below)
make vm-status   # pkr status, inside the VM
make vm-ssh      # shell in the VM
make vm-reset    # back to the baseline snapshot in seconds
make vm-destroy  # delete the VM and its disks
```

`make vm-deploy` also keeps the VM ready for any feature:

- **Every tool Packrat uses** (`pkr system tools`, the list in `internal/tools`) is installed if missing, with `pkr system tools install all`, switching to managing mode for it and back. To test an install flow, deploy with `VM_KEEP_MISSING_TOOLS=1` and remove the tool first.
- **The web admin login** is `admin`, with a password generated once on the host in `~/.cache/packrat/vm/admin-pass` (never in the repo) and set in the VM whenever it differs. `make docs-screenshots` reads it from there.

The baseline snapshot is taken after a deploy, so `make vm-reset` comes back with every tool and the login, in read-only mode. When a feature adds a tool, deploy and then `make vm-snapshot` again.

## Debian 13 (`DISTRO=debian`)

Add `DISTRO=debian` to any `make vm*` target (or export it for the `dev/vm/*.sh` scripts) to work on a second VM, `packrat-debian` (host name `vault-deb`), next to `packrat-dev`:

```sh
make vm DISTRO=debian          # Debian 13 generic cloud image (SHA-512 checked), same disks, same layout
make vm-reset DISTRO=debian
DISTRO=debian dev/vm/ssh.sh
```

What differs from the AlmaLinux VM:

- Packages from Debian, with OpenZFS from contrib (`zfs-dkms`, `zfsutils-linux`). SnapRAID and mergerfs come from their upstream `.deb`s at the same versions as on the AlmaLinux VM. Docker CE comes from Docker's Debian repository, as Storage tools installs it. No firewall, no SELinux; root on ext4.
- Samba is `smbd`, cron is `cron`; mdadm's config is `/etc/mdadm/mdadm.conf`.
- The stopped mdadm array `fast` is listed as `ARRAY <ignore> UUID=…`: without an ARRAY line, Debian's initramfs hook lists and starts every array it finds (and drops `AUTO -all`).
- The VM has a VGA card: Debian's GRUB resets the machine before loading Linux when there is no video device at all (`--graphics none` alone).
- Its two extra network ports have their own MACs (`52:54:00:de:c0:21`, `…:22`).

`packratd` in the VM listens on `0.0.0.0:8484` on libvirt's private NAT network; never expose it.

## Fedora 45 (`DISTRO=fedora`)

`DISTRO=fedora` works the same way, on a third VM, `packrat-fedora` (host name `vault-fed`), from the Fedora Cloud Base Generic image (`FEDORA_RELEASE`, default 45; SHA-256 checked):

```sh
make vm DISTRO=fedora
make vm-reset DISTRO=fedora
DISTRO=fedora dev/vm/ssh.sh
```

What differs from the AlmaLinux VM:

- dnf5, no EPEL: restic, rclone, btrfs-progs and rsync-rrsync are in Fedora's own repositories. OpenZFS comes from its Fedora repository (`zfs-release-3-2.fc45`), built with DKMS. mergerfs isn't in Fedora: provisioning installs the newest upstream Fedora RPM of the tested version (`fc44` while upstream has none for 45). Docker CE comes from Docker's Fedora repository.
- The root filesystem is Btrfs, with `/home` and `/boot` as its subvolumes, so grubby names kernels `/boot/boot/vmlinuz-…`. The Cloud image has no `kernel` package, only `kernel-core`.
- `make vm` with `VM_KEEP_MISSING_TOOLS=1` until Storage tools installs on Fedora (Phase 9).
- Its extra network ports have their own MACs (`52:54:00:de:c0:41`, `…:42`).

## Rocky Linux 10 (`DISTRO=rocky`)

`DISTRO=rocky` works the same way, on a fourth VM, `packrat-rocky` (host name `vault-rocky`), from Rocky's GenericCloud Base image (SHA-256 checked):

```sh
make vm DISTRO=rocky
make vm-reset DISTRO=rocky
DISTRO=rocky dev/vm/ssh.sh
```

What differs from the AlmaLinux VM:

- No Btrfs pool: Rocky builds its kernel without the Btrfs module, so `fastPool` (bt1, bt2) isn't made and those two disks stay blank. Everything else (EPEL and CRB, OpenZFS's EL repository, upstream mergerfs and SnapRAID RPMs, Docker CE's RHEL repository) is as on AlmaLinux.
- The VM has a VGA card: like Debian's, the Rocky image doesn't boot as far as the network without a video device.
- Its extra network ports have their own MACs (`52:54:00:de:c0:61`, `…:62`; `…:51` and `…:52` belong to the fresh Fedora VM).

## Scenarios

Test passwords are random and made on the VM, in files only root can read.

`dev/vm/scenarios/` holds scripts that put the VM into a state worth testing. Copy them in and run them as root (`make vm-reset` undoes them):

| Script | State |
|---|---|
| `snapraid-reinstall.sh [--conf-on-disk]` | As after a reinstall: the SnapRAID array is unmounted, its fstab lines are gone, and `/etc/snapraid.conf` and `/var/snapraid` are moved to `/root/snapraid-before-reinstall/`. With `--conf-on-disk`, a copy of the config stays at the top of the first parity disk. For testing the disk probe and SnapRAID import. |
| `debian-updates.sh` (Debian VM) | Older Kerberos libraries, kernel metapackage and Docker CLI from the archive: real security, kernel and bug-fix updates for System › Updates. |
| `fedora-updates.sh` (Fedora VM) | Older c-ares, curl and SQLite from Fedora's release repository (the updates repository has newer ones with security advisories), and Docker CE's CLI one release back: real security and bug-fix updates for System › Updates. |
| `debian-ifupdown.sh` (Debian VM) | The network set up as Debian's server installer does (ifupdown with dhcpcd) instead of netplan; reboot after. For `pkr net move`. dhcpcd gets its own address (.65 or so). |
| `log-alerts.sh [again\|clean]` | What the alerts from the system's log look for, really happening: a fake disk (`scsi_debug`) that fails and then goes, damaged scratch filesystems, a service and a container out of memory, services that fail. |
| `heartbeat.sh on\|down\|up\|calls\|off` | A stand-in for a Healthchecks server in the VM that writes down each call, and the heartbeat set to it; `down` makes it fail, `calls` shows when it was called. |
| `docs-log-alerts.sh` | The disk and service alerts the screenshots show (made-up kernel lines; run `docs-notifications.sh` first). |
| `docs-sync.sh` | The sync jobs the Sync jobs and Jobs screenshots show: a `synctest` account standing in for the other machine, the `photos` push, the `laptop` pull (two folders, versions), `music-to-car` (fails: no rsync daemon), and `docs-archive` (rclone to a `local` remote `archive`), each run once. Switches to managing mode. |
| `docs-copy.sh [--remove]` | What the Copy to… screenshots show: `/NASPool/old-nas-import` (documents, links, 3 GB of pictures) and a second pool `archive` (mdadm RAID1, XFS) on the blank disks new1 and new2, with a taken name in `imports`. `--remove` destroys `archive` and wipes both. |
| `docs-files.sh` | What the other Files screenshots show: the `family` share with a snapshot taken before a file changed and one was deleted, four deletes in the photos share's recycle bins (one in an inner dataset's), the blank disk new5 as `travel`, mounted read-only, and an alias remote `archive`. Run after `docs-backups.sh`. Switches to managing mode. |
| `docs-backups.sh` | The plans the Backups screenshots show: the `hourly` snapshot plan (it turned off a zfs-auto-snapshot cron line), a `before-upgrade` snapshot, the restic repositories `local` (a folder) and `cloud` (a `local`-type rclone remote `cloud`) with the `local` and `cloud` plans, and the `drive` plan sharing `local`, the `vault` replication plan (run twice), the `photos-offsite` rsync job (not run), an empty `NASPool/sshcopies`, and, after `rest-server.sh`, the `offsite-rest` restic plan on the append-only REST server (run once). Run after `docs-sync.sh`. Switches to managing mode. |
| `docs-apps.sh` | Four stacks for the guide's "Back up stacks" and its screenshot: `notes` (a database in a folder on ZFS), `tickets` (one in a Docker volume on the system disk), and `player` and `tagger`, which share `/mnt/media`. |
| `docs-second-copy.sh` | A restic repository `main` (plans `docs` and `apps`, with snapshots of the last days) copied to `offsite` on the rclone remote `cloud`, a test restore of `docs`, and an unused repository `usb` |
| `docs-borg.sh` | Borg repositories `borg-attic` (a folder) and `borg-host` (over SSH, on this VM under another name), the plans `letters` and `papers` with archives of the last days, and a test restore |
| `restic-locks.sh [both\|stale\|laptop\|clear] [REPOSITORY]` | Locks in a restic repository Packrat set up (default `local`, after `docs-backups.sh`): a stale one from a backup killed partway, and a live one from a backup run with the host name `laptop` and stopped, which goes stale 30 minutes later. `clear` ends that backup, removes the locks, forgets the snapshots these backups made and prunes. |
| `rest-server.sh` | Two restic REST servers on the VM: `https://localhost:8000/` (a self-signed certificate in `/srv/rest-tls/public_key`, login `nas`, its password in `/srv/rest-tls/nas-pass`, append-only) and `http://localhost:8001/` (no login, deletes allowed). Both answer only on the VM itself. Needs a `rest-server` binary beside the script, built on the host (below). Run before `docs-backups.sh` and it adds the `offsite-rest` plan. |
| `netbird.sh [link]` | NetBird connected to a test management server: `netbirdio/netbird-server` on `http://<the VM's address>:8090` (owner `admin@example.com`, its password in `/srv/netbird/admin-pass`), set up and connected through `pkr` with a setup key, and a second peer `laptop` in a container. With `link`, the NAS is signed out so `pkr netbird up` shows a sign-in link. Switches to managing mode. |
| `beszel-hub.sh [PORT [NAME]]` | A test Beszel hub in Docker (`http://localhost:8090`, or PORT, from the VM only; `admin@example.com`, its password in `/srv/beszel/admin-pass`) with a system `vault-dev` (or NAME). Prints its public key and token for `pkr beszel connect`; `beszel-hub.sh show [PORT]` prints what the hub has of the system. |
| `pangolin.sh` | A test Pangolin server (Pangolin, Gerbil and Traefik in `/srv/pangolin`, on ports 9443, 9080 and UDP 51830; names under `example.test`, in `/etc/hosts`, with a test certificate authority the VM trusts; owner `admin@example.com`, its password in `/srv/pangolin/admin-pass`), the organization `home`, the site `vault-01` and an API key (`pangolin-setup.py`, copied beside it), then Packrat connected as that site through `pkr` with the key saved, and an nginx container on port 8099 to publish. |
| `sleeping-disks.sh [undo]` | Disks that "sleep" for spin-down: a script in front of `smartctl` that remembers the standby command until the disk's next read or write. Virtual disks take the command but stay awake. Needs the pool disks on SATA first (below). What `smartctl` was asked is in `/run/fakesleep/log`. |
| `zfs-encrypted.sh [--export]` | `NASPool/secure` (passphrase `correct horse battery`, with `NASPool/secure/finance`) is locked, and `NASPool/keyed` uses a key file. With `--export`, NASPool is exported too, for testing `--load-keys`. |

```sh
. dev/vm/lib.sh && vm_ssh 'mkdir -p /tmp/scen' && vm_scp dev/vm/scenarios/. /tmp/scen/
dev/vm/ssh.sh 'sudo bash /tmp/scen/snapraid-reinstall.sh'
```

`rest-server.sh` needs restic's [rest-server](https://github.com/restic/rest-server), which EL10 doesn't package. It's a test tool, not a Packrat dependency: build it into a scratch folder and copy it in beside the scripts:

```sh
d=$(mktemp -d) && GOPATH=$d GOBIN= CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go install github.com/restic/rest-server/cmd/rest-server@v0.15.0
vm_scp "$d/bin/rest-server" /tmp/scen/rest-server && dev/vm/ssh.sh 'sudo bash /tmp/scen/rest-server.sh'
```

Packrat spins down SATA disks only, and the VM's are SCSI. With the VM shut down, `dev/vm/sata-disks.sh` puts the pool disks on SATA, with the same WWNs; `dev/vm/sata-disks.sh undo` puts them back.

## How it works

1. `create.sh` downloads and checksums the AlmaLinux 10 GenericCloud image (cached in `~/.cache/packrat/vm`), uploads it once as a base volume, creates a copy-on-write root disk plus 13 data disks, and boots with cloud-init (user `packrat`, your SSH key, passwordless sudo).
2. `provision.sh` copies `files/` into the VM and runs `files/guest-provision.sh` as root. Stages are skipped when already done. Exit code 100 means "reboot and run again" (kernel update).
3. `snapshot.sh` shuts the VM down and takes an internal snapshot `baseline`. `reset.sh` reverts to it.

Versions pinned in `files/guest-provision.sh`: mergerfs and SnapRAID (upstream RPMs, or `.deb`s on Debian), OpenZFS (EL repo, DKMS; Debian's contrib). Override with `MERGERFS_VERSION`, `SNAPRAID_VERSION` or `ZFS_RELEASE_RPM`.
