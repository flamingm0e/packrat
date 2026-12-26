package snapshots

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Deleting ZFS snapshots someone picked (owner, 2026-12-18). A plan's run
// still removes only the plan's own, by its Keep; this is for the rest:
// another tool's (a whole group of them, by the start of their names, as
// the overview lists them), a deleted plan's, or single ones. It is always
// a review first, then the snapshots named in that review and nothing
// else: zfs destroy gets no -r, -R or -d, so a snapshot with a clone or a
// hold stays, and so does anything inside or depending on one.

// RemoveRequest picks the snapshots to delete: named ones, or a group.
type RemoveRequest struct {
	// Snapshots are full names, dataset@snapshot.
	Snapshots []string `json:"snapshots,omitempty"`
	// Group is the start of the names of another tool's snapshots, as in
	// the overview's Others ("autosnap_"): every snapshot in that group.
	Group string `json:"group,omitempty"`
	// Dataset, with Group: only that dataset's.
	Dataset string `json:"dataset,omitempty"`
	// Confirm must equal the plan's Confirm (apply).
	Confirm  string `json:"confirm,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// RemovePlan is what a removal will do.
type RemovePlan struct {
	// Snapshots that go, oldest first.
	Snapshots []Snapshot `json:"snapshots"`
	// Datasets they are of, with how many each loses.
	Datasets []RemoveDataset `json:"datasets"`
	Count    int             `json:"count"`
	// Used is the space only these snapshots hold, each on its own: the
	// least that is freed.
	Used int64 `json:"used_bytes"`
	// Kept are picked snapshots that stay, and why.
	Kept     []KeptSnapshot `json:"kept"`
	Commands []string       `json:"commands"`
	Pkr      string         `json:"pkr"`
	Notes    []string       `json:"notes,omitempty"`
	Warnings []string       `json:"warnings,omitempty"`
	// Blocked says why nothing can be removed ("" = it can).
	Blocked string `json:"blocked,omitempty"`
	// Confirm is what to type: the snapshot's name, or for several how
	// many there are.
	Confirm  string `json:"confirm"`
	Revision string `json:"revision"`
}

// RemoveDataset is one dataset's part of a removal.
type RemoveDataset struct {
	Name   string    `json:"name"`
	Count  int       `json:"count"`
	Used   int64     `json:"used_bytes"`
	Oldest time.Time `json:"oldest"`
	Newest time.Time `json:"newest"`
}

// KeptSnapshot is a picked snapshot that isn't removed.
type KeptSnapshot struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

// RemoveResult is what RemoveApply did.
type RemoveResult struct {
	OK      bool       `json:"ok"`
	Plan    RemovePlan `json:"plan"`
	Removed int        `json:"removed"`
	// Failed are snapshots zfs refused, each with why.
	Failed []string `json:"failed"`
	Log    []string `json:"log"`
	Error  string   `json:"error,omitempty"`
}

// removeBatch is how many snapshots of a dataset one zfs destroy names.
const removeBatch = 40

// maxNamed is the most snapshots one request may name.
const maxNamed = 500

// groupOf is the group the overview lists a snapshot under, by its name
// after @: what comes before its first digit. "" for a snapshot of a
// Packrat plan, which is in no group.
func groupOf(n string) string {
	if strings.HasPrefix(n, "packrat-") && (sys.OwnSnapshot(n) || sys.ReplSnapshot(n)) {
		return ""
	}
	if pre := leading.FindString(n); pre != "" {
		return pre
	}
	return "(starts with a digit)"
}

// held is a snapshot with what would make zfs refuse to destroy it.
type held struct {
	Snapshot
	refs   int
	clones string
}

func (m *Manager) listHeld(ctx context.Context) ([]held, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-t", "snapshot", "-o", "name,creation,used,userrefs,clones", "-s", "creation")
	if err != nil {
		return nil, err
	}
	var res []held
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 5 {
			continue
		}
		c, _ := strconv.ParseInt(f[1], 10, 64)
		u, _ := strconv.ParseInt(f[2], 10, 64)
		r, _ := strconv.Atoi(f[3])
		h := held{Snapshot: Snapshot{Name: f[0], Created: time.Unix(c, 0).In(tz.Local()), Used: u}, refs: r}
		if f[4] != "-" {
			h.clones = f[4]
		}
		res = append(res, h)
	}
	return res, nil
}

// RemovePlan works out a removal. Allowed in read-only mode.
func (m *Manager) RemovePlan(ctx context.Context, q RemoveRequest) (*RemovePlan, error) {
	pl, _, err := m.removePlan(ctx, q)
	return pl, err
}

// removePlan also returns the destroy commands: one per batch of a
// dataset's snapshots.
func (m *Manager) removePlan(ctx context.Context, q RemoveRequest) (*RemovePlan, [][]string, error) {
	switch {
	case q.Group == "" && len(q.Snapshots) == 0:
		return nil, nil, inputErr("which snapshots? Name them (dataset@snapshot), or give a group of another tool's snapshots")
	case q.Group != "" && len(q.Snapshots) > 0:
		return nil, nil, inputErr("name snapshots or give a group, not both")
	case q.Dataset != "" && q.Group == "":
		return nil, nil, inputErr("a dataset goes with a group: to delete single snapshots, name them (dataset@snapshot)")
	case q.Dataset != "" && !sys.DatasetName(q.Dataset):
		return nil, nil, inputErr("%q is not a dataset name", q.Dataset)
	case len(q.Snapshots) > maxNamed:
		return nil, nil, inputErr("at most %d snapshots at a time", maxNamed)
	}
	named := map[string]bool{}
	for _, n := range q.Snapshots {
		ds, snap, ok := strings.Cut(n, "@")
		if !ok || !sys.DatasetName(ds) || snap == "" || strings.ContainsAny(snap, "@,% \t") {
			return nil, nil, inputErr("%q is not a snapshot's name (dataset@snapshot)", n)
		}
		named[n] = true
	}
	all, err := m.listHeld(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("listing snapshots: %w", err)
	}
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, nil, err
	}
	pl := &RemovePlan{Snapshots: []Snapshot{}, Datasets: []RemoveDataset{}, Kept: []KeptSnapshot{}}
	byDS := map[string]*RemoveDataset{}
	names := map[string][]string{} // dataset → snapshot names after @, oldest first
	var order []string
	var sum []string // for the revision
	plans := map[string]int{}
	for _, s := range all {
		ds, n, _ := strings.Cut(s.Name, "@")
		if q.Group != "" {
			if groupOf(n) != q.Group || (q.Dataset != "" && ds != q.Dataset) {
				continue
			}
		} else if !named[s.Name] {
			continue
		}
		delete(named, s.Name)
		sum = append(sum, s.Name+" "+strconv.FormatInt(s.Created.Unix(), 10)+" "+strconv.Itoa(s.refs)+" "+s.clones)
		why := ""
		switch {
		case !sys.SnapshotName(n):
			why = "its name has characters Packrat won't pass to zfs destroy: remove it from a terminal"
		case s.clones != "":
			why = "a clone was made from it (" + s.clones + "): it stays while the clone exists"
		case s.refs > 0:
			why = "it has a hold (zfs holds " + s.Name + "): release it first"
		default:
			for _, r := range cfg.Replication {
				if sys.ReplSnapshotOf(r.Name, n) {
					why = "replication plan " + r.Name + " made it and continues from its newest: the plan removes its own"
				}
			}
		}
		if why != "" {
			pl.Kept = append(pl.Kept, KeptSnapshot{Name: s.Name, Why: why})
			continue
		}
		for _, p := range cfg.Snapshots {
			if own(s.Name, ds, p.Name) {
				plans[p.Name]++
			}
		}
		d := byDS[ds]
		if d == nil {
			d = &RemoveDataset{Name: ds, Oldest: s.Created}
			byDS[ds] = d
			order = append(order, ds)
		}
		d.Count++
		d.Used += s.Used
		d.Newest = s.Created
		names[ds] = append(names[ds], n)
		pl.Snapshots = append(pl.Snapshots, s.Snapshot)
		pl.Count++
		pl.Used += s.Used
	}
	if len(named) > 0 {
		var missing []string
		for n := range named {
			missing = append(missing, n)
		}
		sort.Strings(missing)
		return nil, nil, inputErr("no such snapshot: %s", shortList(missing))
	}
	if q.Group != "" && pl.Count+len(pl.Kept) == 0 {
		if q.Dataset != "" {
			return nil, nil, inputErr("%s has no snapshots whose names start with %s", q.Dataset, q.Group)
		}
		return nil, nil, inputErr("no snapshots have names that start with %s (pkr snapshot list shows the groups)", q.Group)
	}
	sort.Strings(order)
	var cmds [][]string
	for _, ds := range order {
		pl.Datasets = append(pl.Datasets, *byDS[ds])
		ns := names[ds]
		for i := 0; i < len(ns); i += removeBatch {
			cmds = append(cmds, []string{"zfs", "destroy", ds + "@" + strings.Join(ns[i:min(i+removeBatch, len(ns))], ",")})
		}
		switch {
		case len(ns) == 1:
			pl.Commands = append(pl.Commands, "zfs destroy "+ds+"@"+ns[0])
		case len(ns) <= removeBatch:
			pl.Commands = append(pl.Commands, fmt.Sprintf("zfs destroy %s@%s,…,%s    (%d snapshots, named one by one)", ds, ns[0], ns[len(ns)-1], len(ns)))
		default:
			pl.Commands = append(pl.Commands, fmt.Sprintf("zfs destroy %s@%s,…,%s    (%d snapshots, named one by one, %d at a time)", ds, ns[0], ns[len(ns)-1], len(ns), removeBatch))
		}
	}
	switch {
	case q.Group != "":
		pl.Pkr = "pkr snapshot remove --group " + shellWord(q.Group)
		if q.Dataset != "" {
			pl.Pkr += " --dataset " + q.Dataset
		}
	default:
		pl.Pkr = "pkr snapshot remove " + strings.Join(q.Snapshots, " ")
	}
	switch {
	case pl.Count == 0:
		pl.Blocked = "None of these can be removed."
		if len(pl.Kept) == 1 {
			pl.Blocked = "It can't be removed: " + pl.Kept[0].Why + "."
		}
	case pl.Count == 1:
		pl.Confirm = pl.Snapshots[0].Name
	default:
		pl.Confirm = strconv.Itoa(pl.Count)
	}
	if pl.Count > 0 {
		pl.Warnings = append(pl.Warnings, "This can't be undone: files that exist only in "+map[bool]string{true: "this snapshot", false: "these snapshots"}[pl.Count == 1]+" are gone for good.")
		pl.Notes = append(pl.Notes, "Frees at least "+sizeText(pl.Used)+": the space no other snapshot and no live file shares. Space that only the removed snapshots share between them is freed too.")
	}
	var mine []string
	for p, n := range plans {
		mine = append(mine, fmt.Sprintf("%d of snapshot plan %s", n, p))
	}
	if len(mine) > 0 {
		sort.Strings(mine)
		pl.Notes = append(pl.Notes, "Includes "+strings.Join(mine, ", ")+": the plan keeps running, with fewer to go back to until it has taken more.")
	}
	if len(pl.Kept) > 0 && pl.Count > 0 {
		pl.Notes = append(pl.Notes, fmt.Sprintf("%d %s, listed with why.", len(pl.Kept), map[bool]string{true: "picked snapshot stays", false: "picked snapshots stay"}[len(pl.Kept) == 1]))
	}
	h := sha256.New()
	b, _ := json.Marshal(struct {
		Q RemoveRequest
		S []string
		C [][]string
	}{RemoveRequest{Snapshots: q.Snapshots, Group: q.Group, Dataset: q.Dataset}, sum, cmds})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, cmds, nil
}

// shellWord quotes a group for the pkr line when it needs it.
func shellWord(s string) string {
	if strings.ContainsAny(s, " ()'\"$&;|<>*?") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// sizeText is a size for a note (binary units, as the UI shows them).
func sizeText(n int64) string {
	f := float64(n)
	for _, u := range []string{"B", "KiB", "MiB", "GiB", "TiB"} {
		if f < 1024 || u == "TiB" {
			if u == "B" {
				return strconv.FormatInt(n, 10) + " B"
			}
			return strconv.FormatFloat(f, 'f', 1, 64) + " " + u
		}
		f /= 1024
	}
	return ""
}

// RemoveApply removes the snapshots of the reviewed plan. A snapshot zfs
// refuses doesn't stop the others: after a batch fails, its snapshots go
// one at a time, and each one left is reported with why. Managing mode is
// checked by the caller and again by the host.
func (m *Manager) RemoveApply(ctx context.Context, q RemoveRequest) (*RemoveResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	pl, cmds, err := m.removePlan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	if pl.Blocked != "" {
		return nil, inputErr("%s", pl.Blocked)
	}
	if q.Confirm != pl.Confirm {
		if pl.Count == 1 {
			return nil, inputErr("type %s to confirm", pl.Confirm)
		}
		return nil, inputErr("type %s, the number of snapshots, to confirm", pl.Confirm)
	}
	defer m.all.Reset()
	res := &RemoveResult{Plan: *pl, OK: true, Failed: []string{}, Log: []string{}}
	logf := func(s string) { res.Log = append(res.Log, s) }
	var busySnaps []string
	reasons := map[string]string{}
	var failed []string
	for _, cmd := range cmds {
		ds, list, _ := strings.Cut(cmd[2], "@")
		snaps := strings.Split(list, ",")
		line := "$ " + strings.Join(cmd, " ")
		if len(snaps) > 3 {
			line = fmt.Sprintf("$ zfs destroy %s@%s,…,%s    (%d snapshots)", ds, snaps[0], snaps[len(snaps)-1], len(snaps))
		}
		logf(line)
		_, err := m.Host.Run(ctx, cmd[0], cmd[1:]...)
		if err == nil {
			res.Removed += len(snaps)
			continue
		}
		if len(snaps) > 1 {
			// zfs destroys a list all or nothing: one at a time instead
			logf("Couldn't remove them together; one at a time")
		}
		for _, s := range snaps {
			name := ds + "@" + s
			if len(snaps) > 1 {
				_, err = m.Host.Run(ctx, "zfs", "destroy", name)
			}
			if err == nil {
				res.Removed++
				continue
			}
			failed = append(failed, name)
			if busy(err) {
				busySnaps = append(busySnaps, name)
			} else {
				reasons[name] = zfsReason(err)
			}
		}
	}
	if len(busySnaps) > 0 {
		h := m.holders(busySnaps)
		for _, s := range busySnaps {
			// nothing tries again here: the prune's "next run" doesn't apply
			reasons[s] = strings.NewReplacer("; it's tried again next run", "").Replace(busyText(h[s]))
		}
	}
	for _, f := range failed {
		if r, ok := reasons[f]; ok {
			f += " (" + r + ")"
		}
		res.Failed = append(res.Failed, f)
		logf("Couldn't remove " + f)
	}
	if len(failed) > 0 {
		res.OK = false
		res.Error = fmt.Sprintf("removed %d of %d; couldn't remove %s", res.Removed, pl.Count, shortList(res.Failed))
	}
	return res, nil
}
