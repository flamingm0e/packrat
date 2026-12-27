# Apps on the Overview

The Overview opens with **Apps**: tiles for the web apps you use on and around the NAS. Click a tile to open the app in a new tab. Under the tiles, a **This NAS** heading starts the rest of the Overview: the status banners, then the CPU, memory, network and disk tiles, the pools, services and containers (see [the web UI](web-ui.md#overview)).

![The Overview: Apps first, then This NAS](images/overview.png)

There are two kinds of tile:

- **Docker apps:** containers you pick from the ones running on the NAS. The tile opens the port you chose, at the name or address you reached Packrat by (`http://vault-dev.local:8082`), or at an address you give it, such as a reverse-proxy name. If you opened Packrat by a domain name (`https://nas.example.com`) and the [reverse proxy](network.md#reverse-proxy) has a name for that port, the tile opens the app's name instead (`https://jellyfin.example.com`), since the port may not be reachable from there; of several names, the one closest to Packrat's. By an address, a bare host name or a `.local` name it opens the port. The desktop's shortcuts do the same. A dot shows whether the container is running; a stopped one is dimmed ("start it from Docker"), and one whose container is gone says so.
- **Shortcuts:** links to anything else, such as your router, another server or a website.

Tiles sit in groups. Docker apps start in the group you give when you add them, or in **Uncategorized**; a shortcut starts in **Shortcuts**; rename groups or move tiles between them as you like. **Search apps** filters the tiles as you type.

Nothing is added on its own. A container that publishes a port isn't always a web page (an MQTT broker on 1883, a database), so you choose which ones get a tile.

The apps are Packrat's own settings, kept in `/etc/packrat/apps.toml`, so they work in [read-only mode](read-only-mode.md) too. They're for admins: [share users](users.md#signing-in-to-files) see Files and [their own desktop](desktop.md#share-users), not Apps. The same shortcuts are icons on [the desktop](desktop.md), where **New shortcut…** and **Edit shortcut…** change this list too.

## Icons

Each tile shows its app's icon. Packrat matches it by the container's image name (`jellyfin/jellyfin` → Jellyfin, `ghcr.io/immich-app/immich-server` → Immich), a `homepage.icon` label if the container has one, or the shortcut's name ("Home Assistant"), against the [dashboard-icons](https://github.com/homarr-labs/dashboard-icons) set (CC BY 4.0). The icon is downloaded once, when you add the app, and kept in `/var/lib/packrat/icons`; nothing is downloaded just to show the page.

With no matching icon, or no internet connection when you add the app, the tile shows the app's initials instead. You can choose another icon by its dashboard-icons name (browse them at [dashboardicons.com](https://dashboardicons.com)), upload a picture (PNG, JPEG, WebP or GIF, up to 512 KB), or ask for the initials.

## Add apps from Docker

**Add from Docker** (shown when Docker is installed and running) lists the running containers, Compose or not, with every port they publish. Packrat knocks on each TCP port the LAN can reach: a port that answered an HTTP request is marked **web** (or **https**, when it answered over TLS; a TLS port that isn't a web page, such as IMAPS, isn't marked). Tick the containers you want, pick the port each one opens at under **Opens at**, and **Add**.

**Group** is where all the ticked apps go: pick a group you have, or type a new name to make one. Left empty, they go in **Uncategorized**.

![Add apps from Docker: whoami ticked, opening at port 8081](images/apps-add.png)

Containers already on Apps show **On Apps**. A container on the NAS's own network (`network_mode: host`) publishes no port, so Packrat lists the TCP ports its processes listen on instead (a port it opens only on 127.0.0.1 isn't offered as a web page). Containers that publish no port, and listen on none, are hidden; **Also show containers without a published port** lists them, greyed out.

If a container has [Homepage](https://gethomepage.dev) labels, Packrat starts from them: `homepage.name` names the tile, `homepage.description` and `homepage.group` fill those in, and `homepage.icon` picks the icon. A group you give goes before `homepage.group`. Otherwise the tile is named after the compose service (`immich-server` → Immich Server).

From a terminal:

```
$ sudo pkr apps candidates
CONTAINER          STACK    PORTS          ON APPS
dozzle-dozzle-1    dozzle   8082/tcp http
whoami-whoami-1    whoami   8081/tcp http
toolbox-toolbox-1  toolbox  none

http/https: the port answered as a web page. Add one: pkr apps add --container NAME [--port N]
$ sudo pkr apps add --container dozzle-dozzle-1
Added Dozzle (dozzle, group Uncategorized).
Icon: dozzle (dashboard-icons).
$ sudo pkr apps add --container whoami-whoami-1 --description "Echoes the request" --group Tools
Added Whoami (whoami, group Tools).
No icon matches: shows its initials.
```

`--port` picks the port (default: the first one the LAN can reach); `--scheme http|https` overrides what the port answered.

## Add a shortcut

**Add shortcut** takes a name, the full address (`http://` or `https://`), a group and an optional description. While the [reverse proxy](network.md#reverse-proxy) is on, **Or a reverse proxy name** lists its names: picking one fills in the address (`https://NAME`) and, if it's empty, the name (from the first part: `jellyfin.home.example.org` gives *Jellyfin*). A shortcut's **Edit** offers the same list. For the icon, **Match by name** looks for one called like the shortcut, **Choose an icon** takes a dashboard-icons name, and **Initials** uses the name's initials.

![Add shortcut](images/apps-shortcut.png)

```
$ sudo pkr apps add "Home Assistant" --url https://ha.home.lan:8123
Added Home Assistant (home-assistant, group Shortcuts).
Icon: home-assistant (dashboard-icons).
$ sudo pkr apps add Router --url https://192.168.1.1 --description OPNsense --icon opnsense
Added Router (router, group Shortcuts).
Icon: opnsense (dashboard-icons).
```

## Edit layout

**Edit layout** turns on editing (**Done** turns it off). Drag a tile onto another to move it there, into that tile's group too; on a phone, or from the keyboard, the arrows move it earlier or later in its group. **Rename group** renames a group; renaming it to the name of another group merges the two.

![Edit layout](images/apps-edit-layout.png)

Each tile's **Edit** opens its settings: name, group, description, and for a Docker app where it **Opens at**: one of its ports (with http or https), a [reverse-proxy](network.md) name that points at that port, or another address. **Icon** keeps the icon, matches it again, takes another dashboard-icons name, an upload, or the initials. **Remove from Apps** takes the tile off the Overview; the container keeps running.

**A tile that opens a port changes to `https://` and fails** when you open Packrat by a domain name: up to v1.11.8, Packrat told browsers to use HTTPS for its whole name, which covers the apps' ports too. After updating, open Packrat once by that name and the browser forgets it. If it still happens, a reverse proxy in front of Packrat may be sending its own `Strict-Transport-Security` header: turn it off there. If the address stays `http://` and doesn't answer, that name doesn't lead to the app's port (a tunnel, or a router that forwards only 443): give the app its own [reverse-proxy](network.md#reverse-proxy) name and point the tile at it.

![Edit a tile](images/apps-edit.png)

```
$ sudo pkr apps
GROUP      ID              NAME            OPENS AT                     STATE     ICON
Tools      dozzle          Dozzle          http://vault-dev.local:8082  running   dozzle
Tools      whoami          Whoami          http://vault-dev.local:8081  running   initials
Shortcuts  home-assistant  Home Assistant  https://ha.home.lan:8123     shortcut  home-assistant
Shortcuts  router          Router          https://192.168.1.1          shortcut  opnsense
Shortcuts  printer         Printer         http://printer.lan           shortcut  printer
$ sudo pkr apps set whoami --icon-file whoami.png
Changed Whoami (whoami, group Tools).
Icon: the uploaded picture.
$ sudo pkr apps set dozzle --url https://logs.home.lan
Changed Dozzle (dozzle, group Tools).
$ sudo pkr apps rename-group Uncategorized Tools
Renamed the group Uncategorized to Tools.
$ sudo pkr apps order dozzle whoami home-assistant router printer
Reordered the apps.
$ sudo pkr apps remove printer
Removed printer from Overview's apps.
```

`pkr apps set ID --url ""` sends a Docker app back to its port. Every command takes `--dry-run`, and `pkr apps --json` gives the list as the API returns it. See [the command line](cli.md#pkr-apps).

## Screenshots

`make docs-screenshots SHOTS="overview apps-add apps-shortcut apps-edit-layout apps-edit phone-overview"` retakes the pictures on this page from the dev VM. They need apps on it: Dozzle and whoami from Docker (whoami in group Tools, off Apps for `apps-add`, which ticks it), and the shortcuts Home Assistant, Router (icon `opnsense`) and Printer.
