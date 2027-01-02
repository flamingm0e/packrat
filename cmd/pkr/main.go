// Command pkr is the Packrat command-line client. It talks to packratd
// over the same API as the web UI.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"packrat/internal/docker"
	"packrat/internal/proxy"
	"path/filepath"
	"strings"
	"time"

	"packrat/internal/api"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/manage"
	"packrat/internal/replication"
	"packrat/internal/status"
	"packrat/internal/version"
	"packrat/internal/wireguard"
)

const usage = `pkr: the Packrat command line

Usage:
  pkr [flags] <command> [args]

Commands:
  status               Summary of this Packrat system
  apps                 Overview's apps: picked Docker containers and shortcuts, in page order
  apps candidates      Running containers you can add, their ports, and which answer as web pages
  apps add --container NAME [--port N] [--name TEXT] [--group TEXT] [--description TEXT] [--icon auto|letters|ICON]
  apps add NAME --url URL [--group TEXT] [--description TEXT] [--icon …]
                       Add a tile (its icon is downloaded from dashboard-icons now; none: its initials)
  apps set ID [--name …] [--group …] [--description …] [--url URL] [--port N] [--scheme http|https]
              [--icon auto|letters|ICON] [--icon-file FILE]
                       Change a tile (--url "" on a Docker app: back to its port)
  apps remove ID       Take a tile off Overview (the container keeps running)
  apps order ID…       Put the tiles in this order (every app, once)
  apps rename-group FROM TO
  systems              Linked Packrat systems: the ones this NAS can open, and the ones that can open it
  systems code [--watch-only]
                       A one-time link code (15 minutes) for another system to link to this NAS
  systems link ADDRESS --code CODE [--watch-only] [--color 1-6] [--fingerprint SHA256] [--yes]
                       Link another system: checks it, shows its fingerprint to compare, then links
  systems set NAME [--access full|watch] [--color 1-6]
                       Change a link (more access is asked of the other system)
  systems remove NAME  Remove a link, here and on the other system
  systems allow NAME full|watch
                       The most a system that can open this NAS may do (watch: at once)
  systems revoke NAME  End a system's link to this NAS
  systems copies [NAME]  Linked systems whose ZFS copies are stored here, and whether they're on time
  systems allow-copies NAME --pool POOL [--limit 12T|none] [--always-keep daily=7]
                       Let a linked system store its copies here (also changes the limit and what's kept)
  systems stop-copies NAME    Take no more copies from it (the ones here stay)
  systems remove-copies NAME  Delete its copies here [--settings: only the ones of its settings] [--confirm NAME]
  systems hand-over NAME --from NAME@DATE
                       A reinstalled NAS linked again: let it have the copies the earlier one left here
  systems refuse-copies NAME  It isn't the same NAS: it gets none of them (they stay here)
  --system NAME …      Run any command on a linked system, through this NAS
  desktop              The default desktop, and who has changed theirs
  desktop show NAME [--share-user]
                       Someone's desktop: home, icons, wallpaper, dock and their own shortcuts
  desktop reset NAME [--share-user]
                       Remove someone's desktop and picture: they get the default again
  desktop default set --from NAME [--share-user]
                       Make a copy of someone's desktop the default (nobody's own changes)
  desktop default clear
                       Remove the default: people without their own get the built-in one
  enclosure            Where each disk sits: every bay with its disk, then disks in no bay
  enclosure set FILE   Save the layout from a TOML file (- for standard input)
  enclosure models     The known cases: each one's bays as a layout to start from
  enclosure set --model ID
                       Save a known case's layout, every bay empty
  enclosure clear      Remove the layout
  enclosure rack [--units N] MODULE…
                       Build a 10-inch rack from the top: itx vent ssd4 ssd4 plate=NASSD
                       (disks stay with their modules)
  enclosure rack modules
                       What a rack is built of: each module, its height and bays
  disk list            All disks with size, pool, temperature and health
  disk show <disk>     One disk: details, SMART and where it is used
  disk mount <disk>    Mount the filesystem already on a disk in no pool, as it is
                       [--mount DIR] [--read-only] [--once: not at boot] [--partition P]
  disk format <disk> --name NAME [--fs xfs|ext4|exfat] [--mount DIR] [--wipe SERIAL]
                       One filesystem on a blank disk (an old one: --wipe with its serial)
  disk unmount <dir>   Unmount a single disk and stop mounting it at boot
  disk spindown <disk> [--after 10m|20m|30m|1h|2h|never]
                       Spin a disk down now, or a disk in no pool when it's idle that long
  disk locate <disk> [--off]
                       Blink the LED of the disk's bay (installs ledmon the first time)
  disk test <disk> short|long
                       Start a SMART self-test now [--wait]
                       (<disk> = name, by-id link, WWN or serial)
  logs [SERVICE]       The system's log, newest last: everything, a service's (smb), or the kernel's (kernel)
                       [--service smb] [--kernel] [--level error|warning] [--search TEXT] [--boot -1|all] [--since 24h] [--until TIME] [--tail N] [--follow]
  logs keep            Keep the log across restarts, on a system that loses it [--dry-run] [--yes]
  top                  CPU, memory, disks and network now, and what's using them
                       (grouped by service, container and job) [--processes|--tree] [--sort cpu|mem] [--range 1h]
  pool list            All storage pools (ZFS, mdadm, SnapRAID, mergerfs, Btrfs)
  pool show <pool>     One pool: members, roles and facts
  pool scan            Pools Packrat can adopt or import, with their old schedules
                       [--probe] also look for SnapRAID arrays on unmounted disks
                       (mounts each one read-only for a moment; wakes the disks)
  pool adopt <pool>    Let Packrat look after a pool that is already running
                       (no commands on the pool). [--no-maintenance] [--no-alerts]
                       [--disable-old-schedule]
                       An mdadm array: [--as NAME] and, when it isn't mounted,
                       [--mount DIR] [--read-only] [--persist]
  pool mount <pool>    Mount a running mdadm array Packrat manages that isn't mounted
                       [--mount DIR] [--read-only] [--persist]
  pool merge <pool>    Remove the second record of an mdadm array whose Btrfs filesystem
                       was adopted as a pool of its own (nothing is done to the array)
  pool import <pool>   Import an exported ZFS pool, an unassembled mdadm array, a
                       SnapRAID array found by pool scan --probe, or an unmounted Btrfs filesystem
                       ZFS:   [--as NAME] [--read-only] [--force] [--upgrade] [--load-keys]
                       mdadm: [--as NAME] [--mount DIR] [--read-only] [--fsck] [--persist]
                       SnapRAID: [--as NAME] [--mount DIR] [--read-only] [--diff-first]
                         [--policy POLICY] [--min-free SIZE] [--spindown 20m]
                         and one config source:
                         --snapraid-config sdb1:/snapraid.conf  (found on that disk)
                         --snapraid-config FILE                 (a file on this machine)
                         --from-content                         (rebuilt from content files)
                         --map sdb1=d1,sdc1=d2,sdh1=parity      (by hand)
  pool disks           Disks a new pool can use: blank, old (wiped after typing the
                       serial) or in use (and why)
  pool create <name> --engine zfs|mdadm|snapraid|btrfs --disks sdb,sdc,…
                       Create a pool on blank disks. Old disks need --wipe DISK=SERIAL.
                       ZFS:      [--layout mirror|raidz1|raidz2|raidz3] [--compression lz4|zstd|off]
                                 [--encrypt passphrase] [--mount DIR]
                       mdadm:    [--layout raid1|raid5|raid6|raid10] [--fs xfs|ext4]
                                 [--chunk 256K|512K|1M] [--mount DIR]
                       SnapRAID: [--parity 1|2] [--policy POLICY] [--min-free SIZE] [--mount DIR]
                                 [--spindown 10m|20m|30m|1h|2h]
                       Btrfs:    [--layout single|raid1|raid1c3] [--metadata PROFILE]
                                 [--compression zstd:1|zstd:3|lzo|off] [--mount DIR]
                       Shows the plan, then asks you to type the pool's name;
                       --dry-run only shows it, --yes skips the question.
                       [--no-maintenance] [--no-alerts] [--disable-old-schedule]
  pool add-disk <pool> --for PURPOSE --disks DISK[,DISK]
                       Add a disk to a managed pool. PURPOSE: data or parity (SnapRAID);
                       vdev, attach or spare (ZFS); grow or spare (mdadm);
                       grow or convert (Btrfs: convert makes a single pool raid1).
                       [--wipe DISK=SERIAL] for an old disk. Long parts run as a job.
  pool replace-disk <pool> <old-disk> --with DISK [--copy|--rebuild]
                       Replace a disk: --copy while it still works (default),
                       --rebuild when it failed or is gone. [--wipe DISK=SERIAL]
  pool remove-disk <pool> <disk>
                       Take a disk out of a Btrfs pool: Btrfs moves its data onto
                       the other disks first (a job).
                       add-disk, replace-disk and remove-disk show the plan, then ask
                       you to type the pool's name (add) or the disk (replace, remove).
  pool spindown <pool> [--after 10m|20m|30m|1h|2h|never]
                       When the pool's idle disks are spun down (none: show it)
  pool destroy <pool> [--wipe-disks]
                       Destroy a managed pool and its data. Shows what will be lost
                       and what uses it (shares, stacks, plans and jobs are removed
                       first), then asks you to type the pool's name, even with --yes.
                       --wipe-disks also clears the disks for a new pool.
                       [--dry-run] [--confirm <pool>] (scripts: the name, not typed)
  pool unlock <pool> [dataset]
                       Load the keys of locked encrypted ZFS datasets and mount
                       them (asks for each passphrase; never stored)
  pool unmanage <pool> Stop managing a pool (turns old schedules back on;
                       the pool itself stays as it is)
                       adopt, import, unlock and unmanage show the plan and ask before
                       applying; --dry-run only shows it, --yes skips the question
  pool scrub|trim|check|sync <pool>
                       Run a pool's maintenance now (sync: snapraid diff and the
                       sync guard first; --force overrides the guard once) [--wait]
  maintenance          Running jobs, what's next, every pool's schedule
  maintenance set <pool|smart> <task> [--on|--off] [--daily|--weekly DAY|--monthly DAY]
                       [--at HH:MM] [--guard N] [--percent N --older DAYS]
                       Change a schedule (task: scrub, trim, check, sync; smart: short, long)
  job list             Running and waiting jobs, then the last 20 finished
  job show <id>        One job with its log
  job cancel <id>      Stop a running job, or drop a waiting one
  job dismiss <id>     Take a failed or warned job off Needs attention (it stays in the history)
  job dismiss --all    Take every job that needs attention off it
  notify               Channels, where each event goes, quiet hours, recent alerts
  notify set email|ntfy|telegram|gotify [settings]
                       Set up a channel; passwords and tokens are asked for, never
                       given as arguments. email: --smtp HOST[:PORT] [--security
                       starttls|tls|none] [--user NAME] --from ADDR --to ADDR[,ADDR]
                       ntfy: --url https://server/topic [--secret]  gotify: --url URL
                       telegram: --chat ID   (--secret: ask for a new secret)
  notify on|off|remove|test <channel>
  notify route <event> <channel,…|none> [--level critical|warning|info]
  notify quiet HH:MM-HH:MM|off   Quiet hours: Info and Warning wait; Critical sends
  notify pause [MINUTES|off]     Mute all but Critical (default 60 minutes)
  notify heartbeat [set|test|off]
                       A call every 5 minutes to a service that tells you when they
                       stop. set: asks for its web address, then makes a call
  alerts [--all]       Alert history with what was sent where (an open alert shows its #number)
  alerts dismiss <id>  Take an open alert off the open alerts (it stays open until it clears)
  dataset list <pool>  A ZFS pool's datasets and volumes with their main properties
  dataset show <dataset>       Every property (set here or inherited) and its snapshots
  dataset snapshots <dataset>  Its snapshots, newest first
  dataset create <dataset> [--preset general|media|db|backup | --volume SIZE]
                       [--quota SIZE] [--encrypt passphrase|keyfile]
  dataset set <dataset> prop=value… (value "inherit" drops the local value)
  dataset rename <dataset> <new-name>   (same pool)
  dataset destroy <dataset> [--recursive] [--confirm <dataset>]   asks you to type the name
  subvolume list <pool>        A Btrfs pool's subvolumes: compression, copy-on-write, snapshots
  subvolume snapshots <pool>   Its snapshots, newest first
  subvolume create <pool>/<path> [--preset general|media|vm|backup]
  subvolume set <pool>/<path> compression=none|zstd:1|zstd:3|lzo|inherit read-only=true|false
  subvolume snapshot <pool>/<path> [--name NAME]   read-only, into <pool>/.snapshots/<path>/
  subvolume rename <pool>/<path> <pool>/<new-path>
  subvolume delete <pool>/<path> [--recursive] [--with-snapshots] [--confirm <pool>/<path>]
                       also deletes a snapshot (<pool>/.snapshots/…); asks you to type the name
  remote [list]        rclone remotes (Storage › Remotes): type, last test, what uses them
  remote add NAME TYPE [key=value …]
                       New remote (key=- reads a secret from stdin); tested after
  remote import RCLONE.CONF [NAME …]
                       Import remotes from an rclone.conf (all, or the names given)
  remote test NAME · remote remove NAME
  remote mount NAME [--mount DIR] [--path P] [--cache full|writes|off] [--cache-size 50G] [--cache-on POOL-MOUNT]
                       Mount a remote (a systemd unit, back after a restart) to share it [--dry-run] [--yes]
  remote unmount NAME  Stop the mount and remove its unit
  files                The places Files can open (the file browser): shares; for admins also the mounted
                       pools (pool/NAME) and disks (disk/NAME), which take SHARE's place below, opened as root
  files ls SHARE[:PATH] [--snapshot ID] [--all]   (--all: hidden files too)
                       A folder's files: mode, owner, size, modified
  files snapshots SHARE[:FOLDER]
                       ZFS snapshots that hold a share's folder (for --snapshot): those of the dataset the folder is on;
                       for admins also the share's restic backups (restic:REPO:ID)
  files versions SHARE:PATH [--backups]
                       A file in each of the newest snapshots: same, different, not there yet
                       (--backups: in the newest 12 restic backups of the share's plans, admins)
  files get SHARE:PATH [LOCAL|-] [--snapshot ID]
                       Download a file (a folder comes as a .zip)
  files put LOCAL SHARE:PATH [--replace]
                       Upload a file
  files edit SHARE:PATH
                       Edit a text file (UTF-8, up to 2 MiB) in $VISUAL or $EDITOR (else vi). Saved only if nobody
                       changed it meanwhile; the old version goes to the recycle bin
  files cp FROM:PATH… TO:FOLDER   Copy between shares, pools and disks, as a job: a review first (size, room,
                       owners). A name that's taken is skipped, unless --replace newer (older files there)
                       or --replace differ: the old ones go to the recycle bin [--dry-run] [--yes] [--wait]
  files mkdir SHARE:PATH · files mv SHARE:PATH NEW-PATH   (NEW-PATH is in the same place)
  files mv FROM:PATH… TO:FOLDER   Move to another share, pool or disk, as a job, reviewed like files cp: it copies,
                       checks the copy, then puts the originals in the recycle bin [--replace newer|differ]
                       [--dry-run] [--yes] [--wait]
  files rm SHARE:PATH…  Move to the share's recycle bin (kept 14 days)
  files restore SHARE:PATH --snapshot ID [--to FOLDER] [--replace]
                       Copy back from a snapshot (as "name (restored)" unless --replace)
  files bin SHARE [--user NAME] [--older DAYS]
                       The recycle bin: each delete (newest first), what it held, when it's emptied
                       (a share user sees their own; an admin everyone's, or --user's)
  files bin restore SHARE ID…   Put deletes back where they were: nothing is replaced, and an item
                       with something in its place now stays in the bin
  files bin rm SHARE ID…        Delete deletes from the bin for good
  files bin empty SHARE [--user NAME] [--older DAYS]   Empty the bin for good (asks first)
                       [--dry-run] [--yes]
  share list           Shares Packrat manages, and the ones found in smb.conf and /etc/exports
  share show <name>    One share: access, its smb.conf section, its export, how to connect
  share space <name>   What each user's files take in the share, and their limits (ZFS)
  share create <name> (--dataset POOL/NAME [--preset P] | --path DIR) [--smb] [--nfs] [--rsync]
               [--rw a,@group] [--ro b] [--everyone none|r|rw] [--guest none|r|rw] [--comment TEXT]
               [--encryption off|desired|required] [--no-macos] [--nfs-clients NET=rw,HOST=ro]
  share set <name> [the same flags] [--no-smb] [--no-nfs] [--no-rsync] [--macos]
                       [--time-machine [--tm-limit 1T|none]] [--no-time-machine] [--webdav | --no-webdav]
  share enable|disable <name> smb|nfs|rsync
  share delete <name>  Stop sharing it (the folder or dataset and its files stay)
  share adopt <name>…  Take over shares from smb.conf / /etc/exports, as they are
               [--drop-unknown] [--reset-global]
  share check <name>   Who is refused by what was in the share before (reads every folder, changes nothing)
  share apply-access <name>   Give everything inside the share's access, as a job: a review first, only adds,
                       can be undone [--dry-run] [--yes] [--wait]
  share undo-access <name>    Put back the permissions from before the last apply-access [--dry-run] [--yes] [--wait]
  share unmanage       Stop managing shares: put the hand-written files back
  snapshot list        ZFS snapshot plans, other tools' snapshot schedules and snapshots
  snapshot show <plan> One plan: schedule, retention, last run, newest snapshots
  snapshot create <plan> --datasets POOL/DS[,…] | --subvolumes POOL/PATH[,…] (Btrfs)
               [--recursive] [--every 15min|hourly|daily [--at HH:MM]]
               --keep hourly=24,daily=14,weekly=8,monthly=12 [--off] [--disable-old-schedule]
  snapshot set <plan> [the same flags] [--on]
  snapshot delete <plan>   Delete the plan (its snapshots stay)
  snapshot remove <dataset>@<snapshot>… [--confirm NAME|COUNT]
                       Delete ZFS snapshots for good, whoever made them: a review, then asks
                       you to type the name (several: how many there are)
  snapshot remove --group PREFIX [--dataset DS] [--confirm COUNT]
                       Delete every snapshot of another tool whose name starts with PREFIX
                       (the groups pkr snapshot list shows, like autosnap_); --dataset: only that dataset's
  snapshot run <plan>  Take the plan's snapshot now (and prune) [--wait]
  restic list          restic backup plans and their repositories
  restic show <plan>   One plan: sources, repository, retention, last run, snapshots
  backup coverage      What has a copy off its pool, where and how old, and what has none (the 3-2-1 check)
  backup coverage show NAME            One share, stack or dataset: each copy, and what isn't counted
  backup coverage needed NAME yes|no   no: it can be lost, so it doesn't count
  backup coverage offsite DESTINATION yes|no   Whether a destination is away from this NAS's building
  restic stacks        What a plan can back up of each stack: folders, volumes, sizes, and which can be in a snapshot
  restic create <plan> --sources DIR[,…] and/or --stacks STACK[,…] --repository NAME
               [--stop STACK[,…]] [--leave-out STACK:FOLDER[,…]] [--take STACK:FOLDER[,…]]
               [--every manual|hourly|daily [--at HH:MM] | --after RCLONE-JOB]
               [--exclude A,B] --keep daily=7,weekly=4,monthly=24 [--test monthly|off] [--off]
  restic set <plan> [the same flags] [--on]
  restic delete <plan> Delete the plan (the repository and its snapshots stay)
  restic run <plan>    Back up now, then remove old snapshots (not on an append-only server) [--wait]
  restic check <plan|repository>  Check the repository (reads 5% of the data; --full: all of it) [--full] [--wait]
  restic test <plan>   Restore up to 1 GB of the newest snapshot to a scratch folder now, and check it [--wait]
  restic copy [list]   Second copies: a repository's snapshots copied to another repository
  restic copy show <name>   One copy: its repositories, plans, rule and last run
  restic copy create <name> --from REPOSITORY --to REPOSITORY [--plans PLAN[,…]]
               [--after-backups | --every hourly|daily|manual [--at HH:MM]] --keep daily=7,weekly=8,monthly=12 [--off]
  restic copy set <name> [the same flags] [--on]
  restic copy delete <name>   Stop copying (what was copied stays)
  restic copy run <name>      Copy now [--wait]
  restic snapshots <repository> [--plan PLAN|other]   Its restore points (other: another restic client's)
  restic ls <repository> <snapshot> [PATH]   A folder in a snapshot, compared with the NAS now
  restic get <repository> <snapshot> PATH [LOCAL|-]   Download a file, or a folder as a .zip
  restic restore <repository> <snapshot> PATH… [--to DIR]   Restore where they were (or into DIR), after a
                       review, as a job: a name that's taken gets (restored) [--dry-run] [--yes] [--wait]
  settings list        The backup of this NAS's own settings: where it goes, its copies, the recovery sheet
  settings backup      Back the settings up now [--wait]
  settings backup [--repository NAME[,NAME]] [--to-system NAME[,NAME]] [--at HH:MM] [--keep daily=14,monthly=12]
                       Turn it on or change it: restic repositories, linked systems, or both (none: no more there)
  settings backup --off   Stop (the copies stay)
  settings restore --repository PLACE [--on-pool POOL] [--backup ID] [--leave-out GROUP,…] [--answer QUESTION=ANSWER,…]   Bring back a NAS's settings from its backup (--dry-run: the review only)
  settings restore --from-system ADDRESS --name OLD-NAME [--code CODE]   The same from a linked system: asks for a link code made there,
                       then waits until its admin hands the copies over (a linked system's name: go on with that link)
  settings restore      Go on with the loaded backup, or with what waited for a pool; status: where it stands; forget: drop the backup
  settings resume [NAME]  Set the plans, jobs and schedules a restore paused going again
  settings turn-on [NAME] --old-nas-off   Turn on what must not run on two systems
  settings sheet [FILE]   The recovery sheet: the places' addresses, logins and passwords (secret)
  restic repo [list]   restic repositories: where, the plans that use them, last check and prune
  restic repo show <name>   Where it is, its plans, checks, prune and locks (read now)
  restic repo add <name> --repo DIR | s3:https://HOST/BUCKET[/PREFIX] | b2:BUCKET[:PREFIX] | rclone:REMOTE:PATH
               | rest:https://HOST:PORT/PATH/ [--cacert FILE] [--append-only] [--no-login]
               [--keys] [--region R] [--password] [--match REPOSITORY]
                       Set a repository up once (an existing one opens with its password); plans pick it
  restic repo set <name> [the same flags]   Change where it is, its keys or password
  restic repo remove <name>   Stop using it (no plan may use it; the repository and its data stay)
  restic repo check <name>   The same as restic check [--full] [--wait]
  restic repo unlock <name>  Remove stale locks (never a running restic's) as a job [--wait]
  restic repo dismiss  Hide the note about plans moved to repositories
  borg …               The same for Borg's plans and repositories: list, show, stacks, create, set, delete,
                       run, check, test, snapshots, ls, get, restore and repo (no copy, no unlock)
  borg repo add <name> --repo DIR | ssh://USER@HOST:PORT/PATH (/./PATH: in the user's home)
                       [--existing] [--password] [--append-only] [--trust SHA256:…]
                       Set up a Borg repository, installing Borg if needed; --existing opens one that's
                       there with its password
  computers            Other computers that back up to this NAS with restic: newest backup, space, overdue
  computers show NAME  One computer
  computers on --pool POOL [--dataset NAME] [--port 8210] [--cert own|NAME] [--host NAME|ADDRESS]
                       Turn on the restic server they back up to, or change it (--cert: the reverse
                       proxy's certificate for a name; --host: where they reach this NAS)
  computers off        Turn it off (the backups and logins stay)
  computers add NAME --space 500G [--overdue 3d|never]   A login and space of its own; the login is shown once
  computers set NAME [--space 1T] [--overdue 7d|never]
  computers login NAME   A new login; the old one stops working
  computers remove NAME  Remove it and delete its backups here [--confirm NAME]
  computers certificate [--out FILE]   The server's certificate, for a computer's restic --cacert
  replication list     Replication plans and their targets
  replication show <plan>  One plan: datasets or subvolumes, target, retention, last run, copies there
  replication create <plan> --datasets POOL/DS[,…] [--recursive] --to POOL/DS | USER@HOST:POOL/DS [--port N]
               | --subvolumes POOL/PATH[,…] --to /FOLDER | root@HOST:/FOLDER (Btrfs)
               | --to-system NAME (a linked system that stores this NAS's copies)
               [--trust SHA256:…] [--every manual|hourly|daily [--at HH:MM]] --keep daily=30,monthly=12 [--off]
  replication set <plan> [the same flags] [--on]
  replication delete <plan>  Delete the plan (the copies and the newest snapshot here stay)
  replication run <plan>  Replicate now [--wait]
  replication copies [SYSTEM]  This NAS's copies on the linked systems
  replication bring-back <plan> [--dataset POOL/DS] [--snapshot SNAPSHOT] [--as POOL/NEW] [--wait]
                       Send one copy back from a linked system, as a new dataset (the newest unless --snapshot)
  replication bring-back --from SYSTEM --dataset NAME …   The same, without a plan here
  sync list            rsync sync jobs, and Packrat's SSH key for them
  sync show <job>      One job: both sides, schedule, last run, versions
  sync create <job> (--push | --pull) --local DIR --remote USER@HOST:/PATH | rsync://[USER@]HOST[:PORT]/MODULE/PATH
               (a pull may name several folders: USER@HOST:/A,/B or rsync://HOST/MODULE/A,B, each copied into its own folder)
               [--port N] [--every manual|hourly|6h|daily [--at HH:MM]] [--delete] [--exclude A,B]
               [--keep daily=7,weekly=4] (pull: keep versions) [--password] [--trust SHA256:…] [--off]
  sync set <job> [the same flags] [--on]
  sync delete <job>    Delete the job (the copied files stay)
  sync run <job>       Run it now [--wait]
  sync test <job>      List the remote folder (each, for several): checks the address, key or password and paths
  docker               Docker: the engine and every Compose stack, managed or found
  docker start         Start the Docker engine (and at boot) when it isn't running
  docker images | volumes | networks   What's on the engine, what uses each, the space it takes
  docker image rm ID | image prune [--all]   Remove an unused image; untagged ones (--all: every unused one)
  docker volume rm NAME                Remove a volume no container or stack uses, and its data (asks you to type the name)
  docker network rm NAME | network prune   Remove an unused network; every unused one
  docker builder prune                 Clear the build cache
  stack show <name>    One stack: containers, CPU and memory, storage, devices, warnings
  stack check          Ask the registries now whether the managed stacks have newer images (nothing is downloaded)
  stack check daily on|off     Do that once a day, with a notification, or only by hand
  stack logs <stack> [<service>…] [--tail N]  The last lines a service wrote (default 200), or every container of the stack (default 100 each)
             <stack/service> <stack/>…         …of containers of several stacks (stack/: all of a stack's)
             [--follow] [--level error|warning] [--search TEXT] [--since T] [--until T]   T: "2026-12-28 14:30", 90m, 24h, 7d; --since start: since each started
  stack adopt <name> | stack adopt --dir DIR [name]
                       Let Packrat manage a stack where it is (nothing runs, its files stay)
  stack create <name> --dir DIR (--file compose.yaml | --template dockge|dockhand [--port N] [--stacks-dir DIR])
         [--new-dataset POOL/PATH | --new-subvolume POOL/PATH] [--env FILE] [--open-port]
                       A new stack in a folder on a pool or a single disk: checked, recorded as managed, started
  stack move <name> --dir DIR [--new-dataset POOL/PATH | --new-subvolume POOL/PATH] [--stacks-folder] [--wait]
                       Move a managed stack's folder to a pool or a single disk and start it there; the old folder
                       stays. --stacks-folder: <name> is Dockge, and the whole folder of its stacks moves
  stack delete-old <name> [--confirm <name>]
                       Delete the folder a moved stack came from (asks you to type the name)
  stack delete <name> [--folder] [--volumes] [--confirm <name>]
                       Remove a managed stack's containers and network, and forget it; --folder and --volumes: its
                       own folder (and the ZFS dataset it is, with its snapshots) and Docker volumes too (asks
                       you to type the name)
  stack unmanage <name>   Stop managing it (it keeps running)
  stack start|stop|restart <name>   docker compose up -d / stop / restart
  stack up <name> [--recreate]   Redeploy it: apply its compose file and .env as they are now, without looking for newer
                       images; --recreate: make every container again, also those whose settings didn't change
  stack edit <name> --file FILE [--redeploy]   Replace a managed stack's compose file, after a check and review
  stack edit <name> --env FILE [--redeploy]    The same for its .env; the review names what changes, never the values
  stack env <name> [--values]   The names in a managed stack's .env; --values: the file itself, passwords too
  stack redeploy <name> [--wait]   Update it: pull newer images and recreate what changed, as a job; the old images stay
  stack update <name>… | --all [--wait]   Update several, one after the other (--all: every running stack with a newer image)
  stack auto-update <name> on|off   Update it by itself in the maintenance window
  stack rollback <name> [--wait]   Go back to the images from before the last update (the program, not its data)
  user list            NAS users: Packrat's and the ones found on the system
  user show <name>     One user: UID, groups, SMB, SFTP and rsync, SSH keys
  user add <name> [--uid N] [--full-name TEXT] [--service] [--groups a,b] [--smb]
                       Create a Linux account (and a Samba password with --smb)
  user set <name> [--full-name TEXT] [--groups a,b] [--smb | --no-smb]
               [--sftp | --no-sftp] [--rsync | --no-rsync] [--service | --person] [--password]
  user passwd <name>   Give a user a new SMB password
  user adopt <name>…   Let Packrat manage existing accounts (changes nothing)
  user unmanage <name> Stop managing a user (the account stays)
  user delete <name> [--confirm <name>]   Delete the account; files stay (asks you to type the name)
  user key list <user> The user's SSH keys and what each one allows
  user key add <user> <key-name> (--sftp | --share SHARE [--read-only])
               (--key-file FILE.pub | <the key line>)   Keys only; each key is SFTP or rsync in one share
  user key remove <user> <key-name>
  user quota <user>    The user's space in each share, and their limits (ZFS shares)
  user quota <user> <share> <size|none>  Set a limit, like 200G (after a review)
  user webdav [list] <user>              The user's WebDAV passwords: device, added, last used
  user webdav add <user> <device>        A WebDAV password for one device, shown once
  user webdav remove <user> <device>     That device can't sign in any more
  group list           NAS groups and their members
  group add <name> [--gid N] [--members a,b]
  group set <name> --members a,b   The Packrat users in the group
  group adopt <name>…  Let Packrat manage existing groups (changes nothing)
  group unmanage <name> | group delete <name>
  net                  Network ports and bonds: link, addresses, MTU
  net set <port>       --dhcp | --static ADDRESS/PREFIX [--gateway GW] [--dns A,B]
                       [--search DOMAIN] [--mtu N|auto]  (60-second rollback: type keep)
  net bond <bondN>     --ports eth1,eth2 [--mode lacp|active-backup|balance-alb] --dhcp|--static …
  net vlan <port>      --id 1-4094 --dhcp|--static …   A VLAN on a port or bond, named port.ID
  net unvlan <port.ID> Remove a VLAN
  net unbond <bondN>   Take a bond apart; its ports get their own settings back
  net move             Debian: move the network from ifupdown or netplan to NetworkManager, with a
                       2-minute restore unless kept. [--static PORT,…] (keep a DHCP port's address
                       as static) [--dry-run] [--yes]
  net clients          Who is connected now: SMB, NFS and SSH clients, users and shares
  net confirm [token]  Keep a network change (from wherever the NAS answers now;
                       without the token, as root on the NAS or a logged-in user)
  net undo             Put the old network settings back now
  firewall             The firewall, and the services shares and SSH need
  firewall on [--lan-only NETS]   Turn firewalld on (installs it if missing), after a review,
                       with a 60-second rollback; --lan-only: SMB and NFS from these networks only
  firewall keep        Keep a firewall you just turned on (stops the rollback)
  firewall off         Turn firewalld off
  firewall set --lan-only NETS | --anyone   Who may reach SMB and NFS
  wireguard            The WireGuard server and its devices
  wireguard setup --endpoint NAME [--port N] [--network CIDR] [--reach-lan NETS]   Set it up (a job)
  wireguard peer add NAME [--out FILE]    Add a device: its config, shown once
  wireguard peer remove NAME              Remove a device
  wireguard remove     Stop the server and remove its config and key
  wireguard connections             Connections to other sites (the NAS as a WireGuard client)
  wireguard install [--wait]        Install wireguard-tools (a job), to connect without the server
  wireguard connect NAME --conf FILE   Connect to another site with the config it made for this NAS
                       (split tunnel only), after a review, with a 60-second rollback
  wireguard keep NAME  Keep a connection you just made (stops the rollback)
  wireguard undo NAME  Take it down now (a connection never kept is removed)
  wireguard disconnect NAME | reconnect NAME   Take it down, or bring it up again (with the rollback)
  wireguard remove-connection NAME  Take it down and remove its config
  proxy                The reverse proxy (Caddy): on or off, who holds ports 80 and 443, its names
  proxy on | off       Turn it on (a job: installs Caddy; refused while another program holds 80 or 443) or off
  proxy add NAME --to HOST:PORT [--home|--by-dns]   A name for an app (--home: Caddy's own certificate; --by-dns: Let's Encrypt, proved with DNS)
  proxy dns cloudflare|duckdns [--same-as-ddns] | off   The DNS provider that proves names (asks for the token)
  proxy renew NAME     Get a name's certificate (proved with DNS) now, even after a failed attempt
  proxy set NAME [--to HOST:PORT] [--public|--home|--by-dns]   Change where a name goes, or its certificate
  proxy add|set NAME … --signin WHO | --no-signin   Ask for a sign-in first (WHO: group:NAME, addresses, with commas; or anyone)
                       [--tell-user [--user-header NAME]] [--skip-paths PATHS]
  proxy signin         How signing in is set up, and the callback addresses for the provider
  proxy signin set URL --client-id ID [--app-client ID|none] [--lasts 24h…30d] [--provider pocket-id|oidc] [--api-key|--no-api-key]
                       Set it up or change it (asks for the client's secret)
  proxy signin people  Pocket ID's groups and people (with an API key)
  proxy signin off     Take it away
  proxy remove NAME    Stop serving a name
  proxy root [--out FILE]   Caddy's root certificate, for devices to trust the home-only names
  ddns                 Dynamic DNS: the name and the address it points at
  ddns set --provider duckdns|cloudflare|url --name NAME   Set it up (asks for the token or URL)
  ddns update | off    Update the name now; turn it off
  tailscale            Remote access with Tailscale: connected or not, its address and name
  tailscale setup      Install Tailscale (its package repository, the package, tailscaled) as a job
  tailscale up [--login-server URL] [--auth-key]   Join the tailnet: prints the sign-in link and waits
  tailscale share [--routes NETWORK,…|none] [--exit-node[=false]]   Share networks with the tailnet, or be an exit node
  tailscale share --off   Stop sharing both
  tailscale down       Disconnect from the tailnet (stays signed in)
  tailscale remove     Sign out and remove Tailscale, as a job
  zerotier             Remote access with ZeroTier: online or not, its node ID, the networks joined
  zerotier peers       The ZeroTier peers this NAS talks to: direct or relayed, latency
  zerotier setup [--join ID]   Install ZeroTier (its package repository, zerotier-one) as a job, then join
  zerotier join ID [--use-routes on|off] [--use-dns on|off]   Join a network; approve the NAS in its controller
  zerotier set ID [--use-routes on|off] [--use-dns on|off]    Change a joined network's settings
  zerotier leave ID    Leave a network
  zerotier remove      Leave every network and remove ZeroTier, as a job
  netbird              Remote access with NetBird: connected or not, its address, name and management server
  netbird peers        The NetBird peers: connected or idle, direct or relayed, latency
  netbird setup        Install NetBird (its package repository, the package and its service) as a job
  netbird up [--management-url URL] [--setup-key] [--use-routes on|off] [--use-dns on|off]   Connect: prints the sign-in link and waits
  netbird down         Disconnect from the NetBird network (stays signed in)
  netbird remove       Deregister the peer and remove NetBird, as a job
  beszel               The Beszel agent: whether it reaches your Beszel hub, and the pools it reports
  beszel log           The agent's log (packrat-beszel-agent.service)
  beszel connect --hub URL [--containers]   Report to a hub (asks for its public key and the system's token);
                       downloads the agent as a job the first time
  beszel take-over [--containers]   Run an agent set up outside Packrat (beszel-agent.service) as Packrat's own,
                       as the same system in Beszel (stops the other)
  beszel containers on|off   Show containers in Beszel (gives the agent Docker's socket)
  beszel update | restart | remove   The agent: this Packrat's version; restart it; stop and remove it all
  pangolin             The Pangolin site: Newt, its tunnel, and (with an API key) what it publishes
  pangolin resources   What this site publishes: public name, where it goes, Pangolin's sign-in
  pangolin log         Newt's log (packrat-newt.service, or the Newt service set up outside Packrat)
  pangolin connect [--endpoint URL --newt-id ID]   Connect to a site (asks for its secret, or the newt command
                       Pangolin's dashboard shows); downloads Newt as a job the first time
  pangolin take-over   Run the site of a Newt set up outside Packrat as packrat-newt.service (stops the other)
  pangolin update | restart | disconnect   Newt: this Packrat's version; restart it; stop and remove it all
  pangolin key --api-url URL --org ID | key --forget   Save an API key (asked for), or forget it
  pangolin publish NAME --to HOST:PORT [--https] [--host-header NAME] [--sign-in on|off] [--domain ID]
                       Publish an app at NAME (photos, or photos.example.com) through this site
  pangolin edit ID [--to HOST:PORT] [--https] [--host-header NAME|-] [--sign-in on|off]   Change one
  pangolin unpublish ID   Stop publishing one
  system               Host name, time zone, hardware, network ports and services
  system set [--hostname NAME] [--timezone AREA/CITY] [--start smb,nfs]
             [--theme NAME] [--fonts inter|plex|atkinson|source]
                       (theme: the default for the login page and browsers that haven't picked one:
                       aurora ocean ember forest midnight light dark dusk sand contrast)
                       Change them (services: install and turn on)
  system shutdown      Shut the NAS down now (refused while a scrub, sync, rebuild or backup runs) [--yes]
  system tools         Storage tools: every program Packrat uses that a fresh install may lack
                       (zfs mdadm btrfs snapraid mergerfs gdisk xfsprogs e2fsprogs attr smart
                       ledmon rsync restic rclone docker): installed or not
  system tools install zfs,gdisk,…  (or all: every missing one)
                       Review, then install them as a job (EL10) [--dry-run] [--yes] [--wait]
                       [--latest]: SnapRAID and mergerfs at upstream's newest release instead of
                       the tested one (also upgrades an installed one), untested
                       [--tested]: take an installed SnapRAID or mergerfs newer than the
                       tested version back to it
  system tools enroll-key
                       Secure Boot keeps the ZFS module from loading: queue DKMS's signing key
                       with a one-time password, then confirm it at the console at the next boot
                       [--dry-run]
  setup code           The one-time code for first-run setup in the web UI (on the NAS only)
  update               System updates (dnf), the kernel and ZFS guard, restart, settings, history
  update check         Ask dnf or apt for updates now (downloads repository metadata only)
  update install system|security
                       Review, then install every update or only the security fixes, as a
                       job: /etc is copied first; a new kernel becomes the boot default only
                       once its ZFS module works. [--dry-run] [--yes] [--wait]
  update install packrat [VERSION] | packrat-previous
                       Install the newest Packrat release on the channel (signature and
                       checksums checked; packratd restarts), or go back to the one before
  update restart now|window|cancel
                       Restart now (refused while a scrub, sync, rebuild or backup runs),
                       in the next maintenance window, or drop a waiting restart
  update set [--auto-security on|off] [--auto-packrat on|off] [--auto-check on|off]
             [--restart ask|window] [--window "sun 04:00-06:00"] [--channel stable|beta]
             [--feed URL|official|none] [--feed-token]
  kernel               Installed kernels, their ZFS module, and the boot default
  kernel check         Check now; in managing mode, keep a kernel with a working
                       ZFS module as the boot default
  mode                 Show whether Packrat is read-only or managing
  mode manage          Let Packrat change the system (asks you to type MANAGE)
  mode read-only       Stop Packrat changing anything
  admin init           Create the first admin account (on the NAS only)
  admin passwd [user]  Set a new password (on the NAS only)
  admin totp enable [user]   Turn on two-factor login with an authenticator app
  admin totp disable [user]  Turn it off
  version              pkr version

Flags (before or after the command):
`

func main() {
	fs := flag.NewFlagSet("pkr", flag.ExitOnError)
	socket := fs.String("socket", envOr("PKR_SOCKET", "/run/packrat/packratd.sock"), "packratd Unix socket")
	addr := fs.String("addr", os.Getenv("PKR_ADDR"), "packratd HTTP address (e.g. http://nas:8484); overrides -socket")
	asJSON := fs.Bool("json", false, "print raw JSON")
	viaSystem := fs.String("system", "", "run the command on a linked system, through this NAS (see pkr systems)")
	sf2 := sysFlags{code: fs.String("code", "", "systems link, settings restore --from-system: the link code the other system made"),
		access:      fs.String("access", "", "systems set: full or watch"),
		fingerprint: fs.String("fingerprint", "", "systems link: the other system's fingerprint, checked instead of asking"),
		color:       fs.Int("color", 0, "systems link/set: the link's color, 1 to 6"),
		watchOnly:   fs.Bool("watch-only", false, "systems code: at most watch only; systems link: ask for watch only")}
	cpf := copyFlags{pool: fs.String("pool", "", "systems allow-copies, computers on: the ZFS pool the copies or backups go to"), limit: fs.String("limit", "", "systems allow-copies: the most space they may take, like 12T or 500G (none: no limit)"),
		always: fs.String("always-keep", "", "systems allow-copies: what this NAS never removes, whatever the other system's plans say, e.g. daily=7")}
	toSystem := fs.String("to-system", "", "replication create/set: send the copies to this linked system; settings backup: linked systems, comma-separated")
	pcf := computerFlags{pool: cpf.pool, cert: fs.String("cert", "", "computers on: own, or a name of the reverse proxy's whose certificate to use"),
		host: fs.String("host", "", "computers on: the name or address other computers reach this NAS at"), space: fs.String("space", "", "computers add/set: the most its backups may take, like 500G or 2T"),
		overdue: fs.String("overdue", "", "computers add/set: warn after this long without a backup, like 3d, or never")}
	onlySettings := fs.Bool("settings", false, "systems remove-copies: only the copies of its settings")
	po := poolFlags{
		as: fs.String("as", "", "pool import, pool adopt (mdadm): new name; replication bring-back: the new dataset"), mount: fs.String("mount", "", "pool import, adopt, mount (mdadm): mount point"),
		dryRun: fs.Bool("dry-run", false, "show the plan only"), yes: fs.Bool("yes", false, "apply without asking"),
		readOnly: fs.Bool("read-only", false, "pool import, adopt, mount: import or mount read-only"), force: fs.Bool("force", false, "pool import (ZFS): pool last used by another host"),
		upgrade: fs.Bool("upgrade", false, "pool import (ZFS): upgrade pool features"), fsck: fs.Bool("fsck", false, "pool import (mdadm): fsck -n before mounting"),
		persist: fs.Bool("persist", false, "pool import, adopt, mount (mdadm): remember at boot"), noMaint: fs.Bool("no-maintenance", false, "adopt/import: Packrat does not run maintenance"),
		noAlerts: fs.Bool("no-alerts", false, "adopt/import: no alerts for this pool"), disableOld: fs.Bool("disable-old-schedule", false, "adopt/import: comment out old cron lines / disable old timers"),
		loadKeys:    fs.Bool("load-keys", false, "pool import (ZFS): unlock encrypted datasets after the import"),
		probe:       fs.Bool("probe", false, "pool scan: look for SnapRAID arrays on unmounted disks"),
		snapConf:    fs.String("snapraid-config", "", "pool import (SnapRAID): DISK:/snapraid.conf found on a disk, or a local FILE"),
		fromContent: fs.Bool("from-content", false, "pool import (SnapRAID): rebuild the config from the content files"),
		mapping:     fs.String("map", "", "pool import (SnapRAID): map disks by hand, e.g. sdb1=d1,sdh1=parity"),
		policy:      fs.String("policy", "", "pool import (SnapRAID): mergerfs create policy (default epmfs)"),
		minFree:     fs.String("min-free", "", "pool import (SnapRAID): mergerfs minfreespace (default 20G)"),
		spindown:    fs.String("spindown", "", "pool create, pool import (SnapRAID): spin its idle disks down after 10m, 20m, 30m, 1h or 2h (default: never)"),
		diff:        fs.Bool("diff-first", false, "pool import (SnapRAID): run snapraid diff after mounting"),
		engine:      fs.String("engine", "", "pool create: zfs, mdadm, snapraid or btrfs"),
		layout:      fs.String("layout", "", "pool create: mirror, raidz1-3 (ZFS); raid1, raid5, raid6, raid10 (mdadm); single, raid1, raid1c3 (Btrfs)"),
		metadata:    fs.String("metadata", "", "pool create (Btrfs): the metadata profile (default: raid1, or as the data)"),
		disks:       fs.String("disks", "", "pool create: the disks, comma-separated (sdb,sdc or by-id names)"),
		wipe:        fs.String("wipe", "", "pool create: old disks to wipe with their serials, e.g. sdh=ZA1B2C3D; disk format: the disk's serial"),
		wipeDisks:   fs.Bool("wipe-disks", false, "pool destroy: wipe the pool's disks afterwards"),
		tested:      fs.Bool("tested", false, "system tools install: take SnapRAID or mergerfs newer than the tested version back to it"),
		latest:      fs.Bool("latest", false, "system tools install: upstream's newest release of SnapRAID and mergerfs instead of the tested one (untested)"),
		compression: fs.String("compression", "", "pool create: lz4 (ZFS default), zstd or off; zstd:1 (Btrfs default), zstd:3, lzo or off"),
		fsType:      fs.String("fs", "", "pool create (mdadm): xfs (default) or ext4"),
		chunk:       fs.String("chunk", "", "pool create (mdadm): 256K, 512K (default) or 1M"),
		parity:      fs.Int("parity", 0, "pool create (SnapRAID): parity disks, 1 or 2"),
		purpose:     fs.String("for", "", "pool add-disk: data, parity (SnapRAID); vdev, attach, spare (ZFS); grow, spare (mdadm); grow, convert (Btrfs)"),
		with:        fs.String("with", "", "pool replace-disk: the new disk"),
		copyOld:     fs.Bool("copy", false, "pool replace-disk: copy the old disk first (it still works)"),
		rebuild:     fs.Bool("rebuild", false, "pool replace-disk: rebuild from redundancy (the old disk failed or is gone)"),
		confirm:     fs.String("confirm", "", "computers remove, dataset destroy, pool destroy, user delete, stack delete, stack delete-old: the name, given here instead of typed when asked (for scripts); snapshot remove: the snapshot's name, or for several how many there are"),
	}
	encModel := fs.String("model", "", "enclosure set: a known case's layout, every bay empty (see pkr enclosure models)")
	rackUnits := fs.Int("units", 0, "enclosure rack: the rack's height in U, 1-12 (default: what its modules take)")
	rcache, rcacheSize, rcacheOn := fs.String("cache", "full", "remote mount: local cache full, writes or off"), fs.String("cache-size", "50G", "remote mount: most the cache may use"), fs.String("cache-on", "", "remote mount: the pool (its mount point) to keep the cache on")
	ff := fileFlags{snapshot: fs.String("snapshot", "", "files ls/get/restore: as it was in this ZFS snapshot, or a backup (restic:REPOSITORY:SNAPSHOT, admins); replication bring-back: which copy (the newest without it)"), replace: new(replaceFlag),
		backups: fs.Bool("backups", false, "files versions: look in the share's restic backups (admins)")}
	snapPlan := fs.String("plan", "", "restic snapshots: one plan's (other: another restic client's)")
	fullCheck := fs.Bool("full", false, "restic check: read all the data, not 5%")
	mf := maintFlags{on: fs.Bool("on", false, "maintenance set: turn the task on"), off: fs.Bool("off", false, "maintenance set: turn the task off; disk locate: stop blinking"),
		daily: fs.Bool("daily", false, "maintenance set: every day"), weekly: fs.String("weekly", "", "maintenance set: every week on DAY (mon…sun)"),
		monthly: fs.String("monthly", "", "maintenance set: the first DAY of each month"), at: fs.String("at", "", "maintenance set: time HH:MM"),
		guard:   fs.Int("guard", -1, "maintenance set (SnapRAID sync): most removed files before a sync is skipped"),
		percent: fs.Int("percent", 0, "maintenance set (SnapRAID scrub): percent of the array per run"), older: fs.Int("older", -1, "maintenance set (SnapRAID scrub): only blocks older than DAYS; files bin, files bin empty: only deletes older than DAYS"),
		wait: fs.Bool("wait", false, "pool scrub/sync/…, disk test, stack move: follow the job until it ends")}
	nf := notifyFlags{smtp: fs.String("smtp", "", "notify set email: SMTP server HOST[:PORT]"), security: fs.String("security", "", "notify set email: starttls (default), tls or none"),
		user: fs.String("user", "", "notify set email: SMTP user name (asks for the password); files bin, files bin empty (admins): only this bin folder's deletes (robin, admin-alex)"), from: fs.String("from", "", "notify set email: from address; desktop default set: whose desktop to copy; systems hand-over: whose copies they were (NAME@DATE); replication bring-back: the linked system that has the copy"),
		to: fs.String("to", "", "notify set email: to addresses, comma-separated; replication create/set: the target, POOL/DS or USER@HOST:POOL/DS (Btrfs: a folder, /mnt/cold/nas or root@HOST:/mnt/cold/nas)"), url: fs.String("url", "", "notify set ntfy|gotify: URL (ntfy: server and topic); apps add/set: the address a tile opens"),
		chat: fs.String("chat", "", "notify set telegram: chat ID"), level: fs.String("level", "", "notify route: critical, warning or info; logs: error, or warning (and errors)"),
		secret: fs.Bool("secret", false, "notify set: ask for a new password or token"), all: fs.Bool("all", false, "alerts: show up to 1000; job dismiss: every job that needs attention; files ls: hidden files too")}
	ff.all = nf.all
	df := dsFlags{preset: fs.String("preset", "", "dataset create: general, media, db or backup"), volume: fs.String("volume", "", "dataset create: make a volume (zvol) of SIZE"),
		quota: fs.String("quota", "", "dataset create: quota (e.g. 2T)"), encrypt: fs.String("encrypt", "", "dataset create: passphrase or keyfile"),
		recursive: fs.Bool("recursive", false, "dataset destroy: also its children and snapshots; subvolume delete: also the subvolumes inside it; snapshot and replication create/set: also the datasets inside")}
	svf := subvolFlags{preset: df.preset, recursive: df.recursive, name: fs.String("name", "", "subvolume snapshot: the snapshot's name (default manual-DATE-TIME); ddns set: the host name; apps add/set: the tile's name; settings restore --from-system: this NAS's old name"),
		withSnaps: fs.Bool("with-snapshots", false, "subvolume delete: also its snapshots")}
	uf := userFlags{uid: fs.Int("uid", 0, "user add: UID (default: the next free one)"), gid: fs.Int("gid", 0, "group add: GID (default: the next free one from 3000)"),
		fullName: fs.String("full-name", "", "user add/set: full name"), groups: fs.String("groups", "", "user add/set: Packrat groups, comma-separated"),
		members: fs.String("members", "", "group add/set: Packrat users, comma-separated"), service: fs.Bool("service", false, "user add/set: a service account (no home folder); logs: only the service named after it (--service smb)"),
		person: fs.Bool("person", false, "user set: a person, not a service account"), smb: fs.Bool("smb", false, "user add/set: SMB access (asks for a password); share create/set: share over SMB"),
		noSMB: fs.Bool("no-smb", false, "user set: remove SMB access; share set: stop SMB"), pw: fs.Bool("password", false, "user set: give a new SMB password; sync create/set: ask for the rsync daemon password; restic repo add/set: ask for the repository password"), set: map[string]bool{},
		sftp: fs.Bool("sftp", false, "user set: SFTP sign-in on; user key add: an SFTP key"), noSFTP: fs.Bool("no-sftp", false, "user set: SFTP off"),
		rsync: fs.Bool("rsync", false, "user set: rsync over SSH on; share create/set: rsync for the share"), noRsync: fs.Bool("no-rsync", false, "user set: rsync off; share set: rsync off"),
		webdav: fs.Bool("webdav", false, "share create/set: WebDAV for the share"), noWebDAV: fs.Bool("no-webdav", false, "share set: WebDAV off"),
		share: fs.String("share", "", "user key add: an rsync key limited to this share"), keyFile: fs.String("key-file", "", "user key add: the public key file (.pub)")}
	cpf.from = nf.from
	sf := shareFlags{dataset: fs.String("dataset", "", "share create: a new ZFS dataset POOL/NAME for the share; computers on: the dataset's name in the pool (default computers); replication bring-back: the dataset to bring back; snapshot remove --group: only this dataset's snapshots"), path: fs.String("path", "", "share create: a folder to share"),
		rw: fs.String("rw", "", "share create/set: users and @groups with read-write access"), ro: fs.String("ro", "", "share create/set: users and @groups with read access"),
		everyone: fs.String("everyone", "", "share create/set: none, r or rw for all users"),
		guest:    fs.String("guest", "", "share create/set: none, r or rw for SMB guests (anyone on the network, no password)"), encryption: fs.String("encryption", "", "share create/set: SMB encryption off, desired or required"),
		comment: fs.String("comment", "", "share create/set: a description"), clients: fs.String("nfs-clients", "", "share create/set: NFS clients, e.g. 192.168.1.0/24=rw,10.0.0.5=ro"),
		nfs: fs.Bool("nfs", false, "share create/set: share over NFS"), noNFS: fs.Bool("no-nfs", false, "share set: stop NFS"),
		macos: fs.Bool("macos", false, "share set: macOS extras (vfs_fruit)"), noMacOS: fs.Bool("no-macos", false, "share create/set: no macOS extras"),
		timeMachine:   fs.Bool("time-machine", false, "share create/set: Macs can back up here with Time Machine (installs Avahi the first time)"),
		noTimeMachine: fs.Bool("no-time-machine", false, "share set: no Time Machine backups"),
		tmLimit:       fs.String("tm-limit", "", "share create/set: the size Time Machine sees, like 1T or 500G (none: no limit)"),
		dropUnknown:   fs.Bool("drop-unknown", false, "share adopt: drop options Packrat doesn't know"), resetGlobal: fs.Bool("reset-global", false, "share adopt: write Packrat's [global] instead of the old one")}
	hostname := fs.String("hostname", "", "system set: the new host name")
	timezone := fs.String("timezone", "", "system set: the time zone, e.g. Europe/Berlin")
	theme := fs.String("theme", "", "system set: the default theme")
	lanOnly := fs.String("lan-only", "", "firewall on/set: SMB and NFS only from these networks (192.168.1.0/24,…)")
	anyone := fs.Bool("anyone", false, "firewall set: SMB and NFS from everyone")
	loginServer := fs.String("login-server", "", "tailscale up: your own Headscale server (https://…)")
	ztJoin := fs.String("join", "", "zerotier setup: the network to join once it's installed (its 16-character ID)")
	ztRoutes := fs.String("use-routes", "", "zerotier setup/join/set, netbird up: use the network's routes: on (the default) or off")
	ztDNS := fs.String("use-dns", "", "zerotier setup/join/set, netbird up: use the network's DNS: on or off (the default)")
	nbManagement := fs.String("management-url", "", "netbird up: your own management server (https://…); NetBird's cloud when left out")
	nbSetupKey := fs.Bool("setup-key", false, "netbird up: sign in with a setup key (asked for, not on the command line)")
	endpoint := fs.String("endpoint", "", "wireguard setup: the name or public address devices dial; pangolin connect: the Pangolin server (https://…)")
	bzHub := fs.String("hub", "", "beszel connect: the Beszel hub's address (http://localhost:8090)")
	bzContainers := fs.Bool("containers", false, "beszel connect, take-over: show containers in Beszel (gives the agent Docker's socket)")
	pgf := pangolinFlags{endpoint: endpoint, newtID: fs.String("newt-id", "", "pangolin connect: the site's Newt ID"),
		apiURL:     fs.String("api-url", "", "pangolin key: Pangolin's integration API (https://api.example.com/v1)"),
		org:        fs.String("org", "", "pangolin key: the organization's ID"),
		hostHeader: fs.String("host-header", "", "pangolin publish/edit: a reverse proxy name to ask for at the target (edit: - takes it away)"),
		signIn:     fs.String("sign-in", "", "pangolin publish/edit: Pangolin's sign-in first: on (the default) or off"),
		domain:     fs.String("domain", "", "pangolin publish: the domain's ID, for a short NAME (default: the first one)"),
		https:      fs.Bool("https", false, "pangolin publish/edit: the target speaks https"),
		forget:     fs.Bool("forget", false, "pangolin key: forget the saved API key")}
	wgNet := fs.String("network", "", "wireguard setup: the VPN network (default 10.8.0.0/24)")
	reachLAN := fs.String("reach-lan", "", "wireguard setup: LAN networks devices reach through the NAS (192.168.1.0/24,…)")
	delFolder := fs.Bool("folder", false, "stack delete: its folder too, with everything in it; a ZFS dataset of its own is destroyed, with its snapshots")
	delVolumes := fs.Bool("volumes", false, "stack delete: its Docker volumes too")
	stacksFolder := fs.Bool("stacks-folder", false, "stack move: the whole folder where Dockge (the stack named) keeps its stacks")
	stackValues := fs.Bool("values", false, "stack env: the file itself, with its values (passwords too)")
	stackRedeploy := fs.Bool("redeploy", false, "stack edit: docker compose up -d after saving")
	recreate := fs.Bool("recreate", false, "stack up: make every container again, also those whose settings didn't change")
	shareUser := fs.Bool("share-user", false, "desktop show/reset/default set: the account is a share user (default: an admin)")
	af := appFlags{container: fs.String("container", "", "apps add: the container (from pkr apps candidates)"),
		group:       fs.String("group", "", "apps add/set: the group its tile is in; snapshot remove: every snapshot of another tool whose name starts this way"),
		description: fs.String("description", "", "apps add/set: a line under its name"),
		icon:        fs.String("icon", "", "apps add/set: auto (match and download), letters (the initials) or a dashboard-icons name"),
		iconFile:    fs.String("icon-file", "", "apps set: upload a PNG, JPEG, WebP or GIF as its icon"),
		scheme:      fs.String("scheme", "", "apps add/set: http or https (default: what the port answered)")}
	diskOnce := fs.Bool("once", false, "disk mount: only until the next restart (no /etc/fstab line)")
	diskPart := fs.String("partition", "", "disk mount: which filesystem, when the disk has several (sdj2)")
	wgConf := fs.String("conf", "", "wireguard connect: the config the other site made for this NAS (- for stdin)")
	outFile := fs.String("out", "", "wireguard peer add: write the device's config to this file (root only) instead of printing it; proxy root, computers certificate: write the certificate to this file")
	proxyHome := fs.Bool("home", false, "proxy add: a home-only name, signed by Caddy's own authority (not Let's Encrypt)")
	proxyPublic := fs.Bool("public", false, "proxy set: a public certificate from Let's Encrypt (checked over ports 80 and 443)")
	proxyDNS := fs.Bool("by-dns", false, "proxy add: a public name proved to Let's Encrypt with a DNS record (no open ports)")
	sg := signinFlags{who: fs.String("signin", "", "proxy add/set: who may open the name after signing in: group:NAME and email addresses, with commas, or anyone"),
		none: fs.Bool("no-signin", false, "proxy set: the name no longer asks for a sign-in"), tell: fs.Bool("tell-user", false, "proxy add/set, with --signin: tell the app who signed in"),
		header: fs.String("user-header", "", "with --tell-user: the header for the username (default Remote-User)"), skip: fs.String("skip-paths", "", "with --signin: paths that need no sign-in, with commas (/api/webhook/*)"),
		client: fs.String("client-id", "", "proxy signin set: the client's ID at the provider"),
		app:    fs.String("app-client", "", "proxy signin set: the ID of a phone app's own client at the provider, or none"),
		lasts:  fs.String("lasts", "", "proxy signin set: how long a sign-in lasts, 24h to 30d (default 24h)"), key: fs.Bool("api-key", false, "proxy signin set: ask for a Pocket ID API key, to list its groups and people"),
		noKey: fs.Bool("no-api-key", false, "proxy signin set: remove the saved API key")}
	sameAsDDNS := fs.Bool("same-as-ddns", false, "proxy dns: use Dynamic DNS's token (same provider)")
	ddnsProvider := fs.String("provider", "", "ddns set: duckdns, cloudflare or url; proxy signin set: pocket-id (the default) or oidc, any other OpenID Connect provider")
	sg.provider = ddnsProvider

	tsRoutes := fs.String("routes", "", "tailscale share: the networks to share (192.168.1.0/24,…), or none")
	tsExit := fs.Bool("exit-node", false, "tailscale share: offer the NAS as an exit node (--exit-node=false: stop)")
	authKey := fs.Bool("auth-key", false, "tailscale up: sign in with an auth key (asked for, not on the command line)")
	fonts := fs.String("fonts", "", "system set: the fonts for everyone (inter, plex, atkinson, source)")
	start := fs.String("start", "", "system set: install and start services, comma-separated (smb, nfs)")
	snf := snapFlags{datasets: fs.String("datasets", "", "snapshot and replication create/set: datasets, comma-separated"),
		subvolumes: fs.String("subvolumes", "", "snapshot and replication create/set: Btrfs subvolumes as POOL/PATH, comma-separated"),
		every:      fs.String("every", "", "snapshot, restic, replication and sync create/set: how often (manual, 15min, hourly, 6h, daily: each takes what its usage lists)"),
		keep:       fs.String("keep", "", "snapshot, restic, replication and sync create/set: what to keep, e.g. hourly=24,daily=14,weekly=8,monthly=12; sync set: none to stop keeping versions")}
	yf := syncFlags{push: fs.Bool("push", false, "sync create/set: copy the local folder to the other machine"),
		pull:       fs.Bool("pull", false, "sync create/set: copy from the other machine to the local folder"),
		del:        fs.Bool("delete", false, "sync create/set: remove from the destination what's gone from the source"),
		password:   uf.pw, // --password: also asks for an rsync daemon password
		noPassword: fs.Bool("no-password", false, "sync set: stop using the rsync daemon password"),
		local:      fs.String("local", "", "sync create/set: the folder on the NAS"),
		remote:     fs.String("remote", "", "sync create/set: USER@HOST:/PATH or rsync://HOST/MODULE/PATH (a pull may list several: USER@HOST:/A,/B)"),
		exclude:    fs.String("exclude", "", "sync create/set: patterns to leave out, comma-separated"),
		trust:      fs.String("trust", "", "sync and replication create/set, borg repo add/set: the host key fingerprint you checked (SHA256:…)"),
		port:       fs.Int("port", 0, "sync and replication create/set: SSH port (default 22); stack create --template: the web port; wireguard setup: the UDP port (default 51820); computers on: the restic server's port (default 8210); apps add/set: the port a Docker app opens at")}
	rcf := rcloneSyncFlags{mode: fs.String("rclone", "", "sync create: an rclone job: copy, sync or bisync"), from: nf.from, to: nf.to,
		bwlimit: fs.String("bwlimit", "", "sync create/set (rclone): bandwidth limit, e.g. 20M"), transfers: fs.Int("transfers", 0, "sync create/set (rclone): files at once (default 4)"),
		flags: fs.String("flags", "", "sync create/set (rclone): extra flags, comma-separated (--checksum, --fast-list …)"), guard: mf.guard,
		backupNew: fs.Bool("backup-new-folder", false, "sync set (rclone): the restic plans that run after the job back up its new --to folder instead of the old one")}
	rf := resticFlags{sources: fs.String("sources", "", "restic create/set: folders to back up, comma-separated"),
		repo:       fs.String("repo", "", "restic repo add/set: a folder, s3:https://HOST/BUCKET[/PREFIX], b2:BUCKET[:PREFIX], rclone:REMOTE:PATH or rest:https://HOST:PORT/PATH/"),
		region:     fs.String("region", "", "restic repo add/set: S3 region (optional)"),
		keys:       fs.Bool("keys", false, "restic repo add/set: ask for the S3 or B2 keys, or the REST server's user name and password"),
		cacert:     fs.String("cacert", "", "restic repo add/set (rest): the server's own certificate, a PEM file; none: the system's certificates"),
		appendOnly: fs.Bool("append-only", false, "restic repo add/set (rest), borg repo add/set (SSH): the server refuses deletes, so runs keep every snapshot (--append-only=false: it doesn't)"),
		noLogin:    fs.Bool("no-login", false, "restic repo add/set (rest): connect without a login, dropping a saved one"),
		after:      fs.String("after", "", "restic create/set: run after this rclone job (a copy or sync into a pool folder) instead of on a schedule; pool spindown, disk spindown: how long without a read or write, 10m, 20m, 30m, 1h or 2h, or never"),
		repository: fs.String("repository", "", "restic create/set: the repository the plan backs up to; settings backup: one or more, comma-separated (pkr restic repo list); settings restore: where the backup is, as on the recovery sheet")}
	rsf := restoreFlags{pool: fs.String("on-pool", "", "settings restore: the pool here the backup's folder is on"),
		backup:     fs.String("backup", "", "settings restore: the backup's ID (default: the newest)"),
		leaveOut:   fs.String("leave-out", "", "settings restore: groups to leave out, comma-separated, as the review names them; restic create/set: what not to back up of a stack, STACK:FOLDER or STACK:VOLUME[,…]"),
		fromSystem: fs.String("from-system", "", "settings restore: the linked system the backup is on: its address (HOST:8484), or its name once it's linked"),
		answer:     fs.String("answer", "", "settings restore: answers to the review's questions, QUESTION=ANSWER[,…]"),
		rcloneConf: fs.String("rclone-conf", "", "settings restore: a file with the rclone remote's lines from the recovery sheet"),
		oldOff:     fs.Bool("old-nas-off", false, "settings restore, turn-on: the old NAS is off, or no longer has these disks and settings")}
	rf.leaveOut, rsf.name, rsf.code = rsf.leaveOut, svf.name, sf2.code
	rf.stacks = fs.String("stacks", "", "restic create/set: stacks to back up, comma-separated (pkr restic stacks lists them; \"\": none)")
	rf.plans = fs.String("plans", "", "restic copy create/set: only these of the plans that back up to the first repository, comma-separated (all: every one)")
	rf.afterBackups = fs.Bool("after-backups", false, "restic copy create/set: copy after each backup to the first repository")
	rf.match = fs.String("match", "", "restic repo add: when it creates the repository, make it to match this one, for a second copy of it")
	rf.existing = fs.Bool("existing", false, "restic, borg repo add: only open a repository that's there, never make one")
	rf.trust = yf.trust
	rf.test = fs.String("test", "", "restic create/set: restore a part of the newest snapshot to a scratch folder and check it, monthly or off")
	rf.stop = fs.String("stop", "", "restic create/set: stop these of the plan's stacks during their backup, comma-separated (\"\": none)")
	rf.take = fs.String("take", "", "restic create/set: what to back up of a stack that isn't by default, STACK:FOLDER or STACK:VOLUME[,…]")
	rangeFlag := fs.String("range", "", "top: live (default), 1h, 24h or 7d for the CPU history")
	flatFlag := fs.Bool("processes", false, "top: single processes instead of groups")
	treeFlag := fs.Bool("tree", false, "top: every process under the one that started it")
	sortFlag := fs.String("sort", "", "top: cpu (default) or mem")
	dir := fs.String("dir", "", "stack adopt: the stack's folder (one Packrat didn't find); stack create, move: its new folder on a pool or a single disk")
	stf := stackFlags{file: fs.String("file", "", "stack create, edit: the compose file to use (- for stdin)"),
		env:          fs.String("env", "", "stack create: a .env file to put beside it (root only); stack edit: the stack's new .env (- for stdin)"),
		template:     fs.String("template", "", "stack create: a Docker manager instead of a file: dockge or dockhand"),
		newDataset:   fs.String("new-dataset", "", "stack create, move: a new ZFS dataset POOL/PATH for it (the folder goes in it)"),
		newSubvolume: fs.String("new-subvolume", "", "stack create, move: a new Btrfs subvolume POOL/PATH for it"),
		stacksDir:    fs.String("stacks-dir", "", "stack create --template dockge: where Dockge keeps its stacks, on a pool or a single disk"),
		openPort:     fs.Bool("open-port", false, "stack create: open the web port in firewalld")}
	searchFlag := fs.String("search", "", "net set/bond: search domains, comma-separated (none: no search domain); logs, stack logs: only lines with this text")
	tail := fs.Int("tail", 0, "stack logs: how many lines (default 200; a whole stack: 100 per container); logs: how many (default 200, at most 1000)")
	lgf := logFlags{boot: fs.String("boot", "", "logs: since the last start (0, the default), the start before (-1) and so on, or all"),
		since: fs.String("since", "", `logs, stack logs: from this time on: "2026-12-28 14:30", or 90m, 24h or 7d ago; stack logs: start (since each container started)`), until: fs.String("until", "", "logs, stack logs: up to this time, as --since"),
		follow: fs.Bool("follow", false, "logs, stack logs: keep showing new lines (Ctrl+C ends it)"), kernel: fs.Bool("kernel", false, "logs: only the kernel's lines"), level: nf.level, search: searchFlag, tail: tail}
	ntf := netFlags{dhcp: fs.Bool("dhcp", false, "net set/bond: get the address from DHCP"),
		static:  fs.String("static", "", "net set/bond: a static address with its prefix, e.g. 192.168.1.20/24"),
		gateway: fs.String("gateway", "", "net set/bond: the gateway (none for no gateway)"),
		dns:     fs.String("dns", "", "net set/bond: DNS servers, comma-separated (dhcp: DHCP's)"),
		search:  searchFlag,
		mtu:     fs.String("mtu", "", "net set/bond: MTU, 576 to 9216, or auto"),
		ports:   fs.String("ports", "", "net bond: the ports, comma-separated"),
		mode:    fs.String("mode", "", "net bond: lacp (default), active-backup or balance-alb"),
		vlanID:  fs.Int("id", 0, "net vlan: the VLAN ID (1-4094)")}
	upf := updateFlags{channel: fs.String("channel", "", "update set: Packrat release channel, stable or beta"),
		autoSecurity: fs.String("auto-security", "", "update set: install security updates automatically, on or off"),
		autoPackrat:  fs.String("auto-packrat", "", "update set: install Packrat releases automatically (Stable only; turns --auto-check on), on or off"),
		autoCheck:    fs.String("auto-check", "", "update set: look for Packrat releases automatically (off: only when asked), on or off"),
		restart:      fs.String("restart", "", "update set: after an update, ask or window (restart in the maintenance window)"),
		window:       fs.String("window", "", `update set: the maintenance window, e.g. "sun 04:00-06:00" or "daily 03:00-05:00"`),
		feed:         fs.String("feed", "", "update set: the release feed URL (the official feed, a Gitea releases API or a copy of the feed), official, or none"),
		feedToken:    fs.Bool("feed-token", false, "update set: ask for a token for a private release feed (a Gitea token)")}
	fs.Var(ff.replace, "replace", "files put/restore: replace a file that exists; files cp: replace the files there that differ, newer (only older ones) or differ (all), the old ones to the recycle bin")
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage); fs.PrintDefaults() }

	// Allow flags after the command too: pkr disk list --json
	// Flags that take a value keep it: pkr pool import fast --as data
	var flags, rest []string
	// Every flag that isn't a bool takes a value.
	takesValue := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) {
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			return
		}
		takesValue["-"+f.Name], takesValue["--"+f.Name] = true, true
	})
	argv := os.Args[1:]
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case takesValue[a] && i+1 < len(argv):
			flags = append(flags, a, argv[i+1])
			i++
		case (a == "--replace" || a == "-replace") && i+1 < len(argv) && len(rest) > 1 && rest[1] == "cp":
			flags = append(flags, a+"="+argv[i+1]) // it takes a value there
			i++
		case strings.HasPrefix(a, "-") && a != "-": // - is a file: standard output
			flags = append(flags, a)
		default:
			rest = append(rest, a)
		}
	}
	_ = fs.Parse(append(flags, rest...))
	fs.Visit(func(fl *flag.Flag) { uf.set[fl.Name] = true })
	args := fs.Args()

	c := newClient(*socket, *addr)
	c.system = *viaSystem
	sf2.yes = po.yes
	out := &printer{json: *asJSON}
	var err error
	// --dry-run only means something for commands that plan first; one
	// that changes things right away refuses it before sending anything
	// (#256), instead of doing what it was told not to.
	if *po.dryRun {
		if cmd := noDryRun(args, *po.probe); cmd != "" {
			fmt.Fprintf(os.Stderr, "pkr: %s changes things right away and has no --dry-run; nothing was sent\n", cmd)
			os.Exit(2)
		}
	}
	if len(args) > 0 && args[0] == "borg" { // the same commands, for Borg's plans and repositories
		backupTool, args[0] = "borg", "restic"
	}
	switch strings.Join(first(args, 2), " ") {
	case "status", "status " + at(args, 1):
		err = cmdStatus(c, out)
	case "disk list", "disks list", "disk ls":
		err = cmdDiskList(c, out)
	case "disk show", "disk info":
		err = cmdDiskShow(c, out, at(args, 2))
	case "pool scrub", "pool trim", "pool check", "pool sync":
		err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 2), Task: at(args, 1), Force: *po.force}, po, mf)
	case "disk test":
		err = cmdRunJob(c, out, jobs.Request{Disk: at(args, 2), Task: "smart-" + at(args, 3)}, po, mf)
	case "maintenance", "maintenance show":
		err = cmdMaintenance(c, out)
	case "maintenance set":
		err = cmdMaintenanceSet(c, out, at(args, 2), at(args, 3), mf)
	case "job list", "jobs list", "job ls", "jobs":
		err = cmdJobList(c, out)
	case "job show":
		err = cmdJobShow(c, out, at(args, 2))
	case "notify", "notify show":
		err = cmdNotify(c, out)
	case "notify set":
		err = cmdNotifySet(c, out, at(args, 2), nf)
	case "notify on", "notify off":
		err = cmdNotifyPost(c, out, "/api/v1/notifications/channel/"+at(args, 2)+"/enable", map[string]bool{"enabled": at(args, 1) == "on"}, at(args, 2)+" turned "+at(args, 1)+".")
	case "notify remove":
		err = cmdNotifyPost(c, out, "/api/v1/notifications/channel/"+at(args, 2)+"/remove", struct{}{}, at(args, 2)+" removed, with its saved secrets.")
	case "notify test":
		err = cmdNotifyTest(c, out, at(args, 2))
	case "notify route":
		err = cmdNotifyRoute(c, out, at(args, 2), at(args, 3), nf)
	case "notify heartbeat":
		err = cmdNotifyHeartbeat(c, out, at(args, 2))
	case "notify quiet":
		err = cmdNotifyQuiet(c, out, at(args, 2))
	case "notify pause":
		err = cmdNotifyPause(c, out, at(args, 2))
	case "dataset list", "datasets list", "dataset ls", "datasets":
		err = cmdDatasetList(c, out, at(args, 2))
	case "dataset show":
		err = cmdDatasetShow(c, out, at(args, 2))
	case "dataset snapshots":
		err = cmdDatasetSnapshots(c, out, at(args, 2))
	case "subvolume list", "subvolumes", "subvolume ls", "subvolumes list":
		err = cmdSubvolList(c, out, at(args, 2), false)
	case "subvolume snapshots":
		err = cmdSubvolList(c, out, at(args, 2), true)
	case "subvolume create", "subvolume set", "subvolume snapshot", "subvolume rename", "subvolume delete":
		err = cmdSubvolChange(c, out, at(args, 1), args[min(2, len(args)):], po, svf)
	case "dataset create", "dataset set", "dataset rename", "dataset destroy":
		err = cmdDatasetChange(c, out, at(args, 1), args[min(2, len(args)):], po, df)
	case "remote", "remotes", "remote list", "remote test", "remote add", "remote import", "remote remove", "remote mount", "remote unmount":
		err = cmdRemote(c, out, at(args, 1), args[min(2, len(args)):], *po.dryRun, *po.yes, remoteFlags{at: *po.mount, path: *sf.path, cache: *rcache, cacheSize: *rcacheSize, cacheOn: *rcacheOn})
	case "files bin":
		err = cmdFilesBin(c, out, args[2:], *nf.user, *mf.older, *po.dryRun, *po.yes)
	case "files", "files places", "files ls", "files snapshots", "files versions", "files get", "files put", "files edit", "files cp", "files mkdir", "files mv", "files rm", "files restore":
		err = cmdFiles(c, out, at(args, 1), args[min(2, len(args)):], ff, *nf.to, po, mf)
	case "share list", "shares list", "share ls", "shares":
		err = cmdShareList(c, out)
	case "share show":
		err = cmdShareShow(c, out, at(args, 2))
	case "share create", "share set", "share enable", "share disable", "share delete", "share adopt", "share unmanage":
		err = cmdShareChange(c, out, args[1], args[2:], po, uf, sf, *df.preset)
	case "user list", "users list", "user ls", "users":
		err = cmdUserList(c, out)
	case "user show":
		err = cmdUserShow(c, out, at(args, 2))
	case "user add", "user set", "user passwd", "user adopt", "user unmanage", "user delete",
		"group add", "group set", "group adopt", "group unmanage", "group delete":
		err = cmdAccountChange(c, out, args[0], args[1], args[2:], po, uf)
	case "user webdav":
		err = cmdUserWebDAV(c, out, args)
	case "user quota", "user quotas":
		err = cmdUserQuota(c, out, args, po)
	case "share check", "share apply-access", "share undo-access":
		err = cmdShareInside(c, out, args[1], at(args, 2), po, mf)
	case "share space":
		err = cmdShareSpace(c, out, at(args, 2))
	case "user key", "user keys":
		switch at(args, 2) {
		case "add", "remove":
			err = cmdUserKey(c, out, args[2], args[3:], po, uf)
		case "list":
			err = cmdUserKeys(c, out, at(args, 3))
		default:
			err = fmt.Errorf("usage: pkr user key list|add|remove <user> …")
		}
	case "system", "system show":
		err = cmdSystem(c, out)
	case "system shutdown":
		err = cmdShutdown(c, out, po)
	case "system tools":
		if at(args, 2) == "install" {
			err = cmdToolsInstall(c, out, at(args, 3), po, mf)
		} else if at(args, 2) == "enroll-key" {
			err = cmdToolsEnrollKey(c, out, po)
		} else {
			err = cmdTools(c, out)
		}
	case "system set":
		err = cmdSystemSet(c, out, *hostname, *timezone, *start, *theme, *fonts, po)
	case "setup code":
		err = cmdSetupCode(c)
	case "replication list", "replication ls", "replication":
		err = cmdReplList(c, out)
	case "replication show":
		err = cmdReplShow(c, out, at(args, 2))
	case "replication create", "replication set", "replication delete":
		err = cmdReplChange(c, out, args[1], at(args, 2), po, uf, mf, snf, yf, df, nf.to, *toSystem)
	case "replication copies":
		err = cmdHeld(c, out, at(args, 2))
	case "replication bring-back":
		err = cmdBringBack(c, out, replication.BackRequest{Plan: at(args, 2), System: *nf.from, Dataset: *sf.dataset, Copy: *ff.snapshot, As: *po.as}, po, mf)
	case "replication run":
		err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 2), Task: "replication"}, po, mf)
	case "settings list", "settings ls", "settings":
		err = cmdSettingsList(c, out)
	case "settings backup":
		err = cmdSettingsBackup(c, out, po, uf, mf, snf, rf, *toSystem)
	case "settings restore":
		switch at(args, 2) {
		case "":
			err = cmdSettingsRestore(c, out, po, uf, mf, rf, rsf)
		case "status":
			err = cmdSettingsRestored(c, out)
		case "forget":
			err = c.post("/api/v1/recovery/forget", struct{}{}, nil)
		default:
			err = fmt.Errorf("usage: pkr settings restore [status|forget], or --repository …")
		}
	case "settings resume":
		err = cmdSettingsResume(c, out, args[2:], po, false, false)
	case "settings turn-on":
		err = cmdSettingsResume(c, out, args[2:], po, true, *rsf.oldOff)
	case "settings sheet":
		err = cmdSettingsSheet(c, out, at(args, 2), po)
	case "backup coverage", "backup":
		err = cmdCoverage(c, out, args[min(len(args), 2):])
	case "restic list", "restic":
		err = cmdResticList(c, out)
	case "restic stacks":
		err = cmdResticStacks(c, out, at(args, 2))
	case "restic show":
		err = cmdResticShow(c, out, at(args, 2))
	case "restic repo", "restic repos":
		switch at(args, 2) {
		case "", "list", "ls":
			err = cmdResticRepos(c, out)
		case "show":
			err = cmdResticRepoShow(c, out, at(args, 3))
		case "add", "set", "remove", "dismiss":
			err = cmdResticRepoChange(c, out, at(args, 2), at(args, 3), po, uf, rf)
		case "check":
			err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 3), Task: "restic-check", Full: *fullCheck}, po, mf)
		case "unlock":
			err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 3), Task: "restic-unlock"}, po, mf)
		default:
			err = errors.New("pkr " + backupTool + " repo: list, show, add, set, remove, check, unlock or dismiss")
		}
	case "restic snapshots":
		err = cmdResticSnapshots(c, out, at(args, 2), *snapPlan)
	case "restic ls":
		if at(args, 2) == "" { // pkr restic ls: the plans, as before
			err = cmdResticList(c, out)
		} else {
			err = cmdResticLs(c, out, at(args, 2), at(args, 3), at(args, 4))
		}
	case "restic get":
		err = cmdResticGet(c, at(args, 2), at(args, 3), at(args, 4), at(args, 5))
	case "restic restore":
		err = cmdResticRestore(c, out, args[min(2, len(args)):], *nf.to, po, mf)
	case "restic create", "restic set", "restic delete":
		err = cmdResticChange(c, out, args[1], at(args, 2), po, uf, mf, snf, yf, rf)
	case "restic test":
		err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 2), Task: "restic-test"}, po, mf)
	case "restic copy", "restic copies":
		if backupTool != "restic" {
			err = fmt.Errorf("second copies are between restic repositories (pkr restic copy)")
			break
		}
		switch at(args, 2) {
		case "", "list", "ls":
			err = cmdResticCopies(c, out)
		case "show":
			err = cmdResticCopyShow(c, out, at(args, 3))
		case "create", "set", "delete":
			err = cmdResticCopyChange(c, out, at(args, 2), at(args, 3), *nf.from, *nf.to, po, uf, mf, snf, rf)
		case "run":
			err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 3), Task: "restic-copy"}, po, mf)
		default:
			err = fmt.Errorf("pkr restic copy: list, show, create, set, delete or run")
		}
	case "restic run":
		err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 2), Task: "restic"}, po, mf)
	case "restic check":
		err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 2), Task: "restic-check", Full: *fullCheck}, po, mf)
	case "sync list", "syncs", "sync ls", "syncs list":
		err = cmdSyncList(c, out)
	case "sync show":
		err = cmdSyncShow(c, out, at(args, 2))
	case "sync create", "sync set", "sync delete":
		err = cmdSyncChange(c, out, args[1], at(args, 2), po, uf, mf, snf, yf, rcf)
	case "sync run":
		err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 2), Task: "rsync"}, po, mf)
	case "sync test":
		err = cmdSyncTest(c, at(args, 2))
	case "snapshot list", "snapshots", "snapshot ls", "snapshots list":
		err = cmdSnapshotList(c, out)
	case "snapshot show":
		err = cmdSnapshotShow(c, out, at(args, 2))
	case "snapshot create", "snapshot set", "snapshot delete":
		err = cmdSnapshotChange(c, out, args[1], at(args, 2), po, uf, mf, df, snf)
	case "snapshot remove":
		err = cmdSnapshotRemove(c, out, args[2:], *af.group, *sf.dataset, po)
	case "snapshot run":
		err = cmdRunJob(c, out, jobs.Request{Pool: at(args, 2), Task: "snapshot"}, po, mf)
	case "systems", "systems list":
		err = cmdSystems(c, out)
	case "systems code":
		err = cmdSystemCode(c, out, sf2)
	case "systems link":
		err = cmdSystemLink(c, out, at(args, 2), sf2)
	case "systems set":
		err = cmdLinkSet(c, out, at(args, 2), sf2)
	case "systems remove":
		err = cmdSystemRemove(c, out, at(args, 2))
	case "systems allow":
		err = cmdSystemAllow(c, out, at(args, 2), at(args, 3))
	case "computers", "computers list":
		err = cmdComputers(c, out, "")
	case "computers show":
		if at(args, 2) == "" {
			err = fmt.Errorf("usage: pkr computers show NAME")
			break
		}
		err = cmdComputers(c, out, at(args, 2))
	case "computers on", "computers off", "computers add", "computers set", "computers login", "computers remove":
		pcf.dataset, pcf.port = sf.dataset, yf.port
		err = cmdComputersChange(c, out, args[1], at(args, 2), pcf, po, uf.set)
	case "computers certificate":
		err = cmdComputersCertificate(c, *outFile)
	case "systems copies":
		err = cmdCopies(c, out, at(args, 2))
	case "systems allow-copies", "systems stop-copies", "systems remove-copies":
		action := strings.TrimSuffix(args[1], "-copies")
		if action == "remove" && *onlySettings {
			action = "remove_settings"
		}
		err = cmdCopiesChange(c, out, action, at(args, 2), cpf, po, uf.set)
	case "systems hand-over":
		err = cmdCopiesChange(c, out, "hand_over", at(args, 2), cpf, po, uf.set)
	case "systems refuse-copies":
		err = cmdCopiesChange(c, out, "refuse", at(args, 2), cpf, po, uf.set)
	case "systems revoke":
		err = cmdSystemRevoke(c, out, at(args, 2))
	case "desktop", "desktop list", "desktops":
		err = cmdDesktops(c, out)
	case "desktop show":
		err = cmdDesktopShow(c, out, at(args, 2), *shareUser)
	case "desktop reset":
		err = cmdDesktopReset(c, out, at(args, 2), *shareUser, *po.dryRun)
	case "desktop default":
		err = cmdDesktopDefault(c, out, at(args, 2), *nf.from, *shareUser, *po.dryRun)
	case "enclosure", "enclosure show":
		err = cmdEnclosure(c, out)
	case "enclosure set":
		err = cmdEnclosureSet(c, out, at(args, 2), *encModel, *po.dryRun)
	case "enclosure models":
		err = cmdEnclosureModels(c, out)
	case "enclosure clear":
		err = cmdEnclosureClear(c, out, *po.dryRun)
	case "enclosure rack":
		if at(args, 2) == "modules" && len(args) == 3 {
			err = cmdRackModules(c, out)
		} else {
			err = cmdEnclosureRack(c, out, args[2:], *rackUnits, *po.dryRun)
		}
	case "apps", "apps list", "app list":
		err = cmdApps(c, out)
	case "apps candidates":
		err = cmdAppCandidates(c, out)
	case "apps add", "apps set", "apps remove", "apps order", "apps rename-group":
		af.name, af.url, af.port, af.set = svf.name, nf.url, yf.port, uf.set
		switch args[1] {
		case "add":
			err = cmdAppAdd(c, out, at(args, 2), af, *po.dryRun)
		case "set":
			err = cmdAppSet(c, out, at(args, 2), af, *po.dryRun)
		case "remove":
			err = cmdAppRemove(c, out, at(args, 2), *po.dryRun)
		case "order":
			err = cmdAppOrder(c, out, args[2:], *po.dryRun)
		default:
			err = cmdAppRenameGroup(c, out, at(args, 2), at(args, 3), *po.dryRun)
		}
	case "docker images", "docker volumes", "docker networks":
		err = cmdDockerList(c, out, args[1])
	case "docker image", "docker volume", "docker network", "docker builder":
		err = cmdDockerRemove(c, out, args, po, *nf.all) // --all: (also alerts' and job dismiss')
	case "docker start":
		err = cmdDockerStart(c)
	case "docker", "docker show", "docker list", "stack list", "stacks":
		err = cmdDocker(c, out)
	case "stack check":
		err = cmdStackCheck(c, out, args[2:])
	case "stack auto-update":
		err = cmdStackAuto(c, out, args[2:])
	case "stack update":
		err = cmdStackUpdate(c, out, args[2:], *nf.all, po, *mf.wait)
	case "stack env":
		err = cmdStackEnv(c, out, at(args, 2), *stackValues)
	case "stack show":
		err = cmdStackShow(c, out, at(args, 2))
	case "logs keep":
		err = cmdLogsKeep(c, out, po)
	case "logs", "logs " + at(args, 1):
		err = cmdLogs(c, out, at(args, 1), lgf)
	case "stack logs":
		err = cmdStackLogs(c, out, args[2:], lgf)
	case "stack adopt", "stack unmanage", "stack start", "stack stop", "stack restart", "stack redeploy", "stack rollback":
		err = cmdStackChange(c, out, docker.Request{Action: args[1], Name: at(args, 2), Dir: *dir}, po, *mf.wait)
	case "stack up":
		err = cmdStackChange(c, out, docker.Request{Action: "up", Name: at(args, 2), Recreate: *recreate}, po, false)
	case "stack move":
		q := docker.Request{Action: "move", Name: at(args, 2), Dir: *dir, NewDataset: *stf.newDataset, NewSubvolume: *stf.newSubvolume, StacksFolder: *stacksFolder}
		if q.Name == "" || q.Dir == "" {
			err = fmt.Errorf("usage: pkr stack move <name> --dir DIR [--new-dataset POOL/PATH | --new-subvolume POOL/PATH] [--stacks-folder]")
			break
		}
		err = cmdStackChange(c, out, q, po, *mf.wait)
	case "stack delete-old":
		err = cmdStackChange(c, out, docker.Request{Action: "delete-old", Name: at(args, 2), Confirm: *po.confirm}, po, *mf.wait)
	case "stack delete":
		err = cmdStackChange(c, out, docker.Request{Action: "delete", Name: at(args, 2), Folder: *delFolder, Volumes: *delVolumes, Confirm: *po.confirm}, po, *mf.wait)
	case "stack edit":
		err = cmdStackEdit(c, out, at(args, 2), *stf.file, *stf.env, *stackRedeploy, po)
	case "stack create":
		var q docker.Request
		if q, err = stf.request(at(args, 2), *dir, *yf.port); err == nil {
			err = cmdStackChange(c, out, q, po, *mf.wait)
		}
	case "firewall", "firewall show":
		err = cmdFirewall(c, out)
	case "wireguard", "wireguard show":
		err = cmdWireGuard(c, out)
	case "wireguard setup":
		port := *yf.port // --port: (also sync's and stacks') the UDP port, default 51820
		var lan []string
		if *reachLAN != "" {
			lan = strings.Split(*reachLAN, ",")
		}
		err = cmdWireGuardChange(c, out, wireguard.Request{Action: "setup", Endpoint: *endpoint, Port: port, Network: *wgNet, ReachLAN: lan}, "", po, *mf.wait)
	case "wireguard peer": // (commands are their first two words: add or remove come third)
		if a := at(args, 2); a != "add" && a != "remove" {
			err = fmt.Errorf("usage: pkr wireguard peer add|remove NAME")
			break
		}
		err = cmdWireGuardChange(c, out, wireguard.Request{Action: "peer-" + at(args, 2), Peer: at(args, 3)}, *outFile, po, false)
	case "wireguard connections":
		err = cmdWGConnections(c, out)
	case "wireguard install":
		err = cmdWGConnChange(c, out, wireguard.ConnRequest{Action: "install"}, po, *mf.wait)
	case "wireguard connect", "wireguard keep", "wireguard undo", "wireguard disconnect", "wireguard reconnect", "wireguard remove-connection":
		action := map[string]string{"connect": "connect", "keep": "keep", "undo": "undo", "disconnect": "down", "reconnect": "up", "remove-connection": "remove"}[at(args, 1)]
		q := wireguard.ConnRequest{Action: action, Name: at(args, 2)}
		if q.Name == "" {
			err = fmt.Errorf("usage: pkr wireguard %s NAME", at(args, 1))
			break
		}
		if action == "connect" {
			if *wgConf == "" {
				err = fmt.Errorf("usage: pkr wireguard connect NAME --conf FILE (the config the other site made for this NAS)")
				break
			}
			var b []byte
			if *wgConf == "-" {
				b, err = io.ReadAll(os.Stdin)
			} else {
				b, err = os.ReadFile(*wgConf)
			}
			if err != nil {
				break
			}
			q.Conf = string(b)
		}
		err = cmdWGConnChange(c, out, q, po, false)
	case "wireguard remove":
		err = cmdWireGuardChange(c, out, wireguard.Request{Action: "remove"}, "", po, false)
	case "proxy", "proxy show":
		err = cmdProxy(c, out)
	case "proxy on", "proxy off":
		err = cmdProxyChange(c, out, proxy.Request{Action: at(args, 1)}, po, *mf.wait)
	case "proxy add", "proxy set", "proxy remove":
		q := proxy.Request{Action: at(args, 1), Name: at(args, 2), To: *nf.to} // --to: (also notify's and replication's)
		n := 0
		for _, b := range []bool{*proxyHome, *proxyDNS, *proxyPublic} {
			if b {
				n++
			}
		}
		switch {
		case n > 1:
			err = fmt.Errorf("one of --public, --home and --by-dns")
		case *proxyHome:
			q.Cert = "home"
		case *proxyDNS:
			q.Cert = "dns"
		case *proxyPublic:
			q.Cert = "public"
		}
		if err != nil {
			break
		}
		if q.Signin, err = sg.rule(); err != nil {
			break
		}
		if q.Name == "" || (q.Action == "add" && q.To == "") || (q.Action == "set" && q.To == "" && q.Cert == "" && q.Signin == nil) || (q.Action == "remove" && q.Signin != nil) {
			err = fmt.Errorf("usage: pkr proxy add NAME --to HOST:PORT [--home|--by-dns] [--signin WHO] | pkr proxy set NAME [--to HOST:PORT] [--public|--home|--by-dns] [--signin WHO|--no-signin] | pkr proxy remove NAME")
			break
		}
		err = cmdProxyChange(c, out, q, po, false)
	case "proxy signin":
		err = cmdProxySignin(c, out, args[2:], sg, po, *mf.wait)
	case "proxy dns":
		err = cmdProxyDNS(c, out, at(args, 2), *sameAsDDNS)
	case "proxy renew":
		err = cmdProxyRenew(c, out, at(args, 2))
	case "proxy root":
		err = cmdProxyRoot(c, *outFile)
	case "ddns", "ddns show":
		err = cmdDDNS(c, out)
	case "ddns set", "ddns update", "ddns off":
		err = cmdDDNSChange(c, out, at(args, 1), *ddnsProvider, *svf.name) // --name: (also subvolume snapshot's) the host name
	case "tailscale", "tailscale show", "tailscale status":
		err = cmdTailscale(c, out)
	case "tailscale setup", "tailscale up", "tailscale down", "tailscale remove":
		err = cmdTailscaleChange(c, out, at(args, 1), *loginServer, *authKey, po, *mf.wait)
	case "tailscale share":
		err = cmdTailscaleShare(c, out, tailscaleShare{routes: *tsRoutes, exitNode: *tsExit, off: *mf.off, setRoutes: uf.set["routes"], setExt: uf.set["exit-node"]}, po)
	case "zerotier", "zerotier show", "zerotier status", "zerotier peers":
		err = cmdZeroTier(c, out, at(args, 1) == "peers")
	case "zerotier setup", "zerotier join", "zerotier set", "zerotier leave", "zerotier remove":
		err = cmdZeroTierChange(c, out, at(args, 1), at(args, 2), *ztJoin, *ztRoutes, *ztDNS, po, *mf.wait)
	case "netbird", "netbird show", "netbird status", "netbird peers":
		err = cmdNetBird(c, out, at(args, 1) == "peers")
	case "netbird setup", "netbird up", "netbird down", "netbird remove":
		err = cmdNetBirdChange(c, out, at(args, 1), *nbManagement, *nbSetupKey, *ztRoutes, *ztDNS, po, *mf.wait)
	case "beszel", "beszel show", "beszel status":
		err = cmdBeszel(c, out)
	case "beszel log":
		err = cmdBeszelLog(c, out)
	case "beszel connect", "beszel take-over", "beszel containers", "beszel update", "beszel restart", "beszel remove":
		err = cmdBeszelChange(c, out, at(args, 1), at(args, 2), *bzHub, *bzContainers, po, *mf.wait)
	case "pangolin", "pangolin show", "pangolin status", "pangolin resources":
		err = cmdPangolin(c, out, at(args, 1) == "resources")
	case "pangolin log":
		err = cmdPangolinLog(c, out)
	case "pangolin connect", "pangolin take-over", "pangolin update", "pangolin restart", "pangolin disconnect", "pangolin key", "pangolin publish", "pangolin edit", "pangolin unpublish":
		err = cmdPangolinChange(c, out, at(args, 1), at(args, 2), *nf.to, pgf.with(uf.set["https"]), po, *mf.wait)
	case "firewall on", "firewall off", "firewall keep", "firewall set":
		err = cmdFirewallChange(c, out, at(args, 1), *lanOnly, *anyone, po)
	case "group list", "groups list", "group ls", "groups":
		err = cmdGroupList(c, out)
	case "update", "update show", "updates":
		err = cmdUpdate(c, out, false)
	case "update check":
		err = cmdUpdate(c, out, true)
	case "update install":
		err = cmdUpdateInstall(c, out, at(args, 2), at(args, 3), po, mf)
	case "update restart":
		err = cmdUpdateRestart(c, out, at(args, 2), po)
	case "update set":
		err = cmdUpdateSet(c, out, upf)
	case "kernel", "kernel show":
		err = cmdKernel(c, out, false)
	case "kernel check":
		err = cmdKernel(c, out, true)
	case "alerts", "alerts list":
		err = cmdAlerts(c, out, *nf.all)
	case "alerts dismiss":
		err = cmdAlertDismiss(c, out, at(args, 2))
	case "job cancel":
		err = cmdJobCancel(c, out, at(args, 2))
	case "job dismiss":
		err = cmdJobDismiss(c, out, at(args, 2), *nf.all)
	case "pool list", "pools list", "pool ls":
		err = cmdPoolList(c, out)
	case "pool show", "pool info":
		err = cmdPoolShow(c, out, at(args, 2))
	case "pool scan":
		err = cmdPoolScan(c, out, *po.probe)
	case "pool unlock":
		err = cmdPoolUnlock(c, out, at(args, 2), at(args, 3), po)
	case "top":
		err = cmdTop(c, out, *rangeFlag, *flatFlag, *treeFlag, *sortFlag)
	case "net", "net show", "network", "network show":
		err = cmdNet(c, out)
	case "net set", "net bond", "net unbond", "net move", "net vlan", "net unvlan":
		err = cmdNetChange(c, out, at(args, 1), args, po, ntf)
	case "net clients":
		err = cmdNetClients(c, out)
	case "net confirm":
		err = cmdNetConfirm(c, out, at(args, 2))
	case "net undo":
		err = cmdNetUndo(c, out)
	case "pool disks":
		err = cmdPoolDisks(c, out)
	case "pool add-disk":
		err = cmdPoolAddDisk(c, out, at(args, 2), po)
	case "pool replace-disk":
		err = cmdPoolReplaceDisk(c, out, at(args, 2), at(args, 3), po)
	case "pool remove-disk":
		err = cmdPoolRemoveDisk(c, out, at(args, 2), at(args, 3), po)
	case "pool destroy":
		err = cmdPoolDestroy(c, out, at(args, 2), po)
	case "disk locate":
		err = cmdDiskLocate(c, out, at(args, 2), *mf.off)
	case "disk spindown":
		err = cmdDiskSpindown(c, out, at(args, 2), *rf.after, *po.dryRun)
	case "pool spindown":
		err = cmdPoolSpindown(c, out, at(args, 2), *rf.after, *po.dryRun)
	case "disk mount", "disk format", "disk unmount":
		err = cmdSingleDisk(c, out, args[1], args, po, *svf.name, *diskOnce, *diskPart) // --name: (also others') the new filesystem's
	case "pool create":
		err = cmdPoolCreate(c, out, at(args, 2), po, *df.encrypt)
	case "pool adopt", "pool import", "pool mount", "pool merge", "pool unmanage":
		err = cmdPoolChange(c, out, at(args, 1), at(args, 2), po)
	case "mode", "mode show":
		err = cmdMode(c, out, "")
	case "mode manage", "mode managing":
		err = cmdMode(c, out, "managing")
	case "mode read-only", "mode readonly":
		err = cmdMode(c, out, "read-only")
	case "admin init":
		err = cmdAdminInit(c)
	case "admin passwd", "admin password":
		err = cmdAdminPasswd(c, orDefault(at(args, 2), "admin"))
	case "admin totp":
		switch at(args, 2) {
		case "enable":
			err = cmdTOTPEnable(c, orDefault(at(args, 3), "admin"))
		case "disable":
			err = cmdPost(c, "/api/v1/admin/totp/disable", map[string]string{"username": orDefault(at(args, 3), "admin")}, "Two-factor login turned off.")
		default:
			err = fmt.Errorf("usage: pkr admin totp enable|disable [user]")
		}
	case "version", "version " + at(args, 1):
		fmt.Printf("pkr %s (%s)\n", version.Version, version.Commit)
		fmt.Println("Free software under the GNU General Public License, version 3 or later (GPL-3.0-or-later)")
	case "", "help", "help " + at(args, 1):
		fs.Usage()
	default:
		fmt.Fprintf(os.Stderr, "pkr: unknown command %q\n\n", strings.Join(args, " "))
		fs.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "pkr:", err)
		os.Exit(1)
	}
}

// ---- API client ------------------------------------------------------------

type client struct {
	http *http.Client
	base string
	// system: a linked system the API calls go to, through this NAS
	system string
}

// url is where a request for path goes: this NAS, or with --system the
// linked system through it.
func (c *client) url(path string) string {
	if c.system != "" && strings.HasPrefix(path, "/api/") {
		return c.base + "/api/v1/systems/" + c.system + path
	}
	return c.base + path
}

func newClient(socket, addr string) *client {
	if addr != "" {
		return &client{http: &http.Client{}, base: strings.TrimRight(addr, "/")}
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}
	// No overall timeout: an import (zpool import, dracut) or a disk probe
	// can take longer than any fixed limit, and packratd finishes them
	// even if pkr goes away. Reads time out on their own (get).
	return &client{http: &http.Client{Transport: tr}, base: "http://packratd"}
}

func (c *client) get(path string, v any) ([]byte, error) {
	// The first inventory reads SMART on every disk, which can take a while.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", c.url(path), nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach packratd (is it running?): %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		var e api.Error
		if json.Unmarshal(body, &e) == nil && e.Message != "" {
			return nil, fmt.Errorf("%s", e.Message)
		}
		return nil, fmt.Errorf("packratd: %s", resp.Status)
	}
	if v != nil {
		if err := json.Unmarshal(body, v); err != nil {
			return nil, fmt.Errorf("unexpected response: %w", err)
		}
	}
	return body, nil
}

func (c *client) post(path string, body, v any) error {
	_, err := c.postRaw(path, body, v)
	return err
}

// postRaw is post that also returns the response body (for --json).
func (c *client) postRaw(path string, body, v any) ([]byte, error) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", c.url(path), strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Packrat", "1")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach packratd (is it running?): %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		var e api.Error
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			return nil, fmt.Errorf("%s", e.Message)
		}
		return nil, fmt.Errorf("packratd: %s", resp.Status)
	}
	if v != nil {
		return data, json.Unmarshal(data, v)
	}
	return data, nil
}

// ---- commands ---------------------------------------------------------------

func cmdPost(c *client, path string, body any, ok string) error {
	if err := c.post(path, body, nil); err != nil {
		return err
	}
	fmt.Println(ok)
	return nil
}

func cmdMode(c *client, out *printer, want string) error {
	if want == "" {
		var m struct {
			Mode   string `json:"mode"`
			Forced bool   `json:"forced_read_only"`
		}
		body, err := c.get("/api/v1/mode", &m)
		if err != nil || out.raw(body) {
			return err
		}
		fmt.Println(m.Mode)
		if m.Forced {
			fmt.Println("(packratd was started with --read-only)")
		}
		return nil
	}
	req := api.ModeRequest{Mode: want}
	if want == "managing" {
		fmt.Println("Managing mode lets Packrat change this system: import pools, run")
		fmt.Println("maintenance, write config files. Type MANAGE to continue:")
		fmt.Print("> ")
		answer := strings.TrimSpace(readLine())
		if answer != "MANAGE" {
			return fmt.Errorf("not changed (you typed %q)", answer)
		}
		req.Confirm = "MANAGE"
	}
	var res struct{ Mode string }
	if err := c.post("/api/v1/mode", req, &res); err != nil {
		return err
	}
	fmt.Println("Mode is now:", res.Mode)
	return nil
}

func cmdAdminInit(c *client) error {
	fmt.Print("Admin username [admin]: ")
	name := orDefault(strings.TrimSpace(readLine()), "admin")
	pw, err := newPassword()
	if err != nil {
		return err
	}
	if err := c.post("/api/v1/admin/init", api.AccountRequest{Username: name, Password: pw}, nil); err != nil {
		return err
	}
	fmt.Printf("Admin account %q created. Log in to the web UI with it.\n", name)
	fmt.Println("Optional: turn on two-factor login with: pkr admin totp enable", name)
	return nil
}

func cmdAdminPasswd(c *client, name string) error {
	pw, err := newPassword()
	if err != nil {
		return err
	}
	if err := c.post("/api/v1/admin/password", api.AccountRequest{Username: name, Password: pw}, nil); err != nil {
		return err
	}
	fmt.Printf("Password for %q changed. Existing web sessions were logged out.\n", name)
	return nil
}

func cmdTOTPEnable(c *client, name string) error {
	var begin struct{ Secret, URL string }
	if err := c.post("/api/v1/admin/totp/begin", api.AccountRequest{Username: name}, &begin); err != nil {
		return err
	}
	fmt.Println("Add this to your authenticator app (most apps can also scan it as a QR code):")
	fmt.Println()
	fmt.Println("  Secret:", begin.Secret)
	fmt.Println("  URL:   ", begin.URL)
	fmt.Println()
	fmt.Print("Enter the 6-digit code it shows: ")
	code := strings.TrimSpace(readLine())
	if err := c.post("/api/v1/admin/totp/enable", api.AccountRequest{Username: name, Secret: begin.Secret, Code: code}, nil); err != nil {
		return err
	}
	fmt.Printf("Two-factor login is on for %q.\n", name)
	return nil
}

// newPassword asks twice without echo.
func newPassword() (string, error) {
	a, err := readSecret("New password (8+ characters): ")
	if err != nil {
		return "", err
	}
	b, err := readSecret("Repeat password: ")
	if err != nil {
		return "", err
	}
	if a != b {
		return "", fmt.Errorf("the passwords don't match")
	}
	return a, nil
}

// stdin is shared by all prompts so buffered input is never lost.
var stdin = bufio.NewReader(os.Stdin)

// readLine reads one whole line (spaces allowed), without the newline.
func readLine() string {
	s, _ := stdin.ReadString('\n')
	return strings.TrimRight(s, "\r\n")
}

// readSecret turns terminal echo off with stty (no extra dependency).
func readSecret(prompt string) (string, error) {
	fmt.Print(prompt)
	echoOff := exec.Command("stty", "-echo")
	echoOff.Stdin = os.Stdin
	restore := echoOff.Run() == nil
	s := readLine()
	if restore {
		on := exec.Command("stty", "echo")
		on.Stdin = os.Stdin
		on.Run()
		fmt.Println()
	}
	return s, nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func cmdStatus(c *client, out *printer) error {
	var s status.Status
	body, err := c.get("/api/v1/status", &s)
	if err != nil || out.raw(body) {
		return err
	}
	support := "supported"
	if !s.Platform.Supported {
		support = "not supported yet"
	}
	fmt.Printf("%s · Packrat %s\n", s.Hostname, s.Version)
	rows := [][2]string{
		{"OS", fmt.Sprintf("%s (%s, %s)", s.Platform.PrettyName, s.Platform.Family, support)},
		{"Kernel", s.Kernel},
		{"Uptime", humanUptime(s.UptimeSeconds)},
	}
	if s.Mode != "" {
		rows = append(rows, [2]string{"Mode", s.Mode})
	}
	if s.URL != "" {
		rows = append(rows, [2]string{"Web UI", s.URL})
	}
	if s.TLSFingerprint != "" {
		rows = append(rows, [2]string{"Certificate", "SHA-256 " + s.TLSFingerprint})
	}
	out.kv(rows)
	return nil
}

func cmdDiskList(c *client, out *printer) error {
	var l api.DiskList
	body, err := c.get("/api/v1/disks", &l)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"DISK", "SIZE", "MODEL", "POOL", "ROLE", "TEMP", "HEALTH"}}
	for _, d := range l.Disks {
		pool, role := "-", "-"
		if d.Usage != nil {
			pool, role = d.Usage.Pool, d.Usage.Role
		}
		rows = append(rows, []string{d.Name, bytes(d.SizeBytes), dash(d.Model), pool, role, temp(d.SMART), health(d.SMART)})
	}
	out.table(rows)
	warn(l.Warnings)
	return nil
}

func cmdDiskShow(c *client, out *printer, key string) error {
	if key == "" {
		return fmt.Errorf("usage: pkr disk show <disk>")
	}
	var d disks.Disk
	body, err := c.get("/api/v1/disks/"+url.PathEscape(strings.TrimPrefix(key, "/dev/disk/by-id/")), &d)
	if err != nil || out.raw(body) {
		return err
	}
	used := "not used by a pool"
	if d.Usage != nil {
		used = fmt.Sprintf("%s · %s (%s)", d.Usage.Pool, d.Usage.Role, d.Usage.Engine)
	}
	fmt.Printf("%s · %s\n", d.Name, dash(d.Model))
	// asleep: what it said when it was last awake
	read, when := d.SMART, ""
	if read != nil && read.Standby && read.Last != nil {
		read = read.Last
		when = " (read " + read.ReadAt.Local().Format("2 Jan 15:04") + ", when it was last awake)"
	}
	out.kv(append([][2]string{
		{"Size", bytes(d.SizeBytes)},
		{"By ID", dash(d.ByID)},
		{"Serial", dash(d.Serial)},
		{"Transport", dash(d.Transport)},
		{"Used by", used},
		{"Health", health(d.SMART)},
		{"Temperature", temp(read) + when},
		{"Power-on", powerOn(read)},
	}, diskSpindown(c, d)...))
	if s := d.SMART; s != nil {
		for _, n := range s.Notes {
			fmt.Println("  note:", n)
		}
		if s.Error != "" {
			fmt.Println("  SMART error:", s.Error)
		}
		var key [][]string
		for _, a := range read.Attributes {
			if a.Key {
				key = append(key, []string{fmt.Sprint(a.ID), a.Name, fmt.Sprint(a.Value), fmt.Sprint(a.Worst), fmt.Sprint(a.Thresh), a.Raw, a.Status})
			}
		}
		if len(key) > 0 {
			fmt.Println("\nKey SMART attributes")
			out.table(append([][]string{{"ID", "ATTRIBUTE", "VALUE", "WORST", "THRESH", "RAW", "STATUS"}}, key...))
		}
	}
	if len(d.Partitions) > 0 {
		fmt.Println("\nPartitions")
		rows := [][]string{{"PART", "SIZE", "FS", "LABEL", "MOUNTED", "USED"}}
		for _, p := range d.Partitions {
			used := "-"
			if p.FSSize > 0 {
				used = fmt.Sprintf("%s / %s", bytes(p.FSUsed), bytes(p.FSSize))
			}
			rows = append(rows, []string{p.Name, bytes(p.SizeBytes), dash(p.FSType), dash(p.Label), dash(strings.Join(p.Mountpoints, ",")), used})
		}
		out.table(rows)
	}
	return nil
}

func cmdPoolList(c *client, out *printer) error {
	var l api.PoolList
	body, err := c.get("/api/v1/pools", &l)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"POOL", "ENGINE", "HEALTH", "USED", "SIZE", "USE%", "LAYOUT", "MOUNTED AT"}}
	for _, p := range l.Pools {
		h := p.Health
		if !p.Imported {
			h = "not imported"
		} else if p.NotMounted() {
			h += ", not mounted"
		}
		rows = append(rows, []string{p.Name, p.Engine, h, bytes(p.UsedBytes), bytes(p.SizeBytes), pct(p.UsedBytes, p.SizeBytes), p.Layout, dash(p.Mountpoint)})
	}
	out.table(rows)
	if l.Creating != nil {
		fmt.Println("\n" + settingUp(l.Creating))
	}
	warn(l.Warnings)
	return nil
}

func cmdPoolShow(c *client, out *printer, key string) error {
	if key == "" {
		return fmt.Errorf("usage: pkr pool show <pool>")
	}
	var p inventory.Pool
	body, err := c.get("/api/v1/pools/"+url.PathEscape(key), &p)
	if err != nil || out.raw(body) {
		return err
	}
	fmt.Printf("%s · %s · %s\n", p.Name, p.Engine, p.Health)
	kv := [][2]string{{"Layout", p.Layout}, {"Used", fmt.Sprintf("%s of %s (%s)", bytes(p.UsedBytes), bytes(p.SizeBytes), pct(p.UsedBytes, p.SizeBytes))}, {"Mounted at", dash(p.Mountpoint)}, {"State", p.State}}
	for _, f := range p.Facts {
		kv = append(kv, [2]string{f.Label, f.Value})
	}
	out.kv(kv)
	fmt.Println("\nMembers")
	rows := [][]string{{"DISK", "ROLE", "GROUP", "STATE", "DEVICE"}}
	for _, m := range p.Members {
		rows = append(rows, []string{dash(m.Disk), m.Role, dash(m.Group), dash(m.State), m.Device})
	}
	out.table(rows)
	if len(p.Datasets) > 0 {
		fmt.Println("\nDatasets")
		rows := [][]string{{"NAME", "TYPE", "USED", "AVAIL", "MOUNTPOINT"}}
		for _, d := range p.Datasets {
			rows = append(rows, []string{d.Name, d.Type, bytes(d.Used), bytes(d.Avail), dash(d.Mountpoint)})
		}
		out.table(rows)
	}
	return nil
}

// ---- adopt / import / unmanage ------------------------------------------------

type poolFlags struct {
	as, mount                                            *string
	dryRun, yes, readOnly, force, upgrade, fsck, persist *bool
	noMaint, noAlerts, disableOld, loadKeys, probe       *bool
	snapConf, mapping, policy, minFree                   *string
	fromContent, diff                                    *bool
	engine, layout, disks, wipe, compression, fsType     *string
	metadata                                             *string
	chunk, purpose, with                                 *string
	parity                                               *int
	copyOld, rebuild                                     *bool
	confirm                                              *string
	wipeDisks                                            *bool
	latest                                               *bool
	tested                                               *bool
	spindown                                             *string
}

func cmdPoolScan(c *client, out *printer, probe bool) error {
	var sc manage.Scan
	var body []byte
	var err error
	if probe {
		if !out.json {
			fmt.Println("Looking into unmounted disks (each is mounted read-only for a moment)…")
		}
		body, err = c.postRaw("/api/v1/imports/probe", struct{}{}, &sc)
	} else {
		body, err = c.get("/api/v1/imports", &sc)
	}
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"POOL", "ENGINE", "STATE", "PACKRAT", "OLD SCHEDULES"}}
	for _, cd := range sc.Candidates {
		what := map[string]string{"adopt": "can adopt", "import": "can import", "": "-"}[cd.Action]
		if cd.Managed != nil {
			what = cd.Managed.How + " · maintenance " + cd.Managed.Maintenance
			if cd.Action == "import" {
				what = "managed, not running: pkr pool import " + cd.Pool.Name
			} else if cd.Action == "mount" {
				what = "managed, not mounted: pkr pool mount " + cd.Pool.Name
			} else if cd.Action == "merge" {
				what = "managed, with a second record: pkr pool merge " + cd.Pool.Name
			}
		}
		active := 0
		for _, e := range cd.Schedules {
			if e.Active() {
				active++
			}
		}
		sched := "none"
		if len(cd.Schedules) > 0 {
			sched = fmt.Sprintf("%d found, %d active", len(cd.Schedules), active)
		}
		rows = append(rows, []string{cd.Pool.Name, cd.Pool.Engine, cd.Pool.State, what, sched})
	}
	out.table(rows)
	if sc.Probe != nil {
		fmt.Printf("\nUnmounted disks looked into (%s)\n", sc.Probe.At.Local().Format("2006-01-02 15:04"))
		rows := [][]string{{"PARTITION", "FS", "LABEL", "SIZE", "FOUND"}}
		for _, f := range sc.Probe.Filesystems {
			rows = append(rows, []string{f.Partition, f.FSType, dash(f.Label), bytes(f.SizeBytes), f.Found()})
		}
		out.table(rows)
		for _, s := range sc.Probe.Skipped {
			fmt.Println("  skipped: " + s)
		}
		for _, cd := range sc.Candidates {
			if cd.SnapRAID == nil {
				continue
			}
			var src []string
			for _, s := range cd.SnapRAID.Sources {
				src = append(src, s.Label)
			}
			fmt.Printf("\n%s (%s). Config sources: %s\n", cd.Pool.Name, cd.Pool.Layout, strings.Join(src, " · "))
			for _, m := range cd.Pool.Members {
				fmt.Printf("  %-8s %-10s %-6s %s\n", m.Role, m.Group, dash(m.Disk), m.State)
			}
		}
	} else if sc.Unmounted > 0 {
		fmt.Printf("\n%d unmounted %s could hold a SnapRAID array. Look with: pkr pool scan --probe\n(each is mounted read-only for a moment; this wakes the disks)\n", sc.Unmounted, map[bool]string{true: "filesystem", false: "filesystems"}[sc.Unmounted == 1])
	}
	for _, cd := range sc.Candidates {
		if len(cd.Schedules) == 0 {
			continue
		}
		fmt.Printf("\n%s: existing schedules\n", cd.Pool.Name)
		for _, e := range cd.Schedules {
			state := "active"
			if e.DisabledFor != "" {
				state = "disabled by Packrat"
			} else if e.Inert {
				state = "never runs: script missing"
			}
			fmt.Printf("  [%s] %s (%s)\n      %s\n", state, e.What(), e.Source, e.Text)
		}
	}
	warn(sc.Warnings)
	return nil
}

// errNotConfirmed: nothing was applied because the question wasn't
// answered (pkr exits 1, so a script never takes it for success; #60).
var errNotConfirmed = errors.New("nothing changed: not confirmed")

// typedName is the confirmation of a change that always wants the name
// typed, --yes or not (dataset destroy, user delete): --confirm gives it
// up front, so a script never waits at the prompt (#99); otherwise it's
// asked for. what is "destroy it" or "delete the account".
func typedName(name, confirm, what string) bool {
	if confirm != "" {
		return confirm == name
	}
	fmt.Printf("\nType %s to %s: ", name, what)
	return strings.TrimSpace(readLine()) == name
}

// jsonNeeds refuses a --json change that would have to ask for something
// --yes doesn't cover (a typed name, a secret), before the plan's text is
// muted: the prompt would be invisible and the script would wait (#99).
func jsonNeeds(out *printer, needed bool, how string) error {
	if out.json && needed {
		return fmt.Errorf("with --json, %s", how)
	}
	return nil
}

// jsonChange applies the --json rules of a change command, after its
// --dry-run --json return (#58): --json needs --yes, so a script never
// waits for a question, and the plan's human text is muted so stdout holds
// only the result's JSON. Call the returned func before printing the
// result (it's safe to call twice).
func jsonChange(out *printer, yes bool) (func(), error) {
	if !out.json {
		return func() {}, nil
	}
	if !yes {
		return nil, fmt.Errorf("with --json, add --dry-run to see the plan or --yes to apply it")
	}
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	saved := os.Stdout
	os.Stdout = null
	done := false
	return func() {
		if !done {
			os.Stdout, done = saved, true
			null.Close()
		}
	}, nil
}

func cmdPoolChange(c *client, out *printer, action, pool string, f poolFlags) error {
	if pool == "" {
		return fmt.Errorf("usage: pkr pool %s <pool>", action)
	}
	o := manage.Options{Action: action, Pool: pool, As: *f.as, Mount: *f.mount, ReadOnly: *f.readOnly, Force: *f.force,
		Upgrade: *f.upgrade, Fsck: *f.fsck, Persist: *f.persist, DisableOld: *f.disableOld, LoadKeys: *f.loadKeys,
		Policy: *f.policy, MinFree: *f.minFree, Diff: *f.diff}
	if *f.spindown != "" {
		var err error
		if o.SpindownMinutes, err = spindownFlag(*f.spindown); err != nil {
			return err
		}
	}
	if err := snapSource(&o, f); err != nil {
		return err
	}
	if *f.noMaint {
		o.Maintenance = new(bool)
	}
	if *f.noAlerts {
		o.Alerts = new(bool)
	}
	var pl manage.Plan
	if err := c.post("/api/v1/imports/plan", o, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json && !*f.yes {
		return fmt.Errorf("with --json, add --dry-run to see the plan or --yes to apply it")
	}
	o.Revision = pl.Revision // apply exactly the plan that was shown
	if out.json {
		return applyJSON(c, o)
	}
	verb := map[string]string{"adopt": "Adopt", "import": "Import", "mount": "Mount", "merge": "Merge the records of", "unmanage": "Stop managing", "unlock": "Unlock"}[action]
	fmt.Printf("%s %s (%s)\n\n", verb, pl.Name, pl.Engine)
	head := "What Packrat will run:"
	if !pl.RunsCommands {
		head = "What Packrat will change:"
	}
	fmt.Println(head)
	for _, l := range strings.Split(pl.Text, "\n") {
		fmt.Println("  " + l)
	}
	for _, n := range pl.Notes {
		fmt.Println("\nNote: " + n)
	}
	for _, w := range pl.Warnings {
		fmt.Fprintln(os.Stderr, "\nWarning: "+w)
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	if !*f.yes {
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	var res manage.Result
	if err := c.post("/api/v1/imports/apply", o, &res); err != nil {
		return err
	}
	{
		fmt.Println()
		for _, l := range res.Log {
			mark := "ok  "
			if l.Error != "" {
				mark = "FAIL"
			}
			fmt.Printf("  %s %s\n", mark, l.Op)
			if l.Error != "" {
				fmt.Printf("       %s\n", l.Error)
			}
			if l.Output != "" {
				for _, o := range strings.Split(l.Output, "\n") {
					fmt.Printf("       %s\n", o)
				}
			}
		}
	}
	if !res.OK {
		return applyFailed(res)
	}
	if action == "unmanage" {
		fmt.Printf("\nDone: Packrat no longer manages %s.\n", pl.Name)
	} else if action == "merge" {
		fmt.Printf("\nDone: %s is one pool now.\n", pl.Name)
	} else if action == "mount" {
		fmt.Printf("\nDone: %s is mounted at %s.\n", pl.Name, pl.Record.Mount)
	} else {
		fmt.Printf("\nDone: %s is managed by Packrat.\n", pl.Name)
	}
	if o.LoadKeys && pl.Engine == "zfs" {
		var p inventory.Pool
		if _, err := c.get("/api/v1/pools/"+url.PathEscape(pl.Name), &p); err == nil && len(p.Locked) > 0 {
			fmt.Println()
			return cmdPoolUnlock(c, out, pl.Name, "", f)
		}
	}
	return nil
}

// snapSource turns the SnapRAID config flags into options.
func snapSource(o *manage.Options, f poolFlags) error {
	n := 0
	if *f.snapConf != "" {
		n++
		if part, p, ok := strings.Cut(*f.snapConf, ":"); ok && !strings.Contains(part, "/") {
			if p != "/snapraid.conf" {
				return fmt.Errorf("--snapraid-config %s: Packrat looks for /snapraid.conf at the top of a disk", *f.snapConf)
			}
			o.Source, o.ConfigOn = "found", part
		} else {
			b, err := os.ReadFile(*f.snapConf)
			if err != nil {
				return err
			}
			o.Source, o.Config, o.ConfigName = "upload", string(b), filepath.Base(*f.snapConf)
		}
	}
	if *f.fromContent {
		n++
		o.Source = "content"
	}
	if *f.mapping != "" {
		n++
		o.Source, o.Map = "manual", map[string]string{}
		for _, kv := range strings.Split(*f.mapping, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
			if !ok || k == "" || v == "" {
				return fmt.Errorf("--map: use DISK=ROLE pairs, e.g. sdb1=d1,sdh1=parity")
			}
			o.Map[strings.TrimPrefix(k, "/dev/")] = v
		}
	}
	if n > 1 {
		return fmt.Errorf("use one of --snapraid-config, --from-content and --map")
	}
	return nil
}

// cmdPoolUnlock loads the keys of a pool's locked encrypted datasets.
func cmdPoolUnlock(c *client, out *printer, pool, dataset string, f poolFlags) error {
	if pool == "" {
		return fmt.Errorf("usage: pkr pool unlock <pool> [dataset]")
	}
	o := manage.Options{Action: "unlock", Pool: pool, Dataset: dataset, Keys: map[string]string{}}
	var pl manage.Plan
	if err := c.post("/api/v1/imports/plan", o, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json {
		return fmt.Errorf("pool unlock asks for passphrases; run it without --json")
	}
	fmt.Printf("Unlock %s\n\nWhat Packrat will run:\n", pl.Name)
	for _, l := range strings.Split(pl.Text, "\n") {
		fmt.Println("  " + l)
	}
	if *f.dryRun {
		fmt.Println("\n(dry run: nothing was changed)")
		return nil
	}
	if len(pl.NeedsKeys) > 0 {
		fmt.Println()
	}
	o.Revision = pl.Revision
	for _, ds := range pl.NeedsKeys {
		k, err := readSecret("Passphrase for " + ds + ": ")
		if err != nil {
			return err
		}
		o.Keys[ds] = k
	}
	if !*f.yes && len(pl.NeedsKeys) == 0 {
		fmt.Print("\nApply this plan? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
			return errNotConfirmed
		}
	}
	var res manage.Result
	if err := c.post("/api/v1/imports/apply", o, &res); err != nil {
		return err
	}
	fmt.Println()
	for _, l := range res.Log {
		mark := "ok  "
		if l.Error != "" {
			mark = "FAIL"
		}
		fmt.Printf("  %s %s\n", mark, l.Op)
		if l.Error != "" {
			fmt.Printf("       %s\n", l.Error)
		}
	}
	if !res.OK {
		if res.Summary == "" {
			res.Summary = "stopped at the first failure (a wrong passphrase leaves the dataset locked)"
		}
		return applyFailed(res)
	}
	fmt.Printf("\nDone: %s is unlocked.\n", pl.Name)
	return nil
}

func applyJSON(c *client, o manage.Options) error {
	var res manage.Result
	if err := c.post("/api/v1/imports/apply", o, &res); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
	if !res.OK {
		os.Exit(1)
	}
	return nil
}

// ---- output helpers -----------------------------------------------------------

type printer struct{ json bool }

func (p *printer) raw(body []byte) bool {
	if p.json {
		os.Stdout.Write(body)
	}
	return p.json
}

func (p *printer) table(rows [][]string) {
	widths := make([]int, len(rows[0]))
	for _, r := range rows {
		for i, c := range r {
			widths[i] = max(widths[i], len([]rune(c)))
		}
	}
	for _, r := range rows {
		var b strings.Builder
		for i, c := range r {
			if i == len(r)-1 {
				b.WriteString(c)
			} else {
				b.WriteString(c + strings.Repeat(" ", widths[i]-len([]rune(c))+2))
			}
		}
		fmt.Println(strings.TrimRight(b.String(), " "))
	}
}

func (p *printer) kv(rows [][2]string) {
	w := 0
	for _, r := range rows {
		w = max(w, len(r[0]))
	}
	for _, r := range rows {
		fmt.Printf("%-*s  %s\n", w, r[0], r[1])
	}
}

func warn(ws []string) {
	for _, w := range ws {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
}

func bytes(n int64) string {
	if n <= 0 {
		return "-"
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if f >= 100 || i == 0 {
		return fmt.Sprintf("%.0f %s", f, units[i])
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

func pct(used, size int64) string {
	if size <= 0 {
		return "-"
	}
	return fmt.Sprintf("%d%%", used*100/size)
}

func temp(s *disks.SMART) string {
	if s == nil || s.TemperatureC == nil {
		return "-"
	}
	return fmt.Sprintf("%d °C", *s.TemperatureC)
}

func powerOn(s *disks.SMART) string {
	if s == nil || s.PowerOnHours == nil {
		return "-"
	}
	return fmt.Sprintf("%d h (%.1f years)", *s.PowerOnHours, float64(*s.PowerOnHours)/8766)
}

func health(s *disks.SMART) string {
	switch {
	case s == nil:
		return "-"
	case s.Standby && (s.Health == "watch" || s.Health == "failing"):
		return "asleep, " + s.Health
	case s.Standby:
		return "asleep"
	case !s.Available && s.Error == "":
		return "no SMART"
	}
	return s.Health
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func humanUptime(secs int64) string {
	d := time.Duration(secs) * time.Second
	days, h, m := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, h)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}

func first(a []string, n int) []string {
	if len(a) < n {
		return a
	}
	return a[:n]
}

func at(a []string, i int) string {
	if i < len(a) {
		return a[i]
	}
	return ""
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// applyFailed prints what was undone after a failed apply and returns
// where that leaves the system.
func applyFailed(res manage.Result) error {
	if len(res.Undone) > 0 {
		fmt.Println("\nUndone:")
		for _, l := range res.Undone {
			mark := "ok  "
			if l.Error != "" {
				mark = "FAIL"
			}
			fmt.Printf("  %s %s\n", mark, l.Op)
			if l.Error != "" {
				fmt.Printf("       %s\n", l.Error)
			}
		}
	}
	if res.Summary == "" {
		res.Summary = "stopped at the first failure"
	}
	fmt.Println()
	return errors.New(res.Summary)
}

// noDryRun names the command when it changes something without a plan, so
// --dry-run can't be honored (#256); "" when it can be (or the command
// only reads).
func noDryRun(args []string, probe bool) string {
	two := strings.Join(first(args, 2), " ")
	switch two {
	case "files put", "files mkdir", "files rm", "files restore",
		"job cancel", "job dismiss", "alerts dismiss", "net undo", "net confirm",
		"notify set", "notify on", "notify off", "notify remove", "notify test", "notify route", "notify quiet", "notify pause",
		"docker start", "maintenance set", "ddns set", "ddns update", "ddns off", "proxy dns", "proxy renew", "remote add", "remote import", "remote remove", "remote unmount", "update set", "update restart", "system shutdown",
		"kernel check", "disk locate", "mode manage", "mode managing", "mode read-only", "mode readonly",
		"admin init", "admin passwd", "admin password", "admin totp",
		// linked systems (#317): each changes a link at once, here or there
		"systems code", "systems link", "systems set", "systems remove", "systems allow", "systems revoke":
		return two
	case "files edit":
		return two
	case "stack auto-update", "stack check":
		if a := at(args, len(args)-1); len(args) > 3 && (a == "on" || a == "off") {
			return two
		}
	case "backup coverage":
		if a := at(args, 2); a == "needed" || a == "offsite" {
			return "backup coverage " + a
		}
	case "files bin":
		if a := at(args, 2); a == "restore" || a == "rm" || a == "delete" {
			return "files bin " + a
		}
	case "settings restore":
		if at(args, 2) == "forget" {
			return "settings restore forget"
		}
	case "user webdav":
		if a := at(args, 2); a == "add" || a == "remove" {
			return "user webdav " + a
		}
	case "notify heartbeat":
		if a := at(args, 2); a != "" {
			return "notify heartbeat " + a
		}
	case "pool scan":
		if probe {
			return "pool scan --probe"
		}
	}
	return ""
}
