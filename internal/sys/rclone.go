package sys

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// rclone (#115, owner 2026-12-06). Packrat keeps the remotes in its own
// root-only config file and passes it to every rclone command. Secrets
// never go on a command line: Packrat writes the config itself, and
// obscures passwords with `rclone obscure -` reading stdin.

// RcloneConfig is Packrat's rclone config (0600, root only).
const RcloneConfig = SecretsDir + "/rclone.conf"

var rcloneRemoteName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// RcloneRemoteName is a remote's name as Packrat allows it.
func RcloneRemoteName(s string) bool { return rcloneRemoteName.MatchString(s) }

// rcloneTarget is "remote:" or "remote:path" with a clean relative path.
func rcloneTarget(s string) bool {
	name, p, ok := strings.Cut(s, ":")
	if !ok || !RcloneRemoteName(name) || strings.ContainsAny(p, "\x00\n") {
		return false
	}
	return !slices.Contains(strings.Split(p, "/"), "..")
}

// rcloneInside is a target with a path: never the remote's top, so a
// write (purge, deletefile …) can't empty a whole remote.
func rcloneInside(s string) bool {
	_, p, _ := strings.Cut(s, ":")
	return rcloneTarget(s) && strings.Trim(p, "/") != ""
}

// rcloneRead: the backends and their options; obscuring a password from
// stdin; testing a remote (listing its top folders).
func rcloneRead(args []string) bool {
	switch {
	case slices.Equal(args, []string{"config", "providers"}), slices.Equal(args, []string{"obscure", "-"}), slices.Equal(args, []string{"version"}):
		return true
	case rcloneFiles(args, false):
		return true
	case len(args) == 14 && args[0] == "lsd" && rcloneTarget(args[1]) && slices.Equal(args[2:], []string{"--config", RcloneConfig, "--max-depth", "1", "--contimeout", "15s", "--timeout", "30s", "--retries", "1", "--low-level-retries", "1"}):
		return true
	}
	return false
}

// rcloneFiles: the file operations Files runs on a remote, each ending in
// Packrat's config. Reads list and download; writes upload, new folder,
// rename/move, delete.
func rcloneFiles(args []string, write bool) bool {
	n := len(args)
	if n < 4 || args[n-2] != "--config" || args[n-1] != RcloneConfig {
		return false
	}
	a := args[:n-2]
	if !write {
		switch {
		case len(a) == 4 && a[0] == "lsjson" && rcloneTarget(a[1]) && a[2] == "--max-depth" && a[3] == "1":
			return true
		case len(a) == 4 && a[0] == "lsjson" && rcloneTarget(a[1]) && a[2] == "-R" && a[3] == "--files-only":
			return true
		case len(a) == 2 && a[0] == "cat" && rcloneTarget(a[1]):
			return true
		case len(a) == 6 && a[0] == "cat" && rcloneTarget(a[1]) && a[2] == "--offset" && rcloneBytes(a[3]) && a[4] == "--count" && rcloneBytes(a[5]):
			return true // part of a file: a video that's played
		}
		return false
	}
	switch {
	case len(a) == 2 && slices.Contains([]string{"rcat", "mkdir", "deletefile", "purge"}, a[0]) && rcloneInside(a[1]):
		return true
	case len(a) == 3 && a[0] == "moveto" && rcloneInside(a[1]) && rcloneInside(a[2]):
		return true
	case len(a) == 4 && a[0] == "moveto" && a[1] == "--ignore-existing" && rcloneInside(a[2]) && rcloneInside(a[3]):
		return true // an upload taking its name only if it's free (#177)
	}
	return false
}

func rcloneBytes(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n >= 0 && strconv.FormatInt(n, 10) == s
}

// RcloneCopySuffix ends every copy Packrat runs: its config, and a
// progress line every 10 seconds for the job's log.
// -v logs each file copied or deleted; the one-line stats every 30 s are
// the progress the job log shows while it runs (owner 2026-12-06).
var RcloneCopySuffix = []string{"--config", RcloneConfig, "-v", "--stats", "30s", "--stats-one-line", "--stats-log-level", "NOTICE"}

// rcloneEnd is a copy's source or destination: a remote target, or a
// folder or file on a pool (absolute, clean, not a system folder).
func rcloneEnd(s string) bool {
	if strings.HasPrefix(s, "/") {
		return copyLocal(s)
	}
	return rcloneTarget(s)
}

// copyLocal is a file or folder on a pool for Copy to…: absolute and
// clean, under a folder that isn't a system one, with any name a share can
// hold, spaces and accents included (#269: ShareDir's character list
// refused them). rclone gets it as its own argument, never through a
// shell; control characters and invalid UTF-8 are still refused.
func copyLocal(p string) bool {
	if p != path.Clean(p) || !utf8.ValidString(p) || strings.ContainsAny(p, "\x00\n\r\t") {
		return false
	}
	parts := strings.Split(p[1:], "/")
	if len(parts) < 2 {
		return false
	}
	for _, c := range parts {
		if c == "" || c == "." || c == ".." {
			return false
		}
	}
	return !systemDirs[parts[0]]
}

// RcloneCopyCommand reports a job step "rclone copy SRC DST …" (Files'
// Copy to…, between a share and a remote): it copies and never deletes.
func RcloneCopyCommand(c []string) bool {
	if len(c) != 4+len(RcloneCopySuffix) || c[0] != "rclone" || c[1] != "copy" || !rcloneEnd(c[2]) || !rcloneEnd(c[3]) {
		return false
	}
	if strings.HasPrefix(c[2], "/") && strings.HasPrefix(c[3], "/") {
		return false // pool to pool isn't rclone's job
	}
	return slices.Equal(c[4:], RcloneCopySuffix)
}

// RcloneUnitPath is the systemd unit that mounts a remote.
func RcloneUnitPath(remote string) string {
	return "/etc/systemd/system/packrat-rclone-" + remote + ".service"
}

// rcloneUnit reports a mount unit's name or path, for a valid remote name.
func rcloneUnit(s string) bool {
	n, ok := strings.CutPrefix(path.Base(s), "packrat-rclone-")
	n, ok2 := strings.CutSuffix(n, ".service")
	return ok && ok2 && RcloneRemoteName(n) && (s == path.Base(s) || s == RcloneUnitPath(n))
}

// rcloneJobFlags are the plain switches an rclone sync job may carry
// (package syncs keeps the same list).
var rcloneJobFlags = map[string]bool{"--checksum": true, "--fast-list": true, "--size-only": true, "--update": true, "--ignore-existing": true,
	"--track-renames": true, "--create-empty-src-dirs": true, "--no-update-modtime": true, "--ignore-size": true, "--copy-links": true, "--skip-links": true}

var (
	reRcloneBW = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,2})?[KMG]?$`)
	reNumber   = regexp.MustCompile(`^[0-9]{1,7}$`)
)

// RcloneJobArgs checks an rclone sync job's command after "rclone":
// MODE FROM TO [--dry-run|--resync] <copy suffix> [--max-delete N]
// [--bwlimit X] --transfers N [--exclude P]… [known flags]…
func RcloneJobArgs(a []string) bool {
	if len(a) < 3 || (a[0] != "copy" && a[0] != "sync" && a[0] != "bisync") || !rcloneEnd(a[1]) || !rcloneEnd(a[2]) {
		return false
	}
	if strings.HasPrefix(a[1], "/") && strings.HasPrefix(a[2], "/") {
		return false
	}
	rest := a[3:]
	if len(rest) > 0 && ((rest[0] == "--dry-run" && a[0] == "sync") || (rest[0] == "--resync" && a[0] == "bisync")) {
		rest = rest[1:]
	}
	if len(rest) < len(RcloneCopySuffix) || !slices.Equal(rest[:len(RcloneCopySuffix)], RcloneCopySuffix) {
		return false
	}
	rest = rest[len(RcloneCopySuffix):]
	for i := 0; i < len(rest); i++ {
		f := rest[i]
		switch {
		case rcloneJobFlags[f]:
		case i+1 < len(rest) && f == "--max-delete" && a[0] == "sync" && reNumber.MatchString(rest[i+1]):
			i++
		case i+1 < len(rest) && f == "--bwlimit" && reRcloneBW.MatchString(rest[i+1]):
			i++
		case i+1 < len(rest) && f == "--transfers" && reNumber.MatchString(rest[i+1]):
			i++
		case i+1 < len(rest) && f == "--exclude" && !strings.ContainsAny(rest[i+1], "\x00\n\r") && !strings.HasPrefix(rest[i+1], "-"):
			i++
		default:
			return false
		}
	}
	return true
}
