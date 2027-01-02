# Shares

A **share** is a folder other devices can reach: over **SMB** (Windows, macOS, phones, most media players), **NFS** (Linux machines and media players), **rsync over SSH** (backups and copies between machines) or **WebDAV** (file apps and sync tools, over HTTPS). Packrat keeps its shares in `/etc/packrat/shares.toml` and writes `/etc/samba/smb.conf` and `/etc/exports` from it.

Open **Shares** in the menu, or go to `/shares`. From the command line, use `pkr share …` ([reference](cli.md#pkr-share)). Who can sign in comes from [Users and groups](users.md): create or adopt the users first.

![The Shares page: the shares on the left; the selected share's SMB tab, its connect strings and who can access it](images/shares.png)

The list on the left shows every share Packrat manages, where its files are, and which protocols are on. Pick one to see:

- **SMB**, **NFS**, **rsync** and **WebDAV** tabs, each with an on/off switch, its settings, and a ready-to-copy connect string.
- **Who can access**: **None**, **Read** or **Read-write** for everyone, each Packrat group and each Packrat user.
- **Stop sharing…**: clients can no longer reach it. SMB clients still connected to it are disconnected (`smbcontrol smbd close-share`), so nothing keeps its folder open. The folder or dataset and its files stay. Turning SMB off for a share disconnects its SMB clients the same way.

Every change shows **What Packrat will run** before anything happens: the commands, the lines that change in `smb.conf` and `/etc/exports`, and the same command for `pkr`. In read-only mode you can open every form and see every plan; the buttons that change something are turned off.

## Create a share

**New share** asks three things:

1. **Name and place.** The name is how clients see the share. The files live in **a new ZFS dataset** (recommended on ZFS: its own quota, snapshots and settings, with a [preset](datasets.md#presets)) or **a folder in a pool or on a single disk** (for SnapRAID, mdadm and Btrfs pools, a disk mounted on its own, or a folder that already holds files).

   For a new dataset, pick the pool and what it goes **Inside**: the pool itself, or any dataset in it. A share named `2026` inside `tank/photos` gets the dataset `tank/photos/2026`. From a terminal, give the full name: `pkr share create 2026 --dataset tank/photos/2026`.

   ![Picking a folder in mediaPool for a new share](images/shares-new-folder.png)

   Mounted rclone remotes ([Remotes](remotes.md#mount-and-share)) are offered too; Packrat sets no permissions on them (rclone mounts keep none) and refuses NFS there.

   A single disk has no redundancy: if it fails, the share's files are lost. A disk with exFAT or FAT can't be shared (they keep no owners or permissions), nor can one mounted read-only; their cards say so. Share a folder on the disk rather than the whole disk: if the disk is missing at start, its mount point is an empty folder on the system disk, and the plan warns about it.

   For a folder, pick the pool or disk from its card (mount point and free space), then browse its folders: **Share this folder** uses the one you're in, **New folder here** makes one inside it, named after the share unless you type another name. Only pools and [single disks](single-disk.md) are offered, never system folders, and a SnapRAID pool is offered as its mergerfs folder rather than the disks underneath. A folder that's already shared says so; sharing it again gives it a second name with its own access list. Sharing a whole pool's top folder warns that it reaches everything on the pool. From a terminal, give the path: `pkr share create kids --path /mnt/media/kids`.
2. **How devices reach it**: SMB, NFS, rsync over SSH, WebDAV, or any mix. New NFS exports are offered to this machine's local network, read-write.
3. **Who can access it**: None, Read or Read-write for everyone, each group and each user.

![New share: a new dataset on NASPool, shared over SMB, read-write for the family group and read-only for kids](images/shares-new.png)

```console
$ pkr share create photos-2026 --dataset NASPool/photos-2026 --preset media --smb --rw @family --ro kids --dry-run
Create share photos-2026

What Packrat will run:
  zfs create -o compression=lz4 -o recordsize=1M -o atime=off -o xattr=sa -o acltype=posixacl NASPool/photos-2026
  chmod 2770 /NASPool/photos-2026
  setfacl -m g:family:rwx,d:g:family:rwx,u:kids:r-x,d:u:kids:r-x,m::rwx,d:m::rwx,d:u::rwx,d:g::rwx,d:o::--- /NASPool/photos-2026
  testparm -s /etc/packrat/staging/smb.conf
  smbcontrol all reload-config

~ /etc/samba/smb.conf
  + [photos-2026]
  + 	path = /NASPool/photos-2026
  + 	valid users = @family kids
  + 	read only = yes
  + 	write list = @family
  + 	smb encrypt = desired
  + 	inherit acls = yes
  + 	create mask = 0660
  + 	directory mask = 2770
  + 	vfs objects = catia fruit streams_xattr
  + 	fruit:metadata = stream
  + 

~ /etc/packrat/shares.toml
  + [[share]] name = "photos-2026"  path = "/NASPool/photos-2026"

(dry run: nothing was changed)
```

### Permissions

Access applies to the folder itself, so SMB and NFS agree:

- The folder is owned by root with mode `2770` (`2775` when everyone or guests may read, `2777` when everyone or guests may write).
- Each user and group with access gets an ACL entry, plus a default entry so new files and folders inherit it.
- In `smb.conf`, `valid users` lists who may connect, `write list` who may write, and the create and directory masks keep the ACLs working for files made over SMB.

For an existing folder Packrat sets the permissions of the folder itself; what is already in it keeps its own ([What was in the folder before](#what-was-in-the-folder-before)). On a ZFS dataset that doesn't keep POSIX ACLs yet, the plan turns them on (`zfs set acltype=posixacl xattr=sa`).

### What was in the folder before

Files and folders that were there before the share, or before you gave somebody access, keep their own permissions. So a user can open the share and still be refused further down: "access denied" or "permission denied" when they open a folder, or make a file in it.

When you share a folder that exists or change who can access a share, the plan names the places inside that don't give those users the share's access. It looks for two seconds at most, so in a large share it may not see them all.

To fix them, pick the share and click **Apply to everything inside…** under **Who can access**. Packrat reads every folder in the share, which changes nothing, and shows who is refused where, and how many files and folders will change. **Apply to everything inside** then starts a job.

![The review for family: Documents, Music and Photos don't give robin the share's access; 5 folders and 24 files will change](images/shares-inside.png)

- **It only adds** the access the share gives. Owners stay, and everybody keeps the access they have. Removing somebody from a share doesn't take away what they were given inside it, but they can't connect to the share anymore.
- New files in those folders get the share's access too.
- **Left alone:** other datasets, subvolumes and disks inside the folder, shares inside it (they have their own access), snapshots, recycle bins, and whatever a link points to.
- **Look at the warnings.** Files only their owner can open may be private on purpose, and SSH keys and some databases (PostgreSQL) stop working when others can open their files. A file with a second name outside the share (a hard link) is one file, so it changes there too.
- **Undo:** the permissions from before are saved first, for the last 3 times. Click **Apply to everything inside…**, then **Undo the last one…**. What was changed again since stays as it is. Canceling the job keeps what is done so far, and that can be undone too.
- The next backup may read the changed files again, because their change time is new. Their contents and dates stay the same.

It can't be done where the folder's permissions don't decide: a mergerfs folder mounted without `posix_acl=true`, an rclone mount, a share with `force user` in its settings, or one adopted with Samba settings Packrat can't show as users and groups. The review says so.

From a terminal:

```console
$ sudo pkr share check family
family (/NASPool/family)

  1 place inside doesn't give kids the share's access: Documents.
  3 places inside don't give robin the share's access: Documents, Music, Photos.
  5 folders and 24 files will change, of 6 folders and 24 files.

Access each gets:
  folders  u:kids:r-x,u:robin:rwx (and new files in them)
  files    u:kids:r,u:robin:rw

To give them the share's access: pkr share apply-access family
```

`pkr share apply-access family` does it, and `pkr share undo-access family` takes it back.

### Who uses the space

On ZFS, **Who can access** shows each user's use of the share and their limit, and what files of other accounts (apps, root) take. Limits are set per user on the Users page ([Space and limits](users.md#space-and-limits)); `pkr share space family` shows the same.

![family: robin near a 150 MiB limit, sam with 1 GiB](images/shares-space.png)

### What Packrat installs and turns on

The plan shows each of these when it's needed:

- **Packages**: `samba` for SMB, `nfs-utils` for NFS, `acl` for per-user permissions, installed with `dnf`. On Debian: `samba`, `nfs-kernel-server` and `acl`, installed with `apt-get`.
- **Services**: `smb` or `nfs-server` (on Debian `smbd` or `nfs-kernel-server`), started and enabled at boot if they aren't running.
- **Firewall**: if `firewalld` is running, the plan allows `samba`, or `nfs`, `mountd` and `rpc-bind`, in its default zone. On Debian with **ufw** active instead, it adds ufw rules for the same ports, each tagged `packrat: <service>` (`ufw allow 445/tcp comment 'packrat: samba'`), and pins NFS's `mountd` to port 20048 (`/etc/nfs.conf.d/packrat-mountd.conf`) so the firewall can let it in. With neither running (Debian's default), nothing filters and there is nothing to open ([Firewall](network.md#firewall)).
- **A mergerfs folder** (a SnapRAID pool): per-user and per-group access are POSIX ACLs, which mergerfs applies only when it's mounted with `posix_acl=true`. Pools Packrat creates or imports have it. A mergerfs line Packrat didn't write (an adopted pool) is kept as it is, so when it lacks the option, the plan warns that only the folder's owner, group and everyone's access will work, and says to add `posix_acl=true` to the line in `/etc/fstab` and remount.
- **SELinux** (EL10, when it's on): the booleans `samba_export_all_rw` (Samba may serve share folders), `samba_share_fusefs` (a mergerfs folder) and `nfs_export_all_rw`. These apply to the whole system.

### Safe changes

- Before `smb.conf` is replaced, the new file is checked with `testparm`. If it doesn't pass, nothing changes in Samba.
- The first time Packrat writes `smb.conf` or `/etc/exports`, it backs the hand-written file up in `/etc/packrat/backup/`.
- Everything already in the file is kept word for word and marked "kept from before": other shares, `[homes]`, printers, the `[global]` settings. Packrat never drops a share by itself.
- If a step fails after `smb.conf` or `/etc/exports` was written (Samba or NFS refusing to reload, say), Packrat puts the files back as they were, has Samba and NFS read them again, and records nothing, so the same change can simply be applied again. The result lists each file put back (`↶`) and anything it couldn't put back (`!`). A dataset made earlier in a failed create stays; to try again, create the share on its folder (`--path`).
- If the share files went through but a later step failed (the firewall or the SSH settings), the shares are recorded as they now are. Applying any share change again finishes the rest.

## SMB

- **Encryption**: **Desired** by default (encrypted whenever the device supports it), **Required**, or **Off**.
- **macOS extras**: `vfs_fruit` and `streams_xattr` for Finder metadata. On by default.
- **Protocol**: SMB 2.1 or newer for new installs (`server min protocol = SMB2_10`). An adopted `[global]` keeps its own.
- **A computer that drops off the network** in the middle of something (Wi-Fi lost, put to sleep) is let go after about two minutes, and the files it had open can be changed again. Linux alone waits two hours. Packrat does this with one line, `socket options`, at the top of `[global]`, also in an adopted one unless that has its own. On a NAS set up by an earlier version it's added the next time a share changes.

Connect with `\\nas\share` on Windows, or `smb://nas.local/share` on macOS and Linux. Users sign in with their SMB password ([Users and groups](users.md)).

### Time Machine

A share can take **Time Machine** backups from Macs. In the share's **SMB** tab, tick **Macs can back up here** and, if you like, give a **Size limit**, then review and save the plan.

![A share set up for Time Machine, with a 1 TB limit](images/shares-time-machine.png)

- **Size limit:** Time Machine fills whatever it's given, then deletes its oldest backups. The limit is the disk size Macs see (`fruit:time machine max size`). It's shared by every Mac backing up to the share, so give each person their own share if they need separate limits. Empty means up to the pool's free space.
- **macOS extras** are turned on with it: Time Machine needs them.
- **Found by Macs on their own:** Samba announces Time Machine shares with Bonjour through **Avahi**. The first time, the plan installs Avahi (`avahi` on AlmaLinux and Fedora, `avahi-daemon` on Debian) and starts it. While firewalld runs, Packrat lets mDNS (UDP 5353) through: from your local networks only when the firewall limits file services to them ([Network](network.md#firewall)). The **Announced** line says whether Avahi is running. Turning Time Machine off on the last such share closes mDNS again; Avahi stays installed. Samba announces its Time Machine shares only when it starts, so a change to them (one added, removed or turned on or off, or Avahi started for the first time) ends with `systemctl restart smb` (`smbd` on Debian), and the plan says so: open SMB connections drop for a moment and reconnect.
- **On the Mac:** System Settings › General › Time Machine › **Add Backup Disk…**, pick the share (it's listed as *share on nas*), then sign in with the user's name and SMB password. Turn on **Encrypt backup** there: Time Machine encrypts on the Mac.

```console
$ sudo pkr share set timemachine --time-machine --tm-limit 1T
…
  $ dnf install -y avahi
  $ systemctl enable --now avahi-daemon
  ~ /etc/samba/smb.conf
  + 	vfs objects = catia fruit streams_xattr
  + 	fruit:metadata = stream
  + 	fruit:time machine = yes
  + 	fruit:time machine max size = 1T
  $ smbcontrol all reload-config
  $ systemctl restart smb
…
$ pkr share show timemachine | tail -1
Time Machine: on, limit 1T; announced to Macs (Avahi running)
```

Not yet: each Mac's last backup (Time Machine status) is for later.

### Guests (no password)

**Guests (no password)** in **Who can access** lets anyone who can reach the NAS use the share over SMB without signing in: **Read** or **Read-write**. It's for things like a drop folder or a media library on a home network.

![A share with read-write guest access](images/shares-guest.png)

- Every signed-in user gets at least what guests get: a share open to guests has no `valid users` list, because that would shut guests out. To keep a list of who may write, give guests **Read** and give write access to named users or groups. Packrat refuses guests reading while **everyone** writes: Samba can't tell guests from other users on one share.
- Guests come in as the `nobody` account, so the folder's permissions for "others" follow the guest level, and files guests make belong to `nobody`.
- In `smb.conf`: `guest ok = yes`. When Packrat writes `[global]`, it sets `map to guest = bad user` while any share allows guests (unknown users become guests), and `never` otherwise. A kept hand-written `[global]` stays as it is: the plan warns if it doesn't map unknown users to the guest account, since Windows clients then may be refused.
- Guest access is SMB only. NFS and rsync don't use it.

From `pkr`: `pkr share set drop --guest rw` (or `r`, or `none`). On its own, `--guest` changes only the guests; with `--rw`, `--ro` or `--everyone` it is part of the new list.

## WebDAV

**WebDAV** serves a share over HTTPS: phone and tablet file apps, Finder (Go › Connect to Server) and Windows Explorer from outside the house, `davfs2` on Linux, and sync tools such as rclone. Packrat serves it on the same HTTPS port as its web UI. Clients need access to that port or to a reverse proxy that forwards requests to Packrat. Turn it on in the share's **WebDAV** tab, or tick **WebDAV** when you create a share.

![The WebDAV tab of a share: its address, access and certificate](images/shares-webdav.png)

- **Address:** `https://nas.local:8484/dav/<share>/`, or `https://nas.local:8484/dav/` for every share the user may open. Through the [reverse proxy](network.md#reverse-proxy), give a name that goes to Packrat (`https://127.0.0.1:8484`) and use `https://<name>/dav/<share>/`.
- **Signing in:** the user's name and one of their **WebDAV passwords**, made on the Users page, one per device ([Users and groups](users.md#webdav-passwords)). Not the SMB password.
- **Access:** as in **Who can access**: read or read-write per user, the same as SMB and Files. Every file operation runs as the user who signed in, so files are theirs and Linux permissions apply exactly as over SMB. A read-only share refuses changes; so does Packrat in read-only mode.
- A WebDAV client can ask to write or delete only if a file is unchanged (`If-Match`) or only if it is new. A conflict returns HTTP 412 and keeps the current file: refresh it before retrying. A MOVE or COPY with `Overwrite: F` onto a file that exists returns 412 too.
- MOVE and COPY stay inside one share: give a path in the same share, or an absolute URL with the same host and port. A destination in another share or on another server returns HTTP 502. A copy is staged before replacing its destination, so it may need extra free space.
- WebDAV refuses a copy that would replace its own source or a folder containing it, even through a symbolic link.
- **Dates:** a file keeps the date a sync tool sends with it (`X-OC-Mtime`, as rclone, ownCloud and Nextcloud clients do); without one it gets the time of the upload. In **rclone**, and apps built on it, set the WebDAV vendor to `rclone`, not `other`: with `other` it sends no dates, and a two-way sync can miss an edit that keeps a file the same size. WebDAV's dates are whole seconds.
- **Deleting** over WebDAV deletes for good: unlike Files, there's no recycle bin. A folder with a dataset or disk mounted inside it is refused.
- **In a browser,** a web page or picture on a share opens without running anything in it.
- **Certificate:** Packrat's own, which devices don't trust until told to. Windows Explorer won't open WebDAV with a certificate it doesn't trust: give the NAS a name on the reverse proxy, or install Packrat's certificate on the PC. Finder and phone apps ask once.
- Five wrong passwords from one address slow it down, as at the web login. Locks (which Finder, Windows and Office ask for) are granted but not enforced, and SMB doesn't see them.

```console
$ sudo pkr share set family --webdav
$ sudo pkr user webdav add robin robin-phone
WebDAV password for robin on robin-phone, shown this once:

  tw7k-q3pm-x9vd-hc4n
…
$ curl -u robin -X PROPFIND -H 'Depth: 1' https://nas.local:8484/dav/family/
```

## NFS

![The NFS tab of a mergerfs share: clients, read or read-write](images/shares-nfs.png)

- **Clients**: addresses, subnets (`192.168.1.0/24`) or host names, each **Read** or **Read-write**. New exports use `sync,no_subtree_check,root_squash`.
- A mergerfs folder gets an `fsid=` in its export, which NFS needs for FUSE filesystems.

NFS has no passwords: it trusts client addresses and user IDs. Packrat users have the same UID everywhere, so their files match on NFS clients. Mount with `mount -t nfs4 nas:/path /mnt/share`.

```console
$ pkr share disable media nfs --dry-run
Change share media

What Packrat will run:
  exportfs -ra

~ /etc/exports
  - /mnt/media 192.168.122.0/24(rw,sync,no_subtree_check,root_squash,fsid=100)

(dry run: nothing was changed)

Warning: NFS clients lose access to media. The files stay.
```

## rsync over SSH

Turn **rsync** on for a share (the switch on its rsync tab, or `--rsync`), then give users an **rsync key** for it on [Users](users.md#sftp-and-rsync-over-ssh). Each key only allows rsync inside this share's folder, read-only or read-write (never more than the user's access to the share). There is no rsync daemon and no rsync password.

![The rsync tab of the family share: the keys that may use it](images/shares-rsync.png)

```console
$ pkr share show family
…
rsync over SSH: rsync -av USER@vault-dev.local: ./family/
  key backup-02 of robin (read-only)
```

Paths are inside the share, so `rsync -av robin@nas.local: ./family/` copies the whole share. Turning rsync off for a share switches its keys off (they stay on the user's page, marked off); turning it on again brings them back.

```console
$ pkr share set family --no-rsync --dry-run
Change share family

~ /etc/ssh/packrat/robin
  - restrict,command="/usr/bin/python3 -I /usr/bin/rrsync -ro /NASPool/family" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHKfAiFT9xoozDPIDg3xKw3sYD4eo7mFNybwhdCcFUyF backup-02

(dry run: nothing was changed)

Warning: rsync keys for family stop working. The files stay.
```

## Adopt existing shares

On a system that already serves shares, from a hand-written `smb.conf` and `/etc/exports` or [set up with Cockpit File Sharing](#shares-from-cockpit-file-sharing), the Shares page lists them and Packrat doesn't change them. `pkr share list` shows where each one is defined (the IN column). **Review and adopt…** opens **Adopt existing shares**:

![Adopt existing shares: photos and scratch ticked, the accounts they use, and what Packrat will change](images/shares-adopt.png)

- **Tick the shares to adopt.** A share found in both files (same path) is one share with SMB and NFS on. An export written on several lines for the same path is one share, and every line is kept. `[homes]`, `[printers]` and `[print$]` are kept as they are, never adopted.
- **Users these shares need**: Linux accounts and groups the shares name (in `valid users`, `write list` and the like) that Packrat doesn't manage yet. They are adopted too: they keep their UID, home, files and Samba password.
- **Keep settings Packrat doesn't know** (on by default): options such as `vfs objects = catia fruit` are carried over word for word.
- **Keep the global settings** (on by default): the old `[global]` stays. Turn it off to use Packrat's.

Adopted sections and exports are written exactly as they were, so clients see no difference. Shares you leave unticked stay in Packrat's files marked "kept from before", so they keep working; you can adopt them later.

```console
$ pkr share adopt photos --dry-run
Adopt photos

What Packrat will run:
  testparm -s /etc/packrat/staging/smb.conf
  smbcontrol all reload-config
  exportfs -ra

Accounts these shares use, recorded too (nothing changes for them):
  user alex (UID 1005), keeps its Samba password
  group family (GID 1100, 1 member)

Settings Packrat doesn't know, kept word for word:
  [photos] vfs objects = catia fruit
  [photos] fruit:aapl = yes

[global]: workgroup = SAMBA · security = user · passdb backend = tdbsam · printing = cups · printcap name = cups · load printers = yes · cups options = raw · include = /etc/samba/usershares.conf

~ /etc/samba/smb.conf   (backup: /etc/packrat/backup/etc_samba_smb.conf.20261204-210915)
  …
```

**Names Packrat doesn't manage.** An adopted share can list users or groups Packrat doesn't manage (`root`, a user you stopped managing). They show as "not managed by Packrat" and stay as they are when you change the rest; **Remove** takes them off (in `pkr`, give them `none`). Giving such a name more access isn't possible.

**Changing an adopted share.** The first time you change an adopted share's SMB settings or access, Packrat starts writing its section itself, keeping the options it doesn't know. Changing its access also sets the folder's permissions for the first time.

**Folders with spaces.** An adopted share's folder can have spaces: Packrat writes it as `\040` in `/etc/exports` and quotes it in rsync keys.

**Guest shares.** A section with `guest ok = yes` (or `public = yes`) and no `valid users` list is adopted with **Guests (no password)** at the share's level, and can be edited like any other share. Its first change lets Packrat write the section, keeping options it doesn't know.

**Shares Packrat can't express.** Some shares use access settings Packrat can't show as users and groups: guests together with a `valid users` list, `guest only`, `%`-variables such as `%S`, or `+group` lists. A `read list` that makes someone read-only who gets in through everyone or a group is the same case. They are adopted exactly as written, and the Shares page shows their section as it is. Their SMB settings can't be changed in Packrat, but you can turn SMB or NFS off, or stop sharing them.

### Shares from Cockpit File Sharing

Cockpit File Sharing (45Drives) keeps SMB shares in **Samba's registry** (`smb.conf` reads it with `include = registry`) and NFS exports in **`/etc/exports.d/cockpit-file-sharing.exports`**. Packrat finds those too: the adopt page says where each share is ("Samba registry", the exports.d file).

Adopting one **moves** it into Packrat's files, word for word:

- **SMB:** the registry is exported to `/etc/packrat/backup/samba-registry.<time>`, the share's section is written into `smb.conf` (checked with `testparm`), Samba reloads, then the share is removed from the registry (`net conf delshare`). If that last step fails, the share is defined in both places, which Samba serves the same; the result says so.
- **NFS:** Cockpit's file is backed up, the export's lines go into `/etc/exports` and come out of Cockpit's file in the same step (NFS refuses an export listed twice), then `exportfs -ra`. If anything fails, both files are put back.
- Shares you don't adopt stay in the registry and Cockpit's file and keep working. `include = registry` stays in `[global]`.

Cockpit File Sharing stays installed, but change adopted shares in Packrat from then on: Cockpit no longer sees them. **Stop managing** puts each adopted share back where it came from: imported into the registry from the backup (`net conf import`), and its export appended to Cockpit's file. Exports ZFS makes from the `sharenfs` property (`/etc/exports.d/zfs.exports`) aren't adopted.

```console
$ sudo pkr share list
…
Found on this system (not managed by Packrat):
SHARE     PATH                    PROTOCOLS  WHO                                                 IN
regtest   /NASPool/documents      SMB NFS    users robin · read-write · NFS 192.168.122.0/24 rw  Samba registry + /etc/exports.d/cockpit-file-sharing.exports

$ sudo pkr share adopt regtest
…
  ~ /etc/samba/smb.conf
  $ smbcontrol all reload-config
  ~ /etc/exports
  ~ /etc/exports.d/cockpit-file-sharing.exports
  $ exportfs -ra
  $ net conf delshare regtest
  $ smbcontrol all reload-config
  ~ /etc/packrat/shares.toml
Done.
```

## Stop managing shares

**Stop managing shares…** (at the bottom of the Shares page, or `pkr share unmanage`) puts back the hand-written `smb.conf` and `/etc/exports` from their backups, checks `smb.conf` with `testparm`, and reloads both. Packrat then forgets its shares.

Shares Packrat created stop being served, and the plan lists them. Their folders, datasets, files and permissions stay. If there was no hand-written file before Packrat, the current one stays as it is and is yours to edit.

## Not yet supported

- Not yet: the rsync daemon (`rsyncd`; rsync works over SSH), a recycle bin for files deleted over SMB (deleting in [Files](files.md) uses its own), and renaming a share.
- The per-share access matrix on the Users page comes later. Set access on the Shares page for now.

## Screenshots

The screenshots come from the dev VM in managing mode.

- `shares`, `shares-nfs` and `shares-new`: after the demo users on [Users and groups](users.md#screenshots), plus:
  - `pkr share create family --dataset NASPool/family --smb --nfs --rw @family`
  - `pkr share create media --path /mnt/media --smb --nfs --everyone r --rw robin`
- `shares-adopt`: on a fresh VM, after adding `[photos]` (`valid users = alex @family`) and a guest `[scratch]` to `smb.conf`, and `/NASPool/photos` to `/etc/exports`.

Then run `make docs-screenshots SHOTS="shares shares-nfs shares-new shares-adopt"`.

- `shares-inside`: after `dev/vm/scenarios/docs-share-access.sh` in the VM, `make docs-screenshots SHOTS="shares-inside"`.

- `shares-webdav` and `users-webdav`: users robin and sam (`pkr user add robin`, `pkr user add sam`), `pkr share create family --path /srv/family --webdav --rw robin`, and robin's WebDAV passwords `robin-phone`, `robin-tablet`, `robin-laptop` (`pkr user webdav add robin …`). Then `make docs-screenshots SHOTS="shares-webdav users-webdav"`.
- `shares-time-machine`: on a fresh VM, `pkr share create tm --path /srv/tm --smb --everyone rw --time-machine --tm-limit 1T` (after `mkdir /srv/tm`), then `make docs-screenshots SHOTS="shares-time-machine"`.

- `shares-rsync`: as `shares`, plus `pkr share set family --rsync` and robin's keys from [Users and groups](users.md#screenshots); then `make docs-screenshots SHOTS="shares-rsync"`.
