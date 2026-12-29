// Package replication sends ZFS datasets to another pool, here or on
// another host over SSH, with zfs send/receive (owner, 2026-12-07; design:
// Backups.dc.html's "Replicate to backup-02"). A plan snapshots its
// datasets as @packrat-repl-<plan>-<date>-<time>, sends what changed since
// the previous run (the first run sends everything), keeps only the newest
// of its snapshots here (the next run starts from it) and prunes the ones
// on the target by the plan's keep rules. Sends are raw (zfs send -w):
// encrypted datasets arrive encrypted, and their keys stay here. Copies
// are received read-only, without the source's mountpoint or shares.
// Packrat only ever destroys snapshots it named.
package replication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/snapshots"
	"packrat/internal/stale"
	"packrat/internal/syncs"
	"packrat/internal/sys"
	"packrat/internal/systems"
	"packrat/internal/tz"
)

// Host is what replication plans need from the system.
type Host interface {
	sys.Runner
	sys.Writer
}

// SSH reaches other hosts with Packrat's sync key (package syncs).
type SSH interface {
	SSHAccess(ctx context.Context, host string, port int, user, trustKey string) (*syncs.Access, error)
	PublicKey() string
}

// Manager plans, applies and prepares replication plans.
type Manager struct {
	Host  Host
	Store *config.Store
	SSH   SSH
	// Linked reaches the linked systems (nil: none).
	Linked Linked
	// Subvols finds Btrfs subvolumes (nil: ZFS only).
	Subvols Subvols
	// Speed is a plan's last run's, in bytes a second (0: not known).
	Speed func(name string) int64
	Now   func() time.Time
	// LastRun returns a plan's last finished run (from the job history).
	LastRun func(name string) *snapshots.Run
	mu      sync.Mutex

	// cache: each plan's restore points, by plan name
	cache stale.Cache[cached]
	infos stale.Cache[linkedInfo] // by linked system

	sizeMu    sync.Mutex // the subvolumes' sizes (Sizes)
	sizes     map[string]int64
	sized     time.Time
	measuring bool
}

type cached struct {
	points []Point
	err    string
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// ---- Targets and commands ---------------------------------------------------

// Port is the target's SSH port.
func Port(t config.ReplTarget) int {
	if t.Port == 0 {
		return 22
	}
	return t.Port
}

// TargetOf is where a source arrives: the target's dataset (or folder, for
// a Btrfs subvolume) and the source's last name part.
func TargetOf(p config.ReplicationPlan, ds string) string {
	return p.Target.Place() + "/" + path.Base(ds)
}

// Zfs is a zfs command on the plan's target: here, or over SSH.
func Zfs(t config.ReplTarget, args ...string) []string {
	if t.Kind == "ssh" {
		return sys.ReplSSH(t.User, t.Host, Port(t), args...)
	}
	if t.Kind == "linked" {
		if t.User == "" { // not asked how to reach it: to show, not to run
			return append([]string{"ssh", t.System, "zfs"}, args...)
		}
		return sys.CopiesSSH(t.System, t.User, t.Host, Port(t), args...)
	}
	return append([]string{"zfs"}, args...)
}

// Where names the target for people.
func Where(t config.ReplTarget) string {
	if t.Kind == "ssh" {
		h := t.Host
		if Port(t) != 22 {
			h += ":" + strconv.Itoa(Port(t))
		}
		return t.User + "@" + h + ":" + t.Place()
	}
	if t.Kind == "linked" {
		return t.System + " (linked) · " + t.Dataset
	}
	return t.Place() + " (this NAS)"
}

// TargetArg is the target as pkr --to takes it.
func TargetArg(t config.ReplTarget) string {
	if t.Kind == "ssh" {
		return t.User + "@" + t.Host + ":" + t.Place()
	}
	return t.Place()
}

// ParseTarget reads pkr's --to: a dataset here, or user@host:dataset. What
// starts with / is a folder, for Btrfs subvolumes.
func ParseTarget(s string, port int) (config.ReplTarget, error) {
	t, err := parseTarget(s, port)
	if strings.HasPrefix(t.Dataset, "/") {
		t.Path, t.Dataset = t.Dataset, ""
	}
	return t, err
}

func parseTarget(s string, port int) (config.ReplTarget, error) {
	if uh, ds, ok := strings.Cut(s, ":"); ok {
		u, h, ok := strings.Cut(uh, "@")
		if !ok {
			return config.ReplTarget{}, fmt.Errorf("--to: user@host:pool/dataset, or pool/dataset here (for Btrfs subvolumes, a folder: user@host:/mnt/cold/nas)")
		}
		return config.ReplTarget{Kind: "ssh", User: u, Host: h, Port: port, Dataset: ds}, nil
	}
	if strings.Contains(s, "@") {
		return config.ReplTarget{}, fmt.Errorf("--to: user@host:pool/dataset, or pool/dataset here (for Btrfs subvolumes, a folder: user@host:/mnt/cold/nas)")
	}
	return config.ReplTarget{Kind: "local", Dataset: s}, nil
}

func pool(ds string) string { p, _, _ := strings.Cut(ds, "/"); return p }

// Next is a plan's first slot after t (none for manual plans).
func Next(p config.ReplicationPlan, t time.Time) (time.Time, bool) {
	switch p.Every {
	case "hourly":
		return t.Truncate(time.Hour).Add(time.Hour), true
	case "daily":
		var h, mi int
		if _, err := fmt.Sscanf(p.Time, "%d:%d", &h, &mi); err != nil {
			return time.Time{}, false
		}
		return config.NextDaily(t, h, mi), true
	}
	return time.Time{}, false
}

// Describe says when a plan runs.
func Describe(p config.ReplicationPlan) string {
	return map[string]string{"manual": "Manual", "hourly": "Every hour", "daily": "Daily " + p.Time}[p.Every]
}

// runCommands is what a run does, for the review and the job.
func (m *Manager) runCommands(ctx context.Context, p config.ReplicationPlan) []string {
	if p.Btrfs() {
		return btrfsCommands(p, mounts(ctx, m.Subvols, p))
	}
	return runCommands(p)
}

func runCommands(p config.ReplicationPlan) []string {
	r := ""
	if p.Recursive {
		r = " -r"
	}
	R := ""
	if p.Recursive {
		R = " -R"
	}
	snap := "packrat-repl-" + p.Name + "-<date>-<time>"
	var snaps []string
	for _, d := range p.Datasets {
		snaps = append(snaps, d+"@"+snap)
	}
	cmds := []string{"zfs snapshot" + r + " " + strings.Join(snaps, " ")}
	for _, d := range p.Datasets {
		recv := strings.Join(Zfs(p.Target, receiveArgs(TargetOf(p, d))...), " ")
		cmds = append(cmds, "zfs send -w -P -v"+R+" [-i @<the previous run's snapshot>] "+d+"@"+snap+" | "+recv)
	}
	for _, d := range p.Datasets {
		cmds = append(cmds, "zfs destroy"+r+" "+d+"@packrat-repl-"+p.Name+"-…   (the older ones: the newest stays, the next run starts from it)")
	}
	if p.Target.Kind == "linked" {
		return append(cmds, "("+p.Target.System+" removes the copies the plan no longer keeps: "+snapshots.KeepText(p.Keep)+")")
	}
	for _, d := range p.Datasets {
		cmds = append(cmds, strings.Join(Zfs(p.Target, "destroy"+r, TargetOf(p, d)+"@packrat-repl-"+p.Name+"-…"), " ")+"   (the ones the plan no longer keeps: "+snapshots.KeepText(p.Keep)+")")
	}
	return cmds
}

// receiveArgs: see sys.ReplReceiveArgs.
func receiveArgs(ds string) []string { return sys.ReplReceiveArgs(ds) }

// ---- Overview ---------------------------------------------------------------

// Point is one of a plan's snapshots on the target (a restore point).
type Point struct {
	Name    string    `json:"name"` // the snapshot (after @)
	Created time.Time `json:"created"`
	Used    int64     `json:"used_bytes"`
}

// Overview is the replication part of the Backups page.
type Overview struct {
	Plans []PlanView `json:"plans"`
	// Datasets: the ZFS datasets here, to pick from.
	Datasets []string `json:"datasets"`
	// Subvolumes: the Btrfs subvolumes here, as <pool>/<path>, to pick from.
	Subvolumes []string `json:"subvolumes"`
	// Key: Packrat's SSH public key (to add on a target host), once made.
	Key string `json:"key,omitempty"`
}

// PlanView is a plan with its state.
type PlanView struct {
	config.ReplicationPlan
	// Revision is what a manual run of it sends back as reviewed (#388).
	Revision string         `json:"revision"`
	Where    string         `json:"where"`
	Schedule string         `json:"schedule"`
	KeepText string         `json:"keep_text"`
	Next     *time.Time     `json:"next,omitempty"`
	Last     *snapshots.Run `json:"last,omitempty"`
	// Points: the newest restore points on the target (of the first
	// dataset; every dataset gets the same ones), newest first.
	Points []Point `json:"points"`
	// TargetError: the target couldn't be read.
	TargetError string `json:"target_error,omitempty"`
	// Reading: the target hasn't answered yet, so Points are the ones from
	// before (none the first time); ask again in a moment.
	Reading bool `json:"reading,omitempty"`
}

// Read builds the overview (fresh: read the targets again). Allowed in
// read-only mode.
func (m *Manager) Read(ctx context.Context, fresh bool) (*Overview, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	ov := &Overview{Plans: []PlanView{}, Datasets: []string{}, Subvolumes: []string{}}
	if m.Subvols != nil {
		ov.Subvolumes = m.Subvols.All(ctx)
	}
	if m.SSH != nil {
		ov.Key = m.SSH.PublicKey()
	}
	replicas := map[string]bool{}
	for _, p := range cfg.Replication {
		if p.Target.Kind == "local" && !p.Btrfs() {
			replicas[p.Target.Dataset] = true
		}
	}
	if out, err := m.Host.Run(ctx, "zfs", "list", "-H", "-o", "name", "-t", "filesystem"); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if l == "" || !strings.Contains(l, "/") {
				continue
			}
			inside := false
			for r := range replicas {
				inside = inside || strings.HasPrefix(l, r+"/")
			}
			if !inside {
				ov.Datasets = append(ov.Datasets, l)
			}
		}
	}
	// every plan's target is asked at once, and none is waited for past
	// late: a host that is down doesn't hold the page, or the others
	wait := overviewWait
	if fresh {
		wait = refreshWait
	}
	late := make(chan time.Time)
	timer := time.AfterFunc(wait, func() { close(late) })
	defer timer.Stop()
	ov.Plans = make([]PlanView, len(cfg.Replication))
	var wg sync.WaitGroup
	for i, p := range cfg.Replication {
		if p.Datasets == nil {
			p.Datasets = []string{}
		}
		v := PlanView{ReplicationPlan: p, Revision: revision(p), Where: Where(p.Target), Schedule: Describe(p), KeepText: snapshots.KeepText(p.Keep), Points: []Point{}}
		if t, ok := Next(p, m.now()); ok && p.Enabled {
			v.Next = &t
		}
		if m.LastRun != nil {
			v.Last = m.LastRun(p.Name)
		}
		ov.Plans[i] = v
		wg.Add(1)
		go func() {
			defer wg.Done()
			points, e, ready := m.points(ctx, p, fresh, late)
			v := &ov.Plans[i]
			v.Points, v.TargetError, v.Reading = points, e, !ready
		}()
	}
	wg.Wait()
	return ov, nil
}

// pointsFor is how old a plan's list of restore points may be before it
// is read again.
const pointsFor = 2 * time.Minute

// points lists a plan's snapshots on the target, newest first. The target
// may be another host, so the list is kept: one older than pointsFor is
// still returned, and read again behind the request, so the Backups page
// doesn't wait for the target except the first time and when fresh is
// asked for (Refresh), and then only until late: ready is false when the
// target hasn't answered by then (the points are the ones from before, if
// any). Forget drops it after a run.
func (m *Manager) points(ctx context.Context, p config.ReplicationPlan, fresh bool, late <-chan time.Time) (points []Point, problem string, ready bool) {
	ctx = context.WithoutCancel(ctx) // the read outlives the request that started it
	c, ready := m.cache.GetWithin(p.Name, m.now(), pointsFor, fresh, late, func() cached { return m.readPoints(ctx, p) })
	if c.points == nil {
		c.points = []Point{}
	}
	return c.points, c.err, ready
}

// How long the overview waits for a target before it answers without it
// (the read goes on, and the next overview has it); Refresh waits longer.
var (
	overviewWait = 3 * time.Second
	refreshWait  = 25 * time.Second
)

// readPoints asks the target for a plan's restore points.
func (m *Manager) readPoints(ctx context.Context, p config.ReplicationPlan) cached {
	if p.Btrfs() {
		return m.btrfsPoints(ctx, p)
	}
	c := cached{points: []Point{}}
	if len(p.Datasets) > 0 {
		if p.Target.Kind == "linked" {
			i := m.info(ctx, p.Target.System, false)
			if i.err == nil && !i.in.Allowed {
				i.err = notStored(p.Target.System, i.in)
			}
			if i.err != nil {
				c.err = message(i.err)
				return c
			}
			p.Target = reach(p.Target, i)
		}
		snaps, exists, err := listSnaps(ctx, m.Host, p, TargetOf(p, p.Datasets[0]), true)
		switch {
		case err != nil:
			c.err = err.Error()
		case exists:
			for i := len(snaps) - 1; i >= 0 && len(c.points) < 10; i-- {
				c.points = append(c.points, Point{Name: snaps[i].name, Created: snaps[i].created, Used: snaps[i].used})
			}
		}
	}
	return c
}

// Forget drops a plan's cached restore points (after a run).
func (m *Manager) Forget(name string) {
	m.cache.Forget(name)
}

type snap struct {
	name    string // after @
	created time.Time
	used    int64
}

// listSnaps lists the plan's own snapshots of ds (on the target when
// remote is set, else here), oldest first; exists is false when ds isn't
// there.
func listSnaps(ctx context.Context, h sys.Runner, p config.ReplicationPlan, ds string, remote bool) ([]snap, bool, error) {
	cmd := append([]string{"zfs"}, sys.ReplListArgs(ds)...)
	if remote {
		cmd = Zfs(p.Target, cmd[1:]...)
	}
	out, err := h.Run(ctx, cmd[0], cmd[1:]...)
	if err != nil {
		var ee *sys.ExitError
		if errors.As(err, &ee) && strings.Contains(ee.Stderr, "does not exist") {
			return nil, false, nil
		}
		if !remote {
			return nil, false, explain(config.ReplTarget{}, err)
		}
		return nil, false, explain(p.Target, err)
	}
	var out2 []snap
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 3 {
			continue
		}
		d, n, _ := strings.Cut(f[0], "@")
		if d != ds || !sys.ReplSnapshotOf(p.Name, n) {
			continue
		}
		sec, _ := strconv.ParseInt(f[1], 10, 64)
		used, _ := strconv.ParseInt(f[2], 10, 64)
		out2 = append(out2, snap{name: n, created: time.Unix(sec, 0).In(tz.Local()), used: used})
	}
	return out2, true, nil
}

// lostRE: what ssh says when a connection it had ends (or nothing; when it
// can't connect it always says why).
var lostRE = regexp.MustCompile(`(?i)broken pipe|closed by|connection reset|not responding`)

// explain turns an ssh or zfs failure into words; t is the target it was on.
func explain(t config.ReplTarget, err error) error {
	var ee *sys.ExitError
	if errors.As(err, &ee) {
		msg := strings.TrimSpace(ee.Stderr)
		back := strings.HasPrefix(ee.Cmd, "zfs send on ") // a copy coming from there
		if back {
			msg = notProgress(msg)
		}
		remote := ee.Cmd == "ssh" || back || strings.HasPrefix(ee.Cmd, "zfs receive on ")
		linked, there := remote && t.Kind == "linked", "the target"
		if linked {
			there = t.System
			msg = strings.TrimPrefix(msg, "packrat: ")
		}
		ssh := remote && ee.Code == 255
		lost := ee.Cmd != "ssh" && remote && (ee.Code == -1 || ssh && (msg == "" || lostRE.MatchString(msg)))
		switch {
		case lost && back:
			return fmt.Errorf("the connection to %s was lost: what arrived is kept, and bringing it back again goes on from there", there)
		case back && (strings.Contains(msg, "no longer the same snapshot") || strings.Contains(msg, "does not exist")):
			return fmt.Errorf("%s no longer has this copy (%s): bring back another one", there, msg)
		case lost && msg != "":
			return fmt.Errorf("the connection to %s was lost (%s): what arrived is kept, and the next run resumes from there", there, msg)
		case lost:
			return fmt.Errorf("the connection to %s was lost: what arrived is kept, and the next run resumes from there", there)
		case ssh && linked && strings.Contains(msg, "Permission denied"):
			return fmt.Errorf("%s refused this NAS's SSH key: check on %s that it still stores copies for this NAS (System › Systems)", there, there)
		case ssh && linked && strings.Contains(msg, "Host key verification failed"):
			return fmt.Errorf("the machine that answers SSH for %s doesn't have the host key %s gave over the link: nothing was sent", there, there)
		case ssh && linked:
			return fmt.Errorf("can't reach %s over SSH (%s): on %s, SSH has to be on (System › Services) and open to this NAS (Network › Firewall)", there, orWhat(msg), there)
		case ssh:
			return fmt.Errorf("can't reach the target over SSH: %s (is Packrat's key in the user's authorized_keys?)", orWhat(msg))
		case strings.Contains(msg, "unsupported feature"):
			return fmt.Errorf("the ZFS on %s is older and can't take this copy: a dataset here uses a feature it doesn't know. Update ZFS there (%s)", there, msg)
		case linked && strings.Contains(msg, "quota exceeded"):
			return fmt.Errorf("this NAS's copies reached the limit %s set for them: raise it on %s (System › Systems), or keep fewer copies (%s)", there, there, msg)
		case linked && msg != "":
			return fmt.Errorf("%s: %s", there, msg)
		case strings.Contains(msg, "permission denied") || strings.Contains(msg, "Permission denied"):
			return fmt.Errorf("%s (the user on the target needs zfs rights there: root, or zfs allow)", msg)
		case msg != "":
			return errors.New(msg)
		}
	}
	return err
}

// notProgress leaves out the lines zfs send -P -v reports its progress in.
func notProgress(msg string) string {
	var out []string
	for _, l := range strings.Split(msg, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.Contains(l, "\t") {
			out = append(out, l)
		}
	}
	return strings.Join(out, " ")
}

func orWhat(msg string) string {
	if msg == "" {
		return "ssh couldn't connect"
	}
	return msg
}

// ---- Plan and apply ---------------------------------------------------------

// Request is a change to the replication plans.
type Request struct {
	Action string `json:"action"` // create, set, delete
	config.ReplicationPlan
	// TrustKey: the target host key's fingerprint the user checked.
	TrustKey string `json:"trust_key,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// Plan is what a change will do.
type Plan struct {
	Action   string   `json:"action"`
	Name     string   `json:"name"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	// HostKeys: the target host's keys, to confirm one, when Packrat
	// doesn't know the host yet.
	HostKeys []syncs.HostKey `json:"host_keys,omitempty"`
	Revision string          `json:"revision"`
	cfg      config.Backups
	read     []config.ReplicationPlan // the replication plans as reviewed: saved only over these (#169)
	access   *syncs.Access
	// linked: a linked target's answer, and target how to reach it
	linked *linkedInfo
	target config.ReplTarget
}

// Result is what Apply did.
type Result struct {
	OK    bool     `json:"ok"`
	Plan  Plan     `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
}

// ErrInput is a problem with the request (400); ErrStale a plan that
// changed since it was reviewed (409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the plan changed since you reviewed it; review the new plan and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Plan works out a change. Allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	// the plan as it was reviewed goes into the revision: an edit or
	// delete saved by someone else after the review changes it, so the
	// stale review saves nothing (#258)
	before := beforeOf(cfg.Replication, q.Name)
	read := slices.Clone(cfg.Replication)
	cfg.Replication = slices.Clone(cfg.Replication)
	i := slices.IndexFunc(cfg.Replication, func(p config.ReplicationPlan) bool { return p.Name == q.Name })
	pl := &Plan{Action: q.Action, Name: q.Name, Commands: []string{}, read: read}
	var checks []string // what reading the target found: not part of the revision
	switch q.Action {
	case "create", "set":
		p := q.ReplicationPlan
		p.Datasets, p.Subvolumes = slices.Clone(p.Datasets), slices.Clone(p.Subvolumes)
		if q.Action == "create" {
			if i >= 0 {
				return nil, inputErr("there is already a replication plan called %s", q.Name)
			}
			p.Created = m.now().UTC().Format(time.RFC3339)
		} else {
			if i < 0 {
				return nil, inputErr("there is no replication plan %s", q.Name)
			}
			p.Created = cfg.Replication[i].Created
		}
		if err := m.valid(ctx, &p, cfg.Replication, i); err != nil {
			return nil, err
		}
		switch p.Target.Kind {
		case "linked":
			var old *config.ReplicationPlan
			if i >= 0 {
				old = &cfg.Replication[i]
			}
			if err := m.planLinked(ctx, &p, old, pl); err != nil {
				return nil, err
			}
			if pl.linked != nil && pl.linked.in.Key != "" && pl.linked.in.Key == publicKey(m.Host, p.Target.System) {
				at := p
				at.Target = pl.target
				checks = m.checkTargets(ctx, at)
			}
		case "ssh":
			if m.SSH == nil {
				return nil, inputErr("replicating to another host isn't available")
			}
			a, err := m.SSH.SSHAccess(ctx, p.Target.Host, Port(p.Target), p.Target.User, q.TrustKey)
			if err != nil {
				return nil, err
			}
			pl.access = a
			pl.HostKeys = a.HostKeys
			for _, c := range a.Cmds {
				pl.Commands = append(pl.Commands, strings.Join(c, " "))
			}
			if a.KnownHost != "" {
				pl.Commands = append(pl.Commands, "add the host key to "+sys.SyncKnownHosts)
			}
			pl.Notes = append(pl.Notes, a.Notes...)
			pl.Warnings = append(pl.Warnings, a.Warnings...)
			if p.Target.User != "root" && !p.Btrfs() {
				pl.Notes = append(pl.Notes, "On "+p.Target.Host+", "+p.Target.User+" runs zfs receive and zfs destroy (only this plan's snapshots), so it needs those rights there, for example: zfs allow -u "+p.Target.User+" create,mount,receive,destroy,readonly,mountpoint "+p.Target.Dataset)
			}
			if a.Trusted && a.KnownHost == "" && len(a.Cmds) == 0 {
				checks = m.checkTargets(ctx, p)
			}
		default:
			checks = m.checkTargets(ctx, p)
		}
		if i >= 0 {
			cfg.Replication[i] = p
		} else {
			cfg.Replication = append(cfg.Replication, p)
		}
		shown := p
		if pl.linked != nil {
			shown.Target = pl.target
		}
		pl.Commands = append(pl.Commands, m.runCommands(ctx, shown)...)
		pl.Pkr = pkr(q.Action, p)
		if p.Btrfs() {
			n, w := m.btrfsNotes(ctx, p)
			pl.Notes, pl.Warnings = append(pl.Notes, n...), append(pl.Warnings, w...)
			break
		}
		var arrive []string
		for _, d := range p.Datasets {
			arrive = append(arrive, TargetOf(p, d))
		}
		inside := ""
		if p.Recursive {
			inside = ", with every dataset inside them,"
		}
		host := "this NAS"
		if p.Target.Kind == "ssh" {
			host = p.Target.Host
		}
		if p.Target.Kind == "linked" {
			host = p.Target.System
		}
		pl.Notes = append(pl.Notes,
			fmt.Sprintf("%s: sends %s%s to %s, as %s. The first run sends everything; each later run only what changed since the previous one. The target keeps %s of this plan's snapshots; here only the newest stays, for the next run to start from.",
				Describe(p), strings.Join(p.Datasets, ", "), inside, host, strings.Join(arrive, ", "), snapshots.KeepText(p.Keep)),
			"Raw send (zfs send -w): an encrypted dataset arrives encrypted, and its keys stay here. The copies are read-only, take the target's own mountpoint rather than the source's, and aren't shared over NFS or SMB.")
		if p.Recursive {
			pl.Notes = append(pl.Notes, "With the datasets inside (zfs send -R), the first run also copies the snapshots they already have. Packrat never removes those on the target.")
		}
		if p.Target.Kind == "local" {
			same := false
			for _, d := range p.Datasets {
				same = same || pool(d) == pool(p.Target.Dataset)
			}
			if same {
				pl.Warnings = append(pl.Warnings, "The copy is on the same pool as what it copies: it protects against mistakes, not against losing the pool. A target on another pool or another host does both.")
			} else {
				pl.Warnings = append(pl.Warnings, "Both copies are on this NAS: a copy on another host also protects against losing the NAS.")
			}
		}
	case "delete":
		if i < 0 {
			return nil, inputErr("there is no replication plan %s", q.Name)
		}
		p := cfg.Replication[i]
		cfg.Replication = slices.Delete(cfg.Replication, i, i+1)
		pl.Pkr = "pkr replication delete " + q.Name
		if p.Btrfs() {
			pl.Notes = append(pl.Notes, "Packrat stops replicating. The copies on "+Where(p.Target)+" stay, and so does the newest packrat-repl-"+q.Name+"-… snapshot of each subvolume here, in its pool's .snapshots folder: delete them yourself when you no longer need them.")
			break
		}
		pl.Notes = append(pl.Notes, "Packrat stops replicating. The copies on "+Where(p.Target)+" stay, and so does the newest @packrat-repl-"+q.Name+"-… snapshot of each dataset here: destroy them yourself when you no longer need them.")
	default:
		return nil, inputErr("unknown action %q (create, set, delete)", q.Action)
	}
	pl.cfg = cfg
	plans := slices.Clone(cfg.Replication)
	for k := range plans {
		plans[k].Created = ""
	}
	h := sha256.New()
	b, _ := json.Marshal([]any{pl.Action, pl.Name, pl.Commands, pl.Pkr, pl.Notes, pl.Warnings, pl.HostKeys, plans, before})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	pl.Warnings = append(pl.Warnings, checks...)
	return pl, nil
}

// checkTargets reads the target: its dataset must exist, and a dataset
// already where a source would arrive must be this plan's copy. What it
// finds are warnings (a host may be down now and up at run time).
func (m *Manager) checkTargets(ctx context.Context, p config.ReplicationPlan) []string {
	if p.Btrfs() {
		if err := btrfsFolder(ctx, m.Host, p.Target); err != nil {
			return []string{"Runs fail as it is now: " + strings.TrimRight(err.Error(), ".") + "."}
		}
		return nil
	}
	c := Zfs(p.Target, "list", "-H", "-o", "name", p.Target.Dataset)
	if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
		err = explain(p.Target, err)
		if strings.Contains(err.Error(), "does not exist") {
			return []string{p.Target.Dataset + " doesn't exist on the target yet: make it there first (zfs create " + p.Target.Dataset + "), or runs fail."}
		}
		return []string{"Couldn't check the target: " + err.Error()}
	}
	var out []string
	for _, d := range p.Datasets {
		t := TargetOf(p, d)
		snaps, exists, err := listSnaps(ctx, m.Host, p, t, true)
		if err == nil && exists && len(snaps) == 0 {
			out = append(out, t+" already exists and isn't this plan's copy: runs stop there rather than replace it. Pick another target dataset, or remove it.")
		}
	}
	return out
}

func (m *Manager) valid(ctx context.Context, p *config.ReplicationPlan, all []config.ReplicationPlan, self int) error {
	if !sys.SyncName(p.Name) {
		return inputErr("%q can't be a plan name: lowercase letters, digits and -, up to 31", p.Name)
	}
	if p.Btrfs() || p.Target.Path != "" {
		if err := m.validBtrfs(ctx, p); err != nil {
			return err
		}
		return m.validRest(p, all, self)
	}
	if len(p.Datasets) == 0 {
		return inputErr("choose at least one dataset to replicate")
	}
	bases := map[string]string{}
	for k, d := range p.Datasets {
		d = strings.Trim(d, "/")
		p.Datasets[k] = d
		if !sys.ChildDataset(d) {
			return inputErr("%q: choose ZFS datasets inside a pool, like tank/photos", d)
		}
		if _, err := m.Host.Run(ctx, "zfs", "list", "-H", "-o", "name", d); err != nil {
			return inputErr("there is no dataset %s here", d)
		}
		if o, dup := bases[path.Base(d)]; dup {
			return inputErr("%s and %s would arrive with the same name (%s): replicate them in separate plans", o, d, path.Base(d))
		}
		bases[path.Base(d)] = d
	}
	for _, a := range p.Datasets {
		for _, b := range p.Datasets {
			if a != b && strings.HasPrefix(b, a+"/") {
				return inputErr("%s is inside %s: pick one (tick \"with every dataset inside\" for both)", b, a)
			}
		}
	}
	t := &p.Target
	if t.Kind == "linked" {
		// where copies go there is that system's choice (planLinked)
		*t = config.ReplTarget{Kind: "linked", System: t.System}
		if !systems.ValidName(t.System) {
			return inputErr("choose the linked system to send the copies to")
		}
		return m.validRest(p, all, self)
	}
	t.System = ""
	t.Dataset = strings.Trim(t.Dataset, "/")
	if !sys.DatasetName(t.Dataset) || strings.Contains(t.Dataset, "@") {
		return inputErr("%q isn't a dataset name, like backup/vault01", t.Dataset)
	}
	switch t.Kind {
	case "local":
		t.Host, t.User, t.Port = "", "", 0
		for _, d := range p.Datasets {
			if t.Dataset == d || strings.HasPrefix(t.Dataset, d+"/") || strings.HasPrefix(d, t.Dataset+"/") {
				return inputErr("the target %s can't be %s, inside it, or above it", t.Dataset, d)
			}
		}
	case "ssh":
		if !sys.SyncHost(t.Host) {
			return inputErr("%q isn't a host name or address", t.Host)
		}
		if !sys.SyncUser(t.User) {
			return inputErr("give the user to sign in as on %s (root, or one with zfs rights there)", t.Host)
		}
		if t.Port < 0 || t.Port > 65535 {
			return inputErr("port: 1 to 65535")
		}
		if t.Port == 22 {
			t.Port = 0
		}
	default:
		return inputErr("target: local, ssh or linked")
	}
	return m.validRest(p, all, self)
}

func (m *Manager) validRest(p *config.ReplicationPlan, all []config.ReplicationPlan, self int) error {
	t := &p.Target
	// two plans must not write the same copy
	for k, o := range all {
		if k == self {
			continue
		}
		if b, clash := linkedClash(*p, o); clash {
			return inputErr("the plan %s already sends a dataset called %s to %s", o.Name, b, t.System)
		}
		for _, d := range p.Sources() {
			for _, od := range o.Sources() {
				if t.Kind != "linked" && o.Target.Kind == t.Kind && o.Target.Host == t.Host && TargetOf(o, od) == TargetOf(*p, d) {
					return inputErr("the plan %s already replicates to %s", o.Name, TargetOf(*p, d))
				}
			}
		}
	}
	switch p.Every {
	case "manual", "hourly":
		p.Time = ""
	case "daily":
		if tm, err := time.Parse("15:04", p.Time); err != nil || tm.Format("15:04") != p.Time {
			return inputErr("daily plans need a time, like 02:00")
		}
	default:
		return inputErr("every: manual, hourly or daily")
	}
	k := p.Keep
	for _, n := range []int{k.Frequent, k.Hourly, k.Daily, k.Weekly, k.Monthly, k.Yearly} {
		if n < 0 || n > 10000 {
			return inputErr("keep counts: 0 to 10000 each")
		}
	}
	if k.Frequent+k.Hourly+k.Daily+k.Weekly+k.Monthly+k.Yearly <= 0 {
		return inputErr("keep at least one snapshot on the target")
	}
	return nil
}

func pkr(action string, p config.ReplicationPlan) string {
	s := "pkr replication " + action + " " + p.Name + " --datasets " + strings.Join(p.Datasets, ",")
	if p.Btrfs() {
		s = "pkr replication " + action + " " + p.Name + " --subvolumes " + strings.Join(p.Subvolumes, ",")
	}
	if p.Recursive {
		s += " --recursive"
	}
	if p.Target.Kind == "linked" {
		s += " --to-system " + p.Target.System
	} else {
		s += " --to " + TargetArg(p.Target)
	}
	if p.Target.Kind == "ssh" && Port(p.Target) != 22 {
		s += " --port " + strconv.Itoa(Port(p.Target))
	}
	s += " --every " + p.Every
	if p.Every == "daily" {
		s += " --at " + p.Time
	}
	k := p.Keep
	var parts []string
	for _, x := range []struct {
		n int
		k string
	}{{k.Frequent, "frequent"}, {k.Hourly, "hourly"}, {k.Daily, "daily"}, {k.Weekly, "weekly"}, {k.Monthly, "monthly"}, {k.Yearly, "yearly"}} {
		if x.n > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", x.k, x.n))
		}
	}
	s += " --keep " + strings.Join(parts, ",")
	if !p.Enabled {
		s += " --off"
	}
	return s
}

// Apply runs the reviewed plan. Managing mode is checked by the caller
// and again by the host.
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
	res := &Result{Plan: *pl, OK: true, Log: []string{}}
	if a := pl.access; a != nil {
		if !a.Trusted {
			return nil, inputErr("confirm %s's host key first", q.Target.Host)
		}
		for _, c := range a.Cmds {
			res.Log = append(res.Log, "$ "+strings.Join(c, " "))
			if out, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
				res.OK, res.Error = false, fmt.Sprintf("%s: %v %s", strings.Join(c, " "), err, strings.TrimSpace(string(out)))
				return res, nil
			}
		}
		if a.KnownHost != "" {
			old, _ := m.Host.ReadFile(sys.SyncKnownHosts)
			if err := m.Host.WriteFile(sys.SyncKnownHosts, append(old, []byte(a.KnownHost+"\n")...)); err != nil {
				res.OK, res.Error = false, "writing "+sys.SyncKnownHosts+": "+err.Error()
				return res, nil
			}
			res.Log = append(res.Log, "~ "+sys.SyncKnownHosts)
		}
	}
	if pl.linked != nil {
		// the key, the host keys and a try of the connection come before
		// the plan is saved
		if err := setUp(ctx, m.Host, m.Linked, pl.target.System, *pl.linked, func(l string) { res.Log = append(res.Log, l) }); err != nil {
			res.OK, res.Error = false, err.Error()
			return res, nil
		}
	}
	if err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		if !config.SamePlans(b.Replication, pl.read) {
			return false, config.ErrPlansChanged
		}
		b.Replication = pl.cfg.Replication
		return true, nil
	}); err != nil {
		res.OK, res.Error = false, "saving backups.toml: "+err.Error()
		return res, nil
	}
	res.Log = append(res.Log, "~ /etc/packrat/backups.toml")
	m.Forget(q.Name)
	// the systems the plan sends to, or did
	for _, l := range m.links() {
		sends := func(ps []config.ReplicationPlan) bool {
			return slices.ContainsFunc(ps, func(p config.ReplicationPlan) bool {
				return p.Name == q.Name && p.Target.Kind == "linked" && p.Target.System == l.Name
			})
		}
		if !sends(pl.read) && !sends(pl.cfg.Replication) {
			continue
		}
		m.infos.Forget(l.Name)
		if err := m.Linked.CopyPlans(ctx, l.Name, copyPlans(pl.cfg.Replication, l.Name)); err != nil {
			res.Log = append(res.Log, l.Name+" couldn't be told yet, and is told again every few minutes: "+message(err))
		} else {
			res.Log = append(res.Log, "Told "+l.Name+" the plans that send to it, over the link")
		}
	}
	return res, nil
}

// ---- Runs (jobs) ------------------------------------------------------------

// Slot is a plan's due run.
type Slot struct {
	Name string
	At   time.Time
}

func (m *Manager) plan(name string) (config.ReplicationPlan, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return config.ReplicationPlan{}, err
	}
	for _, p := range cfg.Replication {
		if p.Name == name {
			return p, nil
		}
	}
	return config.ReplicationPlan{}, inputErr("there is no replication plan %s", name)
}

// Due lists each enabled, scheduled plan's latest slot in (from, to].
func (m *Manager) Due(from, to time.Time) ([]Slot, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	var out []Slot
	for _, p := range cfg.Replication {
		if !p.Enabled {
			continue
		}
		var hit time.Time
		for t, ok := Next(p, from); ok && !t.After(to); t, ok = Next(p, t) {
			hit = t
		}
		if !hit.IsZero() {
			out = append(out, Slot{Name: p.Name, At: hit})
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, nil
}

// Prepare is a run's title and what it does.
func (m *Manager) Prepare(name string) (string, []string, error) {
	p, err := m.plan(name)
	if err != nil {
		return "", nil, err
	}
	return "Replicate · " + name, m.runCommands(context.Background(), p), nil
}

// Revision identifies what a plan's runs are made of (not its schedule):
// a run records it when queued and runs only while the plan still has it
// (as restic runs do, #145).
func (m *Manager) Revision(name string) string {
	p, err := m.plan(name)
	if err != nil {
		return ""
	}
	return revision(p)
}

func revision(p config.ReplicationPlan) string {
	b, _ := json.Marshal(struct {
		Datasets   []string
		Recursive  bool
		Target     config.ReplTarget
		Keep       config.Keep
		Subvolumes []string `json:",omitempty"` // left out for ZFS: older jobs keep their revision
	}{p.Datasets, p.Recursive, p.Target, p.Keep, p.Subvolumes})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// Reserves names what a run holds while it runs: the copies it writes
// (two runs of one plan, or runs to one target, wait for each other).
func (m *Manager) Reserves(name string) []string {
	p, err := m.plan(name)
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range p.Sources() {
		t := TargetOf(p, d)
		if p.Target.Kind == "ssh" {
			t = p.Target.Host + ":" + t
		}
		if p.Target.Kind == "linked" {
			t = p.Target.System + ":" + t
		}
		out = append(out, "replica "+t)
	}
	return out
}

// beforeOf is the plan called name as it is now (JSON; "" when there's
// none), for a review's revision (#258).
func beforeOf(plans []config.ReplicationPlan, name string) string {
	for _, p := range plans {
		if p.Name == name {
			b, _ := json.Marshal(p)
			return string(b)
		}
	}
	return ""
}
