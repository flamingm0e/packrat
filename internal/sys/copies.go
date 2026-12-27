package sys

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Copies between linked systems (Phase 20). On the system that stores
// them, each sender has an account of its own that sshd holds to one
// command, packratd -receive-copies, and ZFS to one dataset. On the
// sender, each linked system has an SSH key and a known_hosts file of its
// own, set up over the link.
const (
	// CopiesDropIn holds the accounts' sshd rules, CopiesKeysDir their
	// keys, one file each: apart from SSHDropIn and SSHKeysDir, which
	// package signin writes as a whole.
	CopiesDropIn  = "/etc/ssh/sshd_config.d/51-packrat-copies.conf"
	CopiesKeysDir = "/etc/ssh/packrat-copies/"
	// CopiesKnownDir: the linked systems' host keys, a file each.
	CopiesKnownDir = "/etc/packrat/known_hosts.d/"
	// CopiesParent is the dataset in a pool that holds every sender's.
	CopiesParent = "replicas"
	// CopiesAccountPrefix starts every sender's account; sshd's rules match it.
	CopiesAccountPrefix = "packrat-copies-"
)

var (
	copiesAccount = regexp.MustCompile(`^packrat-copies-[1-9][0-9]{0,2}$`)
	copiesSystem  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,62}$`)
)

// CopiesAccount reports whether s is an account for a sender's copies.
func CopiesAccount(s string) bool { return copiesAccount.MatchString(s) }

// CopiesDataset is where a sender's copies go in a pool.
func CopiesDataset(pool, sender string) string { return pool + "/" + CopiesParent + "/" + sender }

func copiesDataset(ds string) bool {
	p := strings.Split(ds, "/")
	return len(p) == 3 && DatasetName(ds) && p[1] == CopiesParent && copiesSystem.MatchString(p[2])
}

// CopiesKey is the private key this NAS sends copies to a linked system
// with, and CopiesKnownHosts that system's host keys.
func CopiesKey(system string) string        { return KeysDir + "/copies_" + system }
func CopiesKnownHosts(system string) string { return CopiesKnownDir + system }

// CopiesRights are the ZFS rights a sender's account has on its dataset:
// enough to receive. Not destroy, and not quota: with it the account
// could lift its own limit.
var CopiesRights = []string{"receive", "create", "mount", "readonly", "mountpoint", "sharenfs", "sharesmb", "compression", "recordsize", "atime", "xattr", "acltype"}

// CopiesUseradd makes a sender's account: no password, no home of its
// own, and a shell only because sshd runs the forced command with it.
func CopiesUseradd(account string) []string {
	return []string{"useradd", "--system", "--no-create-home", "--home-dir", "/", "--shell", "/bin/sh", account}
}

// CopiesCreate makes a dataset that only holds others: never mounted.
func CopiesCreate(ds, limit string) []string {
	c := []string{"zfs", "create", "-o", "canmount=off", "-o", "mountpoint=none"}
	if limit != "" {
		c = append(c, "-o", "quota="+limit)
	}
	return append(c, ds)
}

// CopiesAllow gives an account its rights on its dataset.
func CopiesAllow(account, ds string) []string {
	return []string{"zfs", "allow", "-u", account, strings.Join(CopiesRights, ","), ds}
}

// IsCopiesKey reports whether p is one of those keys, or its public half,
// rather than a dataset's key (NAME.key).
func IsCopiesKey(p string) bool {
	s, ok := strings.CutPrefix(p, CopiesKey(""))
	return ok && copiesSystem.MatchString(strings.TrimSuffix(s, ".pub"))
}

// CopiesKeygen makes the sender's key for a linked system.
func CopiesKeygen(system string) []string {
	return []string{"ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "packrat-copies", "-f", CopiesKey(system)}
}

// copiesWrite is AllowedWrite's part for storing linked systems' copies.
func copiesWrite(name string, args []string) bool {
	n := len(args)
	if n == 0 {
		return false
	}
	is := func(c []string) bool { return slices.Equal(c[1:], args) }
	switch name {
	case "useradd":
		return CopiesAccount(args[n-1]) && is(CopiesUseradd(args[n-1]))
	case "ssh-keygen":
		sys, ok := strings.CutPrefix(args[n-1], CopiesKey(""))
		return ok && copiesSystem.MatchString(sys) && is(CopiesKeygen(sys))
	case "ssh":
		inner, ok := copiesSSHInner(args)
		return ok && len(inner) > 0 && inner[0] == "receive" && replZfsWrite(inner)
	case "zfs":
		ds := args[n-1]
		switch args[0] {
		case "create":
			if parts := strings.Split(ds, "/"); len(parts) == 2 && DatasetName(ds) && parts[1] == CopiesParent {
				return is(CopiesCreate(ds, ""))
			}
			if !copiesDataset(ds) {
				return false
			}
			if n >= 2 {
				if q, ok := strings.CutPrefix(args[n-2], "quota="); ok {
					return sizeVal.MatchString(q) && is(CopiesCreate(ds, q))
				}
			}
			return is(CopiesCreate(ds, ""))
		case "allow":
			return n == 5 && copiesDataset(ds) && CopiesAccount(args[2]) && is(CopiesAllow(args[2], ds))
		}
	}
	return false
}

// copiesRead is Allowed's part: reading the copies on a linked system, and
// whether a sender's account exists.
func copiesRead(name string, args []string) bool {
	switch name {
	case "ssh":
		inner, ok := copiesSSHInner(args)
		return ok && replZfsRead(inner)
	case "getent":
		return len(args) == 2 && args[0] == "passwd" && CopiesAccount(args[1])
	}
	return false
}

// copiesFile is AllowedFile's part.
func copiesFile(p string) bool {
	if a, ok := strings.CutPrefix(p, CopiesKeysDir); ok {
		return CopiesAccount(a)
	}
	if s, ok := strings.CutPrefix(p, CopiesKnownDir); ok {
		return copiesSystem.MatchString(s)
	}
	return p == CopiesDropIn
}

// CopiesSSH is the ssh command a run reaches a linked system with,
// followed by the zfs command to run there. HostKeyAlias: its host keys
// are kept under its name, whatever address the link has.
func CopiesSSH(system, user, host string, port int, zfs ...string) []string {
	return append([]string{"ssh", "-i", CopiesKey(system), "-p", strconv.Itoa(port), "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
		"-o", "ConnectTimeout=15", "-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile=" + CopiesKnownHosts(system),
		"-o", "HostKeyAlias=" + strings.ToLower(system), user + "@" + host, "zfs"}, zfs...)
}

// copiesSSHInner checks ssh's arguments and returns the zfs arguments.
func copiesSSHInner(args []string) ([]string, bool) {
	const at = 16 // user@host
	if len(args) < at+3 {
		return nil, false
	}
	system, ok := strings.CutPrefix(args[1], CopiesKey(""))
	if !ok || !copiesSystem.MatchString(system) {
		return nil, false
	}
	port, err := strconv.Atoi(args[3])
	if err != nil || port < 1 || port > 65535 {
		return nil, false
	}
	user, host, ok := strings.Cut(args[at], "@")
	if !ok || !CopiesAccount(user) || !SyncHost(host) {
		return nil, false
	}
	inner := args[at+2:]
	if anyArg(inner, func(a string) bool { return !plainArg.MatchString(a) }) {
		return nil, false
	}
	return inner, slices.Equal(CopiesSSH(system, user, host, port, inner...)[1:], args)
}

// CopiesServed reports whether the command a sender asked for over SSH is
// one that packratd -receive-copies runs for the dataset ds: receive a
// copy into ds, or read the names and the snapshots there. args are zfs's.
func CopiesServed(ds string, args []string) bool {
	n := len(args)
	if !copiesDataset(ds) || n < 2 {
		return false
	}
	t := args[n-1]
	if !DatasetName(t) || strings.Contains(t, "@") || path.Clean(t) != t {
		return false
	}
	inside := strings.HasPrefix(t, ds+"/")
	switch args[0] {
	case "receive":
		return inside && slices.Equal(args, ReplReceiveArgs(t))
	case "list":
		return (inside && slices.Equal(args, ReplListArgs(t))) || ((inside || t == ds) && slices.Equal(args, []string{"list", "-H", "-o", "name", t}))
	case "get":
		return inside && slices.Equal(args, []string{"get", "-H", "-o", "value", "receive_resume_token", t})
	}
	return false
}

// ReplListArgs lists a copy's snapshots, oldest first.
func ReplListArgs(ds string) []string {
	return []string{"list", "-Hp", "-t", "snapshot", "-o", "name,creation,used", "-s", "createtxg", "-d", "1", ds}
}
