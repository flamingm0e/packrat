package sys

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Borg backup plans (Phase 24 part 4). Every borg command is
//
//	borg --log-json (--bypass-lock | --lock-wait <s>) <command> …
//
// with its settings in the environment, from the repository's env file:
// where its password is, Packrat's SSH key, and Borg's own folders. Nothing
// in that file is secret, and a file that says anything else isn't used.
// Commands: list (reads, which never take a lock), init, and in a job's unit
// create, prune, compact, check and extract.

// Borg's own folders. What it knows about each repository must last; the
// cache can be made again.
const (
	BorgBase  = "/var/lib/packrat/borg"
	BorgCache = "/var/cache/packrat/borg"
)

// BorgPasswordFile, BorgEnvPath: a repository's files in SecretsDir.
func BorgPasswordFile(name string) string { return SecretsDir + "/borg-" + name + ".password" }
func BorgEnvPath(name string) string      { return SecretsDir + "/borg-" + name + ".env" }

// borgRSH is how Borg reaches another machine. It adds the port, user and
// host itself.
const borgRSH = "ssh -i " + SyncKey + " -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=" + SyncKnownHosts +
	" -o ConnectTimeout=15 -o ServerAliveInterval=30 -o ServerAliveCountMax=4"

// borgVars is a repository's environment. BORG_EXIT_CODES=modern tells
// what went wrong apart. A repository whose address was changed here is the
// same one to Borg; an unencrypted one it doesn't know is still refused.
func borgVars(name string) []string {
	return []string{
		"BORG_PASSCOMMAND=cat " + BorgPasswordFile(name),
		"BORG_RSH=" + borgRSH,
		"BORG_BASE_DIR=" + BorgBase,
		"BORG_CACHE_DIR=" + BorgCache,
		"BORG_EXIT_CODES=modern",
		"BORG_RELOCATED_REPO_ACCESS_IS_OK=yes",
		"LC_ALL=C.UTF-8",
	}
}

// BorgEnv is a repository's env file, for systemd and for a shell.
func BorgEnv(name string) string {
	s := "# Borg settings, written by packratd\n"
	for _, v := range borgVars(name) {
		k, x, _ := strings.Cut(v, "=")
		s += k + `="` + x + "\"\n"
	}
	return s
}

// borgEnvName is the repository of a Borg env file.
func borgEnvName(p string) (string, bool) {
	n, ok := strings.CutPrefix(p, SecretsDir+"/borg-")
	n, ok2 := strings.CutSuffix(n, ".env")
	return n, ok && ok2 && SyncName(n)
}

var (
	borgSSH = regexp.MustCompile(`^ssh://([a-z_][a-z0-9_.-]{0,31})@([A-Za-z0-9][A-Za-z0-9.-]{0,252}):([0-9]{1,5})/((\.|~)/)?[A-Za-z0-9_][A-Za-z0-9_./-]{0,200}$`)
	// a plan's archives: packrat-<plan>.<host>.<date>-<time>. A plan's name
	// has no dot, and the pattern below ends in the digits, so no plan's
	// pattern matches the archives of one with a similar name.
	borgArchive = regexp.MustCompile(`^packrat-([a-z0-9][a-z0-9-]{0,30})\.([A-Za-z0-9][A-Za-z0-9._-]{0,252})\.[0-9]{8}-[0-9]{6}(\.checkpoint(\.[0-9]+)?)?$`)
	borgLock    = regexp.MustCompile(`^[0-9]{1,4}$`)
	borgExclude = regexp.MustCompile(`^--exclude=sh:[^\n\x00]{1,220}$`)
	borgFolder  = regexp.MustCompile(`^re:\^[^\n\x00]+\$$`)
)

// BorgRepo reports whether r is a repository Packrat may use with Borg: a
// folder, or ssh://user@host:port/path (/./path and /~/path start at the
// user's home).
func BorgRepo(r string) bool {
	if strings.HasPrefix(r, "/") {
		return ResticRepo(r) && !strings.HasPrefix(r, RecoveryMount+"/")
	}
	m := borgSSH.FindStringSubmatch(r)
	if m == nil || strings.Contains(r, "..") || strings.Contains(r[6:], "//") {
		return false
	}
	n, err := strconv.Atoi(m[3])
	return err == nil && n > 0 && n < 65536
}

const (
	borgNow    = "{now:%Y%m%d-%H%M%S}" // Borg fills it in
	borgDigits = "[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9][0-9][0-9]"
)

// BorgNew names a plan's next archive, and BorgOwn matches the archives it
// has, with the unfinished ones Borg saves of a long backup.
func BorgNew(plan, host string) string { return "packrat-" + plan + "." + host + "." + borgNow }
func BorgOwn(plan, host string) string {
	return "packrat-" + plan + "." + host + "." + borgDigits + "*"
}

// BorgArchivePlan reads the plan and host from an archive's name. part: it's
// an unfinished one.
func BorgArchivePlan(name string) (plan, host string, part bool) {
	m := borgArchive.FindStringSubmatch(name)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], m[3] != ""
}

// BorgArchiveName: an archive Packrat may name in a command. Borg fills in
// what's in braces, so a name with those can't be given.
func BorgArchiveName(s string) bool {
	return s != "" && len(s) <= 1000 && !strings.ContainsAny(s, "{}/\n\x00") && !pathCtrl.MatchString(s)
}

func borgAt(s string) bool {
	repo, name, ok := strings.Cut(s, "::")
	return ok && BorgRepo(repo) && BorgArchiveName(name)
}

// borgCommon checks the common start. read: it takes no lock.
func borgCommon(args []string) (rest []string, read, ok bool) {
	switch {
	case len(args) > 2 && args[0] == "--log-json" && args[1] == "--bypass-lock":
		return args[2:], true, true
	case len(args) > 3 && args[0] == "--log-json" && args[1] == "--lock-wait" && borgLock.MatchString(args[2]):
		return args[3:], false, true
	}
	return nil, false, false
}

// BorgListFormat adds what a list of archives doesn't have by itself.
const BorgListFormat = "{hostname}{command_line}"

func borgRead(args []string) bool {
	if len(args) == 1 && args[0] == "--version" {
		return true
	}
	rest, read, ok := borgCommon(args)
	if !ok || !read || len(rest) == 0 {
		return false
	}
	switch rest[0] {
	case "list":
		switch {
		case len(rest) == 5 && slices.Equal(rest[1:4], []string{"--json", "--format", BorgListFormat}):
			return BorgRepo(rest[4])
		case len(rest) == 3 && rest[1] == "--json-lines":
			return borgAt(rest[2])
		case len(rest) == 4 && rest[1] == "--json-lines":
			return borgAt(rest[2]) && (borgFolder.MatchString(rest[3]) || borgPath(rest[3]))
		case len(rest) > 4 && len(rest) <= 103 && rest[1] == "--json-lines": // these files
			return borgAt(rest[2]) && !slices.ContainsFunc(rest[3:], func(p string) bool { return !strings.HasPrefix(p, "pf:") || !borgPath(p) })
		}
	case "extract": // one file, to stdout
		return len(rest) == 4 && rest[1] == "--stdout" && borgAt(rest[2]) && strings.HasPrefix(rest[3], "pf:") && borgPath(rest[3])
	case "export-tar": // a folder, to stdout
		return len(rest) == 5 && strings.HasPrefix(rest[1], "--strip-components=") && borgLock.MatchString(strings.TrimPrefix(rest[1], "--strip-components=")) &&
			borgAt(rest[2]) && rest[3] == "-" && strings.HasPrefix(rest[4], "pp:") && borgPath(rest[4])
	}
	return false
}

// borgPath: pf:<path> (that path) or pp:<path> (with what's in it), as
// archives have it, without the first /.
func borgPath(s string) bool {
	p, ok := strings.CutPrefix(s, "pf:")
	if !ok {
		p, ok = strings.CutPrefix(s, "pp:")
	}
	return ok && p != "" && ResticPath("/"+p)
}

// borgWrite: init, for a repository that isn't there yet.
func borgWrite(args []string) bool {
	rest, read, ok := borgCommon(args)
	return ok && !read && len(rest) == 5 && slices.Equal(rest[:4], []string{"init", "-e", "repokey-blake2", "--make-parent-dirs"}) && BorgRepo(rest[4])
}

// borgExtract runs in a restore's staging folder only: a job's (borgUnit),
// or a test restore's (Host.StreamIn).
func borgExtract(rest []string) bool {
	if len(rest) < 3 || len(rest) > 2+300 || rest[0] != "extract" || !borgAt(rest[1]) {
		return false
	}
	return !slices.ContainsFunc(rest[2:], func(p string) bool { return !borgPath(p) })
}

// BorgJob checks the borg commands a job runs in its unit:
//
//	create --json --exclude-caches --keep-exclude-tags --compression=auto,zstd [--exclude=sh:…]… <repo>::packrat-<plan>.<host>.{now} <source>…
//	prune --list --glob-archives <the plan's own> --keep-<kind> <n>… <repo>
//	compact <repo>
//	check --repository-only --max-duration=<s> <repo> | check --verify-data <repo>
//	extract <repo>::<archive> <path>…   (in a restore's staging folder)
func BorgJob(args []string) bool {
	rest, read, ok := borgCommon(args)
	if !ok || read || len(rest) < 2 {
		return false
	}
	last := rest[len(rest)-1]
	switch rest[0] {
	case "create":
		if len(rest) < 7 || !slices.Equal(rest[1:5], []string{"--json", "--exclude-caches", "--keep-exclude-tags", "--compression=auto,zstd"}) {
			return false
		}
		i := 5
		for i < len(rest) && borgExclude.MatchString(rest[i]) {
			i++
		}
		if i+1 >= len(rest) {
			return false
		}
		repo, name, ok := strings.Cut(rest[i], "::")
		stem, ok2 := strings.CutSuffix(name, "."+borgNow)
		if !ok || !ok2 || !BorgRepo(repo) || !borgOwner(stem) {
			return false
		}
		return !slices.ContainsFunc(rest[i+1:], func(s string) bool { return !BackupSource(s) })
	case "prune":
		if len(rest) < 7 || len(rest)%2 != 1 || rest[1] != "--list" || rest[2] != "--glob-archives" || !BorgRepo(last) {
			return false
		}
		if stem, ok := strings.CutSuffix(rest[3], "."+borgDigits+"*"); !ok || !borgOwner(stem) {
			return false
		}
		return keepArgs(rest[4 : len(rest)-1])
	case "compact":
		return len(rest) == 2 && BorgRepo(last)
	case "check":
		return BorgRepo(last) && ((len(rest) == 4 && rest[1] == "--repository-only" && strings.HasPrefix(rest[2], "--max-duration=") && borgLock.MatchString(strings.TrimPrefix(rest[2], "--max-duration="))) ||
			(len(rest) == 3 && rest[1] == "--verify-data"))
	case "extract":
		return borgExtract(rest)
	}
	return false
}

// borgOwner is packrat-<plan>.<host>.
func borgOwner(s string) bool {
	plan, host, _ := BorgArchivePlan(s + ".20060102-150405")
	return plan != "" && HostTag(host)
}

// keepArgs is a retention: --keep-<kind> <n>…, at least one.
func keepArgs(kv []string) bool {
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
}

// JobUnitArgsIn is JobUnitArgsEnv for a command that writes where it runs
// (borg extract): in a restore's staging folder.
func JobUnitArgsIn(unit, desc, envFile, stage string, cmd []string) []string {
	a := JobUnitArgsEnv(unit, desc, envFile, cmd)
	return append([]string{a[0], a[1], "-p", "WorkingDirectory=" + stage}, a[2:]...)
}

func stageProp(p string) bool {
	d, ok := strings.CutPrefix(p, "WorkingDirectory=")
	return ok && IsRestoreStage(d)
}

// borgUnit is a job's borg step. extract runs in a staging folder, and
// nothing else does.
func borgUnit(args []string) bool {
	inner, ok := jobUnit(args)
	if !ok || inner[0] != "borg" || !BorgJob(inner[1:]) {
		return false
	}
	in := slices.ContainsFunc(args[:len(args)-len(inner)], stageProp)
	rest, _, _ := borgCommon(inner[1:])
	return in == (rest[0] == "extract")
}

// RelabelStage gives everything in a staging folder the folder's own SELinux
// label. Borg puts back the label a file had where it was backed up, and on
// another pool Samba might not be allowed to read that. Without SELinux
// there's nothing to do.
func (h Host) RelabelStage(stage string) error {
	if h.ReadOnly == nil || h.ReadOnly() || !IsRestoreStage(stage) {
		return &ErrNotAllowed{Cmd: "relabel " + stage}
	}
	return relabel(stage)
}

func relabel(stage string) error {
	const attr = "security.selinux"
	if _, err := os.Stat("/sys/fs/selinux/enforce"); err != nil {
		return nil
	}
	buf := make([]byte, 1024)
	n, err := unix.Lgetxattr(stage, attr, buf)
	if err != nil || n == 0 {
		return nil // a filesystem without labels
	}
	label := buf[:n]
	var bad error
	err = filepath.WalkDir(stage, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := unix.Lsetxattr(p, attr, label, 0); err != nil && !errors.Is(err, unix.ENOTSUP) && bad == nil {
			bad = &fs.PathError{Op: "relabel", Path: strings.TrimPrefix(p, path.Clean(stage)), Err: err}
		}
		return nil
	})
	return errors.Join(err, bad)
}
