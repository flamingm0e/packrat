# Docker

Packrat shows every Docker Compose stack on the NAS and runs the everyday actions on them: start, stop, restart, and update (pull newer images and redeploy). It works with stacks **where they already are**, whatever made them (`docker compose` by hand, Portainer, Dockhand, Dockge…), and leaves their files where they are unless you ask it to [move a stack to a pool](#move-a-stack-to-a-pool); those tools keep working alongside it.

Packrat talks to Docker with the `docker` command, so every action shows the exact command it will run before anything happens.

![The Docker page: three stacks, whoami selected with its container, compose file and storage](images/docker.png)

## What you see

The top line shows the Docker Engine and Compose versions, Docker's data root, and how many stacks and containers there are.

**Stacks** are found three ways:

- the Compose projects Docker knows about (they have containers, running or stopped);
- the stacks Packrat manages;
- stacks with no containers (Dockge calls them inactive), so stopped stacks show up too. Packrat looks beside the stacks above, in the same parent folder (a layout like `stacks/<name>/`), in Dockge's stacks folder, and in the folder a stack was [moved](#move-a-stack-to-a-pool) out of, until you delete its old folder.

A green dot means every container of the stack is running, amber some of them, gray none. "found" means Packrat shows the stack but doesn't manage it yet.

For the selected stack:

- **Open ↗** opens the stack's web UI in a new tab: a Dockhand or Dockge you installed, Jellyfin, anything that publishes a port. It's there while a container runs and publishes a TCP port on the network (not only on `127.0.0.1`), and opens `http://<the name you reached Packrat by>:<port>` (`https` when the port answers HTTPS, as Frigate's 8971 does; a port that doesn't answer yet goes by its number: `https` for 443, 8443 and 9443). `pkr stack show <name>` lists the same addresses. A stack with several such ports gets one **Open :port** button each, and the published ports in the containers table are links too. If the page doesn't load, check that the port is open in the firewall (Network › Firewall).

- **Logs**, at the top, shows what the whole stack writes ([Container logs](#container-logs)).
- **Containers**: what the registry has ([Newer images](#newer-images)), state, CPU, memory, published ports and image, refreshed every 15 seconds. CPU and memory come from Packrat's [system monitor](monitor.md), as on its page: CPU is the container's share of the whole NAS (0–100%, not a share of one core as `docker stats` shows it), memory is what its processes use (less than `docker stats`, which also counts file cache). **Logs** opens the container in the [log viewer](#container-logs). **Shell** opens a terminal in the container ([A shell in a container](#a-shell-in-a-container)); for a stopped container, or in read-only mode, it shows the `docker exec` command to run on the NAS over SSH instead.
- **Devices** passed to containers, such as `/dev/dri` for a GPU.
- **The compose file**, and when it last changed. A stack Packrat manages can be edited here ([Edit a stack's compose file](#edit-a-stacks-compose-file)); edit an adopted stack's file where you always have (a text editor, or the tool you manage it with).
- **Storage used by this stack**: every folder and volume its services use, read only or read-write, and where it lives: a ZFS dataset, a SnapRAID pool, another pool, a single disk, Docker's data root, or not on a pool.

### Container logs

**Logs** beside a stack's name, or on one of its containers, opens the log viewer (`/docker/logs`): what the containers write, as they write it. **Container logs** at the top of the Docker page opens it with nothing picked. It works for stacks Packrat only found, for stopped containers, and in read-only mode.

![The log viewer with a whole stack: two web containers, an API, a database, and an import that stopped with an error](images/docker-logs.png)

- **What to show:** pick containers in the list, from any stacks, or **Whole stack**, which also takes in a container the stack gets later. Each has its color, and its lines start with its name when you show several. A service with several containers has each by its own name (`web-1`, `web-2`).
- **New lines** appear at the bottom within about 2 seconds. Scroll up, open a line or press **Pause**, and new ones wait until **Jump to newest** (or until you scroll back down).
- **Older lines:** the page starts with the last 300 lines of one container, or the last 100 of each of several, so a busy one can't push the others out. **Show older lines** reads further back. Where a container's loaded lines begin in the middle of the others', the page says so and offers them.
- **Level:** everything, warnings and errors, or only errors. The level is what the line itself says (`ERROR`, `[warn]`, `level=error`, a JSON line's `level`). Lines that don't say are left out, and the page names the containers that have such lines.
- **Time:** the latest lines, the last hour or 24 hours, since each container's last start, or from one moment to another. Live reads honor the start you chose, including `pkr stack logs photos --since start --follow` after a quick restart.
- **Find text:** only lines with this text, upper or lower case.
- **Times** are the NAS's, to the second, with the day in front when it isn't today; point at one for Docker's full timestamp.
- **Click a line** to open it: its full time, its container, **Lines around it** (everything the same containers wrote in the minute before and after) and **Copy the line**. A JSON line shows its message and fields in the list, and each field by itself when it's open.
- **Download…** saves every line the filters match as a text file, oldest first: at most the newest 50,000 lines of each container, and 20 MB. If any selected log cannot be read, the download fails. Deselect the unavailable container or fix the reported problem and try again.

![A JSON line opened: its fields one by one, while new lines wait](images/docker-logs-fields.png)

A level or a text is looked for in at most the newest 50,000 lines of each container; the page says when there are older ones it didn't look through. Packrat reads what Docker keeps: a container that was recreated (by an update, for example) starts with an empty log, and one whose logging driver can't be read back says so. Logs can hold names, addresses and passwords, so look through a file before you share it. A [linked system](systems.md) shows them over a link with full control, and refuses them over a watch-only one.

From a terminal, `pkr stack logs` shows the same lines, with Docker's full timestamps, in UTC. Name a stack, a stack and some of its services, or `stack/service` for containers of several stacks (`stack/` is the whole stack):

```
$ sudo pkr stack logs logdemo --tail 1
import | 2026-12-31T04:25:54.348918869Z Starting import
api    | 2026-12-31T04:31:29.344533102Z {"level":"warn","msg":"request slow","method":"POST","path":"/api/search","status":200,"ms":4210,"user":"robin"}
web-1  | 2026-12-31T04:31:30.632381329Z INFO GET /photos/113 200
db     | 2026-12-31T04:31:30.662398909Z checkpoint complete
web-2  | 2026-12-31T04:31:30.879993042Z INFO GET /photos/113 200
$ sudo pkr stack logs logdemo --level error --tail 2
import | 2026-12-31T04:25:54.348805165Z ERROR cannot open /import/list.csv: permission denied
api    | 2026-12-31T04:30:29.327658579Z {"level":"error","msg":"search failed","path":"/api/search","status":500,"err":"timeout after 30 s"}
api    | 2026-12-31T04:31:04.336450702Z {"level":"error","msg":"search failed","path":"/api/search","status":500,"err":"timeout after 30 s"}
logdemo/db: lines that don't say their level were left out.
logdemo/import: lines that don't say their level were left out.
$ sudo pkr stack logs photos/server media/jellyfin --follow   # two stacks, until Ctrl+C
```

### SnapRAID warning

When a container writes to a SnapRAID pool, Packrat warns about it. SnapRAID protects files only at each sync, so anything written between syncs (downloads, databases, caches) isn't covered until the next one. Read-only folders don't warn.

![The media stack: it writes to /mnt/media/downloads on the SnapRAID pool](images/docker-media.png)

## When the engine isn't running

If Docker is installed but its engine isn't running, the page says so at the top, with **Start Docker**. It runs `systemctl enable --now docker`, so the engine also starts at boot, and the page fills in once it's up. If it doesn't start, Packrat shows the engine's last log lines, which say why (a broken `/etc/docker/daemon.json`, a missing kernel module, …). The most common cause on a fresh AlmaLinux or Rocky Linux system is firewalld without `iptables-nft` (`INVALID_IPV: 'ipv4' is not a valid backend`): Packrat says so, and **System › Storage tools** shows Docker as **Incomplete** until you install it again, which adds `iptables-nft` and restarts firewalld. Docker also shows as **Incomplete** when an installed kernel lacks the module packages another kernel has (`kernel-modules`, `kernel-modules-extra`): if the NAS boots that kernel (the [kernel guard](kernel-guard.md) may), the engine can't make its networks (`failed to add jump rules to ipv4 NAT table`). Installing Docker again adds them for every kernel. From a terminal: `pkr docker start`.

```console
$ pkr docker
Docker: the Docker engine isn't running: docker: exit status 1: Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?
Start it with: pkr docker start
$ sudo pkr docker start
The Docker engine is running, and starts at boot.
```

## Adopt a stack

Packrat changes only stacks it manages. **Adopt** records a stack as it is: the project name and its compose files go into `/etc/packrat/stacks.toml`. Nothing runs, and no file moves.

A stack Packrat didn't find (one with no containers, in a folder of its own) can be adopted by its folder from `pkr`:

```console
$ sudo pkr stack adopt --dir /NASPool/apps/dockhand
```

The stack is named after its folder (`dockhand`); add a name to choose another (`pkr stack adopt --dir /NASPool/apps/dockhand tools`). If a Compose project with that name already lives in another folder, Packrat refuses and asks for another name, because starting this stack would otherwise recreate that project's containers.

Before **Stop managing** or **Delete**, remove the stack from any [backup plans](backups.md) that list it under **Stacks to back up**, including disabled plans. Packrat names the plans that need editing. This also applies to `pkr stack unmanage` and `pkr stack delete`.

**Stop managing** forgets the stack again. It keeps running as it is. To remove it, see [Delete a stack](#delete-a-stack).

When a stack's folder isn't on a pool or a single disk, such as Dockge's usual `/opt/stacks/<name>`, the review asks what to do with its files:

- **Keep its files where they are** (the default). Nothing changes, and Packrat manages the stack from there for as long as you like. If you stop using Packrat, everything goes on as it was.
- **Move it to a pool next** adopts it, then opens the move below.

![Adopting a stack in /opt/stacks: keep its files, or move them to a pool next](images/docker-adopt.png)

## Move a stack to a pool

A stack can move to a pool or a single disk at any time: **Move to a pool…** at the bottom of its page (**Move to another folder…** when it's on one already). It's never needed, and Packrat doesn't remind you about it. Pick the place as for a [new stack](#new-stack): a new dataset or subvolume inside any of the pool's, the top of an empty one, or a folder.

If the folder you pick is also a share, whatever people save there during the move is deleted; the review warns about it.

From a terminal, `--dir` is the folder, and `--new-dataset tank/docker/notes` or `--new-subvolume` makes one there first:

```console
$ sudo pkr stack move notes --new-dataset tank/docker/notes --dir /tank/docker/notes
$ sudo pkr stack move notes --dir /tank/notes
```

![Moving a stack: where it goes, what is copied, and what changes in its files](images/docker-move.png)

![An existing dataset that already holds something: Create directory](images/docker-move-directory.png)

The review shows how much is copied and whether it fits, each line that changes, and what stays:

- **Relative paths** (`./data`) work from the new folder without a change. **Full paths** in the old folder (`/opt/stacks/notes/data`) are rewritten in the stack's compose files and `.env`. A relative path that leaves the folder (`../media`) becomes the full path it stood for.
- Paths **inside** the containers stay, also when they look the same (`environment`, `command`, the right side of a volume). The review says where the file still names the old folder.
- **Folders outside the stack's own folder** stay where they are, and the stack goes on using them.
- **Docker volumes** aren't moved. They stay in Docker's data root and go on working.
- Another disk or share **mounted inside** the folder stops the move: unmount it first. So does a list of mounts that can't be read.

Then a [job](jobs.md) does it:

1. Copies the folder while the stack runs.
2. Stops the stack, copies what changed since, and rewrites the paths. The stack is down only for this part.
3. Checks with `docker compose config` that nothing points into the old folder any more, starts the stack from the new folder, and waits until everything that ran before runs again.

If a step fails after the stack was stopped, or its containers don't stay up within 3 minutes, Packrat starts it from the old folder again and the job says why. Delete what was copied (in [Files](files.md)) before you try the same folder again. The job can be canceled until the stack stops.

While a move waits or runs, its old and new folders are reserved: no other stack can be moved to, created in or deleted from them, or a folder inside or around them. A move that had to wait checks again right before it copies, and stops without changing anything if the new folder is no longer empty or the stack's files changed.

**The old folder stays as it was**, with everything in it, so you can go back. Packrat isn't needed for that. Changes made since the move are only in the new folder.

```console
$ sudo docker compose -p notes -f /NASPool/apps/notes/compose.yaml stop
$ cd /opt/stacks/notes && sudo docker compose up -d --force-recreate
```

Once you no longer need it, **Delete the old folder…** on the stack's page (`pkr stack delete-old <name>`) removes it, with everything in it. Type the stack's name to confirm; a script gives it with `--confirm <name>` as well as `--yes`. If you deleted the folder by hand already, Packrat only forgets it and doesn't ask for the name. Packrat refuses while a stack, a container or a mount still uses anything in it.

![A moved stack, with its old folder still there](images/docker-moved.png)

![Deleting the old folder: what goes, and the stack's name typed first](images/docker-delete-old.png)

### Dockge's stacks folder

Dockge sees only the stacks inside its one stacks folder. A stack moved out of it still shows in Dockge from its old folder, and starting or updating it **there** would run the old copy; Packrat warns when that happened. To keep using Dockge, move the whole folder instead: adopt Dockge itself, then **Move its stacks folder…** on its page.

- Every stack in the folder moves, along with anything else in it. Stacks Packrat doesn't manage yet are adopted, and the review names them.
- `DOCKGE_STACKS_DIR` and its volume in Dockge's own compose file change to the new folder. Dockge itself stays where it is, and can be moved like any stack.
- Dockge and the running stacks are down for the last changes. If one of them doesn't run from the new folder, all of them go back.
- Each stack keeps its own old folder until you delete it from its page.

```console
$ sudo pkr stack move dockge --stacks-folder --dir /NASPool/apps/stacks --new-dataset NASPool/apps/stacks
Move stack dockge

/opt/stacks → /NASPool/apps/stacks
  Copies     300 MiB in 11 files (11.7 GiB free there)
  Stacks     off, web
  Stops      web, dockge

Changes in /opt/dockge/compose.yaml:
  -       - /opt/stacks:/opt/stacks
  +       - /NASPool/apps/stacks:/NASPool/apps/stacks
  -       - DOCKGE_STACKS_DIR=/opt/stacks
  +       - DOCKGE_STACKS_DIR=/NASPool/apps/stacks
…
```

## New stack

**New stack** (on the Docker page, and on the empty page) makes a Compose project in a new folder on a pool or a [single disk](single-disk.md). Packrat checks the file, shows where every folder it uses lands, writes the files, records the stack as managed and starts it.

![New stack: a compose file in a new dataset, with the check and the plan](images/docker-new.png)

1. **Start from** a compose file (write one, or paste one from a project's docs), or from a Docker manager template (see below).
2. **Name and folder.** The stack name is the Compose project name (lowercase letters, digits, `-` and `_`). Pick the pool or disk:
   - **ZFS and Btrfs:** **a new dataset** or **subvolume** (recommended), so the stack has its own snapshots, and on ZFS its own quota. **Inside** says where it's made: at the top of the pool, or in any dataset or subvolume of it, such as `tank/docker`. It starts at `apps` when the pool has one, and **Name** starts as the stack's name. A new dataset gets the *Databases & apps* settings (`recordsize=16K`, `lz4`, `atime=off`).
   - **An existing dataset or subvolume.** If it's empty, the stack goes to the top of it. If it already holds something, hidden files included, the page says so and offers **Create directory** for a folder of the stack's own.
   - **SnapRAID** and other pools: a folder. Packrat warns that an app's folder changes all the time, while SnapRAID protects changes only after the nightly sync.
   - **A single disk** (a disk mounted on its own): a folder. It suits data you can lose or make again, such as caches, downloads and transcodes. It has no redundancy or snapshots, so back up anything else. The plan also says what happens without the disk: Docker makes empty folders on the system disk and the apps start from scratch there. Docker waits for the disk at boot when its `/etc/fstab` line has `x-systemd.before=docker.service`; Packrat writes that for disks it mounts, and the plan warns when it's missing. exFAT and FAT disks (no owners or permissions) and disks mounted read-only can't hold a stack.

   ![New stack on a single disk, with its warnings](images/docker-new-disk.png)

   **Folder in it** is optional: empty puts the stack at the top of the dataset or subvolume. **Browse…** picks a folder in an existing one. The folder must be new or empty, and always on a pool or a single disk: never a system folder, or the top of the pool or disk. A dataset that isn't mounted, such as a locked one, is refused: the files would land in the dataset above it. If the folder is also a share, the plan warns that whoever can open the share sees the stack's files.
3. **compose.yaml**, and an optional **.env** beside it (values the compose file reads; the file is root only, mode 600).
4. **Check.** As you type, Packrat runs `docker compose config` on the file, with the **.env** values you gave, so variables resolve as they will when the stack starts (nothing is written to the stack's folder yet; the values pass through a root-only file in `/run/packrat`, emptied right after; in read-only mode the check runs without them and says so). It lists each service's image and ports, and each mount with where it lands: the new dataset, another dataset, a SnapRAID pool, Docker's socket. A service that writes to a SnapRAID pool, or gets Docker's socket, gets a warning.
5. **Create and start.** The plan lists every step: `zfs create` or `btrfs subvolume create` (or `mkdir -p`), writing `compose.yaml` (and `.env`), recording the stack in `/etc/packrat/stacks.toml`, then `docker compose -p <name> -f <dir>/compose.yaml up -d`. The stack is recorded before it starts, so if the start fails (an image that can't be pulled, a port in use) it's still managed. Fix the problem right there (change the compose file or `.env`, or free the port) and press **Create and start** again, with the same name and folder: Packrat replaces the files it wrote and starts the stack. The same goes for running `pkr stack create` again. You can also leave the page, then edit the stack and press **Start** on its own page; that's the way too once Packrat has restarted or the files were changed elsewhere.

A name already used by a Compose project on this NAS is refused. New stack needs [managing mode](read-only-mode.md); in read-only mode you still see the check and the plan.

From `pkr`: `pkr stack create NAME --dir DIR --file compose.yaml` (with `--env FILE`, and `--new-dataset POOL/PATH` or `--new-subvolume POOL/PATH` for a new folder of its own), or `--template dockge|dockhand` with `--port N`, `--stacks-dir DIR` and `--open-port` for a Docker manager. See [`pkr docker` and `pkr stack`](cli.md#pkr-docker-and-pkr-stack).

### Install a Docker manager

For a full compose editor in its own web UI, New stack installs **Dockge** (`louislam/dockge:1`, port 5001) or **Dockhand** (`fnsys/dockhand:latest`, port 3000) as a stack. **Install a Docker manager** on the empty Docker page starts there.

![Dockge from its template, in a new dataset](images/docker-new-dockge.png)

- **Web port:** where its web UI opens (`http://<nas>:<port>`).
- **Its stacks folder** (Dockge): where Dockge keeps the stacks it makes. It's mounted at the same path inside the container, as Dockge requires. Packrat finds those stacks there too, and shows them like any other.
- **Open port on the LAN:** opens the port in firewalld (in the default zone, now and at boot). With no firewall running, the port is reachable already, and the plan says so. On Debian with **ufw** active, Packrat adds no ufw rule: Docker publishes container ports past ufw's rules, so the port is reachable already, and the plan says that ([Docker and ufw](network.md#firewall)).

Both get Docker's socket, which is root on this NAS, and have their own login, without Packrat's two-factor. Pick a strong password on its first page, and keep its port off the internet. The compose file comes from the template; change anything before you start it.

## Start, stop, restart, update

| Action | What runs |
|---|---|
| **Start** | `docker compose up -d`: creates and starts the containers |
| **Stop** | `docker compose stop`: stops the containers and keeps them, with their data |
| **Restart** | `docker compose restart`: the same containers, with the settings they were made with |
| **Redeploy…** | `docker compose up -d` on a stack that runs: applies its compose file and `.env` as they are now. See [Redeploy](#redeploy). |
| **Update stack** | `docker compose pull`, then `docker compose up -d`: newer images, and new containers where the image or settings changed. Data in volumes and bind mounts stays. See [Update stacks](#update-stacks). |

Every command runs with the stack's own project name and files (`-p <name> -f <its compose file>`), the way `docker compose` and other managers run them, so every tool keeps seeing the same containers.

![Update stack shows its two commands before it runs](images/docker-redeploy.png)

Like every change, the actions need [managing mode](read-only-mode.md). In read-only mode the page and `pkr` still show the plan.

### Redeploy

A container keeps the settings it was made with, also through a restart. After a change to `.env` or the compose file, made here with **Save** or by another tool, **Redeploy…** applies it: only the containers whose settings changed are made again, and stopped ones start. Data in volumes and bind mounts stays. Unlike **Update stack**, it doesn't look for newer images.

Docker doesn't notice a change inside a file a container reads from a folder, such as an app's own config file. Tick **Recreate every container** in the review for those (`--force-recreate`). Everything in the stack then stops for a moment.

![Redeploy shows its command before it runs, and can recreate every container](images/docker-redeploy-up.png)

```console
$ sudo pkr stack up notes --recreate
```

In `pkr` the command is `stack up`; `pkr stack redeploy` is **Update stack**.

#### Renamed and removed services

Rename a service in the compose file, or take it out, and its old container has no place in the stack any more. **Redeploy…**, **Save and redeploy** and **Update stack** remove it (`--remove-orphans`), and the review names it first:

```console
$ sudo pkr stack up notes --dry-run
…
Warning: Redeploying removes notes-web-1: the compose file no longer has its service. Data in volumes and bind mounts stays; what is only inside the container goes.

  $ docker compose -p notes -f /NASPool/apps/notes/compose.yaml up -d --remove-orphans
```

- **Save** alone leaves the old container running until you redeploy. **Start** leaves it too.
- [Automatic updates](#automatic-updates) remove it as well, without a review.
- Services in a [profile](https://docs.docker.com/compose/how-tos/profiles/) that isn't on keep their containers.
- If one of the leftovers was made from another compose file (two stacks with the same project name), Packrat removes none of them, and the review says which one.

## A shell in a container

**Shell** on a running container opens a terminal under the stack: a shell inside the container (`/bin/bash`, or `/bin/sh` for images without bash, which Packrat switches to by itself). It's a real terminal: `top`, `vi`, colors, copy and paste and resizing work. **Full screen** gives it the whole screen; **End the shell** ends it, and **Open again** starts a new one.

- A container shell is often root inside the container, but only there, not on the NAS.
- Admins only, and never in read-only mode (Shell then shows the `docker exec` command to run over SSH, as it does for a stopped container).
- It ends when you close it, leave the page, sign out, lose your session, switch to read-only mode, or go 30 minutes without typing. Typing in the shell counts as activity, so your login doesn't time out while you're working in it. packratd's journal notes who opened which container's shell, and when it ended.
- It runs over a WebSocket from Packrat's own pages only; the shell is an exec with a terminal from Docker's Engine API.

From a terminal, `docker exec -it <container> sh` does the same; `pkr stack show` shows the command.

## Edit a stack's compose file

A stack Packrat manages has **Edit** on its compose file card. The editor takes the page's width and most of the window's height; drag its bottom right corner to change the height. Change the text (Tab indents two spaces), then **Review…**:

![Editing whoami's compose.yaml](images/docker-compose-edit.png)

- Packrat checks it with `docker compose config` in the stack's folder, including its `.env` and any additional Compose files in their recorded order. A file that doesn't check out shows Docker's message, and nothing is saved.
- Otherwise the review shows **what changes**, the storage each service uses (with the SnapRAID warning when a service writes to a SnapRAID pool), and where the version before is kept: `/etc/packrat/backup/stack-<name>-<file>.<time>`, the last 10 of them.
- **Save** writes the file; the containers keep running as they are until `docker compose up -d` runs (**Save and redeploy**, or [**Redeploy…**](#redeploy) later; a restart isn't enough). **Save and redeploy** also runs `docker compose up -d`, which recreates only the containers whose settings changed.
- Background refreshes keep your draft open. If the resolved configuration changes between review and save, review again before saving or redeploying.
- If the file changed on disk after you opened it (another tool such as Dockge, or someone over SSH), Packrat won't save over it: copy your changes and open the new version.

![The review: the change, the version kept, Save or Save and redeploy](images/docker-compose-review.png)

Only stacks Packrat manages can be edited ([adopt](#adopt-a-stack) a found one first). A stack with several compose files edits its first. Its `.env` has [a card of its own](#edit-a-stacks-env).

```console
$ sudo pkr stack edit whoami --file new-compose.yaml --redeploy
Edit the compose file of whoami

What Packrat will run:
  ~ /etc/packrat/backup/stack-whoami-compose.yaml.<time>   (the version before)
  ~ /NASPool/apps/dockge/stacks/whoami/compose.yaml   (as reviewed)
  docker compose -p whoami -f /NASPool/apps/dockge/stacks/whoami/compose.yaml up -d

The change:
  -     ports: ["8081:80"]
  +     ports: ["8090:80"]
…
```

## Edit a stack's .env

A stack Packrat manages has a **.env** card beside its compose file: the values the compose file reads (`${DB_PASSWORD}`), kept in the stack's folder. It lists the variables' names with their values hidden.

![The .env card, with the values hidden](images/docker-env.png)

- **Show values** shows the file as it is, passwords included. The values are sent to your browser only when you ask for them, here or with **Edit**.
- **Edit** opens the file (**Add** when the stack has none), then **Review…** checks the compose files with the new values (`docker compose config`). If they don't check out, Docker's message is shown and nothing is saved.
- The review lists **what changes by name only**: `+` added, `-` taken out, `~` a new value. It warns when a compose file still uses a variable you take out.
- **Save** writes the file; running containers keep their old values until you [redeploy](#redeploy), which the message after it offers. **Save and redeploy** also runs `docker compose up -d`, which recreates only the containers whose settings changed.
- The version before is kept as `/etc/packrat/backup/stack-<name>-.env.<time>`, readable by root only, the last 10 of them. **They hold the old passwords**, and stay when the stack is deleted: delete them yourself if they shouldn't.
- As with the compose file, a `.env` that changed on disk after you opened it isn't saved over.

A new `.env` is readable by root only (mode 600). One that's there keeps its permissions and owner. A `.env` that is a link to another file isn't edited here: edit the file it points to.

A variable in `.env` reaches a container only if the compose file passes it on, under `environment:` or with `env_file:`. If a service has `env_file: .env` and the file isn't there yet, Docker can't check the stack before it's saved, and the review says so.

![The review: names only, never the values](images/docker-env-review.png)

```console
$ sudo pkr stack env notes
/mnt/apps/notes/.env
  TZ
  DB_USER
  DB_PASSWORD
  LOG_LEVEL

With the values: pkr stack env notes --values
$ sudo pkr stack edit notes --env new.env --redeploy
Edit the .env of notes

What Packrat will run:
  ~ /etc/packrat/backup/stack-notes-.env.<time>   (the version before)
  ~ /mnt/apps/notes/.env   (as reviewed)
  docker compose -p notes -f /mnt/apps/notes/compose.yaml up -d

The change:
  ~ DB_PASSWORD   (new value)
…
```

## Delete a stack

**Delete <name>…** at the bottom of a managed stack's page removes its containers and its network (`docker compose --profile '*' down --remove-orphans`), and Packrat forgets it. That includes the containers of services you [renamed or removed](#renamed-and-removed-services), of any profile, and those made with `docker compose run`. (If one of those still runs for a service you renamed or removed, the review asks you to stop it first.) That's all it does unless you tick more:

- **Delete its folder**: the stack's own folder, with the compose file and everything the apps keep in it. When the folder is a ZFS dataset of its own, as a [new stack](#new-stack) gets by default, this is **Delete its folder and dataset**: the dataset is destroyed, **with all its snapshots**. The review names the dataset and says how many snapshots go and how old the oldest is.
- **Delete its Docker volumes**: the volumes Compose made for it, with their data, and the unnamed ones its containers made (listed by their long ID). They include volumes Compose made for it earlier that its compose file no longer names, or names only for a service behind a profile. Exactly the volumes in the review are deleted, by name. Volumes marked `external` in the compose file always stay.

Both are off at first and show their size. Type the stack's name to confirm. You're then back on the main Docker page, which says when the stack is deleted. If you kept its folder in a place Packrat looks for stacks, it's still listed there, as **found**.

![Deleting a stack: its folder and volumes are kept unless ticked](images/docker-delete.png)

![Deleting a stack in a dataset of its own: the dataset and its snapshots are named before they go](images/docker-delete-dataset.png)

- **Folders outside the stack's own**, such as your media, are never touched. The review names them.
- A folder or volume that **something else uses** can't be deleted: another stack or container, a share, or another stack's files in the folder. The review says what uses it. For volumes, that includes a stack that is down but names the volume in its compose file, as `external` or by the same name: take it out of that file first.
- If the Compose project also has a container **from another compose file** (two stacks with the same project name), that one stays. So do the stack's own leftover containers, which Docker can't remove separately, and the folder and volumes. The review names the containers.
- When Packrat **can't tell**, it doesn't delete: if Docker's volumes can't be listed, or another stack's compose file can't be read, the volumes stay, and the review says why. The stack can still be deleted without them.
- What goes is what you reviewed. If the volumes change after the review (one more, one fewer, or another one made under the same name), nothing is deleted and you review it again. A job that had to wait checks this again right before it starts.
- **To keep the snapshots of the stack's own dataset, don't tick its folder.** You can destroy the dataset later from the [pool's page](datasets.md). Copies made elsewhere, by replication or a backup, always stay.
- If the dataset's snapshots change after the review (a snapshot plan took one, for example), nothing is deleted and you review it again.
- A dataset with **other datasets inside it** isn't destroyed: the review names them. Move or destroy them first.
- [Snapshot plans, backup plans and sync jobs](backups.md) that use the dataset are updated once it's gone, as when you destroy it from the pool's page. The review lists what changes in them.
- If ZFS can't destroy the dataset, because a program still has a file open in it for example, the job fails and says why. The stack is then down but still managed, with its files: close what uses it and delete the stack again.
- A folder inside a larger dataset is deleted as a folder, and the dataset stays. Its snapshots keep what they hold.
- Images stay: remove them on the [Images tab](#images-volumes-and-networks). So do the firewall ports Packrat opened for the stack; the review lists them.

If you keep the folder, the stack can come back: `docker compose up -d` in it, then adopt it. A stack Packrat doesn't manage has to be [adopted](#adopt-a-stack) before it can be deleted.

```console
$ sudo pkr stack delete notes --folder --volumes
```

## Images, volumes and networks

The tabs under the page's title switch from **Stacks** to **Images**, **Volumes** and **Networks**. Above them, what Docker's things take: images (and how much of that nothing uses), volumes, the containers' own writable layers, and the build cache, with **Clear it…** (`docker builder prune`).

Everything is removed through a plan, and only what no container uses, running or stopped. A volume that a stack's compose file names stays too. Read-only mode refuses.

**Images:** each image's tags, ID, size, age, and the stacks and containers that use it. **Remove…** removes one nothing uses; **Remove untagged** removes the untagged ones (left behind by pulls), **Remove unused** every image nothing uses. Both leave the images a stack can still [go back to](#go-back-to-the-previous-images). A stack that's down with no containers pulls its images again at its next start. New versions come with **Update stack** on the stack's page.

![The Images tab: what each image is used by, and the unused ones](images/docker-images.png)

**Volumes:** each volume's size, where it is (the disk or pool holding Docker's data folder), and who uses it. Volumes hold data, so they're removed **one at a time, only when unused, with the name typed**; there's no "remove all unused". The plan says how much data goes. If Docker reports a different size or volume identity, review the new plan and type the volume name again. If Packrat cannot verify container usage, cleanup stops until Docker can answer.

A stack with no containers still needs its volumes at its next start. Such a volume shows the stack and **(no container)** under Used by, and can't be removed, also when only a service behind a Compose profile names it. To remove it, [delete the stack](#delete-a-stack) with its volumes, or take the volume out of its compose file first. If the compose file of a stack with no containers can't be read, Packrat removes no volume until you fix it, because it can't tell what that stack needs. For a stack that does have containers, the plan says that only the volumes they use are known. Packrat checks the stacks on the Docker page: it doesn't know about a compose file elsewhere that has no containers.

![Removing an unused volume: its name typed first. The volume of a stack with no containers can't be removed](images/docker-volumes.png)

**Networks:** each network's driver, subnet and containers. Docker's own (`bridge`, `host`, `none`) stay; **Remove unused** removes the rest that no container is on, and a stack's network comes back when the stack starts. A network whose subnet overlaps your LAN is flagged: containers on it can't reach that part of the LAN.

![The Networks tab, with a network that overlaps the LAN](images/docker-networks.png)

```console
$ pkr docker images
IMAGE                  ID            SIZE      CREATED       USED BY
amir20/dozzle:latest   9acf3d1fbaa7  96.3 MiB  5 Dec 16:21   dozzle · dozzle
busybox:latest         a46257e06c82  6.4 MiB   13 May 02:21  unused
…
$ sudo pkr docker image prune --all
$ sudo pkr docker volume rm old_postgres-data
What Packrat will run:
  docker volume rm old_postgres-data

Goes: The volume old_postgres-data and its 20.0 MiB of data, for good. No container or stack uses it.

Type old_postgres-data to remove it:
$ sudo pkr docker network prune
```

## Newer images

Once a day Packrat asks the registries whether the images of the stacks it manages have a newer build. Nothing is downloaded and nothing is updated: when there is one, the stack gets an **Update** badge, the bar above the stacks counts them, and one [notification](notifications.md) (Info) lists what's new since the last one. [**Update stack**](#update-stacks) then gets it. This works in read-only mode too.

- **Check for updates** asks now. **Check daily** turns the daily check off, for every stack; it's on unless you turn it off.
- Packrat looks for a newer build of the **same tag**. `postgres:17` gets the newest 17; it never becomes `postgres:18`, which stays an edit of the compose file.
- The first check comes a few minutes after Packrat starts. A stack you start, update or adopt is looked up right after.

Some images have no answer, and Packrat says which:

| It says | Why |
|---|---|
| **Pinned** | The compose file names one exact image (`@sha256:…`), so there is never a newer one. |
| **Built here** | The image was built on this system: no registry has it. |
| **Can't be checked** | The registry didn't answer, or needs a login; the reason is under the containers. |

For a private registry, sign in as root on the NAS (`sudo docker login registry.example.com`). Packrat uses the logins in `/root/.docker/config.json`, each for its own registry only, and never shows them. A login kept by a Docker credential helper can't be used.

The check sends each registry the names of the images you use from it, as `docker pull` does. A registry that says there were too many requests is left alone until the next day.

```console
$ sudo pkr stack check
STACK   IMAGE                  REGISTRY
dozzle  amir20/dozzle:latest   up to date
whoami  traefik/whoami:latest  newer image

Update a stack with: pkr stack redeploy <name>, or all of them with: pkr stack update --all
```

## Update stacks

**Update stack** on a stack's page shows what changes and what stays, then runs as a [job](jobs.md), so it goes on when you close the page:

1. It downloads the images. The containers keep running, and until this is done you can cancel: nothing has changed.
2. If an image changed, it notes the images the containers ran, and takes a snapshot when it can (below).
3. It starts the new containers.
4. It watches them for two minutes. Each container that ran before has to be running, not restarting over and over, and healthy if it has a health check (a slow one gets up to ten minutes). For an image without a health check, "running" is all Packrat can tell: open the app and look.

**Update all…**, in the bar above the stacks, does this for every running stack with a newer image, one after the other. Untick the ones you'd rather do yourself. If one doesn't come up, the rest still go on. A stopped stack is left out, because updating starts it: update it from its own page.

![Update all: each stack, its images, and whether it gets a snapshot](images/docker-update-all.png)

![Two stacks being updated, one after the other](images/docker-updating.png)

An update waits for a move, a backup or a restore of the same stack's folder to finish, and they wait for the update.

To back up a stack's data, pick it in a restic plan: see [Back up stacks](backups.md#back-up-stacks).

### A snapshot first

When the stack's folder is a ZFS dataset or Btrfs subvolume of its own, Packrat takes a snapshot of it just before the new containers start (`packrat-update-<date>-<time>`), and keeps the latest three. Docker's own volumes and folders elsewhere aren't in it; the review names them. If the snapshot fails, the update stops there and the containers stay as they are. Packrat never rolls a snapshot back by itself: copy files out of it in [Files](files.md#earlier-versions-and-snapshots-zfs-and-btrfs), or roll it back yourself with the stack stopped.

A new stack gets a dataset or subvolume of its own if you tick that in **New stack**, and an existing one when you [move it](#move-a-stack-to-a-pool).

### When it doesn't come up

The stack then says which container doesn't stay up, with the last lines it wrote, and a [notification](notifications.md) reports the failed job. Packrat leaves it as it is, for you to choose:

- **Go back to the previous images…** (below).
- **Open the job's log**, or fix the compose file and update again.
- **Leave it** puts the message away.

![An update that didn't come up: what the container wrote, and the way back](images/docker-update-failed.png)

### Go back to the previous images

After an update, the stack's page and `pkr stack rollback` can take it back to the images it ran before. They are kept until its next update that comes up; after an update that didn't, the ones that last worked stay. Going back is a job too, watched the same way; it doesn't wait for other stacks' updates.

**This brings back the program, not its data.** An app that changed its database when the new version first started may not run on the older one, or may damage the data. If there is a snapshot from before the update, the review names it.

![Going back: what it brings back, and the commands](images/docker-rollback.png)

Going back isn't possible when the compose file has `pull_policy: always` (Docker would fetch the newest again; the update's review says so beforehand), or when it now names another image. Afterwards the registry still has the newer build, so **Update stack** still offers it, but you aren't notified about it again.

### Automatic updates

Turn on **Update automatically** in a stack's **Updates** card, or `pkr stack auto-update <name> on`. It's off for every stack until you do.

Packrat then updates the stack in the [maintenance window](updates.md) (Sundays 04:00–06:00 unless you change it), after the system's own updates, when it has a newer image and is running. It asks the registries again at the start of the window, also when the daily check is off. Each update is the same job as **Update stack**, with the snapshot and the two minutes of watching, one stack after the other. None starts once the window has closed; one already under way finishes.

![Update automatically, in the Updates card](images/docker-auto-update.png)

What happens when one doesn't come up depends on the stack:

| Stack | Packrat |
|---|---|
| Any other | goes back to the previous images once, and warns you |
| Has a database (recognized by the image's name: PostgreSQL, MariaDB, MongoDB and others) | warns you and leaves it as it is: the new version may have upgraded the data, and the older one could harm it |
| Has `pull_policy: always` in its compose file | warns you: it can't go back |

A database that Packrat doesn't recognize, or one built into an app (such as SQLite), counts as any other. If you'd rather decide yourself for such an app, leave its automatic updates off.

An image that didn't come up, or that you took back by hand, isn't brought again by itself: Packrat waits for a newer one. **Try the update again…** on the stack's page does it anyway.

![An automatic update that didn't come up: Packrat went back](images/docker-auto-back.png)

You get one [notification](notifications.md) (Info) with what was updated, and a Warning for each stack that wasn't. In read-only mode nothing is updated.

```console
$ sudo pkr stack auto-update whoami on
whoami updates by itself in the maintenance window (Sundays 04:00–06:00), when there's a newer image and it runs. If an update doesn't come up, Packrat goes back to the previous images once, and warns you.
```

## From the command line

```console
$ sudo pkr docker
Docker 29.10.1 · Compose 5.8.1 · data root /var/lib/docker · 3 stacks · 2 containers

STACK   STATE                     PACKRAT  IMAGES       FOLDER
dozzle  running (1 of 1 running)  managed  up to date   /NASPool/apps/dockge/stacks/dozzle
media   no containers             found    -            /NASPool/apps/dockge/stacks/media
whoami  running (1 of 1 running)  managed  newer image  /NASPool/apps/dockge/stacks/whoami

1 stack has newer images (checked 25 Dec 09:12). Check now: pkr stack check

Warning (media): downloader writes to /mnt/media/downloads on a SnapRAID pool: changes there aren't protected until the next sync.

$ sudo pkr stack show media
Stack    media
Files    /NASPool/apps/dockge/stacks/media/compose.yaml
State    no containers
Packrat  found (pkr stack adopt media to manage it)

Storage:
  /mnt/media                                read only     mediaPool · SnapRAID + mergerfs
  /mnt/media/downloads                      read / write  mediaPool · SnapRAID + mergerfs
  /NASPool/apps/dockge/stacks/media/config  read / write  NASPool/apps · ZFS dataset

Warning: downloader writes to /mnt/media/downloads on a SnapRAID pool: changes there aren't protected until the next sync.

$ sudo pkr stack redeploy whoami
Update stack whoami

  Newer image  whoami-whoami-1
  Snapshot     none: its folder isn't a dataset or subvolume of its own

What Packrat will run:
  docker compose -p whoami -f /NASPool/apps/dockge/stacks/whoami/compose.yaml pull
  docker compose -p whoami -f /NASPool/apps/dockge/stacks/whoami/compose.yaml up -d

Note: It runs as a job. Afterwards Packrat watches the containers for two minutes, and keeps the old images so you can go back. Data in volumes and folders stays.

Apply this plan? [y/N] y
Started job 12 (Update whoami). Follow it with: pkr job show 12

$ sudo pkr stack logs dozzle dozzle --tail 20   # one service
$ sudo pkr stack logs dozzle                    # the whole stack
```

All commands are in the [command line reference](cli.md#pkr-docker-and-pkr-stack).

## On a phone

The containers become a list with a **Logs** button each; the shell command opens full screen. In the log viewer, **Change** opens the list of containers, and each line's text has its own row.

![The log viewer on a phone](images/phone-docker-logs.png)

![The Docker page on a phone](images/docker-phone.png)

## Not yet supported

- Not yet: moving the data in Docker volumes to a pool, a Containers tab, and containers that don't belong to a Compose project.

## Screenshots

The screenshots come from the dev VM in managing mode, with `whoami` (from an older image: `docker pull traefik/whoami:v1.10`, `docker tag` it `traefik/whoami:latest`, `docker compose up -d`) and `dozzle` adopted and the stopped `media` stack (it writes to the SnapRAID pool) left found:

```sh
make docs-screenshots SHOTS="docker docker-media docker-redeploy docker-logs docker-logs-fields phone-docker-logs docker-phone docker-new docker-new-dockge"
```

`docker-logs`, `docker-logs-fields` and `phone-docker-logs` need the stack `logdemo` for as long as they're taken: `dev/vm/scenarios/docs-docker-logs.sh` makes it, half a minute before, and with `remove` takes it away.

`docker-adopt`, `docker-move`, `docker-move-directory` and `docker-moved` need a running stack `notes` in `/opt/stacks/notes` with a full path in its compose file: found for the first, adopted for the next two, moved for the last. The pictures of the move take another stack's name from `PACKRAT_MOVE_STACK`. `docker-delete-old` needs it moved too.

The `docker-update-*` pictures, `docker-updating` and `docker-rollback` need two running stacks with newer images (one in a dataset of its own), a stopped one, and a stack `two` whose newest image exits as it starts, updated. A registry in the VM (`registry:2`) gives them their images.

`docker-delete` needs a managed stack `notes` with a Docker volume.

`docker-compose-edit` and `docker-compose-review` need `whoami` adopted, on port 8090 (`pkr stack edit whoami --file … --redeploy`). `docker-env` and `docker-env-review` need a managed stack `notes` with a `.env` that has `TZ`, `DB_USER` and `DB_PASSWORD`, all used by its compose file. `docker-images`, `docker-volumes` and `docker-networks` also need an unused image (`docker pull busybox`), an unused volume with data (`docker volume create old_postgres-data`, then write 20 MB into it from a container), a stack `wiki` with a volume and no containers (`docker compose create`, then `down`) and a network inside the LAN (`docker network create --subnet 192.168.122.128/25 test_net`).
