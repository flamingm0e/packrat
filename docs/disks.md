# Disks and the enclosure

**Storage › Disks** shows every disk in the NAS: where it sits, its health and what it's used for. Draw your enclosure once, and each disk shows in its bay here, on its pool's card under **Storage › Pools**, and in `pkr enclosure`.

![Storage › Disks: Worth knowing, the enclosure with a bay picked, and all disks](images/storage-disks.png)

## Worth knowing

A short list at the top of the page, shown only when there's something on it:

- a pool that isn't healthy
- a disk whose SMART health says watch or failing
- a disk used on its own (a [single disk](single-disk.md)), since it has no redundancy
- a bay whose disk is missing

## The enclosure

The enclosure is a drawing of where the disks sit: groups of bays (Front, M.2, a shelf), each bay with one disk or none. Each bay shows its name, the disk's device name, size and temperature, and what the disk is used for. The strip along its top is the disk's SMART health: green for OK, amber for watch, red for failing, gray when there's no reading or the disk is [asleep](spin-down.md) and was fine.

Click a bay to see its disk's model and `/dev/disk/by-id/…` path, and to:

- **Blink bay LED**: blink the bay's light, where the enclosure has one (see [Blink a bay LED](pool-disks.md)). This needs managing mode.
- **Open disk**: go to the disk's page. For a disk in no pool the button is **Format or mount…**: see [A single disk](single-disk.md).

A bay with no disk shows **Empty**. A bay whose disk isn't in the NAS now shows **Missing**, with the disk's by-id name, so you can see which bay a pulled or dead disk came from. Disks you haven't put in a bay are listed under the drawing as **In no slot of the enclosure**.

### A case drawn as the case

A layout saved as one of the cases Packrat knows is drawn as the case looks, with each disk in its real bay, in place of the grid. Here is the N5 from the front:

![The Jonsbo N5 from the front, bay 5 picked](images/storage-disks-case.png)

- The parts of the case around the bays (a mesh panel, the plate, the power button and ports) are drawn for orientation.
- A bay shows its number, the disk's device name and what the disk is used for; the strip on its edge is the disk's health. A bay that isn't called "Bay N" shows its whole name, such as **SSD 1**.
- Click a bay for the disk's model, size, temperature and `/dev/disk/by-id/…` path, **Blink bay LED** and **Open disk**, beside the drawing.
- Bays the view doesn't show, such as a 2.5-inch mount inside the case, are listed beside the drawing.

How each case is drawn, after Jonsbo's installation manuals:

| Case | Drawn | Its bays |
|---|---|---|
| Jonsbo N1 | From above, with the cover off and the front of the case on the left: the drives go in from the top | Bays 1 to 5 stand in a row behind the front fan, 1 nearest the front. SSD 1 lies on the power supply's bracket at the back |
| Jonsbo N2 | From the front | Bays 1 to 5 stand in a row under the strip with the ports, from the left. The 2.5-inch mount is inside |
| Jonsbo N3 | From the front | Bays 1 to 8 stand in a row under the mesh panel and the strip, from the left. The 2.5-inch mount is inside |
| Jonsbo N4 | From the front | Two columns of drives lying flat under the wood plate: bays 1 to 4 on the left, from the top; bays 5 and 6 on the right, with SSD 1 and SSD 2 under them |
| Jonsbo N5 | From the front | Bays 9 to 12 lie flat in the cage on the left, from the top; bays 1 to 8 stand on the right, from the left. The four 2.5-inch mounts are inside |
| Jonsbo N6 | From the front | Bays 1 to 9 stand in a row under the mesh panel and the strip, from the left |

The Jonsbo cases have no numbers on their bays, so the numbering is Packrat's: set each bay's disk to match where yours sit. On the N4, Packrat takes the left column for the hot-swap backplane (bays 1 to 4); Jonsbo's manual doesn't say which four bays it holds.

![The Jonsbo N1 from above](images/storage-disks-case-n1.png)

![The Jonsbo N2 from the front](images/storage-disks-case-n2.png)

![The Jonsbo N3 from the front](images/storage-disks-case-n3.png)

![The Jonsbo N4 from the front](images/storage-disks-case-n4.png)

![The Jonsbo N6 from the front](images/storage-disks-case-n6.png)

The UGREEN NASync and iDX cases are drawn after UGREEN's product photos and dimensions:

| Case | Drawn | Its bays |
|---|---|---|
| NASync DXP2800, DXP2800 GT | From the front | Bays 1 and 2 stand side by side above the strip with the power button, the drive lights and the ports. The two M.2 slots are inside |
| NASync DXP4800 Plus, DXP4800 Pro, DXP4800 GT | From the front | Bays 1 to 4 stand in a row above the strip. The two M.2 slots are inside |
| NASync DXP6800 Ultra | From the front | Bays 1 to 6 stand in a row above the strip. The two M.2 slots are inside |
| NASync DXP8800 Plus, DXP8800 Ultra | From the front | Bays 1 to 8 stand in a row above the strip. The two M.2 slots are inside |
| iDX6011, iDX6011 Pro | From the front | Bays 1 to 6 stand in a row on the left, a plain panel on the right, above the strip. The two M.2 slots are inside |
| NASync DH2300, DH4300 Plus | From above, with the magnetic lid off and the front of the case at the bottom: the drives slide down into a row of slots | Bays 1 and 2 (the DH2300) or 1 to 4 (the DH4300 Plus), from the left. Each takes a 3.5-inch or a 2.5-inch drive |
| NASync DXP480T Plus | As a grid of bays: an all-flash NAS whose four M.2 slots are inside | M.2 1 to 4 |

UGREEN numbers the trays 01 to N on the case itself, from the left, and Packrat's **Bay 1**, **Bay 2**… are the same bays. The M.2 slots are listed beside the drawing as **M.2 1** and **M.2 2**.

![The UGREEN NASync DXP4800 Plus from the front, bay 2 picked](images/storage-disks-case-dxp4800.png)

![The UGREEN NASync DXP8800 Plus from the front](images/storage-disks-case-dxp8800.png)

![The UGREEN iDX6011 from the front](images/storage-disks-case-idx6011.png)

![The UGREEN NASync DH4300 Plus from above, with the lid off](images/storage-disks-case-dh4300.png)

The Fractal Design and SilverStone cases are drawn after their makers' guides and data sheets, and photos of the cases open:

| Case | Drawn | Its bays |
|---|---|---|
| Fractal Design Node 304 | From above, with the cover off and the front of the case at the bottom | Bays 1 to 6 hang in a row behind the front fans, from the left, two to a bracket |
| Fractal Design Node 804 | From above, with the cover off and the front of the case at the bottom | Two cages hang in the chamber on the right: bays 1 to 4 in the one nearer the front, 5 to 8 in the one behind it, from the left. Bays 9 and 10 on the floor, and the two 2.5-inch positions behind the front panel, aren't drawn |
| SilverStone CS380 | From the front, with the door open | Bays 1 to 8 lie flat under the two 5.25-inch bays, from the top |
| SilverStone CS381 | From the front, with the door open | Bays 1 to 4 lie flat in the left cage and 5 to 8 in the right one, from the top. The four 2.5-inch mounts are inside |
| SilverStone CS382 | From the front, with the door open | Bays 1 to 8 lie flat, from the top |
| SilverStone DS380 | From the front, with the door open | Bays 1 to 8 lie flat, from the top. The four 2.5-inch mounts are inside |

![The Fractal Design Node 804 from above](images/storage-disks-case-node804.png)

![The SilverStone CS381 from the front, with the door open](images/storage-disks-case-cs381.png)

19-inch chassis and disk shelves are drawn from the front, between the ears that hold them in the rack:

| Chassis | Its bays |
|---|---|
| Dell R620, 8 bays | 1U: 2.5-inch bays 1 to 3 on the right of the top row, 4 to 8 in the bottom row |
| Dell R620, 10 bays | 1U: 2.5-inch bays 1 to 10, five to a row |
| Dell R720, 8 bays | 2U: bays 1 to 8, four to a row, under the buttons and the optical drive |
| Dell R720, 16 bays | 2U: 2.5-inch bays 1 to 16 stand in a row on the right |
| Dell R720xd, R730xd or R740xd, 12 bays; Supermicro SC826 | 2U: bays 1 to 12, four to a row |
| Dell R720xd, R730xd or R740xd, 24 bays; Supermicro SC216 | 2U: 2.5-inch bays 1 to 24 stand in a row |
| SilverStone RM43-320-RS | 4U: bays 1 to 20, four to a row. The two 2.5-inch mounts are inside |
| Inter-Tech 4U-4424 | 4U: bays 1 to 24, four to a row. The two 2.5-inch mounts are inside |
| NetApp DS4243, DS4246 | 4U: bays 0 to 23, four to a row, as numbered on the shelf |
| Supermicro SC846 | 4U: bays 1 to 24, four to a row |
| Supermicro SC847, 36 bays | 4U: bays 1 to 24 in front, four to a row. Bays 25 to 36 are at the back |

Bays at the back, or in the tray in the middle of an R740xd, are listed beside the drawing. On the Dell servers they are options: leave them empty if yours doesn't have them.

Except on the NetApp shelves, the numbers are Packrat's: from the left, the top row first. A backplane or controller may count in another order (from the bottom row, or from 0), so set each bay's disk by where it sits, and use **Blink bay LED** to check.

![The Dell R720 with 8 bays from the front](images/storage-disks-case-r720.png)

![The Supermicro SC846 from the front](images/storage-disks-case-sc846.png)

![The Supermicro SC216 from the front](images/storage-disks-case-sc216.png)

You can rename the bays and move disks between them and the layout stays the case. Adding or removing a bay or a group makes it a layout of your own, drawn as a grid again.

A layout made from a case before Packrat drew cases doesn't say which case it is, and shows as a grid: open **Edit enclosure**, pick the case under **Case**, and save. No disk moves.

### A 10-inch rack you build

A 10-inch rack, such as a 3D-printed homelab rack, is a case you build yourself: its height in rack units (U), then the modules that fill it, from the top. Packrat draws it from the front with each disk in its real bay. The bays come from the modules, so moving a module moves its bays and the disks in them.

![A 6U rack: a Mini-ITX shelf, a vented blank, two 1U modules of four 2.5-inch bays and a plate saying NASSD, SSD 3 picked](images/storage-disks-rack.png)

The rail on the left numbers the units, U1 at the bottom as racks count. A bay shows its name, the disk's device name and what the disk is used for, like a case's. Click one for the disk's details, **Blink bay LED** and **Open disk**.

The modules Packrat knows:

| Module | Height | Its bays, seen from the front |
|---|---|---|
| 4 × 2.5-inch hot-swap | 1U | Two trays side by side, in two rows, with vents at the ends and in the middle |
| 2 × 2.5 + 1 × 3.5-inch hot-swap | 1U | Two 2.5-inch drives lying flat, stacked, with the 3.5-inch drive beside them. Comes mirrored |
| 10 × 2.5-inch hot-swap | 2U | Standing on edge in one row. Also printed with 9 or 6 bays |
| 5 × 2.5 + 3 × 3.5-inch hot-swap | 2U | Five 2.5-inch drives standing on one side, three 3.5-inch drives lying flat, stacked, on the other. Comes mirrored |
| ATX power supply + 2 × 2.5-inch | 2U | The power supply's face and two 2.5-inch drives standing beside it. Comes mirrored |
| 8 × 3.5-inch hot-swap | 3U | Lying flat, two across and four high |
| Mini-ITX shelf | 2U | No bays at the front: the PC's own drives are listed beside the drawing, under **In no slot of the enclosure** |
| Vented blank | 1U | None |
| Blank plate | 1U | None. It can say something, such as the NAS's name |
| Custom module | 1U to 4U | Yours: see below |

The hot-swap modules are drawn after their makers' photos (Nautilus Forge's, on MakerWorld). **Mirror** swaps a module's sides, for the modules printed both ways round.

A module that isn't in the list is a **Custom module**: give its height, then up to four groups of bays, left to right. Each group has how many bays it holds (24 at most in the module), their size (2.5 or 3.5-inch), whether they lie flat or stand on edge, and how many rows they're in. Packrat gives each group its share of the module's width and spreads its bays evenly there, each the size of a real drive tray.

![A 12U rack with one of each hot-swap module: 8 × 3.5-inch, a mirrored 5 × 2.5 + 3 × 3.5-inch, 9 × 2.5-inch, the power supply, 2 × 2.5 + 1 × 3.5-inch and a custom module](images/storage-disks-rack-mixed.png)

Bays are numbered across the whole rack: 3.5-inch bays are **Bay 1**, **Bay 2**…, 2.5-inch bays **SSD 1**, **SSD 2**…, left to right and top to bottom in each module, starting with the top module. A drawn 3.5-inch bay shows just its number.

### Laying it out

The first time, pick the **Vendor** and then your **Enclosure** from that vendor's list, or leave Vendor at **A layout of my own** and say how many bays the NAS has and how many sit in a row. **Lay out the enclosure** then opens the editor with the bays filled in name order; for **A 10-inch rack you build**, at the end of the Vendor list, **Build the rack** opens the rack builder (below). Later, **Edit enclosure** opens the same editor. **Start again from a case** there asks for the vendor and the enclosure, and replaces what's drawn with a case's layout or a new rack, and **Case**, shown when the bays match a known case, says which case the layout is without changing it.

![Laying out the enclosure for the first time: the Jonsbo N5 picked](images/storage-disks-new.png)

The cases Packrat knows:

| Case | Its bays |
|---|---|
| Jonsbo N1 | 5 × 3.5-inch, 1 × 2.5-inch |
| Jonsbo N2 | 5 × 3.5-inch, 1 × 2.5-inch |
| Jonsbo N3 | 8 × 3.5-inch, 1 × 2.5-inch |
| Jonsbo N4 | 6 × 3.5-inch (bays 1 to 4 on the hot-swap backplane), 2 × 2.5-inch |
| Jonsbo N5 | 12 × 3.5-inch (a backplane of 8 and one of 4), 4 × 2.5-inch |
| Jonsbo N6 | 9 bays, each for a 3.5-inch or a 2.5-inch drive |
| UGREEN NASync DH2300, DH4300 Plus | 2 or 4 bays, each for a 3.5-inch or a 2.5-inch drive |
| UGREEN NASync DXP2800, DXP2800 GT | 2 × 3.5-inch, 2 × M.2 |
| UGREEN NASync DXP4800 Plus, Pro, GT | 4 × 3.5-inch, 2 × M.2 |
| UGREEN NASync DXP6800 Ultra, iDX6011, iDX6011 Pro | 6 × 3.5-inch, 2 × M.2 |
| UGREEN NASync DXP8800 Plus, Ultra | 8 × 3.5-inch, 2 × M.2 |
| UGREEN NASync DXP480T Plus | 4 × M.2 |
| Fractal Design Node 304 | 6 × 3.5-inch |
| Fractal Design Node 804 | 8 × 3.5-inch in two cages, 2 on the floor for either size, 2 × 2.5-inch |
| SilverStone CS380, CS382 | 8 bays, each for a 3.5-inch or a 2.5-inch drive |
| SilverStone CS381 | 8 bays for either size in two cages, 4 × 2.5-inch |
| SilverStone DS380 | 8 bays for either size, 4 × 2.5-inch |
| SilverStone RM43-320-RS | 20 bays for either size, 2 × 2.5-inch |
| Dell R620, 8 or 10 bays | 8 or 10 × 2.5-inch |
| Dell R720, 8 bays | 8 × 3.5-inch |
| Dell R720, 16 bays | 16 × 2.5-inch |
| Dell R720xd, R730xd, 12 bays | 12 × 3.5-inch, 2 × 2.5-inch at the back |
| Dell R720xd, R730xd, 24 bays | 24 × 2.5-inch, 2 × 2.5-inch at the back |
| Dell R740xd, 12 bays | 12 × 3.5-inch, 4 in the middle tray, 2 at the back |
| Dell R740xd, 24 bays | 24 × 2.5-inch, 4 in the middle tray, 4 at the back |
| Inter-Tech 4U-4424 | 24 bays for either size, 2 × 2.5-inch |
| NetApp DS4243, DS4246 | 24 × 3.5-inch |
| Supermicro SC216 | 24 × 2.5-inch |
| Supermicro SC826 | 12 × 3.5-inch |
| Supermicro SC846 | 24 × 3.5-inch |
| Supermicro SC847, 36 bays | 24 × 3.5-inch in front, 12 at the back |

A case gives the groups and the bays' names. Which disk is in which bay is still yours to set: with a case picked, spinning disks start in the 3.5-inch bays (and in a case's bays that take either size), SATA SSDs in the 2.5-inch ones and NVMe disks in the M.2 slots, in name order. A case with no M.2 slots leaves NVMe disks out (add a group for them if you want them drawn). Everything a case sets can be changed in the editor.

![Editing the enclosure: a name and a disk for each bay](images/storage-disks-edit.png)

- Each bay has a name and a disk. Pick **Empty** for a bay with nothing in it. A disk can be in one bay only: the ones already placed are grayed out in the other bays' lists.
- **Bays in a row** sets how many bays the drawing puts side by side, from 1 to 24.
- **Add a bay** adds one to a group (up to 64); × removes one.
- **Add a group** adds another set of bays, such as M.2 slots or a second shelf (up to 12 groups); **Remove group** removes one.
- **Save** keeps the layout. **Remove the layout** (it asks for a second click) deletes it.

#### Building a rack

For a 10-inch rack, **Edit enclosure** opens the rack builder: the modules on the left, the rack as it will be drawn on the right, and every bay's disk underneath.

![The rack builder: the height, the modules from the top, the preview, and a disk for each bay](images/storage-disks-rack-edit.png)

- **Height** sets how many U the rack has, 1 to 12. It can't go below what the modules take.
- Each row is one module, from the top, with the U it takes (**U6–5**). Pick what it is from the list; a module taller than the room left is grayed out. A blank plate takes its text beside the list, the 10 × 2.5-inch module its number of bays, and a module that comes both ways round a **Mirror** button. ↑ and ↓ move a module up and down, and × removes it.
- A custom module opens its own panel: its height, and its groups of bays (how many, the size, lying flat or standing, the rows). **Add a group** adds one, up to four.
- U the modules don't fill are free, at the bottom of the rack; **Add a module** fills the next one with a blank plate, to change into what you need.
- **Which disk is in each bay** lists each module's bays with a disk for each. **Fill the empty bays in name order** puts the disks in no bay into the empty ones: spinning disks in the 3.5-inch bays, SATA SSDs in the 2.5-inch ones.
- Moving a module takes its disks with it. Removing one, or picking something else for it, empties its bays: their disks go back to **In no slot of the enclosure**.

The preview is laid out by the NAS as you change the rack, so what you see is what is saved.

To find which bay a disk is in, open the disk's page and use **Blink bay LED**, or read the serial number on its label.

A disk is remembered by its `/dev/disk/by-id/…` path, never by `sdX`, so it stays in its bay when device names change after a restart.

The layout is one of Packrat's own files, `/etc/packrat/enclosure.toml`. Nothing on a disk changes when you save it, so it works in [read-only mode](read-only-mode.md) too.

## All disks

The table under the enclosure lists every disk: model, size, pool and role, temperature, power-on time and SMART health. The chips above it filter by pool, **Other** (single disks), **System** and **Unassigned**. An unassigned disk has a **Format or mount…** link beside **Unassigned**, to use it on its own ([A single disk](single-disk.md)). Click a disk's name for its page: SMART details, self-tests, where it's used, **Replace…** and **Blink bay LED**.

## From the command line

`pkr enclosure` prints each group and its bays, then the disks in no bay:

```console
$ sudo pkr enclosure
A layout of my own

Front
BAY     DISK  MODEL          SIZE      USED FOR
Bay 1   sda   QEMU HARDDISK  4.0 GiB   mediaPool · data
Bay 2   sdb   QEMU HARDDISK  8.0 GiB   mediaPool · parity
Bay 3   sdc   QEMU HARDDISK  4.0 GiB   mediaPool · data
Bay 4   sdd   QEMU HARDDISK  4.0 GiB   mediaPool · data
…
Bay 15  sdo   QEMU HARDDISK  4.0 GiB   fastPool · member
Bay 16  -     -              -         empty

Shelf
BAY      DISK  MODEL          SIZE      USED FOR
Shelf 1  sdp   QEMU HARDDISK  4.0 GiB   fastPool · member
Shelf 2  sdq   QEMU HARDDISK  10.0 GiB  NASPool · mirror
Shelf 3  sdr   QEMU HARDDISK  8.0 GiB   /var/lib/docker · ext4
…

In no bay
DISK  MODEL  SIZE      USED FOR
vda   -      30.0 GiB  system · system
```

`pkr enclosure models` lists the cases, and `pkr enclosure set --model jonsbo-n5` saves a case's layout with every bay empty; the saved layout says which case it is (`model = "jonsbo-n5"`), so Storage › Disks draws it as the case. `pkr enclosure set FILE` saves a layout from a TOML file (`-` reads standard input), replacing the one there, and `pkr enclosure clear` removes it. `set` and `clear` take `--dry-run`. The file's format and an example are in [the CLI reference](cli.md#pkr-enclosure).

`pkr enclosure rack` builds a 10-inch rack, its modules from the top, and `pkr enclosure rack modules` lists them. A module keeps the disks of the same kind of module in the rack saved before, so moving or adding a module doesn't empty the others:

```console
$ sudo pkr enclosure rack --units 6 itx vent ssd4 ssd4 plate=NASSD
Saved the enclosure: 10-inch rack, 6U: 8 bays in 2 modules, 0 with a disk.
Say which disk sits in each bay under Storage › Disks › Edit enclosure, or with pkr enclosure set FILE.

$ sudo pkr enclosure rack --dry-run --units 9 itx vent ssd4 ssd4 hdd8 plate=NASSD
Would save the enclosure (10-inch rack, 9U: 16 bays in 3 modules, 8 with a disk (kept from the rack before)) in /etc/packrat/enclosure.toml, replacing the one there.
Say which disk sits in each bay under Storage › Disks › Edit enclosure, or with pkr enclosure set FILE.
```

The modules, a custom module's syntax and `pkr enclosure` for a rack are in [the CLI reference](cli.md#pkr-enclosure).

## Not yet supported

- **Other cases:** only the cases listed above and the 10-inch rack are known; any other NAS or chassis is drawn by hand. Older UGREEN models no longer sold, such as the DXP4800 and DXP6800 Pro, aren't in the list: pick the current model with the same number of bays, or lay yours out by hand.
- **A 19-inch rack you build:** the rack builder makes 10-inch racks. Of 19-inch gear, Packrat knows the chassis above, one at a time.
- **Stacked groups in a custom module:** a custom module's groups of bays sit side by side; one group can't sit above another in the same module.
- **Finding bays by itself:** Packrat doesn't read which bay a disk is in from the enclosure's hardware.

## Screenshots

`make docs-screenshots SHOTS="storage-disks-new storage-disks storage-disks-edit storage-disks-case storage-disks-case-n1 storage-disks-rack storage-disks-rack-edit storage-disks-rack-mixed"` takes them from the dev VM. `storage-disks-new` removes the enclosure first and picks the Jonsbo N5; `storage-disks` and `storage-disks-edit` save one first: 16 bays in front and the rest of the VM's disks on a shelf; `storage-disks-case` saves the Jonsbo N5 with the VM's disks in its bays in name order, and `storage-disks-case-n1`, `-n2`, `-n3`, `-n4` and `-n6` do the same for the other cases, showing the enclosure card only. `storage-disks-rack` and `storage-disks-rack-edit` save the 6U rack above with the VM's disks in its bays in name order (the card with SSD 3 picked, and the builder); `storage-disks-rack-mixed` saves a 12U rack with one of each hot-swap module. `storage-disks-case-dxp4800`, `-dxp8800`, `-idx6011` and `-dh4300` do as `storage-disks-case-n1` for one UGREEN case of each kind, and `-node804`, `-cs381`, `-r720`, `-sc846` and `-sc216` for Fractal Design, SilverStone, Dell and Supermicro ones.
