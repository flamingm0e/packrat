package restic

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/snapshots"
	"packrat/internal/sys"
)

// The settings backup on a linked system (Phase 21): an encrypted restic
// repository there, reached over the SSH key the link set up for copies
// (Phase 20). restic starts that ssh in place of an rclone of its own, and
// the other end runs rclone on this NAS's repository, which only takes new
// files. So nothing is ever forgotten, pruned or unlocked from here.

// SettingsLink is what a linked system says about storing this NAS's
// settings.
type SettingsLink struct {
	Name   string `json:"name"`
	Color  int    `json:"color"`
	Access string `json:"access"`
	How    string `json:"how"`
	// OK: it can be picked; Reason says why not.
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
	Free   int64  `json:"free_bytes"`
	Limit  string `json:"limit,omitempty"`
	// Address and Fingerprint are the link's, for the recovery sheet.
	Address     string `json:"address,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// As is this NAS's name there.
	As string `json:"as,omitempty"`
	// Reached is how its SSH is reached, On and Time what it was told.
	Reached config.SettingsSystem `json:"-"`
	On      bool                  `json:"-"`
	Time    string                `json:"-"`
}

// Linked is what the links do for the settings backup (package
// replication, which sets the SSH key up for copies too).
type Linked interface {
	// SettingsLinks lists the linked systems; ask: whether each stores
	// this NAS's settings, too.
	SettingsLinks(ctx context.Context, ask bool) []SettingsLink
	// SettingsLink asks one of them.
	SettingsLink(ctx context.Context, system string) (SettingsLink, error)
	// SetUpCommands is what SetUp will do; SetUp gives it this NAS's key,
	// keeps its host keys and tries the connection.
	SetUpCommands(ctx context.Context, system string) []string
	SetUp(ctx context.Context, system string, log func(string)) error
	// TellSettings says when the settings backup runs, so it can warn.
	TellSettings(ctx context.Context, system string, on bool, at string) error
}

// SettingsSystemPlace is a linked system the settings may go to.
type SettingsSystemPlace struct {
	SettingsLink
	Survives string         `json:"survives"` // nas: it's away from this one
	Picked   bool           `json:"picked"`
	Run      string         `json:"run,omitempty"`
	Revision string         `json:"revision,omitempty"`
	Last     *snapshots.Run `json:"last,omitempty"`
	Error    string         `json:"error,omitempty"`
	Reading  bool           `json:"reading,omitempty"`
}

// PlaceName is how people know a place of the settings backup: a
// repository's name, or a linked system's.
func PlaceName(repo string) string {
	if s, ok := sys.LinkedRepoSystem(repo); ok {
		return s
	}
	return repo
}

// linkedSystem is the system a settings run goes to ("" for a repository).
func linkedSystem(run string) string {
	n, _ := SettingsRepo(run)
	s, _ := sys.LinkedRepoSystem(n)
	return s
}

// roomNeeded: a run doesn't start with less room than this on the other
// side. restic tries for a quarter of an hour when it's full, and a file
// cut short there can't be written again.
const roomNeeded = 64 << 20

func (m *Manager) linkedReady(ctx context.Context, system string) (SettingsLink, error) {
	if m.Linked == nil {
		return SettingsLink{}, inputErr("linked systems aren't available")
	}
	l, err := m.Linked.SettingsLink(ctx, system)
	if err != nil {
		return l, inputErr("%s", Message(err))
	}
	if !l.OK {
		return l, inputErr("%s can't store this NAS's settings: %s", system, strings.ToLower(l.Reason[:min(1, len(l.Reason))])+l.Reason[min(1, len(l.Reason)):])
	}
	if l.Free < roomNeeded {
		if l.Limit != "" {
			return l, inputErr("%s has no room for this NAS: its copies there have reached their limit (%s), or the pool is full. On %s, raise the limit in System › Systems, or remove copies", system, l.Limit, system)
		}
		return l, inputErr("%s has no room for this NAS's settings: its pool is full", system)
	}
	return l, nil
}

// newPassword makes a repository's password.
func newPassword() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// linkedWords explains why restic couldn't open the repository there.
func linkedWords(system string, err error) error {
	var ee *sys.ExitError
	if !errors.As(err, &ee) {
		return err
	}
	switch ee.Code {
	case 12:
		return fmt.Errorf("the copies on %s were made with another password than the one this NAS has (%s). Put the old password back in that file, or have %s's admin remove the settings copies there (Backups › Copies from other systems)", system, sys.ResticPasswordFile(sys.LinkedRepo(system)), system)
	case 10, 11:
		return errors.New(exitWords[ee.Code])
	}
	if w := overLink(ee.Stderr); w != "" {
		return fmt.Errorf("%s: %s", system, w)
	}
	return err
}

// overLink says why the connection failed, from what restic printed: what
// Packrat there or ssh said (restic prints it as "rclone: …") before
// restic's own last message, which with --json is an object.
func overLink(stderr string) string {
	said := ""
	for _, l := range strings.Split(stderr, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "rclone: ") {
			said = strings.TrimPrefix(strings.TrimPrefix(l, "rclone: "), "packrat: ")
		}
	}
	last := lastLine(stderr)
	var m struct{ Message string }
	if json.Unmarshal([]byte(last), &m) == nil && m.Message != "" {
		last = strings.TrimPrefix(m.Message, "Fatal: ")
	}
	switch {
	case said != "" && !strings.Contains(said, "Permission denied"):
		return said
	case said != "", strings.Contains(last, "exit status 255"): // ssh's own failure
		return "SSH there didn't answer, or no longer takes this NAS's key"
	}
	return last
}

func lastLine(s string) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(ls[len(ls)-1])
}

// openLinked opens the repository on a linked system, and makes it when
// there is none: the first time, and after its admin removed the copies.
func (m *Manager) openLinked(ctx context.Context, r config.ResticRepo, log func(string)) error {
	system := r.Repo.System
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	run := func(args ...string) error {
		c := append(repoCommon(r), args...)
		log("$ restic " + strings.Join(c, " "))
		_, err := m.Host.RunEnv(ctx, "", "restic", c...)
		if err != nil && ctx.Err() != nil {
			return fmt.Errorf("%s didn't answer within %s", system, connectTimeout)
		}
		return err
	}
	err := run("cat", "config")
	var ee *sys.ExitError
	if errors.As(err, &ee) && ee.Code == 10 {
		if err = run("init"); err == nil {
			log("Made an encrypted repository on " + system)
		}
	}
	if err != nil {
		return linkedWords(system, err)
	}
	return nil
}

// reachedLine starts what a reach step tells the daemon.
const reachedLine = "Reached "

// ReachLinked gets a run to a linked system ready (its first step's unit
// runs it): the system still takes the settings and knows this NAS's key,
// and the repository opens.
func (m *Manager) ReachLinked(ctx context.Context, system string, say func(string)) error {
	cfg, err := m.Store.Backups()
	if err != nil {
		return err
	}
	r, ok := cfg.Repo(sys.LinkedRepo(system))
	if !ok {
		return fmt.Errorf("the settings aren't backed up to %s", system)
	}
	l, err := m.linkedReady(ctx, system)
	if err != nil {
		return err
	}
	if err := m.Linked.SetUp(ctx, system, say); err != nil {
		return err
	}
	r.Repo.Reached = l.Reached
	if err := m.openLinked(ctx, r, say); err != nil {
		return err
	}
	if !l.On || l.Time != cfg.Settings.Time {
		if err := m.Linked.TellSettings(ctx, system, true, cfg.Settings.Time); err != nil {
			say("Couldn't tell " + system + " when this runs: " + err.Error())
		}
	}
	b, _ := json.Marshal([]any{l.Reached.User, l.Reached.Host, l.Reached.Port})
	say(reachedLine + string(b))
	return nil
}

// Reach is the command of a settings run's first step (nil: it has none).
func (m *Manager) Reach(name string) []string {
	if s := linkedSystem(name); s != "" {
		return sys.ReachSettingsCmd(s)
	}
	return nil
}

// Reached keeps what the reach step said about how the system is reached.
func (m *Manager) Reached(name string, lines []string) error {
	for _, l := range lines {
		s, ok := strings.CutPrefix(l, reachedLine)
		if !ok {
			continue
		}
		x := config.SettingsSystem{Name: linkedSystem(name)}
		if err := json.Unmarshal([]byte(s), &[]any{&x.User, &x.Host, &x.Port}); err != nil {
			return err
		}
		return m.setReached(x)
	}
	return errors.New("the step that reaches the linked system didn't say how")
}

func (m *Manager) setReached(x config.SettingsSystem) error {
	return m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		if b.Settings == nil {
			return false, nil
		}
		s := *b.Settings
		s.Systems = slices.Clone(s.Systems)
		i := slices.IndexFunc(s.Systems, func(o config.SettingsSystem) bool { return o.Name == x.Name })
		if i < 0 || s.Systems[i] == x {
			return false, nil
		}
		s.Systems[i] = x
		b.Settings = &s
		return true, nil
	})
}

// TellLinked keeps the linked systems told when the settings backup runs,
// and this NAS how each is reached.
func (m *Manager) TellLinked(ctx context.Context) {
	if m.Linked == nil {
		return
	}
	cfg, err := m.Store.Backups()
	if err != nil {
		return
	}
	for _, l := range m.Linked.SettingsLinks(ctx, true) {
		on, at := false, ""
		if cfg.Settings != nil && slices.Contains(cfg.Settings.SystemNames(), l.Name) {
			on, at = true, cfg.Settings.Time
		}
		if on && l.OK {
			if err := m.setReached(l.Reached); err != nil {
				slog.Warn("the settings backup on a linked system", "system", l.Name, "err", err)
			}
		}
		if (l.OK || l.On) && (l.On != on || l.Time != at) {
			if err := m.Linked.TellSettings(ctx, l.Name, on, at); err != nil {
				slog.Warn("telling a linked system about the settings backup", "system", l.Name, "err", err)
			}
		}
	}
}

// RunLinked does so every few minutes: a system may have been off.
func (m *Manager) RunLinked(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		m.TellLinked(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// LinkRemoved stops the settings backup to a system that isn't linked any
// more, and reports whether it did. Its password stays here: the copies
// there can be used again after linking again.
func (m *Manager) LinkRemoved(system string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	was := false
	err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		if b.Settings == nil || !slices.Contains(b.Settings.SystemNames(), system) {
			return false, nil
		}
		s := *b.Settings
		s.Systems = slices.DeleteFunc(slices.Clone(s.Systems), func(x config.SettingsSystem) bool { return x.Name == system })
		b.Settings, was = &s, true
		return true, nil
	})
	m.repos.Forget(sys.LinkedRepo(system))
	return was, err
}

// planSystems checks the linked systems of a change and adds what it takes.
func (m *Manager) planSystems(ctx context.Context, names []string, w *config.SettingsBackup, before *config.SettingsBackup, pl *SettingsPlan) error {
	for _, n := range names {
		if !slices.Contains(w.SystemNames(), n) {
			w.Systems = append(w.Systems, config.SettingsSystem{Name: n})
		}
	}
	if len(w.Systems) == 0 {
		return nil
	}
	if _, err := m.Host.Run(ctx, "restic", "version"); sys.IsNotInstalled(err) {
		pl.install = m.Platform.InstallSteps("restic")
		for _, c := range pl.install {
			pl.Commands = append(pl.Commands, strings.Join(c, " "))
		}
	}
	for i := range w.Systems {
		x := &w.Systems[i]
		repo := sys.LinkedRepo(x.Name)
		had := before != nil && slices.Contains(before.SystemNames(), x.Name)
		l, err := m.linkedReady(ctx, x.Name)
		if err != nil {
			if !had {
				return err
			}
			for _, o := range before.Systems {
				if o.Name == x.Name {
					*x = o
				}
			}
			pl.Warnings = append(pl.Warnings, "Its runs to "+x.Name+" fail for now. "+Message(err)+".")
		} else {
			*x = l.Reached
			pl.ready = append(pl.ready, x.Name)
			pl.Commands = append(pl.Commands, m.Linked.SetUpCommands(ctx, x.Name)...)
			switch _, err := m.Host.ReadFile(sys.ResticPasswordFile(repo)); {
			case errors.Is(err, fs.ErrNotExist):
				pl.Commands = append(pl.Commands, "make a password for the repository there: "+sys.ResticPasswordFile(repo))
			case err != nil:
				return fmt.Errorf("reading %s: %w", sys.ResticPasswordFile(repo), err)
			case !had:
				pl.Notes = append(pl.Notes, "This NAS still has the password of its earlier copies on "+x.Name+", and uses it again.")
			}
			if l.Access == "full" {
				pl.risks = append(pl.risks, "full:"+x.Name)
				pl.Warnings = append(pl.Warnings, "This NAS has full control of "+x.Name+", so someone who takes over this NAS could still delete the copies there. A watch-only link is enough: change it in System › Systems.")
			}
		}
		r := config.ResticRepo{Name: repo, Repo: config.LinkedRepo(*x)}
		if !had {
			pl.Commands = append(pl.Commands, "restic "+strings.Join(append(repoCommon(r), "init"), " ")+"   (if there's no repository there yet)")
			pl.Notes = append(pl.Notes, "Save a new recovery sheet afterwards: without the password on it, the copies on "+x.Name+" can't be opened.")
		}
		p := config.ResticPlan{Name: SettingsRun(repo), Repository: repo, Repo: r.Repo, Sources: sys.SettingsSources, Keep: w.Keep}
		pl.Commands = append(pl.Commands, "restic "+strings.Join(m.settingsCmd(p), " ")+"   (daily at "+w.Time+")")
	}
	list := strings.Join(w.SystemNames(), ", ")
	pl.Notes = append(pl.Notes, "They're encrypted here first, so "+list+" can't read them. "+map[bool]string{true: "It keeps", false: "They keep"}[len(w.Systems) == 1]+" every copy until the admin there removes them, so nobody on this NAS can delete them. A day without changes adds almost nothing.")
	return nil
}

// setUpSystems does a plan's part on the linked systems that answered.
func (m *Manager) setUpSystems(ctx context.Context, pl *SettingsPlan, log func(string)) error {
	for _, c := range pl.install {
		log("$ " + strings.Join(c, " "))
		if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
			return fmt.Errorf("installing restic: %w", err)
		}
	}
	for _, x := range pl.want.Systems {
		if !slices.Contains(pl.ready, x.Name) {
			continue
		}
		if err := m.Linked.SetUp(ctx, x.Name, log); err != nil {
			return err
		}
		file := sys.ResticPasswordFile(sys.LinkedRepo(x.Name))
		if _, err := m.Host.ReadFile(file); errors.Is(err, fs.ErrNotExist) {
			pw, err := newPassword()
			if err != nil {
				return err
			}
			if err := m.Host.WriteFile(file, []byte(pw+"\n")); err != nil {
				return fmt.Errorf("writing %s: %w", file, err)
			}
			log("~ " + file)
		} else if err != nil {
			return fmt.Errorf("reading %s: %w", file, err)
		}
		if err := m.openLinked(ctx, config.ResticRepo{Name: sys.LinkedRepo(x.Name), Repo: config.LinkedRepo(x)}, log); err != nil {
			return err
		}
	}
	return nil
}

// linkedSheet is a linked system's part of the recovery sheet.
func (m *Manager) linkedSheet(ctx context.Context, system string) []SheetLine {
	lines := []SheetLine{{"Where", "linked system " + system}}
	if m.Linked != nil {
		for _, l := range m.Linked.SettingsLinks(ctx, false) {
			if l.Name == system {
				lines = append(lines, SheetLine{"Address", l.Address}, SheetLine{"Its certificate", l.Fingerprint}, SheetLine{"This NAS's name", l.As})
			}
		}
	}
	return append(lines, SheetLine{"Also needed", "a link code from " + system + " (System › Systems there), and its admin's yes"})
}
