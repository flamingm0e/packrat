package appdata

import (
	"context"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"packrat/internal/sys"
)

// Mount is a line of /proc/self/mountinfo.
type Mount struct {
	Root, Target, FSType, Source string
}

var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// ParseMounts reads /proc/self/mountinfo. Of two on one folder the last,
// which is on top, counts.
func ParseMounts(text string) []Mount {
	var out []Mount
	for _, l := range strings.Split(text, "\n") {
		left, right, ok := strings.Cut(l, " - ")
		f, g := strings.Fields(left), strings.Fields(right)
		if !ok || len(f) < 5 || len(g) < 2 {
			continue
		}
		m := Mount{Root: unescape.Replace(f[3]), Target: unescape.Replace(f[4]), FSType: g[0], Source: unescape.Replace(g[1])}
		if m.FSType == "autofs" || strings.Contains(m.Target, "/.zfs/") {
			continue
		}
		out = slices.DeleteFunc(out, func(o Mount) bool { return o.Target == m.Target })
		out = append(out, m)
	}
	return out
}

// Place is how restic reads one folder as it was at one moment.
type Place struct {
	Snaps []Snap
	Binds []string
	// Live: why all or part of the folder can't be in a snapshot.
	Live string
}

// Placer works out snapshots for folders. Subvols lists the Btrfs
// subvolumes on a mount point, as paths below it, or fails.
type Placer struct {
	Mounts  []Mount
	Subvols func(mnt string) ([]string, error)
	// Name is the snapshots' name.
	Name string
}

// Subvols reads the subvolumes on a Btrfs mount point, each mount once.
func Subvols(ctx context.Context, r sys.Runner) func(string) ([]string, error) {
	type read struct {
		subs []string
		err  error
	}
	seen := map[string]read{}
	return func(mnt string) ([]string, error) {
		if x, ok := seen[mnt]; ok {
			return x.subs, x.err
		}
		var x read
		out, err := r.Run(ctx, "btrfs", "subvolume", "list", "-p", "-u", "-q", "-R", mnt)
		x.err = err
		for _, l := range strings.Split(string(out), "\n") {
			if _, p, ok := strings.Cut(l, " path "); ok {
				x.subs = append(x.subs, p)
			}
		}
		seen[mnt] = x
		return x.subs, x.err
	}
}

// BtrfsSnapDir is where a run's Btrfs snapshots go, below the mount point.
const BtrfsSnapDir = "/.snapshots/packrat-backup/"

// At places the folder p.
func (pl *Placer) At(p string) Place {
	var res Place
	live := func(why string) {
		if res.Live == "" {
			res.Live = why
		}
	}
	top := Mount{}
	var inner []Mount
	for _, m := range pl.Mounts {
		switch {
		case Under(p, m.Target):
			if len(m.Target) > len(top.Target) {
				top = m
			}
		case Under(m.Target, p):
			inner = append(inner, m)
		}
	}
	sort.Slice(inner, func(i, j int) bool { return inner[i].Target < inner[j].Target })
	// each filesystem in the folder needs a snapshot of its own: one doesn't
	// hold what is mounted inside it, only an empty folder
	covered := false
	put := func(m Mount, dir string) bool {
		snap, src, why := pl.snap(m, dir)
		if why == "" && !(sys.BackupBind(src, dir)) {
			why = "its name has characters a snapshot can’t be used with"
			if dir != p {
				why = "the name of " + dir + " has characters a snapshot can’t be used with"
			}
		}
		if why != "" {
			live(why)
			return false
		}
		res.Snaps = append(res.Snaps, snap)
		res.Binds = append(res.Binds, src+":"+dir)
		return true
	}
	// within is false if a subvolume in dir can't be put over the empty
	// folder dir's snapshot has in its place
	within := func(m Mount, dir string) bool {
		if m.FSType != "btrfs" || m.Root != "/" || pl.Subvols == nil {
			return true
		}
		subs, _ := pl.Subvols(m.Target)
		sort.Strings(subs)
		for _, s := range subs {
			d := path.Join(m.Target, s)
			if d == dir || !Under(d, dir) || strings.HasPrefix(s, ".snapshots/") || slices.ContainsFunc(inner, func(x Mount) bool { return Under(d, x.Target) && len(x.Target) > len(m.Target) }) {
				continue
			}
			if !put(m, d) {
				return false
			}
		}
		return true
	}
	if covered = put(top, p); covered && !within(top, p) {
		return Place{Live: res.Live} // read the whole folder as it is (#399)
	}
	for _, m := range inner {
		if put(m, m.Target) {
			if !within(m, m.Target) {
				return Place{Live: res.Live}
			}
		} else if covered {
			if !sys.BackupBind(m.Target, m.Target) {
				// it can't be put back over the snapshot's empty folder: read
				// the whole folder as it is
				return Place{Live: res.Live}
			}
			res.Binds = append(res.Binds, m.Target+":"+m.Target)
		}
	}
	return res
}

// snapPart makes a subvolume's path part of a name, a different one for each
// path: db/data is db_data, and db_data is db+udata (#402).
var snapPart = strings.NewReplacer("/", "_", "_", "+u", "+", "+p")

// snap is the snapshot of the filesystem (or subvolume) that holds dir, and
// where dir is in it.
func (pl *Placer) snap(m Mount, dir string) (Snap, string, string) {
	switch {
	case m.FSType == "zfs" && m.Root == "/":
		return Snap{Kind: "zfs", Of: m.Source, Name: pl.Name}, path.Join(m.Target, ".zfs/snapshot", pl.Name, strings.TrimPrefix(dir, m.Target)), ""
	case m.FSType == "btrfs" && m.Root == "/" && sys.MountDir(m.Target) && pl.Subvols != nil:
		subs, err := pl.Subvols(m.Target)
		if err != nil {
			return Snap{}, "", "its subvolumes couldn’t be read"
		}
		of := m.Target
		for _, s := range subs {
			if d := path.Join(m.Target, s); Under(dir, d) && len(d) > len(of) {
				of = d
			}
		}
		// one snapshot per subvolume: the folder's name says of which
		at := m.Target + BtrfsSnapDir + pl.Name
		if of != m.Target {
			at += "-" + snapPart.Replace(strings.TrimPrefix(of, m.Target+"/"))
		}
		return Snap{Kind: "btrfs", Of: of, Name: at}, path.Join(at, strings.TrimPrefix(dir, of)), ""
	case m.FSType == "zfs" || m.FSType == "btrfs":
		return Snap{}, "", "because of how " + m.Target + " is mounted"
	case m.Target == "/":
		return Snap{}, "", "it’s on the system disk"
	}
	return Snap{}, "", m.Target + " has no snapshots"
}

// TakeCommands are the commands that take the run's snapshots: one for a
// ZFS pool's datasets together, so they're of one moment.
func TakeCommands(snaps []Snap) [][]string {
	var out [][]string
	at, made := map[string]int{}, map[string]bool{}
	for _, s := range snaps {
		if s.Kind == "zfs" {
			pool, _, _ := strings.Cut(s.Of, "/")
			i, ok := at[pool]
			if !ok {
				i = len(out)
				at[pool] = i
				out = append(out, []string{"zfs", "snapshot"})
			}
			out[i] = append(out[i], s.Of+"@"+s.Name)
			continue
		}
		if d := path.Dir(s.Name); !made[d] {
			made[d] = true
			out = append(out, []string{"mkdir", "-p", d})
		}
		out = append(out, []string{"btrfs", "subvolume", "snapshot", "-r", s.Of, s.Name})
	}
	return out
}

// DropCommand deletes a run's snapshot.
func DropCommand(s Snap) []string {
	if s.Kind == "zfs" {
		return []string{"zfs", "destroy", s.Of + "@" + s.Name}
	}
	return []string{"btrfs", "subvolume", "delete", s.Name}
}

// SnapName is the name of a job's snapshots.
func SnapName(job int64, stamp string) string {
	return fmt.Sprintf("packrat-restic-job%d-%s", job, stamp)
}
