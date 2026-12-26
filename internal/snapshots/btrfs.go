package snapshots

// Btrfs subvolumes in snapshot plans (Phase 6): a read-only snapshot into
// <pool>/.snapshots/<path>/packrat-<plan>-<date>-<time>, pruned by the
// same rules as ZFS snapshots. Subvolumes are named <pool>/<path>.

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/subvols"
	"packrat/internal/sys"
)

// subvolTarget resolves <pool>/<path> to the pool's mount, and the
// overview its snapshots come from.
func (m *Manager) subvolTarget(ctx context.Context, sv string) (string, string, *subvols.Overview, error) {
	if m.Subvols == nil {
		return "", "", nil, fmt.Errorf("Btrfs subvolumes aren't available")
	}
	pool, p, ok := strings.Cut(sv, "/")
	if !ok || p == "" {
		return "", "", nil, inputErr("%q: name a subvolume as <pool>/<path>, like vault/photos", sv)
	}
	ov, err := m.Subvols.List(ctx, pool)
	if err != nil {
		return "", "", nil, err
	}
	return ov.Mount, p, ov, nil
}

// ownBtrfs: a snapshot of the plan's, of subvolume p: taken of it (by its
// source, so a renamed subvolume keeps its snapshots) and named by the plan.
func ownBtrfs(s subvols.Snap, p, plan string) bool {
	n := path.Base(s.Path)
	return s.Of == p && strings.HasPrefix(s.Path, ".snapshots/") && sys.OwnSnapshot(n) && stamped(n, "packrat-"+plan+"-")
}

// takeBtrfs snapshots the plan's subvolumes.
func (m *Manager) takeBtrfs(ctx context.Context, p config.SnapshotPlan, snap string, logf func(string)) error {
	for _, sv := range p.Subvolumes {
		mnt, rel, ov, err := m.subvolTarget(ctx, sv)
		if err != nil {
			return err
		}
		dir := mnt + "/.snapshots/" + rel
		if _, err := m.Host.ModTime(dir + "/" + snap); err == nil {
			// only the snapshot a run before a restart took counts: a
			// read-only snapshot of this subvolume, by that name. Anything
			// else there (a folder, another subvolume's snapshot) fails the
			// run before any pruning (#293).
			if !slices.ContainsFunc(ov.Snapshots, func(s subvols.Snap) bool {
				return s.Path == ".snapshots/"+rel+"/"+snap && s.Of == rel && s.ReadOnly
			}) {
				return fmt.Errorf("%s/%s is in the way: it isn't a read-only snapshot of %s, so no snapshot was taken and nothing was pruned. Move it away, then run the plan again", dir, snap, sv)
			}
			logf("The snapshot " + dir + "/" + snap + " exists already (taken before a restart)")
			continue
		}
		for _, c := range [][]string{{"mkdir", "-p", dir}, {"btrfs", "subvolume", "snapshot", "-r", mnt + "/" + rel, dir + "/" + snap}} {
			logf("$ " + strings.Join(c, " "))
			if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
				return fmt.Errorf("taking the snapshot of %s: %w", sv, err)
			}
		}
	}
	return nil
}

// pruneBtrfs deletes the plan's subvolume snapshots retention no longer
// keeps. One that can't be deleted doesn't stop the others (#367).
func (m *Manager) pruneBtrfs(ctx context.Context, p config.SnapshotPlan, logf func(string)) (int, []string) {
	n := 0
	var failed []string
	for _, sv := range p.Subvolumes {
		mnt, rel, ov, err := m.subvolTarget(ctx, sv)
		if err != nil {
			failed = append(failed, sv+" (its snapshots couldn't be listed: "+err.Error()+")")
			continue
		}
		var mine []subvols.Snap
		for _, s := range ov.Snapshots {
			if ownBtrfs(s, rel, p.Name) && s.Created != nil {
				mine = append(mine, s)
			}
		}
		times := make([]time.Time, len(mine))
		for i, s := range mine {
			times[i] = *s.Created
		}
		keep := Keeps(times, p.Keep)
		for i, s := range mine {
			if keep[i] {
				continue
			}
			c := []string{"btrfs", "subvolume", "delete", mnt + "/" + s.Path}
			logf("$ " + strings.Join(c, " "))
			if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
				f := sv + "@" + path.Base(s.Path) + " (" + strings.TrimSpace(err.Error()) + ")"
				logf("Couldn't remove " + f)
				failed = append(failed, f)
				continue
			}
			n++
		}
	}
	return n, failed
}

// btrfsSnapshots lists the plan's subvolume snapshots, oldest first, named
// <pool>/<path>@<snapshot> like ZFS ones.
func (m *Manager) btrfsSnapshots(ctx context.Context, p config.SnapshotPlan) []Snapshot {
	var out []Snapshot
	for _, sv := range p.Subvolumes {
		_, rel, ov, err := m.subvolTarget(ctx, sv)
		if err != nil {
			continue
		}
		for _, s := range ov.Snapshots {
			if ownBtrfs(s, rel, p.Name) && s.Created != nil {
				out = append(out, Snapshot{Name: sv + "@" + path.Base(s.Path), Created: *s.Created})
			}
		}
	}
	return out
}
