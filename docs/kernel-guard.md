# Kernel and ZFS guard

ZFS is not part of the Linux kernel. On AlmaLinux and Debian its module is built for each kernel by DKMS (or comes as a kmod package). If a kernel update arrives before ZFS supports it, or the build fails, the new kernel becomes the boot default anyway, and after the next restart **ZFS pools don't import**.

Packrat guards against that. Without ZFS pools it still checks that the boot default can boot (each kernel's initramfs, below), so a kernel installed before the first pool, with the storage tools, is covered too; the ZFS module is checked once there are ZFS pools.

## What it checks

For every installed kernel (`/boot/vmlinuz-*`), Packrat asks `modinfo -k <kernel> zfs` whether a ZFS module exists, whether it was built for that kernel, and whether its version matches the ZFS tools (`zfs version`). It also checks that each kernel has its **initramfs** (`/boot/initramfs-<kernel>.img`, `/boot/initrd.img-<kernel>` on Debian): a kernel without one can't boot at all, ZFS or not, so it's treated like a kernel without a working module and never kept as the boot default. (On a Fedora that wasn't up to date, a kernel installed alongside the storage tools got no initramfs because dracut failed silently; GRUB then stopped at "initramfs … not found".) The note says `no initramfs`, and the message says how to rebuild it (`dracut -f --kver <kernel>`, or `update-initramfs -u -k <kernel>` on Debian); once it's there, the guard makes that kernel the default as it would after a module build. Systems that don't keep initramfs files there aren't checked for it. On AlmaLinux and Rocky, the older kernel needs the module packages the newest one has, too, or Docker won't start on it: installing Docker from Storage tools adds them to every kernel ([Docker](docker.md)).

It reads the boot default with `grubby --default-kernel` on AlmaLinux, and from GRUB's menu (`/boot/grub/grub.cfg`) on Debian (see [Debian](#debian)).

It checks when packratd starts, every 30 minutes, and about a minute after anything in `/lib/modules` or `/boot` changes (a kernel installed, a DKMS build), so an update done outside Packrat (a manual `dnf upgrade` or `apt upgrade`) is covered too.

```console
$ pkr kernel
KERNEL                                           ZFS MODULE   NOTE
6.12.0-264.22.1.el10_3.x86_64  running, default  ok 2.2.12-1
6.12.0-264.16.1.el10_3.x86_64                    missing      no ZFS module, DKMS: not built

ZFS tools 2.2.12-1 · ok: The boot default 6.12.0-264.22.1.el10_3.x86_64 has a working ZFS module.
```

An older kernel without a module, like the 264.16.1 above, is just noted: it isn't the default, and it isn't newer.

## What it does

**Managing mode.** If the boot default has no working ZFS module, Packrat makes the kernel that works the default again: the running one if it has a module, otherwise the newest one that does (`grubby --set-default /boot/vmlinuz-…`). Once the new kernel gets its module (DKMS finishes, or a fixed update arrives), Packrat makes it the default after all, unless you picked another default yourself in the meantime.

```console
$ sudo pkr kernel check
KERNEL                                           ZFS MODULE   NOTE
6.12.0-264.99.1.el10_3.x86_64                    missing      no ZFS module, DKMS: not built
6.12.0-264.22.1.el10_3.x86_64  running, default  ok 2.2.12-1
…
ZFS tools 2.2.12-1 · protected: Kernel 6.12.0-264.99.1.el10_3.x86_64 has no working ZFS module yet, so Packrat kept 6.12.0-264.22.1.el10_3.x86_64 as the boot default. It switches to 6.12.0-264.99.1.el10_3.x86_64 once the module is ready.

What Packrat changed
  4 Dec 16:23  Kept 6.12.0-264.22.1.el10_3.x86_64 as the boot default: 6.12.0-264.99.1.el10_3.x86_64 has no working ZFS module (grubby --set-default /boot/vmlinuz-6.12.0-264.22.1.el10_3.x86_64)
```

**Read-only mode.** Packrat changes nothing. It sends a critical alert saying what will happen after a restart, and the command that fixes it.

## Where you see it

- **Overview:** a banner while a kernel waits for ZFS, Packrat is holding back a kernel without a working ZFS module, or it can't verify a kernel yet (warning), and when the boot default is at risk (red).

  ![The Overview with a kernel waiting for its ZFS module](images/overview-kernel.png)

- **Alerts** ([Notifications](notifications.md)): *Boot kernel without a working ZFS module* (Critical: a restart now would leave the pools offline) and *New kernel waiting for its ZFS module* (Warning: Packrat kept the working kernel). Each sends Resolved when it's over.
- **System › Kernel and ZFS** (`/system?show=kernel`): the guard's state and each installed kernel with its ZFS module.
- **`pkr kernel`** shows the kernels and what Packrat changed; `pkr kernel check` checks now.

| State | Meaning |
|---|---|
| ok | The boot default has a working ZFS module |
| waiting | A newer kernel has no module yet; the working one stays the default |
| protected | Packrat moved the boot default back to the working kernel |
| at-risk | The boot default has no working module and Packrat can't fix it (read-only mode, or no kernel has one) |
| unverified | A version couldn't be read (`zfs version` or the module's); Packrat changes nothing and never picks such a kernel |
| unsupported | Packrat can't tell which kernel the boot loader starts (on Debian: no `/boot/grub/grub.cfg`, or GRUB's default isn't a Linux kernel's entry): Packrat only reports the modules |

## Debian

DKMS builds each new kernel's ZFS module only if that kernel's headers are installed, which the headers metapackage Storage tools installs with OpenZFS takes care of (`linux-headers-amd64`; see [Storage tools](getting-started.md#debian-13)). A minute after the module is built, the guard sees it and makes that kernel the boot default.

Debian's GRUB boots its first menu entry (`GRUB_DEFAULT=0`), which is always the newest kernel. Packrat reads the default from `/boot/grub/grub.cfg` (and `saved_entry` from `/boot/grub/grubenv` when `GRUB_DEFAULT=saved`).

To keep a working kernel, Packrat **pins** it: it writes `GRUB_DEFAULT` with that kernel's own menu entry to `/etc/default/grub.d/packrat-kernel.cfg` and runs `update-grub`. That file is read after `/etc/default/grub`, so while it pins a kernel it overrides your own `GRUB_DEFAULT`. Once the newer kernel has its module, Packrat takes the pin away (the file then holds only a comment) and GRUB boots the newest kernel again. If a still newer kernel arrives with a working module while the pin is on, that one becomes the default.

```console
$ sudo pkr kernel
KERNEL                         ZFS MODULE          NOTE
6.12.121+deb13-amd64  running  missing             no ZFS module, DKMS: installed (Differences between built and installed modules)
6.12.118+deb13-amd64  default  ok 2.3.9-0+deb13u1

ZFS tools 2.3.9-0+deb13u1 · protected: Kernel 6.12.121+deb13-amd64 has no working ZFS module yet, so Packrat kept 6.12.118+deb13-amd64 as the boot default. It switches to 6.12.121+deb13-amd64 once the module is ready.

What Packrat changed
  7 Dec 21:20  Kept 6.12.118+deb13-amd64 as the boot default: 6.12.121+deb13-amd64 has no working ZFS module (GRUB_DEFAULT in /etc/default/grub.d/packrat-kernel.cfg, update-grub)

$ cat /etc/default/grub.d/packrat-kernel.cfg
# Packrat's kernel guard: boot 6.12.118+deb13-amd64, which has a working ZFS module.
# Packrat takes this pin away once a newer kernel's ZFS module is ready.
# To undo it yourself: delete this file and run update-grub.
GRUB_DEFAULT="gnulinux-advanced-b1088dec-0364-4f31-a97f-82da2e5da011>gnulinux-6.12.118+deb13-amd64-advanced-b1088dec-0364-4f31-a97f-82da2e5da011"
```

To choose a kernel yourself while a pin is on, delete the file and run `sudo update-grub`, then set your own `GRUB_DEFAULT`. Packrat notices that the default changed and stops tracking. In read-only mode the alert gives the line to write to the file.

## Fedora

Fedora boots through GRUB with Boot Loader Specification entries, and Packrat reads and sets the boot default with grubby, as on AlmaLinux. Fedora's `/boot` is usually a Btrfs subvolume of the root, so grubby names kernels `/boot/boot/vmlinuz-…`; Packrat reads the version from the name either way.

A kernel newer than OpenZFS supports usually never gets installed: OpenZFS's Fedora package conflicts with it, so dnf skips it ([System updates](updates.md#fedora)). The guard is there for the rest: a supported kernel whose module didn't build. On the Fedora dev VM, with the newest kernel's module hidden (`dev/vm/scenarios/fedora-kernel-guard.sh break`):

```console
$ sudo pkr kernel
…
ZFS tools 2.4.5-1 · protected: Kernel 7.3.8-300.fc45.x86_64 has no working ZFS module yet, so Packrat kept 7.2.11-300.fc45.x86_64 as the boot default. It switches to 7.3.8-300.fc45.x86_64 once the module is ready.

What Packrat changed
  11 Dec 19:04  Kept 7.2.11-300.fc45.x86_64 as the boot default: 7.3.8-300.fc45.x86_64 has no working ZFS module (grubby --set-default /boot/vmlinuz-7.2.11-300.fc45.x86_64)
```

The VM then boots 7.2.11 with its pool; once the module is back, the guard makes 7.3.8 the default again within a minute.

## Not yet supported

- Boot loaders other than GRUB (systemd-boot), and GRUB set up without `update-grub` / `grub-mkconfig`.
- Rebuilding a failed DKMS module, and holding kernel updates back before they install (on Fedora, OpenZFS's package does that for kernels newer than it supports). [System updates](updates.md) installed by Packrat run the guard as soon as dnf or apt ends.
