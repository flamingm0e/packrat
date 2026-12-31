package restic

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/snapshots"
	"packrat/internal/sys"
)

// Second copies (owner, 2026-12-29, Phase 24 part 1; design
// canvas/more-backups): a repository's snapshots copied to another
// repository with restic copy. The folders aren't read again, the second
// repository has its own password, and its own Keep.

// CopyRequest is a change to the copies.
type CopyRequest struct {
	Action string `json:"action"` // create, set, delete
	config.ResticCopy
	Revision string `json:"revision,omitempty"`
}

// CopyPlan is what a change will do.
type CopyPlan struct {
	Action   string   `json:"action"`
	Name     string   `json:"name"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Revision string   `json:"revision"`
	// Matched: the two repositories cut files the same way, so what
	// snapshots share is stored once in the second one too. Absent: one of
	// them couldn't be asked. Not part of the review.
	Matched *bool `json:"matched,omitempty"`
	cfg     config.Backups
	install [][]string
	read    config.Backups
}

// CopyResult is what ApplyCopy did.
type CopyResult struct {
	OK    bool     `json:"ok"`
	Plan  CopyPlan `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
}

// CopyView is a copy with its state.
type CopyView struct {
	config.ResticCopy
	// Revision is what a manual run of it sends back as reviewed.
	Revision string `json:"revision"`
	// Copied are the plans it takes now.
	Copied   []string       `json:"copied"`
	Schedule string         `json:"schedule"`
	KeepText string         `json:"keep_text"`
	Next     *time.Time     `json:"next,omitempty"`
	Last     *snapshots.Run `json:"last,omitempty"`
}

func describeCopy(c config.ResticCopy) string {
	if c.Every == "after" {
		return "After each backup to " + c.From
	}
	return Describe(config.ResticPlan{Every: c.Every, Time: c.Time})
}

func copyKeep(c config.ResticCopy, to config.ResticRepo) string {
	return keepText(config.ResticPlan{Repo: to.Repo, Keep: c.Keep})
}

func (m *Manager) copyViews(cfg config.Backups) []CopyView {
	out := []CopyView{}
	for _, c := range cfg.Copies {
		if c.Plans == nil {
			c.Plans = []string{}
		}
		to, _ := cfg.Repo(c.To)
		v := CopyView{ResticCopy: c, Revision: copyRevision(cfg, c), Copied: cfg.CopiedPlans(c), Schedule: describeCopy(c), KeepText: copyKeep(c, to)}
		if t, ok := nextCopy(c, m.now()); ok && c.Enabled {
			v.Next = &t
		}
		if m.LastJob != nil {
			v.Last = m.LastJob("restic-copy."+c.Name, "restic-copy")
		}
		out = append(out, v)
	}
	return out
}

func nextCopy(c config.ResticCopy, t time.Time) (time.Time, bool) {
	return Next(config.ResticPlan{Every: c.Every, Time: c.Time}, t)
}

// PlanCopy works out a change to the copies. Allowed in read-only mode.
func (m *Manager) PlanCopy(ctx context.Context, q CopyRequest) (*CopyPlan, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	pl := &CopyPlan{Action: q.Action, Name: q.Name, Commands: []string{}, read: cfg}
	cfg.Copies = slices.Clone(cfg.Copies)
	i := slices.IndexFunc(cfg.Copies, func(c config.ResticCopy) bool { return c.Name == q.Name })
	before := ""
	if i >= 0 {
		b, _ := json.Marshal(cfg.Copies[i])
		before = string(b)
	}
	switch q.Action {
	case "create", "set":
		c := q.ResticCopy
		if q.Action == "create" {
			if i >= 0 {
				return nil, inputErr("there is already a copy called %s", q.Name)
			}
			c.Created = m.now().UTC().Format(time.RFC3339)
		} else {
			if i < 0 {
				return nil, inputErr("there is no copy %s", q.Name)
			}
			c.Created = cfg.Copies[i].Created
		}
		from, to, err := validCopy(cfg, &c)
		if err != nil {
			return nil, err
		}
		tools := []string{"restic"}
		if sys.NeedsRclone(RepoArg(from.Repo), RepoArg(to.Repo)) {
			tools = append(tools, "rclone")
			pl.Notes = append(pl.Notes, "restic takes the keys of one "+map[string]string{"s3": "S3", "b2": "B2"}[from.Repo.Kind]+" account at a time, so it reads "+c.From+" through rclone.")
		}
		for _, t := range tools {
			if _, err := m.Host.Run(ctx, t, "version"); err != nil {
				pl.install = append(pl.install, m.Platform.InstallSteps(t)...)
				pl.Notes = append(pl.Notes, "Installs "+t+".")
			}
		}
		for _, s := range pl.install {
			pl.Commands = append(pl.Commands, strings.Join(s, " "))
		}
		if i >= 0 {
			cfg.Copies[i] = c
		} else {
			cfg.Copies = append(cfg.Copies, c)
		}
		pl.Pkr = copyPkr(q.Action, c, to)
		pl.Matched = m.matched(ctx, from, to)
		if to.Repo.AppendOnly {
			pl.Notes = append(pl.Notes, "The server of "+c.To+" is append-only, so every snapshot copied there stays.")
		} else {
			pl.Notes = append(pl.Notes, c.To+" has its own rule: it can keep more or fewer than "+c.From+". Snapshots "+c.From+" has already removed stay until this rule removes them, and it only ever removes copies.")
		}
		pl.Notes = append(pl.Notes,
			"The first run sends everything these snapshots hold to "+Where(to.Repo)+". Later runs send only what’s new. If "+c.From+" breaks, "+c.To+" restores without it.",
			"If "+c.From+"’s data is damaged, a copy can’t be better than its source: a run stops with an error when it can’t read a part of "+c.From+".")
		if to.Repo.Kind == "local" && from.Repo.Kind == "local" {
			pl.Warnings = append(pl.Warnings, "Both repositories are on this NAS: a copy here doesn’t help when the whole NAS is lost.")
		}
	case "delete":
		if i < 0 {
			return nil, inputErr("there is no copy %s", q.Name)
		}
		c := cfg.Copies[i]
		cfg.Copies = slices.Delete(cfg.Copies, i, i+1)
		pl.Pkr = "pkr restic copy delete " + q.Name
		pl.Notes = append(pl.Notes, "Nothing more is copied from "+c.From+". The snapshots in "+c.To+" stay, all of them, and the repository stays set up: you can still restore from it.")
	default:
		return nil, inputErr("unknown action %q (create, set, delete)", q.Action)
	}
	pl.cfg = cfg
	copies := slices.Clone(cfg.Copies)
	for k := range copies {
		copies[k].Created = ""
	}
	h := sha256.New()
	b, _ := json.Marshal([]any{pl.Action, pl.Name, pl.Commands, pl.Pkr, pl.Notes, pl.Warnings, copies, cfg.Repos, before})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

// validCopy checks and tidies a copy, and finds its two repositories.
func validCopy(cfg config.Backups, c *config.ResticCopy) (from, to config.ResticRepo, err error) {
	if !sys.SyncName(c.Name) {
		return from, to, inputErr("%q can't be a copy's name: lowercase letters, digits and -, up to 31", c.Name)
	}
	repo := func(name, what string) (config.ResticRepo, error) {
		if name == "" {
			return config.ResticRepo{}, inputErr("choose the repository to copy %s", what)
		}
		r, ok := cfg.Repo(name)
		if !ok || r.Repo.Kind == "linked" {
			return r, inputErr("there is no restic repository %s", name)
		}
		if r.Repo.Program != "" {
			return r, inputErr("%s is a %s repository: second copies are between restic repositories. A sync job can copy its folder", name, Title(r.Repo))
		}
		return r, nil
	}
	if from, err = repo(c.From, "from"); err != nil {
		return
	}
	if to, err = repo(c.To, "to"); err != nil {
		return
	}
	if c.From == c.To || config.RepoKey(from.Repo) == config.RepoKey(to.Repo) {
		return from, to, inputErr("%s and %s are the same place: a second copy goes to another repository", c.From, c.To)
	}
	slices.Sort(c.Plans)
	c.Plans = slices.Compact(c.Plans)
	if len(c.Plans) == 0 {
		c.Plans = nil
	}
	for _, n := range c.Plans {
		if !slices.ContainsFunc(cfg.Restic, func(p config.ResticPlan) bool { return p.Name == n && p.Repository == c.From }) {
			return from, to, inputErr("no plan %s backs up to %s", n, c.From)
		}
	}
	copied := cfg.CopiedPlans(*c)
	if len(copied) == 0 {
		return from, to, inputErr("no plan backs up to %s, so there is nothing to copy from it", c.From)
	}
	for _, o := range cfg.Copies {
		if o.Name == c.Name || o.To != c.To {
			continue
		}
		for _, n := range cfg.CopiedPlans(o) {
			if slices.Contains(copied, n) {
				return from, to, inputErr("the copy %s already copies %s to %s", o.Name, n, c.To)
			}
		}
	}
	// a repository takes one copy (#450). Settings that already have two
	// can still be changed, not made again
	old := slices.IndexFunc(cfg.Copies, func(o config.ResticCopy) bool { return o.Name == c.Name })
	if old < 0 || cfg.Copies[old].From != c.From || cfg.Copies[old].To != c.To {
		for _, o := range cfg.Copies {
			if at, ok := cfg.Repo(o.To); o.Name != c.Name && (o.To == c.To || ok && config.RepoKey(at.Repo) == config.RepoKey(to.Repo)) {
				return from, to, inputErr("%s already takes the copy %s, of %s: a repository takes one copy. Change that one, or copy to another repository", c.To, o.Name, o.From)
			}
		}
	}
	if plan, src := copyInside(cfg, *c); plan != "" {
		return from, to, inputErr("the repository %s can't be inside a folder the plan %s backs up (%s)", c.To, plan, src)
	}
	switch c.Every {
	case "manual", "hourly", "after":
		c.Time = ""
	case "daily":
		if t, err := time.Parse("15:04", c.Time); err != nil || t.Format("15:04") != c.Time {
			return from, to, inputErr("a daily copy needs a time, like 05:30")
		}
	default:
		return from, to, inputErr("every: after (each backup), hourly, daily or manual")
	}
	if to.Repo.AppendOnly {
		c.Keep = config.Keep{}
		return from, to, nil
	}
	return from, to, validKeep(c.Keep)
}

// copyInside finds a plan that would back up the repository its own copies go
// to, and the folder: each backup would hold the copies of the ones before.
func copyInside(cfg config.Backups, c config.ResticCopy) (plan, src string) {
	to, ok := cfg.Repo(c.To)
	if !ok || to.Repo.Kind != "local" {
		return "", ""
	}
	copied := cfg.CopiedPlans(c)
	for _, p := range cfg.Restic {
		if !slices.Contains(copied, p.Name) {
			continue
		}
		for _, s := range p.Reads() {
			if under(to.Repo.Path, s) {
				return p.Name, s
			}
		}
	}
	return "", ""
}

func copyPkr(action string, c config.ResticCopy, to config.ResticRepo) string {
	s := "pkr restic copy " + action + " " + c.Name + " --from " + c.From + " --to " + c.To
	if len(c.Plans) > 0 {
		s += " --plans " + strings.Join(c.Plans, ",")
	} else if action == "set" {
		s += " --plans all"
	}
	switch c.Every {
	case "after":
		s += " --after-backups"
	case "daily":
		s += " --every daily --at " + c.Time
	default:
		s += " --every " + c.Every
	}
	if !to.Repo.AppendOnly {
		s += " --keep " + keepArg(c.Keep)
	}
	if !c.Enabled {
		s += " --off"
	}
	return s
}

// matched reports whether two repositories cut files at the same places
// (nil: one didn't answer). A repository's number for that never changes.
func (m *Manager) matched(ctx context.Context, a, b config.ResticRepo) *bool {
	ask := func(r config.ResticRepo) chan string {
		ch := make(chan string, 1)
		key := config.RepoKey(r.Repo)
		if v, ok := m.chunkers.Load(key); ok {
			ch <- v.(string)
			return ch
		}
		go func() {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			var c struct {
				Poly string `json:"chunker_polynomial"`
			}
			out, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "cat", "config")...)
			if err == nil && json.Unmarshal(out, &c) == nil && c.Poly != "" {
				m.chunkers.Store(key, c.Poly)
			}
			ch <- c.Poly
		}()
		return ch
	}
	x, y := ask(a), ask(b)
	p, q := <-x, <-y
	if p == "" || q == "" {
		return nil
	}
	same := p == q
	return &same
}

// ApplyCopy saves the reviewed change. Managing mode is checked by the
// caller and again by the host.
func (m *Manager) ApplyCopy(ctx context.Context, q CopyRequest) (*CopyResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	pl, err := m.PlanCopy(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	res := &CopyResult{Plan: *pl, OK: true, Log: []string{}}
	fail := func(msg string) (*CopyResult, error) { res.OK, res.Error = false, msg; return res, nil }
	for _, c := range pl.install {
		res.Log = append(res.Log, "$ "+strings.Join(c, " "))
		if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
			return fail("installing what the copy needs: " + err.Error())
		}
	}
	err = m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		if !config.SamePlans(b.Copies, pl.read.Copies) || !config.SamePlans(b.Repos, pl.read.Repos) || !config.SamePlans(b.Restic, pl.read.Restic) {
			return false, config.ErrPlansChanged
		}
		b.Copies = pl.cfg.Copies
		return true, nil
	})
	if err != nil {
		return fail("saving backups.toml: " + err.Error() + " (nothing was saved)")
	}
	res.Log = append(res.Log, "~ /etc/packrat/backups.toml")
	return res, nil
}

// copiesOf lists the copies that read or write a repository.
func copiesOf(cfg config.Backups, repo string) []string {
	var out []string
	for _, c := range cfg.Copies {
		if c.From == repo || c.To == repo {
			out = append(out, c.Name)
		}
	}
	return out
}

// ---- Runs (jobs) ------------------------------------------------------------

func (m *Manager) copyNamed(name string) (config.ResticCopy, config.Backups, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return config.ResticCopy{}, cfg, err
	}
	for _, c := range cfg.Copies {
		if c.Name == name {
			return c, cfg, nil
		}
	}
	return config.ResticCopy{}, cfg, inputErr("there is no copy %s", name)
}

// copyRevision identifies what a run does; the schedule doesn't count.
func copyRevision(cfg config.Backups, c config.ResticCopy) string {
	from, _ := cfg.Repo(c.From)
	to, _ := cfg.Repo(c.To)
	if len(c.Plans) == 0 {
		c.Plans = nil
	}
	b, _ := json.Marshal([]any{c.From, c.To, c.Plans, c.Keep, from.Repo, to.Repo})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// CopyRevision identifies a copy's settings ("" for no such copy).
func (m *Manager) CopyRevision(name string) string {
	c, cfg, err := m.copyNamed(name)
	if err != nil {
		return ""
	}
	return copyRevision(cfg, c)
}

// CopyEnds are the repositories a copy reads and writes, by name, and the
// plans it takes.
func (m *Manager) CopyEnds(name string) (from, to string, plans []string) {
	c, cfg, err := m.copyNamed(name)
	if err != nil {
		return "", "", nil
	}
	return c.From, c.To, cfg.CopiedPlans(c)
}

// PrepareCopy is a run's title and what it does.
func (m *Manager) PrepareCopy(name string) (string, []string, error) {
	c, cfg, err := m.copyNamed(name)
	if err != nil {
		return "", nil, err
	}
	from, _ := cfg.Repo(c.From)
	to, _ := cfg.Repo(c.To)
	cmds := []string{"list the snapshots in " + c.From + " and in " + c.To + ", and pick the ones " + c.To + " should keep and doesn’t have"}
	for _, r := range []config.ResticRepo{from, to} {
		if !r.Repo.AppendOnly {
			cmds = append(cmds, "restic "+strings.Join(unlockCmd(r), " "))
		}
	}
	cmds = append(cmds, "restic "+strings.Join(repoCommon(to), " ")+" copy --from-repo "+RepoArg(from.Repo)+" <those snapshots>")
	if !to.Repo.AppendOnly {
		cmds = append(cmds, "restic "+strings.Join(repoCommon(to), " ")+" forget <copies beyond "+snapshots.KeepText(c.Keep)+">")
	}
	return "Copy · " + c.From + " to " + c.To, cmds, nil
}

// CopiesAfter lists the copies that run after a plan's backup.
func (m *Manager) CopiesAfter(plan string) []string {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil
	}
	var out []string
	for _, c := range cfg.Copies {
		if c.Enabled && c.Every == "after" && slices.Contains(cfg.CopiedPlans(c), plan) {
			out = append(out, c.Name)
		}
	}
	return out
}

// DueCopies lists each enabled, scheduled copy's latest slot in (from, to].
func (m *Manager) DueCopies(from, to time.Time) ([]Slot, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	var out []Slot
	for _, c := range cfg.Copies {
		var hit time.Time
		for t, ok := nextCopy(c, from); c.Enabled && ok && !t.After(to); t, ok = nextCopy(c, t) {
			hit = t
		}
		if !hit.IsZero() {
			out = append(out, Slot{Name: c.Name, At: hit})
		}
	}
	return out, nil
}

// CopyPruneDue is PruneDue for a copy's run: whether it also prunes the
// repository it writes.
func (m *Manager) CopyPruneDue(name string) bool {
	c, cfg, err := m.copyNamed(name)
	if err != nil {
		return false
	}
	to, ok := cfg.Repo(c.To)
	return ok && !to.Repo.AppendOnly && m.pruneDue(cfg, c.To)
}

// The lines a run in its unit writes besides its log (package jobs reads
// them).
const (
	runProgress = "progress "
	runResult   = "result "
	runWarning  = "warning "
	runFailed   = "didn't restore "
	runTested   = "tested "
	runHolds    = "holds "
)

// CopyRunner is what a run in its unit needs besides Host.
type CopyRunner interface {
	ResticTwo(ctx context.Context, from sys.ResticFrom, out io.Writer, args ...string) error
}

// points reads a repository's snapshots of these plans, made on this NAS.
func (m *Manager) points(ctx context.Context, r config.ResticRepo, plans []string) ([]point, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	out, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "snapshots", "--json", "--no-lock")...)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s: %s", r.Name, unreachable())
		}
		return nil, fmt.Errorf("%s: %s", r.Name, explain(err))
	}
	var all, mine []point
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, fmt.Errorf("%s: reading its snapshots: %w", r.Name, err)
	}
	host := m.host()
	for _, p := range all {
		if p.Hostname == host && slices.ContainsFunc(plans, func(n string) bool { return slices.Contains(p.Tags, "packrat-"+n) }) {
			mine = append(mine, p)
		}
	}
	return mine, nil
}

// newestOf is when a plan's newest snapshot was taken ("-": it has none).
func newestOf(plan string, l []point) string {
	var t time.Time
	for _, p := range l {
		if slices.Contains(p.Tags, "packrat-"+plan) && p.Time.After(t) {
			t = p.Time
		}
	}
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

func snapshotsText(n int) string {
	if n == 1 {
		return "1 snapshot"
	}
	return fmt.Sprintf("%d snapshots", n)
}

var copyPercent = regexp.MustCompile(`([0-9]{1,3}(?:\.[0-9]+)?)%`)

// copyOutput passes restic copy's lines on, its progress as progress lines.
// restic counts from 0 again for each part, so progress is of the snapshots
// and never goes back.
func copyOutput(r io.Reader, total int, say func(string)) {
	done, best := 0, -1.0
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), " \r")
		if m := copyPercent.FindStringSubmatch(l); m != nil && strings.HasPrefix(l, "[") {
			var pct float64
			fmt.Sscanf(m[1], "%f", &pct) //nolint:errcheck
			if p := min((float64(done)*100+pct)/float64(max(total, 1)), 100); p > best {
				best = p
				say(fmt.Sprintf("%s%.1f", runProgress, p))
			}
			continue
		}
		if strings.HasPrefix(l, "snapshot ") && strings.Contains(l, " saved") {
			done++
		}
		if l != "" {
			say(l)
		}
	}
	io.Copy(io.Discard, r) //nolint:errcheck // a line too long: never block restic
}

// RunCopy is one run of a copy (packratd -copy-restic, in the job's unit).
// say takes its log. The job has both repositories to itself.
func (m *Manager) RunCopy(ctx context.Context, name, rev string, prune bool, say func(string)) error {
	two, ok := m.Host.(CopyRunner)
	if !ok {
		return errors.New("this host can't copy between repositories")
	}
	c, cfg, err := m.copyNamed(name)
	if err != nil {
		return err
	}
	if copyRevision(cfg, c) != rev {
		return errors.New("the copy changed after this run was queued: run it again to use the new settings")
	}
	from, _ := cfg.Repo(c.From)
	to, ok := cfg.Repo(c.To)
	plans := cfg.CopiedPlans(c)
	if !ok || len(plans) == 0 {
		return fmt.Errorf("no plan backs up to %s any more, so there is nothing to copy", c.From)
	}
	// settings from before this was checked, or edited by hand (#429)
	if p, src := copyInside(cfg, c); p != "" {
		return fmt.Errorf("nothing was copied: %s is inside a folder the plan %s backs up (%s), so each backup would hold the copies of the ones before. Move the repository, or change the plan's folders", c.To, p, src)
	}
	source, err := m.points(ctx, from, plans)
	if err != nil {
		return err
	}
	target, err := m.points(ctx, to, plans)
	if err != nil {
		return err
	}
	run := func(r config.ResticRepo, args ...string) error {
		say("$ restic " + strings.Join(args, " "))
		out, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", args...)
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if l != "" {
				say(l)
			}
		}
		return err
	}
	for _, r := range []config.ResticRepo{from, to} {
		if r.Repo.AppendOnly {
			continue
		}
		// a run that was killed may have left its lock; never a live one's
		if err := run(r, unlockCmd(r)...); err != nil {
			say("Removing stale locks from " + r.Name + " failed: " + explain(err) + ". Going on")
		}
	}
	missing := toCopy(source, target, c.Keep, to.Repo.AppendOnly)
	say(fmt.Sprintf("%s has %s of %s; %s to copy", c.From, snapshotsText(len(source)), strings.Join(plans, ", "), snapshotsText(len(missing))))
	for i, left := 0, missing; len(left) > 0; i++ {
		part := left[:min(len(left), sys.MaxResticIDs)]
		left = left[len(part):]
		args := append(repoCommon(to), "copy", "--from-password-file", sys.ResticPasswordFile(from.Name))
		for _, p := range part {
			args = append(args, p.ID)
		}
		say("$ restic " + strings.Join(args, " ") + "   (from " + RepoArg(from.Repo) + ")")
		pr, pw := io.Pipe()
		read := make(chan struct{})
		go func() { copyOutput(pr, len(part), say); close(read) }()
		err := two.ResticTwo(ctx, sys.ResticFrom{Name: from.Name, Repo: RepoArg(from.Repo)}, pw, args...)
		pw.Close()
		<-read
		if err != nil {
			return m.copyFailed(ctx, c, to, plans, target, len(missing), err, say)
		}
	}
	// what is there now of each plan, for the 3-2-1 check: a run that copied
	// nothing doesn't make its backups any newer (#430)
	holds := func(l []point) {
		for _, p := range plans {
			say(runHolds + p + " " + newestOf(p, l))
		}
	}
	res := "Nothing new to copy: " + c.To + " has everything it keeps"
	if len(missing) > 0 {
		res = "Copied " + snapshotsText(len(missing)) + " to " + c.To
	}
	if len(source) == 0 {
		res = c.From + " has no snapshots of " + strings.Join(plans, ", ") + " yet: nothing to copy"
	}
	if to.Repo.AppendOnly {
		holds(slices.Concat(target, missing))
		say(runResult + res)
		return nil
	}
	// what the rule no longer keeps, from the list as it is now
	had := slices.Concat(target, missing)
	if target, err = m.points(ctx, to, plans); err != nil {
		holds(had) // nothing was removed
		say(runWarning + "old copies weren’t removed: " + err.Error())
		say(runResult + res)
		return nil
	}
	gone := toForget(target, c.Keep)
	// said once the old ones are gone, from the list as it is then. When it
	// can't be read, none of those to remove counts (#446)
	sayHeld := func() {
		if len(gone) > 0 {
			if now, err := m.points(ctx, to, plans); err == nil {
				target = now
			} else {
				target = slices.DeleteFunc(target, func(p point) bool {
					return slices.ContainsFunc(gone, func(g point) bool { return g.ID == p.ID })
				})
			}
		}
		holds(target)
	}
	for left := gone; len(left) > 0; {
		part := left[:min(len(left), sys.MaxResticIDs)]
		left = left[len(part):]
		args := append(repoCommon(to), "forget")
		for _, p := range part {
			args = append(args, p.ID)
		}
		if err := run(to, args...); err != nil {
			sayHeld()
			say(runWarning + "removing old copies failed: " + explain(err))
			say(runResult + res)
			return nil
		}
	}
	sayHeld()
	if len(gone) > 0 {
		res += "; removed " + map[bool]string{true: "1 old one", false: fmt.Sprintf("%d old ones", len(gone))}[len(gone) == 1]
	}
	if prune {
		if err := run(to, pruneCmd(to)...); err != nil {
			say(runWarning + "pruning " + c.To + " failed: " + explain(err) + ". It’s tried again after the next run")
		} else {
			say("pruned " + c.To)
			res += "; pruned " + c.To
		}
	}
	say(runResult + res)
	return nil
}

// copyFailed says why restic copy stopped, and how much had arrived.
func (m *Manager) copyFailed(ctx context.Context, c config.ResticCopy, to config.ResticRepo, plans []string, had []point, want int, err error, say func(string)) error {
	why := explain(err)
	var ee *sys.ExitError
	if errors.As(err, &ee) {
		for _, l := range strings.Split(strings.TrimSpace(ee.Stderr), "\n") {
			say(l)
			if s, ok := strings.CutPrefix(l, "Fatal: "); ok && serverWords(ee.Stderr) == "" && exitWords[ee.Code] == exitWords[1] {
				why = strings.TrimSuffix(s, ".")
			}
		}
		// what restic says when a part of the source doesn't decrypt or
		// has another hash than its name
		if s := ee.Stderr; strings.Contains(s, "ciphertext verification failed") || strings.Contains(s, "invalid data returned") || strings.Contains(s, "wrong hash") || strings.Contains(s, "hash mismatch") {
			why = "a part of " + c.From + " is damaged or can’t be read (" + why + "). Check it: Check now › Full, on the repository"
		}
	}
	if now, e := m.points(ctx, to, plans); e == nil {
		have := map[string]bool{}
		for _, p := range had {
			have[p.ID] = true
		}
		n := 0
		for _, p := range now {
			if !have[p.ID] {
				n++
			}
		}
		return fmt.Errorf("%d of %s arrived in %s, then restic copy stopped: %s", n, snapshotsText(want), c.To, why)
	}
	return fmt.Errorf("restic copy stopped: %s", why)
}

// InSource says for each copy in a repository whether the snapshot it was
// made from is still where it came from. Snapshots of repositories that
// don't answer soon stay unmarked.
func (m *Manager) InSource(ctx context.Context, repo string, snaps []RepoSnapshot) []RepoSnapshot {
	cfg, err := m.Store.Backups()
	if err != nil {
		return snaps
	}
	out := slices.Clone(snaps)
	late, stop := lateAfter(overviewWait)
	defer stop()
	for _, c := range cfg.Copies {
		if c.To != repo {
			continue
		}
		src, ready, err := m.RepoSnapshotsWithin(ctx, c.From, false, late)
		if err != nil || !ready {
			continue
		}
		there := map[string]bool{}
		for _, s := range src {
			there[s.Full] = true
			if s.Original != "" {
				there[s.Original] = true
			}
		}
		plans := cfg.CopiedPlans(c)
		for i, s := range out {
			if s.Original != "" && slices.Contains(plans, s.Plan) {
				in := there[s.Original]
				out[i].InSource = &in
			}
		}
	}
	return out
}
