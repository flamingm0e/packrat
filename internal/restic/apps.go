package restic

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"packrat/internal/appdata"
	"packrat/internal/config"
	"packrat/internal/mounts"
	"packrat/internal/tz"
)

// Stacks in a restic plan (Phase 18 part 3; design canvas/nas-recovery/
// AppsPlan). A plan names stacks; what they use is looked up at each run, so
// a volume added since is in the next backup.

// StackReview is what a plan takes of a stack.
type StackReview struct {
	Name    string   `json:"name"`
	Folders []string `json:"folders"`
	LeftOut []string `json:"left_out"`
	Stop    bool     `json:"stop"`
	// Note says what the backup means for it; Warn when its data may not be
	// usable, or it's down for as long as the backup reads it.
	Note string `json:"note"`
	Warn bool   `json:"warn,omitempty"`
	// Missed is data the plan can't take.
	Missed []string `json:"missed,omitempty"`
}

func whatOf(p config.ResticPlan) string {
	var names []string
	for _, s := range p.Stacks {
		names = append(names, s.Name)
	}
	parts := slices.Clone(p.Sources)
	if len(names) > 0 {
		parts = append(parts, map[bool]string{true: "the stack ", false: "the stacks "}[len(names) == 1]+strings.Join(names, ", "))
	}
	return strings.Join(parts, ", ")
}

// stackArgs are the pkr flags for a plan's stacks. leave and take are what
// differs from what a new plan would take, as stack:folder.
func stackArgs(stacks []config.PlanStack, leave, take []string) string {
	var names, stop []string
	for _, s := range stacks {
		names = append(names, s.Name)
		if s.Stop {
			stop = append(stop, s.Name)
		}
	}
	a := " --stacks " + strings.Join(names, ",")
	for _, x := range []struct {
		flag string
		l    []string
	}{{"--stop", stop}, {"--leave-out", leave}, {"--take", take}} {
		if len(x.l) > 0 {
			a += " " + x.flag + " " + strings.Join(x.l, ",")
		}
	}
	return a
}

// stackCommands is a run with stacks, for people: which snapshots it takes
// is known once it starts.
func stackCommands(p config.ResticPlan, backup string) []string {
	var out []string
	for _, s := range p.Stacks {
		if s.Stop {
			out = append(out, "docker compose -p "+s.Name+" … stop   (if it runs; started again after the snapshot, or after the backup)")
		}
	}
	vols := []string{}
	for _, s := range p.Stacks {
		for _, f := range s.Folders {
			if !strings.HasPrefix(f, "/") {
				vols = append(vols, f)
			}
		}
	}
	if len(vols) > 0 {
		backup += "   (and the Docker volumes " + strings.Join(vols, ", ") + ")"
	}
	return append(out, "zfs snapshot …, btrfs subvolume snapshot …   (of the stacks’ folders, where they can; deleted afterwards)", backup)
}

func (m *Manager) appData(ctx context.Context, plan string) (map[string]appdata.Stack, error) {
	if m.AppData == nil {
		return nil, inputErr("Docker isn't set up here, so there are no stacks to back up")
	}
	ss, err := m.AppData(ctx, plan, false)
	if err != nil {
		return nil, err
	}
	out := map[string]appdata.Stack{}
	for _, s := range ss {
		out[s.Name] = s
	}
	return out, nil
}

// reviewStacks settles what a plan takes of each stack, and says what its
// backup means for the stack.
func (m *Manager) reviewStacks(ctx context.Context, p *config.ResticPlan, was map[string]string, pl *Plan) error {
	if len(p.Stacks) == 0 {
		p.Stacks = nil
		return nil
	}
	have, err := m.appData(ctx, p.Name)
	if err != nil {
		return err
	}
	var stacks []config.PlanStack
	var leave, take []string
	for _, ps := range p.Stacks {
		if slices.ContainsFunc(stacks, func(o config.PlanStack) bool { return o.Name == ps.Name }) {
			continue
		}
		s, ok := have[ps.Name]
		if !ok {
			return inputErr("Packrat doesn't manage a stack called %s: adopt it first (Docker, or pkr stack adopt %s)", ps.Name, ps.Name)
		}
		if s.Problem != "" {
			return inputErr("the stack %s can't be read: %s", ps.Name, s.Problem)
		}
		n := config.PlanStack{Name: ps.Name, Stop: ps.Stop}
		var taken []appdata.Part
		for _, x := range s.Parts {
			in, _ := appdata.Picks(ps, x)
			switch {
			case in && !x.In:
				take = append(take, ps.Name+":"+x.ID)
			case !in && x.In:
				leave = append(leave, ps.Name+":"+x.ID)
			}
			if !in {
				n.LeftOut = append(n.LeftOut, x.ID)
				continue
			}
			n.Folders = append(n.Folders, x.ID)
			taken = append(taken, x)
			if p.Repo.Kind == "local" && appdata.Under(p.Repo.Path, x.Path) {
				return inputErr("the repository %s can't be inside a folder the plan backs up (%s, of the stack %s)", p.Repository, x.ID, ps.Name)
			}
			if x.Kind == appdata.Folder {
				id, warn, err := mounts.Review(ctx, m.Host, x.Path, was[x.Path])
				if err != nil {
					return inputErr("%v", err)
				}
				if warn != "" && was[x.Path] != "" { // on the system disk: the stack's note says so
					pl.Warnings = append(pl.Warnings, warn)
				}
				p.SourceFS[x.Path] = id
				continue
			}
			mt, err := mounts.Of(ctx, m.Host, x.Path)
			if err != nil {
				return inputErr("%v", err)
			}
			p.SourceFS[x.Path] = mt.String()
		}
		if len(n.Folders) == 0 {
			return inputErr("pick at least one folder of the stack %s, or leave the stack out", ps.Name)
		}
		r := StackReview{Name: n.Name, Folders: n.Folders, LeftOut: append([]string{}, n.LeftOut...), Stop: n.Stop, Missed: s.Missed}
		r.Note, r.Warn = appdata.Note(s, taken, n.Stop)
		pl.Stacks = append(pl.Stacks, r)
		stacks = append(stacks, n)
	}
	p.Stacks = stacks
	pl.stackArgs = stackArgs(stacks, leave, take)
	return nil
}

// StackStops lists the stacks a plan stops during its backup.
func (m *Manager) StackStops(name string) []string {
	p, err := m.plan(name)
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range p.Stacks {
		if s.Stop {
			out = append(out, s.Name)
		}
	}
	return out
}

// Apps works out a run of a plan with stacks: what restic reads, the
// snapshots for it, and which stacks stop. Nil for a plan without any. A
// stack that is gone, or a folder whose disk is away, fails the run: a
// backup without them would push the good ones out (#393).
func (m *Manager) Apps(ctx context.Context, name string, job int64) (*appdata.Run, error) {
	p, err := m.plan(name)
	if err != nil {
		return nil, err
	}
	if len(p.Stacks) == 0 {
		return nil, nil
	}
	if err := m.checkSources(p); err != nil {
		return nil, err
	}
	have, err := m.appData(ctx, p.Name)
	if err != nil {
		return nil, err
	}
	mi, err := m.Host.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	pl := &appdata.Placer{Mounts: appdata.ParseMounts(string(mi)), Subvols: appdata.Subvols(ctx, m.Host), Name: appdata.SnapName(job, tz.Stamp(m.now()))}
	run := &appdata.Run{}
	paths := slices.Clone(p.Sources)
	const kept = ". Nothing was backed up, and the old snapshots stay"
	for _, ps := range p.Stacks {
		s, ok := have[ps.Name]
		if !ok {
			return nil, inputErr("the stack %s isn't managed here any more: take it out of the plan, or adopt it again%s", ps.Name, kept)
		}
		if s.Problem != "" {
			return nil, inputErr("the stack %s can't be read: %s%s", ps.Name, s.Problem, kept)
		}
		for _, f := range ps.Folders {
			if slices.Contains(s.Gone, f) {
				return nil, inputErr("%s, which the stack %s uses, doesn't exist: is its disk mounted?%s", f, ps.Name, kept)
			}
		}
		early, any := true, false
		for _, x := range s.Parts {
			in, known := appdata.Picks(ps, x)
			switch {
			case !in && !known:
				run.Log = append(run.Log, ps.Name+" also uses "+x.ID+" since the plan was saved: left out ("+x.Why+")")
			case in && !known:
				run.Log = append(run.Log, ps.Name+" also uses "+x.ID+" since the plan was saved: backed up too")
			}
			if !in {
				continue
			}
			if p.Repo.Kind == "local" && appdata.Under(p.Repo.Path, x.Path) {
				return nil, inputErr("the repository %s is inside %s, which the stack %s uses%s", p.Repository, x.ID, ps.Name, kept)
			}
			if was := p.SourceFS[x.Path]; was != "" || x.Kind == appdata.Folder {
				if _, err := mounts.Check(ctx, m.Host, x.Path, was); err != nil {
					if known {
						return nil, inputErr("%v%s", err, kept)
					}
					// new, and on the system disk: perhaps a disk that isn't mounted
					run.Warn = append(run.Warn, x.ID+" of "+ps.Name+" is new and was left out: "+err.Error())
					continue
				}
			}
			at := pl.At(x.Path)
			for _, sn := range at.Snaps {
				if !slices.Contains(run.Snaps, sn) {
					run.Snaps = append(run.Snaps, sn)
				}
			}
			for _, b := range at.Binds {
				if !slices.Contains(run.Binds, b) {
					run.Binds = append(run.Binds, b)
				}
			}
			paths, any = append(paths, x.Path), true
			early = early && at.Live == ""
		}
		if !any {
			return nil, inputErr("nothing the plan takes of the stack %s is there any more%s", ps.Name, kept)
		}
		if !ps.Stop {
			continue
		}
		if len(s.Services) == 0 {
			run.Log = append(run.Log, ps.Name+" isn’t running: nothing to stop")
			continue
		}
		run.Stacks = append(run.Stacks, appdata.Stop{Name: ps.Name, Files: s.Files, Services: s.Services, Early: early})
	}
	run.Paths = appdata.Outermost(paths)
	return run, nil
}

// AppsStep is the restic backup of a run, and the credentials file its unit
// loads.
func (m *Manager) AppsStep(name string, paths []string) ([]string, string, error) {
	p, err := m.plan(name)
	if err != nil {
		return nil, "", err
	}
	if len(paths) == 0 {
		return nil, "", fmt.Errorf("nothing to back up")
	}
	p.Sources, p.Stacks = paths, nil
	return append([]string{of(p.Repo).name()}, m.backupOf(p)...), envFile(p), nil
}
