package copies

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/steps"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// A sender's settings backup (Phase 21): an encrypted restic repository in
// a dataset of its own beside the sender's copies, reached through rclone
// (serve.go), which only adds to it. This NAS has no password for it, so it
// can count the copies and see when the last one came, and remove them all.

// SettingsCopies is a sender's settings backup here.
type SettingsCopies struct {
	Allowed bool       `json:"allowed"`
	On      bool       `json:"on"`
	Time    string     `json:"time,omitempty"`
	Copies  int        `json:"copies"`
	Newest  *time.Time `json:"newest,omitempty"`
	Used    int64      `json:"used_bytes"`
	Overdue bool       `json:"overdue"`
	Detail  string     `json:"detail,omitempty"`
}

// settingsThere: the dataset is there and mounted.
func (m *Manager) settingsThere(ctx context.Context, s config.CopySender) bool {
	out, err := m.Host.Run(ctx, "zfs", "get", "-Hp", "-o", "value", "mounted", sys.CopiesSettings(s.Dataset))
	return err == nil && strings.TrimSpace(string(out)) != "no"
}

// settingsSteps make the place for it, with rclone, which takes it in.
// there: the sender's dataset exists; account: so does its account.
func (m *Manager) settingsSteps(ctx context.Context, s config.CopySender, there, account bool, pl *Plan) error {
	if _, err := m.Host.Run(ctx, "rclone", "--version"); sys.IsNotInstalled(err) {
		for _, c := range m.Platform.InstallSteps("rclone") {
			pl.steps = append(pl.steps, steps.Step{Cmd: c})
		}
		pl.Notes = append(pl.Notes, "Installs rclone, which takes the settings backup in.")
	}
	add := func(cmds [][]string) {
		for _, c := range cmds {
			pl.steps = append(pl.steps, steps.Step{Cmd: c})
		}
	}
	if there {
		ok, err := m.exists(ctx, sys.CopiesSettings(s.Dataset))
		if err != nil {
			return fmt.Errorf("reading %s: %w", sys.CopiesSettings(s.Dataset), err)
		}
		if ok {
			if !account { // another account's number has them
				add(sys.CopiesSettingsOwn(s.Name, s.Account))
			}
			return nil
		}
	}
	add(sys.CopiesSettingsSteps(s.Dataset, s.Account))
	return nil
}

// a restic snapshot's file, named by its content
var snapshotFile = regexp.MustCompile(`^[0-9a-f]{64}$`)

// settingsCopies counts the copies: restic keeps a file for each, written
// when it arrived.
func (m *Manager) settingsCopies(name string) (n int, newest *time.Time) {
	files, _ := m.Host.Glob(sys.CopiesSettingsDir(name) + "/snapshots/*")
	for _, f := range files {
		if !snapshotFile.MatchString(f[strings.LastIndexByte(f, '/')+1:]) {
			continue
		}
		n++
		if t, err := m.Host.ModTime(f); err == nil && (newest == nil || t.After(*newest)) {
			t = t.In(tz.Local())
			newest = &t
		}
	}
	return n, newest
}

// holds names what a sender left in its dataset: its datasets, and its
// settings when there are any.
func (m *Manager) holds(ctx context.Context, s config.CopySender, ds string) ([]string, error) {
	names, err := m.children(ctx, ds)
	if err != nil {
		return nil, err
	}
	if n, _ := m.settingsCopies(base(ds)); n > 0 {
		names = append(names, sys.CopiesSettings(ds))
	}
	return names, nil
}

// settingsView is a sender's settings backup, for the list (nil: none has
// come and none is expected). used is its dataset's size.
func (m *Manager) settingsView(s config.CopySender, allowed bool, used int64) *SettingsCopies {
	v := &SettingsCopies{Allowed: allowed && s.Settings, On: s.SettingsPlan.On, Time: s.SettingsPlan.Time, Used: used}
	v.Copies, v.Newest = m.settingsCopies(s.Name)
	if v.Copies == 0 && !v.On {
		return nil
	}
	from := s.SettingsPlan.Since
	if v.Newest != nil && v.Newest.After(from) {
		from = *v.Newest
	}
	if d := m.now().Sub(from); v.Allowed && m.managing() && v.On && d > Late {
		v.Overdue = true
		v.Detail = fmt.Sprintf("No copy of %s's settings has arrived for %s; it's due every day. %s may be off, its backup may be failing, or it can't reach this NAS over SSH. The copies here stay.", s.Name, days(d), s.Name)
	}
	return v
}

// SetSettings takes when a sender's settings backup runs.
func (m *Manager) SetSettings(name string, on bool, at string) error {
	if _, err := time.Parse("15:04", at); on && err != nil {
		return inputErr("%q isn't a time", at)
	}
	return m.change(name, func(s *config.CopySender) error {
		since := m.now().UTC()
		if s.SettingsPlan.On && on {
			since = s.SettingsPlan.Since
		}
		s.SettingsPlan = config.CopySettings{On: on, Time: at, Since: since}
		return nil
	})
}
