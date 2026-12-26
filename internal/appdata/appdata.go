// Package appdata is what a restic plan needs to back up a stack (Phase 18
// part 3): the folders and volumes its containers use, which of them can be
// read from a snapshot, and the run that takes the snapshots and stops and
// starts the stacks that ask for it.
package appdata

import (
	"slices"
	"strings"

	"packrat/internal/config"
)

// The kinds of a Part.
const (
	Compose = "compose" // the folder with its compose file
	Folder  = "folder"
	Volume  = "volume"
)

// Stack is a managed stack as a backup sees it.
type Stack struct {
	Name     string `json:"name"`
	Database bool   `json:"database"`
	// Problem: why it can't be backed up now (its compose file can't be read).
	Problem string `json:"problem,omitempty"`
	Parts   []Part `json:"parts"`
	// Missed is data a plan can't take, in sentences.
	Missed []string `json:"missed,omitempty"`
	// Gone are folders its containers use that don't exist now.
	Gone []string `json:"-"`
	// Services are the ones that run now, Files its compose files.
	Services []string `json:"-"`
	Files    []string `json:"-"`
}

// Part is one folder or volume of a stack.
type Part struct {
	// ID names it in a plan: a folder's path, or a volume's name.
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Path is what restic reads.
	Path string `json:"path"`
	// In: a new plan takes it. Why says why not, or what else there is to
	// know ("used by 3 stacks").
	In  bool   `json:"in"`
	Why string `json:"why,omitempty"`
	// Plan: another restic plan that backs it up already.
	Plan string `json:"plan,omitempty"`
	// Live: why it can't be in a snapshot ("" when it can): it's read while
	// it changes, unless the stack is stopped.
	Live string `json:"live,omitempty"`
	// Bytes: its size, when known; Partial: at least that.
	Bytes   *int64 `json:"bytes,omitempty"`
	Partial bool   `json:"partial,omitempty"`
}

// Picks reports whether a plan's stack takes the part: as it was reviewed,
// or, for one the review didn't have, as a new plan would. known is false
// for those.
func Picks(ps config.PlanStack, p Part) (in, known bool) {
	switch {
	case slices.Contains(ps.LeftOut, p.ID):
		return false, true
	case slices.Contains(ps.Folders, p.ID):
		return true, true
	}
	return p.In, false
}

// Note says what a backup of a stack means for it (web/src/lib/appdata.js
// has the same sentences). parts are the ones the plan takes. warn: its data
// may not be usable, or it's down for the whole backup.
func Note(s Stack, parts []Part, stop bool) (text string, warn bool) {
	var live []Part
	for _, p := range parts {
		if p.Live != "" {
			live = append(live, p)
		}
	}
	if len(live) == 0 {
		if stop {
			return "It’s down while the snapshot is taken, usually seconds to a minute, and then starts again. The backup itself runs with the stack up.", false
		}
		if s.Database {
			return "It keeps running. The backup reads a snapshot taken at one moment, so its database is caught as after a power cut, which the usual ones are built to recover from.", false
		}
		return "It keeps running. The backup reads a snapshot.", false
	}
	ids, whys := []string{}, []string{}
	for _, p := range live {
		ids = append(ids, p.ID)
		if !slices.Contains(whys, p.Live) {
			whys = append(whys, p.Live)
		}
	}
	what, why := strings.Join(ids, ", "), strings.Join(whys, "; ")
	if stop {
		return "It’s down until its files are backed up, because " + what + " can’t be in a snapshot (" + why + "). Then it starts again, also if the backup fails.", true
	}
	t := "It keeps running. " + what + " can’t be in a snapshot (" + why + "), so it’s read while it changes"
	if s.Database {
		return t + ": its database may not be usable from this copy.", true
	}
	return t + ".", false
}

// ---- A run --------------------------------------------------------------------

// Run is a backup of stacks under way, kept in its job so that a restart of
// packratd goes on with it.
type Run struct {
	Stacks []Stop `json:"stacks,omitempty"`
	Snaps  []Snap `json:"snaps,omitempty"`
	// Binds puts a snapshot (or a folder that isn't in one) in the place of
	// the folder it is of, for restic only: source:folder, read-only.
	Binds []string `json:"binds,omitempty"`
	// Paths are the folders restic backs up.
	Paths []string `json:"paths"`
	Log   []string `json:"log,omitempty"`
	// Warn goes into the job's result.
	Warn []string `json:"warn,omitempty"`
	// Phase: "" (stopping stacks), snapshot, early (starting the ones a
	// snapshot is enough for), backup, late (starting the others), done.
	Phase string `json:"phase,omitempty"`
	// End is how the job ends once the stacks are back.
	End *End `json:"end,omitempty"`
	// Retry: not before this time (RFC 3339) after a failed start.
	Retry string `json:"retry,omitempty"`
}

// End is a job's outcome, held back.
type End struct {
	State   string `json:"state"`
	Outcome string `json:"outcome"`
	Result  string `json:"result"`
}

// Stop is a stack that is stopped for the backup.
type Stop struct {
	Name     string   `json:"name"`
	Files    []string `json:"files"`
	Services []string `json:"services"` // the ones that ran
	// Early: everything the plan takes of it is in a snapshot.
	Early bool `json:"early,omitempty"`
	// State: "" (still up), down, up (again) or failed (to start).
	State string `json:"state,omitempty"`
	Tries int    `json:"tries,omitempty"`
}

// Snap is a snapshot taken for the run, and deleted after it.
type Snap struct {
	Kind string `json:"kind"` // zfs, btrfs
	Of   string `json:"of"`   // the dataset, or the subvolume's folder
	Name string `json:"name"` // the snapshot's name, or its folder
	// Made: it was taken, or may have been.
	Made bool `json:"made,omitempty"`
}

// Down reports whether a stack is still to be started again.
func (r *Run) Down() bool {
	return slices.ContainsFunc(r.Stacks, func(s Stop) bool { return s.State == "down" })
}

// Left reports whether the run has anything to put back.
func (r *Run) Left() bool {
	return r.Down() || slices.ContainsFunc(r.Snaps, func(s Snap) bool { return s.Made })
}

// Outermost drops the paths inside another one: restic reads them with it.
func Outermost(paths []string) []string {
	var out []string
	for _, p := range paths {
		if !slices.Contains(out, p) && !slices.ContainsFunc(paths, func(o string) bool { return o != p && Under(p, o) }) {
			out = append(out, p)
		}
	}
	return out
}

// Under reports whether p is dir or inside it.
func Under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}
