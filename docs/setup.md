# First-run setup

On a fresh install, the web UI opens **first-run setup**: seven steps that name the machine, create your admin account, show the network, take over existing storage, start file services, set up alerts, and then either start managing or stay read-only.

Open `https://<your-nas>:8484` after installing ([Getting started](getting-started.md)). While no admin account exists, every page leads to `/setup`.

## The setup code

Anybody on your network can open the web UI, so setup first asks for a **one-time code** that only the NAS itself shows. Nobody else can create the admin account before you do.

![Step 1: the setup code](images/setup-code.png)

On the NAS, run:

```console
$ sudo pkr setup code
Setup code: 7KQM-3XWD
Open the web UI and enter it to create the admin account. Or skip the web wizard with: sudo pkr admin init
```

`packratd` also writes it to its log when it starts (`journalctl -u packratd`). The code:

- lives only in memory, and is gone once the admin account exists (a restart makes a new one),
- ignores case, spaces and the hyphen,
- is throttled like logins: after 5 wrong codes from one address, each try has to wait longer (up to 15 minutes).

Prefer the terminal? `sudo pkr admin init` creates the admin account instead, and the web UI then goes straight to the login page, without the wizard.

## The steps

1. **Welcome.** Choose **Set up as new**, or **Restore from a backup** to [bring back a NAS's settings](restore-settings.md) instead of the steps below. Then the hardware Packrat found (CPU, memory, disks, network ports, system), the **hostname** (reachable as `<name>.local`) and the **time zone** (scheduled scrubs and quiet hours use it).

   ![Step 1: hardware, hostname and time zone](images/setup-welcome.png)

2. **Admin account.** Username and password (at least 8 characters). This account signs in to the web UI; it doesn't change Linux logins, sudo or SSH. Tick **Require a one-time code (TOTP)** to turn on two-factor login: setup shows a secret and an `otpauth://` link for your authenticator app and asks for a code to confirm. **Create account** creates it and logs you in.

   ![Step 2: the admin account](images/setup-admin.png)

3. **Network.** Each network port: link, speed, driver, address, whether the address came from DHCP, and which port has the default route; plus the gateway and DNS servers. This step only shows the network; set a fixed address, bonds or VLANs afterwards on the [Network page](network.md), or reserve the NAS's address in your router's DHCP settings.

   ![Step 3: the network ports](images/setup-network.png)

4. **Storage.** Pools and arrays Packrat doesn't manage yet, each with **Adopt** (already running: recorded as it is, nothing runs) or **Import** (exported ZFS pools, unassembled mdadm arrays), or **Leave alone**. **Import read-only first** (on by default) imports ZFS pools with `readonly=on` and mounts mdadm arrays read-only, so you can check your files before Packrat writes anything. A SnapRAID array found only on unmounted disks is set up later under [Storage › Import](import-and-adopt.md), which asks the questions it needs.

   ![Step 4: existing storage](images/setup-storage.png)

5. **Services.** SMB and NFS: switch on the ones you want running now; Packrat installs the package and starts the service at boot. Running services show **Running**. SSH shows its state; SFTP and rsync are turned on per user under [Users](users.md#sftp-and-rsync-over-ssh). Services you leave off stay as they are, and creating a share turns on what it needs anyway.

   ![Step 5: services](images/setup-services.png)

6. **Alerts.** **ntfy** (a push to your phone: setup suggests a hard-to-guess topic on ntfy.sh), **Email** (your SMTP server), or **Not now**. **Send a test** sends a test message to the destination as you typed it and shows whether it was delivered (or the server's error). It saves nothing: only finishing saves the alerts, and only the choice you leave selected, so testing ntfy and then picking **Not now** leaves no channel behind. Other channels and the routing table are on [Notifications](notifications.md).

   ![Step 6: alerts](images/setup-alerts.png)

7. **Review.** Everything you chose, **What Packrat will run** (the exact commands and file changes), and the same thing as `pkr` commands. If a pool you picked can't be planned (it changed since the scan, say), the review shows why, with **Try again** and **Skip it**. Finishing waits until each one is planned or skipped, and the done screen lists what was skipped.

   ![Step 7: review and finish](images/setup-review.png)

You can go back to any earlier step from the list on the left. Setup remembers your choices if you reload the page (never the passwords).

## Finishing

The review step offers two ways to finish:

- **Finish and start managing** (type `MANAGE` to confirm): Packrat switches to [managing mode](read-only-mode.md), then sets the hostname and time zone, starts the services and adopts or imports the storage you picked, and saves the alerts. If a step fails, the others still run, and the done screen lists what failed.
- **Finish in read-only mode**: Packrat saves the alerts and changes nothing else. The done screen lists the `pkr` commands for the rest, to run after you switch to managing.

If `packratd` was started with `-read-only` (the [install script](getting-started.md#with-the-install-script-development) does this; the packages don't), it can't manage yet: setup says so and offers only the read-only finish.

The done screen also offers to [back up this NAS's settings](backups.md#this-nass-settings), for when the system disk fails.

**Skip setup** (top right, once the admin account exists) finishes setup without changing anything.

## The same from the command line

| Step | `pkr` |
|---|---|
| Setup code | `sudo pkr setup code` |
| Admin account | `sudo pkr admin init`, `sudo pkr admin totp enable` |
| Hostname, time zone, services | `pkr system set --hostname vault --timezone Europe/Berlin --start smb,nfs` ([reference](cli.md#pkr-system)) |
| Network | `pkr system` |
| Storage | `pkr pool scan`, `pkr pool adopt …`, `pkr pool import …` ([Import and adopt](import-and-adopt.md)) |
| Alerts | `pkr notify set ntfy --url …` ([Notifications](notifications.md)) |
| Managing | `pkr mode manage` |

```console
$ pkr system set --hostname vault --timezone Europe/Berlin --start nfs --dry-run
Change system settings

What Packrat will run:
  hostnamectl set-hostname vault
  timedatectl set-timezone Europe/Berlin
  systemctl enable --now nfs-server

Note: Other devices find the NAS as vault.local once they look it up again. The web UI's certificate keeps the old name until it is renewed.

Note: NFS starts now and at every boot. When firewalld runs, a share's plan opens the firewall for it.

(dry run: nothing was changed)
```

## What Packrat records

`/etc/packrat/setup.toml` says how far setup got ([Configuration files](configuration.md#setuptoml)). While the account made by setup hasn't finished, logging in opens setup again where you left it. An admin made with `pkr admin init` never sees the wizard; open `/setup` yourself to use it anyway.

## After the wizard

- Set static addresses and bonds after setup on the [Network page](network.md). Choose the release channel in [System](updates.md#packrat-releases).
- Use the [Docker](docker.md) and [Tailscale](network.md#remote-access-tailscale) guides to set up those services. Packrat doesn't find or manage a UPS yet.
- The done screen's "Still to do" list can't be applied with one click; run the commands, or use the Storage pages.

## Screenshots

The setup shots come from a second, empty `packratd` on the dev VM, so the real one keeps its admin account:

```sh
dev/vm/ssh.sh 'sudo mkdir -p /tmp/pr-setup /tmp/pr-setup-state &&
  sudo systemd-run --unit=packratd-setup /usr/local/bin/packratd -config-dir /tmp/pr-setup \
    -state-dir /tmp/pr-setup-state -listen :8485 -socket /run/packrat/setup.sock &&
  sudo firewall-cmd --add-port=8485/tcp'
PACKRAT_SETUP_CODE=$(dev/vm/ssh.sh sudo /usr/local/bin/pkr --socket /run/packrat/setup.sock setup code | grep -oE '[A-Z0-9]{4}-[A-Z0-9]{4}') \
PACKRAT_URL=https://$(dev/vm/ip.sh):8485 PACKRAT_PASS=… \
  make docs-screenshots SHOTS="setup-welcome setup-admin setup-network setup-storage setup-services setup-alerts setup-review"
```

`setup-network` creates the admin account (with `PACKRAT_PASS`), so take the shots in that order. `setup-code` needs a fresh instance again (delete `/tmp/pr-setup` and restart the unit). Afterwards: `sudo systemctl stop packratd-setup`, `sudo rm -rf /tmp/pr-setup /tmp/pr-setup-state` and `sudo firewall-cmd --remove-port=8485/tcp`.
