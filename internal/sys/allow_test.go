package sys

import (
	"strings"
	"testing"
)

func TestHostReadOnlyRefusesWrites(t *testing.T) {
	h := Host{ReadOnly: func() bool { return true }}
	if _, err := h.Run(t.Context(), "zpool", "scrub", "tank"); err == nil {
		t.Error("read-only host ran a write command")
	}
	var zero Host // nil ReadOnly means read-only
	if _, err := zero.Run(t.Context(), "zpool", "import", "-f", "tank"); err == nil {
		t.Error("zero Host ran a write command")
	}
}

func TestAllowed(t *testing.T) {
	ok := [][]string{
		{"lsblk", "-J", "-b", "-O"},
		{"smartctl", "-x", "--json", "-n", "standby,0", "/dev/sda"},
		{"smartctl", "--scan-open", "--json"},
		{"smartctl", "-x", "--json", "-d", "sat", "/dev/sdb"},
		{"zpool", "list", "-Hp"},
		{"zpool", "status", "-P"},
		{"zpool", "import"},
		{"zfs", "list", "-Hp", "-t", "filesystem,volume"},
		{"mdadm", "--detail", "--export", "/dev/md0"},
		{"mdadm", "--examine", "--scan"},
		{"btrfs", "filesystem", "show", "--raw"},
	}
	for _, c := range ok {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("%v should be allowed: %v", c, err)
		}
	}
	denied := [][]string{
		{"smartctl", "-t", "long", "/dev/sda"},
		{"smartctl", "--test=short", "/dev/sda"},
		{"smartctl", "-s", "on", "/dev/sda"},
		{"smartctl", "-n", "idle", "/dev/sda"},
		{"zpool", "import", "tank"},
		{"zpool", "import", "-f", "tank"},
		{"zpool", "create", "tank", "mirror", "/dev/sda", "/dev/sdb"},
		{"zpool", "scrub", "tank"},
		{"zpool"},
		{"zfs", "destroy", "tank/data"},
		{"mdadm", "--create", "/dev/md0"},
		{"mdadm", "--detail", "--zero-superblock", "/dev/sda"},
		{"btrfs", "device", "add", "/dev/sdc", "/mnt"},
		{"snapraid", "sync"},
		{"mkfs.xfs", "/dev/sda1"},
		{"wipefs", "-a", "/dev/sda"},
		{"rm", "-rf", "/"},
	}
	for _, c := range denied {
		if err := Allowed(c[0], c[1:]); err == nil {
			t.Errorf("%v must be refused", c)
		}
	}
}

// Destroying a pool (owner, 2026-12-06): exact shapes, by pool name,
// /dev/md/<name> and by-id paths only.
func TestAllowedWriteDestroy(t *testing.T) {
	ok := []string{
		"zpool destroy tank",
		"zpool labelclear -f /dev/disk/by-id/wwn-0x5000dec0de000021-part1",
		"mdadm --stop /dev/md/backup",
		"mdadm --stop /dev/md127",
		"mdadm --zero-superblock /dev/disk/by-id/wwn-0x5000dec0de000031-part1",
		"wipefs -a /dev/disk/by-id/wwn-0x5000dec0de000031",
		"umount /mnt/backup",
		"docker compose -p dozzle -f /NASPool/apps/dockge/stacks/dozzle/compose.yaml --profile * down --remove-orphans",
	}
	// New stack's check with the .env given (#134): only Packrat's own file
	for c, want := range map[string]bool{
		"docker compose -p jelly --project-directory /tank/apps/jelly --env-file /run/packrat/stack-check.env -f - config --format json": true,
		"docker compose -p jelly --project-directory /tank/apps/jelly --env-file /etc/shadow -f - config --format json":                  false,
		"docker compose -p jelly --project-directory /tank/apps/jelly -f - --env-file /run/packrat/stack-check.env config --format json": false,
	} {
		f := strings.Fields(c)
		if got := Allowed(f[0], f[1:]) == nil; got != want {
			t.Errorf("%q allowed = %v, want %v", c, got, want)
		}
	}
	bad := []string{
		"zpool destroy -f tank", "zpool destroy tank/data", "zpool destroy", "zpool destroy tank extra",
		"zpool labelclear /dev/disk/by-id/wwn-0x1-part1", "zpool labelclear -f /dev/sdb1", "zpool labelclear -f tank",
		"mdadm --stop /dev/sda", "mdadm --stop --scan", "mdadm --zero-superblock /dev/sdb1", "mdadm --zero-superblock /dev/md/backup",
		"umount /", "umount /home", "umount -l /mnt/backup",
		"docker compose -p dozzle -f /x/compose.yaml down -v", "docker compose -p dozzle down",
	}
	for _, c := range ok {
		f := strings.Fields(c)
		if err := AllowedWrite(f[0], f[1:]); err != nil {
			t.Errorf("%q refused: %v", c, err)
		}
	}
	for _, c := range bad {
		f := strings.Fields(c)
		if AllowedWrite(f[0], f[1:]) == nil {
			t.Errorf("%q allowed", c)
		}
	}
}

func TestAllowedWrite(t *testing.T) {
	ok := []string{
		"zpool import -d /dev/disk/by-id tank",
		"zpool import -d /dev/disk/by-id -f -o readonly=on tank archive",
		"zpool import -d /dev/disk/by-id 1234567890123456789 archive",
		"zpool upgrade tank",
		"mdadm --assemble /dev/md/fast --uuid=9c1e4f2a:7b30d1c8:52e6a0f1:3d8b9e47 /dev/disk/by-id/wwn-0x1-part1",
		"fsck -n /dev/md/fast",
		"mkdir -p /srv/fast",
		"mount -o ro /dev/md/fast /mnt/fast",
		"systemctl disable --now zfs-scrub-monthly@tank.timer",
		`systemctl disable --now btrfs-scrub@mnt-vault\x2d01.timer`, `systemctl enable --now btrfs-scrub@mnt-vault\x2d01.timer`,
		"systemctl daemon-reload",
		"dracut -f",
	}
	bad := []string{
		"zpool import -a", "zpool import tank", "zpool import -d /dev/disk/by-id 12ab archive", "zpool import -d /dev/disk/by-id -o altroot=/ tank",
		"zpool export tank", "zpool upgrade -a", "zfs destroy tank", "zfs destroy -R tank/x", "zfs destroy -r tank/x@snap",
		"mdadm --create /dev/md0", "mdadm --assemble --scan", "mdadm --assemble /dev/md/x --uuid=1 /dev/disk/by-id/wwn-0x1-part1",
		// a valid UUID, so only the members decide: never /dev/sdX or another device
		"mdadm --assemble /dev/md/fast --uuid=9c1e4f2a:7b30d1c8:52e6a0f1:3d8b9e47 /dev/sda1",
		"mdadm --assemble /dev/md/fast --uuid=9c1e4f2a:7b30d1c8:52e6a0f1:3d8b9e47 /dev/disk/by-id/wwn-0x1-part1 /dev/zero",
		"mdadm --assemble /dev/md/fast --uuid=9c1e4f2a:7b30d1c8:52e6a0f1:3d8b9e47 /dev/disk/by-id/../../sda1",
		"mdadm --zero-superblock /dev/sda1", "fsck -y /dev/md/fast", "fsck -n /dev/sda1",
		"mkdir -p /etc/x", "mkdir -p /srv/../etc", "mkdir -p /srv/",
		"mount /dev/sda1 /mnt/x", "mount /dev/md/fast /", "mount -o remount /dev/md/fast /mnt/x",
		"systemctl stop sshd", "systemctl disable --now sshd.service", `systemctl disable --now a\b.timer`, `systemctl disable --now a\x2.timer`, `systemctl disable --now a\x2d01.service`, "dracut", "wipefs -a /dev/sda", "rm -rf /",
	}
	for _, c := range ok {
		f := strings.Fields(c)
		if err := AllowedWrite(f[0], f[1:]); err != nil {
			t.Errorf("%q refused: %v", c, err)
		}
	}
	for _, c := range bad {
		f := strings.Fields(c)
		if AllowedWrite(f[0], f[1:]) == nil {
			t.Errorf("%q allowed", c)
		}
	}
	for _, p := range []string{"/etc/fstab", "/var/spool/cron/root", "/etc/cron.d/zfsutils", "/etc/packrat/backup/x.1"} {
		if AllowedFile(p) != nil {
			t.Errorf("file %s refused", p)
		}
	}
	for _, p := range []string{"/etc/passwd", "/etc/cron.d/../shadow", "/etc/packrat/users.toml", "/etc/cron.d/", "/etc/packrat/backup/a/b"} {
		if AllowedFile(p) == nil {
			t.Errorf("file %s allowed", p)
		}
	}
}

func TestProbeAndSnapRAIDShapes(t *testing.T) {
	const id = "/dev/disk/by-id/wwn-0x5000dec0de000001-part1"
	readOnlyOK := [][]string{
		{"mkdir", "-p", "/run/packrat/probe/sdb1"},
		{"mount", "-o", "ro,norecovery,nouuid", "-t", "xfs", id, "/run/packrat/probe/sdb1"},
		{"mount", "-o", "ro,noload", "-t", "ext4", id, "/run/packrat/probe/sdb1"},
		{"umount", "/run/packrat/probe/sdb1"},
		{"rmdir", "/run/packrat/probe/sdb1"},
	}
	for _, c := range readOnlyOK {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("%v should be allowed in read-only mode: %v", c, err)
		}
	}
	readOnlyDenied := [][]string{
		{"mount", "-o", "rw", "-t", "xfs", id, "/run/packrat/probe/sdb1"},
		{"mount", "-o", "ro", "-t", "xfs", id, "/run/packrat/probe/sdb1"},                            // XFS would replay its log
		{"mount", "-o", "ro,noload", "-t", "xfs", id, "/run/packrat/probe/sdb1"},                     // wrong option set for XFS
		{"mount", "-o", "ro,norecovery,nouuid", "-t", "xfs", "/dev/sdb1", "/run/packrat/probe/sdb1"}, // not by-id
		{"mount", "-o", "ro,norecovery,nouuid", "-t", "xfs", id, "/mnt/x"},
		{"mount", "-o", "ro,norecovery,nouuid", "-t", "xfs", id, "/run/packrat/probe/../../etc"},
		{"umount", "/mnt/media"},
		{"rmdir", "/run/packrat/probe"},
		{"mkdir", "-p", "/mnt/disks/d1"}, // only in managing mode
		{"snapraid", "diff"},
		{"zfs", "load-key", "tank/secure"},
	}
	for _, c := range readOnlyDenied {
		if err := Allowed(c[0], c[1:]); err == nil {
			t.Errorf("%v must not be allowed in read-only mode", c)
		}
	}
	writeOK := [][]string{
		{"mkdir", "-p", "/mnt/disks/d1"},
		{"mkdir", "-p", "/var/snapraid"},
		{"mount", "-t", "xfs", id, "/mnt/disks/d1"},
		{"mount", "-o", "ro", "-t", "ext4", id, "/mnt/parity/1"},
		{"mergerfs", "-o", "cache.files=off,category.create=epmfs,moveonenospc=true,minfreespace=20G,posix_acl=true,fsname=media", "/mnt/disks/d1:/mnt/disks/d2", "/mnt/media"},
		{"snapraid", "diff"},
		{"zfs", "load-key", "tank/secure"},
		{"zfs", "mount", "-R", "tank/secure/finance"},
	}
	for _, c := range writeOK {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v should be allowed in managing mode: %v", c, err)
		}
	}
	writeDenied := [][]string{
		{"mkdir", "-p", "/var/lib/other"},
		{"mount", "-t", "xfs", "/dev/sdb1", "/mnt/disks/d1"},
		{"mount", "-t", "btrfs", id, "/mnt/disks/d1"},
		{"mount", "-o", "remount,rw", "-t", "xfs", id, "/mnt/disks/d1"},
		{"mergerfs", "-o", "allow_other,category.create=epmfs", "/mnt/disks/d1", "/mnt/media"},
		{"mergerfs", "-o", "fsname=a;rm", "/mnt/disks/d1", "/mnt/media"},
		{"mergerfs", "-o", "fsname=media", "/mnt/disks/d1:/etc", "/mnt/media"},
		{"snapraid", "sync"},
		{"snapraid", "fix"},
		{"snapraid", "-c", "/tmp/x.conf", "diff"},
		{"zfs", "load-key", "-a"},
		{"zfs", "load-key", "-L", "file:///tmp/k", "tank"},
		{"zfs", "mount", "-a"},
		{"zfs", "unload-key", "tank/secure"},
		{"zfs", "destroy", "tank"},
	}
	for _, c := range writeDenied {
		if err := AllowedWrite(c[0], c[1:]); err == nil {
			t.Errorf("%v must not be allowed", c)
		}
	}
	if AllowedFile("/etc/snapraid.conf") != nil {
		t.Error("/etc/snapraid.conf should be writable on import")
	}
}

func TestMaintenanceShapes(t *testing.T) {
	const id = "/dev/disk/by-id/wwn-0x5000dec0de000001"
	unit := JobUnit(12, "sync")
	ok := [][]string{
		{"zpool", "scrub", "tank"}, {"zpool", "scrub", "-s", "tank"}, {"zpool", "trim", "tank"}, {"zpool", "trim", "-s", "tank"},
		{"smartctl", "-t", "short", id}, {"smartctl", "-t", "long", id}, {"smartctl", "-X", id}, {"smartctl", "-s", "standby,now", id},
		{"mount", "-o", "remount,rw", "/mnt/parity/1"},
		append([]string{"systemd-run"}, JobUnitArgs(unit, "Packrat job 12: snapraid sync · media", []string{"snapraid", "-c", "/etc/snapraid.conf", "sync"})...),
		append([]string{"systemd-run"}, JobUnitArgs(JobUnit(12, "scrub"), "Packrat job 12: snapraid scrub · media", []string{"snapraid", "-c", "/etc/snapraid.conf", "scrub", "-p", "8", "-o", "10"})...),
		{"systemctl", "stop", unit}, {"systemctl", "reset-failed", unit},
	}
	for _, c := range ok {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v should be allowed: %v", c, err)
		}
	}
	denied := [][]string{
		{"zpool", "scrub", "-p", "tank"}, {"zpool", "trim", "-d", "tank"},
		{"smartctl", "-t", "offline", id}, {"smartctl", "-t", "long", "/dev/sda"}, {"smartctl", "-s", "off", id}, {"smartctl", "-s", "standby,now", "/dev/sda"}, {"smartctl", "-s", "standby,now", id + "-part1"}, {"smartctl", "-s", "standby,60", id}, {"smartctl", "-s", "apm,1", id},
		{"mount", "-o", "remount,rw", "/"},
		append([]string{"systemd-run"}, JobUnitArgs(unit, "x", []string{"snapraid", "-c", "/etc/snapraid.conf", "fix"})...),
		append([]string{"systemd-run"}, JobUnitArgs(unit, "x", []string{"rm", "-rf", "/mnt"})...),
		append([]string{"systemd-run"}, JobUnitArgs(unit, "x", []string{"snapraid", "-c", "/tmp/evil.conf", "sync"})...),
		// only snapraid from PATH, never a program of that name elsewhere (#159)
		append([]string{"systemd-run"}, JobUnitArgs(unit, "x", []string{"/tmp/x/snapraid", "-c", "/etc/snapraid.conf", "sync"})...),
		append([]string{"systemd-run"}, JobUnitArgs(unit, "x", []string{"/usr/bin/snapraid", "-c", "/etc/snapraid.conf", "sync"})...),
		append([]string{"systemd-run"}, JobUnitArgs("other.service", "x", []string{"snapraid", "-c", "/etc/snapraid.conf", "sync"})...),
		{"systemd-run", "--unit=" + unit, "--description=x", "-p", "ExecStartPre=/bin/sh", "--quiet", "--", "snapraid", "-c", "/etc/snapraid.conf", "sync"},
		{"snapraid", "-c", "/etc/snapraid.conf", "scrub", "-p", "0", "-o", "10"},
		{"snapraid", "-c", "/etc/snapraid.conf", "touch"},
		{"systemctl", "stop", "sshd.service"},
	}
	for _, c := range denied {
		if err := AllowedWrite(c[0], c[1:]); err == nil {
			t.Errorf("%v must not be allowed", c)
		}
	}
	ro := [][]string{
		{"systemctl", "show", unit, "-p", "ActiveState,SubState,ExecMainStatus"},
		{"journalctl", "-u", unit, "-o", "cat", "--no-pager", "-n", "2000"},
		{"smartctl", "-c", "--json", id},
	}
	for _, c := range ro {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("%v should be allowed read-only: %v", c, err)
		}
	}
	if Allowed("journalctl", []string{"-u", "sshd.service"}) == nil || Allowed("systemctl", []string{"show", "sshd.service"}) == nil {
		t.Error("only job units may be read")
	}
	if AllowedSys("/sys/block/md127/md/sync_action", "check") != nil || AllowedSys("/sys/block/md127/md/sync_action", "repair") == nil ||
		AllowedSys("/sys/block/sda/queue/scheduler", "none") == nil {
		t.Error("sysfs: only check/idle on an md sync_action")
	}
	if AllowedSys("/sys/block/md127/md/dev-sdi1/state", "-want_replacement") != nil || AllowedSys("/sys/block/md127/md/dev-sdi1/state", "faulty") == nil ||
		AllowedSys("/sys/block/md127/md/dev-../state", "-want_replacement") == nil {
		t.Error("sysfs: a member's state only to keep it")
	}
}

func TestKernelGuardShapes(t *testing.T) {
	for _, c := range [][]string{{"grubby", "--default-kernel"}, {"modinfo", "-k", "6.12.0-264.22.1.el10_3.x86_64", "-F", "vermagic", "zfs"}, {"dkms", "status", "zfs"}} {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	for _, c := range [][]string{{"grubby", "--set-default", "/boot/vmlinuz-6.12.0-264.22.1.el10_3.x86_64"}, {"modinfo", "-k", "x", "-F", "vermagic", "../../etc/shadow"}, {"dkms", "remove", "zfs"}} {
		if Allowed(c[0], c[1:]) == nil {
			t.Errorf("%v must not be read-only", c)
		}
	}
	if AllowedWrite("grubby", []string{"--set-default", "/boot/vmlinuz-6.12.0-264.22.1.el10_3.x86_64"}) != nil {
		t.Error("grubby --set-default should be allowed in managing mode")
	}
	for _, c := range [][]string{{"--set-default", "/boot/../etc/passwd"}, {"--remove-kernel", "ALL"}, {"--update-kernel", "ALL", "--args", "init=/bin/sh"}, {"--set-default", "/tmp/vmlinuz-1"}} {
		if AllowedWrite("grubby", c) == nil {
			t.Errorf("grubby %v must not be allowed", c)
		}
	}
}

func TestDatasetShapes(t *testing.T) {
	ok := [][]string{
		{"zfs", "create", "-o", "compression=lz4", "-o", "recordsize=1M", "-o", "atime=off", "tank/photos/2026"},
		{"zfs", "create", "-V", "32G", "-o", "volblocksize=16K", "tank/vm-1"},
		{"zfs", "create", "-o", "encryption=on", "-o", "keyformat=passphrase", "-o", "keylocation=prompt", "tank/secure2"},
		{"zfs", "create", "-o", "encryption=on", "-o", "keyformat=raw", "-o", "keylocation=file:///etc/packrat/keys/tank_secure.key", "tank/secure3"},
		{"zfs", "set", "quota=2T", "atime=off", "tank/photos"},
		{"zfs", "set", "mountpoint=/srv/photos", "tank/photos"},
		{"zfs", "inherit", "recordsize", "tank/photos"},
		{"zfs", "rename", "tank/photos", "tank/pictures"},
		{"zfs", "destroy", "-r", "tank/photos/2025"},
	}
	for _, c := range ok {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	bad := [][]string{
		{"zfs", "create", "tank"},
		{"zfs", "create", "-o", "canmount=off", "tank/x"},
		{"zfs", "create", "-o", "mountpoint=/etc", "-o", "keylocation=file:///root/k", "tank/x"},
		{"zfs", "set", "encryption=off", "tank/x"},
		{"zfs", "set", "mountpoint=../x", "tank/x"},
		{"zfs", "set", "mountpoint=/etc", "tank/x"},
		{"zfs", "set", "mountpoint=/usr/local", "tank/x"},
		{"zfs", "create", "-o", "mountpoint=/boot", "tank/x"},
		{"zfs", "set", "quota=2T", "tank"},
		{"zfs", "inherit", "-r", "compression", "tank/x"},
		{"zfs", "rename", "tank/x", "other/x"},
		{"zfs", "rename", "tank/x@a", "tank/x@b"},
		{"zfs", "destroy", "-R", "tank/x"},
		{"zfs", "destroy", "-R", "tank/x@snap"},
		{"zfs", "destroy", "tank"},
	}
	for _, c := range bad {
		if AllowedWrite(c[0], c[1:]) == nil {
			t.Errorf("%v must not be allowed", c)
		}
	}
}

func TestAccountShapes(t *testing.T) {
	ok := [][]string{
		{"groupadd", "--gid", "1001", "sam"},
		{"useradd", "--uid", "1001", "--gid", "1001", "--comment", "Sam Smith", "--shell", "/usr/sbin/nologin", "--create-home", "--home-dir", "/home/sam", "sam"},
		{"useradd", "--uid", "2001", "--gid", "2001", "--shell", "/usr/sbin/nologin", "--no-create-home", "--home-dir", "/nonexistent", "jellyfin"},
		{"usermod", "--comment", "", "sam"},
		{"gpasswd", "--add", "sam", "family"},
		{"gpasswd", "--delete", "sam", "family"},
		{"smbpasswd", "-a", "-s", "sam"},
		{"smbpasswd", "-x", "sam"},
		{"userdel", "sam"},
		{"groupdel", "family"},
	}
	for _, c := range ok {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	bad := [][]string{
		{"userdel", "-r", "sam"},
		{"userdel", "root"},
		{"groupdel", "wheel"},
		{"gpasswd", "--add", "sam", "wheel"},
		{"gpasswd", "--add", "sam", "docker"},
		{"groupadd", "--gid", "0", "x"},
		{"groupadd", "--gid", "999", "x"},
		{"groupadd", "--gid", "65534", "x"},
		{"useradd", "--uid", "1001", "--gid", "1001", "--shell", "/bin/bash", "--create-home", "--home-dir", "/home/sam", "sam"},
		{"useradd", "--uid", "1001", "--gid", "1001", "--shell", "/usr/sbin/nologin", "--create-home", "--home-dir", "/etc", "sam"},
		{"useradd", "--uid", "1001", "--gid", "0", "--shell", "/usr/sbin/nologin", "--no-create-home", "--home-dir", "/nonexistent", "sam"},
		{"useradd", "--uid", "1001", "--gid", "1001", "--comment", "x:0:0", "--shell", "/usr/sbin/nologin", "--no-create-home", "--home-dir", "/nonexistent", "sam"},
		{"useradd", "--uid", "1001", "--gid", "1001", "--shell", "/usr/sbin/nologin", "--no-create-home", "--home-dir", "/nonexistent", "-o", "sam"},
		{"usermod", "--shell", "/bin/bash", "root"},
		{"usermod", "--comment", "a\nb", "sam"},
		{"smbpasswd", "-a", "sam"},
		{"smbpasswd", "-x", "root"},
		{"pdbedit", "-L"}, // read-only list, not a write
	}
	for _, c := range bad {
		if err := AllowedWrite(c[0], c[1:]); err == nil {
			t.Errorf("%v should be refused", c)
		}
	}
	if Allowed("pdbedit", []string{"-L"}) != nil || Allowed("pdbedit", []string{"-L", "-w"}) == nil || Allowed("useradd", []string{"x"}) == nil {
		t.Error("read-only: only pdbedit -L")
	}
}

func TestShareShapes(t *testing.T) {
	ok := [][]string{
		{"dnf", "install", "-y", "samba"},
		{"apt-get", "install", "-y", "nfs-kernel-server"},
		{"setsebool", "-P", "samba_export_all_rw", "on"},
		{"smbcontrol", "all", "reload-config"},
		{"exportfs", "-ra"},
		{"systemctl", "enable", "--now", "nfs-server"},
		{"setfacl", "-m", "g:family:rwx,d:g:family:rwx,u:kids:r-x,m::rwx,d:m::rwx,d:o::---", "/tank/family"},
		{"setfacl", "-x", "u:kids,d:u:kids", "/mnt/media/kids"},
		{"chmod", "2770", "/tank/family"},
		{"mkdir", "-p", "/tank/family/new"},
	}
	for _, c := range ok {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	bad := [][]string{
		{"dnf", "install", "-y", "nginx"},
		{"dnf", "remove", "-y", "samba"},
		{"setsebool", "-P", "selinuxuser_execmod", "on"},
		{"setsebool", "-P", "samba_export_all_rw", "off"},
		{"smbcontrol", "all", "shutdown"},
		{"exportfs", "-ua"},
		{"systemctl", "enable", "--now", "sshd"},
		{"setfacl", "-R", "-m", "u:kids:rwx", "/tank/x"},
		{"setfacl", "-b", "/tank/x"},
		{"setfacl", "-m", "u:root:rwx", "/tank/x"},
		{"setfacl", "-m", "u:kids:rwx", "/etc/shadow"},
		{"chmod", "2770", "/home"},
		{"chmod", "777", "/tank/x"},
		{"chmod", "2770", "/usr/local"},
		{"chmod", "2770", "/tank/../etc"},
		{"mkdir", "-p", "/etc/x"},
	}
	for _, c := range bad {
		if err := AllowedWrite(c[0], c[1:]); err == nil {
			t.Errorf("%v should be refused", c)
		}
	}
	for _, c := range [][]string{{"getenforce"}, {"getsebool", "samba_export_all_rw"}, {"testparm", "-s", "/etc/packrat/staging/smb.conf"}, {"systemctl", "is-active", "smb"}} {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("read-only %v: %v", c, err)
		}
	}
	if AllowedFile("/etc/samba/smb.conf") != nil || AllowedFile("/etc/exports") != nil || AllowedFile("/etc/samba/other.conf") == nil {
		t.Error("files")
	}
}

func TestSSHAndFirewallShapes(t *testing.T) {
	ok := [][]string{
		{"usermod", "--shell", "/bin/bash", "alex"},
		{"usermod", "--shell", "/usr/sbin/nologin", "alex"},
		{"systemctl", "reload", "sshd"},
		{"dnf", "install", "-y", "rsync-rrsync"},
		{"firewall-cmd", "--zone=public", "--add-service=samba"},
		{"firewall-cmd", "--permanent", "--zone=home", "--remove-service=nfs"},
		// the reverse proxy (Phase 10): http and https only
		{"firewall-cmd", "--zone=public", "--add-service=http"},
		{"firewall-cmd", "--permanent", "--zone=public", "--remove-service=https"},
	}
	for _, c := range ok {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	bad := [][]string{
		{"usermod", "--shell", "/bin/bash", "root"},
		{"usermod", "--shell", "/tmp/x", "alex"},
		{"usermod", "--shell", "/bin/../tmp/x", "alex"},
		{"systemctl", "restart", "sshd"},
		{"systemctl", "stop", "sshd"},
		// (turning firewalld on is allowed since Phase 10: TestFirewallOnShapes)
		{"systemctl", "enable", "--now", "firewall"},
		{"firewall-cmd", "--zone=public", "--add-rich-rule=rule family=\"ipv4\" source address=\"0.0.0.0/0\" service name=\"samba\" accept"},
		{"firewall-cmd", "--zone=public", "--add-rich-rule=rule family=\"ipv4\" source address=\"192.168.1.0/24\" port port=\"22\" protocol=\"tcp\" accept"},
		{"firewall-cmd", "--zone=public", "--add-rich-rule=rule family=\"ipv4\" source address=\"192.168.1.0/24\" service name=\"samba\" drop"},
		{"systemd-run", "--unit=packrat-firewall-rollback", "--on-active=60s", "--description=x", "rm", "-rf", "/", "x"},
		{"firewall-cmd", "--zone=public", "--add-service=ftp"},
		{"firewall-cmd", "--add-service=http"},  // a zone is always named
		{"firewall-cmd", "--add-service=samba"}, // a zone is always named
		{"firewall-cmd", "--zone=../x", "--add-service=samba"},
		{"firewall-cmd", "--zone=public", "--add-port=22/tcp"},
		{"firewall-cmd", "--panic-on"},
		{"firewall-cmd", "--set-default-zone=drop"},
		{"firewall-cmd", "--reload"},
	}
	for _, c := range bad {
		if AllowedWrite(c[0], c[1:]) == nil || Allowed(c[0], c[1:]) == nil {
			t.Errorf("%v should be refused", c)
		}
	}
	for _, c := range [][]string{{"sshd", "-t"}, {"firewall-cmd", "--state"}, {"firewall-cmd", "--list-services"}, {"firewall-cmd", "--permanent", "--zone=home", "--list-services"}, {"systemctl", "is-active", "sshd"}} {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	for p, want := range map[string]bool{SSHDropIn: true, "/etc/ssh/packrat/alex": true, "/etc/ssh/packrat/root": false,
		"/etc/ssh/packrat/../sshd_config": false, "/etc/ssh/sshd_config": false, "/etc/ssh/packrat/a/b": false} {
		if (AllowedFile(p) == nil) != want {
			t.Errorf("AllowedFile(%s) = %v, want %v", p, AllowedFile(p), want)
		}
	}
}

func TestSystemShapes(t *testing.T) {
	for _, c := range [][]string{
		{"hostnamectl", "set-hostname", "vault"},
		{"hostnamectl", "set-hostname", "vault-01.lan"},
		{"timedatectl", "set-timezone", "Europe/Berlin"},
		{"timedatectl", "set-timezone", "America/Argentina/Buenos_Aires"},
		{"timedatectl", "set-timezone", "UTC"},
		{"systemctl", "enable", "--now", "nfs-server"},
	} {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	for _, c := range [][]string{
		{"hostnamectl", "set-hostname", "Vault"},
		{"hostnamectl", "set-hostname", "-vault"},
		{"hostnamectl", "set-hostname", "vault", "--static"},
		{"hostnamectl", "set-hostname", "a b"},
		{"hostnamectl", "set-icon-name", "x"},
		{"timedatectl", "set-timezone", "../../etc/passwd"},
		{"timedatectl", "set-timezone", "/etc/passwd"},
		{"timedatectl", "set-time", "2020-01-01"},
		{"timedatectl", "set-ntp", "false"},
		{"ip", "link", "set", "eth0", "down"},
		{"ip", "-j", "addr", "flush", "dev", "eth0"},
	} {
		if AllowedWrite(c[0], c[1:]) == nil || Allowed(c[0], c[1:]) == nil {
			t.Errorf("%v should be refused", c)
		}
	}
	for _, c := range [][]string{{"hostnamectl", "hostname"}, {"timedatectl", "list-timezones"}, {"timedatectl", "show", "-p", "Timezone", "--value"},
		{"ip", "-j", "addr", "show"}, {"ip", "-j", "route", "show", "default"}} {
		if err := Allowed(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
}

// Turning the firewall on (Phase 10, owner 2026-12-11): exact shapes.
func TestFirewallOnShapes(t *testing.T) {
	good := [][]string{
		{"systemctl", "enable", "--now", "firewalld"},
		{"systemctl", "disable", "--now", "firewalld"},
		{"systemctl", "stop", "packrat-firewall-rollback.timer"},
		append([]string{"systemd-run"}, FirewallRollbackArgs(60)...),
		{"dnf", "install", "-y", "firewalld"},
		{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "firewalld"},
		{"firewall-cmd", "--zone=public", "--add-rich-rule=" + RichRule("192.168.1.0/24", "samba")},
		{"firewall-cmd", "--permanent", "--zone=public", "--remove-rich-rule=" + RichRule("fd00:1::/64", "nfs")},
		{"firewall-cmd", "--zone=public", "--add-port=8484/tcp"},
	}
	for _, c := range good {
		if err := AllowedWrite(c[0], c[1:]); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	for _, c := range [][]string{
		append([]string{"systemd-run"}, FirewallRollbackArgs(5)...),                                 // too short to confirm
		{"firewall-cmd", "--zone=public", "--add-rich-rule=" + RichRule("192.168.1.7/24", "samba")}, // an address, not a network
		{"firewall-cmd", "--zone=public", "--add-port=22/tcp"},
		{"dnf", "install", "-y", "firewalld", "nmap"},
	} {
		if AllowedWrite(c[0], c[1:]) == nil {
			t.Errorf("%v should be refused", c)
		}
	}
	if Allowed("firewall-cmd", []string{"--permanent", "--zone=public", "--list-rich-rules"}) != nil || Allowed("systemctl", []string{"is-active", "packrat-firewall-rollback.timer"}) != nil {
		t.Error("reading rich rules or the rollback timer is refused")
	}
	if n, s, ok := ParseRichRule(RichRule("10.8.0.0/24", "nfs")); !ok || n != "10.8.0.0/24" || s != "nfs" {
		t.Errorf("parse: %s %s %v", n, s, ok)
	}
}

// Phase 12: installing Docker adds every kernel's module packages, and
// only kernel ones by version.
func TestToolCommandKernelModules(t *testing.T) {
	for c, want := range map[string]bool{
		"dnf install -y kernel-modules-6.12.0-264.16.1.el10_3.x86_64":       true,
		"dnf install -y kernel-modules-extra-6.12.0-264.16.1.el10_3.x86_64": true,
		"dnf install -y kernel-modules-extra-;rm":                           false,
		"dnf install -y kernel-modules-extra":                               false,
	} {
		if got := toolCommand(strings.Fields(c)); got != want {
			t.Errorf("%s: %v", c, got)
		}
	}
}

// The kept versions of a stack's .env have passwords: told apart from the
// compose files', which anyone may read.
func TestStackEnvBackup(t *testing.T) {
	for p, want := range map[string]bool{
		"/etc/packrat/backup/stack-media-.env.20261205-100000":         true,
		"/etc/packrat/backup/stack-media-compose.yaml.20261205-100000": false,
		"/etc/packrat/backup/stack-media-.env.x/../../shadow":          false,
	} {
		if got := stackEnvBackup(p); got != want {
			t.Errorf("stackEnvBackup(%s) = %v", p, got)
		}
	}
}
