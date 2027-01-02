package sys

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// AllowedWrite is the allowlist of commands that change the system. They
// run only in managing mode (see Host.ReadOnly). Phase 2 adds entries here
// one feature at a time (imports, maintenance), each with tests. Every
// shape is exact: no destructive subcommand can slip through.
func AllowedWrite(name string, args []string) error {
	name, args = aptCommand(name, args) // env DEBIAN_FRONTEND=noninteractive apt-get …
	deny := &ErrNotAllowed{Cmd: strings.TrimSpace(name + " " + strings.Join(args, " "))}
	n := len(args)
	if createWrite(name, args) {
		return nil // the pool builder: see create.go
	}
	if poolDiskWrite(name, args) {
		return nil // adding and replacing disks: see pooldisks.go
	}
	if destroyWrite(name, args) {
		return nil // destroying a pool: see destroy.go
	}
	if secureBootWrite(name, args) {
		return nil // enrolling DKMS's key under Secure Boot: see zfssb.go
	}
	if netWrite(name, args) {
		return nil // network changes: see network.go
	}
	if replWrite(name, args) {
		return nil // ZFS replication: see replication.go
	}
	if journalWrite(name, args) {
		return nil // keeping the system's log across restarts: see logs.go
	}
	if computersWrite(name, args) {
		return nil // the restic server for other computers: see computers.go
	}
	if copiesWrite(name, args) {
		return nil // copies between linked systems: see copies.go
	}
	// rclone mounts (#115): start/stop Packrat's mount unit, remove it
	if name == "systemctl" && len(args) == 3 && (args[0] == "enable" || args[0] == "disable") && args[1] == "--now" && rcloneUnit(args[2]) && !strings.Contains(args[2], "/") {
		return nil
	}
	if name == "rm" && len(args) == 2 && args[0] == "-f" && rcloneUnit(args[1]) && strings.HasPrefix(args[1], "/") {
		return nil
	}
	if name == "rclone" && rcloneFiles(args, true) {
		return nil // Files on a remote: see rclone.go
	}
	if name == "btrfs" && btrfsWrite(args) {
		return nil // Btrfs scrub: see btrfs.go
	}
	if moveWrite(name, args) {
		return nil // moving Debian's network to NetworkManager: see netmove.go
	}
	if ufwWrite(name, args) {
		return nil // ufw rules for shares and SSH: see ufw.go
	}
	if fwOnWrite(name, args) {
		return nil // turning the firewall on, LAN-only rules: see fwon.go
	}
	if tailscaleWrite(name, args) {
		return nil // tailscale up and down: see tailscale.go
	}
	if zeroTierWrite(name, args) {
		return nil // ZeroTier: join, leave, a network's settings: see zerotier.go
	}
	if netBirdWrite(name, args) {
		return nil // netbird up and down: see netbird.go
	}
	if newtWrite(name, args) {
		return nil // Newt, the Pangolin site's service: see pangolin.go
	}
	if beszelWrite(name, args) {
		return nil // the Beszel agent's service: see beszel.go
	}
	if wireguardWrite(name, args) {
		return nil // the WireGuard server: see wireguard.go
	}
	if signinWrite(name, args) {
		return nil // sign-in in front of apps, oauth2-proxy: see proxysignin.go
	}
	if caddyWrite(name, args) {
		return nil // the reverse proxy: see caddy.go
	}
	if name == "rm" && StackBackupRemove(args) {
		return nil // an edited stack's oldest kept version: see docker.go
	}
	if singleWrite(name, args) {
		return nil // a single disk: see single.go
	}
	if quotaWrite(name, args) {
		return nil // user quotas on ZFS: see quota.go
	}
	if slices.Equal(append([]string{name}, args...), MountdRestartCmd) {
		return nil // mountd takes its pinned port (MountdDropIn)
	}
	if updatesWrite(name, args) {
		return nil // system updates: see updates.go
	}
	if name == "systemd-run" {
		if inner, ok := jobUnit(args); ok && (diskJobCommand(inner) || toolCommand(inner) || RcloneCopyCommand(inner) || tailscaleJobCommand(inner) || zeroTierJobCommand(inner) || netBirdJobCommand(inner) || newtJobCommand(inner) || beszelJobCommand(inner) || wireguardJobCommand(inner) || caddyJobCommand(inner) || signinJobCommand(inner) || stackJobCommand(inner) || insideCommand(inner)) {
			return nil
		}
	}
	switch name {
	case "zpool":
		// zpool import -d /dev/disk/by-id [-f] [-o readonly=on] <pool|numeric id> [<newname>]
		if n >= 4 && args[0] == "import" && args[1] == "-d" && args[2] == "/dev/disk/by-id" {
			rest := args[3:]
			for len(rest) > 0 && (rest[0] == "-f" || (rest[0] == "-o" && len(rest) > 1 && rest[1] == "readonly=on")) {
				if rest[0] == "-o" {
					rest = rest[1:]
				}
				rest = rest[1:]
			}
			if len(rest) > 0 && zpoolGUID.MatchString(rest[0]) {
				rest = append([]string{"byid"}, rest[1:]...) // a pool's numeric id names it too
			}
			if (len(rest) == 1 || len(rest) == 2) && allNames(rest) {
				return nil
			}
		}
		// zpool upgrade <pool>
		if n == 2 && args[0] == "upgrade" && PoolName(args[1]) {
			return nil
		}
		// maintenance: zpool scrub|trim [-s] <pool> (-s stops it)
		if (n == 2 || (n == 3 && args[1] == "-s")) && (args[0] == "scrub" || args[0] == "trim") && PoolName(args[n-1]) {
			return nil
		}
	case "mdadm":
		// mdadm --assemble /dev/md/<name> --uuid=<uuid> <members by id…>
		// (never /dev/sdX: those names can point at another disk)
		if n >= 4 && args[0] == "--assemble" && strings.HasPrefix(args[1], "/dev/md/") && PoolName(strings.TrimPrefix(args[1], "/dev/md/")) &&
			strings.HasPrefix(args[2], "--uuid=") && mdUUID.MatchString(strings.TrimPrefix(args[2], "--uuid=")) {
			for _, a := range args[3:] {
				if !ByIDPath(a) {
					return deny
				}
			}
			return nil
		}
	case "fsck":
		// fsck -n /dev/md/<name>: check only, never repair
		if n == 2 && args[0] == "-n" && strings.HasPrefix(args[1], "/dev/md/") && PoolName(strings.TrimPrefix(args[1], "/dev/md/")) {
			return nil
		}
	case "chattr":
		// chattr +C PATH: copy-on-write off for a new, empty Btrfs subvolume
		if n == 2 && args[0] == "+C" && MountDir(args[1]) {
			return nil
		}
	case "mkdir":
		// mount points, and the system-disk folder for a SnapRAID content file
		if n == 2 && args[0] == "-p" && (MountDir(args[1]) || ShareDir(args[1]) || args[1] == "/var/snapraid" || args[1] == "/var/lib/snapraid") {
			return nil
		}
		// the keys folder, before ssh-keygen makes the sync key in it
		if n == 4 && args[0] == "-p" && args[1] == "-m" && args[2] == "700" && args[3] == KeysDir {
			return nil
		}
	case "mount":
		// mount -o remount,rw <dir>: SnapRAID parity before the first sync
		if n == 3 && args[0] == "-o" && args[1] == "remount,rw" && MountDir(args[2]) {
			return nil
		}
		// mount [-o ro] /dev/md/<name> <dir>
		// mount [-o ro] -t xfs|ext4 /dev/disk/by-id/<x> <dir>   (SnapRAID disks)
		a := args
		if len(a) >= 2 && a[0] == "-o" && (a[1] == "ro" || a[1] == "ro,norecovery") {
			a = a[2:]
		}
		if len(a) == 2 && strings.HasPrefix(a[0], "/dev/md/") && PoolName(strings.TrimPrefix(a[0], "/dev/md/")) && MountDir(a[1]) {
			return nil
		}
		if len(a) == 4 && a[0] == "-t" && (a[1] == "xfs" || a[1] == "ext4") && ByIDPath(a[2]) && MountDir(a[3]) {
			return nil
		}
		// mount [-o ro,rescue=nologreplay] -t btrfs /dev/disk/by-uuid/<uuid> <dir>   (a Btrfs import;
		// read-only never replays the tree log, #120)
		if len(a) == 4 && a[0] == "-t" && a[1] == "btrfs" && BtrfsUUIDPath(a[2]) && MountDir(a[3]) && (len(args) == 4 || (args[0] == "-o" && args[1] == "ro,rescue=nologreplay")) {
			return nil
		}
		if n == 6 && args[0] == "-o" && args[1] == "ro,rescue=nologreplay" && args[2] == "-t" && args[3] == "btrfs" && BtrfsUUIDPath(args[4]) && MountDir(args[5]) {
			return nil
		}
		// mount [-o ro,…] -t ext4|xfs /dev/disk/by-uuid/<uuid> <dir>   (a running
		// mdadm array's filesystem; read-only never replays its journal or log)
		if (n == 4 && args[0] == "-t" || n == 6 && args[0] == "-o" && args[2] == "-t") && BtrfsUUIDPath(args[n-2]) && MountDir(args[n-1]) {
			ro := map[string]string{"ext4": "ro,noload", "xfs": "ro,norecovery"}[args[n-3]]
			if ro != "" && (n == 4 || args[1] == ro) {
				return nil
			}
		}
	case "mergerfs":
		// mergerfs -o <options> <branch:branch:…> <dir>
		if n == 4 && args[0] == "-o" && MergerOptions(args[1]) && mergerBranches(args[2]) && MountDir(args[3]) {
			return nil
		}
	case "snapraid":
		// snapraid diff: reads the array and reports changes; writes nothing.
		// It runs only as part of an import, so it lives here.
		if n == 1 && args[0] == "diff" {
			return nil
		}
		if SnapRAIDCommand(args) {
			return nil
		}
	case "systemd-run":
		// Long jobs run as transient units (owner decision 2026-12-04):
		// systemd-run --unit=packrat-job-<n>-<step> --description=… -p … --quiet -- <snapraid command>
		// (snapraid from PATH: a path would let any program called snapraid run as root)
		if inner, ok := jobUnit(args); ok && inner[0] == "snapraid" && SnapRAIDCommand(inner[1:]) {
			return nil
		}
		// sync jobs: rsync, and removing old version folders
		if inner, ok := jobUnit(args); ok && len(inner) > 2 && inner[0] == "env" && inner[1] == "rclone" && RcloneJobArgs(inner[2:]) {
			return nil // an rclone sync job (#115)
		}
		if inner, ok := jobUnit(args); ok && ((len(inner) > 2 && inner[0] == "env" && inner[1] == "rsync" && RsyncArgs(inner[2:], false)) || rmVersions(inner)) {
			return nil
		}
		if copyUnit(args) {
			return nil // a copy between shares, pools and disks (Phase 16)
		}
		// a new pool: formatting its disks, rebuilding the initramfs
		if inner, ok := jobUnit(args); ok && createUnit(inner) {
			return nil
		}
		// restic plans: backup, forget --prune, check
		if inner, ok := jobUnit(args); ok && inner[0] == "restic" && ResticJob(inner[1:]) {
			return nil
		}
		// Borg plans: create, prune, compact, check, extract
		if borgUnit(args) {
			return nil
		}
		// a stack that is stopped for its backup, and started again
		if inner, ok := jobUnit(args); ok && inner[0] == "docker" && stackPause(inner[1:]) {
			return nil
		}
	case "smartctl":
		// smartctl -t short|long <disk> starts a self-test inside the drive;
		// smartctl -X <disk> aborts it.
		// smartctl -s standby,now <disk> spins it down (Phase 22): whole
		// disks only, never a timer in the drive.
		if n == 3 && args[0] == "-s" && args[1] == "standby,now" && ByIDDisk(args[2]) {
			return nil
		}
		if (n == 3 && args[0] == "-t" && (args[1] == "short" || args[1] == "long") && ByIDPath(args[2])) || (n == 2 && args[0] == "-X" && ByIDPath(args[1])) {
			return nil
		}
	case "zfs":
		// zfs load-key <dataset> (passphrase on stdin, or the key file);
		// zfs mount -R <dataset> (the unlocked dataset and its children)
		if n == 2 && args[0] == "load-key" && DatasetName(args[1]) {
			return nil
		}
		if n == 3 && args[0] == "mount" && args[1] == "-R" && DatasetName(args[2]) {
			return nil
		}
		// snapshot plans: only snapshots named @packrat-<plan>-<time>
		if snapshotWrite(args) {
			return nil
		}
		// snapshots someone picked to delete, whoever made them: named one
		// by one, never with a flag
		if snapshotRemove(args) {
			return nil
		}
		// Datasets (never a pool's root, never a snapshot):
		//   zfs create [-V <size>] [-o prop=value]… <pool/ds>
		//   zfs set prop=value… <pool/ds>
		//   zfs inherit <prop> <pool/ds>
		//   zfs rename <pool/ds> <pool/other>   (same pool)
		//   zfs destroy [-r] <pool/ds>
		switch {
		case n >= 2 && args[0] == "create" && ChildDataset(args[n-1]):
			a := args[1 : n-1]
			if len(a) >= 2 && a[0] == "-V" {
				if !sizeVal.MatchString(a[1]) {
					return deny
				}
				a = a[2:]
			}
			for len(a) > 0 {
				if len(a) < 2 || a[0] != "-o" || !DatasetProp(a[1], true) {
					return deny
				}
				a = a[2:]
			}
			return nil
		case n >= 3 && args[0] == "set" && ChildDataset(args[n-1]):
			for _, kv := range args[1 : n-1] {
				if !DatasetProp(kv, false) {
					return deny
				}
			}
			return nil
		case n == 3 && args[0] == "inherit" && ChildDataset(args[2]) && settable[args[1]]:
			return nil
		case n == 3 && args[0] == "rename" && ChildDataset(args[1]) && ChildDataset(args[2]) &&
			strings.SplitN(args[1], "/", 2)[0] == strings.SplitN(args[2], "/", 2)[0]:
			return nil
		case (n == 2 || (n == 3 && args[1] == "-r")) && args[0] == "destroy" && ChildDataset(args[n-1]):
			return nil
		}
	case "systemctl":
		// enable/disable --now <x>.timer (old schedules); daemon-reload (fstab)
		if n == 3 && (args[0] == "disable" || args[0] == "enable") && args[1] == "--now" && unitName.MatchString(args[2]) && strings.HasSuffix(args[2], ".timer") {
			return nil
		}
		if n == 3 && args[0] == "enable" && args[1] == "--now" && shareServices[args[2]] {
			return nil
		}
		// Samba, once, after Avahi starts: smbd registers with it only at start
		if n == 2 && args[0] == "restart" && (args[1] == "smb" || args[1] == "smbd") {
			return nil
		}
		// start the Docker engine (and at boot): the Docker page's Start Docker (#124)
		if n == 3 && args[0] == "enable" && args[1] == "--now" && args[2] == "docker" {
			return nil
		}
		// Debian's ledmon brings openipmi, whose service fails at every boot
		// without a BMC: off after the install (NoBMC)
		if openIPMIOff(name, args) {
			return nil
		}
		// reload sshd after its Packrat drop-in changed (checked with sshd -t first)
		if n == 2 && args[0] == "reload" && sshServices[args[1]] {
			return nil
		}
		if n == 1 && args[0] == "daemon-reload" {
			return nil
		}
		// stop / reset-failed a job's transient unit
		if n == 2 && (args[0] == "stop" || args[0] == "reset-failed") && jobUnitName.MatchString(args[1]) {
			return nil
		}
	case "hostnamectl":
		// hostnamectl set-hostname <name> (first-run setup, pkr system set)
		if n == 2 && args[0] == "set-hostname" && Hostname(args[1]) {
			return nil
		}
	case "timedatectl":
		// timedatectl set-timezone <Area/City>
		if n == 2 && args[0] == "set-timezone" && TimeZone(args[1]) {
			return nil
		}
	case "dnf", "apt-get":
		// dnf|apt-get install -y <package>: only the packages shares need
		if n == 3 && args[0] == "install" && args[1] == "-y" && sharePackages[args[2]] {
			return nil
		}
	case "setsebool":
		// setsebool -P <boolean> on: only the share booleans (owner decision 2026-12-04)
		if n == 3 && args[0] == "-P" && shareBools[args[1]] && args[2] == "on" {
			return nil
		}
	case "firewall-cmd":
		// firewall-cmd [--permanent] --zone=<z> --add-service=<s>|--remove-service=<s>:
		// only the services shares and SSH need, always in a named zone
		// (turning firewalld on, rich rules: fwon.go, Phase 10)
		a := args
		if n == 3 && a[0] == "--permanent" {
			a = a[1:]
		}
		if len(a) == 2 && FirewallZoneArg(a[0]) {
			if v, ok := strings.CutPrefix(a[1], "--add-service="); ok && FirewallService(v) {
				return nil
			}
			// a new stack's web port (New stack, #128): 1024–65535/tcp
			if v, ok := strings.CutPrefix(a[1], "--add-port="); ok && StackPort(v) {
				return nil
			}
			if v, ok := strings.CutPrefix(a[1], "--remove-service="); ok && FirewallService(v) {
				return nil
			}
		}
	case "smbcontrol":
		if n == 2 && args[0] == "all" && args[1] == "reload-config" {
			return nil
		}
		// disconnect the clients of a share Packrat stopped serving
		if n == 3 && args[0] == "smbd" && args[1] == "close-share" && SMBShareName(args[2]) {
			return nil
		}
	case "exportfs":
		if n == 1 && args[0] == "-ra" {
			return nil
		}
	case "setfacl":
		// setfacl -m|-x <entries> <share folder>: never -R, never -b
		if n == 3 && (args[0] == "-m" || args[0] == "-x") && aclSpec(args[1], args[0] == "-x") && ShareDir(args[2]) {
			return nil
		}
	case "chmod":
		// chmod 2770|2775|2777 <share folder> (setgid, never recursive)
		if n == 2 && (args[0] == "2770" || args[0] == "2775" || args[0] == "2777") && ShareDir(args[1]) {
			return nil
		}
	case "groupadd":
		// groupadd --gid <n> <name>
		if n == 3 && args[0] == "--gid" && AccountID(args[1]) && AccountName(args[2]) {
			return nil
		}
	case "groupdel", "userdel":
		// groupdel|userdel <name>: never -r (a user's files stay), never a system account
		if n == 1 && AccountName(args[0]) {
			return nil
		}
	case "useradd":
		// useradd --uid <n> --gid <n> [--comment <text>] --shell /usr/sbin/nologin
		//   (--create-home --home-dir /home/<name> | --no-create-home --home-dir /nonexistent) <name>
		a := args
		if len(a) < 5 || a[0] != "--uid" || !AccountID(a[1]) || a[2] != "--gid" || !AccountID(a[3]) {
			return deny
		}
		a = a[4:]
		if len(a) >= 2 && a[0] == "--comment" {
			if a[1] == "" || !AccountComment(a[1]) {
				return deny
			}
			a = a[2:]
		}
		if len(a) == 6 && a[0] == "--shell" && a[1] == "/usr/sbin/nologin" && AccountName(a[5]) &&
			((a[2] == "--create-home" && a[3] == "--home-dir" && a[4] == "/home/"+a[5]) || (a[2] == "--no-create-home" && a[3] == "--home-dir" && a[4] == "/nonexistent")) {
			return nil
		}
	case "usermod":
		// usermod --comment <text> <name> (the full name; "" clears it)
		if n == 3 && args[0] == "--comment" && AccountComment(args[1]) && AccountName(args[2]) {
			return nil
		}
		// usermod --shell <shell> <name>: /bin/sh for rsync over SSH (owner
		// decision 2026-12-04), or back to the shell it had
		if n == 3 && args[0] == "--shell" && loginShell.MatchString(args[1]) && AccountName(args[2]) {
			return nil
		}
		// usermod --uid <n> <name>: a restored user needs its number, and the
		// person picked another for this one (Phase 18)
		if n == 3 && args[0] == "--uid" && AccountID(args[1]) && AccountName(args[2]) {
			return nil
		}
	case "groupmod":
		// groupmod --gid <n> <name>: as usermod --uid
		if n == 3 && args[0] == "--gid" && AccountID(args[1]) && AccountName(args[2]) {
			return nil
		}
	case "chown":
		// after groupmod: the home folder's files follow the group's number
		if n == 5 && args[0] == "--recursive" && args[1] == "--no-dereference" && AccountID(strings.TrimPrefix(args[2], "--from=:")) && strings.HasPrefix(args[2], "--from=:") &&
			strings.HasPrefix(args[3], ":") && AccountID(args[3][1:]) && strings.HasPrefix(args[4], "/home/") && AccountName(strings.TrimPrefix(args[4], "/home/")) {
			return nil
		}
	case "pdbedit":
		// the restore gives Samba the backup's users (Phase 18)
		if n == 4 && AccountName(args[3]) && slices.Equal(args, SambaImport(args[3])[1:]) {
			return nil
		}
	case "gpasswd":
		// gpasswd --add|--delete <user> <group>
		if n == 3 && (args[0] == "--add" || args[0] == "--delete") && AccountName(args[1]) && AccountName(args[2]) {
			return nil
		}
	case "smbpasswd":
		// smbpasswd -a -s <user> (password twice on stdin); smbpasswd -x <user>
		if (n == 3 && args[0] == "-a" && args[1] == "-s" && AccountName(args[2])) || (n == 2 && args[0] == "-x" && AccountName(args[1])) {
			return nil
		}
	case "grubby":
		// The kernel guard keeps a kernel with a working ZFS module as the
		// boot default: grubby --set-default /boot/vmlinuz-<version>
		if n == 2 && args[0] == "--set-default" && strings.HasPrefix(args[1], "/boot/vmlinuz-") && KernelVersion(strings.TrimPrefix(args[1], "/boot/vmlinuz-")) {
			return nil
		}
	case "dracut":
		if n == 1 && args[0] == "-f" {
			return nil
		}
	case "update-initramfs":
		if n == 1 && args[0] == "-u" {
			return nil
		}
	case "update-grub":
		// The kernel guard on Debian: regenerate grub.cfg after writing
		// GrubDropIn.
		if n == 0 {
			return nil
		}
	case "docker":
		if dockerWrite(args) {
			return nil
		}
	case "ssh-keygen", "mv":
		if syncWrite(name, args) {
			return nil
		}
		// mv -T SRC DST: rename a Btrfs subvolume inside its pool
		if name == "mv" && n == 3 && args[0] == "-T" && MountDir(args[1]) && MountDir(args[2]) && SamePool(args[1], args[2]) && args[1] != args[2] {
			return nil
		}
	case "net":
		if sambaWrite(args) {
			return nil
		}
	case "restic":
		if resticWrite(args) {
			return nil
		}
	case "borg":
		if borgWrite(args) {
			return nil
		}
	}
	return deny
}

var (
	poolName  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,63}$`)
	zpoolGUID = regexp.MustCompile(`^[0-9]{1,20}$`)
	mdUUID    = regexp.MustCompile(`^[0-9a-fA-F]{8}(:[0-9a-fA-F]{8}){3}$`)
	// \x2d is how systemd writes a dash in an instance name (#448)
	unitName  = regexp.MustCompile(`^(?:[A-Za-z0-9@_.:-]|\\x[0-9a-f]{2}){1,200}$`)
	mountDirs = []string{"/mnt/", "/srv/", "/media/"}
)

var (
	jobUnitName = regexp.MustCompile(`^packrat-job-[0-9]{1,12}-[a-z]{1,12}\.service$`)
	jobDesc     = regexp.MustCompile(`^--description=[A-Za-z0-9 ·:./_+-]{1,120}$`)
	jobProps    = map[string]bool{"RemainAfterExit=yes": true, "KillSignal=SIGINT": true, "KillSignal=SIGTERM": true, "TimeoutStopSec=300": true, "Nice=10": true, "IOSchedulingClass=idle": true, "LogRateLimitIntervalSec=0": true, "UMask=0077": true}
	snapConfs   = map[string]bool{"/etc/snapraid.conf": true, "/etc/snapraid/snapraid.conf": true, "/usr/local/etc/snapraid.conf": true}
	byID        = regexp.MustCompile(`^/dev/disk/by-id/[A-Za-z0-9_.:@+-]+$`)
	dataset     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,63}(/[A-Za-z0-9_.:-]{1,255})*$`)
	mergerKey   = map[string]bool{"cache.files": true, "category.create": true, "moveonenospc": true, "minfreespace": true,
		"fsname": true, "dropcacheonclose": true, "direct_io": true, "posix_acl": true}
	mergerVal = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	probeDir  = regexp.MustCompile(`^/run/packrat/probe/[a-z0-9]{1,32}$`)
)

// SnapRAIDCommand reports whether args are a maintenance snapraid
// command: -c <known config> [--gui --log >&1] diff | sync |
// scrub -p <1-100> -o <0-999>.
// Never fix, touch or anything that rewrites data.
func SnapRAIDCommand(args []string) bool {
	if len(args) < 3 || args[0] != "-c" || !snapConfs[args[1]] {
		return false
	}
	a := args[2:]
	if len(a) > 3 && a[0] == "--gui" && a[1] == "--log" && a[2] == ">&1" {
		a = a[3:] // progress tags on stdout (sync, scrub)
	}
	if len(a) == 3 && a[0] == "--log" && a[1] == SnapDiffLog && a[2] == "diff" {
		return true // diff's counts, read from a file (see SnapDiffLog)
	}
	switch {
	case len(a) == 1 && (a[0] == "diff" || a[0] == "sync" || a[0] == "status"):
		return true
	case len(a) == 5 && a[0] == "scrub" && a[1] == "-p" && a[3] == "-o":
		p, e1 := strconv.Atoi(a[2])
		o, e2 := strconv.Atoi(a[4])
		return e1 == nil && e2 == nil && p >= 1 && p <= 100 && o >= 0 && o <= 999
	}
	return false
}

// SnapDiffLog is where snapraid diff writes its tagged log (--log). The
// sync guard reads the counts at its end (summary:removed:N). The journal
// can't be trusted with them: a diff lists every changed file, and
// journald drops lines from long output (#63, #100).
const SnapDiffLog = "/var/lib/packrat/snapraid-diff.log"

// JobUnit is the name of a job step's transient systemd unit.
func JobUnit(id int64, step string) string { return fmt.Sprintf("packrat-job-%d-%s.service", id, step) }

// JobUnitArgs builds the systemd-run arguments for a job step.
func JobUnitArgs(unit, desc string, cmd []string) []string {
	a := []string{"--unit=" + unit, "--description=" + desc}
	// LogRateLimitIntervalSec=0: journald must not drop lines from a long
	// listing (it drops past 10,000 per 30 s by default), or the summary
	// at the end of snapraid diff is lost (#63, #100).
	stop := "KillSignal=SIGINT"
	if len(cmd) > 0 && cmd[0] == "borg" { // it leaves SIGINT for later while it waits for a lock
		stop = "KillSignal=SIGTERM"
	}
	for _, p := range []string{"RemainAfterExit=yes", stop, "TimeoutStopSec=300", "Nice=10", "IOSchedulingClass=idle", "LogRateLimitIntervalSec=0"} {
		a = append(a, "-p", p)
	}
	return append(append(a, "--quiet", "--"), cmd...)
}

// JobUnitArgsEnv is JobUnitArgs with a restic plan's credentials file
// loaded into the unit's environment (S3 and B2 keys).
func JobUnitArgsEnv(unit, desc, envFile string, cmd []string) []string {
	a := JobUnitArgs(unit, desc, cmd)
	if envFile == "" {
		return a
	}
	return append([]string{a[0], a[1], "-p", "EnvironmentFile=" + envFile}, a[2:]...)
}

// JobUnitArgsBinds is JobUnitArgsEnv for a backup of stacks: only its restic
// sees the snapshots, in the place of the folders they are of (source:folder).
// The folders keep their own paths in the repository that way.
func JobUnitArgsBinds(unit, desc, envFile string, binds, cmd []string) []string {
	a := JobUnitArgsEnv(unit, desc, envFile, cmd)
	out := slices.Clone(a[:2])
	for _, b := range binds {
		out = append(out, "-p", "BindReadOnlyPaths="+b)
	}
	return append(out, a[2:]...)
}

// JobOut is the file an rsync step's progress goes to, removed when the
// step ends. rsync rewrites one line, which the journal would hold back
// until the end. It grows by some 75 bytes for each file copied, so it's
// on disk, not in /run (memory).
func JobOut(unit string) string {
	return "/var/lib/packrat/" + strings.TrimSuffix(unit, ".service") + ".out"
}

func outProp(unit string) string { return "StandardOutput=truncate:" + JobOut(unit) }

// JobUnitArgsOut is JobUnitArgs for an rsync step: its progress goes to
// JobOut; errors still go to the journal.
func JobUnitArgsOut(unit, desc string, cmd []string) []string {
	a := JobUnitArgs(unit, desc, cmd)
	return append([]string{a[0], a[1], "-p", outProp(unit)}, a[2:]...)
}

// jobUnit checks the systemd-run arguments JobUnitArgs makes and returns
// the command after "--".
func jobUnit(args []string) ([]string, bool) {
	if len(args) < 4 || !strings.HasPrefix(args[0], "--unit=") || !jobUnitName.MatchString(strings.TrimPrefix(args[0], "--unit=")) || !jobDesc.MatchString(args[1]) {
		return nil, false
	}
	i := 2
	if args[2] == "-p" && args[3] == outProp(strings.TrimPrefix(args[0], "--unit=")) {
		i = 4 // its own progress file, never another path
	}
	for i+1 < len(args) && args[i] == "-p" && (jobProps[args[i+1]] || ResticEnvFile(strings.TrimPrefix(args[i+1], "EnvironmentFile=")) || bindProp(args[i+1]) || stageProp(args[i+1])) {
		i += 2
	}
	if i+2 > len(args) || args[i] != "--quiet" || args[i+1] != "--" || len(args) <= i+2 {
		return nil, false
	}
	return args[i+2:], true
}

var kernelVer = regexp.MustCompile(`^[0-9][A-Za-z0-9._+~-]{1,120}$`)

// KernelVersion reports whether s looks like a kernel release (uname -r).
func KernelVersion(s string) bool { return kernelVer.MatchString(s) && !strings.Contains(s, "..") }

var (
	sizeVal  = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,3})?[KMGTP]?$`)
	settable = map[string]bool{"compression": true, "recordsize": true, "atime": true, "quota": true, "refquota": true,
		"reservation": true, "refreservation": true, "mountpoint": true, "logbias": true, "xattr": true, "acltype": true, "sync": true}
	systemDirs = map[string]bool{"bin": true, "boot": true, "dev": true, "etc": true, "lib": true, "lib64": true, "proc": true,
		"root": true, "run": true, "sbin": true, "sys": true, "tmp": true, "usr": true, "var": true, "opt": true, "afs": true}
	createOnly = map[string]bool{"volblocksize": true, "encryption": true, "keyformat": true, "keylocation": true}
)

// ChildDataset reports whether s is a dataset below a pool's root
// (pool/name…), never the pool itself or a snapshot.
func ChildDataset(s string) bool {
	return DatasetName(s) && strings.Contains(s, "/") && !strings.Contains(s, "@")
}

// DatasetProp checks one prop=value Packrat may set (create: also the
// properties that can only be set when a dataset is made).
func DatasetProp(kv string, create bool) bool {
	k, v, ok := strings.Cut(kv, "=")
	if !ok || (!settable[k] && !(create && createOnly[k])) {
		return false
	}
	switch k {
	case "compression":
		return slices.Contains([]string{"off", "on", "lz4", "zstd", "gzip", "zle"}, v) || regexp.MustCompile(`^(zstd|zstd-fast|gzip)-[0-9]{1,2}$`).MatchString(v)
	case "recordsize", "volblocksize":
		return slices.Contains([]string{"4K", "8K", "16K", "32K", "64K", "128K", "256K", "512K", "1M"}, v)
	case "atime":
		return v == "on" || v == "off"
	case "quota", "refquota", "reservation", "refreservation":
		return v == "none" || sizeVal.MatchString(v)
	case "mountpoint":
		if v == "none" || v == "legacy" {
			return true
		}
		if !strings.HasPrefix(v, "/") || path.Clean(v) != v || strings.ContainsAny(v, " \t\n") || len(v) < 2 {
			return false
		}
		// Never over the system: /etc, /usr, /boot, … (or anything under them).
		top := strings.SplitN(strings.TrimPrefix(v, "/"), "/", 2)[0]
		return !systemDirs[top]
	case "logbias":
		return v == "latency" || v == "throughput"
	case "xattr":
		return v == "sa" || v == "on" || v == "off"
	case "acltype":
		return v == "posixacl" || v == "off" || v == "nfsv4"
	case "sync":
		return v == "standard" || v == "always" || v == "disabled"
	case "encryption":
		return v == "on" || v == "aes-256-gcm"
	case "keyformat":
		return v == "passphrase" || v == "raw"
	case "keylocation":
		return v == "prompt" || (strings.HasPrefix(v, "file:///etc/packrat/keys/") && !strings.Contains(v, ".."))
	}
	return false
}

// ByIDPath reports whether p is a /dev/disk/by-id link (never /dev/sdX).
func ByIDPath(p string) bool { return byID.MatchString(p) && !strings.Contains(p, "..") }

// DatasetName reports whether s is a safe ZFS dataset name.
func DatasetName(s string) bool { return dataset.MatchString(s) }

// MergerOptions reports whether a mergerfs -o string uses only known
// options with plain values.
func MergerOptions(s string) bool {
	for _, kv := range strings.Split(s, ",") {
		k, v, hasV := strings.Cut(kv, "=")
		if !mergerKey[k] || (hasV && !mergerVal.MatchString(v)) {
			return false
		}
	}
	return s != ""
}

func mergerBranches(s string) bool {
	for _, b := range strings.Split(s, ":") {
		if !MountDir(b) {
			return false
		}
	}
	return s != ""
}

// ProbeDir is where a disk is mounted read-only for a moment to look for
// SnapRAID files.
func ProbeDir(name string) string { return "/run/packrat/probe/" + name }

// PoolName reports whether s is a safe pool or array name.
func PoolName(s string) bool { return poolName.MatchString(s) }

func allNames(a []string) bool {
	for _, s := range a {
		if !PoolName(s) {
			return false
		}
	}
	return true
}

// BeforeDocker is the /etc/fstab option that has Docker wait for a mount
// (or for its device timeout) at boot. An order only: with nofail, the NAS
// and Docker still start without the disk.
const BeforeDocker = "x-systemd.before=docker.service"

// MountDir reports whether dir is a mount point Packrat may create and
// mount on: an absolute, clean path under /mnt, /srv or /media.
func MountDir(dir string) bool {
	if dir != path.Clean(dir) || strings.ContainsAny(dir, " \t\n") {
		return false
	}
	for _, p := range mountDirs {
		if strings.HasPrefix(dir, p) && len(dir) > len(p) {
			return true
		}
	}
	return false
}

// AllowedFile reports whether Packrat may rewrite a file: the cron files
// that hold old schedules, fstab and mdadm.conf (imports), and its own
// backups. Writes also need managing mode (Host.WriteFile).
func AllowedFile(p string) error {
	if p != path.Clean(p) {
		return &ErrNotAllowed{Cmd: "write " + p}
	}
	switch p {
	case WireGuardConf, WireGuardSysctl, // the WireGuard server (wg0.conf is root only)
		TailscaleSysctl: // forwarding, while the NAS shares networks with the tailnet
		return nil
	}
	if wgClientConfPath(p) { // a WireGuard connection to another site (root only)
		return nil
	}
	switch p {
	case CaddyFile: // the reverse proxy's Caddyfile
		return nil
	}
	if zeroTierFile(p) { // ZeroTier's package repository
		return nil
	}
	if netBirdFile(p) { // NetBird's package repository
		return nil
	}
	if computersFile(p) { // the restic server for other computers: its unit, passwords and certificate
		return nil
	}
	if copiesFile(p) { // copies between linked systems: sshd's rules and keys, host keys
		return nil
	}
	if beszelFile(p) { // the Beszel agent's checksum, service and fingerprint
		return nil
	}
	if newtFile(p) { // Newt's checksum and its service (Pangolin)
		return nil
	}
	if signinFile(p) { // oauth2-proxy's checksum and its service
		return nil
	}
	if CaddyCertPath(p) { // a certificate Packrat got for a name proved with DNS
		return nil
	}
	switch p {
	case DebianContribFile, DockerSourcesFile, TailscaleSourcesFile: // Storage tools on Debian: contrib (OpenZFS), Docker CE; Tailscale
		return nil
	case AptSecurityList, AptSecuritySources: // Debian's security-only updates: the system's security entries
		return nil
	case MountdDropIn: // NFS's mountd on a fixed port, behind a firewall (Debian)
		return nil
	case GrubDropIn: // the kernel guard's boot kernel on Debian's GRUB
		return nil
	case NMConf, CloudNetConf, InterfacesFile: // moving Debian's network to NetworkManager
		return nil
	case "/etc/crontab", "/var/spool/cron/root", "/var/spool/cron/crontabs/root", "/etc/fstab", "/etc/mdadm.conf", "/etc/mdadm/mdadm.conf", "/etc/snapraid.conf",
		"/etc/samba/smb.conf", "/etc/exports", "/etc/packrat/staging/smb.conf", SSHDropIn, SyncKnownHosts:
		return nil
	}
	if ExportsDropIn(p) {
		return nil
	}
	if rcloneUnit(p) && strings.HasPrefix(p, "/") { // an rclone mount unit (#115)
		return nil
	}
	if StackFile(p) || StackHomeFile(p) || p == StackCheckEnv || p == MOKHashFile { // a new stack's compose.yaml or .env (#128), and its check's (#134)
		return nil
	}
	// a Packrat account's SSH keys (owner decision 2026-12-04)
	if name, ok := strings.CutPrefix(p, SSHKeysDir); ok && AccountName(name) {
		return nil
	}
	for _, dir := range []string{"/etc/cron.d/", "/etc/packrat/backup/", "/etc/packrat/keys/", SecretsDir + "/"} {
		if strings.HasPrefix(p, dir) && !strings.Contains(strings.TrimPrefix(p, dir), "/") && len(p) > len(dir) {
			return nil
		}
	}
	return &ErrNotAllowed{Cmd: "write " + p}
}

// ErrNotAllowed is returned for any command outside the allowlist.
type ErrNotAllowed struct{ Cmd string }

var (
	accountName    = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	accountComment = regexp.MustCompile(`^[A-Za-z0-9 .'_-]{0,64}$`)
	// systemNames are never changed, whatever their number.
	systemNames = map[string]bool{"root": true, "bin": true, "daemon": true, "adm": true, "lp": true, "sync": true, "shutdown": true,
		"halt": true, "mail": true, "operator": true, "games": true, "ftp": true, "nobody": true, "nogroup": true, "wheel": true, "sudo": true,
		"sshd": true, "dbus": true, "polkitd": true, "chrony": true, "tss": true, "users": true, "disk": true, "kmem": true, "tty": true,
		"systemd-journal": true, "utmp": true, "audio": true, "video": true, "input": true, "kvm": true, "render": true, "docker": true}
)

// AccountName is a user or group name Packrat may create or change: a
// plain lowercase name that isn't a system account.
func AccountName(s string) bool { return accountName.MatchString(s) && !systemNames[s] }

// AccountComment is a full name for /etc/passwd: no colons, commas or
// newlines, which would break the file.
func AccountComment(s string) bool { return accountComment.MatchString(s) }

// Hostname reports whether s is a valid host name: lowercase labels of
// letters, digits and hyphens, optionally dotted (vault or vault.lan).
func Hostname(s string) bool { return len(s) <= 253 && hostName.MatchString(s) }

// TimeZone reports whether s looks like a tz database name (Europe/Berlin,
// America/Argentina/Buenos_Aires, UTC). Callers also check it against
// timedatectl list-timezones.
func TimeZone(s string) bool {
	return len(s) <= 64 && timeZone.MatchString(s) && !strings.Contains(s, "..")
}

// AccountID is a UID or GID for a person, service account or group:
// 1000–59999, never a system number.
func AccountID(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1000 && n < 60000 && strconv.Itoa(n) == s
}

var (
	sharePackages = map[string]bool{"samba": true, "nfs-utils": true, "nfs-kernel-server": true, "acl": true, "rsync": true, "rsync-rrsync": true, "restic": true, "borgbackup": true, "ledmon": true, "epel-release": true, "avahi": true, "avahi-daemon": true, "exfatprogs": true} // packages Packrat may install (EPEL: for restic)
	sshServices   = map[string]bool{"sshd": true, "ssh": true}
	hostName      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	timeZone      = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}$`)
	// loginShell: a plain shell path such as /bin/bash or /usr/sbin/nologin
	loginShell       = regexp.MustCompile(`^/(usr/)?(s?bin|local/bin)/[a-z0-9-]{1,16}$`)
	firewallServices = map[string]bool{"samba": true, "nfs": true, "mountd": true, "rpc-bind": true, "ssh": true, "mdns": true}
	shareServices    = map[string]bool{"smb": true, "smbd": true, "nfs-server": true, "nfs-kernel-server": true, "avahi-daemon": true}
	shareBools       = map[string]bool{"samba_export_all_rw": true, "samba_share_fusefs": true, "nfs_export_all_rw": true}
	shareDir         = regexp.MustCompile(`^(/[A-Za-z0-9._@+-]+)+$`)
	aclNamed         = regexp.MustCompile(`^(d:)?[ug]:[a-z_][a-z0-9_-]{0,31}:(---|r-x|rwx)$`)
	aclBase          = regexp.MustCompile(`^(d:)?[ugmo]::(---|r-x|rwx)$`)
	aclRemove        = regexp.MustCompile(`^(d:)?[ug]:[a-z_][a-z0-9_-]{0,31}$`)
	// top-level folders that hold other things: never a share themselves
	notShares = map[string]bool{"home": true, "mnt": true, "srv": true, "media": true, "lost+found": true}
)

// SSHDropIn is Packrat's sshd configuration: a Match block for the
// accounts it manages, and SSHKeysDir holds their keys, one file each.
const (
	SSHDropIn  = "/etc/ssh/sshd_config.d/50-packrat.conf"
	SSHKeysDir = "/etc/ssh/packrat/"
)

// FirewallService is a firewalld service Packrat may open or close.
func FirewallService(s string) bool { return firewallServices[s] }

var firewallZone = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// FirewallZoneArg is --zone=<name> with a plain firewalld zone name.
func FirewallZoneArg(a string) bool {
	z, ok := strings.CutPrefix(a, "--zone=")
	return ok && firewallZone.MatchString(z)
}

// ShareDir is a folder that may be shared, created or have its
// permissions set: absolute, no "..", not a system folder and not a
// top-level folder like /home or /mnt itself.
func ShareDir(p string) bool {
	if p != path.Clean(p) || !shareDir.MatchString(p) {
		return false
	}
	parts := strings.Split(p[1:], "/")
	for _, c := range parts {
		if c == "." || c == ".." {
			return false
		}
	}
	return !systemDirs[parts[0]] && !(len(parts) == 1 && notShares[parts[0]])
}

// aclSpec checks setfacl entries: named users and groups (never a
// system account), the mask, owner, group and other, as defaults too.
func aclSpec(spec string, remove bool) bool {
	for _, e := range strings.Split(spec, ",") {
		switch {
		case remove && aclRemove.MatchString(e):
		case !remove && aclBase.MatchString(e):
		case !remove && aclNamed.MatchString(e):
		default:
			return false
		}
		f := strings.Split(strings.TrimPrefix(e, "d:"), ":")
		if f[1] != "" && systemNames[f[1]] {
			return false
		}
	}
	return spec != ""
}

func (e *ErrNotAllowed) Error() string { return "command not allowed: " + e.Cmd }

// Allowed reports whether a command may run. Phase 1 allows read-only
// inspection commands only; anything that could change a disk, pool or
// array is refused.
func Allowed(name string, args []string) error {
	if netRead(name, args) {
		return nil // reading the network: see network.go
	}
	if recoverySource(name, args) {
		return nil // a settings backup on a pool here, read-only: see recovery.go
	}
	if updatesRead(name, args) {
		return nil // what updates there are: see updates.go
	}
	if fwOnRead(name, args) {
		return nil // rich rules, the firewall's rollback timer: see fwon.go
	}
	if tailscaleRead(name, args) {
		return nil // Tailscale's status: see tailscale.go
	}
	if zeroTierRead(name, args) {
		return nil // ZeroTier's status, networks and peers: see zerotier.go
	}
	if netBirdRead(name, args) {
		return nil // NetBird's status: see netbird.go
	}
	if beszelRead(name, args) {
		return nil // the Beszel agent's version, service and log: see beszel.go
	}
	if journalRead(name, args) || unitState(name, args) {
		return nil // the system's log: see logs.go
	}
	if newtRead(name, args) {
		return nil // Newt's version, its service and log: see pangolin.go
	}
	if wireguardRead(name, args) {
		return nil // the WireGuard server's devices: see wireguard.go
	}
	if quotaRead(name, args) {
		return nil // what each user's files take on a dataset: see quota.go
	}
	if signinRead(name, args) {
		return nil // oauth2-proxy's version and its service: see proxysignin.go
	}
	if caddyRead(name, args) {
		return nil // the reverse proxy: ports 80 and 443, Caddy running: see caddy.go
	}
	if clientsRead(name, args) {
		return nil // who is connected: see clients.go
	}
	if toolsRead(name, args) {
		return nil // storage tools' versions: see tools.go
	}
	if moveRead(name, args) {
		return nil // the old network setup, for the move: see netmove.go
	}
	if replRead(name, args) {
		return nil // a replication target on another host: see replication.go
	}
	if computersRead(name, args) {
		return nil // the restic server for other computers: see computers.go
	}
	if copiesRead(name, args) {
		return nil // copies on a linked system: see copies.go
	}
	if name == "ufw" && len(args) == 1 && args[0] == "status" {
		return nil // is ufw active, and its rules
	}
	if secureBootRead(name, args) {
		return nil // is DKMS's key enrolled: see zfssb.go
	}
	deny := &ErrNotAllowed{Cmd: strings.TrimSpace(name + " " + strings.Join(args, " "))}
	isDev := func(a string) bool { return strings.HasPrefix(a, "/dev/") }
	// the end of snapraid diff's log: the counts the sync guard uses
	if name == "tail" && len(args) == 3 && args[0] == "-n" && args[1] == "40" && args[2] == SnapDiffLog {
		return nil
	}
	// <tool> --version: is a storage tool installed? Asked before a plan
	// that would wipe disks for it.
	if len(args) == 1 && args[0] == "--version" && slices.Contains([]string{"zpool", "mdadm", "snapraid", "mergerfs", "sgdisk", "wipefs", "mkfs.btrfs"}, name) {
		return nil
	}
	switch name {
	case "lsblk", "findmnt":
		return nil // read-only by design
	case "hostnamectl":
		if len(args) == 1 && args[0] == "hostname" {
			return nil
		}
		return deny
	case "zdb":
		// a disk's ZFS label: which system had its pool last
		if len(args) == 2 && args[0] == "-l" && (vdevName.MatchString(args[1]) || ByIDPath(args[1])) {
			return nil
		}
		return deny
	case "timedatectl":
		if (len(args) == 1 && args[0] == "list-timezones") || (len(args) == 4 && args[0] == "show" && args[1] == "-p" && args[2] == "Timezone" && args[3] == "--value") {
			return nil
		}
		return deny
	case "ip":
		// ip -j addr show / ip -j route show default: addresses and the gateway
		if len(args) == 3 && args[0] == "-j" && args[1] == "addr" && args[2] == "show" || len(args) == 4 && args[0] == "-j" && args[1] == "route" && args[2] == "show" && args[3] == "default" {
			return nil
		}
		return deny
	case "getenforce":
		if len(args) == 0 {
			return nil
		}
		return deny
	case "sshd":
		// sshd -t: check the configuration (before a reload)
		if len(args) == 1 && args[0] == "-t" {
			return nil
		}
		return deny
	case "firewall-cmd":
		// firewalld's state, the default zone's services and ports, and
		// one zone's services, now or permanent
		if len(args) == 1 && slices.Contains([]string{"--state", "--get-default-zone", "--list-services", "--list-ports"}, args[0]) {
			return nil
		}
		a := args
		if len(a) == 3 && a[0] == "--permanent" {
			a = a[1:]
		}
		if len(a) == 2 && FirewallZoneArg(a[0]) && a[1] == "--list-services" {
			return nil
		}
		return deny
	case "getsebool":
		if len(args) == 1 && shareBools[args[0]] {
			return nil
		}
		return deny
	case "testparm":
		// testparm -s <file>: checks a candidate smb.conf before it is used
		if len(args) == 2 && args[0] == "-s" && (args[1] == "/etc/samba/smb.conf" || args[1] == "/etc/packrat/staging/smb.conf") {
			return nil
		}
		return deny
	case "pdbedit":
		// pdbedit -L: Samba account names only. -w prints hashes: only for
		// one named account, to check that user's password at web login
		// (Files, owner 2026-12-06) and to copy that user into the settings
		// backup, root only (Phase 18); never for every account at once.
		if len(args) == 1 && args[0] == "-L" {
			return nil
		}
		if len(args) == 3 && args[0] == "-L" && args[1] == "-w" && AccountName(args[2]) {
			return nil
		}
		return deny
	case "grubby":
		if len(args) == 1 && args[0] == "--default-kernel" {
			return nil
		}
		return deny
	case "modinfo":
		// modinfo -k <kernel> -F vermagic|version zfs
		if len(args) == 5 && args[0] == "-k" && KernelVersion(args[1]) && args[2] == "-F" && (args[3] == "vermagic" || args[3] == "version") && args[4] == "zfs" {
			return nil
		}
		return deny
	case "dkms":
		if len(args) == 2 && args[0] == "status" && args[1] == "zfs" {
			return nil
		}
		return deny
	case "systemctl", "journalctl":
		// A job unit's state and output.
		// the Docker engine's last log lines, when it won't start (#124)
		if name == "journalctl" && slices.Equal(args, []string{"-u", "docker", "-o", "cat", "--no-pager", "-n", "30"}) {
			return nil
		}
		if name == "systemctl" && len(args) == 2 && args[0] == "is-active" && (shareServices[args[1]] || sshServices[args[1]] || args[1] == "firewalld" || args[1] == "docker" || args[1] == "hd-idle" || (rcloneUnit(args[1]) && !strings.Contains(args[1], "/"))) {
			return nil
		}
		if name == "systemctl" && len(args) >= 2 && args[0] == "show" && jobUnitName.MatchString(args[1]) {
			for _, a := range args[2:] {
				if a != "-p" && !regexp.MustCompile(`^[A-Za-z,]+$`).MatchString(a) {
					return deny
				}
			}
			return nil
		}
		if name == "journalctl" && len(args) >= 2 && args[0] == "-u" && jobUnitName.MatchString(args[1]) {
			for _, a := range args[2:] {
				if !slices.Contains([]string{"-o", "cat", "--no-pager", "-n", "400", "2000"}, a) {
					return deny
				}
			}
			return nil
		}
		return deny
	case "mkdir", "umount", "rmdir":
		// The disk probe's private folder (see "mount" below).
		if (name == "mkdir" && len(args) == 2 && args[0] == "-p" && probeDir.MatchString(args[1])) ||
			(name != "mkdir" && len(args) == 1 && probeDir.MatchString(args[0])) {
			return nil
		}
		return deny
	case "mount":
		// The disk probe: mount one unmounted filesystem read-only, with
		// journal/log replay off so not one block is written, in a private
		// folder; then umount. Runs only when someone asks for a disk scan.
		//   mount -o ro,norecovery,nouuid -t xfs /dev/disk/by-id/<x> /run/packrat/probe/<n>
		//   mount -o ro,noload -t ext4 /dev/disk/by-id/<x> /run/packrat/probe/<n>
		if len(args) == 6 && args[0] == "-o" && args[2] == "-t" && ByIDPath(args[4]) && probeDir.MatchString(args[5]) &&
			((args[1] == "ro,norecovery,nouuid" && args[3] == "xfs") || (args[1] == "ro,noload" && args[3] == "ext4")) {
			return nil
		}
		return deny
	case "smartctl":
		// Display options only. Never -t/--test, -s/--smart, -o, -S, -X, --set.
		ok := map[string]bool{"-x": true, "-a": true, "-i": true, "-H": true, "-A": true, "-c": true,
			"--json": true, "--json=c": true, "--scan": true, "--scan-open": true}
		for i := 0; i < len(args); i++ {
			a := args[i]
			switch {
			case ok[a] || isDev(a):
			case (a == "-n" || a == "-d" || a == "-l") && i+1 < len(args):
				if a == "-n" && !slices.Contains([]string{"standby", "standby,0", "sleep", "never"}, args[i+1]) {
					return deny
				}
				if a == "-l" && args[i+1] != "selftest" && args[i+1] != "xselftest" {
					return deny // only reading the self-test log
				}
				i++
			default:
				return deny
			}
		}
		return nil
	case "zpool":
		if len(args) == 1 && args[0] == "import" {
			return nil // without a pool name it only lists importable pools
		}
		if len(args) > 0 && slices.Contains([]string{"list", "status", "get", "version"}, args[0]) {
			return nil
		}
		return deny
	case "zfs":
		if len(args) > 0 && slices.Contains([]string{"list", "get", "version"}, args[0]) {
			return nil
		}
		return deny
	case "mdadm":
		if len(args) == 0 || !slices.Contains([]string{"--detail", "-D", "--examine", "-E", "--query", "-Q"}, args[0]) {
			return deny
		}
		for _, a := range args[1:] {
			if !isDev(a) && !slices.Contains([]string{"--export", "--scan", "--brief", "--verbose"}, a) {
				return deny
			}
		}
		return nil
	case "docker":
		if dockerRead(args) {
			return nil
		}
		return deny
	case "rsync", "ssh-keyscan":
		if syncRead(name, args) {
			return nil
		}
		return deny
	case "net":
		if sambaRead(args) {
			return nil
		}
		return deny
	case "restic":
		if resticRead(args) {
			return nil
		}
		return deny
	case "borg":
		if borgRead(args) {
			return nil
		}
		return deny
	case "rclone":
		if rcloneRead(args) {
			return nil
		}
		return deny
	case "lsattr":
		// lsattr -d PATH: is a subvolume's copy-on-write off (C)?
		if len(args) == 2 && args[0] == "-d" && btrfsPath(args[1]) {
			return nil
		}
		return deny
	case "btrfs":
		if btrfsRead(args) || (len(args) == 1 && args[0] == "--version") {
			return nil
		}
		if len(args) >= 2 && args[0] == "filesystem" && args[1] == "show" {
			for _, a := range args[2:] {
				if !strings.HasPrefix(a, "/") && !slices.Contains([]string{"--raw", "--mounted", "-d", "--all-devices"}, a) {
					return deny
				}
			}
			return nil
		}
		return deny
	}
	return fmt.Errorf("%w", deny)
}

// vdevName is a disk as zpool import lists it.
var vdevName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:+-]{0,127}$`)
