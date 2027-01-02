# Remotes (rclone)

**Storage › Remotes** keeps the cloud storage and other machines Packrat reaches through [rclone](https://rclone.org): Backblaze B2, S3 and S3-compatible services (Wasabi, MinIO, Cloudflare R2 …), Google Drive, OneDrive, Dropbox, SFTP, WebDAV, and every other rclone backend.

![Storage › Remotes: three remotes, one tested, and the New remote form for Backblaze B2](images/storage-remotes.png)

rclone comes from EPEL: install it under **System › Storage tools** (or `pkr system tools install rclone`).

## Where Packrat keeps them

Packrat keeps its remotes in its own rclone config, `/etc/packrat/secrets/rclone.conf`, readable by root only, and passes that file to every rclone command it runs. It writes the file itself:

- **Secrets never go on a command line**, where other users of the NAS could see them.
- Passwords are stored **obscured**, the way rclone stores them (`rclone obscure`, reading the password on stdin). Other secret values (keys, tokens, client secrets) are stored as rclone expects them.
- After saving, **secrets are never shown again**: the list shows them as `••••`. So is every other value that gives access, such as an access grant or an encryption key. The names in an account (a user, a key ID) stay readable.

## Add a remote

**New remote…** picks a type (the common ones, or any rclone backend under **Other…**), a name, and that backend's main settings as rclone describes them; settings with fixed choices are lists. For S3, pick the **provider** first: the other settings follow it. Packrat tests the remote right away by listing its top folders.

Google Drive, OneDrive, Dropbox and other services that sign in through a browser need a **token**: on a computer with a browser and rclone, run `rclone authorize "drive"` (or `onedrive`, `dropbox` …), sign in, and paste the token it prints. The NAS never opens a browser.

## Import an rclone.conf

**Import rclone.conf…** takes a file you already use (choose it, or paste it), shows the remotes in it, and imports the ones you tick. A remote with a name Packrat already has is kept as it is. A file that holds the same remote name twice is refused: keep one, then import it. Each imported remote is tested.

An rclone.conf **encrypted with a config password** isn't imported: remove the password first on the machine it came from (`rclone config encryption remove`), then import it. Packrat protects the remotes with its root-only file instead.

## Test and remove

**Browse** opens the remote in [Files](files.md#remotes-admins). **Test** lists the remote's top folders, with the reason when it fails ("couldn't connect SSH: …", "failed to authorize account: …"). **Remove** asks you to click again, and refuses while something uses the remote (a sync job, a backup, a mount), or when Packrat can't read the sync jobs or backup plans to tell (the list then says *not all checked*).

## Mount and share

**Mount and share…** mounts a remote as a folder so it can be shared like any other:

![Mounting the archive remote: the folder, the mount point, the cache and the unit Packrat writes](images/storage-remotes-mount.png)

- **Folder on the remote** (empty: its top) and **Mount at** (an empty folder under `/mnt`, `/srv` or `/media`; `/mnt/rclone/NAME` by default).
- **Local cache**: **Full** (recommended for sharing: files are cached on a pool you pick, up to the size you give, so reading them again is fast and writes upload in the background after the file is closed), **Writes only**, or **None** (programs that write into the middle of a file don't work then).

Packrat writes a systemd unit, `/etc/systemd/system/packrat-rclone-NAME.service`, that runs `rclone mount` with its config, and enables it, so the mount comes back after a restart (and a few seconds after the network drops). The plan shows the unit before anything changes. If the mount doesn't start, Packrat removes the unit again, so you can fix the cause and mount it again. **Unmount** stops it and removes the unit; it's refused while a share is the mount's folder or a folder in it (stop sharing it first), since the share would go on serving the empty folder underneath. If Packrat can't read the mount point back from the unit (it was edited by hand, say), Unmount is refused and nothing is stopped: fix or remove the unit yourself. A mounted remote can't be removed. The plan is tied to the remote as it was when you reviewed it: if the remote is removed and another one imported under the same name before you apply, Packrat asks you to review the plan again.

Then share it from **Shares › New share**: the folder picker offers mounted remotes next to the pools. An rclone mount keeps **no Unix permissions or ACLs**, so Packrat sets none: Samba's access list for the share decides who can use it. Over **NFS**, which has no access control of its own, a mount can't be shared. A cloud folder is slow and costs API calls: fine for documents and photos, not for apps, databases or Time Machine.

## Sync jobs

[rclone jobs](sync.md#rclone-jobs) copy, sync or bisync between pool folders and remotes on a schedule.

## Backups

A [restic plan](backups.md#restic-plans) can keep its repository on a remote: pick **rclone remote**, then type a folder on it or **Browse…** the remote's folders. Restic encrypts and deduplicates; rclone only carries the data.

## In Files

Admins see each remote in [Files](files.md#remotes-admins) under **Remotes**, and can copy to them, or from them into a share (**Copy to…**, as a job).

## From a terminal

```console
$ pkr remote
REMOTE     TYPE   DETAIL                    CHECKED     USED BY
archive    alias  remote: /srv/rclone-test  OK          -
nas2       sftp   host: 127.0.0.1           not tested  -
b2-backup  b2     -                         not tested  -

$ pkr remote add b2-archive b2 account=0024a1 key=-
key: ••••••••
Added b2-archive · OK · 3 folders at the top

$ pkr remote import ~/rclone.conf b2-backup
  gdrive (drive): already here, kept as it is
  b2-backup (b2)
Imported b2-backup · OK · 2 folders at the top

$ pkr remote test archive
OK · 2 folders at the top

$ pkr remote mount archive --cache-size 2G --cache-on /NASPool --yes
…
Mounted archive. Share it from Shares › New share, or: pkr share create NAME --path /mnt/rclone/archive --smb

$ pkr remote unmount archive
Unmounted archive.
```

`key=-` reads that value from the terminal, so it doesn't land in your shell history.
