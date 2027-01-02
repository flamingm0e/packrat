package sys

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// rsync sync jobs (owner decisions 2026-12-05): push or pull over SSH with
// Packrat's own key and known_hosts, or to an rsync daemon; pull jobs may
// keep versions (dated folders hard-linked with --link-dest).

// SyncKey is the private key sync jobs use; its .pub is shown to add on
// the other machine.
const SyncKey = KeysDir + "/sync_ed25519"

// SyncKnownHosts holds the host keys people trusted for sync jobs.
const SyncKnownHosts = "/etc/packrat/known_hosts"

// SecretsDir holds passwords and credentials (root only, 0600 files).
const SecretsDir = "/etc/packrat/secrets"

var (
	syncHost    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,252}[A-Za-z0-9])?$`)
	syncUser    = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}$`)
	syncPath    = regexp.MustCompile(`^[A-Za-z0-9_./~+@-]{0,1000}$`)
	syncModule  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	syncName    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	versionDir  = regexp.MustCompile(`^[0-9]{8}-[0-9]{4}b?(\.incomplete)?$`)
	sshCmd      = regexp.MustCompile(`^ssh -i ` + regexp.QuoteMeta(SyncKey) + ` -p ([0-9]{1,5}) -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=` + regexp.QuoteMeta(SyncKnownHosts) + `$`)
	excludeFlag = regexp.MustCompile(`^--exclude=[^\n\x00]{1,200}$`)
)

// SyncName is a sync job name Packrat accepts.
func SyncName(s string) bool { return syncName.MatchString(s) }

// SyncHost, SyncUser, SyncPath and SyncModule check the parts of a remote.
func SyncHost(s string) bool   { return syncHost.MatchString(s) }
func SyncUser(s string) bool   { return syncUser.MatchString(s) }
func SyncModule(s string) bool { return syncModule.MatchString(s) }
func SyncPath(s string) bool {
	return syncPath.MatchString(s) && !strings.Contains("/"+s+"/", "/../")
}

// SSHCommand is the -e value sync jobs pass to rsync.
func SSHCommand(port int) string {
	return fmt.Sprintf("ssh -i %s -p %d -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=%s", SyncKey, port, SyncKnownHosts)
}

// VersionDir reports whether p is a version folder of a sync job:
// <folder inside a pool>/<YYYYMMDD-HHMM>[.incomplete].
func VersionDir(p string) bool {
	p = strings.TrimSuffix(p, "/")
	return p == path.Clean(p) && versionDir.MatchString(path.Base(p)) && ShareDir(path.Dir(p))
}

// localSide is a job's folder on the NAS (with or without a trailing /),
// or a version folder.
func localSide(a string) bool {
	p := strings.TrimSuffix(a, "/")
	return strings.HasPrefix(a, "/") && (ShareDir(p) || VersionDir(p))
}

// remoteSide is user@host:path (SSH) or rsync://[user@]host[:port]/module[/path].
func remoteSide(a string) (ssh, ok bool) {
	if rest, isD := strings.CutPrefix(a, "rsync://"); isD {
		hostPart, p, _ := strings.Cut(rest, "/")
		if u, h, has := strings.Cut(hostPart, "@"); has {
			if !SyncUser(u) {
				return false, false
			}
			hostPart = h
		}
		h, port, hasPort := strings.Cut(hostPart, ":")
		if hasPort {
			if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
				return false, false
			}
		}
		mod, sub, _ := strings.Cut(p, "/")
		return false, SyncHost(h) && SyncModule(mod) && SyncPath(sub)
	}
	u, rest, has := strings.Cut(a, "@")
	if !has || !SyncUser(u) {
		return false, false
	}
	h, p, has := strings.Cut(rest, ":")
	return true, has && SyncHost(h) && SyncPath(p)
}

// RsyncArgs checks the rsync arguments a sync job runs:
//
//	-a --info=progress2 --mkpath [--delete-after] [--link-dest=<version folder>]… [--exclude=…]…
//	(-e <SSHCommand> | [--password-file=<secret>]) SRC… DST
//
// with exactly one side on the NAS and the other remote; a pull may have
// several sources, all on the same machine. listOnly checks
// the read-only connection test: --list-only (-e … | [--password-file]) REMOTE.
func RsyncArgs(args []string, listOnly bool) bool {
	i := 0
	if listOnly {
		if len(args) < 2 || args[0] != "--list-only" {
			return false
		}
		i = 1
	} else {
		if len(args) < 5 || args[0] != "-a" || args[1] != "--info=progress2" || args[2] != "--mkpath" {
			return false
		}
		i = 3
		if args[i] == "--delete-after" {
			i++
		}
		// the newest version, and what failed runs left (.incomplete)
		for links := 0; i < len(args) && strings.HasPrefix(args[i], "--link-dest="); i++ {
			if links++; links > 20 || !VersionDir(strings.TrimPrefix(args[i], "--link-dest=")) {
				return false
			}
		}
		for i < len(args) && excludeFlag.MatchString(args[i]) {
			i++
		}
	}
	viaSSH := false
	switch {
	case i+1 < len(args) && args[i] == "-e":
		if !sshCmd.MatchString(args[i+1]) {
			return false
		}
		viaSSH = true
		i += 2
	case i < len(args) && strings.HasPrefix(args[i], "--password-file="):
		f := strings.TrimPrefix(args[i], "--password-file=")
		if !strings.HasPrefix(f, SecretsDir+"/rsync-") || !SyncName(strings.TrimPrefix(f, SecretsDir+"/rsync-")) {
			return false
		}
		i++
	}
	rest := args[i:]
	if listOnly {
		if len(rest) != 1 {
			return false
		}
		ssh, ok := remoteSide(rest[0])
		return ok && ssh == viaSSH
	}
	if len(rest) < 2 {
		return false
	}
	if localSide(rest[0]) {
		ssh, ok := remoteSide(rest[1])
		return len(rest) == 2 && ok && ssh == viaSSH
	}
	// a pull: one folder there, or several on the same machine (owner,
	// 2026-12-08), into the folder here
	for _, a := range rest[:len(rest)-1] {
		ssh, ok := remoteSide(a)
		if !ok || ssh != viaSSH || remoteMachine(a) != remoteMachine(rest[0]) {
			return false
		}
	}
	return localSide(rest[len(rest)-1])
}

// remoteMachine is a remote side without its folder: user@host: or
// rsync://[user@]host[:port]/module.
func remoteMachine(a string) string {
	if rest, isD := strings.CutPrefix(a, "rsync://"); isD {
		hostPart, p, _ := strings.Cut(rest, "/")
		mod, _, _ := strings.Cut(p, "/")
		return "rsync://" + hostPart + "/" + mod
	}
	m, _, _ := strings.Cut(a, ":")
	return m + ":"
}

// rmVersions checks rm -rf --one-file-system -- <version folder>…: each a
// version folder directly inside the folder of a sync job that keeps
// versions (#165), not any folder with a timestamp for a name.
func rmVersions(args []string) bool {
	if len(args) < 4 || args[0] != "rm" || args[1] != "-rf" || args[2] != "--one-file-system" || args[3] != "--" || len(args) == 4 {
		return false
	}
	folders := map[string]bool{}
	for _, f := range syncVersionFolders() {
		folders[path.Clean(f)] = true
	}
	for _, a := range args[4:] {
		if !VersionDir(a) || !folders[path.Dir(strings.TrimSuffix(a, "/"))] {
			return false
		}
	}
	return true
}

var (
	versionFoldersMu sync.RWMutex
	versionFolders   func() []string
)

// SetSyncVersionFolders tells the allowlist where sync jobs keep their
// versions (the folder on the NAS of each job with versions): only
// version folders inside those may be removed. Unset: none may.
func SetSyncVersionFolders(f func() []string) {
	versionFoldersMu.Lock()
	defer versionFoldersMu.Unlock()
	versionFolders = f
}

func syncVersionFolders() []string {
	versionFoldersMu.RLock()
	f := versionFolders
	versionFoldersMu.RUnlock()
	if f == nil {
		return nil
	}
	return f()
}

// syncWrite allows the commands a sync job runs directly (not in a unit).
func syncWrite(name string, args []string) bool {
	switch name {
	case "ssh-keygen":
		// ssh-keygen -q -t ed25519 -N "" -C packrat-sync -f <SyncKey>
		return len(args) == 9 && strings.Join(args[:4], " ") == "-q -t ed25519 -N" && args[4] == "" &&
			args[5] == "-C" && args[6] == "packrat-sync" && args[7] == "-f" && args[8] == SyncKey
	case "mv":
		// mv -T -- <dir>/<ts>.incomplete <dir>/<ts>: a finished version
		return len(args) == 4 && args[0] == "-T" && args[1] == "--" && strings.HasSuffix(args[2], ".incomplete") &&
			VersionDir(args[2]) && VersionDir(args[3]) && args[3] == strings.TrimSuffix(args[2], ".incomplete")
	}
	return false
}

// syncRead allows the connection test and reading a host's keys.
func syncRead(name string, args []string) bool {
	switch name {
	case "rsync":
		return RsyncArgs(args, true)
	case "ssh-keyscan":
		// ssh-keyscan -p <port> -t ed25519,ecdsa,rsa <host>
		if len(args) != 5 || args[0] != "-p" || args[2] != "-t" || args[3] != "ed25519,ecdsa,rsa" || !SyncHost(args[4]) {
			return false
		}
		n, err := strconv.Atoi(args[1])
		return err == nil && n > 0 && n < 65536
	}
	return false
}
