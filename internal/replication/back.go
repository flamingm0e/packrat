package replication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/copies"
	"packrat/internal/sys"
	"packrat/internal/systems"
)

// Bringing a copy back from a linked system (Phase 20, part 3): one
// restore point is sent back to a new dataset here, as a job. Never over a
// dataset that exists: comparing and swapping stays by hand.

// HeldSystem is a linked system and this NAS's copies there.
type HeldSystem struct {
	System string `json:"system"`
	Color  int    `json:"color"`
	// OK: its copies can be brought back now; Reason says why not.
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
	// Waits: its admin hasn't said yet whether the copies there, of an
	// earlier system with this NAS's name, are this NAS's.
	Waits    bool          `json:"waits,omitempty"`
	Datasets []HeldDataset `json:"datasets"`
}

// HeldDataset is a dataset's copies there. Plan: the plan here that sends
// it ("" none, as on a NAS that was reinstalled).
type HeldDataset struct {
	copies.HeldDataset
	Plan string `json:"plan,omitempty"`
}

// HeldView is every linked system's, and the pools a copy can go to.
type HeldView struct {
	Systems []HeldSystem  `json:"systems"`
	Pools   []copies.Pool `json:"pools"`
}

// Held asks the linked systems that store this NAS's copies what they have.
func (m *Manager) Held(ctx context.Context) (*HeldView, error) {
	b, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	v := &HeldView{Systems: []HeldSystem{}, Pools: m.pools(ctx)}
	ls := m.links()
	all := make([]*HeldSystem, len(ls))
	var wg sync.WaitGroup
	for k, l := range ls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			i := m.info(ctx, l.Name, true)
			if i.err == nil && !i.in.Allowed && !i.in.Waits && len(copyPlans(b.Replication, l.Name)) == 0 {
				return // it never had anything to do with copies
			}
			s := &HeldSystem{System: l.Name, Color: l.Color, Waits: i.in.Waits, Datasets: []HeldDataset{}}
			all[k] = s
			err := i.err
			if err == nil && !i.in.Allowed {
				err = notStored(l.Name, i.in)
			}
			var h copies.Held
			if err == nil {
				h, err = m.Linked.CopiesHeld(ctx, l.Name)
			}
			if err != nil {
				s.Reason = message(err)
				return
			}
			s.OK = true
			for _, d := range h.Datasets {
				s.Datasets = append(s.Datasets, HeldDataset{d, planOf(b.Replication, l.Name, d.Name)})
			}
		}()
	}
	wg.Wait()
	for _, s := range all {
		if s != nil {
			v.Systems = append(v.Systems, *s)
		}
	}
	return v, nil
}

// planOf is the plan here that sends the dataset called rel there.
func planOf(all []config.ReplicationPlan, system, rel string) string {
	top, inside, _ := strings.Cut(rel, "/")
	for _, p := range all {
		if p.Target.Kind != "linked" || p.Target.System != system || (inside != "" && !p.Recursive) {
			continue
		}
		if slices.ContainsFunc(p.Datasets, func(d string) bool { return path.Base(d) == top }) {
			return p.Name
		}
	}
	return ""
}

func (m *Manager) pools(ctx context.Context) []copies.Pool {
	ps := []copies.Pool{}
	out, _ := m.Host.Run(ctx, "zfs", "list", "-Hp", "-o", "name,available", "-d", "0")
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Split(l, "\t"); len(f) == 2 {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			ps = append(ps, copies.Pool{Name: f[0], Free: n})
		}
	}
	return ps
}

// BackRequest asks for one copy back.
type BackRequest struct {
	// Plan, or System: whose copies, or where they are.
	Plan   string `json:"plan,omitempty"`
	System string `json:"system,omitempty"`
	// Dataset: this NAS's name for it (tank/photos), or its name under the
	// copies (photos). With a plan of one dataset it can be left out.
	Dataset  string `json:"dataset,omitempty"`
	Copy     string `json:"copy,omitempty"` // the snapshot; "" is the newest
	As       string `json:"as,omitempty"`   // the new dataset; "" is a name Packrat makes
	Revision string `json:"revision,omitempty"`
}

// BackPart is a dataset that comes back.
type BackPart struct {
	From      string `json:"from"` // there, dataset@snapshot
	As        string `json:"as"`
	Size      int64  `json:"size_bytes"`
	Encrypted bool   `json:"encrypted"`
}

// BackPlan is what bringing a copy back will do.
type BackPlan struct {
	System  string     `json:"system"`
	Dataset string     `json:"dataset"` // this NAS's name for it, when known
	Copy    string     `json:"copy"`
	Created time.Time  `json:"created"`
	Newest  bool       `json:"newest"`
	As      string     `json:"as"`
	Parts   []BackPart `json:"parts"`
	Size    int64      `json:"size_bytes"`
	Free    int64      `json:"free_bytes"` // in the pool it goes to
	// Seconds: about how long, at the last run's speed (0: not known).
	Seconds int64 `json:"seconds,omitempty"`
	// Resumes: an earlier one was interrupted, and goes on.
	Resumes  bool     `json:"resumes"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Revision string   `json:"revision"`
}

// From is the copy there: dataset@snapshot.
func (p *BackPlan) From() string { return p.Parts[0].From }

// BackAs is the name a copy gets when none is given.
func BackAs(pool, dataset, system string) string {
	return pool + "/" + path.Base(dataset) + "-from-" + system
}

// PlanBack checks a request and says what it does. Allowed in read-only
// mode.
func (m *Manager) PlanBack(ctx context.Context, q BackRequest) (*BackPlan, error) {
	system, want := q.System, q.Dataset
	if q.Plan != "" {
		p, err := m.plan(q.Plan)
		if err != nil {
			return nil, err
		}
		if p.Target.Kind != "linked" {
			return nil, inputErr("%s's copies are on %s: Packrat brings copies back from linked systems only", p.Name, Where(p.Target))
		}
		if system != "" && system != p.Target.System {
			return nil, inputErr("%s sends its copies to %s, not %s", p.Name, p.Target.System, system)
		}
		system = p.Target.System
		if want == "" {
			if len(p.Datasets) > 1 {
				return nil, inputErr("%s has more than one dataset: choose one of %s", p.Name, strings.Join(p.Datasets, ", "))
			}
			want = p.Datasets[0]
		}
	}
	if system == "" || want == "" {
		return nil, inputErr("choose the linked system and the dataset to bring back")
	}
	if !slices.ContainsFunc(m.links(), func(l systems.Link) bool { return l.Name == system }) {
		return nil, inputErr("no linked system named %s", system)
	}
	i := m.info(ctx, system, true)
	if i.err == nil && !i.in.Allowed {
		i.err = notStored(system, i.in)
	}
	if i.err != nil {
		return nil, inputErr("%s", message(i.err))
	}
	held, err := m.Linked.CopiesHeld(ctx, system)
	if err != nil {
		return nil, inputErr("%s", message(err))
	}
	at := slices.IndexFunc(held.Datasets, func(d copies.HeldDataset) bool { return d.Source == want })
	if at < 0 {
		at = slices.IndexFunc(held.Datasets, func(d copies.HeldDataset) bool { return d.Name == want })
	}
	if b, err := m.Store.Backups(); at < 0 && err == nil {
		// a plan here that it wasn't told of yet
		at = slices.IndexFunc(held.Datasets, func(d copies.HeldDataset) bool {
			return d.Source == "" && d.Name == path.Base(want) && planOf(b.Replication, system, d.Name) != ""
		})
	}
	if at < 0 {
		return nil, inputErr("%s has no copies of %s", system, want)
	}
	d := held.Datasets[at]
	pl := &BackPlan{System: system, Dataset: d.Source, Commands: []string{}}
	if pl.Dataset == "" {
		pl.Dataset = want
	}
	c := 0
	if q.Copy != "" {
		if c = slices.IndexFunc(d.Copies, func(x copies.HeldCopy) bool { return x.Name == q.Copy }); c < 0 {
			return nil, inputErr("%s has no copy %s of %s now", system, q.Copy, want)
		}
	}
	pl.Copy, pl.Created, pl.Newest = d.Copies[c].Name, d.Copies[c].Created, c == 0
	pools := m.pools(ctx)
	if pl.As = q.As; pl.As == "" {
		pool, _, _ := strings.Cut(d.Source, "/")
		if len(pools) > 0 && !slices.ContainsFunc(pools, func(p copies.Pool) bool { return p.Name == pool }) {
			pool = pools[0].Name
		}
		pl.As = BackAs(pool, d.Name, system)
	}
	if err := m.backAs(ctx, pl, pools, held, d); err != nil {
		return nil, err
	}
	if err := scan(ctx, m.Host, system, i); err != nil {
		return nil, err
	}
	pl.Commands = append(pl.Commands, m.setUpCommands(system, i)...)
	t := reach(config.ReplTarget{Kind: "linked", System: system}, i)
	locked := false
	for _, p := range pl.Parts {
		pl.Size += p.Size
		locked = locked || p.Encrypted
		pl.Commands = append(pl.Commands, strings.Join(Zfs(t, sys.CopiesSend(p.From)...), " ")+" | zfs "+strings.Join(receiveArgs(p.As), " "))
	}
	if !pl.Parts[0].Encrypted {
		pl.Commands = append(pl.Commands, "zfs mount -R "+pl.As)
	}
	if !pl.Resumes && pl.Size > pl.Free {
		return nil, inputErr("the copy takes %s, and %s has %s free", size(pl.Size), pool(pl.As), size(pl.Free))
	}
	if m.Speed != nil && q.Plan != "" {
		if s := m.Speed(q.Plan); s > 0 {
			pl.Seconds = pl.Size / s
		}
	}
	pl.Notes = append(pl.Notes, "It arrives read-only and in no share. Look at the files first. To use it in place of the old one, rename the two datasets under Storage; Packrat doesn't swap them by itself. To write to it, run zfs set readonly=off on it.")
	if pl.Resumes {
		pl.Notes = append(pl.Notes, "Part of this copy arrived before: it goes on from there.")
	}
	if locked {
		pl.Notes = append(pl.Notes, "It's encrypted, and "+system+" never had its key: it arrives locked. Unlock it under Storage with the passphrase or key it has always had.")
	}
	if !pl.Newest {
		pl.Notes = append(pl.Notes, "This isn't the newest copy. A replication plan can go on from a dataset brought back only when it was the newest.")
	}
	pl.Pkr = "pkr replication bring-back"
	if q.Plan != "" {
		pl.Pkr += " " + q.Plan
	} else {
		pl.Pkr += " --from " + system
	}
	pl.Pkr += " --dataset " + pl.Dataset
	if !pl.Newest {
		pl.Pkr += " --snapshot " + pl.Copy
	}
	pl.Pkr += " --as " + pl.As
	b, _ := json.Marshal([]any{pl.System, pl.Parts, pl.Resumes, pl.Commands, pl.Pkr, pl.Notes})
	h := sha256.Sum256(b)
	pl.Revision = hex.EncodeToString(h[:])[:16]
	return pl, nil
}

// backAs checks where a copy goes, and which datasets come: the one asked
// for, and every one inside it that was copied in the same run.
func (m *Manager) backAs(ctx context.Context, pl *BackPlan, pools []copies.Pool, held copies.Held, d copies.HeldDataset) error {
	as := pl.As
	if !sys.ChildDataset(as) {
		return inputErr("%q isn't a dataset name: give a pool and a new name, like tank/photos-from-%s", as, pl.System)
	}
	k := slices.IndexFunc(pools, func(p copies.Pool) bool { return p.Name == pool(as) })
	if k < 0 {
		return inputErr("there is no ZFS pool %s here", pool(as))
	}
	pl.Free = pools[k].Free
	if strings.HasPrefix(as+"/", pool(as)+"/"+sys.CopiesParent+"/") {
		return inputErr("%s/%s is for the copies linked systems store here: choose another name", pool(as), sys.CopiesParent)
	}
	if up := path.Dir(as); up != pool(as) {
		if there, err := exists(ctx, m.Host, up); err != nil {
			return err
		} else if !there {
			return inputErr("%s doesn't exist: the new dataset goes in a pool or a dataset that does", up)
		}
	}
	for _, x := range held.Datasets {
		inside, ok := strings.CutPrefix(x.Name+"/", d.Name+"/")
		if !ok {
			continue
		}
		c := slices.IndexFunc(x.Copies, func(c copies.HeldCopy) bool { return c.Name == pl.Copy })
		if c < 0 {
			continue
		}
		pl.Parts = append(pl.Parts, BackPart{From: x.Dataset + "@" + pl.Copy, As: strings.TrimSuffix(as+"/"+inside, "/"), Size: x.Copies[c].Size, Encrypted: x.Encrypted})
	}
	left := false
	for i, p := range pl.Parts {
		st, err := partState(ctx, m.Host, p.From, p.As)
		switch {
		case err != nil && i == 0:
			return inputErr("%s", strings.TrimPrefix(err.Error(), ErrInput.Error()+": "))
		case err != nil:
			return err
		}
		if i == 0 && st == partNone {
			return nil
		}
		left = left || st != partDone
	}
	if !left {
		return inputErr("%s exists: that copy was brought back already", as)
	}
	pl.Resumes = true
	return nil
}

func exists(ctx context.Context, h sys.Runner, ds string) (bool, error) {
	_, err := h.Run(ctx, "zfs", "list", "-H", "-o", "name", ds)
	var ee *sys.ExitError
	if errors.As(err, &ee) && strings.Contains(ee.Stderr, "does not exist") {
		return false, nil
	}
	return err == nil, err
}

const (
	partNone = iota // nothing there: the whole copy is sent
	partHalf        // interrupted: it goes on
	partDone        // it's there
)

// partState is how much of the copy from is here as the dataset as.
// Anything else called that is an error: nothing is received over it.
func partState(ctx context.Context, h sys.Runner, from, as string) (int, error) {
	there, err := exists(ctx, h, as)
	if err != nil || !there {
		return partNone, err
	}
	if tok := localToken(ctx, h, as); tok != "" {
		if sys.ResumeCopy(tok) == from {
			return partHalf, nil
		}
		return 0, fmt.Errorf("%s holds part of another copy: choose another name, or destroy it under Storage", as)
	}
	_, snap, _ := strings.Cut(from, "@")
	out, err := h.Run(ctx, "zfs", sys.ReplListArgs(as)...)
	if err != nil {
		return 0, err
	}
	// the dataset the copy was made of has that snapshot too, so what was
	// brought back is told by being read-only
	ro, err := h.Run(ctx, "zfs", "get", "-H", "-o", "value", "readonly", as)
	if err != nil {
		return 0, err
	}
	for _, l := range strings.Split(string(out), "\n") {
		if n, _, _ := strings.Cut(l, "\t"); n == as+"@"+snap && strings.TrimSpace(string(ro)) == "on" {
			return partDone, nil
		}
	}
	return 0, fmt.Errorf("%s exists already, and a copy only comes back to a new dataset: choose another name", as)
}

func localToken(ctx context.Context, h sys.Runner, ds string) string {
	out, err := h.Run(ctx, "zfs", "get", "-H", "-o", "value", "receive_resume_token", ds)
	if t := strings.TrimSpace(string(out)); err == nil && t != "-" {
		return t
	}
	return ""
}

// RunBack brings the copy from (dataset@snapshot on system) back as the
// new dataset as (packratd -bring-back, in the job's unit).
func RunBack(ctx context.Context, h RunHost, l Linked, system, from, as string, out func(string)) error {
	r := &run{ctx: ctx, h: h, out: out, p: config.ReplicationPlan{Target: config.ReplTarget{Kind: "linked", System: system}}}
	i := linkedInfo{}
	i.in, i.host, i.err = l.CopyInfo(ctx, system)
	if i.err == nil && !i.in.Allowed {
		i.err = notStored(system, i.in)
	}
	if i.err != nil {
		return errors.New(message(i.err))
	}
	if err := setUp(ctx, h, l, system, i, out); err != nil {
		return err
	}
	r.p.Target = reach(r.p.Target, i)
	held, err := l.CopiesHeld(ctx, system)
	if err != nil {
		return errors.New(message(err))
	}
	ds, snap, _ := strings.Cut(from, "@")
	var parts []BackPart
	for _, d := range held.Datasets { // a dataset comes before the ones inside it
		inside, ok := strings.CutPrefix(d.Dataset+"/", ds+"/")
		if ok && slices.ContainsFunc(d.Copies, func(c copies.HeldCopy) bool { return c.Name == snap }) {
			parts = append(parts, BackPart{From: d.Dataset + "@" + snap, As: strings.TrimSuffix(as+"/"+inside, "/"), Encrypted: d.Encrypted})
		}
	}
	if len(parts) == 0 || parts[0].From != from {
		return fmt.Errorf("%s no longer has this copy: it removes old ones by the plan's keep rules", system)
	}
	r.parts = len(parts)
	for k, p := range parts {
		r.part = k
		if err := r.back(p); err != nil {
			return fmt.Errorf("%s: %w", p.As, err)
		}
	}
	res := fmt.Sprintf("%sBrought back %s from %s as %s: %s sent", ResultLine, path.Base(ds), system, as, size(r.sent))
	if parts[0].Encrypted {
		out(res + ". It's locked: unlock it under Storage")
		return nil
	}
	if err := r.cmd([]string{"zfs", "mount", "-R", as}); err != nil {
		out(WarningLine + "it isn't mounted: " + err.Error())
	}
	out(res)
	return nil
}

// How often a lost connection is tried again, and how long after.
var (
	backTries = 10
	backWait  = 30 * time.Second
)

// back brings one dataset, going on after a lost connection.
func (r *run) back(p BackPart) error {
	for try := 1; ; try++ {
		st, err := partState(r.ctx, r.h, p.From, p.As)
		if err != nil {
			return err
		}
		send := sys.CopiesSend(p.From)
		switch st {
		case partDone:
			r.out("  " + p.As + " is here already")
			return nil
		case partHalf:
			r.out("Part of " + p.As + " arrived before: going on from there")
			send = sys.CopiesResume(localToken(r.ctx, r.h, p.As))
		}
		before := r.sent
		err = r.pipe(Zfs(r.p.Target, send...), append([]string{"zfs"}, receiveArgs(p.As)...))
		if err == nil || !r.lost || try >= backTries {
			return err
		}
		r.sent = before
		r.out(fmt.Sprintf("%v. Trying again in %s", err, backWait))
		select {
		case <-r.ctx.Done():
			return errors.New("stopped: what arrived so far is kept")
		case <-time.After(backWait):
		}
	}
}

// RunSpeed is a run's bytes a second, from what its result says it sent
// (0: too little to tell).
func RunSpeed(result string, took time.Duration) int64 {
	_, rest, ok := strings.Cut(result, ": ")
	f := strings.Fields(rest)
	if !ok || len(f) < 3 || f[2] != "sent" || took < time.Second {
		return 0
	}
	n, err := strconv.ParseFloat(f[0], 64)
	mul := map[string]float64{"MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40}[f[1]]
	if err != nil || n*mul < 100<<20 {
		return 0
	}
	return int64(n * mul / took.Seconds())
}
