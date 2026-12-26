# Users and groups

The people and apps that use the NAS each get an **account**: a normal Linux user with a fixed UID, plus a Samba password when they need SMB and SSH keys when they need SFTP or rsync. Packrat keeps its own record of every account it manages in `/etc/packrat/users.toml` and creates or changes the Linux account and the Samba password from it. Accounts made before Packrat can be **adopted** as they are.

These accounts are separate from the web admin login (the account you sign in to Packrat with). See [Getting started](getting-started.md) for that one.

Open **Users** in the menu, or go to `/users`. From the command line, use `pkr user …` and `pkr group …` ([reference](cli.md#pkr-user-and-pkr-group)).

![The Users page: Packrat's users and groups on the left, accounts found on the system below them, the selected user on the right](images/users.png)

- **Users**: the accounts Packrat manages, with their groups and what they sign in with (SMB, SFTP, rsync). Pick one to change it on the right.
- **Groups**: the groups Packrat manages and how many members each has. Pick one to change its members.
- **Found on this system**: accounts and groups with a UID or GID from 1000 up that Packrat doesn't manage yet. Packrat shows them but never changes them until you adopt them. System accounts (root, daemons, `nobody`) are never listed.

Every change shows **What Packrat will run** before anything happens, and the same command for `pkr`. In read-only mode you can open every form and see every plan; the buttons that change something are turned off. See [Read-only mode](read-only-mode.md).

## Create a user

**New user** asks for:

- **Name**: lowercase letters, digits, `-` and `_`, starting with a letter. System names (`root`, `wheel`, `docker` and the like) are refused.
- **Full name** (optional).
- **Person** or **Service account**. A person gets a home folder in `/home`. A service account is for an app or a backup job and has no home folder.
- **UID**: leave it empty for the next free number. People start at 1000, service accounts at 2000. If you share files over NFS, use the same UID the person has on their other computers, so files keep their owner.
- **Groups**: any of the groups Packrat manages.
- **SMB access**: gives the account a Samba password, which you type twice. Packrat sends it to `smbpasswd` and never stores or logs it.

![Creating the user casey with SMB access in the family group](images/users-new.png)

Packrat creates a private group with the same name and number as the user, then the user, then adds the memberships and the Samba password:

```console
$ pkr user add casey --full-name 'Casey Park' --groups family --smb --dry-run
Create user casey

What Packrat will run:
  groupadd --gid 1004 casey
  useradd --uid 1004 --gid 1004 --comment 'Casey Park' --shell /usr/sbin/nologin --create-home --home-dir /home/casey casey
  gpasswd --add casey family
  smbpasswd -a -s casey    (password on stdin)

What Packrat will record:
  user casey (UID 1004) in /etc/packrat/users.toml

Note: The Linux password stays locked: the account can't sign in to a console, or over SSH except with keys you add here. Use the same UID on your other computers so files shared over NFS keep their owner.

(dry run: nothing was changed)
```

On a system where Samba isn't installed yet (before the first SMB share), the plan installs it first (`samba`, with dnf or apt), since the SMB password is kept in Samba's own database; the SMB service starts with the first SMB share.

The account's Linux password stays locked and its shell is `/usr/sbin/nologin`, so it can't sign in to a console. SMB uses the Samba password only; SFTP and rsync use [SSH keys](#sftp-and-rsync-over-ssh).

### Signing in to Files

A user with SMB access can sign in to the web UI with their user name and SMB password. They see [Files](files.md), with the shares they can read, and every change is made as them. They also have [a desktop](desktop.md#share-users) of their own, with Files, their shares and shortcuts of their own; none of the admin screens. Turning SMB off for a user (or deleting their Samba password) ends that. Turning SMB off, making them a service account, deleting them, or giving them a new SMB password also logs them out of the web UI at once, everywhere they're logged in. Share users can change their own password from Files (the key button beside **Log out**; see [Change your password](web-ui.md#change-your-password)), which changes their SMB password too.

## Change a user

Pick a user and change their full name, their groups, **Person** or **Service account**, or what they **can sign in with**: SMB, SFTP and rsync over SSH. Tick **Give a new SMB password** to set a new one. **Save changes** shows the plan first.

Groups that Packrat doesn't manage (such as `wheel`) are listed under the user but left alone: Packrat only adds and removes memberships of its own groups.

```console
$ pkr user set sam --groups family,media-ro --dry-run
Change user sam

What Packrat will run:
  gpasswd --add sam media-ro

(dry run: nothing was changed)
```

`pkr user passwd sam` gives a new SMB password. `pkr user set sam --no-smb` removes SMB access and deletes the Samba password.

## SFTP and rsync over SSH

Users can also reach the NAS over SSH, **with keys only** (there is no SSH password), and each key allows exactly one thing:

- **SFTP**: browse, copy and edit files with an SFTP client (FileZilla, Cyberduck, WinSCP, `sftp`). No shell, no port forwarding.
- **rsync in one share**: copy to or from that share with `rsync`, for example from a backup box. The key can't reach any other folder, can't get a shell, and is **read-only** when you tick it or when the user can only read the share. The share needs **rsync** on ([Shares](shares.md#rsync-over-ssh)).

![The user robin: can sign in with SFTP and rsync, two SSH keys](images/users-ssh.png)

On a user's page, **Can sign in with** turns **SFTP** and **rsync over SSH** on or off for all their keys at once. Under **SSH keys**, **Add key** asks for:

- **Name**: what the key is for, such as `laptop` or `backup-02`.
- **Public key**: the line from the `.pub` file (`ssh-ed25519 AAAA… you@laptop`). Make one with `ssh-keygen -t ed25519`. Ed25519, ECDSA, security keys (`sk-…`) and RSA keys of 2048 bits or more are accepted. A private key is refused.
- **SFTP**, or **rsync in one share** with the share and **Read-only**.

![Adding an rsync key for the family share, read-only](images/users-key.png)

Adding a key turns on SFTP or rsync for the user if it was off. **Remove** takes a key away.

```console
$ pkr user key add sam laptop --sftp --key-file laptop.pub --dry-run
Change user sam

What Packrat will run:
  sshd -t
  systemctl reload sshd

~ /etc/ssh/packrat/sam
  + # Written by Packrat: the SSH keys sam signs in with. Use the UI or pkr user key.
  + restrict,command="internal-sftp -m 664" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIENpGcoFIVHsx7s5Li7jMpH1zDo/k8LSvRfrBTj/0i44 laptop

~ /etc/ssh/sshd_config.d/50-packrat.conf
  - Match User robin
  + Match User robin,sam

What Packrat will record:
  user sam: key laptop (ssh-ed25519 SHA256:MU+BLC/hgnWL5UBPHy/9QsXgSEGx8tCg3nem3liO6IY) for SFTP
  user sam: SFTP on

(dry run: nothing was changed)
```

Connect with `sftp sam@nas.local`. SFTP starts in the user's home folder; shares are at their paths (`/NASPool/family`), and folder permissions decide what the user can open, as over SMB and NFS. Files uploaded into a share get the share's permissions, so the rest of the group can edit them.

```console
$ pkr user key add sam backup-02 --share family --read-only --key-file backup.pub --dry-run
Change user sam

What Packrat will run:
  usermod --shell /bin/sh sam
  sshd -t
  systemctl reload sshd

~ /etc/ssh/packrat/sam
  + # Written by Packrat: the SSH keys sam signs in with. Use the UI or pkr user key.
  + restrict,command="/usr/bin/python3 -I /usr/bin/rrsync -ro /NASPool/family" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHKfAiFT9xoozDPIDg3xKw3sYD4eo7mFNybwhdCcFUyF backup-02

~ /etc/ssh/sshd_config.d/50-packrat.conf
  - Match User robin
  + Match User robin,sam

What Packrat will record:
  user sam: key backup-02 (ssh-ed25519 SHA256:LKGyI6mY22eeXja+5Kyfp93iXCANOC+Xa86zeoLqDFI) for rsync in family, read-only
  user sam: rsync on

Note: sam gets the shell /bin/sh because rsync runs through it. Every key is locked to SFTP or rsync, and there is no password, so sam still can't get a shell.

(dry run: nothing was changed)
```

With an rsync key, paths are inside the share: `rsync -av sam@nas.local: ./family/` copies the whole share, and `rsync -av ./photos/ sam@nas.local:photos/` copies into it (not with a read-only key).

### How Packrat sets up SSH

- Packrat adds one file to the SSH server's settings, `/etc/ssh/sshd_config.d/50-packrat.conf`. It applies **only** to the users with SFTP or rsync on (`Match User …`): their keys come from `/etc/ssh/packrat/<user>` (written by Packrat, one file per user), and password sign-in, terminals and forwarding are off for them. Root, your own admin account and everyone else are not affected.
- Every key line starts with `restrict` and a fixed command: `internal-sftp` for SFTP, `rrsync` with the share's folder for rsync. Packrat installs `rsync-rrsync` when the first rsync key needs it (on Debian, `rrsync` comes with `rsync`).
- rsync runs through the account's shell, so a user with rsync on always has `/bin/sh`: instead of `nologin` for an account Packrat made, and instead of `bash`, `zsh` or whatever an adopted account had (the plan says so). They still can't get a shell over SSH: every key is locked to its command and there is no password. `/bin/sh` doesn't read startup files such as `~/.bashrc` or `~/.zshenv` when the SSH server starts it, and `rrsync` runs with `python3 -I`, which ignores the user's own Python files, so nothing a user uploads over SFTP runs. Turning rsync off puts the old shell back. For an adopted account the only difference while rsync is on is at the console or with `su - <name>`: it gets a plain `sh` without its `.bashrc` or `.zshrc`.
- Accounts that had rsync on before Packrat did this (with `bash` from an earlier Packrat, or their own shell) are switched to `/bin/sh` by themselves, and their keys files rewritten, the first time packratd runs in managing mode after the update. The log names each one: `journalctl -u packratd | grep "rsync sign-in"`.
- A share folder with spaces is quoted in the rsync key's command. A folder with `"` or `\` in its name can't have rsync keys.
- Before the SSH server reloads, `sshd -t` checks its settings. If the check fails, Packrat puts the old file back and doesn't reload, so SSH keeps working as before. On Debian the SSH server's unit is `ssh`, so the plan runs `systemctl reload ssh`.
- If `firewalld` is running, the plan also allows `ssh`. On Debian with ufw active, it adds a ufw rule for 22/tcp tagged `packrat: ssh`, unless ufw already allows SSH (an `OpenSSH` rule, say) ([Firewall](network.md#firewall)).

**An adopted account with its own SSH access.** When you turn on SFTP or rsync for an account that already signs in over SSH (with a shell and keys in `~/.ssh/authorized_keys`), the plan warns you: from then on it signs in only with the keys Packrat holds, each limited to SFTP or rsync. Don't do this for your own admin account.

## Space and limits

If ZFS cannot report usage or quotas, Packrat stops the limit review. Check the dataset and retry before changing a limit.

If a quota plan changes before you save, review the updated plan. Packrat keeps your typed limits for shares that are still available. Switching users clears the review.

On a user's page, **Space** lists each share the user can open, what their own files take there, and an optional **limit**. Type a limit (like `200G`, `1.5T` or `500M`; empty for none), press **Review the limits**, check the plan and **Save**. The bar turns amber at 90%. The Users list shows each user's total and how many limits they have.

![robin's space: 140 MiB of a 150 MiB limit on family, and why scratch can't have one](images/users-space.png)

- **ZFS only, for now.** A limit is ZFS's per-user quota on the share's dataset (`zfs set userquota@robin=… NASPool/family`): set and read live, nothing to remount. When several shares sit on one dataset, one limit covers them all, and the page says so.
- **Other filesystems** say why they can't have one: mergerfs spreads files over several disks; XFS and ext4 keep per-user limits only when mounted with quotas on, which Packrat doesn't do yet (it needs a remount); Btrfs limits space per subvolume, not per user.
- **What a full limit does:** the user's new files in that share are refused over SMB, NFS, WebDAV and Files alike ("Disk quota exceeded"; WebDAV and Files answer *insufficient storage*). Other people's files don't count. Files already there stay, even if a new limit is below them.
- ZFS counts a few seconds late, so one large copy can go past the limit before it's refused; after that, new files are refused until some are deleted.
- Windows shows the share's free space, not the user's limit: people find the limit when they reach it.

The share's page shows each user's use and limit under **Who can access** ([Shares](shares.md#who-uses-the-space)).

```console
$ sudo pkr user quota robin
SHARE    ON              USED      LIMIT
family   NASPool/family  140 MiB   150 MiB (93%)
scratch  xfs             -         can't have one

scratch: XFS keeps per-user limits only when mounted with quotas on, which Packrat doesn't do yet (it needs a remount).
$ sudo pkr user quota robin family 200G
What Packrat will run:
  zfs set userquota@robin=214748364800 NASPool/family
…
$ sudo pkr user quota robin family none
```

## WebDAV passwords

A user opens shares over [WebDAV](shares.md#webdav) with a **WebDAV password**: one per device, so a lost phone loses only its own. On the user's page, under **WebDAV passwords**, give the device a name (like `robin-phone`) and press **Make a password**. The password is shown **once**: type it into the device's file app with the user's name. Packrat keeps only a hash of it. The list shows when each was made and last used; **Remove** stops that device signing in, without touching the others or the SMB password. **Can sign in with** shows WebDAV ticked while the user has a WebDAV password.

![robin's WebDAV passwords, one per device](images/users-webdav.png)

```console
$ sudo pkr user webdav add robin robin-phone
WebDAV password for robin on robin-phone, shown this once:

  tw7k-q3pm-x9vd-hc4n

Sign in as robin with it in the device's file app. Packrat keeps only a hash of it;
remove it with: pkr user webdav remove robin robin-phone
$ sudo pkr user webdav robin
DEVICE        ADDED       LAST USED
robin-phone   2026-12-12  never
robin-laptop  2026-12-12  just now
$ sudo pkr user webdav remove robin robin-phone
```

## Adopt existing accounts

Tick the accounts under **Found on this system** and click **Adopt**. Adopting runs nothing on the system: the accounts keep their UID, home, files and passwords, including any Samba password. Packrat records them and manages them from then on.

![Adopting alex: nothing runs, Packrat only records the account](images/users-adopt.png)

```console
$ pkr user adopt packrat --dry-run
Adopt user packrat

Nothing runs on the system.

What Packrat will record:
  user packrat: UID 1000, home /home/packrat, no Samba password

Note: Accounts keep their UID, home, files and passwords. Packrat records them; it doesn't recreate them.

(dry run: nothing was changed)
```

Existing groups are adopted the same way: pick the group under **Found on this system**, then **Adopt group**, or run `pkr group adopt <name>`.

## Stop managing, or delete

- **Stop managing…** makes Packrat forget the account. Nothing changes on the system, and the account shows up under **Found on this system** again (`pkr user unmanage <name>`). If it had SFTP or rsync, its keys stop working: Packrat empties its keys file and leaves it out of its SSH settings.
- **Delete…** deletes the Linux account and its Samba password. Type the user's name to confirm. Their files and home folder stay, owned by their old UID. That number becomes free again, so the next new user could get it and own those files: choose a different UID for the next user, or move or delete the files first.

```console
$ pkr user delete kids --dry-run
Delete user kids

What Packrat will run:
  smbpasswd -x kids
  userdel kids

What Packrat will record:
  forget user kids

Note: The home folder /home/kids is kept.

(dry run: nothing was changed)

Warning: kids can no longer sign in to anything. Their files stay, owned by UID 1003: a new account with that UID would own them.
```

Without `--dry-run`, `pkr user delete` asks you to type the name, even with `--yes`. A script gives it with `--confirm kids` instead.

## Groups

**New group** asks for a name, an optional GID (empty: the next free number from 3000) and its members. Pick a group to change its members. **Delete…** removes the group; a group that is someone's main group can't be deleted.

```console
$ pkr group add media-rw --members robin,sam --dry-run
Create group media-rw

What Packrat will run:
  groupadd --gid 3002 media-rw
  gpasswd --add robin media-rw
  gpasswd --add sam media-rw

What Packrat will record:
  group media-rw (GID 3002) in /etc/packrat/users.toml

(dry run: nothing was changed)
```

## When the system and Packrat disagree

If an account Packrat manages is deleted or changed outside Packrat, the Users page marks it **Missing on this system** or **UID changed outside Packrat**. Packrat doesn't fix this by itself. Stop managing the account, or recreate it.

## Not yet supported

Per-share access (None / Read / Read-write) is set on each share's page ([Shares](shares.md)); the access matrix on this page comes later. Limits on XFS and ext4 (which need quotas turned on with a remount) and limits per group come later. An SSH key can't be limited to some client addresses yet.

## Screenshots

The screenshots on this page come from the dev VM after these commands (managing mode): `pkr group add family`, `pkr group add media-ro`, `pkr user add robin|sam|kids --groups family --smb`, `pkr user add jellyfin --service --groups media-ro`, and an account `alex` made with `useradd` and `smbpasswd`. Then `make docs-screenshots SHOTS="users users-new users-adopt"`.

`users-space` needs robin and sam, the share `family` on `NASPool/family` and `scratch` on an XFS folder, some files of theirs in family, and limits (`pkr user quota robin family 150M`, `pkr user quota sam family 1G`); `shares-space` is family's page then. Run `make docs-screenshots SHOTS="users-space shares-space"`.

`users-ssh` and `users-key` also need the share `family` with rsync on (see [Shares](shares.md#screenshots)), and robin's keys: `pkr user key add robin laptop --sftp --key-file laptop.pub` and `pkr user key add robin backup-02 --share family --read-only --key-file backup.pub`. Then `make docs-screenshots SHOTS="users-ssh users-key"`.
