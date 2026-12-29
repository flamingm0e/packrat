package sys

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

// Btrfs replication (Phase 24, part 3): a plan sends read-only snapshots of
// its subvolumes with btrfs send/receive into a folder on another Btrfs
// pool here, or on another host over SSH (as root: btrfs receive needs it).
// A copy is <folder>/<subvolume's name>/packrat-repl-<plan>-<date>-<time>.
//
//	btrfs send [-p <base snapshot>] <snapshot>     only Packrat's own, in .snapshots
//	btrfs receive <folder>/<name>
//	btrfs subvolume delete <copy>                  only Packrat's own names
//	mkdir -p <folder>/<name>
//	mkdir -p, rmdir <copy>.unfinished              its marker (below)
//	btrfs filesystem sync <folder>/<name>
//
// and to read, here and there: btrfs subvolume show, ls -1, stat -f -c %T;
// here, a subvolume's size: btrfs filesystem du -s --raw.

// Unfinished is the end of a marker's name: an empty folder beside a copy,
// there from before its transfer until all of it is on the disk. btrfs
// receive marks a copy as complete while its files are still in memory: after
// a power cut in the next half minute it says complete, with empty files
// (seen on both systems, 2026-12-29).
const Unfinished = ".unfinished"

// btrfsMarker is the marker of one of the copies.
func btrfsMarker(p string) bool {
	c, ok := strings.CutSuffix(p, Unfinished)
	return ok && btrfsCopy(c)
}

// BtrfsSSH is the ssh command a run reaches the other host with, followed
// by the command to run there.
func BtrfsSSH(user, host string, port int, cmd ...string) []string {
	c := ReplSSH(user, host, port)
	return append(c[:len(c)-1:len(c)-1], cmd...) // without its zfs
}

// BtrfsSend sends snapshot, as what changed since base ("": all of it).
func BtrfsSend(base, snapshot string) []string {
	if base == "" {
		return []string{"btrfs", "send", snapshot}
	}
	return []string{"btrfs", "send", "-p", base, snapshot}
}

// BtrfsPath is a folder a copy may go to on another host: absolute, clean,
// not the root, and written the same in a shell there.
func BtrfsPath(p string) bool {
	return btrfsPath(p) && p != "/" && plainArg.MatchString(p)
}

// btrfsCopy is one of the copies, or the snapshots they're sent from.
func btrfsCopy(p string) bool { return BtrfsPath(p) && ReplSnapshot(path.Base(p)) }

func btrfsReplRead(c []string, here bool) bool {
	last := c[len(c)-1]
	if !btrfsPath(last) {
		return false
	}
	head := c[:len(c)-1]
	return slices.Equal(head, []string{"btrfs", "subvolume", "show"}) && ReplSnapshot(path.Base(last)) ||
		slices.Equal(head, []string{"ls", "-1"}) || slices.Equal(head, []string{"stat", "-f", "-c", "%T"}) ||
		slices.Equal(head, []string{"btrfs", "filesystem", "du", "-s", "--raw"}) && here && MountDir(last)
}

func btrfsReplWrite(c []string, here bool) bool {
	last := c[len(c)-1]
	if !BtrfsPath(last) || here && !MountDir(last) {
		return false
	}
	switch head := c[:len(c)-1]; {
	case slices.Equal(head, []string{"btrfs", "receive"}), slices.Equal(head, []string{"mkdir", "-p"}):
		return true
	case slices.Equal(head, []string{"btrfs", "filesystem", "sync"}):
		return true
	case slices.Equal(head, []string{"rmdir"}):
		return btrfsMarker(last)
	case slices.Equal(head, []string{"btrfs", "subvolume", "delete"}):
		return btrfsCopy(last)
	case here && slices.Equal(head, []string{"btrfs", "send"}):
		return btrfsCopy(last) && strings.Contains(last, "/.snapshots/")
	case here && len(head) == 4 && slices.Equal(head[:3], []string{"btrfs", "send", "-p"}):
		// the base is the same subvolume's
		return btrfsCopy(last) && strings.Contains(last, "/.snapshots/") && btrfsCopy(head[3]) && path.Dir(head[3]) == path.Dir(last)
	}
	return false
}

// btrfsSSHInner checks BtrfsSSH's arguments and returns the command there.
func btrfsSSHInner(args []string) ([]string, bool) {
	if len(args) < 13 {
		return nil, false
	}
	port, err := strconv.Atoi(args[3])
	user, host, ok := strings.Cut(args[10], "@")
	if err != nil || port < 1 || port > 65535 || !ok || user != "root" || !SyncHost(host) {
		return nil, false
	}
	inner := args[11:]
	return inner, slices.Equal(BtrfsSSH(user, host, port, inner...)[1:], args) &&
		!slices.ContainsFunc(inner, func(a string) bool { return !plainArg.MatchString(a) })
}

func btrfsReplAllowed(name string, args []string, write bool) bool {
	c, here := append([]string{name}, args...), true
	if name == "ssh" {
		inner, ok := btrfsSSHInner(args)
		if !ok {
			return false
		}
		c, here = inner, false
	}
	if len(c) < 2 {
		return false
	}
	if write {
		return btrfsReplWrite(c, here)
	}
	return btrfsReplRead(c, here)
}
