# The desktop

The desktop is a second way to use Packrat, beside the classic view with its side menu. It looks like a computer's desktop: a rail down the left edge, icons for Packrat's apps and your shortcuts, the screens you open in windows you can move and resize, and a column of widgets on the right. Open it from **Desktop** in the side menu, or go to `/desktop`. **Classic view** in the launcher or the account menu takes you back. To have signing in open the desktop, see [Where sign-in opens](#where-sign-in-opens).

![The desktop: the rail, the apps and shortcuts as icons, the widget column](images/desktop.png)

The NAS you sign in to keeps your desktop, so it's the same in any browser you use. [Share users](#share-users) have a desktop too. Admins can set a [default desktop](#the-default-desktop) for people who haven't made their own.

## The rail

The rail is the desktop's one bar. From top to bottom:

- **The launcher** (the grid button): every app, your shortcuts, and a search box. See [The launcher](#the-launcher).
- **Show desktop**: minimizes every window, and brings them back on a second click.
- **Your apps**: the ones you pinned, then any other app with an open window. A bar beside an app marks the window in front; a dot marks each open window (faded when it's minimized, and in its system's color when [systems are linked](systems.md)). Click an app to open it or bring its window forward; click it again to minimize it.
- **The meters** (admins): processor and memory use as rings, and the network's download and upload now. Click them to open Monitor. They hide on a short screen.
- **The clock.**
- **The system button** (the colored square): this system and its status, and the [linked systems](systems.md) with their apps, so you can open them in windows of their own color. **Link another system…** and **Manage systems…** are at the foot. A number beside the square counts the linked systems.
- **Widgets** (admins): shows or hides the [widget column](#the-widget-column).
- **The bell** (admins): the 15 most recent alerts, every linked system's too, each with its system. Click one to open it in Notifications, dismiss one or all, or go to **Show all** or **Notification settings**.
- **Search**: opens the launcher with the search box ready.
- **The account menu** (the circle with your initials): Desktop settings, Classic view and Log out, and for admins **Shut down…**, which turns this NAS off (see [Shut down](updates.md#shut-down)). To shut down a linked system, open System in its own window.

Drag an app from the launcher onto the rail to pin it, drag along the rail to reorder, and drag it off the rail to unpin it. In **Desktop settings**, **Reset widgets and rail** (a share user's: **Reset the rail**) puts back the default widgets and pinned apps.

## The apps

Packrat's screens are grouped into six apps. An app with several screens lists them down the left side of its window:

| App | Its screens |
|---|---|
| Files | [Files](files.md) |
| Storage | Pools, [Disks](disks.md), [Maintenance](maintenance.md), [Remotes](remotes.md), [Import or adopt](import-and-adopt.md) |
| Backups | [Backups](backups.md), [Sync jobs](sync.md) |
| Docker | [Docker](docker.md) |
| Control panel | All settings, then System, [Linked systems](systems.md), Desktop, [Users](users.md), [Shares](shares.md), [Network](network.md), [Notifications](notifications.md) |
| Monitor | [System monitor](monitor.md), [Jobs](jobs.md), Overview |

![Control panel: All settings, and its screens in the side list](images/desktop-control.png)

When you follow a link inside a window to another of the app's screens, the side list follows. A link to **another app's** screen, such as Files' link to Storage › Single disks, opens that app's window at that screen (or brings it forward) and leaves the window you were in where it was. So does a screen that moves on by itself: **New share** after you make a subvolume with **Share it over the network** opens in Control panel, and Storage stays where it is. A window narrower than 640 px hides its side list.

## The launcher

The launcher lists the apps and, for admins, the shortcuts from [Apps on the Overview](apps.md). Type in the search box and it also finds the screens inside the apps: "network" finds Network in Control panel, "jobs" finds Jobs in Monitor. Enter opens the first result. **Classic view** and **Log out** are at the foot.

![The launcher: the apps and the shortcuts](images/desktop-launcher.png)

## Icons

The icons are Packrat's apps, then the shortcuts from [Apps on the Overview](apps.md), which open in a new tab and have a small arrow. Either kind can be turned off in **Desktop settings**.

Double-click an icon to open it. Icons can be **kept in a grid**, where you drag one onto another to move it there, or **placed freely**, where they stay wherever you drop them. They come in three sizes.

Right-click the desktop for **New shortcut…**, **Show removed icons**, **Arrange by name**, **Keep arranged in a grid**, **Change wallpaper…** and **Desktop settings…**.

![Right-click the desktop](images/desktop-menu.png)

Right-click an icon to **Open** it (a shortcut: **Open in a new tab** or **Open in a window**), **Edit shortcut…**, **Pin to the rail** or **Remove from desktop**. Removing an icon only hides it on your desktop: the app, or the shortcut on Overview › Apps, stays.

**New shortcut…** and **Edit shortcut…** work on the same list as [Overview › Apps](apps.md), so a shortcut added on the desktop also shows on the Overview for every admin. The dialog has the same fields: name, group, address (or a name the [reverse proxy](network.md#reverse-proxy) serves), description and icon. It also shows the matching `pkr apps add` or `pkr apps set` command.

## The enclosure on your desktop

Open **Desktop settings → Enclosure** and turn on **Show enclosure on the desktop**. If you haven't set up your bays, follow the link to [Storage → Disks](disks.md) and save a layout. This option is off by default and available only to admins.

![A selected bay in a 24-bay enclosure beside the desktop widgets](images/desktop-enclosure.png)

The case or rack sits over your wallpaper, between the icons and widgets. A custom layout shows groups of bays. Use **Size** and **Opacity** to adjust the drawing. It brightens when you point to it or focus a bay. You can hide the widgets with the rail's **Widgets** button to give the enclosure more room.

Select an occupied bay to see the disk's size, use, health and temperature when available. **Open disk** opens its page in Storage. Press **Esc** to clear the selection. To change the layout or see disks inside the case, open **Storage → Disks**. The desktop only reads the layout.

The line under the drawing names the enclosure and says how many disks are **to check**: on watch, failing, or missing from the bay they were laid out in. It counts bays the drawing doesn't show too, such as those at the back. Click it to open **Storage → Disks**.

Your settings follow you across browsers. An admin's [default desktop](#the-default-desktop) can include the enclosure, but share users never see it. Check the saved percentages with `sudo pkr desktop show NAME`.

## The widget column

The widget column, on the right, shows what's happening on the NAS in two columns of widgets side by side, each widget as tall as what it shows. On a screen narrower than 1280 px (1400 px with the enclosure on) the two show as one list. A list widget shows up to five rows and says how many more there are. The **Widgets** button on the rail, or **Widget column** in Desktop settings, shows or hides it. The column holds up to 60 widgets and scrolls when they don't fit.

**Move** a widget by dragging it by its top, the strip with its title: up or down its column, or across to any place in the other one. A dashed outline shows where it lands, and the column scrolls when you drag near its top or bottom edge. Esc puts the widget back. On a touch screen, click **Edit widgets** first; otherwise a drag scrolls the column.

![Dragging the CPU widget to the top of the right column, the outline showing where it lands](images/desktop-widgets-drag.png)

Click **Edit widgets** at the foot of the column for the rest:

- **Move** a widget without dragging: up or down its column with its ↑ and ↓ buttons, and to the foot of the other column with ⇄.
- **Remove** it with ×.
- **Rename** it by clicking its title (Widget settings).
- **Add** widgets from **Add widgets**, which opens beside the column: click one to put it at the foot of the shorter column.

![Editing the widgets: Add widgets beside the column](images/desktop-widgets-edit.png)

The **Maintenance** widget distinguishes waiting, running, skipped, canceled and failed jobs. It shows a percentage when progress is known and keeps the latest result for each task even after other jobs fill the recent history.

The desktop needs a wider screen than a phone's: below 760 px wide it shows a link to the classic view instead, which works on a phone ([On a phone](web-ui.md#on-a-phone)).

The widgets:

| Widget | Shows |
|---|---|
| Health | Pools and disks to look at, or "All good" |
| CPU, Memory, Network | Use now: CPU, load and temperature (where the hardware reports it), memory with ZFS's ARC, throughput |
| Hottest disk, Disk temperatures | The warmest drive, and every drive with a reading |
| Pools | Health and space of each pool |
| Open alerts, Jobs, Containers | What needs attention, what's running and coming up, the Docker stacks |
| This system | Name, version and uptime |
| Maintenance | Each pool's scheduled scrubs, checks, syncs and TRIM: the last result and the next run, and what runs now |
| Backups | Each [restic plan and replication](backups.md): the last run, its result and the next one |
| Sync jobs | Each [sync job](sync.md) (rsync and rclone): the last result |
| Shares | Each [share](shares.md) and what serves it (SMB, Time Machine, NFS, rsync, WebDAV) |
| Remote access | Tailscale (devices online), ZeroTier (networks), NetBird (peers connected), the WireGuard server (devices) and each WireGuard connection (up, down, or nothing back yet) |
| Certificates | The [reverse proxy](network.md#reverse-proxy)'s names with a certificate and when each expires (amber under 14 days) |
| Network clients | Who's connected to a share now (SMB, NFS, SSH), and as whom |
| Updates | How many updates wait: a Packrat release, system packages (security ones counted), a restart needed, and the kernel guard |
| Linked systems | This NAS and each [linked system](systems.md): healthy, open alerts, or not answering |
| Clock | The time and date in this browser |
| Note | A note of your own, up to 4,000 characters, saved with your desktop |

Clicking a widget's title opens its screen (Maintenance opens Storage, Shares opens Shares in Control panel, and so on).

The widgets refresh one after another, with about 15 seconds between rounds, so an open desktop asks little of the NAS. Certificates and the WireGuard connections are read about once a minute, and Containers only asks Docker what runs: a stack Packrat doesn't manage that has no containers is on the [Docker](docker.md) screen, not in the widget. While the desktop's tab is hidden, or **Shut down…** in the account menu is open, the widgets and the rail's meters don't refresh; they carry on within a second or so afterwards.

In the desktop file each widget is a `[[widget]]` with `id`, `type`, `x`, `y`, `w` and `h`, and an optional `title` and, for a note, `text`. A widget with `x` of 6 or more is in the right column, any other in the left, and `y` gives the order within a column; `w` and `h` are a size on the 12-column dashboard that earlier versions drew, and the column doesn't use them. A dashboard from an earlier version with nothing in the right half is shown dealt out left, right, left; moving or adding a widget saves every widget half width (`w = 6`), one under the other in its column, and a column you empty stays empty. In the file, `home` is `icons` when the column is hidden and `both` when it's shown (`dash`, from earlier versions, reads as `both`). The `dock` settings of earlier versions stay in the file and aren't used.

## Windows

Each app opens Packrat's screens in a window, without the side menu. The title bar names the system on the left and the app in the middle. Drag a window by its title to move it. Drag any edge or corner to resize it. The buttons in the title bar minimize, maximize and close it; double-clicking the title maximizes it too. Clicking a window brings it to the front, and minimized windows wait on the rail. A new window opens clear of the widget column; you can move it over the column.

**Size:** resize a window and that app's windows open at that size from then on, after you close them or sign in again. Each app has its own size, and so does each shortcut. A linked system's window opens at the size of the same app here. On a screen too small for it, the window opens as large as fits, and your size is kept for the bigger screen. Maximizing or snapping a window doesn't change it.

**Snapping:** drag a window's title to the rail or to the right edge of the screen and it fills that half; drag it to the top and it fills the screen. An outline shows where it'll go before you let go. Drag a snapped or maximized window by its title to bring it back to its own size.

![Snapping: Storage dragged to the right edge, the outline showing the right half](images/desktop-snap.png)

A shortcut can also open in a window, but many web apps refuse to be shown inside another page, and that window stays blank. **Blank? Open in a new tab** is there for that.

Open windows, where they are and the sizes you gave them belong to each browser, not to your desktop on the NAS. A laptop and a big monitor need different windows.

Windows take their look from the theme. With a glow theme (Aurora, Ocean, Ember, Forest, Midnight, Dusk), windows, the rail and the widgets are glass, like the cards in the classic view: the wallpaper shows through them, blurred. Light, Dark, Sand and High contrast keep them solid. If **reduce transparency** is turned on in your browser or system, they're solid in every theme. A shortcut's window keeps a solid background, since other sites' pages may not paint one.

![Glass windows: Storage open over the Aurora wallpaper, its screens in the side list](images/desktop-glass.png)

### Motion

Things move a little, so you can see where they come from and where they go: a window fades in as it opens and out as it closes, shrinks into its app's button on the rail when you minimize it, and glides to its new size when you maximize or snap it. Menus and the launcher slide out from the rail, the icons arrive one after the other, and a screen fades in when you move to it inside a window. Each takes about a fifth of a second.

If **reduce motion** is turned on in your browser or system, nothing moves: everything appears and goes at once.

## Coming from the first desktop

A desktop saved by an earlier version keeps its icons, wallpaper, shortcuts and widgets. What changes:

- The top bar and the dock are now the rail. The dock's position, hiding and magnifying no longer apply.
- Apps that became a screen of another app (Shares, Users, Network, Notifications and System in Control panel; Sync jobs in Backups; Jobs and Overview in Monitor) fold into that app: a pin or an open window moves with them, and their desktop icons go.
- The dashboard's widgets show in the column, in the order they had.

## Theme and wallpaper

**Theme** in Desktop settings picks one of Packrat's ten themes (the same as the side menu's theme picker in the classic view, and kept in this browser). **Wallpaper** picks what's behind the icons:

- **Theme glow** and **Soft**: the theme's colors, strong or gentle.
- **Contours**, **Dots** and **Grid**: a fine pattern.
- **Plain**: the theme's background color alone.
- **Your picture**: upload one (or drop it on the settings), then pick how it **fits** (fill, fit, center or tile) and how much the theme's background **dims** it, which keeps icons and labels readable.

Pictures can be JPEG, PNG, WebP or GIF, up to 25 MB. Large ones are scaled down to 4K first, so what's stored on the NAS is at most a few MB. Only you see your picture.

## Where sign-in opens

![Desktop settings: When you sign in, The desktop picked](images/desktop-start.png)

At the top of **Desktop settings**, **When you sign in** picks what signing in opens: **Classic view** (Overview and the side menu) or **The desktop**. A share user picks between **Files** and **The desktop**. Classic view, or Files, is where everyone starts until they pick.

- It's saved with your desktop on the NAS, so it's the same in every browser you sign in from.
- On a phone, or a window too narrow for the desktop, signing in opens the classic view (a share user's: Files) whatever you picked.
- A page you opened while signed out comes first: a bookmark of `/desktop`, a link into Files, or the page you were on when your session ended. Signing in takes you back to it.
- The [default desktop](#the-default-desktop) carries the choice too, so an admin can have new accounts start on the desktop. **Reset to default** gives you the default's choice.

## Saved on the NAS

![Desktop settings: Saved on vault-dev and Default desktop](images/desktop-settings.png)

The NAS you sign in to keeps your desktop, linked systems or not: where sign-in opens, whether the widget column shows, the icons and where they are, the wallpaper and your picture, the rail's apps, the widgets and, for share users, their own shortcuts. Sign in from another browser and it's all there. Changes are saved a moment after you make them.

- Each person's desktop is a file in `/etc/packrat/desktops/`: `admins/NAME.toml` for admins and `users/NAME.toml` for share users. Pictures are kept in `/var/lib/packrat/wallpapers/`.
- These are Packrat's own settings, so the desktop works in [read-only mode](read-only-mode.md) too.
- Your browser keeps a copy to start from while the NAS answers, along with the open windows and their sizes.
- If you used the desktop before it was saved on the NAS, the first time you open it now, what this browser had (and your picture) is copied to the NAS, unless the NAS already has a desktop for you.

When a share user is deleted, their desktop and picture are set aside (renamed `NAME.toml.deleted-DATE` and `NAME.deleted-DATE`), so a new account with the same name starts with the default desktop. Stopping managing an account keeps them.

**Reset to default** (it asks for a second click) removes your desktop and your picture from the NAS, and you get the default desktop, or the built-in one if there's no default.

## The default desktop

Admins can make their own desktop the one everybody else starts with. In Desktop settings, under **Default desktop**, **Make my desktop the default** saves your desktop first, then copies it as the default, with the picture it shows if it uses one: yours, or the default's when your desktop inherited it. If your desktop can't be saved, nothing is made the default, and it says why.

The default is what these people get:

- new accounts
- anyone who hasn't changed their desktop yet
- anyone who picks **Reset to default**

Nobody's own desktop is ever replaced. To give one person the default again, reset theirs (`pkr desktop reset NAME`). **Remove the default** goes back to the built-in desktop for people without their own.

A share user who gets a default made from an admin's desktop sees only what share users can use: Files and their shares, without the admin apps, widgets or alerts.

## Share users

[Share users](users.md#signing-in-to-files) can open the desktop as well as Files.

- **Their icons:** Files, an icon for each share they can read (it opens Files at that share; an eye marks a read-only one), and **shortcuts of their own**.
- **What they can change:** wallpaper, their own picture, icons, theme and the rail's apps.
- **What they don't get:** the admin apps, the meters, the widget column and the alerts bell.

A share user's own shortcut has a name and an `http://` or `https://` address, and opens in a new tab. Only that user sees it: it isn't added to Overview › Apps. **New shortcut…** on their desktop's right-click menu adds one, and right-clicking a shortcut edits or deletes it.

![A share user's desktop: Files and their shares](images/desktop-share.png)

## From the command line

`pkr desktop` lists the default and who has saved a desktop. `pkr desktop show NAME` shows one person's desktop as they see it. `pkr desktop reset` and `pkr desktop default` change them. Add `--share-user` for a share user's desktop; without it, NAME is an admin. A desktop itself is changed on the desktop.

```console
$ sudo pkr desktop
Default desktop: set (home icons, wallpaper dots, dock bottom, opens at sign-in).

ACCOUNT  KIND        SAVED
admin    admin       2026-12-14 20:31:40
robin    share user  2026-12-14 20:27:35

$ sudo pkr desktop show robin --share-user
robin (a share user): their own desktop.
Sign-in opens  the desktop
Home           icons
Icons          Files and their shares and their own shortcuts; size l, in a grid
Wallpaper      contours
Dock           left; hide on, magnify on
Pinned         files

$ sudo pkr desktop reset robin --share-user
Reset robin's desktop: they get the default desktop the next time it loads.

$ sudo pkr desktop default set --from admin
The default desktop is now a copy of admin's. New accounts, people who haven't changed theirs and anyone who resets get it.

$ sudo pkr desktop default clear
Removed the default desktop: people without their own get the built-in one.
```

`--dry-run` says what `reset` and `default` would do, and `--json` prints the API's answer. See [the CLI reference](cli.md#pkr-desktop).

## Not yet supported

- **Backups for share users:** a share user's own backup functions may come later.

## Screenshots

`make docs-screenshots SHOTS="desktop desktop-enclosure desktop-launcher desktop-control desktop-menu desktop-start desktop-settings desktop-glass desktop-widgets-edit desktop-widgets-drag desktop-snap"` takes the admin's from the dev VM. Each saves the same admin desktop first (icons and eleven widgets in two columns), so they don't depend on what was left there. `desktop-share` is taken as a share user (`PACKRAT_USER=robin`, with robin's password in `PACKRAT_PASS`), with the timemachine share.
