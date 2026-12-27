// Package copies stores ZFS copies for linked systems (Phase 20): the
// receiving side of replication to a linked system. An admin here allows a
// linked system to store copies, in a pool here and up to a limit; that
// system's Packrat then sends its public key and its plans over the link,
// and its copies over SSH.
//
// Each sender has an account of its own. sshd holds it to one command
// (packratd -receive-copies, see serve.go), ZFS to receiving into its own
// dataset, POOL/replicas/SENDER, and sending its own copies back: it can't
// change or destroy what is there. Old copies are removed here (see prune.go), by the
// sender's plans but never below what this NAS always keeps.
package copies

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/platform"
	"packrat/internal/signin"
	"packrat/internal/snapshots"
	"packrat/internal/stale"
	"packrat/internal/steps"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// GateDir holds a file for each account that may store copies now, naming
// its dataset. The accounts' forced command reads it (it isn't root, so it
// can't read copies.toml); packratd writes and removes them.
const GateDir = "/run/packrat/copies"

// NeedsVersion is the first Packrat that stores copies for linked systems.
const NeedsVersion = "1.12"

// BackVersion is the first Packrat that sends them back.
const BackVersion = "1.12.1"

// SettingsVersion is the first Packrat that stores their settings backups.
const SettingsVersion = "1.12.2"

// KV keeps when each copy arrived.
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

// Manager keeps the senders and their copies.
type Manager struct {
	Host     steps.Host
	Store    *config.Store
	Platform platform.Info
	KV       KV
	Managing func() bool
	Self     func() string // this NAS's name, for messages
	GateDir  string        // default GateDir
	Now      func() time.Time
	// Cert reads the certificate of the Packrat at an address ("": none
	// answered). nil: not asked.
	Cert func(ctx context.Context, addr string) string

	certs  stale.Cache[string] // by link and address
	mu     sync.Mutex
	seenMu sync.Mutex
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

func (m *Manager) gateDir() string {
	if m.GateDir != "" {
		return m.GateDir
	}
	return GateDir
}

func (m *Manager) managing() bool { return m.Managing != nil && m.Managing() }

// ErrInput is a problem with the request (400); ErrStale a plan that
// changed since it was reviewed (409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("something changed since you reviewed this; review it again and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Message is an error without ErrInput's prefix.
func Message(err error) string { return strings.TrimPrefix(err.Error(), ErrInput.Error()+": ") }

// DefaultKeep is what's always kept to start with.
var DefaultKeep = config.Keep{Daily: 7}

// peerOf is the link a sender's permission belongs to now, if any.
func peerOf(sy config.Systems, name string) (config.SystemPeer, bool) {
	for _, p := range sy.Peers {
		if p.Name == name {
			return p, true
		}
	}
	return config.SystemPeer{}, false
}

// linkOpen: the permission is on, and for the link the system has now. A
// system that links again under a name (a new token) isn't the one that
// was allowed until an admin says so.
func linkOpen(s config.CopySender, sy config.Systems) bool {
	p, ok := peerOf(sy, s.Name)
	return s.Allowed && ok && p.TokenHash == s.Peer
}

// ---- the gate ---------------------------------------------------------------

// Sync brings the gate and the accounts' keys in line with copies.toml,
// the links and the mode: after any change to them, and every few seconds
// for the ones made elsewhere.
func (m *Manager) Sync() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sync()
}

func (m *Manager) sync() error {
	c, err := m.Store.Copies()
	if err != nil {
		return m.closeAll(err)
	}
	sy, err := m.Store.Systems()
	if err != nil {
		return m.closeAll(err)
	}
	errs := []error{m.noteLinks(c, sy)}
	dir := m.gateDir()
	want := map[string]string{}
	for _, s := range c.Senders {
		if !sys.CopiesAccount(s.Account) {
			continue
		}
		open := linkOpen(s, sy) && m.managing()
		if open {
			want[s.Account] = s.Dataset + "\n"
			if s.Settings {
				want[s.Account] += sys.CopiesSettingsDir(s.Name) + "\n"
			}
		}
		if m.managing() {
			errs = append(errs, m.writeKey(s.Account, map[bool]string{true: s.Key}[open]))
		}
	}
	old, _ := os.ReadDir(dir)
	for _, e := range old {
		if want[e.Name()] == "" {
			errs = append(errs, os.Remove(filepath.Join(dir, e.Name())))
		}
	}
	for acc, ds := range want {
		p := filepath.Join(dir, acc)
		if b, err := os.ReadFile(p); err == nil && string(b) == ds {
			continue
		}
		errs = append(errs, writeGate(dir, p, ds))
	}
	return errors.Join(errs...)
}

// closeAll: what is allowed can't be read, so nothing is.
func (m *Manager) closeAll(why error) error {
	old, _ := os.ReadDir(m.gateDir())
	for _, e := range old {
		os.Remove(filepath.Join(m.gateDir(), e.Name())) //nolint:errcheck
	}
	return why
}

func writeGate(dir, p, ds string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gate*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(ds)
	err = errors.Join(err, tmp.Chmod(0o644), tmp.Close())
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

const noKey = "# Written by Packrat: this account may not sign in now.\n"

func keyText(key string) string {
	if key == "" {
		return noKey
	}
	return "# Written by Packrat: a linked system's key, for storing its copies and reading them back only.\nrestrict " + key + "\n"
}

func (m *Manager) writeKey(account, key string) error {
	p := sys.CopiesKeysDir + account
	old, err := m.Host.ReadFile(p)
	if (err != nil && key == "") || (err == nil && string(old) == keyText(key)) {
		return nil
	}
	return m.Host.WriteFile(p, []byte(keyText(key)))
}

// ConfText is the accounts' sshd rules. ForceCommand: whatever the key's
// owner asks for, sshd runs only this.
func ConfText() string {
	var b strings.Builder
	b.WriteString(`# Written by Packrat: the accounts linked systems store their copies with
# (System > Systems). Keys only, and only one command: receiving copies,
# and sending a system its own copies back.
Match User ` + sys.CopiesAccountPrefix + "*\n")
	for _, l := range []string{
		"AuthorizedKeysFile " + sys.CopiesKeysDir + "%u",
		"AuthorizedKeysCommand none",
		"ForceCommand " + path.Join(sys.SelfDir(), "packratd") + " -receive-copies",
		"PasswordAuthentication no",
		"KbdInteractiveAuthentication no",
		"PermitTTY no",
		"AllowTcpForwarding no",
		"AllowAgentForwarding no",
		"AllowStreamLocalForwarding no",
		"X11Forwarding no",
		"PermitTunnel no",
		"PermitUserRC no",
	} {
		b.WriteString("\t" + l + "\n")
	}
	return b.String()
}

const confOff = "# Written by Packrat: no linked system stores copies here.\n"

// ---- plan and apply -----------------------------------------------------------

// Request changes what a linked system may store here.
type Request struct {
	// Action: allow (also changes the settings), stop, remove,
	// remove_settings (only the copies of its settings); and for a
	// system that linked again under the name of one whose copies are here,
	// hand_over (they're its copies now) or refuse.
	Action string `json:"action"`
	Name   string `json:"name"`
	Pool   string `json:"pool,omitempty"`
	// Limit: the most space its copies may take, as ZFS writes it (12T);
	// "" is no limit.
	Limit string `json:"limit,omitempty"`
	// AlwaysKeep: never removed, whatever its plans say (nil: 7 daily, or
	// as it is).
	AlwaysKeep *config.Keep `json:"always_keep,omitempty"`
	// Confirm: remove and remove_settings, the system's name typed.
	Confirm string `json:"confirm,omitempty"`
	// From: hand_over, whose copies they were (Takeover.From).
	From     string `json:"from,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// Plan is what a change will do.
type Plan struct {
	Action   string   `json:"action"`
	Name     string   `json:"name"`
	Dataset  string   `json:"dataset"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	// From names the system whose copies are handed over: NAME@DATE, the
	// day it was linked.
	From     string `json:"from,omitempty"`
	Revision string `json:"revision"`

	sender config.CopySender
	before string
	steps  []steps.Step
}

// Result is what Apply did.
type Result struct {
	OK    bool     `json:"ok"`
	Plan  Plan     `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
}

func find(c config.Copies, name string) (config.CopySender, bool) {
	for _, s := range c.Senders {
		if s.Name == name {
			return s, true
		}
	}
	return config.CopySender{}, false
}

func jsonOf(v any) string { b, _ := json.Marshal(v); return string(b) }

// stable is a sender without what its own system sends (key, plans): that
// may change between a review and its apply.
func stable(s config.CopySender) string {
	s.Key, s.Plans, s.Link, s.SettingsPlan = "", nil, config.CopyLink{}, config.CopySettings{}
	return jsonOf(s)
}

func (m *Manager) exists(ctx context.Context, ds string) (bool, error) {
	_, err := m.Host.Run(ctx, "zfs", "list", "-H", "-o", "name", ds)
	var ee *sys.ExitError
	if errors.As(err, &ee) && strings.Contains(ee.Stderr, "does not exist") {
		return false, nil
	}
	return err == nil, err
}

// Pool is a ZFS pool here that copies can go to.
type Pool struct {
	Name string `json:"name"`
	Free int64  `json:"free_bytes"`
}

func (m *Manager) pools(ctx context.Context) ([]Pool, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-o", "name,available", "-d", "0")
	if errors.Is(err, sys.ErrNotInstalled) {
		return []Pool{}, nil
	}
	if err != nil {
		return []Pool{}, err
	}
	ps := []Pool{}
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Split(l, "\t"); len(f) == 2 && !strings.Contains(f[0], "/") {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			ps = append(ps, Pool{f[0], n})
		}
	}
	return ps, nil
}

// LimitBytes is a limit in bytes (0: none, or not a size).
func LimitBytes(s string) int64 {
	if s == "" {
		return 0
	}
	mul := int64(1)
	if i := strings.IndexByte("KMGTP", s[len(s)-1]); i >= 0 {
		mul = 1 << (10 * (i + 1))
		s = s[:len(s)-1]
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return int64(f * float64(mul))
}

func keepArg(k config.Keep) string {
	var parts []string
	for _, x := range []struct {
		n int
		k string
	}{{k.Frequent, "frequent"}, {k.Hourly, "hourly"}, {k.Daily, "daily"}, {k.Weekly, "weekly"}, {k.Monthly, "monthly"}, {k.Yearly, "yearly"}} {
		if x.n > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", x.k, x.n))
		}
	}
	return strings.Join(parts, ",")
}

func validKeep(k config.Keep) error {
	sum := 0
	for _, n := range []int{k.Frequent, k.Hourly, k.Daily, k.Weekly, k.Monthly, k.Yearly} {
		if n < 0 || n > 10000 {
			return inputErr("keep counts: 0 to 10000 each")
		}
		sum += n
	}
	if sum == 0 {
		return inputErr("keep at least one copy")
	}
	return nil
}

// Plan works out a change. Allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	c, err := m.Store.Copies()
	if err != nil {
		return nil, err
	}
	sy, err := m.Store.Systems()
	if err != nil {
		return nil, err
	}
	old, known := find(c, q.Name)
	pl := &Plan{Action: q.Action, Name: q.Name, Commands: []string{}, before: stable(old)}
	peer, linked := peerOf(sy, q.Name)
	switch q.Action {
	case "allow":
		if !linked {
			return nil, inputErr("no system named %s can open this NAS: it has to be linked to this one first", q.Name)
		}
		if err := m.planAllow(ctx, q, c, old, known, peer, pl); err != nil {
			return nil, err
		}
	case "hand_over", "refuse":
		if err := m.planTakeover(ctx, q, c, old, known, peer, linked, pl); err != nil {
			return nil, err
		}
	case "stop", "remove":
		if !known {
			return nil, inputErr("%s doesn't store copies here", q.Name)
		}
		pl.sender, pl.Dataset = old, old.Dataset
		pl.sender.Allowed = false
		if q.Action == "stop" {
			pl.Pkr = "pkr systems stop-copies " + q.Name
			pl.Notes = append(pl.Notes, fmt.Sprintf("%s's key stops working here at once. The copies in %s stay, and nothing more is removed from them.", q.Name, old.Dataset))
			break
		}
		pl.Pkr = "pkr systems remove-copies " + q.Name
		there, err := m.exists(ctx, old.Dataset)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", old.Dataset, err)
		}
		if there {
			pl.steps = append(pl.steps, steps.Step{Cmd: []string{"zfs", "destroy", "-r", old.Dataset}})
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("This deletes every copy %s stores here, for good. If %s has lost its data, they may be the only ones left.", q.Name, q.Name))
		}
		if m.hasAccount(ctx, old.Account) {
			pl.steps = append(pl.steps, steps.Step{Cmd: []string{"userdel", old.Account}})
		}
		pl.Notes = append(pl.Notes, q.Name+" may no longer store copies here. Its plans fail from the next run on: turn them off there.")
	case "remove_settings":
		if !known || !m.settingsThere(ctx, old) {
			return nil, inputErr("no copies of %s's settings are here", q.Name)
		}
		pl.sender, pl.Dataset = old, sys.CopiesSettings(old.Dataset)
		pl.Pkr = "pkr systems remove-copies " + q.Name + " --settings"
		pl.steps = append(pl.steps, steps.Step{Cmd: []string{"zfs", "destroy", "-r", pl.Dataset}})
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("This deletes every copy of %s's settings here, for good. If %s has lost its system disk, they may be the only ones left.", q.Name, q.Name))
		if linkOpen(old, sy) && old.Settings {
			for _, c := range sys.CopiesSettingsSteps(old.Dataset, old.Account) {
				pl.steps = append(pl.steps, steps.Step{Cmd: c})
			}
			pl.Notes = append(pl.Notes, "Its datasets' copies stay. It may still keep its settings here: its next backup starts a new, empty set.")
		} else {
			pl.Notes = append(pl.Notes, "Its datasets' copies stay.")
		}
	default:
		return nil, inputErr("unknown action %q (allow, stop, remove, remove_settings, hand_over, refuse)", q.Action)
	}
	for _, s := range pl.steps {
		if s.Path != "" {
			pl.Commands = append(pl.Commands, "write "+s.Path)
		} else {
			pl.Commands = append(pl.Commands, s.Show())
		}
	}
	h := sha256.Sum256([]byte(jsonOf([]any{pl.Action, pl.Name, pl.Commands, pl.Pkr, pl.Notes, pl.Warnings, stable(pl.sender), pl.before})))
	pl.Revision = hex.EncodeToString(h[:])[:16]
	return pl, nil
}

func (m *Manager) hasAccount(ctx context.Context, a string) bool {
	if a == "" {
		return false
	}
	_, err := m.Host.Run(ctx, "getent", "passwd", a)
	return err == nil
}

func (m *Manager) freeAccount(ctx context.Context, c config.Copies) (string, error) {
	for i := 1; i < 1000; i++ {
		a := sys.CopiesAccountPrefix + strconv.Itoa(i)
		if !slices.ContainsFunc(c.Senders, func(s config.CopySender) bool { return s.Account == a }) && !m.hasAccount(ctx, a) {
			return a, nil
		}
	}
	return "", inputErr("too many systems store copies here")
}

func (m *Manager) planAllow(ctx context.Context, q Request, c config.Copies, old config.CopySender, known bool, peer config.SystemPeer, pl *Plan) error {
	s := old
	s.Name, s.Allowed, s.Peer, s.Limit = q.Name, true, peer.TokenHash, q.Limit
	if q.Pool == "" {
		q.Pool = old.Pool
	}
	if q.Pool == "" {
		return inputErr("choose the pool %s's copies go to", q.Name)
	}
	pools, err := m.pools(ctx)
	if err != nil {
		return fmt.Errorf("reading the pools: %w", err)
	}
	i := slices.IndexFunc(pools, func(p Pool) bool { return p.Name == q.Pool })
	if i < 0 {
		return inputErr("there is no ZFS pool %s here: copies need one", q.Pool)
	}
	if s.Limit != "" && (!sys.DatasetProp("quota="+s.Limit, false) || LimitBytes(s.Limit) < 1<<30) {
		return inputErr("%q isn't a limit: at least 1G, like 500G or 12T", s.Limit)
	}
	if q.AlwaysKeep != nil {
		s.AlwaysKeep = *q.AlwaysKeep
	} else if !known {
		s.AlwaysKeep = DefaultKeep
	}
	if err := validKeep(s.AlwaysKeep); err != nil {
		return err
	}
	s.Pool, s.Dataset = q.Pool, sys.CopiesDataset(q.Pool, q.Name)
	pl.Dataset = s.Dataset
	if known && old.Pool != s.Pool {
		if there, err := m.exists(ctx, old.Dataset); err != nil || there {
			return inputErr("%s's copies are on %s already: to move them to %s, remove them first (its next runs send everything again)", q.Name, old.Pool, s.Pool)
		}
	}
	there, err := m.exists(ctx, s.Dataset)
	if err != nil {
		return fmt.Errorf("reading %s: %w", s.Dataset, err)
	}
	add := func(cmd ...string) { pl.steps = append(pl.steps, steps.Step{Cmd: cmd}) }
	if s.Account == "" {
		if s.Account, err = m.freeAccount(ctx, c); err != nil {
			return err
		}
	}
	account := m.hasAccount(ctx, s.Account)
	if !account {
		add(sys.CopiesUseradd(s.Account)...)
	}
	parent := s.Pool + "/" + sys.CopiesParent
	if ok, err := m.exists(ctx, parent); err != nil {
		return fmt.Errorf("reading %s: %w", parent, err)
	} else if !ok {
		add(sys.CopiesCreate(parent, "")...)
	}
	if !there {
		add(sys.CopiesCreate(s.Dataset, s.Limit)...)
	} else {
		now := m.quota(ctx, s.Dataset)
		if now != LimitBytes(s.Limit) {
			lim := s.Limit
			if lim == "" {
				lim = "none"
			}
			add("zfs", "set", "quota="+lim, s.Dataset)
		}
		if used, _ := m.used(ctx, s.Dataset); s.Limit != "" && used >= LimitBytes(s.Limit) {
			pl.Warnings = append(pl.Warnings, "Its copies take more than that already: nothing more arrives until old ones are removed or the limit is raised.")
		}
	}
	s.ReadBack, s.Settings, s.Refused = true, true, ""
	if !there || !account || !old.ReadBack || !linkOpen(old, config.Systems{Peers: []config.SystemPeer{peer}}) {
		add(sys.CopiesAllow(s.Account, s.Dataset)...)
	}
	if err := m.settingsSteps(ctx, s, there, account, pl); err != nil {
		return err
	}
	if old.Peer != s.Peer {
		// another link: its system sends its key again
		s.Key, s.Link, s.SettingsPlan = "", linkOf(peer), config.CopySettings{}
		if there && q.Action == "allow" {
			names, err := m.holds(ctx, old, s.Dataset)
			switch {
			case err != nil:
				return fmt.Errorf("reading %s: %w", s.Dataset, err)
			case len(names) > 0 && known:
				// it would read them too: its own question, with whose they are
				return inputErr("%s holds copies the earlier %s left. If the one linked now is the same NAS, hand them over in Backups › Copies from other systems (pkr systems hand-over %s --from %s). If it isn't, remove those copies first, or link it under another name", s.Dataset, q.Name, q.Name, fromOf(old))
			case len(names) > 0:
				pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s holds copies already, and this NAS has no record of who sent them. %s can add to them and read them. Allow this only if they're its own.", s.Dataset, q.Name))
			}
		}
	}
	m.sshSteps(ctx, pl)
	lim := ""
	if s.Limit != "" {
		lim = ", up to " + s.Limit
	}
	if known && !old.ReadBack && linkOpen(old, config.Systems{Peers: []config.SystemPeer{peer}}) {
		pl.Notes = append(pl.Notes, fmt.Sprintf("New: %s can also bring its own copies back. It was allowed before Packrat %s, which added that.", q.Name, BackVersion))
	}
	if known && !old.Settings && linkOpen(old, config.Systems{Peers: []config.SystemPeer{peer}}) {
		pl.Notes = append(pl.Notes, fmt.Sprintf("New: %s can also keep its settings backup here. It was allowed before Packrat %s, which added that.", q.Name, SettingsVersion))
	}
	pl.Notes = append(pl.Notes,
		fmt.Sprintf("Copies from %s go to %s%s. It can bring them back, but can't change or delete them: this NAS removes old ones, as %s's plans ask, but always keeps at least %s.", q.Name, s.Dataset, lim, q.Name, snapshots.KeepText(s.AlwaysKeep)),
		fmt.Sprintf("Its settings backup can go here too. %s encrypts it, so this NAS can't read it. Every copy of it stays until you remove them, and counts toward the limit.", q.Name),
		"They arrive over SSH. If this NAS's firewall is on, SSH has to be open to "+q.Name+".")
	if peer.Access == "full" {
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s has full control of this NAS, so someone who takes over %s could still delete the copies. Make it watch only: storing copies works either way.", q.Name, q.Name))
	}
	pl.Pkr = "pkr systems allow-copies " + q.Name + " --pool " + s.Pool
	if s.Limit != "" {
		pl.Pkr += " --limit " + s.Limit
	}
	pl.Pkr += " --always-keep " + keepArg(s.AlwaysKeep)
	pl.sender = s
	return nil
}

// sshSteps: sshd's rules for the accounts, checked before it reloads.
func (m *Manager) sshSteps(ctx context.Context, pl *Plan) {
	svc := m.Platform.SSHService()
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", svc)
	active := strings.TrimSpace(string(out)) == "active"
	if !active {
		pl.Warnings = append(pl.Warnings, "SSH is off on this NAS, and copies arrive over it: turn it on in System › Services.")
	}
	old, err := m.Host.ReadFile(sys.CopiesDropIn)
	if err == nil && string(old) == ConfText() {
		return
	}
	undo := string(old)
	if err != nil {
		undo = confOff
	}
	pl.steps = append(pl.steps, steps.Step{Path: sys.CopiesDropIn, Data: []byte(ConfText())},
		steps.Step{Cmd: []string{"sshd", "-t"}, Check: true, Undo: map[string][]byte{sys.CopiesDropIn: []byte(undo)},
			Fail: "the new SSH settings didn't pass sshd -t, so the old ones were put back and sshd wasn't reloaded"})
	if active {
		pl.steps = append(pl.steps, steps.Step{Cmd: []string{"systemctl", "reload", svc}})
	}
}

func (m *Manager) number(ctx context.Context, prop, ds string) (int64, error) {
	out, err := m.Host.Run(ctx, "zfs", "get", "-Hp", "-o", "value", prop, ds)
	if err != nil {
		return 0, err
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return n, nil
}

func (m *Manager) quota(ctx context.Context, ds string) int64 {
	n, _ := m.number(ctx, "quota", ds)
	return n
}
func (m *Manager) used(ctx context.Context, ds string) (int64, error) {
	return m.number(ctx, "used", ds)
}

// Apply runs the reviewed plan. Managing mode is checked by the caller and
// again by the host.
func (m *Manager) Apply(ctx context.Context, q Request) (*Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	if q.Action == "hand_over" && q.From != pl.From {
		return nil, inputErr("say whose copies you hand over: %s", pl.From)
	}
	if (q.Action == "remove" || q.Action == "remove_settings") && q.Confirm != q.Name {
		return nil, inputErr("type %s to remove its copies", q.Name)
	}
	res := &Result{Plan: *pl, OK: true, Log: []string{}}
	fail := func(err error) (*Result, error) {
		res.OK, res.Error = false, err.Error()
		return res, nil
	}
	save := func() error {
		err := m.Store.UpdateCopies(func(c *config.Copies) error {
			s := pl.sender
			cur, ok := find(*c, q.Name)
			if stable(cur) != pl.before {
				return ErrStale
			}
			// what its system sent meanwhile stays
			if ok {
				s.Plans = cur.Plans
				if s.Peer == cur.Peer {
					s.Key, s.Link, s.SettingsPlan = cur.Key, cur.Link, cur.SettingsPlan
				}
			}
			if s.Allowed && !cur.Allowed {
				s.SettingsPlan.Since = m.now().UTC()
			}
			for i := range s.Plans {
				if s.Allowed && (!cur.Allowed || cur.Peer != s.Peer) {
					s.Plans[i].Since = m.now().UTC() // nothing was due while it was off
				}
			}
			c.Senders = slices.DeleteFunc(c.Senders, func(x config.CopySender) bool { return x.Name == q.Name })
			c.Senders = append(c.Senders, s)
			slices.SortFunc(c.Senders, func(a, b config.CopySender) int { return strings.Compare(a.Name, b.Name) })
			return nil
		})
		if err == nil {
			res.Log = append(res.Log, "~ /etc/packrat/copies.toml")
			err = m.sync()
		}
		return err
	}
	opens := q.Action == "allow" || q.Action == "hand_over"
	if !opens && q.Action != "remove_settings" {
		// first what lets copies in, then the copies
		if err := save(); err != nil {
			return fail(err)
		}
	}
	log, err := steps.Run(ctx, m.Host, pl.steps)
	res.Log = append(res.Log, log...)
	if err != nil {
		return fail(err)
	}
	switch {
	case opens:
		if err := save(); err != nil {
			return fail(err)
		}
		// known from the start, for the day another system asks for these
		m.noteCert(ctx, pl.sender)
	case q.Action == "remove_settings":
		// its next copy is due a day from now, not since the last one
		if err := m.Store.UpdateCopies(func(c *config.Copies) error {
			for i := range c.Senders {
				if c.Senders[i].Name == q.Name && c.Senders[i].SettingsPlan.On {
					c.Senders[i].SettingsPlan.Since = m.now().UTC()
				}
			}
			return nil
		}); err != nil {
			return fail(err)
		}
	case q.Action == "remove":
		if err := m.Store.UpdateCopies(func(c *config.Copies) error {
			c.Senders = slices.DeleteFunc(c.Senders, func(x config.CopySender) bool { return x.Name == q.Name })
			return nil
		}); err != nil {
			return fail(err)
		}
		res.Log = append(res.Log, "~ /etc/packrat/copies.toml")
	}
	return res, nil
}

// ---- what a linked system calls, with its token -------------------------------

// Info is what a linked system is told about storing copies here.
type Info struct {
	Name    string `json:"name"`
	Allowed bool   `json:"allowed"`
	// Reason: why it can't store copies now, for a person there.
	Reason string `json:"reason,omitempty"`
	// Waits: copies of an earlier system of its name are here, and an admin
	// hasn't said yet whether they're its own.
	Waits    bool     `json:"waits,omitempty"`
	Pool     string   `json:"pool,omitempty"`
	Dataset  string   `json:"dataset,omitempty"`
	Account  string   `json:"account,omitempty"`
	Port     int      `json:"port,omitempty"`
	HostKeys []string `json:"host_keys,omitempty"` // "type base64"
	// Key: the public key this NAS has for it.
	Key        string `json:"key,omitempty"`
	Limit      string `json:"limit,omitempty"`
	Used       int64  `json:"used_bytes"`
	Free       int64  `json:"free_bytes"` // under the limit, and in the pool
	AlwaysKeep string `json:"always_keep,omitempty"`
	// Settings: whether its settings backup may go here (nil: this
	// Packrat is older than that).
	Settings *InfoSettings `json:"settings,omitempty"`
	// Plans: a digest of the plans this NAS knows (PlansDigest).
	Plans string `json:"plans"`
}

// InfoSettings is what it's told about its settings backup.
type InfoSettings struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
	// On and Time: when it runs, as this NAS was told last.
	On   bool   `json:"on"`
	Time string `json:"time,omitempty"`
}

// PlansDigest tells whether two lists of plans are the same, whenever they
// were first heard of.
func PlansDigest(ps []config.CopyPlan) string {
	ps = slices.Clone(ps)
	for i := range ps {
		ps[i].Since = time.Time{}
	}
	slices.SortFunc(ps, func(a, b config.CopyPlan) int { return strings.Compare(a.Name, b.Name) })
	h := sha256.Sum256([]byte(jsonOf(ps)))
	return hex.EncodeToString(h[:8])
}

// Info answers the linked system called name.
func (m *Manager) Info(ctx context.Context, name string) (Info, error) {
	in := Info{Name: m.Self(), Settings: &InfoSettings{}}
	c, err := m.Store.Copies()
	if err != nil {
		return in, err
	}
	sy, err := m.Store.Systems()
	if err != nil {
		return in, err
	}
	s, ok := find(c, name)
	if !ok || !linkOpen(s, sy) {
		if ps, err := m.pools(ctx); err == nil && len(ps) == 0 {
			in.Reason = "Has no ZFS pool, so it can't receive these copies."
			return in, nil
		}
		if p, linked := peerOf(sy, name); ok && linked && p.TokenHash != s.Peer && p.TokenHash != s.Refused {
			if names, err := m.holds(ctx, s, s.Dataset); err == nil && len(names) > 0 {
				in.Waits = true
				in.Reason = fmt.Sprintf("Holds the copies an earlier %s left, and waits for its admin to say they're this NAS's: on %s, Backups › Copies from other systems.", name, m.Self())
				return in, nil
			}
		}
		in.Reason = fmt.Sprintf("Doesn't store copies for this NAS yet. Allow it on %s: System › Systems.", m.Self())
		return in, nil
	}
	in.Pool, in.Dataset, in.Account, in.Key, in.Limit = s.Pool, s.Dataset, s.Account, s.Key, s.Limit
	in.AlwaysKeep, in.Plans = snapshots.KeepText(s.AlwaysKeep), PlansDigest(s.Plans)
	in.Port, in.HostKeys = m.sshPort(), m.hostKeys()
	if !m.managing() {
		in.Reason = "Is in read-only mode, so it can't store copies now."
		return in, nil
	}
	if in.Used, err = m.used(ctx, s.Dataset); err != nil {
		in.Reason = fmt.Sprintf("Can't store copies now: %s can't be read there.", s.Dataset)
		return in, nil
	}
	in.Free, _ = m.number(ctx, "available", s.Dataset)
	in.Allowed = true
	in.Settings.On, in.Settings.Time = s.SettingsPlan.On, s.SettingsPlan.Time
	switch {
	case !s.Settings:
		in.Settings.Reason = fmt.Sprintf("Takes this NAS's copies, but not its settings yet. On %s: System › Systems, open Change… and save.", m.Self())
	case !m.settingsThere(ctx, s):
		in.Settings.Reason = fmt.Sprintf("Can't take the settings now: %s isn't mounted there.", sys.CopiesSettings(s.Dataset))
	default:
		in.Settings.Allowed = true
	}
	return in, nil
}

// sshPort is the port sshd listens on, from its configuration.
func (m *Manager) sshPort() int {
	files, _ := m.Host.Glob("/etc/ssh/sshd_config.d/*.conf")
	for _, f := range append(files, "/etc/ssh/sshd_config") {
		b, _ := m.Host.ReadFile(f)
		for _, l := range strings.Split(string(b), "\n") {
			w := strings.Fields(l)
			if len(w) > 0 && strings.EqualFold(w[0], "Match") {
				break
			}
			if len(w) == 2 && strings.EqualFold(w[0], "Port") {
				if n, err := strconv.Atoi(w[1]); err == nil && n > 0 && n < 65536 {
					return n
				}
			}
		}
	}
	return 22
}

func (m *Manager) hostKeys() []string {
	out := []string{}
	for _, t := range []string{"ed25519", "ecdsa", "rsa"} {
		b, err := m.Host.ReadFile("/etc/ssh/ssh_host_" + t + "_key.pub")
		if err != nil {
			continue
		}
		if f := strings.Fields(string(b)); len(f) >= 2 {
			out = append(out, f[0]+" "+f[1])
		}
	}
	return out
}

// change updates an allowed sender's record.
func (m *Manager) change(name string, f func(*config.CopySender) error) error {
	sy, err := m.Store.Systems()
	if err != nil {
		return err
	}
	return m.Store.UpdateCopies(func(c *config.Copies) error {
		for i := range c.Senders {
			if c.Senders[i].Name == name && linkOpen(c.Senders[i], sy) {
				return f(&c.Senders[i])
			}
		}
		return inputErr("%s doesn't store copies for %s: allow it on %s, in System › Systems", m.Self(), name, m.Self())
	})
}

// SetKey takes the public key a sender signs in with.
func (m *Manager) SetKey(name, key string) error {
	k, err := signin.ParseKey(key)
	if err != nil {
		return inputErr("%v", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.change(name, func(s *config.CopySender) error { s.Key = k.Key; return nil }); err != nil {
		return err
	}
	return m.sync()
}

// SetPlans takes a sender's plans that send copies here: all of them.
func (m *Manager) SetPlans(name string, ps []config.CopyPlan) error {
	if len(ps) > 200 {
		return inputErr("too many plans")
	}
	names := map[string]bool{}
	for _, p := range ps {
		if !sys.SyncName(p.Name) || names[p.Name] || len(p.Datasets) == 0 || len(p.Datasets) > 1000 || !slices.Contains([]string{"manual", "hourly", "daily"}, p.Every) {
			return inputErr("plan %q isn't a replication plan", p.Name)
		}
		names[p.Name] = true
		if _, err := time.Parse("15:04", p.Time); p.Every == "daily" && err != nil {
			return inputErr("plan %q isn't a replication plan", p.Name)
		}
		for _, d := range p.Datasets {
			if !sys.ChildDataset(d) {
				return inputErr("plan %q isn't a replication plan", p.Name)
			}
		}
		if err := validKeep(p.Keep); err != nil {
			return err
		}
	}
	now := m.now().UTC()
	return m.change(name, func(s *config.CopySender) error {
		ps := slices.Clone(ps)
		for i := range ps {
			ps[i].Since = now
			for _, o := range s.Plans {
				if o.Name == ps[i].Name && o.Enabled && ps[i].Enabled && o.Every != "manual" {
					ps[i].Since = o.Since
				}
			}
		}
		s.Plans = ps
		return nil
	})
}

// DropPartial ends a half-received copy that can't be resumed (its
// sender's account isn't allowed to).
func (m *Manager) DropPartial(ctx context.Context, name, ds string) error {
	s, err := m.open(name)
	if err != nil {
		return err
	}
	if !sys.ChildDataset(ds) || !strings.HasPrefix(ds, s.Dataset+"/") {
		return inputErr("%s isn't in %s", ds, s.Dataset)
	}
	_, err = m.Host.Run(ctx, "zfs", "receive", "-A", ds)
	return err
}

// open is a sender that may store copies now.
func (m *Manager) open(name string) (config.CopySender, error) {
	c, err := m.Store.Copies()
	if err != nil {
		return config.CopySender{}, err
	}
	sy, err := m.Store.Systems()
	if err != nil {
		return config.CopySender{}, err
	}
	s, ok := find(c, name)
	if !ok || !linkOpen(s, sy) {
		return s, inputErr("%s doesn't store copies for %s", m.Self(), name)
	}
	return s, nil
}
