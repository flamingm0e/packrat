# Network

Open **Network** in the menu, or go to `/network`. Network changes apply with a **60-second rollback**: unless you confirm a change from wherever you reach the NAS afterwards, the old settings come back by themselves.

Packrat changes the network through **NetworkManager** (EL10: AlmaLinux, Rocky). Changing the network needs [managing mode](read-only-mode.md); in read-only mode you can still see every plan.

## The page

The page is laid out like Backups and Jobs: a list on the left, and what you pick on the right. The list has four groups:

- **Interfaces:** the network ports, bonds and VLANs ([below](#ports-and-bonds)).
- **Protection:** the [firewall](#firewall).
- **Remote access:** [Tailscale](#remote-access-tailscale), [ZeroTier](#remote-access-zerotier), [NetBird](#remote-access-netbird), the [WireGuard server](#remote-access-wireguard), and each [connection to another site](#remote-access-connect-to-another-site) (the WireGuard client). With no connection yet, a **Connect to another site** row opens the form to make one.
- **Services:** [Dynamic DNS](#dynamic-dns), the [reverse proxy](#reverse-proxy) and [Pangolin](#pangolin).

Each row has a dot for its state (green: fine; amber or red: needs a look; grey: off or not set up), its name and kind, and one line of what it's doing. The filters above show one group, or **Needs attention**; the search finds an interface, an address or a name. Pick a row to see it and change it on the right; pick it again to go back to the summary. The address follows what you picked (`/network?show=fw`, `?show=if:eth0`, `?show=site:offsite`), so you can link to it. On a phone, the list comes first and what you pick opens below it.

With nothing picked, the right side shows a summary: how many interfaces are up, whether the firewall is on, the ways in from outside (Tailscale, ZeroTier, NetBird, the WireGuard server) and the names (Dynamic DNS, the proxy's names, what Pangolin publishes through this site); what **needs attention**; the **ways to reach this NAS** (each address on your network, a proxy name pointing at Packrat, its Tailscale name, its address on each ZeroTier network, its NetBird name, its WireGuard address, a Pangolin name that goes to Packrat); and who's **connected now** (SMB, NFS and SSH clients, as `pkr net clients` lists them).

**Add…** makes a **bond**, a **VLAN**, a **connection to another site**, a **ZeroTier network** (join one by its ID), a **WireGuard device** (on the WireGuard server), a **reverse proxy name** or, once [Pangolin's API key](#publish-apps-from-here) is saved, a **Pangolin resource**. Tailscale, ZeroTier, the WireGuard server, connections to other sites, Dynamic DNS, the reverse proxy and Pangolin are always in the list, even when off or not set up: pick one to set it up.

![The Network page: the list (eth0, the bond bond0 and its ports, the firewall, Tailscale, the WireGuard server, a connection to another site, Dynamic DNS, the reverse proxy) beside the summary](images/network.png)

## Ports and bonds

Each port, bond and VLAN is a row under **Interfaces**: its link, what it is (Ethernet, a bond, a VLAN, or a port of a bond), its addresses, whether it carries the default route, its speed and its traffic now. The line under the page's title shows the host name, the gateway and the DNS servers in use. Docker's bridges and virtual ports aren't listed.

Pick one to see its settings: **DHCP** or **Static**, the IPv4 address with its prefix and the gateway (static only), the DNS servers and search domain, and the MTU (empty: automatic), plus its MAC address and its NetworkManager profile. A port of a bond has no settings of its own: change the bond. A port with **no profile yet** (a spare port: on Debian, the move to NetworkManager makes profiles only for the ports that had settings) gets one when you first save **DHCP** or **Static** for it (`pkr net set eth2 --dhcp`); the plan says so, it comes up at boot from then on, and like any change it's undone if you don't keep it.

```console
$ pkr net
PORT   KIND                             LINK  IPV4           ADDRESS             MTU   NOTE
eth0   ethernet                         up    dhcp           192.168.122.55/24   1500  default route
bond0  bond active-backup (eth1, eth2)  up    dhcp           192.168.122.137/24  1500
eth1   ethernet                         up    port of bond0  -                   1500
eth2   ethernet                         up    port of bond0  -                   1500

Gateway 192.168.122.1 · DNS 192.168.122.1
```

## Change a port

Change the fields; the plan appears under them as you type: each setting before and after, the warnings, and the commands. Press **Apply with rollback**.

![Changing eth0 to a static address: the plan, with a warning that the address moves](images/network-static.png)

With DHCP, DNS servers you enter replace the ones DHCP hands out; leave the field empty to use DHCP's. A static address without a gateway on the port that carries the default route leaves the NAS unable to reach other networks (updates, cloud backups, alerts): the plan warns about it. Settings that can't work are refused: a gateway outside the address's network, the NAS's own address as its gateway, the network's broadcast address, or a DNS server that isn't an IPv4 address.

```console
$ sudo pkr net set eth1 --static 192.168.122.201/24 --dns 9.9.9.9 --search home.arpa
Change eth1

  IPv4           DHCP → static
  Address        — → 192.168.122.201/24
  DNS servers    — → 9.9.9.9
  Search domain  — → home.arpa

What Packrat will run (in a NetworkManager checkpoint):
  nmcli connection modify uuid 3cb4a086-7c1b-3c14-86aa-5fdc4c362b35 ipv4.method manual ipv4.addresses 192.168.122.201/24 ipv4.gateway "" ipv4.ignore-auto-dns no ipv4.dns 9.9.9.9 ipv4.dns-search home.arpa
  nmcli connection up uuid 3cb4a086-7c1b-3c14-86aa-5fdc4c362b35

Note: Applied with a 60-second rollback: if the change isn't confirmed in time, NetworkManager puts the old settings back by itself.

Apply this plan? [y/N] y

Applying…
Applied. Check that you can still reach the NAS (a new SSH session, or the web UI).
Type keep within 58 seconds to keep the new settings; anything else, or nothing, puts the old ones back.
(From elsewhere: pkr net confirm tlXkVdc2ZvKxNdlC3BN3qR2D257fl8Ql)

Keep? keep
Kept: the new settings stay.
```

`pkr net set` changes only what you pass: `--dhcp` or `--static ADDRESS/PREFIX`, `--gateway GW` (`none` for none), `--dns A,B` (`dhcp` for DHCP's), `--search A,B` (search domains, comma-separated; `none` for none), `--mtu N` or `--mtu auto`.

## The 60-second rollback

Before it changes anything, Packrat makes a NetworkManager **checkpoint** with a 60-second timeout, then changes the profiles. If the change isn't confirmed within those 60 seconds, **NetworkManager itself** puts every profile and port back as it was, even if Packrat or your browser are gone. Packrat reserves the last five seconds for rollback. If the commands run out of time, it stops applying changes and requests rollback. If the checkpoint expired or rollback could not be confirmed, check connectivity and the current addresses before trying again.

When the time is up, Packrat compares the settings with what they were before the change, and says that the old settings are back only when they match. If it can't tell, it says so: check the settings yourself. After a change that moved the address, the page at the old address may need up to half a minute to answer again.

Only one change waits at a time. While NetworkManager holds a checkpoint for another change, Packrat refuses to apply a new one, so the first never loses its rollback: that is a change of Packrat's own that isn't kept or undone yet (also one made just before packratd restarted, which the page no longer shows), or one made in another tool such as Cockpit. It's over within a few minutes at most; apply again then.

How you confirm depends on where you are:

- **The web UI, at an address that stays:** a box at the top of the page, above the list, counts down; press **Keep these settings** (or **Undo now**).
- **The web UI, when the address moves** (a new static address, or DHCP instead of static on the port you use): the box shows a link to the NAS's new address, like `https://192.168.122.210:8484/network/confirm#…`. Open it and press **Keep these settings**. It needs no login (the code in the link is the proof); log in there afterwards. Without the link (an address you didn't know in advance, such as a new DHCP lease), log in at the new address: the Network page shows the same box, and **Keep these settings** works there too, since reaching the NAS and logging in is the proof. Your browser may warn about the certificate at the new address first: the NAS's certificate names the addresses it had when it was made.
- **A terminal:** `pkr` waits until the change is in place (a port that gets its address from DHCP can take a few seconds), then asks you to type `keep`. Check first that a new SSH session still works. If your session is cut off, you can't answer, and the old settings come back. From another session: `pkr net confirm` (as root on the NAS; elsewhere with the code), or `pkr net undo`.

```console
$ sudo pkr net set eth0 --mtu 1400 --yes --json   # a script: nobody confirms
$ sleep 65; pkr net
…
Change: eth0 · MTU 1400 · rolled-back
```

Only one change can wait at a time. With `--yes --json`, `pkr` applies and prints the result, with the code to confirm (`pkr net confirm <code>`); nothing confirms it by itself.

## Bonds

A bond joins two or more ports into one link: for more speed with **LACP (802.3ad)**, which needs the switch ports set up as one link aggregation group, or for a spare link with **active-backup**, which works with any switch. **Balance-alb** spreads traffic without switch support.

Press **Add…** › **Bond**, pick the ports and the mode, and the bond's address (DHCP or static). The ports' own profiles are switched off, not deleted, so they come back when you take the bond apart. With DHCP the bond uses the first port's MAC address, so a DHCP reservation for that port still applies.

![Making a bond of eth1 and eth2: the ports, the mode, and the plan](images/network-bond.png)

```console
$ sudo pkr net bond bond0 --ports eth1,eth2 --mode active-backup --dhcp
Make the bond bond0

  Bond           — → bond0 · active-backup · eth1 + eth2
  Address        — → DHCP

What Packrat will run (in a NetworkManager checkpoint):
  nmcli connection add type bond con-name bond0 ifname bond0 bond.options mode=active-backup,miimon=100 ipv4.method auto ipv4.addresses "" ipv4.gateway "" ipv4.ignore-auto-dns no ipv4.dns "" ipv4.dns-search "" connection.autoconnect-ports 1
  nmcli connection add type ethernet con-name bond0-eth1 ifname eth1 controller bond0 port-type bond
  nmcli connection add type ethernet con-name bond0-eth2 ifname eth2 controller bond0 port-type bond
  nmcli connection modify uuid 3cb4a086-7c1b-3c14-86aa-5fdc4c362b35 connection.autoconnect no
  nmcli connection modify uuid 58f6a583-0b83-31e1-a9b2-8728ec94f582 connection.autoconnect no
  nmcli connection up id bond0
  nmcli connection up id bond0-eth1
  nmcli connection up id bond0-eth2
…
```

To take a bond apart, pick it and press **Take the bond apart…** (or `pkr net unbond bond0`): the bond and its port profiles are deleted, and each port's own profile is switched back on. A port that had no profile of its own before gets NetworkManager's default (DHCP), if NetworkManager is set up to make one.

## VLANs

A VLAN is a separate network on the same cable, told apart by its ID (1 to 4094). Your switch, or your router, sends it to the NAS **tagged**. The NAS gets its own address on it, as on any port: for example a network for cameras or for guests, kept apart from the main one.

Press **Add…** › **VLAN**, pick the port or bond it rides on, give the VLAN ID as set on your switch, and its address (DHCP or static). The VLAN is named after its port and ID, such as `eth2.20` or `bond0.20`, and appears as its own row in the list. The port keeps its own settings. Like every change here, it applies with the [60-second rollback](#the-60-second-rollback). A gateway on the VLAN can take the default route from its port, so leave it empty unless the VLAN is how the NAS reaches the internet.

![Making VLAN 20 on eth2: the port, the ID, the address, and the plan](images/network-vlan.png)

```console
$ sudo pkr net vlan eth2 --id 20 --static 10.20.0.15/24
Make the VLAN eth2.20

  VLAN           — → eth2.20 · VLAN 20 on eth2
  Address        — → 10.20.0.15/24

What Packrat will run (in a NetworkManager checkpoint):
  nmcli connection add type vlan con-name eth2.20 ifname eth2.20 dev eth2 id 20 ipv4.method manual ipv4.addresses 10.20.0.15/24 …
  nmcli connection up id eth2.20
…
Keep? Kept: the new settings stay.
```

To remove a VLAN, pick it in the list and press **Remove the VLAN…** (or `pkr net unvlan eth2.20`). Its port isn't touched.

## Debian: moving to NetworkManager

Packrat changes the network through NetworkManager. A Debian system set up by the server installer uses **ifupdown** (`/etc/network/interfaces`) instead, and Debian's cloud images use **netplan** with systemd-networkd. On either, the Network page says so and offers **Move to NetworkManager**, once. It lists each port with its settings now (DHCP or static, address, gateway, DNS) and, after **Review the move…**, shows everything it will run.

![Network on Debian with netplan: the move to NetworkManager reviewed](images/network-move.png)

The move, in order:

1. Copies the old setup to `/etc/packrat/backup/network-<date>-<time>.tar.gz` (`/etc/netplan`, or `/etc/network`).
2. Installs NetworkManager if it's missing, with `no-auto-default=*` (`/etc/NetworkManager/conf.d/10-packrat.conf`) so it doesn't start DHCP on ports nobody set up.
3. Starts a **restore timer**: unless you keep the move within **2 minutes**, `packratd -restore-network` puts the backed-up files back, stops NetworkManager and starts the old setup again. NetworkManager's own 60-second rollback can't protect the move, since NetworkManager isn't in charge until it's done.
4. Recreates each port as a NetworkManager profile, retires the old setup (netplan: its files go, cloud-init stops writing new ones, systemd-networkd stops; ifupdown: `ifdown`, then `/etc/network/interfaces` keeps only loopback), and brings the ports up.

Then **Keep these settings** (or `pkr net confirm`) stops the timer and disables the old service. **Undo now** puts the old setup back at once. If putting it back fails, the change shows **failed** with the reason instead of saying it rolled back; `journalctl -u packrat-netmove-restore.service` shows each step. When the backed-up files themselves can't be restored, the restore starts NetworkManager again with the move's settings, so the NAS stays reachable at the address it has after the move. From then on every change works as above, with the 60-second rollback.

**The address.** From netplan, a DHCP port keeps its address: NetworkManager asks with the same client ID as systemd-networkd. From ifupdown, a DHCP port **may get a new address**, because ifupdown's DHCP client (dhcpcd) identifies itself differently. The review warns about it and offers **Keep … (static)** per port, which makes the current address static in the new profile. Otherwise find the NAS at its new address (the console shows it, or your router's DHCP list), log in there, and press **Keep these settings** on the Network page within the 2 minutes, or run `sudo pkr net confirm` at the console. If nobody keeps it, the timer brings the old setup back. Have a console (or a keyboard and screen) at hand in case: the restore puts the old setup back, but only the network can take you to Keep.

Packrat moves plain ports only. A bond, bridge or VLAN in the old setup, or settings in `/etc/network/interfaces.d`, stop the move with an explanation: set up NetworkManager by hand in that case.

```console
$ sudo pkr net move --dry-run
Move to NetworkManager: enp3s0

  enp3s0         netplan: DHCP → NetworkManager: DHCP

What Packrat will run (with a timer that puts the old setup back unless you keep it):
  mkdir -p /etc/packrat/backup
  tar -czf /etc/packrat/backup/network-20261207-182942.tar.gz -C / etc/netplan
  ~ /etc/NetworkManager/conf.d/10-packrat.conf
  apt-get update
  env DEBIAN_FRONTEND=noninteractive apt-get install -y network-manager
  systemctl enable --now NetworkManager
  systemd-run --unit=packrat-netmove-restore --on-active=120 --timer-property=RemainAfterElapse=no --timer-property=AccuracySec=1s --property=Type=oneshot --description=Packrat: put the old network setup back unless the move is kept -- /usr/local/bin/packratd -restore-network /etc/packrat/backup/network-20261207-182942.tar.gz -from netplan -ports enp3s0
  nmcli connection add type ethernet con-name enp3s0 ifname enp3s0 connection.autoconnect yes connection.uuid 08c1f12d-9307-5fd3-8483-0ce549dcecb9 ipv4.method auto ipv4.dhcp-client-id duid
  rm -f /etc/netplan/50-cloud-init.yaml
  ~ /etc/cloud/cloud.cfg.d/99-packrat-network.cfg
  netplan apply
  systemctl stop systemd-networkd.socket systemd-networkd.service
  nmcli device set enp3s0 managed yes
  nmcli connection up uuid 08c1f12d-9307-5fd3-8483-0ce549dcecb9
…
(dry run: nothing was changed)
```

On an ifupdown system, `pkr net move --static enp3s0` keeps enp3s0's address as static.

## Firewall

Packrat works with the firewall that's running: **firewalld** (EL10, and Debian when you've installed it), or **ufw** when it's active and firewalld isn't (Debian, see [ufw](#ufw)). A default Debian install has no firewall at all: the Firewall row says no firewall is installed, nothing filters, and there's nothing to open. With firewalld, Packrat reads:

- whether firewalld is installed and running, and its **default zone**;
- the services and ports that zone allows;
- what Packrat's shares and users need: `samba` for SMB shares; `nfs`, `mountd` and `rpc-bind` for NFS shares; `ssh` for users with SFTP or rsync; port 8210 for [other computers' backups](backups.md#other-computers), always from this NAS's own networks only;
- which services Packrat opened itself.

**Packrat turns the firewall on only when you ask** (see [Turn the firewall on](#turn-the-firewall-on)): a firewall that blocks by default could cut off your shares, so it's a reviewed change with a rollback, never something Packrat does by itself. While it's off, share and user changes don't touch it.

### Turn the firewall on

When firewalld is off (or not installed: a default Debian install has no firewall), the **Firewall** offers **Turn on the firewall…**. It shows the plan first:

- **Allowed from anywhere:** SSH and the web UI's port (8484 by default), so you can't lock yourself out.
- **The file services** your shares and users need: SMB and NFS, from anywhere or from your local networks only ([below](#smb-and-nfs-from-local-networks-only)).
- When you turn the firewall back on, Packrat removes its obsolete file-sharing rules. Check for other permanent rules that might allow wider access. Docker also publishes container ports independently of these rules.
- On Debian, Packrat temporarily masks firewalld during installation so the package cannot start it early. The rollback timer starts after installation, before Packrat unmasks and starts the service.

![Turning the firewall on: what it allows, the rollback, the commands](images/network-firewall-on.png)

**Turn on with rollback** turns it on with a **60-second rollback**, as network changes do: a timer (`packrat-firewall-rollback`) turns firewalld off again unless you keep the change. The Firewall asks **Can you still see this page?** with a countdown and **Keep the firewall on**. If you can't reach the page, do nothing: the firewall turns itself off, even if Packrat stops. The Firewall panel checks the timer while it counts down and reports when the firewall has turned off. If a step fails after firewalld starts (a rule that can't be added, say), Packrat turns firewalld off again at once and stops the timer, so there's nothing to keep; the error says what failed. Fix it and turn it on again.

**Turn off…** turns firewalld off again (`systemctl disable --now firewalld`), now and at boot. Its rules stay, for the next time it's turned on.

```console
$ sudo pkr firewall on --yes
  $ systemd-run --unit=packrat-firewall-rollback --on-active=60s --timer-property=AccuracySec=1s … systemctl disable --now firewalld
  $ systemctl enable --now firewalld
  $ firewall-cmd --zone=public --add-service=ssh
  $ firewall-cmd --permanent --zone=public --add-service=ssh
  $ firewall-cmd --zone=public --add-port=8484/tcp
  $ firewall-cmd --permanent --zone=public --add-port=8484/tcp

The firewall is on. Keep it within 60 seconds (pkr firewall keep, or in the web UI), or it turns off again by itself.
$ sudo pkr firewall keep --yes
Kept: the firewall stays on.
```

If ufw is the firewall (Debian), Packrat leaves it as it is and works with it ([ufw](#ufw)); it doesn't offer to turn firewalld on beside it.

### SMB and NFS from local networks only

While firewalld runs, the Firewall asks **Who can reach the file services (SMB, NFS)**: **Anyone who can reach the NAS**, or **Only local networks**. Local networks lists the NAS's own networks (container and VPN bridges left out), ticked; **Add** another one by its network address, like `10.8.0.0/24` (an address inside it, like `10.8.0.7/24`, is refused with the network to write instead). **Review…** shows the plan.

![Who can reach SMB and NFS: only local networks, the NAS's networks ticked](images/network-firewall-lan.png)

With local networks only, Packrat allows SMB and NFS with a **rich rule** per network in the default zone (`rule family="ipv4" source address="192.168.1.0/24" service name="samba" accept`) instead of the service for everyone, and removes the rule for everyone it added before. SSH and the web UI stay as they are, so this can't lock you out; SFTP and rsync run over SSH, so they stay reachable too. Machines on other networks lose SMB and NFS. New shares follow the setting. If someone else allowed SMB or NFS for everyone in the zone, Packrat leaves that rule alone and the plan warns that the service stays reachable from every network until you remove it.

```console
$ sudo pkr firewall set --lan-only 192.168.1.0/24 --dry-run
What Packrat will run:
  firewall-cmd --zone=public --add-rich-rule=rule family="ipv4" source address="192.168.1.0/24" service name="samba" accept
  firewall-cmd --permanent --zone=public --add-rich-rule=rule family="ipv4" source address="192.168.1.0/24" service name="samba" accept
  firewall-cmd --zone=public --remove-service=samba
  firewall-cmd --permanent --zone=public --remove-service=samba
$ sudo pkr firewall set --anyone --yes
```

This needs firewalld: with ufw, add limited rules yourself (`ufw allow from 192.168.1.0/24 to any app Samba`); Packrat keeps a limited rule as it is.

**When firewalld runs**, every share or user plan that needs a service allows it in the default zone, both now and permanently (`firewall-cmd --zone=public --add-service=…` and `firewall-cmd --permanent --zone=public --add-service=…`, so no reload drops your own rules). It adds only the copy that's missing: if you already allowed a service permanently, Packrat adds just the one for now. When nothing needs a service any more, Packrat removes it again, but **only what Packrat added, in the zone it added it to**. Services you allowed yourself stay, even if you change the default zone later. Packrat never changes the default zone, ports or other rules. A rule Packrat added in a zone that is no longer the default shows with its zone, like `nfs (public)`.

```console
$ pkr firewall
Firewall           firewalld, running
Default zone       public
Allowed services   cockpit dhcpv6-client samba ssh
Allowed ports      8484/tcp
Opened by Packrat  samba

What shares and SSH need:
SERVICE  FOR                      STATUS
samba    SMB shares               allowed
ssh      SFTP and rsync over SSH  allowed
```

A plan shows the firewall changes with everything else:

```console
$ pkr share set family --nfs --dry-run
…
  firewall-cmd --zone=public --add-service=mountd
  firewall-cmd --permanent --zone=public --add-service=mountd
  firewall-cmd --zone=public --add-service=nfs
  firewall-cmd --permanent --zone=public --add-service=nfs
  firewall-cmd --zone=public --add-service=rpc-bind
  firewall-cmd --permanent --zone=public --add-service=rpc-bind

Note: Firewall: allows mountd, nfs and rpc-bind in the public zone, for NFS shares.
```

The web UI's own port (8484 by default) is opened by the `.rpm` or `.deb` when it's installed while firewalld (or ufw) runs, unless a rule allows it already. The package records the rules it added (with firewalld's zone) in `/var/lib/packrat/package-firewall`, and removing it deletes only those. If you turn a firewall on later, allow it yourself (`firewall-cmd --permanent --add-port=8484/tcp`, or `ufw allow 8484/tcp`), or you lose the web UI.

**NFS on Debian.** Debian's mountd listens on a random port, which no firewall rule can follow, so NFSv3 clients couldn't mount through one. When a firewall runs and an NFS share needs mountd, the share's plan pins it to port 20048 (as on AlmaLinux, where firewalld's `mountd` service expects it): it writes `[mountd] port=20048` to `/etc/nfs.conf.d/packrat-mountd.conf` and restarts mountd. NFSv4 clients need only port 2049.

### ufw

When ufw is active (and firewalld isn't running), Packrat adds ufw rules for the ports each service needs, tagged so they're recognizably its own: `samba` 139/tcp and 445/tcp, `nfs` 2049/tcp, `mountd` 20048, `rpc-bind` 111, `ssh` 22/tcp. A service is allowed when every one of its ports has an allow rule for everyone, whoever added it (the `Samba` and `OpenSSH` app profiles count). A rule limited to some sources or to one interface (`ufw allow from 192.0.2.10 to any app Samba`, `ufw allow in on eth1 to any port 2049`) shows as **Allowed only from 192.0.2.10** (or **only on eth1**): Packrat takes that as a deliberate restriction, keeps it, and adds no rule for everyone; the plan says so. Allow other clients with ufw yourself if they need the service. The Firewall panel lists such rules with their limit, like `Samba (from 192.0.2.10)`. When nothing needs a service any more, Packrat deletes only the rules it recorded adding, tagged `packrat: …`. It never enables or disables ufw, changes its default policies, or touches other rules. Packrat never installs ufw either: it uses it when you do.

```console
$ sudo pkr share create media --path /NASPool/photos --smb --nfs --everyone rw --nfs-clients 192.168.122.0/24=rw --yes
…
  ~ /etc/nfs.conf.d/packrat-mountd.conf
  $ systemctl try-restart nfs-mountd
  $ ufw allow 20048 comment packrat: mountd
  $ ufw allow 2049/tcp comment packrat: nfs
  $ ufw allow 111 comment packrat: rpc-bind
  $ ufw allow 139/tcp comment packrat: samba
  $ ufw allow 445/tcp comment packrat: samba
  ~ /etc/packrat/shares.toml

Done.

$ sudo pkr firewall
Firewall           ufw, active
Allowed services   mountd nfs rpc-bind samba ssh
Allowed ports      111 139/tcp 20048 2049/tcp 22/tcp 445/tcp
Opened by Packrat  mountd, nfs, rpc-bind, samba

Note: Docker publishes container ports past ufw: a port a container publishes can be reached whatever ufw's rules say. Publish only what should be reachable, or bind it to 127.0.0.1.
```

**Docker and ufw.** Docker writes its own rules for the ports containers publish, ahead of ufw's, so a published port is reachable whatever ufw says. The Firewall panel and `pkr firewall` warn about it when Docker is installed. Publish only what should be reachable, or bind a port to 127.0.0.1 in the stack.

## Remote access: Tailscale

If a login server change fails, Packrat reports the error even when the old connection is still running. Check the server and try again.

**Tailscale** reaches the NAS from anywhere without opening ports on your router: [Tailscale](https://tailscale.com) connects it to your own private network (a *tailnet*) with your other devices.

1. **Set up Tailscale…** shows the plan, then runs it as a job: it adds Tailscale's package repository (`pkgs.tailscale.com`; dnf or apt checks the packages against Tailscale's signing key), installs `tailscale` and starts `tailscaled`. The optional **Login server** is for your own [Headscale](https://headscale.net) server instead of Tailscale's.
2. When the job is done, Packrat signs in with `tailscale up --hostname=<this NAS> --accept-dns=false`, as the plan showed, and shows the link Tailscale gives: **Open the sign-in page** (or **Copy the link** to open it on another device), sign in and approve the NAS. The Tailscale panel notices when it's done.
3. **Connected** shows the NAS's Tailscale addresses, its name on the tailnet, the tailnet, how many of your devices are online, and how to reach the web UI and SMB from them.
4. Below them, the **devices** on your tailnet, online first: each one's name and system, its Tailscale address, **Online** or when it was last seen, and how the NAS reaches it:
   - **Direct** and the address it talks to: straight to the device, the fastest path.
   - **Relay** and a relay region (such as `dfw`): through one of Tailscale's relay servers, because neither end could reach the other directly (often a strict router or mobile network). It works, but slower.
   - **Idle**: no traffic lately, so Tailscale hasn't picked a path yet. Use the device (or `tailscale ping NAME` on the NAS) and it changes.

   A device that offers itself as an **exit node**, or routes other networks to the tailnet, says so under its name.

`--accept-dns=false` keeps Tailscale from taking over the NAS's own DNS settings; reach your other devices by their Tailscale address or full name. While it isn't connected, the Tailscale panel shows what Tailscale says is wrong (a sign-in error, an unreachable login server).

![Network: Tailscale connected, with its address, the devices on the tailnet, and what the NAS shares: its network, active, and an exit node waiting for approval](images/network-tailscale.png)

**Disconnect…** leaves the tailnet but stays signed in, so connecting again needs no new sign-in and keeps every setting (the login server, what's shared). **Remove Tailscale…** runs a job that signs the NAS out, stops `tailscaled`, removes the package and its repository (remove the NAS from your Tailscale admin console's devices too).

**With the firewall:** once Tailscale runs, the firewall's **Only local networks** list offers Tailscale's networks (`100.64.0.0/10` and `fd7a:115c:a1e0::/48`), so SMB and NFS can be limited to your LAN and your tailnet. SSH and the web UI are reachable over Tailscale whatever the setting.

### Share your network, or be an exit node

By default your tailnet's devices reach only the NAS. Under **Share with your tailnet**, press **Share…** (or **Change…**) and pick:

- **This NAS's network**, and **Other networks** the NAS can reach (such as a VLAN), written like `192.168.20.0/24`: your devices reach everything on them through the NAS, also what can't run Tailscale (a printer, a camera). Tailscale calls this a *subnet router*. Devices there see the traffic as the NAS's own, so nothing changes on them or on your router.
- **Offer as an exit node:** a device that picks the NAS as its exit node sends all its internet traffic through the NAS and your internet connection. The NAS's own traffic doesn't change.

![The sharing form: this NAS's network, other networks, and the exit node](images/network-tailscale-share.png)

**Review…** shows the plan. Packrat turns on forwarding in `/etc/sysctl.d/90-packrat-tailscale.conf` (IPv6 only for an exit node or an IPv6 network), then runs `tailscale set`.

**Then approve it.** Tailscale uses nothing new until you do, and the panel says **Waiting for approval** until then, and **Active** after:

- **Tailscale:** in the [admin console](https://login.tailscale.com/admin/machines), find the NAS, open **Edit route settings** and turn on what you shared.
- **Headscale 0.30 or newer:** `headscale nodes routes list` shows the NAS's ID, then `headscale nodes routes set ID …` with the whole list.
- **Headscale before 0.30:** `headscale nodes list-routes` shows the NAS's ID, then `headscale nodes approve-routes --identifier ID --routes …` with the whole list.

The panel and `pkr tailscale` show both commands with your networks filled in. Give the whole list each time: it replaces what was approved before.

With Headscale, a network can say **Not confirmed** instead. Before version 0.30, Headscale doesn't tell the NAS that its network is approved when no rule in your policy lets the NAS itself reach it, so Packrat can't know. If `headscale nodes list-routes` shows the network as approved, it works and there's nothing to do. To have the panel say **Active**, update Headscale to 0.30 or newer, or add a policy rule that lets the NAS reach the network.

Linux devices use shared networks only after `tailscale set --accept-routes`; other systems do by themselves. If you're on a network with the same addresses as the one you share (many homes use `192.168.1.0/24`), your device may talk to the wrong one.

To stop, clear the choices, or run `pkr tailscale share --off`. Forwarding stays on until the next restart, and after it if the WireGuard server or Docker needs it.

**If it's active but nothing gets through:**

- **firewalld** lets it pass when the NAS's port is in the default zone, as it is unless you moved it. In another zone, or with the zone's `forward` setting off, firewalld blocks it, and Packrat doesn't change that.
- **A kernel module is missing** (AlmaLinux and Rocky): the panel says so. Installing Tailscale can add the module for a newer kernel than the one running, so restart the NAS.

Packrat doesn't make the NAS *use* another device's exit node or networks: that would redirect the NAS's own traffic.

```console
$ sudo pkr tailscale share --routes 192.168.1.0/24 --exit-node
What Packrat will run:
  ~ /etc/sysctl.d/90-packrat-tailscale.conf
    # The NAS shares networks with the tailnet, or is an exit node. Written by Packrat.
    net.ipv4.ip_forward = 1
    net.ipv6.conf.all.forwarding = 1
  sysctl -p /etc/sysctl.d/90-packrat-tailscale.conf
  tailscale set --advertise-routes=192.168.1.0/24 --advertise-exit-node=true
…
Apply this plan? [y/N] y

Shared.

Approve it in Tailscale's admin console (vault-dev, Edit route settings): https://login.tailscale.com/admin/machines
```

### Tailscale from a terminal

```console
$ sudo pkr tailscale setup --yes --wait
Started job 2 (Set up Tailscale). Follow it with: pkr job show 2
  01:26:09  running · add Tailscale's repository
  01:26:25  running · install tailscale
  01:26:45  running · start tailscaled
  01:27:05  done · All steps done

Next, sign in: pkr tailscale up
$ sudo pkr tailscale up --yes
What Packrat will run:
  tailscale up --hostname=vault-dev --accept-dns=false --timeout=15s

Sign in to add this NAS to your tailnet: https://login.tailscale.com/a/…
Waiting for the sign-in (Ctrl-C stops waiting; the link stays valid: pkr tailscale shows it)…
Connected: vault-dev.tail1b2c3.ts.net (100.101.102.103 fd7a:115c:a1e0::1)
```

`pkr tailscale up --auth-key` asks for an auth key from the Tailscale admin console instead of giving a link (it goes to `tailscale` on its standard input, never on a command line); `--login-server https://…` uses your Headscale server. `pkr tailscale down` disconnects, `pkr tailscale remove` removes it, and `pkr tailscale` shows the state.

## Remote access: ZeroTier

**ZeroTier** puts the NAS on your [ZeroTier](https://www.zerotier.com) networks, beside your other devices, without opening ports on your router. A network is run by a *controller*: ZeroTier Central (`my.zerotier.com`), or your own. If ZeroTier is already installed, Packrat finds it and shows its networks as they are: nothing is reinstalled or rejoined.

1. **Set up ZeroTier…** shows the plan, then runs it as a job: it adds ZeroTier's package repository (`download.zerotier.com`; dnf or apt checks the packages against ZeroTier's signing key), installs `zerotier-one` and starts it. ZeroTier publishes no packages for AlmaLinux 10 (EL10) yet, so EL10 uses its EL9 packages; Packrat was checked with them on AlmaLinux 10 with SELinux enforcing. Type a **Network ID** (16 characters, such as `8056c2e21c000001`) to join it once the job is done, or leave it empty and join later. The network is joined only if the setup job finishes successfully: if the job is canceled or fails, nothing is joined, and the panel (or `pkr`) says so. Join it once ZeroTier is set up.
2. The NAS asks to join, and **waits for approval**: in ZeroTier Central (**Open ZeroTier Central**) or your own controller, open the network, find the NAS's member (its **node ID**, shown with **Copy the node ID**) and tick **Auth**. The panel notices when it's done.
3. **Online** shows the node ID, the port (`9993/udp`) and version, then each **network**: its name and ID, the NAS's address on it and its interface (`zt…`), the routes its controller hands out, and its status (**Connected**, **Waiting for approval**, **No such network** …).

![Network: ZeroTier waiting for approval on a network, with the node ID to authorize](images/network-zerotier-approve.png)

**Join a network…** (also under **Add…** › **ZeroTier network**) joins another by its ID. Two settings go with each network:

- **Use the network's routes** (on by default): the routes its controller hands out, to reach other networks behind it. Global and default routes are never used (`allowGlobal=0`, `allowDefault=0`): ZeroTier can't take over the NAS's internet traffic. A subnet the network assigns, or a route it hands out, that overlaps one of the NAS's own networks is flagged on the network (once for each subnet), because traffic for your LAN could go over ZeroTier: give the network a different subnet or change the route in the controller, or stop using its routes. With its routes off, ZeroTier puts neither its addresses nor its routes on the NAS, so nothing is flagged.
- **Use the network's DNS** (off by default): ZeroTier applies a network's DNS servers through systemd-resolved; without it (AlmaLinux's default) they're not used.

**Stop using its routes… / Use its routes…** and **Use its DNS… / Stop using its DNS…** change them later; **Leave…** leaves a network (the controller still lists the NAS as a member: remove it there if it's for good).

![Network: ZeroTier online on home-mesh, with its address, routes and peers](images/network-zerotier.png)

Below the networks, the **peers** the NAS talks to: each one's node ID, how it's reached (**Direct** and the address, or **Relay** through ZeroTier's root servers while no direct path is found), latency and version. ZeroTier's own service knows peers by node ID only; their names live in your controller. The root servers themselves are left out.

**Remove ZeroTier…** runs a job that leaves every network, stops `zerotier-one` and removes it and its repository. Its identity stays in `/var/lib/zerotier-one`, so setting it up again keeps the same node ID (and the controller's approval). Packrat has to read which networks the NAS is on to leave them, so removal is refused while `zerotier-one` is stopped or doesn't answer: start it (`systemctl start zerotier-one`) and plan the removal again.

**License:** ZeroTier One is free for non-commercial use; commercial use needs a ZeroTier plan (its license is Source-Available, Non-Commercial). The plan says so before anything is installed.

**With the firewall:** each ZeroTier network the NAS is on joins the firewall's **Only local networks** list (as **ZeroTier (zt…)**), so SMB and NFS can be limited to your LAN and your ZeroTier networks. Nothing opens on your router: ZeroTier finds its way out over UDP 9993.

From a terminal:

```console
$ sudo pkr zerotier setup --join 6e515186fb1ff4de --yes --wait
…
Started job 58 (Set up ZeroTier). Follow it with: pkr job show 58
  06:42:21  waiting
  06:42:26  running · install zerotier-one
  06:42:36  running · start zerotier-one
  06:42:56  done · All steps done

6e515186fb1ff4de: asking its controller. Approve node 6e515186fb in the network's controller (ZeroTier Central, or your own); pkr zerotier shows when it's connected.
$ pkr zerotier
ZeroTier  online
Node ID   6e515186fb
Port      9993/udp
Version   1.16.2

NETWORK           NAME       STATUS     ADDRESSES        INTERFACE   ROUTES                                           DNS
6e515186fb1ff4de  home-mesh  connected  10.147.17.28/24  zt5cve44rf  10.147.17.0/24, 192.168.50.0/24 via 10.147.17.1  not used
```

`pkr zerotier join ID` joins another network, `pkr zerotier set ID --use-routes on|off --use-dns on|off` changes its settings, `pkr zerotier leave ID` leaves it, `pkr zerotier peers` lists the peers and `pkr zerotier remove` removes ZeroTier.

## Remote access: NetBird

**NetBird** puts the NAS on your [NetBird](https://netbird.io) network, a WireGuard mesh with your other devices, without opening ports on your router. The network is run by a *management server*: NetBird's cloud (`app.netbird.io`), or your own. If NetBird is already installed, Packrat finds it and shows its peers as they are: nothing is reinstalled or signed in again.

1. **Set up NetBird…** shows the plan, then runs it as a job: it adds NetBird's package repository (`pkgs.netbird.io`; on AlmaLinux and Fedora dnf checks the repository's signed metadata, on Debian apt checks it against NetBird's signing key), installs `netbird` and starts its service. With the plan you choose how it connects next:
   - **Management server:** your own (`https://netbird.example.com`), or empty for NetBird's cloud.
   - **Setup key** (optional): from **Setup Keys** in the NetBird dashboard. With one, the NAS signs in by itself; without, NetBird gives a link. The key goes to `netbird` on standard input and isn't kept.
   - **Use the network's routes** (on by default): networks other peers route, as the dashboard grants them. An exit node is never used, so the NAS's internet traffic stays on its own network.
   - **Use NetBird's DNS** (off by default): off, the NAS keeps its own DNS servers (`--disable-dns`), as with Tailscale.
2. Without a setup key, the panel shows the **sign-in link**: open it (or **Copy** it to another device), sign in with your NetBird account, or your own server's sign-in, and approve the NAS. The panel notices when it's done. The link works for 15 minutes; **get a new one** if it runs out. Packrat keeps `netbird up` running in the background while the sign-in waits.
3. **Connected** shows the NAS's name and address on the NetBird network (interface `wt0`), the management server, signal and relays, version and the routes in use, then the **peers**.

![Network: NetBird waiting for the sign-in, with the link to open](images/network-netbird-signin.png)

The **peers** are the other devices the NAS may reach: each one's name, NetBird address, whether it's connected, its latency, and how it's reached (**Direct** and where, or **Relayed** through a NetBird relay while no direct path is found). NetBird connects to a peer when there's traffic for it, so an idle peer isn't offline. Which peers may reach the NAS is set by the **access control policies** in your NetBird dashboard, not here.

![Network: NetBird connected to a management server, with a peer reached directly](images/network-netbird.png)

Each connection applies both DNS and route settings, including when you turn either back on. If NetBird returns no link or connection within 30 seconds, Packrat cancels the pending sign-in. Check the management server and try again.

**Disconnect…** disconnects from the NetBird network; the NAS stays signed in, so **Connect…** brings it back without a new sign-in. **Remove NetBird…** runs a job that removes the NAS from the NetBird network (`netbird deregister`: it leaves your dashboard's peers), stops the service and removes `netbird` and its repository.

**With the firewall:** NetBird puts `wt0` in firewalld's **trusted** zone and filters what reaches the NAS from its peers itself, with your dashboard's access policies. Its network shows in the firewall's **Only local networks** list as **NetBird (wt0)**. NetBird's WireGuard uses UDP 51820, or another port when Packrat's [WireGuard server](#remote-access-wireguard) holds it; nothing opens on your router either way.

From a terminal:

```console
$ printf 'y\n' | sudo pkr netbird up --management-url http://192.168.122.213:8090
What Packrat will run:
  netbird up --hostname=vault-dev --management-url=http://192.168.122.213:8090 --disable-dns --disable-client-routes=false --no-browser
…
Sign in to add this NAS to your NetBird network: http://192.168.122.213:8090/oauth2/device?user_code=FSPG-RSTG
Waiting for the sign-in (Ctrl-C stops waiting; the link stays valid for 15 minutes: pkr netbird shows it)…
Connected: vault-dev.netbird.selfhosted (100.75.142.217/16)
$ pkr netbird peers
PEER    ADDRESS         STATUS     CONNECTION               LATENCY  ROUTES
laptop  100.75.179.239  connected  direct 172.17.0.4:51820  0.1 ms   -
```

`pkr netbird setup` sets it up, `pkr netbird up --setup-key` signs in with a setup key instead of the link, `pkr netbird down` disconnects and `pkr netbird remove` removes NetBird. See [`pkr netbird`](cli.md#pkr-netbird).

## Remote access: WireGuard

**WireGuard** is a VPN server on the NAS, with no outside service: your devices connect straight to it. Unlike Tailscale, it needs a **UDP port forwarded on your router** to the NAS, and a name for your public address ([Dynamic DNS](#dynamic-dns)) unless it never changes.

Setup requires an unused `wg0` interface and an unused `/etc/wireguard/wg0.conf` path. If a step before the installation job fails (writing the forwarding file, say), Packrat removes `wg0.conf` and its record again, so you can retry right away. If the installation job fails, use **Remove WireGuard…** or `pkr wireguard remove` to clear the setup before trying again. Removal deletes the server key and disconnects its devices. A failed peer reload restores the previous configuration file.

1. Pick **WireGuard server** in the list, set the **Port** (UDP, 51820 by default), the **VPN network** (10.8.0.0/24: the NAS is its first address), whether **Devices reach** the NAS only or your LAN too, and the **Endpoint** devices dial (the dynamic DNS name, if one is set, is filled in). **Set up WireGuard…** shows the plan.
2. Packrat writes `/etc/wireguard/wg0.conf` with a new key for the NAS (root only), then a job installs `wireguard-tools` and `nftables` and starts `wg-quick@wg0`. While firewalld runs, it allows the port too.
3. Forward the UDP port on your router to the NAS.

With **the NAS and my LAN**, the NAS forwards the devices' traffic to the LAN (`net.ipv4.ip_forward = 1` in `/etc/sysctl.d/90-packrat-wireguard.conf`), and it leaves as the NAS's own: a NAT rule `wg-quick` adds while WireGuard runs and removes when it stops.

![The WireGuard server picked: on, with two devices](images/network-wireguard.png)

**Add device** takes a name (like `alex-phone`), gives the device the next free address and shows its config: **Download** the `.conf` file or **Copy the text** into the device's WireGuard app ("Create from file" or "Add empty tunnel"). The config holds the device's private key: **Packrat shows it this once and doesn't keep it**. Lost it? Remove the device and add it again. The list shows each device's address and when it last connected. **Remove…** cuts a device off at once; **Remove WireGuard…** stops the server and deletes its config and key (`wireguard-tools` stays installed).

Keys are made inside Packrat (X25519, the standard library's): none is ever on a command line, in a plan, in a job's history or in a log. `/etc/packrat/wireguard.toml` keeps public keys only.

```console
$ sudo pkr wireguard setup --endpoint home.duckdns.org --reach-lan 192.168.1.0/24 --yes --wait
  02:10:51  running · install wireguard-tools
  02:11:06  running · start WireGuard
  02:11:26  done · All steps done
$ sudo pkr wireguard peer add alex-laptop --out alex-laptop.conf --yes
alex-laptop's config is in alex-laptop.conf (only you can read it). Import it into the device's WireGuard app, then delete it: it holds the device's private key, which Packrat doesn't keep.
$ sudo pkr wireguard
WireGuard      running
Endpoint       home.duckdns.org:51820 (UDP)
VPN network    10.8.0.0/24 (the NAS: 10.8.0.1)
Devices reach  the NAS and 192.168.1.0/24

DEVICE       ADDRESS   LAST SEEN
alex-laptop  10.8.0.2  just now
```

## Remote access: connect to another site

**Connect to another site** makes the NAS a WireGuard **client** of a server somewhere else: a backup box at another house, or a VPS. The NAS then reaches the networks behind that server, for a [replication plan](backups.md) or a [sync job](sync.md) to a host there, without opening anything on your router. It's a **split tunnel**: only the networks you list go through it. The NAS's own internet traffic, your LAN and the web UI stay as they are. This works with or without the [WireGuard server](#remote-access-wireguard) above.

You need the config file the other side made for this NAS: a normal WireGuard `.conf` with this NAS's private key and address under `[Interface]`, and the server's key, address (`Endpoint`) and networks (`AllowedIPs`) under one `[Peer]`.

1. If `wireguard-tools` isn't installed yet (the WireGuard server installs it), the form offers **Install it…**: a short job (`pkr wireguard install`).
2. Press **Add…** › **Connection to another site**, give the connection a name (like `offsite`), and paste the config, **Upload a file…**, or **Fill in by hand** (this NAS's private key and tunnel address, the other side's public key and endpoint, the networks to reach, the keepalive, an optional preshared key).
3. **Review…** shows what Packrat read (the other side, this NAS's address in the tunnel, the networks it reaches, the keepalive) and the plan. Packrat picks the first free interface from `wg1` to `wg9`.
4. **Connect with rollback** writes `/etc/wireguard/wg1.conf` (root only), puts `wg1` in firewalld's **drop** zone, and brings it up with a **60-second rollback**, as network changes do. The connection asks **Can you still see this page? Keep the connection**, with the handshake and a countdown. If you do nothing, a timer (`packrat-wg1-rollback`) takes the connection down again by itself, even if Packrat stops. **Undo now** takes it down at once; a connection that was never kept is removed.

![The review of a new connection, vps](images/network-wireguard-connect.png)

What Packrat refuses, and why:

- **A full tunnel.** `AllowedIPs = 0.0.0.0/0` or `::/0` (or anything broader than a /8, or a /16 for IPv6) would send all of the NAS's traffic to the other side. Replace it with the other site's networks, such as `10.50.0.0/24`.
- **A network that overlaps one the NAS already uses**: its own networks (your LAN, Docker's bridges), Tailscale's, the WireGuard server's VPN network and the LAN its devices reach, or another connection's.
- **Commands.** `PreUp`, `PostUp`, `PreDown` and `PostDown` run as root, so Packrat doesn't take them from an imported config. Other settings it doesn't use (like `Table`) are refused too, naming the line.
- More than one `[Peer]`: make one connection per server.

Packrat leaves out a `DNS =` line, so the NAS keeps its own DNS, and a `ListenPort`, since the NAS only dials out. Without a `PersistentKeepalive` it sets 25 seconds, so the connection stays up behind NAT and Packrat notices when it stops. The plan says so in each case.

**Nothing comes in.** In the drop zone, the other site can't open connections to the NAS (not even ping or SSH), while the NAS's own connections out get their replies. If firewalld is off, the plan warns that the other site may reach services on the NAS. Turning the [firewall](#firewall) on adds all saved client interfaces to the drop zone immediately and at boot. If startup or the initial rule checks fail, Packrat tries to turn the firewall back off immediately.

![The connection offsite picked: connected, its other side, networks, address in the tunnel and last handshake](images/network-wireguard-client.png)

Each pending connection has its own countdown. Only **Keep the connection** (`pkr wireguard keep NAME`) enables it at boot. A reboot during the countdown leaves it down.

**Connect** (`pkr wireguard reconnect NAME`) checks the saved file and the current networks again. Review the routes and firewall warnings before connecting. If the file has changed, restore the original or import the connection again. Server setup also checks saved client networks for conflicts.

Each connection is a row under **Remote access**, with its interface, the other side and the last handshake; pick it to see the networks it reaches, this NAS's address in the tunnel and what the firewall does with it. **Disconnect** takes it down, now and at boot, and keeps its config; **Connect** brings it up again, with the rollback; **Remove…** takes it down and deletes its config. A connection that should be up and isn't, or that has had no handshake for **10 minutes**, raises an alert ([Notifications](notifications.md)).

The private key (and a preshared key) is only in `/etc/wireguard/wgN.conf`, root only: Packrat never shows it again, and it's never in a plan, a log or `/etc/packrat/wireguard-connections.toml`.

```console
$ sudo pkr wireguard connect vps --conf ~/full.conf --dry-run
pkr: invalid request: AllowedIPs = 0.0.0.0/0 would send all of the NAS's traffic through the tunnel. Packrat connects only to the networks you list, so the NAS stays reachable on your LAN: replace it with the other site's networks, such as 10.50.0.0/24
$ sudo pkr wireguard connect offsite --conf ~/offsite.conf --yes
Connection              offsite (wg1)
Other side              10.99.0.2:51820
This NAS in the tunnel  10.20.0.2/32
Reaches                 10.20.0.0/24, 10.50.0.0/24
Keepalive               every 25 s

What Packrat will run:
  ~ /etc/wireguard/wg1.conf   (this NAS's key and the other side's; root only)
  firewall-cmd --permanent --zone=drop --add-interface=wg1
  firewall-cmd --zone=drop --add-interface=wg1
  systemctl disable wg-quick@wg1
  systemd-run --unit=packrat-wg1-rollback --on-active=60s --timer-property=AccuracySec=1s --description=Packrat: take the WireGuard connection down again unless it is kept systemctl disable --now wg-quick@wg1
  systemctl start wg-quick@wg1

Note: Routes 10.20.0.0/24, 10.50.0.0/24 through the tunnel. Everything else stays as it is.

Note: The firewall puts wg1 in the drop zone: the other site can't open connections to the NAS, and the NAS's own connections out get their replies.

Note: Applies with a 60-second rollback: unless you keep it, wg1 comes down again by itself, even if Packrat stops.

Note: DNS = 10.20.0.1 is left out, so the NAS keeps its own DNS.

wg1 is up. Keep it within 60 seconds, or it comes down again by itself:
  pkr wireguard keep offsite
$ sudo pkr wireguard keep offsite --yes
What Packrat will run:
  systemctl enable wg-quick@wg1
  systemctl stop packrat-wg1-rollback.timer

Note: Keeps offsite connected.

Done.
$ sudo pkr wireguard connections
CONNECTION  INTERFACE  OTHER SIDE       REACHES                     STATE      LAST HANDSHAKE
offsite     wg1        10.99.0.2:51820  10.20.0.0/24, 10.50.0.0/24  connected  just now
```

Not kept in time, the list says `not kept in time: down`; `pkr wireguard reconnect offsite` brings it up again with the rollback. `pkr wireguard disconnect`, `undo` and `remove-connection` match the buttons.

## Dynamic DNS

When you switch providers, Packrat waits for any check in progress to finish before changing the saved token.

**Dynamic DNS** keeps a name (like `home.duckdns.org`) pointing at your home's public address, which your internet provider may change: WireGuard's endpoint, or anything you reach from outside. Pick the **Provider**, the **Name** and its **Token**, then **Save and update now**:

- **DuckDNS:** your `<name>.duckdns.org` and the token from duckdns.org.
- **Cloudflare:** a name in one of your zones and an API token that can edit the zone's DNS (Zone · DNS · Edit). Packrat finds the zone, updates the name's A record, or makes one (not proxied).
- **Another:** any provider's update URL, with `{ip}` where the address goes (`https://…/update?host=…&key=…&ip={ip}`).

The token (or the URL, which usually holds one) is kept root-only in `/etc/packrat/secrets/ddns.token` and never shown again. Packrat itself checks the public IPv4 address every 5 minutes (by asking `https://1.1.1.1/cdn-cgi/trace`) and updates the name when it changes, and once a day; nothing is installed. The Dynamic DNS row and panel show the address the name points at, the last check and when the address last changed. An update that fails shows its reason and sends an alert ([Notifications](notifications.md)). **Turn off** removes the token; the name keeps its last address at the provider. Packrat updates the name only in managing mode.

```console
$ sudo pkr ddns set --provider duckdns --name home.duckdns.org
DuckDNS token (empty: keep the saved one):
home.duckdns.org points at 203.0.113.48 (checked 2:12AM).
$ sudo pkr ddns
$ sudo pkr ddns update
$ sudo pkr ddns off
```

## Reverse proxy

A Docker port bound to loopback can also block startup. If the install job fails before Caddy is installed, turn the proxy off from its panel or with `pkr proxy off` and retry. Packrat validates route changes and restores the previous Caddyfile if validation or reload fails. If Caddy took the change but Packrat can't save it to `/etc/packrat/proxy.toml` (a full or read-only disk, say), Packrat puts the previous Caddyfile back and reloads Caddy, so Caddy keeps serving what the panel shows (a failed save when turning the proxy off starts Caddy again). The error says whether putting it back worked.

The **reverse proxy** gives your apps friendly names with HTTPS: `jellyfin.home.example.org` instead of `192.168.1.10:8096`. Packrat runs **Caddy** on ports 80 and 443, passes each name on to its app, and keeps the certificates up to date. It's off until you turn it on.

![The reverse proxy on, with four names: two ask for a sign-in, one is Packrat's own web UI](images/network-proxy.png)

**Turn on the reverse proxy…** shows the plan, then runs a job that installs Caddy from your distribution (EPEL on AlmaLinux, which Packrat enables if needed; Debian's and Fedora's own archives), writes `/etc/caddy/Caddyfile`, starts Caddy, and allows `http` and `https` while firewalld runs. Packrat **won't turn it on while another program holds port 80 or 443**, such as Nginx Proxy Manager in a container or a web server: the reverse proxy's panel names it instead. Keep using that one, or stop it first.

Once it's on, add a **name**, where it **goes to**, and its **certificate**:

- **Goes to:** pick Packrat itself or a container's published web port (for a container on the host's network, the ports it listens on), or give **another address** (`192.168.1.30:8123`). For a container, Packrat checks whether the port answers HTTPS and fills in `https://` itself; if the app doesn't answer (it's still starting, say), it goes by the port number. For another address of an app that serves HTTPS itself, use `https://…` (with `pkr proxy add` and `set`, always); Caddy doesn't check that app's own certificate, which is usually self-signed.
- **Public (Let's Encrypt):** for a name in a domain you own. Let's Encrypt checks it from the internet, so the name must point at your public address ([Dynamic DNS](#dynamic-dns)) and your router must forward TCP ports 80 and 443 to the NAS. Names like `nas.lan` can't have one.
- **Public, proved with DNS:** a Let's Encrypt certificate without opening any port to the internet. Packrat proves the name with a short-lived DNS record at Cloudflare or DuckDNS, so the name can lead to the NAS's home address. Set up the provider first: see [Proving names with DNS](#proving-names-with-dns).
- **Home only:** Caddy signs the name with its own certificate authority. **Download** its root certificate from the reverse proxy's panel (or `pkr proxy root --out FILE`) and install it once on each device as a trusted root; then they trust every home-only name. The name must lead to the NAS on your network: add it to your router's DNS.

The list shows each name's certificate and until when it's valid (Caddy renews them by itself; Packrat renews the ones proved with DNS), or *not issued yet*. **Edit…** changes where a name goes, its certificate or its [sign-in](#sign-in-in-front-of-apps), after a review (`pkr proxy set NAME --to HOST:PORT`, or `--public`, `--home`, `--by-dns`); a new certificate kind gets its certificate again. **Remove the name…**, under **Edit…**, stops serving it. **Turn off…** stops Caddy and closes ports 80 and 443; the names are kept for when you turn it back on, and Caddy stays installed. Packrat rewrites the whole Caddyfile on each change, so don't edit it by hand.

Caddy serves HTTP/1.1 and HTTP/2, not HTTP/3. With HTTP/3, browsers' connections to Caddy could go stale, and a page (Packrat's own, through its name) stopped loading until Caddy reloaded. A Caddyfile written by an earlier release is brought up to date once packratd starts, and Caddy restarts for it: a reload would keep HTTP/3's listener open. Every name is unreachable for about a second. Packrat sees who signs in through a name as the computer Caddy forwards, so each one has its own [failed-login limit](web-ui.md#logging-in).

```console
$ sudo pkr proxy on --wait
What Packrat will run:
  dnf install -y epel-release
  dnf install -y caddy
  ~ /etc/caddy/Caddyfile
    # Network > Reverse proxy. Written by Packrat from /etc/packrat/proxy.toml:
    # changes here are replaced. Use the Network page or pkr proxy.
  systemctl enable caddy
  systemctl restart caddy
  firewall-cmd --zone=public --add-service=http
  …

Note: Runs as a job. Caddy serves ports 80 and 443; add names for your apps once it's on.

Note: Caddy comes from EPEL, which Packrat enables if it isn't already.

Apply this plan? [y/N] y

Started job 2 (Turn on the reverse proxy). Follow it with: pkr job show 2
  02:36:39  running · enable EPEL (Caddy comes from it)
  02:36:54  running · install caddy
  02:37:14  done · All steps done
$ sudo pkr proxy add nas.lan --to https://127.0.0.1:8484 --home
$ sudo pkr proxy
Reverse proxy  on

NAME     GOES TO                 CERTIFICATE
nas.lan  https://127.0.0.1:8484  home only · valid to 12 Dec 2026
$ sudo pkr proxy root --out nas-root.crt
```

### Proving names with DNS

Let's Encrypt normally checks a name by connecting to it from the internet, over ports 80 and 443. **Proved with DNS**, it checks a TXT record instead: Packrat adds the record at your DNS provider, waits until the provider's name servers answer it, lets Let's Encrypt check it, and removes it again. Nothing needs to be open to the internet, and the name can point at the NAS's home address (`192.168.1.10`), so it works only at home (or over [Tailscale](#remote-access-tailscale) or [WireGuard](#remote-access-wireguard)) but with a certificate every device trusts.

Packrat gets these certificates itself, then Caddy serves them. Caddy from your distribution has no DNS providers built in, so Packrat doesn't install a different Caddy.

![The reverse proxy's DNS provider form: DuckDNS, with a token](images/network-proxy-dns.png)

Under **Proving names with DNS**, **Set up…** asks for:

- **Provider:** **Cloudflare** (any domain whose DNS it hosts) or **DuckDNS** (names under your `duckdns.org` domains, such as `photos.home.duckdns.org`).
- **Token:** for Cloudflare, an API token with *Zone · DNS · Edit* on the zone, made under **My Profile › API Tokens** or under the account's **API Tokens** (not the Global API Key). Before saving, Packrat checks that the token can see the zone. For DuckDNS, your account's token. It's kept root-only on the NAS (`/etc/packrat/secrets/proxy-dns.token`) and never shown again. If [Dynamic DNS](#dynamic-dns) uses the same provider, tick **Use Dynamic DNS's token** instead.

Then add a name with **Public, proved with DNS**. Packrat makes a Let's Encrypt account for the NAS the first time, accepting Let's Encrypt's subscriber agreement. The name shows *getting it…* for a minute or two, then joins the Caddyfile once its certificate is there, and Caddy serves it. Make sure the name leads to the NAS where you use it: a record at the provider pointing at the NAS's address, or your router's DNS.

Packrat checks every hour and renews each certificate 30 days before it runs out. When an attempt fails, the name shows why (Let's Encrypt's own reason, or the provider's). If Caddy can't load a new certificate (its reload fails), the name says so and Packrat tries loading it again on its next look, without getting another. A TXT record Packrat couldn't remove afterwards is listed under **Proving names with DNS**; it tries again every hour for a day, or you can delete it at the provider. Packrat tries again after an hour, or straight away with **Try again now** (`pkr proxy renew NAME`). A failure while the name has no certificate, or less than 14 days left, sends an alert ([Notifications](notifications.md)). **Turn off** removes the provider's token; it's refused while a name is still proved with DNS.

The certificate and its key are in `/etc/caddy/packrat/NAME.pem`, readable by root and Caddy only. Removing the name removes the file.

```console
$ sudo pkr proxy dns duckdns
DuckDNS token (empty: keep the saved one):
Saved. Add a name with --by-dns: pkr proxy add NAME --to HOST:PORT --by-dns
$ sudo pkr proxy add photos.home.duckdns.org --to 127.0.0.1:2283 --by-dns --yes
What Packrat will run:
  ~ /etc/caddy/Caddyfile
    …
    # photos.home.duckdns.org: waiting for its certificate
  caddy validate --config /etc/caddy/Caddyfile
  systemctl reload caddy

Note: Packrat gets a certificate from Let's Encrypt, proving the name with a DNS record at DuckDNS: no port needs to be open to the internet. photos.home.duckdns.org works once it has one, usually within a few minutes; Packrat renews it 30 days before it runs out.

Note: photos.home.duckdns.org must lead to this NAS where you use it: your router's DNS, or a record at DuckDNS pointing at the NAS's address.

Done.
$ sudo pkr proxy
Reverse proxy  on

NAME                     GOES TO                 CERTIFICATE
nas.lan                  https://127.0.0.1:8484  home only · valid to 14 Dec 2026
photos.home.duckdns.org  127.0.0.1:2283          public, by DNS · valid to 13 Mar 2027

Names proved with DNS: DuckDNS, with its own token.
```

### Sign-in in front of apps

For apps without a login of their own, or with one you'd rather not use: a name can ask for a sign-in with [Pocket ID](https://pocket-id.org), or another OpenID Connect provider, before it opens the app. You choose for each name, and who may open it. The names can be on any domains, home-only names too.

Packrat runs **oauth2-proxy** for this: it downloads its release from GitHub (`github.com/oauth2-proxy/oauth2-proxy`), checks it against the checksum Packrat has for it, and runs it as `packrat-signin.service`, a user of its own with no privileges that listens on the NAS itself only (`127.0.0.1:41800`). Packrat updates it with its own releases.

#### Set it up

![The form for sign-in in front of apps, with the callback URLs to add in Pocket ID](images/network-proxy-signin.png)

Under **Sign-in in front of apps**, **Set up…**:

1. Pick the **Provider** and give **its address** (`https://id.example.com`). The NAS must trust its certificate, so a *home only* name from this reverse proxy won't do for it.
2. In Pocket ID, add an OIDC client with the callback URLs Packrat shows, and turn on PKCE. There's one for each domain your names are on, with a wildcard (`https://*.home.example.org/oauth2/callback`). Another provider gets one for each name. When you later add a name on a new domain, the review says which callback it needs.
3. Copy the client's **Client ID** and **Client secret** into Packrat.
4. **A sign-in lasts** 24 hours to 30 days. Someone you remove in Pocket ID, or from a group, can still open the apps until this ends.
5. **API key** (optional, Pocket ID only): lets you pick groups and people from a list. Give it only `users:read` and `groups:read`. Without it, you type them.

**In Pocket ID, email addresses must be verified.** Only people whose address is verified can sign in, and Pocket ID doesn't verify any, or show that it hasn't, until you turn that on: in its email settings, set **Email verification** to **Optional** (this needs a mail server set up there). Then, under **Users**, open each person and tick **Email address is verified**. With an API key, Packrat names the people whose address isn't, here and on each name.

6. **Phone app's client ID** (optional): for an app that signs in with the provider itself, [below](#phone-apps-that-sign-in-themselves).

**Check and review** asks the provider whether it answers, then shows the plan; it runs as a job. No name asks for a sign-in yet.

#### Ask for it on a name

![A name's settings: it requires a sign-in, for one group and one person](images/network-proxy-rule.png)

**Edit…** on a name, then **Require sign-in**:

- **Who may open it:** the groups and people you pick (being in one of the groups, or being one of the people, is enough), or **anyone** the provider lets sign in. People are matched by email address, which must be [verified in Pocket ID](#set-it-up); Packrat warns about those who aren't.
- **Tell the app who signed in:** for apps that can take a login from a proxy (*proxy authentication*, *header* or *trusted header* login), so nobody signs in twice. The app gets the username in `Remote-User`, or the header it wants (`X-WebAuth-User` for Grafana, say), with `Remote-Email` and `Remote-Groups`. Turn it on in the app too. These headers from a visitor are removed.
- **Paths that skip sign-in:** for an app's own API or a mobile app (`/api/webhook/*`). Anyone who reaches the name can open these.

Whoever isn't signed in is sent to the provider and then back to the page they asked for. Someone signed in who may not open the app sees a page that says so, with a way to sign in as someone else. To sign out of an app's name, open `/oauth2/sign_out` on it.

**If signing in fails**, a page headed *Signing in didn't work* gives the reason: an email address that isn't verified (with what to do in Pocket ID), a sign-in that took too long or blocked cookies, or the provider's own words when it refused. For anything else, look in the log of the sign-in service: `sudo pkr logs --service packrat-signin`.

What it can't do:

- **The app's own port skips the sign-in.** If a container's port is open on your network, `http://192.168.1.10:8080` still opens it without one, and whoever does so can claim to be any user. Packrat warns and says how to publish the port on the NAS only (`127.0.0.1:8080:…` in the compose file).
- **An app that insists on its own login** asks a second time.
- **Mobile apps and API clients** often can't open a sign-in page: they get `401`. If the app can sign in with the provider itself, give Packrat [its client ID](#phone-apps-that-sign-in-themselves). Otherwise give it a path that skips the sign-in, or leave the name without one.
- **An app with OpenID Connect of its own** is better connected to the provider directly.
- `/oauth2/` on such a name belongs to the sign-in: the app's own pages there can't be reached.
- Names that go to Packrat itself keep Packrat's own login, and the provider's own name can't ask for a sign-in.

#### Phone apps that sign in themselves

An app made for it can sign in with the provider in the phone's browser, where passkeys work, and send the ID token it gets with each request (`Authorization: Bearer …`):

1. In Pocket ID, add another OIDC client for the app, with the callback URL the app names. Make it a **public client**: an app can't keep a secret. If you limit clients to groups there, allow this one the same groups.
2. Put its client ID in **Phone app's client ID**, or use `--app-client`.

The rules stay the same: the app opens only the names its user may open, and the apps behind them are told who it is as usual. That token is never passed on to them, not even on paths that skip the sign-in. A token of the app's own is. While a phone app's client is set, a request with any `Authorization: Bearer` token needs the sign-in service running, also on those paths.

- **One client opens every name** that requires a sign-in, for the people each is open to. Only add an app you trust with that.
- **How long it lasts** is up to the provider, not to **A sign-in lasts**: a token runs out soon (an hour with Pocket ID), and the app gets a new one for as long as the provider lets it. Someone you remove there loses access when their last token runs out.
- To stop it, empty the field or use `--app-client none`.

**If the provider doesn't answer**, the panel says so: nobody new can sign in, and people already signed in can go on until their sign-in ends. If the sign-in service itself stops, those names are closed to everyone until it runs again; they never open by themselves.

**Turn off…** removes oauth2-proxy and the saved secrets. It's refused while a name requires a sign-in, so that no app opens to everyone by surprise.

**Before going back to a Packrat release without this feature**, remove the names that require a sign-in: an older release doesn't know the setting, and opens them to everyone as soon as it starts.

```console
$ sudo pkr proxy signin set https://id.example.com --client-id 9c7bdef1-8bcf-42e4-af3d-39aff3e63d62 --api-key
$ sudo pkr proxy signin people
GROUP         NAME    PEOPLE
group:family  Family  1

PERSON             NAME
alex@example.com   Alex
robin@example.com  Robin
sam@example.com    Sam
$ sudo pkr proxy set cameras.example.net --signin group:family,robin@example.com --tell-user
$ sudo pkr proxy set photos.home.example.org --signin anyone
$ sudo pkr proxy
Reverse proxy  on

NAME                     GOES TO                 CERTIFICATE                       SIGN-IN
id.example.com           127.0.0.1:1411          home only · valid to 31 Dec 2026  not asked
cameras.example.net      127.0.0.1:8081          home only · valid to 31 Dec 2026  group family, robin@example.com
photos.home.example.org  127.0.0.1:8080          home only · valid to 31 Dec 2026  anyone who can sign in
nas.home.example.org     https://127.0.0.1:8484  home only · valid to 31 Dec 2026  Packrat's own

Sign-in: https://id.example.com, running. More: pkr proxy signin
$ sudo pkr proxy set photos.home.example.org --no-signin
```

## Pangolin

**Pangolin** makes the NAS a *site* of your [Pangolin](https://pangolin.net) server, which usually runs on a VPS. The NAS opens a WireGuard tunnel to it; Pangolin gives each app you publish a public name with a certificate and, if you want, its own sign-in, and sends visitors down the tunnel. Nothing at home is open to the internet, and your router needs no port forwarded.

The NAS connects through **Newt**, Pangolin's site connector. Packrat downloads Newt's release from GitHub (`github.com/fosrl/newt`), checks it against the checksum Packrat has for that release, keeps it in `/usr/local/libexec/packrat/newt` and runs it as `packrat-newt.service`. Each Packrat release brings the Newt it was checked with: when a newer Packrat has a newer Newt, the panel offers **Update Newt…**.

Newt runs as a user of its own with no privileges, its WireGuard inside the process (it makes no network interface), and sees the system read-only, so it reaches only what the NAS itself can reach on the network and can't replace itself: if Pangolin's dashboard asks sites to update themselves, Newt's log says it couldn't, and Packrat's update does it instead. Rather run Newt in a container? Make it a [stack](docker.md) and leave this panel off: both at once would be two connections for the same site.

### Connect

1. In Pangolin's dashboard, **Sites › Add site**, of type **Newt**. It shows an endpoint (your Pangolin server's address), an ID and a secret, and a `newt` command and a Docker Compose block with them.
2. In Packrat, **Connect to Pangolin…**: fill in the **Endpoint**, **Newt ID** and **Secret**, or paste the whole `newt --id … --secret … --endpoint …` line or the Compose block, and Packrat reads the three values from it.
3. **Review…** shows the plan. The first time it runs as a job: download Newt, check it, put it in place, write the service and start it. The secret goes to `/etc/packrat/secrets/pangolin.env` (root only), which systemd hands to Newt; it's never shown again.

Once the tunnel is up, the panel shows the site's endpoint, since when the tunnel is up, the service and Newt's version. In Pangolin, the site shows as online.

**The tunnel down:** the row and the panel say since when, and what Newt's last try said (*connection refused*, say). Apps published through the site don't answer from the internet until it's back. After 10 minutes down, an alert goes out ([Notifications](notifications.md)); it resolves when the tunnel is up again. **Restart Newt** connects again; **Show the log** shows Newt's last 200 lines.

When you paste a new command or Compose block, its endpoint takes precedence over the previous site's address.

**Change the site…** connects to another site, or the same one at another endpoint (leave the secret empty to keep the saved one). **Disconnect…** stops Newt and removes it, the site's secret and the API key. The site and its resources stay in Pangolin's dashboard: delete them there if you're done with them.

### A Newt you set up yourself

If Newt already runs on the NAS as a service of your own (say `newt.service`, running `/usr/local/bin/newt` with its settings in `/etc/newt/newt.env`), Packrat finds it: a loaded service whose program is `newt`. It reads the site's endpoint and Newt ID the way Newt does, from the service's environment and env files first, then its `--id`, `--secret` and `--endpoint` flags, then the `config.json` Newt saves (`/root/.config/newt-client/config.json` for a service that runs as root). The secret is never shown. A Newt in a container is a [stack](docker.md), not one of these.

The panel then shows the site as connected through that service, set up outside Packrat. The tunnel's state comes from Newt's log: up after it says *Tunnel connection to server established* or *Connection to server restored*, down after *Connection to server lost* or *Failed to connect*. An [API key](#publish-apps-from-here) works on it as it is: Packrat lists what the site publishes and publishes through it. **Restart Newt** restarts that service. Packrat doesn't stop, change or update it, so **Disconnect…** and **Update Newt…** aren't offered, and **Connect to Pangolin…** for the same site is refused (two Newts for one site fight over its tunnel).

![Network: a Pangolin site through a Newt set up outside Packrat, with Take it over…](images/network-pangolin-outside.png)

**Take it over…** runs the same site as Packrat's own `packrat-newt.service` (no privileges, updated with Packrat):

1. It copies the endpoint, Newt ID and secret into Packrat's files (`/etc/packrat/secrets/pangolin.env`, root only).
2. If Packrat's Newt isn't there yet, it downloads it as a job, while your service keeps the tunnel up.
3. It stops your service and turns it off at boot (`systemctl disable --now`), clears its failed state if it didn't end cleanly, then starts `packrat-newt.service`.

It's the same site, so everything it publishes stays, and the tunnel is down for a few seconds. Your service, its program and its settings stay where they are. To go back, **Disconnect…** here (which also forgets the API key), then `systemctl enable --now newt.service`. The plan lists any of its settings Packrat's Newt doesn't use (`MTU`, `--log-level`…). Packrat takes over only a service whose name has *newt* or *pangolin* in it, and not one that uses a client certificate: for those, stop it yourself, then connect here.

If a take-over stops halfway (the download failed, say), the panel shows the site through your service again, ready to take over. If `pangolin.toml` names a service that's gone, the tunnel shows down and **Forget it…** removes Packrat's settings for it. Another Newt running the same site next to Packrat's own is flagged, with the command to stop it.

```console
$ sudo pkr pangolin
Pangolin  connected, the tunnel is up since Dec 16 23:09
Endpoint  https://pangolin.example.test:9443
Newt ID   o9aalxylcq1wtd6
Runs as   newt.service (set up outside Packrat: /usr/local/bin/newt)
…

Packrat shows this site and publishes through it, and leaves newt.service as it is. Run it as Packrat's own Newt (no privileges, updated with Packrat): pkr pangolin take-over
$ sudo pkr pangolin take-over --wait
What Packrat will do:
  + /etc/packrat/secrets/pangolin.env (root only), from /etc/newt/newt.env
    PANGOLIN_ENDPOINT=https://pangolin.example.test:9443
    NEWT_ID=o9aalxylcq1wtd6
    NEWT_SECRET=…
  + /etc/packrat/pangolin.toml
  …
  curl -fsSL --proto =https --create-dirs -o /usr/local/libexec/packrat/newt.download https://github.com/fosrl/newt/releases/download/1.22.2/newt_linux_amd64
  …
  + /etc/systemd/system/packrat-newt.service
  …
  systemctl daemon-reload
  systemctl disable --now newt.service
  systemctl reset-failed newt.servic[e]
  systemctl enable packrat-newt.service
  systemctl restart packrat-newt.service

Note: Runs as a job: downloads Newt 1.22.2 from GitHub (github.com/fosrl/newt), checks it against the checksum Packrat has for it and puts it in /usr/local/libexec/packrat/newt; newt.service keeps the tunnel up meanwhile.

Note: Packrat runs this site itself from now on, as packrat-newt.service: a user of its own with no privileges, updated with Packrat. It's the same site (o9aalxylcq1wtd6), so what it publishes stays; the tunnel is down for a few seconds while one Newt stops and the other starts.

Note: newt.service, /usr/local/bin/newt and its settings stay where they are. To go back: disconnect here, then systemctl enable --now newt.service.

Apply this plan? [y/N] y
…
  23:08:33  done · All steps done
```

### Publish apps from here

Without more, you add *resources* (an app's public name and where it goes) in Pangolin's dashboard and pick this site as their target. With an **API key**, Packrat lists what this site publishes and can publish an app itself:

1. In Pangolin's dashboard, **API keys** for your organization, with at least *List sites*, *Get site*, *List resources*, *Get resource*, *Create resource*, *Update resource*, *Delete resource*, *Create target*, *Update target*, *List targets*, *List organization domains*, *Get resource policy*, *Set resource policy users* and *Set resource policy roles*. Pangolin shows the key once.
2. Under **See and publish apps from here**, give Pangolin's **API address** (its integration API, ending in `/v1`: `https://api.pangolin.net/v1` for Pangolin Cloud; on your own server, wherever you exposed its integration API, which is off until `enable_integration_api` is set in Pangolin's config), the **organization ID** (the dashboard's address shows it: `…/home/settings` for `home`) and the **key**. **Save the key…** checks it and finds the site with this NAS's Newt ID. The key is kept root only (`/etc/packrat/secrets/pangolin-api.key`).

![Network: the NAS connected as a Pangolin site, with what it publishes](images/network-pangolin.png)

**Published through this site** lists each resource: its public name, what it is on the NAS (a stack's app, or Packrat's web UI), where it goes, and what Pangolin asks for first (**Pangolin**, its sign-in; a password, a PIN, an email list…; or **Off**). Resources on other sites aren't shown. A resource that puts Packrat's own web UI on the internet with nothing asked first is flagged: anyone could reach Packrat's sign-in page. Turn Pangolin's sign-in on, or limit it to your own addresses in Pangolin.

**Publish an app…** (also in **Add…**) offers the stacks' published ports and the [reverse proxy](#reverse-proxy)'s names, like Overview's Add shortcut, or another address. Give it a **public name** (`photos`, under your organization's domain, or a whole name like `photos.example.com`) and choose whether **Pangolin's sign-in** comes first (on by default: visitors sign in to Pangolin, as the users and roles you allow in its dashboard, before they reach the app). A reverse proxy name is published through Caddy, with Pangolin asking for that name. **Edit…** changes where a resource goes and its sign-in; **Stop publishing…** deletes the resource in Pangolin (the app on the NAS doesn't change). Everything else about a resource (rules, other sign-ins, health checks) is in Pangolin's dashboard.

Use Pangolin's dashboard to edit or delete resources shared across sites. Packrat requires a complete list of targets belonging to this site. If the resource changes after review, check the new plan before applying it.

When you enable sign-in and change the destination together, Packrat enables sign-in first. If you disable it, Packrat changes the destination first. If an operation fails, check the current settings before retrying. If Pangolin rejects a new target during publishing, Packrat tries to delete the new resource and reports its ID if cleanup fails.

![Network: Publish an app, a reverse proxy name with Pangolin's sign-in first](images/network-pangolin-publish.png)

From a terminal:

```console
$ sudo pkr pangolin connect --endpoint https://pangolin.example.test:9443 --newt-id o9aalxylcq1wtd6 --wait
The site's secret (Enter keeps the saved one, for the same site):
What Packrat will do:
  + /etc/packrat/secrets/pangolin.env (root only)
    PANGOLIN_ENDPOINT=https://pangolin.example.test:9443
    NEWT_ID=o9aalxylcq1wtd6
    NEWT_SECRET=…
  + /etc/packrat/pangolin.toml
  …
  curl -fsSL --proto =https --create-dirs -o /usr/local/libexec/packrat/newt.download https://github.com/fosrl/newt/releases/download/1.22.2/newt_linux_amd64
  …
  sha256sum -c --strict /usr/local/libexec/packrat/newt.sha256
  …
  systemctl restart packrat-newt.service

Note: Runs as a job: downloads Newt 1.22.2 from GitHub (github.com/fosrl/newt), checks it against the checksum Packrat has for it, puts it in /usr/local/libexec/packrat/newt and runs it as packrat-newt.service.

Apply this plan? [y/N] y

Started job 123 (Set up Newt (Pangolin)). Follow it with: pkr job show 123
  20:14:43  running · download Newt 1.22.2 from GitHub
  20:14:48  running · check the download against it
  …
  20:17:08  done · All steps done
$ sudo pkr pangolin key --api-url https://api.example.test:9443/v1 --org home
API key (Pangolin › API keys, Enter reuses the key only for the same API address):
…
Note: The key works: this NAS is site vault-01 (ID 2) in organization home. Packrat lists what it publishes and can publish apps through it.
$ sudo pkr pangolin publish media --to localhost:8099 --sign-in off --yes
What Packrat will do:
  PUT /org/home/resource  {name: media.example.test, subdomain: media, domainId: domain1, mode: http}
  PUT /resource/<new>/target  {siteId: 2, ip: localhost, port: 8099, method: http}
  POST /resource-policy/<its policy>/access-control  {sso: false}
…
$ sudo pkr pangolin resources
ID  PUBLIC NAME           GOES TO                 SIGN-IN
4   media.example.test    http://localhost:8099   off
3   packrat.example.test  https://localhost:8484  off (Packrat's web UI, open to anyone)
1   photos.example.test   http://localhost:8099   Pangolin
```

`pkr pangolin` shows the site and its tunnel, `pkr pangolin log` Newt's log, `pkr pangolin edit ID --sign-in on` changes a resource and `pkr pangolin unpublish ID` stops publishing it. See [`pkr pangolin`](cli.md#pkr-pangolin).

## Not yet supported

- IPv6 settings (Packrat leaves them as they are), more than one IPv4 address on a port, and bridges.
- Systems without NetworkManager other than Debian's ifupdown and netplan (and those with a bond, bridge or VLAN in their old setup): the page shows the ports, but Packrat can't change them there.

## Screenshots

The screenshots come from the dev VM with its extra ports (`dev/vm/add-nics.sh`) and the shares and users from [Shares](shares.md#screenshots). Each opens its item with `?show=` (or **Add…**), so the rest of the list is in every one:

- **Firewall:** on and kept (`pkr firewall on`, then `pkr firewall keep`) for all but `network-firewall-on`, which needs it off.
- **Tailscale:** connected to a test Headscale: `dev/vm/scenarios/headscale.sh` (a throwaway CA trusted by the system, `headscale/headscale:0.26` in Docker on `https://127.0.0.1:8443`, a pre-authorized key, then `pkr tailscale setup` and `pkr tailscale up --login-server https://127.0.0.1:8443 --auth-key`), sharing its network (approved) and offering an exit node (not approved). `network-tailscale-share` opens the form.
- **ZeroTier:** on a network run by the NAS's own controller (every ZeroTier node has one, so no ZeroTier Central account is needed): `pkr zerotier setup --wait`, then `dev/vm/scenarios/zerotier-net.sh create` (copied to the VM and run as root; it prints the network's ID), `pkr zerotier join ID` and `zerotier-net.sh approve` for `network-zerotier`. For `network-zerotier-approve`: `zerotier-net.sh unapprove`, `pkr zerotier leave ID`, `pkr zerotier join ID`.
- **NetBird:** connected to a test management server: `dev/vm/scenarios/netbird.sh` (`netbirdio/netbird-server` in Docker on port 8090 of the VM's address, with its own sign-in, a setup key, then `pkr netbird setup` and `pkr netbird up --management-url … --setup-key`, and a second peer, `laptop`, in a container) for `network-netbird`. For `network-netbird-signin`: `netbird.sh link`, then `pkr netbird up --management-url http://ADDRESS:8090` left waiting.
- **WireGuard server:** `pkr wireguard setup --endpoint home.example.net` and two devices (`pkr wireguard peer add phone`, `laptop`). Never take it with dynamic DNS on: it shows the network's real public address.
- **A connection to another site:** `offsite`, connected and kept, from the stand-in site of `dev/vm/scenarios/wg-site.sh` (`pkr wireguard connect offsite --conf /root/site/offsite.conf`, then `pkr wireguard keep offsite`).
- **The reverse proxy:** on with one name (`pkr proxy on --wait`, then `pkr proxy add nas.lan --to https://127.0.0.1:8484 --home`), and a name proved with DNS. The VM can't prove a real name, so for the shots the provider is DuckDNS with a dummy token, and the name's certificate file is a self-signed stand-in in Packrat's format (key, then certificate) at `/etc/caddy/packrat/NAME.pem`. `network-proxy-dns` opens the provider's form.
- **Sign-in in front of apps** (`network-proxy-signin` before it's set up, then `network-proxy-rule`): a Pocket ID on port 1411 of the VM with the people Alex, Robin and Sam and the group Family, the names `id.example.com`, `cameras.example.net` (whoami), `photos.home.example.org` and `nas.home.example.org`, all home-only and in the VM's `/etc/hosts`, with Caddy's root trusted by the VM; then `pkr proxy signin set https://id.example.com --client-id ID --api-key` and `pkr proxy set cameras.example.net --signin group:family,robin@example.com --tell-user`.
- **Pangolin:** connected to a test Pangolin server: `dev/vm/scenarios/pangolin.sh` (Pangolin, Gerbil and Traefik in Docker on ports 9443, 9080 and UDP 51830, names under `example.test` with a test certificate authority the VM trusts, an organization `home`, a site `vault-01` and an API key, then `pkr pangolin connect` and `pkr pangolin key`), publishing `photos` (sign-in on), `media` and `packrat` (Packrat's web UI, sign-in off: flagged). `network-pangolin-publish` opens **Publish an app…** with a reverse proxy name. `network-pangolin-outside`: after `pkr pangolin disconnect`, the same site run by hand: Newt 1.22.2 in `/usr/local/bin/newt` (its checksum checked), `/etc/newt/newt.env` (root only) with the site's `NEWT_ID`, `NEWT_SECRET` and `PANGOLIN_ENDPOINT` from `/srv/pangolin/test.env`, and a `newt.service` running it as root with that env file, enabled and started; then `pkr pangolin key` again. Take the other Pangolin shots before it, or after a `pkr pangolin take-over`.
- **The bond:** made for `network`, `network-static` and the others (`pkr net bond bond0 --ports eth1,eth2 --mode active-backup --dhcp`, then `keep`), and taken apart for `network-bond` and `network-vlan`. A kept change shows a note at the top for 10 minutes; `systemctl restart packratd` on the VM clears it before a screenshot.

```sh
make docs-screenshots SHOTS="network network-static network-firewall-lan network-tailscale network-tailscale-share network-zerotier network-zerotier-approve network-netbird network-wireguard network-wireguard-client network-wireguard-connect network-proxy network-proxy-dns network-pangolin network-pangolin-publish network-pangolin-outside"
make docs-screenshots SHOTS="network-bond network-vlan"      # without the bond
make docs-screenshots SHOTS="network-firewall-on"            # the firewall off
make docs-screenshots SHOTS="network-netbird-signin"         # NetBird waiting for the sign-in (netbird.sh link)
PACKRAT_URL=https://$(DISTRO=debian dev/vm/ip.sh):8484 make docs-screenshots SHOTS="network-move"   # the Debian VM at its baseline (netplan)
```
