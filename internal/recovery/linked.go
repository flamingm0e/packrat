package recovery

import (
	"context"
	"slices"
	"strings"

	"packrat/internal/copies"
	"packrat/internal/restic"
	"packrat/internal/systems"
)

// A settings backup on a linked system (Phase 21): this new installation
// links to it under the old NAS's name, the admin there says that it's the
// same NAS (Phase 20, part 3), and then its copies can be read. A name alone
// opens nothing.

// Links is what a restore needs of the links (packages systems and
// replication).
type Links interface {
	Check(ctx context.Context, url, code string) (systems.Preview, error)
	Link(ctx context.Context, q systems.LinkRequest) (systems.Link, error)
	Links() ([]systems.Link, error)
	CopyInfo(ctx context.Context, name string) (copies.Info, string, error)
	CopiesHeld(ctx context.Context, name string) (copies.Held, error)
}

// LinkedSource is a linked system as a place the backup may be.
type LinkedSource struct {
	Name string `json:"name"`
	// As is this NAS's name there.
	As string `json:"as"`
	// State: waiting (its admin hasn't said yet that this is the same NAS),
	// ready, or no (Reason says why).
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// Datasets it also keeps for this NAS, once it's ready.
	Datasets []LinkedDataset `json:"datasets"`
}

// LinkedDataset is a dataset whose copies are there too.
type LinkedDataset struct {
	Name      string `json:"name"`
	Source    string `json:"source,omitempty"`
	Encrypted bool   `json:"encrypted"`
	Copies    int    `json:"copies"`
	SizeBytes int64  `json:"size_bytes"`
}

// LinkedSources lists the linked systems a backup could be on. Works in
// read-only mode.
func (m *Manager) LinkedSources(ctx context.Context) ([]LinkedSource, error) {
	out := []LinkedSource{}
	if m.Links == nil {
		return out, nil
	}
	ls, err := m.Links.Links()
	if err != nil {
		return nil, err
	}
	for _, l := range ls {
		out = append(out, m.linkedSource(ctx, l))
	}
	return out, nil
}

func (m *Manager) linkedSource(ctx context.Context, l systems.Link) LinkedSource {
	s := LinkedSource{Name: l.Name, As: l.As, State: "no", Datasets: []LinkedDataset{}}
	in, _, err := m.Links.CopyInfo(ctx, l.Name)
	switch {
	case err != nil:
		s.Reason = systems.Message(err)
		return s
	case in.Waits:
		s.State = "waiting"
		return s
	case !in.Allowed:
		s.Reason = in.Reason
		return s
	case in.Settings == nil:
		s.Reason = l.Name + " needs Packrat " + copies.SettingsVersion + " or newer to store settings backups: update it first."
		return s
	case !in.Settings.Allowed:
		s.Reason = in.Settings.Reason
		return s
	}
	s.State = "ready"
	if h, err := m.Links.CopiesHeld(ctx, l.Name); err == nil {
		for _, d := range h.Datasets {
			v := LinkedDataset{Name: d.Name, Source: d.Source, Encrypted: d.Encrypted, Copies: len(d.Copies)}
			if len(d.Copies) > 0 {
				v.SizeBytes = d.Copies[0].Size
			}
			s.Datasets = append(s.Datasets, v)
		}
	}
	return s
}

// CheckLinked reaches a system with its link code, to compare certificates
// before linking. Nothing is saved.
func (m *Manager) CheckLinked(ctx context.Context, address, code string) (systems.Preview, error) {
	if m.Links == nil {
		return systems.Preview{}, inputErr("linked systems aren't available")
	}
	p, err := m.Links.Check(ctx, address, code)
	if err != nil {
		return p, inputErr("%s", systems.Message(err))
	}
	return p, nil
}

// LinkedRequest links the system with the backup.
type LinkedRequest struct {
	Address     string `json:"address"`
	Code        string `json:"code"`
	Fingerprint string `json:"fingerprint"` // the one the person checked
	// Name is the old NAS's: the copies there are under it.
	Name string `json:"name"`
}

// LinkOld links to the system as the old NAS, watch only: enough to read
// copies, and all the new installation should have there.
func (m *Manager) LinkOld(ctx context.Context, q LinkedRequest) (LinkedSource, error) {
	if m.Links == nil {
		return LinkedSource{}, inputErr("linked systems aren't available")
	}
	q.Name = strings.TrimSpace(q.Name)
	if !systems.ValidName(q.Name) {
		return LinkedSource{}, inputErr("give this NAS's old name, as it is on the recovery sheet")
	}
	l, err := m.Links.Link(ctx, systems.LinkRequest{URL: q.Address, Code: q.Code, Fingerprint: q.Fingerprint, Access: systems.Watch, As: q.Name})
	if err != nil {
		return LinkedSource{}, inputErr("%s", systems.Message(err))
	}
	return m.linkedSource(ctx, l), nil
}

// reachLinked gets the way to a backup on a linked system ready.
func (m *Manager) reachLinked(ctx context.Context, a restic.Access) (restic.Access, error) {
	system := a.Repo.System
	ls, err := m.LinkedSources(ctx)
	if err != nil {
		return a, err
	}
	i := slices.IndexFunc(ls, func(s LinkedSource) bool { return s.Name == system })
	switch {
	case i < 0:
		return a, inputErr("%s isn't linked yet", system)
	case ls[i].State == "waiting":
		return a, inputErr("%s's admin hasn't handed the copies over yet: on %s, open Backups › Copies from other systems › %s", system, system, ls[i].As)
	case ls[i].State != "ready":
		return a, inputErr("%s", strings.TrimSuffix(ls[i].Reason, "."))
	}
	return m.Restic.ReachBackup(ctx, a)
}
