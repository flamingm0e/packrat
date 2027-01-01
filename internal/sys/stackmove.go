package sys

import (
	"path"
	"slices"
	"strings"
	"sync"
)

// Moving a stack to a pool (owner, 2026-12-22): its folder is copied with
// rsync, the stack stopped, and started again from the new folder. The
// folder it came from stays until someone deletes it.

// StackHome is a folder a stack can live in: one ShareDir takes, or one
// under /opt, where Dockge keeps its stacks unless told otherwise.
func StackHome(p string) bool {
	return ShareDir(p) || strings.HasPrefix(p, "/opt/") && ShareDir("/mnt"+p)
}

// StackHomeFile is the compose file or .env of a stack under /opt, for
// Dockge's own settings when its stacks folder moves.
func StackHomeFile(p string) bool {
	return strings.HasPrefix(p, "/opt/") && strings.Count(p, "/") > 2 && StackFile("/mnt"+p)
}

// StackCopyCmd copies a stack's folder. The last pass, with the stack
// stopped, also removes what was deleted since the first, and compares
// times to the nanosecond: a file written again in the same second as the
// first pass read it is copied again.
func StackCopyCmd(from, to string, last bool) []string {
	c := []string{"env", "rsync", "-aHAX"}
	if last {
		c = append(c, "--delete", "--modify-window=-1")
	}
	return append(c, "--info=progress2", from+"/", to+"/")
}

// StackRemoveCmd deletes the folder a moved stack came from.
func StackRemoveCmd(dir string) []string {
	return []string{"rm", "-rf", "--one-file-system", "--", dir}
}

// StackEmptyCmd empties a folder that is a mount point (but not a ZFS
// dataset of the stack's own, which is destroyed).
func StackEmptyCmd(dir string) []string {
	return []string{"find", dir, "-xdev", "-mindepth", "1", "-delete"}
}

// stackJobCommand: what a stack's move, update or delete runs in its units.
func stackJobCommand(c []string) bool {
	switch {
	case len(c) > 5 && c[0] == "env":
		from, to := strings.TrimSuffix(c[len(c)-2], "/"), strings.TrimSuffix(c[len(c)-1], "/")
		return StackHome(from) && ShareDir(to) && strings.Count(to, "/") > 1 && !within(from, to) && !within(to, from) &&
			(slices.Equal(c, StackCopyCmd(from, to, false)) || slices.Equal(c, StackCopyCmd(from, to, true)))
	case len(c) == 5 && c[0] == "rm":
		return slices.Equal(c, StackRemoveCmd(c[4])) && StackHome(c[4]) && strings.Count(c[4], "/") > 1 && slices.Contains(stackFolders(), c[4])
	case len(c) == 6 && c[0] == "find":
		return slices.Equal(c, StackEmptyCmd(c[1])) && StackHome(c[1]) && strings.Count(c[1], "/") > 1 && slices.Contains(stackFolders(), c[1])
	case len(c) == 4 && slices.Equal(c[:3], []string{"docker", "volume", "rm"}):
		return dockerVolume.MatchString(c[3])
	case len(c) > 0 && c[0] == "zfs":
		// the stack's own dataset
		return (len(c) == 3 || len(c) == 4 && c[2] == "-r") && c[1] == "destroy" && ChildDataset(c[len(c)-1])
	case len(c) > 0 && c[0] == "docker":
		rest, ok := composeArgs(c[1:])
		return ok && slices.Contains([]string{"stop", "pull", "up -d", "up -d --force-recreate", "up -d --remove-orphans", "create --force-recreate", "--profile * down", "--profile * down --remove-orphans"}, strings.Join(rest, " "))
	}
	return false
}

func within(p, dir string) bool { return p == dir || strings.HasPrefix(p, path.Clean(dir)+"/") }

var (
	foldersMu sync.RWMutex
	folders   func() []string
)

// SetStackFolders tells the allowlist which folders are stacks' own, or the
// ones moved stacks came from (stacks.toml): only those can be deleted.
func SetStackFolders(f func() []string) {
	foldersMu.Lock()
	defer foldersMu.Unlock()
	folders = f
}

func stackFolders() []string {
	foldersMu.RLock()
	defer foldersMu.RUnlock()
	if folders == nil {
		return nil
	}
	return folders()
}
