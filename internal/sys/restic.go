package sys

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// restic backup plans (owner decisions 2026-12-05: restic from EPEL,
// secrets root-only in /etc/packrat/secrets). Every restic command starts
//
//	restic -r <repository> --password-file <secret> --cache-dir <cache>
//
// and is one of: init and cat config (setting up), snapshots --json and
// check (reads), backup, forget and prune (in a job's unit). The secret is
// the repository's (Phase 13: plans share repositories), so the tag a
// backup or forget names is checked on its own: packrat-<plan>.

// ResticCache is restic's cache folder.
const ResticCache = "/var/cache/packrat/restic"

var (
	s3Repo = regexp.MustCompile(`^s3:https?://[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?/[a-z0-9][a-z0-9.-]{1,62}(/[A-Za-z0-9_./-]{0,200})?$`)
	b2Repo = regexp.MustCompile(`^b2:[A-Za-z0-9-]{6,50}(:[A-Za-z0-9_./-]{0,200})?$`)
	// rclone:remote:path (#115): a repository on one of Packrat's remotes
	rcloneRepo = regexp.MustCompile(`^rclone:[A-Za-z0-9][A-Za-z0-9_.-]{0,63}:[A-Za-z0-9_./-]{0,200}$`)
	// rest:http(s)://host[:port]/[path/] (owner, 2026-12-10): a restic REST
	// server; no login in the address (that's in the plan's env file)
	restRepo = regexp.MustCompile(`^rest:https?://[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?/([A-Za-z0-9_.-]{1,64}/){0,8}$`)
	resticTg = regexp.MustCompile(`^packrat-[a-z0-9][a-z0-9-]{0,30}$`)
	subset   = regexp.MustCompile(`^--read-data-subset=([0-9]{1,2}|100)%$`)
)

// ResticRepo reports whether r is a repository Packrat may use: a folder
// (inside a pool, or a mount point), s3:http(s)://host/bucket[/prefix],
// b2:bucket[:prefix], rclone:remote:path or rest:http(s)://host[:port]/path/.
func ResticRepo(r string) bool {
	if strings.HasPrefix(r, "/") {
		return r == path.Clean(r) && !strings.Contains(r, "..") && (ShareDir(r) || MountDir(r) || strings.HasPrefix(r, RecoveryMount+"/"))
	}
	return (s3Repo.MatchString(r) || b2Repo.MatchString(r) || rcloneRepo.MatchString(r) || restRepo.MatchString(r)) && !strings.Contains(r, "..")
}

// ResticPasswordFile and ResticEnvFile are a repository's secrets (a
// repository made from a plan before Phase 13 has the plan's name).
func ResticPasswordFile(name string) string { return SecretsDir + "/restic-" + name + ".password" }
func ResticEnvPath(name string) string      { return SecretsDir + "/restic-" + name + ".env" }

// ResticCACertPath is a REST server plan's certificate (owner, 2026-12-10).
func ResticCACertPath(name string) string { return SecretsDir + "/restic-" + name + ".cacert" }

// ResticEnvFile reports whether p is a restic plan's credentials file.
func ResticEnvFile(p string) bool {
	n, ok := strings.CutPrefix(p, SecretsDir+"/restic-")
	n, ok2 := strings.CutSuffix(n, ".env")
	return ok && ok2 && SyncName(n)
}

// LinkedRepo names the settings repository on a linked system, for its
// password file. No repository someone sets up has a dot in its name.
func LinkedRepo(system string) string { return linkedRepo + system }

const linkedRepo = "linked."

// LinkedRepoSystem is the system in such a name.
func LinkedRepoSystem(name string) (string, bool) {
	s, ok := strings.CutPrefix(name, linkedRepo)
	if !ok || !copiesSystem.MatchString(s) {
		return "", false
	}
	return s, true
}

// resticCommon checks the common start and returns the repository's name
// (its secret's) and what follows.
func resticCommon(args []string) (string, []string, bool) {
	if len(args) < 7 || args[0] != "-r" || !ResticRepo(args[1]) || args[2] != "--password-file" || args[4] != "--cache-dir" || args[5] != ResticCache {
		return "", nil, false
	}
	n, ok := strings.CutPrefix(args[3], SecretsDir+"/restic-")
	n, ok2 := strings.CutSuffix(n, ".password")
	if !ok || !ok2 {
		return "", nil, false
	}
	// a repository on a linked system: its own password and that system's
	// ssh, together or not at all
	system, linked := LinkedRepoSystem(n)
	if args[6] == "-o" && len(args) > 8 {
		to, ok := copiesResticOption(args[7])
		if !ok || args[1] != "rclone:"+to+":" || (linked && system != to) || (!linked && n != RecoveryName) {
			return "", nil, false
		}
		return n, args[8:], true
	}
	if linked || !SyncName(n) {
		return "", nil, false
	}
	return n, args[6:], true
}

func resticRead(args []string) bool {
	if len(args) == 1 && args[0] == "version" {
		return true
	}
	_, rest, ok := resticCommon(args)
	if !ok {
		return false
	}
	switch {
	case len(rest) == 2 && rest[0] == "cat" && rest[1] == "config":
		return true
	case len(rest) == 2 && rest[0] == "snapshots" && rest[1] == "--json": // a repository's restore points
		return true
	case len(rest) == 4 && rest[0] == "snapshots" && rest[1] == "--json" && rest[2] == "--tag" && resticTg.MatchString(rest[3]):
		return true
	// restore points (Phase 13, Q30: never a lock)
	case len(rest) == 3 && rest[0] == "snapshots" && rest[1] == "--json" && rest[2] == "--no-lock":
		return true
	case len(rest) == 5 && rest[0] == "ls" && rest[1] == "--json" && rest[2] == "--no-lock" && ResticSnapshotID(rest[3]) && ResticPath(rest[4]):
		return true
	case len(rest) == 6 && rest[0] == "ls" && rest[1] == "--json" && rest[2] == "--no-lock" && rest[3] == "--recursive" && ResticSnapshotID(rest[4]) && ResticPath(rest[5]):
		return true
	case len(rest) == 4 && rest[0] == "dump" && rest[1] == "--no-lock" && ResticSnapshotID(rest[2]) && ResticPath(rest[3]):
		return true
	case len(rest) == 6 && rest[0] == "dump" && rest[1] == "--no-lock" && rest[2] == "--archive" && rest[3] == "zip" && rest[5] == "/":
		id, p, ok := strings.Cut(rest[4], ":")
		return ok && ResticSnapshotID(id) && ResticPath(p)
	// a repository's locks (Phase 14): never a lock of its own
	case len(rest) == 3 && rest[0] == "list" && rest[1] == "locks" && rest[2] == "--no-lock":
		return true
	case len(rest) == 4 && rest[0] == "cat" && rest[1] == "lock" && lockID.MatchString(rest[2]) && rest[3] == "--no-lock":
		return true
	case len(rest) >= 6 && len(rest) <= 3+2*12+1 && rest[0] == "find" && rest[1] == "--json" && rest[2] == "--no-lock" && ResticPath(rest[len(rest)-1]):
		kv := rest[3 : len(rest)-1]
		if len(kv)%2 != 0 {
			return false
		}
		for i := 0; i < len(kv); i += 2 {
			if kv[i] != "--snapshot" || !ResticSnapshotID(kv[i+1]) {
				return false
			}
		}
		return true
	}
	return false
}

var (
	lockID   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	snapID   = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
	pathCtrl = regexp.MustCompile(`[\x00-\x1f]`)
)

// ResticSnapshotID is a snapshot ID as restic prints it (short or whole).
func ResticSnapshotID(s string) bool { return snapID.MatchString(s) }

// ResticPath is an absolute, clean path in a snapshot (no control
// characters, never ".." or a flag).
func ResticPath(p string) bool {
	return strings.HasPrefix(p, "/") && p == path.Clean(p) && !pathCtrl.MatchString(p) && len(p) < 4096
}

func resticWrite(args []string) bool {
	_, rest, ok := resticCommon(args)
	return ok && len(rest) == 1 && rest[0] == "init"
}

// BackupSource is a folder (or file) restic may back up: in a pool, on a
// single disk, or a stack's own outside those (Phase 18 part 3): /opt/stacks,
// a home folder, a Docker volume. Never the system's own folders, or
// Packrat's state.
func BackupSource(p string) bool { return ShareDir(p) || MountDir(p) || appFolder(p) }

func appFolder(p string) bool {
	if !ResticPath(p) || strings.Count(p, "/") < 2 || within(p, "/var/lib/packrat") || within(p, "/var/cache") || within(p, "/var/log") || within(p, "/var/run") || within(p, "/var/tmp") {
		return false
	}
	top, _, _ := strings.Cut(p[1:], "/")
	switch top {
	case "opt", "srv", "home", "root", "var":
		return true
	}
	return false
}

var bindPath = regexp.MustCompile(`^/[A-Za-z0-9_./@+,=-]{1,1000}$`)

// BackupBind: a restic unit may see src in dir's place, read-only: dir's
// snapshot, taken for the run, or dir itself.
func BackupBind(src, dir string) bool {
	if !bindPath.MatchString(src) || !bindPath.MatchString(dir) || src != path.Clean(src) || !BackupSource(dir) {
		return false
	}
	return src == dir || backupSnap.MatchString(src)
}

// a run's own snapshots: packrat-restic-job<id>-<date>-<time>
var backupSnap = regexp.MustCompile(`^/.*/(\.zfs/snapshot|\.snapshots/packrat-backup)/packrat-restic-job[0-9]{1,12}-[0-9]{8}-[0-9]{4}b?[^/]*(/.*)?$`)

func bindProp(p string) bool {
	v, ok := strings.CutPrefix(p, "BindReadOnlyPaths=")
	src, dir, ok2 := strings.Cut(v, ":")
	return ok && ok2 && BackupBind(src, dir)
}

// ResticJob checks the restic commands a job runs in its unit:
//
//	backup --json --tag packrat-<plan> --host <name> [--exclude-caches] [--exclude=…]… <source>…
//	forget --tag packrat-<plan> --host <name> --keep-<kind> <n>…
//	(both also for the settings backup: settingsbackup.go)
//	prune
//	check [--read-data-subset=N% | --read-data]
//	unlock (stale locks only, never --remove-all: Phase 14, Q32)
//
// forget never prunes (Phase 13): a repository several plans share is
// pruned once, on its own.
func ResticJob(args []string) bool {
	_, rest, ok := resticCommon(args)
	if !ok || len(rest) == 0 {
		return false
	}
	switch rest[0] {
	case "backup":
		if settingsBackup(rest[1:]) {
			return true
		}
		if len(rest) < 7 || rest[1] != "--json" || rest[2] != "--tag" || !resticTg.MatchString(rest[3]) || rest[4] != "--host" || !HostTag(rest[5]) {
			return false
		}
		i := 6
		if rest[i] == "--exclude-caches" {
			i++
		}
		for i < len(rest) && excludeFlag.MatchString(rest[i]) {
			i++
		}
		if i == len(rest) {
			return false
		}
		for _, src := range rest[i:] {
			if !BackupSource(src) {
				return false
			}
		}
		return true
	case "prune":
		return len(rest) == 1
	case "forget":
		var kv []string
		switch {
		// this NAS's settings backups only: another one may keep its own in
		// the same repository (Phase 18)
		case len(rest) > 7 && rest[1] == "--tag" && rest[2] == SettingsTag && rest[3] == "--host" && HostTag(rest[4]) && rest[5] == "--group-by" && rest[6] == "host":
			kv = rest[7:]
		// never without the host: another NAS may have a plan of the same
		// name in the repository (#406)
		case len(rest) > 5 && rest[1] == "--tag" && resticTg.MatchString(rest[2]) && rest[3] == "--host" && HostTag(rest[4]):
			kv = rest[5:]
		default:
			return false
		}
		if len(kv) == 0 || len(kv)%2 != 0 {
			return false
		}
		for i := 0; i < len(kv); i += 2 {
			switch kv[i] {
			case "--keep-last", "--keep-hourly", "--keep-daily", "--keep-weekly", "--keep-monthly", "--keep-yearly":
			default:
				return false
			}
			if n, err := strconv.Atoi(kv[i+1]); err != nil || n < 1 || n > 10000 {
				return false
			}
		}
		return true
	case "check":
		return len(rest) == 1 || (len(rest) == 2 && (subset.MatchString(rest[1]) || rest[1] == "--read-data"))
	case "unlock":
		return len(rest) == 1
	case "restore": // restore <id> --target <staging folder> --exclude-xattr security.selinux --include <path>… (Phase 13)
		if len(rest) < 8 || !ResticSnapshotID(rest[1]) || rest[2] != "--target" || !IsRestoreStage(rest[3]) || rest[4] != "--exclude-xattr" || rest[5] != "security.selinux" {
			return false
		}
		inc := rest[6:]
		if len(inc)%2 != 0 || len(inc) > 2*200 {
			return false
		}
		for i := 0; i < len(inc); i += 2 {
			if inc[i] != "--include" || !ResticPath(inc[i+1]) || inc[i+1] == "/" {
				return false
			}
		}
		return true
	}
	return false
}
