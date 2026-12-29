package sys

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Restores from restic (Phase 13, owner 2026-12-16, Q29): restic restores
// a selection into a root-only staging folder on the target's pool,
//
//	<the pool's mount point>/.packrat-restore/job-<id>
//
// keeping owners, modes and ACLs, and the restored files are then moved
// into place on the same filesystem, as "name (restored)" when the name
// is taken: nothing is ever overwritten.

// RestoreStageDir is the staging folder's name inside a pool's mount point.
const RestoreStageDir = ".packrat-restore"

var stageJob = regexp.MustCompile(`^job-[0-9]{1,12}$`)

// RestoreStage is job id's staging folder on the pool mounted at mount.
func RestoreStage(mount string, id int64) string {
	return path.Join(mount, RestoreStageDir, "job-"+strconv.FormatInt(id, 10))
}

// IsRestoreStage reports whether p is a staging folder: a pool's folder
// (as ShareDir or MountDir take it), then .packrat-restore/job-<id>.
func IsRestoreStage(p string) bool {
	if p != path.Clean(p) {
		return false
	}
	dir, job := path.Split(p)
	dir = path.Clean(dir)
	mount, name := path.Split(dir)
	mount = path.Clean(mount)
	return stageJob.MatchString(job) && name == RestoreStageDir && (ShareDir(mount) || MountDir(mount) || mount == TestScratch)
}

// TestScratch is where a test restore's scratch folder goes when no folder
// of its plan is on a pool or disk that can take it (Phase 24).
const TestScratch = "/var/cache/packrat"

// restoreTarget is a folder a restore may move into: inside a pool.
func restoreTarget(dir string) bool {
	return dir == path.Clean(dir) && !strings.Contains(dir, "/"+RestoreStageDir) && (ShareDir(dir) || MountDir(dir))
}

// RestoredName is the name a restored item gets in a folder that may
// already hold it: name, else "name (restored).ext", then "(restored 2)"….
func RestoredName(name string, taken func(string) bool) string {
	if !taken(name) {
		return name
	}
	base, ext := name, ""
	if i := strings.LastIndex(name, "."); i > 0 {
		base, ext = name[:i], name[i:]
	}
	for n := 1; n < 1000; n++ {
		c := base + " (restored)" + ext
		if n > 1 {
			c = fmt.Sprintf("%s (restored %d)%s", base, n, ext)
		}
		if !taken(c) {
			return c
		}
	}
	return ""
}

// MoveRestored moves from (inside a staging folder) into the folder dir,
// keeping its name unless something there has it already (RestoredName),
// and returns where it went. The two must be on one filesystem: it's a
// rename, so owners and ACLs stay. Refused in read-only mode.
func (h Host) MoveRestored(from, dir string) (string, error) {
	if h.ReadOnly == nil || h.ReadOnly() {
		return "", &ErrNotAllowed{Cmd: "move a restored file in read-only mode"}
	}
	stage := ""
	for p := path.Dir(from); p != "/" && p != "."; p = path.Dir(p) {
		if IsRestoreStage(p) {
			stage = p
			break
		}
	}
	if from != path.Clean(from) || stage == "" || !restoreTarget(dir) {
		return "", &ErrNotAllowed{Cmd: "move " + from + " to " + dir}
	}
	return moveNew(from, dir)
}

// renameNew renames from to to only if nothing is at to, in one step
// (RENAME_NOREPLACE), so a file made there meanwhile is never replaced
// (#368). Where the filesystem can't (EINVAL, ENOSYS, ENOTSUP), it
// checks first. A variable so a test can write to the folder in between.
var renameNew = func(from, to string) error {
	err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	switch {
	case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.ENOTSUP), errors.Is(err, unix.EOPNOTSUPP):
		if _, err := os.Lstat(to); err == nil {
			return unix.EEXIST
		}
		return os.Rename(from, to)
	}
	return err
}

// moveNew moves from into the folder dir under the first free name
// (RestoredName). The name is looked for, then taken with a rename that
// never replaces: when something got the name in between, it looks again.
func moveNew(from, dir string) (string, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s isn't a folder", dir)
	}
	for try := 0; try < 20; try++ {
		name := RestoredName(path.Base(from), func(n string) bool {
			_, err := os.Lstat(path.Join(dir, n))
			return !errors.Is(err, os.ErrNotExist)
		})
		if name == "" {
			break
		}
		to := path.Join(dir, name)
		err := renameNew(from, to)
		if err == nil {
			return to, nil
		}
		// ENOTEMPTY: a folder with files in it turned up under the name.
		if !errors.Is(err, unix.EEXIST) && !errors.Is(err, unix.ENOTEMPTY) {
			return "", err
		}
	}
	return "", fmt.Errorf("%s: too many restored copies already", path.Join(dir, path.Base(from)))
}

// RemoveStage deletes a staging folder and what's left in it. Refused in
// read-only mode and for anything but a staging folder.
func (h Host) RemoveStage(stage string) error {
	if h.ReadOnly == nil || h.ReadOnly() {
		return &ErrNotAllowed{Cmd: "remove " + stage + " in read-only mode"}
	}
	if !IsRestoreStage(stage) {
		return &ErrNotAllowed{Cmd: "remove " + stage}
	}
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	os.Remove(path.Dir(stage)) //nolint:errcheck // .packrat-restore, when no other restore uses it
	return nil
}

// PrepareStage makes a staging folder, root only (0700, and its
// .packrat-restore folder too), before restic restores into it.
func (h Host) PrepareStage(stage string) error {
	if h.ReadOnly == nil || h.ReadOnly() {
		return &ErrNotAllowed{Cmd: "make " + stage + " in read-only mode"}
	}
	if !IsRestoreStage(stage) {
		return &ErrNotAllowed{Cmd: "make " + stage}
	}
	return makeStage(stage)
}

// ErrStageTaken: something is already at a job's staging folder (#382).
// The restore doesn't use it, and doesn't remove it: it isn't the job's.
var ErrStageTaken = errors.New("is already there")

// makeStage makes the staging folder new: its .packrat-restore folder (a
// real folder, not a link) and then the job's own folder, which must not
// exist yet, so a restore only ever writes into, and later removes, a
// folder it made itself.
func makeStage(stage string) error {
	dir := path.Dir(stage)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(dir); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s isn't a folder", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(stage, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("the staging folder %s %w: the restore didn't use it, and left it as it is", stage, ErrStageTaken)
		}
		return err
	}
	return nil
}

// Restorer places what restic restored (Host; Fake records it).
type Restorer interface {
	PrepareStage(stage string) error
	MoveRestored(from, dir string) (string, error)
	RemoveStage(stage string) error
}
