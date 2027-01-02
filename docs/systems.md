# Linked systems

Link your other Packrat systems to the one you sign in to, and open them from its [desktop](desktop.md): a backup box, an offsite NAS, a machine at another site. Each linked system's windows carry its own color and name, so a plan or a typed confirmation is never run on the wrong box. The command line reaches them too, with `pkr --system NAME`.

![The desktop's system menu: this NAS and vault-deb, with its apps](images/systems-menu.png)

## How it works

- **One sign-in.** You sign in only to this NAS. It reaches the others for you, each with a token the other system gave it when you linked them. So the other systems only have to be reachable from this NAS, over your LAN, [Tailscale, ZeroTier or WireGuard](network.md), not from your browser.
- **Full control or watch only, for each link.**
  - **Full control:** everything an admin can do there, with the same plans and typed confirmations.
  - **Watch only:** status, alerts and pages, with nothing changed. The [system's logs](logs.md) and its [containers' logs](docker.md#container-logs) aren't shown, an alert that comes from a log has no log lines, and a stack's failed update doesn't quote what its container wrote. Nor is what's inside files: a stack's `.env` values, files in Files and files in a backup can be listed, not opened or downloaded.

  The linked system keeps its own record of every link and enforces it itself, so a watch-only link can't change anything there, whatever this NAS asks.
- **A pinned certificate.** When you link, you compare the other system's certificate fingerprint with the one it shows beside its link code. From then on, this NAS talks to it only while it presents that same certificate.
- **Each system stays in charge of itself.** A linked system keeps its own mode ([read-only or managing](read-only-mode.md)), and sends its own notifications. It shows what a linked system did in its Jobs and log as `admin on vault-dev`. It can make a link watch only, or revoke it, at any time.
- **Settings:** the links are kept in `/etc/packrat/systems.toml`, which is root-only because it holds the tokens. These are Packrat's own settings, so linking works in read-only mode.

A linked system can't reach the other system's own links: no chains of links. It also can't reach logins, first-run setup, or an account's own settings such as its password, two-factor login or desktop.

## Link a system

You need a one-time **link code** from the system you want to link to, and that system's address.

1. On the other system, open **System › Systems** and, under **Let another system link to this one**, pick **At most** (Full control or Watch only), then **Make a link code**. You can also run `sudo pkr systems code` there. The code works once, for 15 minutes, and five wrong tries end it. Beside it are that system's address and its certificate fingerprint. The address is Packrat's own port (8484 unless you changed it): when you reach the page through the reverse proxy, it says so. Give the other system that address, not the proxy's name, because the fingerprint is Packrat's own certificate.
2. On the NAS you sign in to, open **System › Systems › Link another system…**. On the desktop, the same is under the system menu (the name of this NAS, top right). Enter the other system's address (`192.168.1.40`, `offsite-03.tail4b2e.ts.net` or `https://host:port`; the port is 8484 unless you give one) and the code. Pick **Full control** or **Watch only**, then **Check**.
3. Packrat reaches the other system and shows what it found: its name, its operating system and Packrat version, how it's reached (LAN, Tailscale or the internet) and its fingerprint. **Check that the fingerprint is the one the other system shows beside its code.** Pick a color for its windows, then **Link**.

![Link vault-dev? The name, system, fingerprint, access and color](images/systems-link.png)

The access you get is at most what the code allows: a code made for watch only gives a watch-only link, whatever you pick. A system that's already linked, at another address or under another name, is refused before its code is used, and the link that works keeps working.

## Open a linked system

On the desktop, the system menu lists every linked system, with how it's reached, its access, its operating system and whether it's healthy. Each linked system that's answering has buttons for its apps (Storage, Shares, Files, Docker, Backups, System monitor, Notifications, System). Click one to open that app on that system in a window.

![A Storage window on vault-deb, watch only](images/systems-window.png)

- **Colors:** a window of a linked system shows its color along the top and its name in the title bar. With links, this NAS's own windows show its name and color too. The dock's dots under an app are the colors of the systems it's open on.
- **Watch only:** a window on a watch-only link says so at the top. The other system refuses any change from it, and this NAS doesn't even send one. This NAS picks up a change of access at its next status check, with or without a window open.
- **A container's shell:** on a full-control link, Docker's terminal works in a linked system's window. It's cut as soon as your login here ends, the link is removed or made watch only, or either system goes to read-only mode.
- **Not answering:** a system that isn't answering, has another certificate, or has revoked the link, says so in the menu, with what went wrong and when it last answered. **Try again** asks every linked system at once, instead of waiting for the next check. Its windows show an error instead of its pages.
- **The top bar:** next to this NAS's name, it says how many systems are linked and how many aren't answering.

**Alerts from every system:** the bell lists this NAS's alerts and every linked system's, newest first, each with its system's name and color. Its count adds up all the open ones. Click an alert to open it in that system's Notifications. Dismiss works there too, but not on a watch-only link.

![The bell with alerts from every system](images/systems-alerts.png)

This NAS asks each linked system how it is every 30 seconds. A system that hasn't answered for 10 minutes raises an alert here, **A linked system isn't answering**, which resolves when it answers again. You set where that alert goes in [Notifications](notifications.md), like the others.

The classic view (with the side menu) always shows this NAS. Linked systems open on the desktop.

## Manage links

**System › Systems** has three parts.

![System › Systems](images/systems.png)

- **Systems this NAS can open:** each link, with its address, operating system, how it's reached, its access, its status and when it last answered. You can change three things:
  - **Access:** pick Full control or Watch only, then **Save**. More access is asked of the other system, which grants at most what it allows. If it holds this NAS to watch only, you get watch only and it says so.
  - **Color:** the swatches under the name.
  - **Remove link…** (it asks for a second click): deletes the token here, and on the other system when it answers. If it doesn't answer, Packrat says so, and the token stays there until you revoke it on that system.
- **Systems that can open this NAS:** the other side of the links, with when each was linked, when it was last used and from where.
  - **Make it watch only** works at once: changes from that system are refused from its next request. When the link is already watch only, the button reads **Hold it to watch only**.
  - **Allow full control** lets that system ask for full control again, from its own System › Systems.
  - **Revoke…** (it asks for a second click) ends the link at once.
  - **May store backup copies here:** [below](#let-a-linked-system-store-its-copies-here).
- **Let another system link to this one:** the link code, as in [Link a system](#link-a-system). **Cancel the code** drops it before it's used.

A window of a linked system can't manage links: open that system's own web UI to change its links.

**Keep linked systems on the same version.** A linked system's windows are this NAS's own web UI, talking to the other system. If the other one is newer, some buttons here may be refused: from v1.7.15, a snapshot, replication or restic run started by hand names the settings that were reviewed, which an older web UI doesn't send ("changed or needs a review"). Update this NAS too, or use the other system's own web UI until then.

## Let a linked system store its copies here

A linked system can send its ZFS copies, and the [backup of its settings](backups.md#on-a-linked-system), to a pool on this NAS. That is a permission of its own, apart from full control or watch only, and it's off until you turn it on here. The other system can't turn it on for itself, whatever its access.

Under **Systems that can open this NAS**, turn on **May store backup copies here**:

- **Pool:** where the copies go, as `POOL/replicas/NAME`.
- **At most:** the most space they may take, such as `12 TiB`. Leave it empty for no limit.
- **Always keep:** the copies this NAS never removes, whatever the other system's plans say, such as `7 daily` or `7 daily, 6 monthly`.

![System › Systems on vault-deb: vault-dev may store backup copies here](images/systems-copies.png)

Packrat shows what it will change, then makes an account for that system with rights on that one dataset, and lets it sign in over SSH with its own key for its own copies only: it can add them and [bring them back](backups.md#bring-a-copy-back). It gets no shell and no other dataset, and can't change or delete a copy once it's there. Its settings arrive encrypted, so this NAS can't read them; all of their copies are kept, and count toward **At most**. Packrat installs rclone if it's missing, which takes them in. This needs [managing mode](read-only-mode.md), and SSH open to the other system.

Then make the plan on the other system: [Send copies to a linked system](backups.md#send-copies-to-a-linked-system), or pick this NAS in [its settings backup](backups.md#on-a-linked-system). What arrives here is under [Backups › Copies from other systems](backups.md#copies-from-other-systems).

**Watch only is the safer link for a backup box.** Copies work the same, and someone who takes over the other system can't delete them through the link. With full control they could, and Packrat warns about it.

**To end it,** turn the switch off, or revoke the link: the key stops working at once. The copies stay until you remove them. A system that links again under the same name has to be allowed again, and while the earlier one's copies are here, you're asked whether it's [the same NAS, reinstalled](backups.md#hand-copies-to-a-reinstalled-system).

**Allowed before version 1.12.2?** Such a system can't keep its settings backup here, and one allowed before 1.12.1 can't bring its copies back either. An update never adds to what another system may do. To let it, open **Change…** and save, or run `pkr systems allow-copies NAME` again.

## From the command line

```
pkr systems                      the links, both ways, and a waiting link code
pkr systems code [--watch-only]  a one-time link code for another system (15 minutes)
pkr systems link ADDRESS --code CODE [--watch-only] [--color 1-6] [--fingerprint SHA256] [--yes]
pkr systems set NAME [--access full|watch] [--color 1-6]
pkr systems remove NAME          remove a link, here and on the other system
pkr systems allow NAME full|watch   the most a system that can open this NAS may do
pkr systems revoke NAME          end a system's link to this NAS
pkr systems copies [NAME]        linked systems whose copies are stored here
pkr systems allow-copies NAME --pool POOL [--limit 12T] [--always-keep daily=7]
pkr systems stop-copies NAME     take no more copies from it (the ones here stay)
pkr systems hand-over NAME --from NAME@DATE   give a reinstalled system its old copies here
pkr systems refuse-copies NAME   it isn't the one that sent the copies here
pkr systems remove-copies NAME   delete its copies here (--settings: only the ones of its settings)
pkr --system NAME …              run any command on a linked system, through this NAS
```

The commands that change a link do it at once, so they refuse `--dry-run` without sending anything. The `-copies` ones show their plan first, and take `--dry-run`. `pkr systems link` checks the other system first and shows its fingerprint. It links only after you answer `y`, or straight away when the `--fingerprint` you give matches, or with `--yes`. With `--json` it never asks, so it needs `--fingerprint` or `--yes`, and prints one JSON result.

```console
$ sudo pkr systems code        # on vault-deb
Link code: 4J3H-Z5AP-3SRB
It works once, until 3:28 AM, for full control at most.

This NAS's fingerprint (the other system shows it before linking; check it matches):
  SHA256 E5:DB:3B:D1:E6:CA:5C:79:CF:3A:5D:21:C0:22:5A:A9:8F:71:4C:34:5E:FE:DF:5D:DA:86:76:B3:23:36:74:78

$ sudo pkr systems link https://192.168.122.64:8484 --code 4J3H-Z5AP-3SRB    # on vault-dev
Link vault-deb?
  System       Debian GNU/Linux 13 (trixie) · Packrat v1.0.0
  Address      https://192.168.122.64:8484
  Reached over LAN
  Fingerprint  SHA256 E5:DB:3B:D1:E6:CA:5C:79:CF:3A:5D:21:C0:22:5A:A9:8F:71:4C:34:5E:FE:DF:5D:DA:86:76:B3:23:36:74:78
  At most      full control

Is that the fingerprint vault-deb shows beside its code? [y/N] y
Linked vault-deb (full control). Open it on the desktop, or run any command there with pkr --system vault-deb ….

$ sudo pkr systems
This NAS: vault-dev (certificate C7:91:B4:54…EB:23:1C:63)

Systems this NAS can open:
  NAME       ADDRESS              OVER  ACCESS        STATUS  LAST CONTACT
  vault-deb  192.168.122.64:8484  LAN   full control  ok      just now

Systems that can open this NAS:
  none.

$ sudo pkr --system vault-deb status | head -3
vault-deb · Packrat v1.0.0
OS           Debian GNU/Linux 13 (trixie) (debian, supported)
Kernel       6.12.121+deb13-amd64

$ sudo pkr systems allow vault-dev watch        # on vault-deb
vault-dev can now only watch this NAS.

$ sudo pkr --system vault-deb system set --theme dusk --yes    # on vault-dev
pkr: vault-deb lets vault-dev watch only: nothing can be changed here from there
```

See [the CLI reference](cli.md#pkr-systems).

## Not yet supported

- **The classic view on a linked system:** the side menu always shows this NAS. Linked systems open on the desktop, or with `pkr --system`.
- **Backups for share users:** share users don't see linked systems; their own backup functions may come later.

## Screenshots

These need a second Packrat linked to the dev VM, such as the Debian dev VM (`make vm DISTRO=debian`, `make vm-deploy DISTRO=debian`), linked as `vault-deb`. `make docs-screenshots SHOTS="systems-menu systems-alerts systems"` takes them from the dev VM. `systems-window` wants the link watch only (`pkr systems set vault-deb --access watch`). `systems-link` is taken on the other VM, with `PACKRAT_URL` set to that VM, `PACKRAT_LINK_URL` to the dev VM's address and `PACKRAT_LINK_CODE` to a fresh code made there.
