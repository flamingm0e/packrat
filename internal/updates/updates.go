// Package updates shows and installs system updates and restarts the
// NAS when one is needed (design: 02-features.md, System; owner
// decisions 2026-12-05, questions 12–16). Installing runs as a job
// (package jobs); this package reads what dnf offers, says whether a
// restart is needed, keeps the settings (updates.toml) and tells the job
// runner when the maintenance window opens.
package updates

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/kernelguard"
	"packrat/internal/platform"
	"packrat/internal/sys"
	"packrat/internal/tz"
	"packrat/internal/version"
)

// KV keeps small state between restarts (packrat.db).
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

// Manager reads updates and holds the update settings.
type Manager struct {
	Host     sys.Runner
	Config   *config.Store
	KV       KV
	Guard    *kernelguard.Guard
	Platform platform.Info
	// Jobs runs update jobs (nil: installing isn't offered).
	Jobs *jobs.Runner
	Now  func() time.Time
	// HTTP reads the release feed (nil: a client with a 10-minute timeout).
	HTTP *http.Client
	// PublicKey checks release manifests (nil: the key built into Packrat;
	// tests set their own).
	PublicKey ed25519.PublicKey

	mu      sync.Mutex
	last    *Check
	restart *restartState
	rel     releaseState
	// bg counts release checks started in the background, so tests can
	// wait for them (#174).
	bg sync.WaitGroup
}

type restartState struct {
	at   time.Time
	need bool
	why  string
}

// ErrInput is a problem with a request (HTTP 400); ErrStale means the
// updates changed since they were reviewed (HTTP 409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the list of updates changed since you reviewed it; review it again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// Check is what dnf offers.
type Check struct {
	CheckedAt time.Time `json:"checked_at"`
	Packages  []Package `json:"packages"`
	// Security counts packages with a security advisory; Advisories the
	// distinct security advisories.
	Security   int    `json:"security"`
	Advisories int    `json:"advisories"`
	Kernel     string `json:"kernel,omitempty"` // the new kernel's version, if one comes
	Revision   string `json:"revision"`
	// SecurityPackages (Debian) is what the security-only upgrade would
	// install, from apt's simulation with the security sources alone: the
	// full simulation can pick a newer version from the ordinary archive
	// and hide a security candidate (#150). nil: not known (EL, or the
	// security sources couldn't be prepared), so Packages decide.
	SecurityPackages []Package `json:"security_packages,omitempty"`
	// Resolved (Fedora): Packages and SecurityPackages are dnf's resolved
	// transactions, so everything they list is installed or removed
	// (dependencies and replacements too, advisory or not) (#176).
	Resolved bool `json:"resolved,omitempty"`
}

const checkKey = "updates_check"

// Check asks dnf what it would update. refresh downloads the repository
// metadata first (Check now); it installs nothing.
func (m *Manager) Check(ctx context.Context, refresh bool) (*Check, error) {
	return m.check(ctx, refresh, false)
}

// check is Check; cached (Fedora): resolve with the metadata dnf has, the
// metadata a job's refresh step just downloaded (the upgrade uses it too).
func (m *Manager) check(ctx context.Context, refresh, cached bool) (*Check, error) {
	if !m.Platform.SystemUpdates() {
		return nil, inputErr("system updates aren't supported on %s yet", orDef(m.Platform.PrettyName, "this system"))
	}
	if m.Platform.Family == platform.FamilyDebian {
		return m.checkApt(ctx, refresh)
	}
	if m.Platform.Fedora() {
		return m.checkDnf5(ctx, refresh, cached)
	}
	args := []string{"-q", "check-update"}
	if refresh {
		args = append(args, "--refresh")
	}
	out, err := m.Host.Run(ctx, "dnf", args...)
	var ee *sys.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.Code == 100) { // 100: updates are available
		return nil, fmt.Errorf("dnf check-update: %w", err)
	}
	info, err := m.Host.Run(ctx, "dnf", "-q", "updateinfo", "list", "--updates")
	if err != nil {
		return nil, fmt.Errorf("dnf updateinfo: %w", err)
	}
	rpm, err := m.Host.Run(ctx, "rpm", "-qa", "--qf", sys.RPMQueryFormat)
	if err != nil {
		return nil, fmt.Errorf("rpm -qa: %w", err)
	}
	c := &Check{CheckedAt: m.now().UTC(), Packages: build(parseCheckUpdate(string(out)), parseUpdateInfo(string(info)), parseRPM(string(rpm)))}
	// a kernel newer than OpenZFS supports: dnf skips it (zfs-dkms
	// conflicts with it), so it's shown held back, not as an update
	if conf, err := m.Host.Run(ctx, "rpm", "-q", "--conflicts", "zfs-dkms"); err == nil {
		holdKernels(c.Packages, zfsKernelLimit(string(conf)))
	}
	m.tally(c)
	m.keep(c)
	return c, nil
}

// checkDnf5 (Fedora) reads what dnf's resolved upgrade does, system and
// security-only: installs, upgrades, replacements and removals, and the
// packages it skips (held back), not check-update's newest candidates
// (#176). An installonly kernel newer than OpenZFS supports is skipped,
// and dnf picks the newest one it supports instead, which the review
// shows (#180).
func (m *Manager) checkDnf5(ctx context.Context, refresh, cached bool) (*Check, error) {
	sys0, err := m.resolve(ctx, false, refresh, cached)
	if err != nil {
		return nil, err
	}
	sec, err := m.resolve(ctx, true, false, refresh || cached) // the metadata just loaded
	if err != nil {
		return nil, err
	}
	info, err := m.Host.Run(ctx, "dnf", "-q", "updateinfo", "list", "--updates")
	if err != nil {
		return nil, fmt.Errorf("dnf updateinfo: %w", err)
	}
	rpm, err := m.Host.Run(ctx, "rpm", "-qa", "--qf", sys.RPMQueryFormat)
	if err != nil {
		return nil, fmt.Errorf("rpm -qa: %w", err)
	}
	adv, installed := parseUpdateInfo(string(info)), parseRPM(string(rpm))
	limit := ""
	if conf, err := m.Host.Run(ctx, "rpm", "-q", "--conflicts", "zfs-dkms"); err == nil {
		limit = zfsKernelLimit(string(conf))
	}
	list := func(t Transaction) []Package {
		held := build(t.Skipped, adv, installed)
		holdKernels(held, limit)
		for i := range held {
			held[i].Held = true
			if !strings.HasPrefix(held[i].Note, "held back") {
				held[i].Note = "held back: dnf skips it (its dependencies or a conflict keep it from installing)"
			}
		}
		pk := build(append(t.Packages, t.Removes...), adv, installed)
		return append(pk, held...)
	}
	c := &Check{CheckedAt: m.now().UTC(), Packages: list(sys0), SecurityPackages: list(sec), Resolved: true}
	m.tally(c)
	m.keep(c)
	return c, nil
}

// resolve asks dnf5 what an upgrade would do, answering no. With a
// transaction dnf exits 1 and says "Operation aborted" on stderr; any
// other failure is an error.
func (m *Manager) resolve(ctx context.Context, security, refresh, cached bool) (Transaction, error) {
	out, err := m.Host.Run(ctx, "dnf", sys.Dnf5ResolveArgs(security, refresh, cached)...)
	var ee *sys.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.Code == 1 && strings.Contains(ee.Stderr, "Operation aborted")) {
		return Transaction{}, fmt.Errorf("dnf upgrade --assumeno: %w", err)
	}
	return parseTransaction(string(out)), nil
}

// tally counts a check's security packages and advisories, finds the new
// kernel and sets the revision.
func (m *Manager) tally(c *Check) {
	ids := map[string]bool{}
	h := sha256.New()
	for _, p := range c.Packages {
		if p.Held {
			fmt.Fprintf(h, "held %s.%s %s\n", p.Name, p.Arch, p.To)
			continue
		}
		if p.Security() {
			c.Security++
		}
		for _, a := range p.Advisories {
			if a.Kind == "security" {
				ids[a.ID] = true
			}
		}
		if !p.Remove && (p.Name == "kernel" || (p.Name == "kernel-core" && c.Kernel == "")) {
			c.Kernel = p.To
		}
		if p.Remove {
			fmt.Fprintf(h, "remove %s.%s %s\n", p.Name, p.Arch, p.From)
			continue
		}
		fmt.Fprintf(h, "%s.%s %s\n", p.Name, p.Arch, p.To)
	}
	for _, p := range c.SecurityPackages {
		fmt.Fprintf(h, "security %s.%s %s %s %v\n", p.Name, p.Arch, p.From, p.To, p.Remove)
	}
	c.Advisories = len(ids)
	c.Revision = hex.EncodeToString(h.Sum(nil)[:8])
}

// checkApt asks apt what an upgrade would install (Debian). refresh
// downloads the package lists first; it installs nothing.
func (m *Manager) checkApt(ctx context.Context, refresh bool) (*Check, error) {
	if refresh {
		if out, err := m.Host.Run(ctx, "apt-get", "update"); err != nil {
			return nil, fmt.Errorf("apt-get update: %w: %s", err, strings.TrimSpace(lastLine(string(out))))
		}
	}
	out, err := m.Host.Run(ctx, platform.AptSimulateCmd[0], platform.AptSimulateCmd[1:]...)
	if err != nil {
		return nil, fmt.Errorf("apt-get -s upgrade: %w", err)
	}
	c := &Check{CheckedAt: m.now().UTC(), Packages: buildApt(parseAptSimulate(string(out)))}
	h := sha256.New()
	for _, p := range c.Packages {
		if p.Security() {
			c.Security++
		}
		if p.Group == "kernel" && c.Kernel == "" && strings.HasPrefix(p.Name, "linux-image-") {
			c.Kernel = p.To
		}
		fmt.Fprintf(h, "%s.%s %s\n", p.Name, p.Arch, p.To)
	}
	// What the security-only upgrade would install, asked the way it
	// installs: the same sources and options (#150).
	if err := m.PrepareUpgrade(ctx, true); err != nil {
		slog.Warn("updates: security-only simulation", "err", err)
	} else {
		out, err := m.Host.Run(ctx, platform.AptSecuritySimulateCmd[0], platform.AptSecuritySimulateCmd[1:]...)
		if err != nil {
			return nil, fmt.Errorf("apt-get -s upgrade (security sources): %w", err)
		}
		c.SecurityPackages = buildApt(parseAptSimulate(string(out)))
		c.Security = len(c.SecurityPackages)
		fmt.Fprintln(h, "security")
		for _, p := range c.SecurityPackages {
			fmt.Fprintf(h, "%s.%s %s\n", p.Name, p.Arch, p.To)
		}
	}
	c.Revision = hex.EncodeToString(h.Sum(nil)[:8])
	m.keep(c)
	return c, nil
}

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
}

// keep makes c the latest check, kept across restarts.
func (m *Manager) keep(c *Check) {
	m.mu.Lock()
	m.last = c
	m.mu.Unlock()
	if b, err := json.Marshal(c); err == nil && m.KV != nil {
		m.KV.SetValue(checkKey, string(b)) //nolint:errcheck
	}
}

// Last is the latest check (nil: never checked).
func (m *Manager) Last() *Check {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.last == nil && m.KV != nil {
		if v, _ := m.KV.Value(checkKey); v != "" {
			var c Check
			if json.Unmarshal([]byte(v), &c) == nil {
				m.last = &c
			}
		}
	}
	return m.last
}

func orDef(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// ---- what the job runner asks (jobs.Updater) ------------------------------

func (m *Manager) settings() config.Updates {
	u, err := m.Config.Updates()
	if err != nil {
		slog.Warn("updates.toml", "err", err)
		u, _ = (&config.Store{Dir: "/nonexistent"}).Updates() // the defaults
		f := false
		u.AutoSecurity = &f // never install automatically from a file that can't be read
	}
	return u
}

// WindowDue lists window starts in (from, to] when an automatic job is
// wanted: security updates are on, or a restart waits for the window.
func (m *Manager) WindowDue(from, to time.Time) []time.Time {
	if !(m.AutoSecurity() || m.RestartAsked() || m.AutoRelease() != "") {
		return nil
	}
	return m.Windows(from, to)
}

// Windows lists the window starts in (from, to].
func (m *Manager) Windows(from, to time.Time) []time.Time {
	u := m.settings()
	var out []time.Time
	for s, _, ok := u.Window.Next(from); ok && !s.After(to); s, _, ok = u.Window.Next(s) {
		out = append(out, s)
	}
	return out
}

// WindowEnd is when the window t is in ends.
func (m *Manager) WindowEnd(t time.Time) (time.Time, bool) {
	_, end, ok := m.settings().Window.Open(t)
	return end, ok
}

// Window says whether t is in the maintenance window, and when the next
// one after t starts (zero: there is none).
func (m *Manager) Window(t time.Time) (open bool, next time.Time) {
	w := m.settings().Window
	_, _, open = w.Open(t)
	next, _, _ = w.Next(t)
	return open, next
}

// WindowText says when the window is ("Sundays 04:00–06:00").
func (m *Manager) WindowText() string { return m.settings().Window.Describe() }

// AutoSecurity reports whether security updates install automatically.
func (m *Manager) AutoSecurity() bool { return m.Platform.SystemUpdates() && m.settings().Security() }

// UpgradeCmd is dnf's (or apt's) upgrade command.
func (m *Manager) UpgradeCmd(security bool) []string { return m.Platform.UpgradeCmd(security) }

// RefreshCmd downloads the package lists before an upgrade (apt-get
// update, dnf makecache --refresh).
func (m *Manager) RefreshCmd() []string { return m.Platform.RefreshCmd() }

// Pending counts what an upgrade would install (security: only packages
// with a security advisory), after refreshing the metadata.
func (m *Manager) Pending(ctx context.Context, security bool) (int, error) {
	c, err := m.Check(ctx, true)
	if err != nil {
		return 0, err
	}
	if security {
		return c.Security, nil
	}
	return len(selected(c, "system")), nil // held kernels aren't pending
}

// HistoryID is dnf's newest transaction (Debian: how many entries apt's
// history has).
func (m *Manager) HistoryID(ctx context.Context) int {
	if !m.Platform.PackageUpdates() {
		return 0
	}
	if m.Platform.Family == platform.FamilyDebian {
		n, _ := aptHistory(m.Host)
		return n
	}
	out, err := m.Host.Run(ctx, "dnf", "history", "list")
	if err != nil {
		return 0
	}
	return parseHistory(string(out))
}

// After runs the kernel and ZFS guard after an install, refreshes the
// update list (without downloading) and says whether a restart is needed.
func (m *Manager) After(ctx context.Context) (bool, string) {
	if m.Guard != nil {
		if _, err := m.Guard.Check(ctx); err != nil {
			slog.Warn("kernel guard after an update", "err", err)
		}
	}
	m.Check(ctx, false) //nolint:errcheck
	m.mu.Lock()
	m.restart = nil
	m.mu.Unlock()
	return m.Restart(ctx)
}

// Restart says whether the NAS needs a restart to finish an update: a new
// boot default kernel (the guard made it the default, so its ZFS module
// works), or libraries and services dnf updated since the NAS started. A
// new kernel still waiting for ZFS needs no restart: the old one boots.
func (m *Manager) Restart(ctx context.Context) (bool, string) {
	m.mu.Lock()
	if r := m.restart; r != nil && m.now().Sub(r.at) < time.Minute {
		m.mu.Unlock()
		return r.need, r.why
	}
	m.mu.Unlock()
	var why []string
	// the guard decides about kernels when it can read the boot default
	// (with ZFS pools or without, #178); otherwise dnf's kernel reasons count
	guarded := false
	if m.Guard != nil {
		rep := m.Guard.Last()
		if rep == nil {
			rep, _ = m.Guard.Observe(ctx)
		}
		if rep != nil {
			guarded = rep.Applies && rep.State != "unsupported" && rep.State != "unverified"
			for _, k := range rep.Kernels {
				if k.Default && !k.Running {
					why = append(why, "kernel "+short(k.Version)+" is the new boot default")
				}
			}
		}
	}
	if m.Platform.Family == platform.FamilyDebian {
		why = append(why, debianRestart(m.Host)...)
	} else if m.Platform.PackageUpdates() {
		out, err := m.Host.Run(ctx, "dnf", "needs-restarting", "-r")
		var ee *sys.ExitError
		if errors.As(err, &ee) && ee.Code == 1 {
			if pk := parseNeedsRestarting(string(out), !guarded); len(pk) > 0 {
				why = append(why, strings.Join(pk, ", ")+" updated since the NAS started")
			}
		}
	}
	r := &restartState{at: m.now(), need: len(why) > 0, why: strings.Join(why, "; ")}
	m.mu.Lock()
	m.restart = r
	m.mu.Unlock()
	return r.need, r.why
}

// RestartInWindow: restart in the window automatically when one is needed.
func (m *Manager) RestartInWindow() bool { return m.settings().Restart == "window" }

const askedKey = "updates_restart_window"

// RestartAsked reports a restart waiting for the next window.
func (m *Manager) RestartAsked() bool {
	if m.KV == nil {
		return false
	}
	v, _ := m.KV.Value(askedKey)
	return v == "1"
}

// SetRestartAsked records (or drops) a restart for the next window.
func (m *Manager) SetRestartAsked(on bool) {
	if m.KV == nil {
		return
	}
	v := ""
	if on {
		v = "1"
	}
	m.KV.SetValue(askedKey, v) //nolint:errcheck
}

// BootID identifies the running boot.
func (m *Manager) BootID() string {
	b, err := m.Host.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Run checks for updates a few minutes after packratd starts and then
// every 6 hours. Checking downloads metadata only. Packrat releases are
// checked only with automatic release checks on.
func (m *Manager) Run(ctx context.Context) {
	// the release card is current soon after a restart (one small request)
	go func() {
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			if m.settings().AutoCheck {
				m.CheckReleases(ctx) //nolint:errcheck
			}
		}
	}()
	wait := 3 * time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if m.Platform.SystemUpdates() && (m.Jobs == nil || m.Jobs.ActiveUpdate() == nil) {
			if _, err := m.Check(ctx, true); err != nil {
				slog.Warn("checking for updates", "err", err)
			}
		}
		if m.settings().AutoCheck {
			if v, _ := m.CheckReleases(ctx); v != nil && v.Error != "" {
				slog.Warn("checking for Packrat releases", "err", v.Error)
			}
		}
		wait = 6 * time.Hour
	}
}

// ---- the System › Updates page ---------------------------------------------

// About is the line under the page title.
type About struct {
	Packrat string `json:"packrat"`
	OS      string `json:"os"`
	Kernel  string `json:"kernel"`
	ZFS     string `json:"zfs,omitempty"`      // the ZFS tools' version
	ZFSKind string `json:"zfs_kind,omitempty"` // DKMS or kmod
	RootFS  string `json:"root_fs,omitempty"`
}

// RestartView is whether a restart is needed and what happens about it.
type RestartView struct {
	Needed bool   `json:"needed"`
	Why    string `json:"why,omitempty"`
	// Asked: a restart waits for the next window.
	Asked bool `json:"asked"`
	// Planned: there is a restart to cancel (Asked, a restart job, or an
	// automatic update that restarts after it installs).
	Planned bool `json:"planned"`
	// Policy: ask or window (updates.toml restart).
	Policy string `json:"policy"`
}

// Settings is updates.toml as the page and pkr show it.
type Settings struct {
	config.Updates
	AutoSecurity bool   `json:"auto_security"`
	Describe     string `json:"window_describe"`
	// FeedURL is the feed Packrat reads ("" = none); OfficialFeed the
	// one it reads when none is set.
	FeedURL      string `json:"feed_url"`
	OfficialFeed string `json:"official_feed"`
}

func settingsOf(u config.Updates) *Settings {
	return &Settings{Updates: u, AutoSecurity: u.Security(), Describe: u.Window.Describe(), FeedURL: u.FeedURL(), OfficialFeed: config.OfficialFeed}
}

// HistoryItem is one past update or restart.
type HistoryItem struct {
	ID       int64     `json:"id"`
	Finished time.Time `json:"finished"`
	Title    string    `json:"title"`
	Result   string    `json:"result"`
	State    string    `json:"state"`
	Outcome  string    `json:"outcome"`
	By       string    `json:"by"`
}

// View is GET /api/v1/updates.
type View struct {
	Supported bool `json:"supported"`
	Managing  bool `json:"managing"`
	// TimeZone is the NAS's zone: the window and the history are in it.
	TimeZone string `json:"time_zone"`
	About    About  `json:"about"`
	// Check is the latest list of updates (nil: never checked).
	Check *Check `json:"check"`
	// Job is the update or restart that is waiting or running.
	Job        *jobs.Job           `json:"job,omitempty"`
	Restart    RestartView         `json:"restart"`
	Kernel     *kernelguard.Report `json:"kernel,omitempty"`
	Settings   Settings            `json:"settings"`
	NextWindow *time.Time          `json:"next_window,omitempty"`
	// AutoRelease: the Packrat release the next window installs by itself
	// ("" none), as WindowDue decides (#242).
	AutoRelease string        `json:"auto_release,omitempty"`
	History     []HistoryItem `json:"history"`
	// Backup is the newest copy of /etc made before an update.
	Backup string `json:"backup,omitempty"`
	// Undo is how to put back the last update's packages.
	Undo string `json:"undo,omitempty"`
	// Release is the Packrat card: releases on the channel.
	Release *ReleaseView `json:"release"`
	// Tool is the package manager updates install with (dnf, apt).
	Tool string `json:"tool"`
	// Unattended: Debian's unattended-upgrades is on, and installs
	// updates beside Packrat (Q17: it should stay off).
	Unattended bool `json:"unattended,omitempty"`
}

// View gathers the page. It never downloads anything: Check does.
func (m *Manager) View(ctx context.Context, managing bool) *View {
	u := m.settings()
	v := &View{Supported: m.Platform.SystemUpdates(), Managing: managing, TimeZone: jobs.TimeZone(), Check: m.Last(), History: []HistoryItem{},
		Settings: *settingsOf(u)}
	v.About = m.about(ctx)
	v.Release = m.ReleaseView()
	v.Tool = m.Platform.UpdateTool()
	if m.Platform.Family == platform.FamilyDebian {
		v.Unattended = unattendedUpgrades(m.Host)
	}
	if m.Guard != nil {
		v.Kernel = m.Guard.Last()
		if v.Kernel == nil {
			v.Kernel, _ = m.Guard.Observe(ctx)
		}
	}
	need, why := m.Restart(ctx)
	v.Restart = RestartView{Needed: need, Why: why, Asked: m.RestartAsked(), Policy: u.Restart}
	v.Restart.Planned = v.Restart.Asked || (m.Jobs != nil && m.Jobs.RestartPlanned())
	if s, _, ok := u.Window.Next(m.now()); ok {
		v.NextWindow = &s
	}
	v.AutoRelease = m.AutoRelease()
	if m.Jobs != nil {
		if j := m.Jobs.ActiveUpdate(); j != nil {
			c := *j
			if len(c.Log) > 40 {
				c.Log = c.Log[len(c.Log)-40:]
			}
			v.Job = &c
		}
		past, _ := m.Jobs.Store.Kind("update", 12)
		for _, j := range past {
			it := HistoryItem{ID: j.ID, Title: j.Title, Result: j.Result, State: j.State, Outcome: j.Outcome, By: j.By}
			if j.Finished != nil {
				it.Finished = *j.Finished
			}
			v.History = append(v.History, it)
			if v.Backup == "" && j.State == jobs.Done && j.Params["installed"] != "" && j.Params["installed"] != "0" {
				v.Backup = j.Params["backup"]
				if h, _ := strconv.Atoi(j.Params["history"]); h > 0 {
					v.Undo = m.Platform.UndoHint(h)
				}
			}
		}
	}
	return v
}

func (m *Manager) about(ctx context.Context) About {
	a := About{Packrat: version.Version, OS: m.Platform.PrettyName}
	if b, err := m.Host.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		a.Kernel = strings.TrimSpace(string(b))
	}
	if m.Guard != nil {
		if r := m.Guard.Last(); r != nil {
			a.ZFS = r.Userland
		}
	}
	if m.Platform.Family == platform.FamilyDebian {
		if out, err := m.Host.Run(ctx, "dpkg-query", "-W", "-f=${Version}", "zfs-dkms"); err == nil && strings.TrimSpace(string(out)) != "" {
			a.ZFSKind = "DKMS"
		}
	} else if rpm, err := m.Host.Run(ctx, "rpm", sys.RPMZFSArgs...); err == nil || errors.As(err, new(*sys.ExitError)) {
		// rpm exits non-zero when one of them isn't installed ("package
		// kmod-zfs is not installed"), and still prints the others
		inst := parseRPM(string(rpm))
		switch {
		case inst["zfs-dkms.noarch"] != "":
			a.ZFSKind = "DKMS"
		case inst["kmod-zfs.x86_64"] != "":
			a.ZFSKind = "kmod"
		}
		if a.ZFS == "" && inst["zfs.x86_64"] != "" {
			a.ZFS = short(inst["zfs.x86_64"])
		}
	}
	if out, err := m.Host.Run(ctx, "findmnt", "-n", "-o", "FSTYPE", "/"); err == nil {
		a.RootFS = strings.TrimSpace(string(out))
	}
	return a
}

// ---- review and install ------------------------------------------------------

// Request is POST /api/v1/updates/plan and /apply.
type Request struct {
	What string `json:"what"` // system, security; packrat (a release), packrat-previous (go back)
	// Version: the Packrat release (packrat; "" = the newest).
	Version  string `json:"version,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// Plan is the review: what gets installed and what Packrat runs.
type Plan struct {
	What     string    `json:"what"`
	Version  string    `json:"version,omitempty"` // a Packrat release
	Packages []Package `json:"packages"`
	Commands []string  `json:"commands"`
	Notes    []string  `json:"notes"`
	Warnings []string  `json:"warnings,omitempty"`
	Pkr      string    `json:"pkr"`
	Revision string    `json:"revision"`
}

// Plan reviews an install against the latest check.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	if q.What == "packrat" || q.What == "packrat-previous" {
		return m.releasePlan(ctx, q)
	}
	if q.What != "system" && q.What != "security" {
		return nil, inputErr("install system or security, not %q", q.What)
	}
	if m.Jobs == nil {
		return nil, inputErr("installing updates isn't available")
	}
	c := m.Last()
	if c == nil {
		var err error
		if c, err = m.Check(ctx, true); err != nil {
			return nil, err
		}
	}
	pl := &Plan{What: q.What, Packages: selected(c, q.What), Pkr: "pkr update install " + q.What}
	services := map[string]bool{}
	for _, p := range pl.Packages {
		if p.Note != "" && p.Group != "kernel" && !strings.HasPrefix(p.Note, "the ZFS") {
			services[p.Name+": "+p.Note] = true
		}
	}
	if len(pl.Packages) == 0 {
		if q.What == "security" {
			return nil, inputErr("there are no security updates")
		}
		return nil, inputErr("everything is up to date")
	}
	j, err := m.Jobs.PrepareUpdate(q.What)
	if err != nil {
		return nil, err
	}
	pl.Commands = j.Commands
	pl.Revision = m.revision(q.What, pl.Packages)
	if m.Platform.Family == platform.FamilyDebian {
		pl.Notes = append(pl.Notes, "Nothing is erased. Packrat copies /etc first (root only), and apt logs the update in "+AptHistoryLog+". apt has no undo: an older version goes back by hand, if the archive still has it.",
			"apt keeps your changed config files (smb.conf, exports, …) and never removes a package in an upgrade; a new kernel comes beside the old one.")
	} else {
		pl.Notes = append(pl.Notes, "Check the listed replacements and removals. Packrat copies /etc first (root only), and dnf keeps a history entry, so the packages can be put back with dnf history undo.")
	}
	pl.Notes = append(pl.Notes, "It runs as a job: you can close the page, and it keeps going if packratd restarts. Packrat sends an alert when it ends.")
	if q.What == "security" && m.Platform.Family == platform.FamilyDebian {
		if lines, stanzas, err := securityEntries(m.Host); err != nil {
			return nil, inputErr("%s", err)
		} else if len(lines)+len(stanzas) == 0 {
			return nil, inputErr("apt's sources have no security archive (a suite ending in -security), so there are no security updates to install")
		}
		pl.Notes = append(pl.Notes, fmt.Sprintf("Only packages from Debian's security archive are installed (%d here): apt upgrades with this system's security entries as its only sources, copied to %s and %s.", len(pl.Packages), platform.AptSecurityList, platform.AptSecuritySources))
	} else if q.What == "security" {
		pl.Notes = append(pl.Notes, fmt.Sprintf("dnf upgrade --security installs only packages with a security advisory (%d here), and what those need.", len(pl.Packages)))
	}
	for _, p := range pl.Packages {
		if !p.Remove && p.Group == "kernel" && (p.Name == "kernel" || p.Name == "kernel-core" || strings.HasPrefix(p.Name, "linux-image-")) {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("Kernel %s needs a restart to take effect. It becomes the boot default only once its ZFS module works; until then the running kernel stays the default.", short(p.To)))
			break
		}
	}
	svc := make([]string, 0, len(services))
	for s := range services {
		svc = append(svc, s)
	}
	sort.Strings(svc)
	pl.Warnings = append(pl.Warnings, svc...) // the kernel first, then services by name
	return pl, nil
}

// Apply queues the reviewed install.
func (m *Manager) Apply(ctx context.Context, q Request, user string) (*jobs.Job, error) {
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	return m.Jobs.SubmitUpdate(ctx, jobs.UpdateRequest{What: q.What, Version: pl.Version, Revision: pl.Revision}, user)
}

// selected is what an install of what (system or security) installs,
// from check c.
func selected(c *Check, what string) []Package {
	out := []Package{}
	list := c.Packages
	if what == "security" && (c.Resolved || c.SecurityPackages != nil) {
		list = c.SecurityPackages // what apt's security-only upgrade installs
	}
	for _, p := range list {
		// Fedora's security transaction installs its dependencies too
		if p.Held || (what == "security" && !p.Security() && !c.Resolved) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// revision identifies what was reviewed: the scope, the packages it
// selects (name, arch, new version, why) and the package manager's
// command (#109). The /etc copy's name carries the time, so it isn't
// part of it.
func (m *Manager) revision(what string, pkgs []Package) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n", what, strings.Join(m.Platform.UpgradeCmd(what == "security"), " "))
	for _, p := range pkgs {
		fmt.Fprintf(h, "%s.%s %s %s %v\n", p.Name, p.Arch, p.To, p.Group, p.Security())
		if p.Remove {
			fmt.Fprintf(h, "remove %s\n", p.From)
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// StillReviewed asks apt or dnf again, with the package lists the job
// just downloaded (no second download), and returns an error naming what
// changed when the upgrade would no longer install what was reviewed
// (revision): a version that arrived after the review is never installed
// unseen (#172). The new check becomes the latest, so a new review shows
// it.
func (m *Manager) StillReviewed(ctx context.Context, what, revision string) error {
	if revision == "" {
		return nil
	}
	was := m.Last()
	c, err := m.check(ctx, false, true) // Fedora: the metadata just downloaded, which the upgrade uses
	if err != nil {
		return err
	}
	now := selected(c, what)
	if m.revision(what, now) == revision {
		return nil
	}
	return fmt.Errorf("the package lists changed since the review: %s. Review the update again", changes(selectedOrNil(was, what), now))
}

func selectedOrNil(c *Check, what string) []Package {
	if c == nil {
		return nil
	}
	return selected(c, what)
}

// changes names what differs between two selections, briefly: new
// versions first, then packages added and dropped.
func changes(before, after []Package) string {
	key := func(p Package) string { return p.Name + "." + p.Arch }
	old := map[string]Package{}
	for _, p := range before {
		old[key(p)] = p
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range after {
		seen[key(p)] = true
		switch o, ok := old[key(p)]; {
		case !ok && p.Remove:
			out = append(out, p.Name+" is now removed ("+p.Note+")")
		case !ok:
			out = append(out, p.Name+" "+p.To+" is new")
		case o.To != p.To:
			out = append(out, fmt.Sprintf("%s is now %s (reviewed %s)", p.Name, p.To, o.To))
		case o.Group != p.Group || o.Security() != p.Security():
			out = append(out, p.Name+" moved to "+p.Group)
		}
	}
	for _, p := range before {
		if !seen[key(p)] && p.Remove {
			out = append(out, p.Name+" is no longer removed")
		} else if !seen[key(p)] {
			out = append(out, p.Name+" is no longer offered")
		}
	}
	if len(out) == 0 {
		return "what the upgrade installs is different"
	}
	if len(out) > 5 {
		out = append(out[:5], fmt.Sprintf("and %d more", len(out)-5))
	}
	return strings.Join(out, ", ")
}

// RestartRequest is POST /api/v1/updates/restart.
type RestartRequest struct {
	// When: now (as soon as no long job runs; refused while one does),
	// window (in the next maintenance window), cancel (drop a restart
	// waiting for the window).
	When string `json:"when"`
}

// RestartResult says what happened.
type RestartResult struct {
	Message string    `json:"message"`
	Job     *jobs.Job `json:"job,omitempty"`
}

// RequestRestart restarts now, in the window, or drops a waiting restart.
func (m *Manager) RequestRestart(ctx context.Context, q RestartRequest, user string) (*RestartResult, error) {
	switch q.When {
	case "now":
		if m.Jobs == nil {
			return nil, inputErr("restarting isn't available")
		}
		j, err := m.Jobs.SubmitUpdate(ctx, jobs.UpdateRequest{What: "restart"}, user)
		if err != nil {
			return nil, err
		}
		return &RestartResult{Message: "The NAS restarts now. It is back in a few minutes.", Job: j}, nil
	case "window":
		m.SetRestartAsked(true)
		u := m.settings()
		msg := "The NAS restarts in the next maintenance window"
		if s, _, ok := u.Window.Next(m.now()); ok {
			msg += " (" + s.Format("Mon 2 Jan 15:04") + ")"
		}
		return &RestartResult{Message: msg + ", once no scrub, sync, rebuild or backup runs."}, nil
	case "cancel":
		if m.Jobs == nil {
			m.SetRestartAsked(false)
			return &RestartResult{Message: "No restart waits for the window."}, nil
		}
		msg, err := m.Jobs.CancelRestart(user)
		if err != nil {
			return nil, err
		}
		return &RestartResult{Message: msg}, nil
	}
	return nil, inputErr("restart now, window or cancel, not %q", q.When)
}

// RequestShutdown turns the NAS off now; refused while a long job runs.
func (m *Manager) RequestShutdown(ctx context.Context, user string) (*RestartResult, error) {
	if m.Jobs == nil {
		return nil, inputErr("shutting down isn't available")
	}
	j, err := m.Jobs.SubmitUpdate(ctx, jobs.UpdateRequest{What: "shutdown"}, user)
	if err != nil {
		return nil, err
	}
	return &RestartResult{Message: "The NAS shuts down now. It stays off until you turn it on again.", Job: j}, nil
}

// SettingsChange is POST /api/v1/updates/settings: fields left out stay.
type SettingsChange struct {
	Channel      *string        `json:"channel,omitempty"`
	Feed         *string        `json:"feed,omitempty"`
	AutoSecurity *bool          `json:"auto_security,omitempty"`
	AutoPackrat  *bool          `json:"auto_packrat,omitempty"`
	AutoCheck    *bool          `json:"auto_check,omitempty"`
	Restart      *string        `json:"restart,omitempty"`
	Window       *config.Window `json:"window,omitempty"`
	// FeedToken is a Gitea token for a private release feed ("" drops
	// it). It is kept in /etc/packrat/secrets, never shown again.
	FeedToken *string `json:"feed_token,omitempty"`
}

// SaveSettings changes updates.toml.
func (m *Manager) SaveSettings(c SettingsChange) (*Settings, error) {
	u, err := m.Config.Updates()
	if err != nil {
		return nil, err
	}
	if c.Channel != nil {
		u.Channel = *c.Channel
	}
	if c.Feed != nil {
		u.Feed = strings.TrimSpace(*c.Feed)
		if config.IsOfficialFeed(u.Feed) {
			u.Feed = "" // follows the official feed
		}
	}
	if c.AutoSecurity != nil {
		v := *c.AutoSecurity
		u.AutoSecurity = &v
	}
	if c.AutoPackrat != nil {
		u.AutoPackrat = *c.AutoPackrat
	}
	if c.AutoCheck != nil {
		u.AutoCheck = *c.AutoCheck
	}
	// installing releases automatically needs checks: turning that on
	// turns checks on, turning checks off turns it off
	if c.AutoPackrat != nil && *c.AutoPackrat && c.AutoCheck == nil {
		u.AutoCheck = true
	}
	if !u.AutoCheck {
		u.AutoPackrat = false
	}
	if c.Restart != nil {
		u.Restart = *c.Restart
	}
	if c.Window != nil {
		u.Window = *c.Window
	}
	was, _ := m.Config.Updates()
	if err := m.Config.SaveUpdates(u); err != nil {
		return nil, inputErr("%s", err.Error())
	}
	if releaseSource(was) != releaseSource(u) {
		m.forgetReleases() // another channel or feed: what was checked doesn't apply (#152)
	}
	if c.FeedToken != nil {
		if err := m.SaveFeedToken(*c.FeedToken); err != nil {
			return nil, err
		}
	}
	if u.AutoCheck && (c.Feed != nil || c.Channel != nil || c.FeedToken != nil || c.AutoCheck != nil) {
		m.bg.Add(1)
		go func() {
			defer m.bg.Done()
			m.CheckReleases(context.Background()) //nolint:errcheck
		}()
	}
	return settingsOf(u), nil
}

// releasePlan reviews installing a Packrat release, or going back.
func (m *Manager) releasePlan(ctx context.Context, q Request) (*Plan, error) {
	if m.Jobs == nil {
		return nil, inputErr("installing releases isn't available")
	}
	v := m.ReleaseView()
	if !v.CanInstall {
		return nil, inputErr("Packrat doesn't know where packratd and pkr are installed")
	}
	pl := &Plan{What: q.What, Packages: []Package{}}
	switch q.What {
	case "packrat":
		if v.Latest == nil && v.Feed {
			// not checked since packratd started, or the check failed:
			// asking to install is asking to look (#471)
			var err error
			if v, err = m.CheckReleases(ctx); err != nil {
				return nil, err
			}
		}
		if v.Latest == nil {
			if v.Error != "" {
				return nil, inputErr("%s", v.Error)
			}
			return nil, inputErr("no Packrat release on the %s channel (check the release feed)", v.Channel)
		}
		if q.Version != "" && q.Version != v.Latest.Version {
			return nil, inputErr("%s is not the newest release on the %s channel (that is %s)", q.Version, v.Channel, v.Latest.Version)
		}
		if !v.Available {
			return nil, inputErr("Packrat %s is already running", v.Running)
		}
		pl.Version = v.Latest.Version
		pl.Pkr = "pkr update install packrat " + pl.Version
		pl.Notes = []string{"Packrat checks the release's signature and every file's checksum before it replaces anything. Installing replaces packratd and pkr and restarts packratd, in seconds and without a reboot. Running jobs (scrubs, syncs, backups) carry on.",
			"The programs it replaces are kept, so you can go back to " + v.Running + "."}
		if pkg := v.Install; pkg == "rpm" || pkg == "deb" {
			tool := map[string]string{"rpm": "dnf", "deb": "apt"}[pkg]
			pl.Notes = []string{"Packrat checks the release's signature and the package's checksum before it installs anything. Then " + tool + " installs the ." + pkg + " (Packrat came as one), and the package restarts packratd, in seconds and without a reboot. Running jobs (scrubs, syncs, backups) carry on.",
				"To go back to " + v.Running + " later, Packrat downloads its package from the release feed again."}
		}
		if v.Dev {
			pl.Warnings = []string{"This NAS runs a development build (" + v.Running + "), not a release."}
		}
		if v.Latest.Channel == "beta" {
			pl.Warnings = append(pl.Warnings, "This is a Beta release: a test build that may change.")
		}
	case "packrat-previous":
		if v.Previous == "" {
			return nil, inputErr("there is no previous Packrat to go back to")
		}
		pl.Version = v.Previous
		pl.Pkr = "pkr update install packrat-previous"
		pl.Notes = []string{"Puts Packrat " + v.Previous + " back (the programs kept by the last install) and restarts packratd. " + v.Running + " is kept in turn."}
		if pkg := v.Install; pkg == "rpm" || pkg == "deb" {
			pl.Notes = []string{"Downloads Packrat " + v.Previous + "'s ." + pkg + " from the release feed, checks it, and installs it over " + v.Running + " with " + map[string]string{"rpm": "dnf downgrade", "deb": "apt"}[pkg] + "; the package restarts packratd."}
		}
	}
	j, err := m.Jobs.PrepareRelease(q.What, pl.Version)
	if err != nil {
		return nil, err
	}
	pl.Commands = j.Commands
	// the version, and where it was checked: a review made on another
	// channel or feed doesn't install (#152)
	h := sha256.Sum256([]byte(releaseSource(m.settings())))
	pl.Revision = q.What + ":" + pl.Version + ":" + hex.EncodeToString(h[:4])
	return pl, nil
}
