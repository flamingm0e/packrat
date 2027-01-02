// Package mounts says which filesystem holds a folder, so a backup or a
// mirroring sync runs only against the one it was set up on. An unmounted
// disk leaves an empty folder behind: mirrored, it deletes the other
// copy, and backed up, it pushes the good snapshots out (#340, #386, #393).
package mounts

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"packrat/internal/sys"
)

// Mount is the filesystem that holds a folder.
type Mount struct {
	Target string // its mount point
	FSType string
	// ID stays the same across restarts: the filesystem's UUID, or its
	// source when that isn't a device (a ZFS dataset, a pool's name).
	// Device names can change, so it's "" when there is only one of those.
	ID   string
	Root string // the subvolume or bind root
}

// String is the mount as the settings files keep it.
func (m Mount) String() string {
	return strings.Join([]string{m.Target, m.FSType, m.ID, m.Root}, "|")
}

// System: the folder is on the system disk's own filesystem.
func (m Mount) System() bool { return m.Target == "/" }

// Of finds the filesystem that holds folder p, which must exist.
func Of(ctx context.Context, r sys.Runner, p string) (Mount, error) {
	out, err := r.Run(ctx, "findmnt", "-J", "-T", p, "-o", "TARGET,FSTYPE,UUID,SOURCE,FSROOT")
	if err != nil {
		return Mount{}, fmt.Errorf("cannot check which filesystem holds %s: %v", p, err)
	}
	var l struct {
		Filesystems []struct{ Target, FSType, UUID, Source, FSRoot string }
	}
	if json.Unmarshal(out, &l) != nil || len(l.Filesystems) != 1 || l.Filesystems[0].Target == "" || l.Filesystems[0].FSType == "" {
		return Mount{}, fmt.Errorf("cannot identify the filesystem that holds %s", p)
	}
	fs := l.Filesystems[0]
	id := fs.UUID
	if id == "" && !strings.HasPrefix(fs.Source, "/dev/") {
		id = fs.Source
	}
	return Mount{Target: fs.Target, FSType: fs.FSType, ID: id, Root: fs.FSRoot}, nil
}

// Nearest is p, or the nearest folder above it that exists: where a
// folder that's made on the first run will be.
func Nearest(exists func(string) bool, p string) string {
	for p != "/" && p != "." && !exists(p) {
		p = path.Dir(p)
	}
	return p
}

// Check finds the filesystem that holds p before a run, and refuses one
// that isn't was, the one recorded when the settings were saved. With
// none recorded (settings from before this check, or a folder that was
// renamed), any filesystem but the system disk's is taken: there, an
// unmounted disk's empty folder looks the same as a real one. It returns
// what to record.
func Check(ctx context.Context, r sys.Runner, p, was string) (string, error) {
	m, err := Of(ctx, r, p)
	if err != nil {
		return "", err
	}
	switch {
	case was == "" && m.System() && !home(p):
		return "", fmt.Errorf("%s is on the system disk: mount its disk, or, if the folder belongs there, open these settings and save them once", p)
	case was != "" && was != m.String():
		return "", fmt.Errorf("the filesystem under %s changed or is missing (it was mounted at %s, and now %s holds the folder): mount it again, or, if the change is right, open these settings and save them once", p, target(was), m.Target)
	}
	return m.String(), nil
}

// Review finds the filesystem that holds p while a change to the settings
// is reviewed: what to record, and a warning when that needs a look. was
// is what's recorded now ("" for a new folder), and stays recorded while
// the folder's disk isn't mounted: the settings can still be saved (to
// pause them, say), but the empty folder is never accepted in its place.
func Review(ctx context.Context, r sys.Runner, p, was string) (id, warning string, err error) {
	m, err := Of(ctx, r, p)
	if err != nil {
		return "", "", err
	}
	id = m.String()
	switch {
	case was == id:
	case was != "" && m.System():
		return was, Missing(p, was), nil
	case was != "":
		warning = "The filesystem under " + p + " changed since this was saved. Check that the folder holds what it should before saving."
	case m.System() && !home(p):
		warning = p + " is on the system disk, not in a pool or on a disk of its own. If its disk isn't mounted, mount it before saving."
	}
	return id, warning, nil
}

// Missing says that the filesystem recorded for p isn't there.
func Missing(p, was string) string {
	return "The filesystem of " + p + " isn't mounted (it was at " + target(was) + "). Nothing runs until it's back."
}

func target(id string) string {
	t, _, _ := strings.Cut(id, "|")
	return t
}

// home folders are on the system disk on most installs.
func home(p string) bool { return strings.HasPrefix(p, "/home/") }
