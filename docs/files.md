# Files

**Files** is a file browser in the web UI. It opens the **shares** you can read (admins also open every mounted [pool and disk](#pools-and-disks-admins), as root): browse folders, upload and download, rename, move and delete, see a file's earlier versions, and look at a folder as it was in a ZFS or Btrfs snapshot, or (admins) in a restic backup, to restore from it.

![Files: the family share's Finance folder, a file selected with its earlier versions](images/files.png)

## Who can use it

- **Share users sign in to the web UI with their SMB password** (the users on the [Users](users.md) page that have SMB access). They see only **Files**, with the shares their access list allows: the share's **Who can access** names them, one of their groups, or everyone. Every change is made **as them**: Packrat runs each operation with their own Linux user and groups, so a file they can't read over SMB they can't read here either, and new files belong to them. A share that gives them **Read** (through their name, a group or everyone) is read-only here as over SMB, even where the folder's Linux permissions would let them write: uploading, new folders, renaming, deleting and restoring answer "you can read SHARE but not change it". **Read-write** from any of those lets them change files.
- **Admins** (Packrat's own web accounts) see every share and act as root. New files still take the share's group and default permissions, so share users can use them. Admins also open whole pools and disks: see [Pools and disks](#pools-and-disks-admins).
- `pkr files` on the NAS acts as an admin.

Share users have the same login limits as admins (failed logins slow down), but no two-factor codes: their SMB password is the only secret. Changing it on the Users page changes their web login too.

Nothing outside a share can be reached: every path is opened inside the share's folder (Go's `os.Root`), so neither `..` nor a symbolic link pointing elsewhere leads out of it. The same holds for a pool or disk an admin opens: nothing outside its mount point.

## Browse

Pick a share on the left. The toolbar above the list has **Copy to…** (admins), **Move to…**, **Rename** and **Delete** for the items you tick. The list shows each folder (with how many items it holds) and file, its size, when it changed, its owner and its permissions; **Grid** shows larger icons and pictures instead. **Search** filters the folder you're in by name. Click a folder to open it, or a file to see its details beside the list (**Details** in the toolbar hides them): size, modified, owner, permissions and full path, with **Open**, **Download**, **Rename** and **Delete**. Double-click a file to [open it](#open-a-file); one the browser can't show is downloaded instead.

### Right-click menu

Right-click a file or folder for what you can do with it: **Open** (a folder, or a file the browser can show), **Details**, **Download**, **Copy to…** (admins), **Move to…**, **Rename…** and **Delete…**. Right-click one of several ticked items and the menu works on all of them; right-click another item and it works on that one only. In a snapshot or a backup it has **Restore**. Right-click an empty part of the list for **New folder…**, **Upload files…**, **Upload folder…**, **Select all** and **Refresh**.

![Files: the right-click menu of a file](images/files-menu.png)

The menu shows only what you may do there, and each item asks or shows its review as the toolbar's button does. The Menu key or Shift+F10 opens it for the item that has the focus, and the arrow keys move in it. On an Android phone or tablet, press and hold.

### Hidden files

Files and folders whose name starts with a dot, such as `.env` or `.config`, are hidden at first. The line below the list says how many there are. **Hidden files** in the toolbar shows or hides them in every tab, and this browser remembers it for your account. From a terminal, use `pkr files ls SHARE:FOLDER --all`.

Some are never listed: `.recycle` (open it with **Recycle bin**), the snapshot folders `.zfs` and `.snapshots` (use **View as of**), and unfinished uploads. A backup always lists its hidden files.

### Work in two folders

Choose **Split view** to open the current folder in a second pane. Click inside a pane to direct search, the toolbar and **Locations** to it. The outline marks the active pane. Open a tab with **+**. Each tab keeps its own folder, search, selection and **List** or **Grid** view. The panes stack in a narrow window. Turn off **Split view** to hide the right pane until you need it again. A change you make in one pane or tab shows in the others that have the folder open.

![Files in split view: the family share's Finance folder and a folder of the photos share side by side](images/files-split.png)

- Use the star beside the path to pin or unpin a live folder. **Locations** shows or hides the sidebar. This browser remembers favorites and the split setting for your account. A favorite on a disk, pool or remote that isn't there is hidden until it's back. Open tabs last only while Files stays open.
- Use **Back**, **Up** or **Refresh** beside the path. Select a file to open **Details**, which is below the list in split view, or use the toolbar to toggle it. Local JPEG, PNG, GIF and WebP files up to 256 KiB in List or 12 MiB in Grid can show thumbnails. The browser loads the original image for a thumbnail. Remotes, snapshots and backups keep file icons.
- Tick items in either view. For an admin, **Copy to…** starts with the other pane’s folder when it is a valid live destination. Check the destination before continuing. Local copies still require review.
- Drag files or folders from one pane onto the list in the other, or onto a folder in it, to move them there. **Move to…** opens with that folder picked, and nothing moves until you confirm. To move several, tick them and drag one of them.
- Expand or collapse **Transfers** below the panes to follow uploads and local copy jobs, even after switching tabs. Keep Files open for browser uploads. Local copy jobs continue on the NAS and are listed under **Jobs**.

The layout is a browser preference. The same [copy operations](#copy-to-another-place-admins) are available with `pkr files cp`.

## Open a file

Double-click a file, or choose **Open** in its details or its right-click menu, to see it without downloading it. **‹** and **›** (or the arrow keys) go to the previous and next file of the folder that opens, in the order of the list. Escape closes it.

![Files: a picture opened, with the buttons for the previous and next file](images/files-view.png)

| Opens | Which files |
|---|---|
| Pictures | JPEG, PNG, GIF, WebP, AVIF, BMP, ICO and SVG. HEIC only in browsers that can show it, such as Safari |
| PDF | In the browser's own PDF viewer |
| Audio and video | MP3, M4A, AAC, Ogg, Opus, FLAC, WAV; MP4, WebM, Ogg, MOV and MKV, as far as your browser plays what's in them. Nothing is converted |
| Text | UTF-8 text of up to 2 MiB, in the [editor](#edit-a-text-file) |

Files in snapshots, backups and remotes open too, read-only. A video from a backup plays from the start only: a backup can't be read from the middle. Office documents don't open; download them.

Nothing in a file can run in Packrat: web pages open as their text, and an SVG is only ever a picture.

### Edit a text file

A text file opens in an editor with line numbers, colors for the common formats (YAML, JSON, shell, Markdown, Python and many more), search (Ctrl+F) and undo. **Save**, or Ctrl+S (⌘S on a Mac), saves it.

![Files: a compose file open in the editor, changed and not saved yet](images/files-edit.png)

- **The old version goes to the recycle bin** of the share for 14 days with each save. To get it back, open the **[Recycle bin](#the-recycle-bin)**; a restore never replaces anything, so rename or delete the new file first.
- **Nobody's work is overwritten.** If someone else changed the file since you opened it, nothing is saved and the editor says so: **Save mine as a copy** saves yours beside it as `name (copy)`, or **Discard mine and reload** shows the file as it is now.
- The file keeps its owner, permissions, line endings and byte order mark. If it has a mix of line endings, the line at the bottom says which kind saving gives every line.
- You need the right to change the file and to add files to its folder. In a snapshot, a backup, a remote or read-only mode the editor only shows the file.
- Closing it, or going to another file, asks first when there are changes you haven't saved.

On the NAS, `pkr files edit SHARE:PATH` opens the file in your terminal's editor (`$VISUAL` or `$EDITOR`, else `vi`) and saves it under the same rules.

## Upload, new folder, rename, move

- **Upload** sends one or more files to the folder you're in when you pick them, with progress under **Transfers** at the bottom of the page. Browsing elsewhere while they upload doesn't change where they go. A file that already exists isn't replaced: the upload fails with "already exists", also when someone else saves a file with that name while the upload is running (from a terminal, `--replace` replaces it). Each file streams into a hidden temporary file (`.packrat-upload-…`) beside it and takes its name only when it's all there, so a cut-off upload never leaves half a file under the real name, and a file it was replacing keeps its contents. An upload cut off when the browser closes or the connection drops can leave its temporary file behind; it doesn't block uploading the file again, and the next upload to that folder removes leftovers older than a day. For many or very large files, copying over SMB is faster.
- **Upload folder** sends a whole folder from your computer, with everything inside it, into the folder you're in: Packrat makes its folders first, then uploads each file into place. A folder that already exists there is used as it is, and files in it that already exist aren't replaced (each says "already exists"). Empty folders aren't sent: browsers leave them out. It works on remotes too.
- **Drag and drop:** drag files or folders from your computer onto the list to upload them into the folder you're in, or onto a folder in the list to upload them into that one. The line at the bottom of the list names the folder before you let go. The same rules apply: folders that exist are used, and files that exist aren't replaced. Empty folders come along here. Where you can't write (a read-only share, a snapshot or backup, the recycle bin) nothing can be dropped.

![Files: files from the computer held over the Taxes folder, which is marked](images/files-drop.png)

- **New folder** makes a folder where you are.
- **Rename** (tick one item, or use it in a file's details) renames a file or folder in place.
- **Move to…** (select files with their checkboxes) browses the share's folders: pick one and **Move here**. Under **Place** you can pick another share, or a pool or disk (admins): see [Move to another place](#move-to-another-place).
- **Select a range:** click a file or tick its box, then hold **Shift** and click another: everything between them is ticked. Shift+click again to make the range longer or shorter. Files you ticked independently stay selected even if you shrink the range past them. Shift+click opens nothing. It works in **List** and **Grid**.
- **Select all:** the checkbox in the list's header row selects every item the folder shows (only the matching ones while you search), and clears them again. With some selected, **Select all N** in the selection bar does the same, and so does Ctrl+A (⌘A on a Mac) when you aren't typing in a field.

![Files: Trip 2026 uploaded with Upload folder, its three files in place](images/files-upload-folder.png)

## Download

A file downloads as it is, two ways: the download button at the end of its row (it shows when you point at the row or select it, and always on a phone or tablet), or **Download** in its details, its right-click menu and wherever it's [open](#open-a-file). Ticking a single file offers **Download** in the bar too. To download several, or a folder, select them and use **Download as .zip** in the bar that appears: Packrat builds the zip as it sends it, so nothing is stored on the NAS. Symbolic links aren't followed into the zip.

## Delete and the recycle bin

**Delete** moves files to the share's **recycle bin**, `.recycle/<user>/<date-time>/` at the top of the share (a second delete in the same second gets `<date-time>-2`, so nothing in the bin is ever replaced), keeping their folders. Packrat empties it after **14 days**, checking every 6 hours (not in [read-only mode](read-only-mode.md)). It empties only folders it could have made: `.recycle` and each user's folder in it must be real folders (not symlinks), each user's folder must belong to that user (an admin's, `admin-<name>`, to root), and a folder for a user who no longer exists is left as it is. To get something back before then, open the **Recycle bin** (below). A file on another ZFS dataset inside the share, such as a backups share with a dataset of its own for each machine, can't be moved into the share's bin, since a move between datasets would copy it. It goes to the same `.recycle/<user>/<date-time>/` folder at the top of **its own dataset** instead, keeping its folders below that, and is emptied after 14 days in the same way. The top folder of a dataset can't be deleted from Files: delete the dataset under **Storage › Datasets**. Nor can a folder that has a dataset or disk mounted somewhere inside it, and one that is in a recycle bin from an older version is never emptied: what's in that dataset is live. **Restore** puts it back.

On a ZFS or Btrfs share, older snapshots keep deleted files too (see below).

### The recycle bin

**Recycle bin**, next to View as of, shows the share's recycle bin in place of the folder: each delete, newest first, with what it held (its paths in the share), when and (for an admin) by whom, the dataset whose bin it's in when it isn't the share's own, and how long until Packrat empties it. A share user sees only what they deleted; an admin sees everyone's, and can pick one person under **Deleted by**.

![The photos share's recycle bin: four deletes, one in the bin of the dataset inner](images/files-bin.png)

- **Restore** puts a delete back where it was, keeping its folders, and **never replaces anything**: a folder that exists again is filled in, and an item with something in its place now stays in the bin, named in the message (rename what's there, then restore again). A folder that was deleted with it comes back whole.
- **Delete for good** removes one delete from the bin now, after asking.
- **Empty recycle bin** removes every delete shown (an admin's choice under Deleted by limits it to that person), after asking with how many deletes and items it holds.

Deleting for good can't be undone. On ZFS and Btrfs, snapshots taken before the delete still hold the files, so the space comes back only once those snapshots are removed (they age out with their plan, or remove them under **Backups**). Restoring and deleting need the right to change the share, and work only in managing mode; a share user does them as themself, with the share's permissions, like every change in Files. From a terminal it's `pkr files bin` ([CLI reference](cli.md#pkr-files)):

```console
$ pkr files bin photos
DELETED            BY           WHAT                                  EMPTIED     ID
19 Dec 2026 18:31  admin-local  inner/scans/receipt-0412.pdf          in 14 days  inner/.recycle/admin-local/20261219-183107
19 Dec 2026 18:31  admin-local  2026/IMG_1042.jpg, 2026/IMG_1043.jpg  in 14 days  .recycle/admin-local/20261219-183107
19 Dec 2026 18:31  admin-local  2026/Trip                             in 14 days  .recycle/admin-local/20261219-183105
19 Dec 2026 18:31  admin-local  2026/IMG_1041.jpg                     in 14 days  .recycle/admin-local/20261219-183103

Kept 14 days after the delete. Restore: pkr files bin restore photos ID · delete for good: pkr files bin rm photos ID

$ pkr files bin empty photos
To delete for good from photos's recycle bin (4 deletes):
…
This can't be undone. Empty it? [y/N] y
Deleted 4 deletes for good
```

Each delete records what it held in a small file in its folder in the bin, `.packrat-items`; for a delete made before that file was added, the list is worked out from the folders it holds.

## Earlier versions and snapshots (ZFS and Btrfs)

On a share on a ZFS dataset or inside a Btrfs subvolume, selecting a file shows **Earlier versions**: the newest snapshots (up to 12), each marked **Same as now**, **Different**, or **Not there yet**.

**View as of** shows the whole share as it was in a snapshot, read-only:

![Files: the Finance folder as of a snapshot, a deleted file selected to restore](images/files-snapshot.png)

Select files and **Restore** to copy them back into the folder you're in. A file whose name exists now is restored next to it as `name (restored).ext`, so nothing is overwritten (from a terminal, `--replace` overwrites). **Back to now** returns to the live share.

**A share that spans datasets.** A ZFS snapshot holds one dataset, not the datasets inside it. So Files shows the snapshots of the dataset **the folder you're in** is on, and they change as you move between datasets. Take a share on `/NASPool` with a snapshot plan for `NASPool/apps/dockge` only: at the top of the share, **View as of** offers only **Now (live)**, because `NASPool` itself has no snapshots; inside `apps/dockge` it lists that dataset's snapshots, and a file there shows its **Earlier versions**. If you're looking at a snapshot and open a folder on a dataset that doesn't have one of that name, the folder says so ("NASPool/apps, the dataset this folder is on, has no snapshot packrat-hourly-20261218-1300") and **View as of** lists the ones it has. One snapshot plan over several datasets gives them snapshots of the same name, so you can move between those without picking again. From a terminal, give the folder: `pkr files snapshots naspool:apps/dockge`.

Snapshots come from [snapshot plans](backups.md) or any other tool; Files reads them from the dataset's `.zfs/snapshot` folder, as the user. On Btrfs, Files finds the subvolume the share is in and reads its snapshots (in the pool's `.snapshots` folder, from [snapshot plans](backups.md) or **Snapshot now** on the [subvolume](subvolumes.md)); a share at the top of a Btrfs pool, outside any subvolume, has none. Shares on SnapRAID and mdadm pools show "no snapshots".

## Backups (admins)

Admins also see a share's [restic backups](backups.md#restore): the snapshots of the plans that back up the share's folder (or a folder above it). In **View as of** they're under **Backups · REPOSITORY**, after the share's own snapshots, also on a pool that has none. Other users don't see backups: a backup holds every share's files, whatever their permissions.

![Files: the photos share as of a backup, a file picked and Restore… reviewed](images/files-backup.png)

A backup browses like a snapshot, read-only; each folder is read from the repository as you open it. **Download** works one item at a time (a folder as a `.zip`). **Restore…** shows a review first (the size, where it downloads from, the room), then **Restore** starts a job: the items come back where they were, a name that's taken gets "(restored)", and nothing is overwritten. Restoring needs managing mode. [Backups › Restore](backups.md#restore) explains how it works.

When a file is selected, **Earlier versions** has **Look in backups**: it searches the newest 12 backups of each of the share's plans for the file, in one go (a few seconds from the cloud), and adds them to the list.

![Files: Earlier versions of a file, with its snapshots and the backups that hold it](images/files-backup-versions.png)

## Remotes (admins)

Admins also see a **Remotes** card: the rclone remotes from [Storage › Remotes](remotes.md). A remote browses like a share, through rclone: list, upload, download (a zip for several), new folder, rename, delete. Remotes have no snapshots, owners or permissions, and **deleting on a remote is permanent**, unless the provider keeps old versions itself (B2 can, by bucket setting). Uploads to a remote work as on a share: a file that already exists isn't replaced ("already exists") unless you ask to replace it (`--replace`), and a folder is never replaced. Each file goes to a hidden `.packrat-upload-…` file beside it and takes its name only when it's all there; a failed upload removes it. Without replace, the final move is create-only as far as rclone can make it (`rclone moveto --ignore-existing`): if someone saved a file under that name on the remote while the upload ran, the move is skipped, their file stays, the temporary file is removed, and the upload says "already exists". Most remotes can't move without overwriting atomically, so a moment remains inside rclone, between its last check and the move.

![Files: the archive remote, a folder picked and Copy to… open](images/files-remote.png)

**Copy to…** in the toolbar copies to a remote, or from one into a share: pick the destination and the folder there. A folder keeps its name there. If Packrat can't look at a picked item (the remote doesn't answer, say), nothing is copied. (Between shares, pools and disks it works [another way](#copy-to-another-place-admins).) It runs as a job (one `rclone copy` per item, up to 26 at a time; for more, copy their folder), keeps going if you close the page, skips files already there unchanged, and never deletes a file only the destination has. **A file that changed is replaced there, and the old one isn't kept**: a remote has no recycle bin. Follow it on the [Jobs](jobs.md) page: its log shows each file as it's copied and rclone's progress every 30 seconds.

From a terminal, name a remote `remote:NAME:PATH`, the form the page's `pkr` line shows, as in `pkr files ls remote:archive:docs`. It works even when a share has the same name as the remote.

## Pools and disks (admins)

Admins also see a **Pools and disks** card, between Shares and Remotes. It lists every mounted **pool**, opened at its mount point, and under **Mounted disks** every disk mounted outside a pool: a [single disk](single-disk.md) or USB disk, and any other disk with a mounted filesystem (Storage › Single disks). The disk the system runs from is never listed. Share users never see the card.

![Files: the pool NASPool opened whole, its datasets and the folders that are shares marked](images/files-pool.png)

A pool or disk opens **as root**, with Files' usual tools: browse, search, upload, new folder, rename, move, download, delete, and on ZFS **View as of** and earlier versions. A note at the top says so: share permissions don't limit you here, and new files belong to root. Use it for what isn't in a share: data you copied in from an old NAS, a folder you're about to share, a disk you plugged in to copy from. In the list, a folder that is a share is marked **share: NAME**, and a folder that is a ZFS dataset (or another disk mounted there) **dataset** (or **mount**). To act as a user instead, open the share under Shares.

**Deleting** works as on a share, into a recycle bin kept 14 days:

- An item inside a share's folder goes to **that share's recycle bin**, as it would if you deleted it from the share, so the share's users can see it there.
- Anything else goes to a recycle bin at the top of the pool or disk (on ZFS, of the dataset it's on): a hidden `.recycle` folder, emptied after 14 days like the shares' bins.

**Recycle bin** on a pool shows every bin in it: its own, each dataset's, and each share's inside it.

A disk **mounted read-only** (Access: read-only when you [mount it](single-disk.md#mount-a-disk-that-has-files-on-it)) only browses and downloads: uploading, new folders, renaming and deleting are refused ("… is mounted read-only: nothing in it can change"). A note says so and links to the disk's page.

![Files: a USB disk mounted read-only, a file picked](images/files-disk.png)

From a terminal, name a pool `pool/NAME` and a disk `disk/NAME`, where a share's name goes, as in `pkr files ls pool/NASPool:restored` or `pkr files get disk/travel:readme.txt`. `pkr files` lists them after the shares. A disk is named after its mount point's last folder (`/mnt/disk/travel` is `travel`); two with the same name get the disk's device after it (`backups-sdl`).

## Copy to another place (admins)

**Copy to…** in the toolbar copies what you picked to any share, pool or mounted disk, or to another folder of the same place. The originals stay; to move them, see [Move to another place](#move-to-another-place). It needs managing mode.

1. Pick files and folders, then **Copy to…**. Under **To** are the shares, pools, mounted disks and [remotes](#remotes-admins), with the room on each pool and disk. A disk mounted read-only can't be picked.
2. Open the folder to copy into, or make one with **New folder here…**.
3. **Review…** reads what you picked and shows its size, the room there, what happens to owners, and the exact `rsync` command. If different files have the same names there, it lists them and asks [what to do](#when-a-file-is-already-there). Nothing is written yet. The destination stays locked while the review loads. To change it, choose **Back** and review again.
4. **Copy as a job** starts it. Follow it under **Transfers** at the bottom of the page, or on the [Jobs](jobs.md) page.

![Files: two folders of NASPool picked, and Copy to… open on a folder of the pool archive](images/files-copy.png)

![The review of a copy: from, into, size, room, owners, what to do if a file is already there, and the command](images/files-copy-review.png)

![A finished copy: five files copied, and one left out because a different file has its name](images/files-copy-done.png)

### When a file is already there

A file that's there unchanged (the same size and date) is always skipped. When a *different* file has the name, the review asks **If a file is already there**, and says how many files each choice would replace:

| Choice | What happens to the file there |
|---|---|
| **Skip it** (unless you choose otherwise) | It stays as it is. The result lists the ones that differ |
| **Replace it if the copy is newer** | It's replaced if its date is older than the copy's |
| **Replace it if it differs** | It's replaced whenever the size or date differs, even by an older file |

![The review with Replace it if the copy is newer picked: the file it replaces, and the button Copy, and replace 1 file](images/files-copy-replace.png)

- The review lists what would be replaced (the first 20), and the button says how many: **Copy, and replace 14 files**. Only the files reviewed are replaced.
- **The old files go to the recycle bin**, as if you had deleted them there: the share's, or the one at the top of the pool, disk or dataset. Packrat empties it after 14 days. Until then they take up room, so the review needs room for the new files beside them.
- To get an old file back, open the **[Recycle bin](#upload-new-folder-rename-move)** there. A restore never replaces anything, so delete or rename the new file first.
- Files only the destination has are never deleted. A file never replaces a folder, nor a folder a file: those are listed as not copied.
- New files are copied first, then the others are replaced, each only once its copy is complete. If you cancel halfway, every file is whole: the old one or the new one.

A folder that's there already is copied into. Folders on both sides get the owner, permissions and date of the ones copied.

**Owners and permissions** depend on where the copy goes:

| Into | What the copies get |
|---|---|
| A pool or disk | Their owners, permissions, ACLs, dates, links and hard links, as they were |
| A share, or a share's folder opened through its pool | The share's own owner and permissions, as an [upload](#upload-new-folder-rename-move) gets. Dates and links are kept |
| An exFAT, FAT or NTFS disk | Dates only. These can't keep Linux owners or permissions; links are left out, and names with characters such as `:` or `?` can't be stored. The review says how many |

Links are copied as links, never followed. Recycle bins (`.recycle`) and snapshot folders inside what you picked are left out. To or from a remote, a folder that's reached through a link is refused.

**While it runs**, the panel shows how much is copied, the speed and the time left. A restart or shutdown is refused until it ends, and a restart planned for the maintenance window waits for it. The copy goes on if you close the page; it's on the [Jobs](jobs.md) page too. **Cancel the copy** keeps every file that's complete. Copy the same thing again to carry on: files already there are skipped. Rarely, a cancel leaves the unfinished file behind under a hidden name with random letters, like `.video.mkv.X8fYbG`: show **Hidden files** and delete it. That's also the way on after a restart or a failure.

A copy is refused, before anything is written, when it doesn't fit, when the destination is read-only, or when a folder would go into itself. While a copy runs, the pools at both ends can't be destroyed or exported and their disks can't be changed or unmounted. A copy to or from a SnapRAID array waits for a sync or rebuild there, and a sync waits for the copy; a scrub doesn't matter.

From a terminal, the same review comes first:

```console
$ sudo pkr files cp pool/NASPool:old-nas-import/Documents pool/archive:imports
Copy 1 item from pool/NASPool to pool/archive
  old-nas-import/Documents

Into:    /mnt/archive/imports
Size:    80.2 KiB in 6 files
Room:    5.8 GiB free
Owners:  Kept as they are, with permissions, dates and links

Not copied, a different file has the name (1):
  Documents/taxes-2025.ods
To replace them: --replace differ (1), or --replace newer for those older than the copy (1)
…
```

`--replace newer` and `--replace differ` are the review's other two choices:

```console
$ sudo pkr files cp pool/NASPool:old-nas-import/Documents pool/archive:imports --replace newer --yes --wait
…
Replace: 1 file, 8.4 KiB; the old ones go to the recycle bin of /mnt/archive
…
Replaced (1):
  Documents/taxes-2025.ods
…
Started job 507. Follow it with: pkr job show 507
  05:13:23  waiting
  05:13:28  done · 5 files copied and 1 replaced, 80.2 KiB; the old ones are in the recycle bin
```

## Move to another place

**Move to…** also moves files to another share, and for an admin to a pool or mounted disk. Share users can move between the shares they can write to. Remotes can't be moved to or from: copy the files, look at the copy, then delete the originals.

1. Tick the files and folders, choose **Move to…**, and pick the **Place** and the folder. In split view, you can drag them to the other pane instead.
2. **Review…** shows the size, the room there and what can't move. Nothing has changed yet.
3. **Move 2 items** starts it as a job. Follow it under **Transfers**.

![Move to… open on a folder of the photos share](images/files-move.png)

![The review of a move: from, into, size, room, owners, and where the originals go](images/files-move-review.png)

Packrat copies the items first, compares both sides, and only then puts the originals in the recycle bin of the place they came from. So:

- **You can undo a move.** Restore the originals from the [Recycle bin](#upload-new-folder-rename-move) for 14 days, then delete the copies.
- **It doesn't free space at once.** The originals take up room until the bin is emptied.
- **An item moves whole or not at all.** If anything in a folder can't be copied, or its name is taken by a different file there, the review lists the folder under **Not moved, nor copied**. If something in it changes while it's copied, the original stays, and the result says so.
- **Canceling is safe.** The files copied so far stay at the destination and the originals stay where they are. If the job was already removing originals, the result says which went to the recycle bin.

As a share user you move with your own account. The files become yours at the destination, and you can't move what you may not read, or may not remove from its folder. For an admin, owners and permissions are kept as for a [copy](#copy-to-another-place-admins), and the review can replace files that are there; share users can't replace files this way.

A folder that is a dataset or a share of its own, or has a dataset or disk mounted inside it, can't be moved: pick what's in it. Recycle bins and snapshot folders don't move either. An item isn't moved onto itself either when the destination is the same folder reached another way, such as a mergerfs pool and one of its disks.

Moving within one place only renames the files, and is done at once. When the folder is on another dataset in the same place, Packrat shows the review and runs the move as a job. From `pkr`, a new name can have a colon in it (`pkr files mv docs:notes.txt "notes 10:30.txt"`): what's before the colon counts as another place only when there is one of that name.

From a terminal:

```console
$ sudo pkr files mv pool/NASPool:apps/old-album pool/fastPool:in --yes --wait
Move 1 item from pool/NASPool to pool/fastPool
  apps/old-album

Into:    /mnt/fast/in
Size:    800 KiB in 2 files
Room:    2.5 GiB free
Owners:  Kept as they are, with permissions, dates and links
Then:    the originals go to the recycle bin of /NASPool
…
Started job 207. Follow it with: pkr job show 207
  06:47:10  waiting
  06:47:15  done · 1 item moved (2 files copied, 800 KiB); the originals are in the recycle bin
```

## Read-only mode

When Packrat is in [read-only mode](read-only-mode.md), Files only browses and downloads: uploading, new folders, renaming, moving, copying, deleting and restoring wait until it manages the system.

## From a terminal

```console
$ pkr files
PLACE           KIND   ON                     FOLDER                SNAPSHOTS
photos          share  NASPool                /NASPool/photos       yes
team            share  NASPool                /NASPool/team         yes
pool/NASPool    pool   zfs                    /NASPool              yes
pool/fastPool   pool   btrfs                  /mnt/fast             -
pool/mediaPool  pool   snapraid               /mnt/media            -
disk/docker     disk   sdj · ext4             /var/lib/docker       -
disk/travel     disk   sdk · xfs · read-only  /mnt/disk/travel      -

$ pkr files ls family:Finance
MODE        OWNER         SIZE     MODIFIED          NAME
drwxrws---  robin:family  1 item   6 Dec 2026 06:58  Taxes/
-rw-rw----  robin:family  9 B      6 Dec 2026 06:58  mortgage-nov.pdf
-rw-rw----  robin:family  17 B     6 Dec 2026 06:58  note.txt

$ pkr files snapshots family
SNAPSHOT                  TAKEN
packrat-daily-2026-12-05  6 Dec 2026 06:58

$ pkr files get family:Finance/note.txt
Saved note.txt (17 B)

$ pkr files put ./hello.txt family:Finance/
Uploaded ./hello.txt to family:Finance/hello.txt

$ pkr files rm family:Finance/hello.txt
Moved 1 item to family's recycle bin (kept 14 days)

$ pkr files restore family:Finance/budget.ods --snapshot packrat-daily-2026-12-05
Restored 1 file from packrat-daily-2026-12-05
```

Backups have IDs like `restic:local:6948a7ba` (repository and snapshot). `pkr files snapshots` lists them after the share's snapshots, `pkr files versions … --backups` looks in them, and `--snapshot restic:…` lists, downloads and restores from one (a restore from a backup shows its review first, then starts a job):

```console
$ pkr files snapshots photos
SNAPSHOT                            TAKEN              FROM
packrat-hourly-20261217-0400        17 Dec 2026 04:00  snapshot
restic:cloud:6ac44444               17 Dec 2026 04:00  backup · cloud in cloud
restic:local:6948a7ba               17 Dec 2026 03:36  backup · local in local

$ pkr files versions photos:2026/12/IMG_0001.jpg --backups
SNAPSHOT               TAKEN              THIS FILE THEN
restic:cloud:6ac44444  17 Dec 2026 04:00  same as now
restic:local:6948a7ba  17 Dec 2026 03:36  same as now

$ pkr files restore photos:2026/12/IMG_0003.jpg --snapshot restic:local:6948a7ba --yes --wait
…
  04:13:17  done · Restored /NASPool/photos/2026/12/IMG_0003 (restored).jpg; a name was taken, so: IMG_0003 (restored).jpg
```

Every command is in the [CLI reference](cli.md#pkr-files).

## Not yet supported

- Two-factor codes for share users.
