// Package gone updates the backup plans and sync jobs when a ZFS dataset
// or a Btrfs subvolume is deleted (owner, 2026-12-07), so none is left
// pointing at what no longer exists: what was on it is taken out of each
// plan, and a plan with nothing left (or whose repository or copies were
// on it) is removed. Destroying a whole pool does the same in package
// manage.
package gone

import (
	"slices"
	"strings"

	"packrat/internal/config"
)

// Gone is what a delete takes away, each with everything inside it.
type Gone struct {
	Datasets  []string // ZFS datasets
	Subvolume string   // a Btrfs subvolume, as <pool>/<path>
	Paths     []string // folders (the mount points of what's deleted)
}

func under(p, top string) bool {
	top = strings.TrimSuffix(top, "/")
	return top != "" && (p == top || strings.HasPrefix(p, top+"/"))
}

func (g Gone) dataset(ds string) bool {
	return slices.ContainsFunc(g.Datasets, func(d string) bool { return under(ds, d) })
}

func (g Gone) subvolume(sv string) bool { return g.Subvolume != "" && under(sv, g.Subvolume) }

func (g Gone) path(p string) bool {
	return strings.HasPrefix(p, "/") && slices.ContainsFunc(g.Paths, func(t string) bool { return t != "" && t != "-" && strings.HasPrefix(t, "/") && under(p, t) })
}

// Apply returns the plans and jobs without what's gone, and what changed
// in each (lines like "- snapshot plan hourly" and
// "~ restic plan offsite: - /tank/photos").
func (g Gone) Apply(b config.Backups, y config.Syncs) (config.Backups, config.Syncs, []string, []string) {
	var bl, yl []string
	nb, ny := b, y
	nb.Snapshots, nb.Restic, nb.Replication = nil, nil, nil
	ny.Rsync, ny.Rclone = nil, nil
	keepOf := func(l []string, gone func(string) bool) ([]string, []string) {
		var keep, lost []string
		for _, x := range l {
			if gone(x) {
				lost = append(lost, x)
			} else {
				keep = append(keep, x)
			}
		}
		return keep, lost
	}
	for _, p := range b.Snapshots {
		ds, lostDS := keepOf(p.Datasets, g.dataset)
		sv, lostSV := keepOf(p.Subvolumes, g.subvolume)
		lost := append(lostDS, lostSV...)
		switch {
		case len(lost) == 0:
			nb.Snapshots = append(nb.Snapshots, p)
		case len(ds)+len(sv) == 0:
			bl = append(bl, "- snapshot plan "+p.Name)
		default:
			bl = append(bl, "~ snapshot plan "+p.Name+": - "+strings.Join(lost, ", - "))
			p.Datasets, p.Subvolumes = ds, sv
			nb.Snapshots = append(nb.Snapshots, p)
		}
	}
	for _, p := range b.Restic {
		src, lost := keepOf(p.Sources, g.path)
		repoGone := p.Repo.Kind == "local" && g.path(p.Repo.Path)
		switch {
		case len(lost) == 0 && !repoGone:
			nb.Restic = append(nb.Restic, p)
		case repoGone:
			bl = append(bl, "- "+p.Repo.Tool()+" plan "+p.Name+" (its repository "+p.Repo.Path+" is deleted)")
		case len(src) == 0 && len(p.Stacks) == 0:
			bl = append(bl, "- "+p.Repo.Tool()+" plan "+p.Name+" (its repository and snapshots stay)")
		default:
			bl = append(bl, "~ "+p.Repo.Tool()+" plan "+p.Name+": - "+strings.Join(lost, ", - "))
			p.Sources = src
			nb.Restic = append(nb.Restic, p)
		}
	}
	// a folder repository that's deleted goes too (its plans went above)
	nb.Repos = nil
	for _, r := range b.Repos {
		if r.Repo.Kind == "local" && g.path(r.Repo.Path) {
			more := ""
			if b.SettingsUses(r.Name) {
				more = "; this NAS's settings are no longer backed up there"
			}
			bl = append(bl, "- "+r.Repo.Tool()+" repository "+r.Name+" (its folder "+r.Repo.Path+" is deleted"+more+")")
			continue
		}
		nb.Repos = append(nb.Repos, r)
	}
	// a second copy needs both its repositories (Phase 24)
	nb.Copies = nil
	for _, c := range b.Copies {
		_, from := nb.Repo(c.From)
		_, to := nb.Repo(c.To)
		if from && to {
			nb.Copies = append(nb.Copies, c)
			continue
		}
		bl = append(bl, "- restic copy "+c.Name+" ("+c.From+" to "+c.To+")")
	}
	for _, p := range b.Replication {
		ds, lost := keepOf(p.Datasets, g.dataset)
		sv, lostSV := keepOf(p.Subvolumes, g.subvolume)
		lost = append(lost, lostSV...)
		copiesGone := p.Target.Kind == "local" && (g.dataset(p.Target.Dataset) || g.path(p.Target.Path))
		switch {
		case len(lost) == 0 && !copiesGone:
			nb.Replication = append(nb.Replication, p)
		case copiesGone:
			bl = append(bl, "- replication plan "+p.Name+" (its copies in "+p.Target.Place()+" are deleted)")
		case len(ds)+len(sv) == 0:
			bl = append(bl, "- replication plan "+p.Name+" (its copies on the target stay)")
		default:
			bl = append(bl, "~ replication plan "+p.Name+": - "+strings.Join(lost, ", - "))
			p.Datasets, p.Subvolumes = ds, sv
			nb.Replication = append(nb.Replication, p)
		}
	}
	for _, j := range y.Rsync {
		if g.path(j.Local) {
			yl = append(yl, "- rsync job "+j.Name)
			continue
		}
		ny.Rsync = append(ny.Rsync, j)
	}
	for _, j := range y.Rclone {
		if g.path(j.From) || g.path(j.To) {
			yl = append(yl, "- rclone job "+j.Name)
			continue
		}
		ny.Rclone = append(ny.Rclone, j)
	}
	// a plan that ran after an rclone job removed here goes back to Manual
	// (#215); only one removed now: a job this call wasn't given isn't gone
	// (#252)
	removed := func(name string) bool {
		return slices.ContainsFunc(y.Rclone, func(j config.RcloneJob) bool { return j.Name == name }) &&
			!slices.ContainsFunc(ny.Rclone, func(j config.RcloneJob) bool { return j.Name == name })
	}
	for i, p := range nb.Restic {
		if p.Every == "after" && removed(p.After) {
			bl = append(bl, "~ "+p.Repo.Tool()+" plan "+p.Name+": runs after rclone job "+p.After+", which is removed: now Manual")
			nb.Restic[i].Every, nb.Restic[i].After = "manual", ""
		}
	}
	return nb, ny, bl, yl
}

// Move is a ZFS dataset rename, and the folders that move with it. The
// backup plans and sync jobs follow it (a Btrfs subvolume's rename follows
// them in package subvols).
type Move struct {
	// From and To: the dataset, with everything inside it.
	From, To string
	// Paths: each mount point in the renamed tree → where it is after
	// ("" or the same path: it stays where it is, a mountpoint set on the
	// dataset itself).
	Paths map[string]string
}

func (mv Move) dataset(ds string) (string, bool) {
	if under(ds, mv.From) {
		return mv.To + strings.TrimPrefix(ds, mv.From), true
	}
	return ds, false
}

// path finds the deepest mount point p is under: p moves with it, or not.
func (mv Move) path(p string) (string, bool) {
	if !strings.HasPrefix(p, "/") {
		return p, false
	}
	best := ""
	for k := range mv.Paths {
		if strings.HasPrefix(k, "/") && under(p, k) && len(k) > len(best) {
			best = k
		}
	}
	if to := mv.Paths[best]; best != "" && to != "" && to != best {
		return to + strings.TrimPrefix(p, best), true
	}
	return p, false
}

// Apply returns the plans and jobs following the rename, and what changed
// in each ("snapshot plan hourly: tank/a → tank/b").
func (mv Move) Apply(b config.Backups, y config.Syncs) (config.Backups, config.Syncs, []string, []string) {
	var bl, yl []string
	each := func(what string, l []string, f func(string) (string, bool)) []string {
		out := slices.Clone(l)
		for i, x := range out {
			if n, ok := f(x); ok {
				out[i] = n
				bl = append(bl, what+": "+x+" → "+n)
			}
		}
		return out
	}
	b.Snapshots = slices.Clone(b.Snapshots)
	for i, p := range b.Snapshots {
		p.Datasets = each("snapshot plan "+p.Name, p.Datasets, mv.dataset)
		b.Snapshots[i] = p
	}
	b.Restic = slices.Clone(b.Restic)
	for i, p := range b.Restic {
		p.Sources = each(p.Repo.Tool()+" plan "+p.Name, p.Sources, mv.path)
		p.Stacks = slices.Clone(p.Stacks)
		for k, s := range p.Stacks {
			s.Folders = each(p.Repo.Tool()+" plan "+p.Name+", stack "+s.Name, s.Folders, mv.path)
			s.LeftOut = each(p.Repo.Tool()+" plan "+p.Name+", stack "+s.Name, s.LeftOut, mv.path)
			p.Stacks[k] = s
		}
		b.Restic[i] = p
	}
	// a folder repository moves once, for every plan that uses it (Phase 13)
	b.Repos = slices.Clone(b.Repos)
	for i, r := range b.Repos {
		if r.Repo.Kind == "local" {
			if n, ok := mv.path(r.Repo.Path); ok {
				bl = append(bl, r.Repo.Tool()+" repository "+r.Name+": "+r.Repo.Path+" → "+n)
				r.Repo.Path = n
			}
		}
		b.Repos[i] = r
	}
	b.Replication = slices.Clone(b.Replication)
	for i, p := range b.Replication {
		p.Datasets = each("replication plan "+p.Name, p.Datasets, mv.dataset)
		if p.Target.Kind == "local" {
			if n, ok := mv.dataset(p.Target.Dataset); ok {
				bl = append(bl, "replication plan "+p.Name+": copies in "+p.Target.Dataset+" → "+n)
				p.Target.Dataset = n
			}
		}
		b.Replication[i] = p
	}
	y.Rsync = slices.Clone(y.Rsync)
	for i, j := range y.Rsync {
		if n, ok := mv.path(j.Local); ok {
			yl = append(yl, "sync job "+j.Name+": "+j.Local+" → "+n)
			j.Local = n
			if j.Direction == "pull" {
				j.SourceFS = "" // mounted elsewhere now: the next run records where
			}
		}
		y.Rsync[i] = j
	}
	y.Rclone = slices.Clone(y.Rclone)
	for i, j := range y.Rclone {
		if _, ok := mv.path(j.Guarded()); ok {
			j.SourceFS = "" // it's mounted elsewhere now: the next run records where
		}
		for _, e := range []*string{&j.From, &j.To} {
			if n, ok := mv.path(*e); ok {
				yl = append(yl, "rclone job "+j.Name+": "+*e+" → "+n)
				*e = n
			}
		}
		y.Rclone[i] = j
	}
	return b, y, bl, yl
}

// Follower is a change the plans and jobs follow: Gone, Move, or a
// FollowFunc.
type Follower interface {
	Apply(config.Backups, config.Syncs) (config.Backups, config.Syncs, []string, []string)
}

// FollowFunc makes a function a Follower.
type FollowFunc func(config.Backups, config.Syncs) (config.Backups, config.Syncs, []string, []string)

// Apply calls f.
func (f FollowFunc) Apply(b config.Backups, y config.Syncs) (config.Backups, config.Syncs, []string, []string) {
	return f(b, y)
}

// UpdateBackups applies f to backups.toml as it is when it's written,
// under the store's lock, so a plan saved meanwhile stays (#169). It
// returns what changed (nothing written when nothing did).
func UpdateBackups(s *config.Store, f Follower) ([]string, error) {
	// the sync jobs as they are: a plan that runs after an rclone job this
	// removes goes back to Manual, and only such a plan (#252)
	y, err := s.Syncs()
	if err != nil {
		return nil, err
	}
	var lines []string
	err = s.UpdateBackups(func(b *config.Backups) (bool, error) {
		nb, _, bl, _ := f.Apply(*b, y)
		lines, *b = bl, nb
		return len(bl) > 0, nil
	})
	if err != nil {
		return nil, err
	}
	return lines, nil
}

// UpdateSyncs applies f to syncs.toml as it is when it's written, under
// the store's lock, so a job saved meanwhile stays (#169). It returns
// what changed (nothing written when nothing did).
func UpdateSyncs(s *config.Store, f Follower) ([]string, error) {
	var lines []string
	err := s.UpdateSyncs(func(y *config.Syncs) (bool, error) {
		_, ny, _, yl := f.Apply(config.Backups{}, *y)
		lines, *y = yl, ny
		return len(yl) > 0, nil
	})
	if err != nil {
		return nil, err
	}
	return lines, nil
}
