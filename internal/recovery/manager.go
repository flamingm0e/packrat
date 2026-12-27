package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/accounts"
	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/manage"
	"packrat/internal/platform"
	"packrat/internal/remotes"
	"packrat/internal/restic"
	"packrat/internal/shares"
	"packrat/internal/sys"
	"packrat/internal/tools"
	"packrat/internal/tz"
)

// Host is what the restore does itself; everything else goes through the
// managers.
type Host interface {
	sys.Runner
	sys.Writer
	sys.StackRestorer
}

// Manager restores a settings backup.
type Manager struct {
	Host     Host
	Store    *config.Store
	Platform platform.Info
	Version  string
	Dir      string // sys.RecoveryDir (tests: another)
	Root     string // "": / (tests: a folder)
	Restic   *restic.Manager
	Pools    *manage.Manager
	Accounts *accounts.Manager
	Shares   *shares.Manager
	Remotes  *remotes.Manager
	Access   Access
	// Links reaches the linked systems (nil: none).
	Links Links
	Tools *tools.Manager
	// Inventory is a fresh look after Refresh.
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	Refresh   func()
	Managing  func() bool
	// Submit queues the restore as a job.
	Submit func(ctx context.Context, title string, commands []string, user string) (*jobs.Job, error)
	// Active says whether a job still waits or runs.
	Active func(job int64) bool
	// Secrets writes the files the backup is read with (nil:
	// sys.WriteRecoverySecrets; tests).
	Secrets func(files map[string]string) error

	mu     sync.Mutex // loading, starting and finishing: one at a time
	access *Request

	probeMu sync.Mutex
	probed  string // the disks here when they were last looked into

	runMu sync.Mutex
	cur   *run
}

func (m *Manager) secrets(files map[string]string) error {
	if m.Secrets != nil {
		return m.Secrets(files)
	}
	return sys.WriteRecoverySecrets(files)
}

// Find lists the settings backups in a repository, and remembers how to
// reach it for Load. Works in read-only mode.
func (m *Manager) Find(ctx context.Context, q Request) ([]restic.FoundSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.idle(); err != nil {
		return nil, err
	}
	files, err := m.Restic.Secrets(&q.Access)
	if err != nil {
		return nil, err
	}
	if err := m.secrets(files); err != nil {
		return nil, err
	}
	var found []restic.FoundSettings
	err = m.reach(ctx, q, func(a restic.Access) (err error) {
		found, err = m.Restic.FindSettings(ctx, a)
		return err
	})
	if err != nil {
		m.access = nil
		return nil, errors.Join(err, m.secrets(nil))
	}
	m.access = &q
	return found, nil
}

// Load unpacks one of the backups Find listed.
func (m *Manager) Load(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.idle(); err != nil {
		return err
	}
	if m.access == nil {
		return inputErr("look for the backups first")
	}
	return m.reach(ctx, *m.access, func(a restic.Access) error { return m.load1(ctx, a, id) })
}

func (m *Manager) load1(ctx context.Context, a restic.Access, id string) error {
	found, err := m.Restic.FindSettings(ctx, a)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(found, func(f restic.FoundSettings) bool { return f.ID == id })
	if i < 0 {
		return inputErr("that backup isn't in the repository any more")
	}
	if err := os.MkdirAll(filepath.Dir(m.Dir), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(m.Dir), "recovery-*.zip") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	w := &capped{f: tmp, left: maxAll}
	if err := m.Restic.FetchSettings(ctx, a, id, w); err != nil {
		return fmt.Errorf("fetching the backup: %w", err)
	}
	fi, err := tmp.Stat()
	if err != nil {
		return err
	}
	f := found[i]
	if _, err := Unpack(tmp, fi.Size(), m.Dir, Info{ID: f.ID, Time: f.Time, Host: f.Host, Where: m.access.where()}, m.Version); err != nil {
		return err
	}
	// it's all here now: the repository's password isn't needed again
	m.access = nil
	return m.secrets(nil)
}

// probe looks into the unmounted disks when the backup has a SnapRAID pool
// that isn't running: only its disks tell which they are. It wakes them, so
// it's done again only when the disks here changed, or packratd restarted.
func (m *Manager) probe(ctx context.Context, b *Backup) error {
	recs, err := b.Store.Pools()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(recs, func(p config.ManagedPool) bool { return p.Engine == "snapraid" }) || m.Pools == nil {
		return nil
	}
	m.probeMu.Lock()
	defer m.probeMu.Unlock()
	if m.Refresh != nil {
		m.Refresh()
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return err
	}
	var ids []string
	for _, d := range inv.Disks {
		ids = append(ids, d.ByID)
	}
	slices.Sort(ids)
	now := b.Info.ID + " " + strings.Join(ids, " ")
	if now == m.probed {
		return nil
	}
	if _, err := m.Pools.ProbeDisks(ctx); err != nil {
		return err
	}
	m.probed = now
	return nil
}

// look is here, with a look into the disks if the backup needs one.
func (m *Manager) look(ctx context.Context, b *Backup) (Here, error) {
	if err := m.probe(ctx, b); err != nil {
		return Here{}, err
	}
	return m.here(ctx)
}

func (q Request) where() string {
	if q.Pool != "" {
		return "a pool here, " + q.Repo.Path
	}
	return restic.Where(q.Repo)
}

type capped struct {
	f    *os.File
	left int64
}

func (c *capped) Write(b []byte) (int, error) {
	if c.left -= int64(len(b)); c.left < 0 {
		return 0, errors.New("the backup is too large for a settings backup")
	}
	return c.f.Write(b)
}

// Forget drops the loaded backup and the secrets it was read with.
func (m *Manager) Forget() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.idle(); err != nil {
		return err
	}
	m.access = nil
	return errors.Join(os.RemoveAll(m.Dir), m.secrets(nil))
}

// idle refuses while a restore runs.
func (m *Manager) idle() error {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	if m.cur != nil && !m.cur.over {
		return inputErr("a restore is running (job %d)", m.cur.job)
	}
	return nil
}

func (m *Manager) backup() (*Backup, error) {
	b, err := Open(m.Dir, m.Version)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, inputErr("no settings backup is loaded: look for one first")
	}
	return b, err
}

// here looks at this system.
func (m *Manager) here(ctx context.Context) (Here, error) {
	h := Here{Distribution: m.Platform.PrettyName, Store: m.Store, Root: m.Root}
	if m.Refresh != nil {
		m.Refresh()
	}
	inv, err := m.Inventory(ctx)
	if err != nil {
		return h, err
	}
	ids, err := inventory.ZFSIDs(ctx, m.Host, inv.Pools)
	if err != nil {
		return h, fmt.Errorf("reading the ZFS pools' IDs: %w", err)
	}
	for _, p := range inv.Pools {
		if p.Engine == "zfs" && p.Imported {
			p.UUID = ids[p.Name]
		}
		h.Pools = append(h.Pools, p)
	}
	if m.Pools != nil {
		sc, err := m.Pools.Scan(ctx)
		if err != nil {
			return h, err
		}
		h.Found = slices.DeleteFunc(sc.Candidates, func(c manage.Candidate) bool { return c.SnapRAID == nil })
	}
	for _, f := range []struct {
		file string
		to   *[]SysUser
	}{{"/etc/passwd", &h.Users}, {"/etc/group", &h.Groups}} {
		b, err := m.Host.ReadFile(f.file)
		if err != nil {
			return h, err
		}
		for _, l := range strings.Split(string(b), "\n") {
			if p := strings.Split(l, ":"); len(p) >= 4 {
				if id, err := strconv.Atoi(p[2]); err == nil {
					*f.to = append(*f.to, SysUser{Name: p[0], ID: id})
				}
			}
		}
	}
	_, err = m.Host.Run(ctx, "pdbedit", "-L")
	h.SMB = !sys.IsNotInstalled(err)
	return h, nil
}

// Review is what restoring the loaded backup would do. Works in read-only
// mode.
func (m *Manager) Review(ctx context.Context, c Choices) (*Review, error) {
	b, err := m.backup()
	if err != nil {
		return nil, err
	}
	h, err := m.look(ctx, b)
	if err != nil {
		return nil, err
	}
	r, err := MakeReview(b, h, c)
	if err != nil {
		return nil, err
	}
	if g := r.Group(GroupPools); g != nil && g.State != Left {
		m.poolCommands(ctx, b, h, r, g)
	}
	if r.Packages, err = m.packages(ctx, b, r); err != nil {
		return nil, err
	}
	if r.Packages.Plan != nil {
		r.Revision += "-" + r.Packages.Plan.Revision
	}
	return r, nil
}

// poolCommands fills in what the imports run, from today's import plans.
func (m *Manager) poolCommands(ctx context.Context, b *Backup, h Here, r *Review, g *Group) {
	for _, it := range g.Items {
		if it.State != Restored {
			continue
		}
		o, err := poolOptions(b, h, r, it.Name)
		if err != nil {
			continue
		}
		pl, err := m.Pools.Plan(ctx, o)
		if err != nil {
			g.Notes = append(g.Notes, it.Name+": "+strings.TrimPrefix(err.Error(), "invalid request: "))
			continue
		}
		for _, op := range pl.Ops {
			switch {
			case len(op.Cmd) > 0:
				g.Commands = append(g.Commands, strings.Join(op.Cmd, " "))
			case op.Path != "" && !slices.Contains(g.Files, op.Path):
				g.Files = append(g.Files, op.Path)
			}
		}
	}
}

// Check says whether a restore could start as reviewed.
func (m *Manager) Check(ctx context.Context, c Choices, revision string) error {
	if err := m.idle(); err != nil {
		return err
	}
	r, err := m.Review(ctx, c)
	if err != nil {
		return err
	}
	if revision == "" || revision != r.Revision {
		return ErrStale
	}
	if r.Open > 0 {
		return inputErr("answer the review's questions first: %s", r.firstOpen())
	}
	return nil
}

// Start queues the restore as reviewed.
func (m *Manager) Start(ctx context.Context, c Choices, revision, user string) (*jobs.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.Check(ctx, c, revision); err != nil {
		return nil, err
	}
	r, err := m.Review(ctx, c)
	if err != nil {
		return nil, err
	}
	if !m.Managing() {
		return nil, inputErr("Packrat is in read-only mode: switch to managing first")
	}
	j, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(m.Dir, "choices.json"), j, 0o600); err != nil {
		return nil, err
	}
	// the packages first, as a job of their own: the restore waits for it,
	// since both hold the system's packages
	var pkg *jobs.Job
	if r.Packages.Plan != nil {
		if pkg, err = m.install(ctx, r.Packages, r.Packages.Plan.Revision, user); err != nil {
			return nil, err
		}
	}
	var cmds []string
	for _, g := range r.Groups {
		cmds = append(cmds, g.Commands...)
	}
	job, err := m.Submit(ctx, "Restore the settings of "+r.Backup.Host, cmds, user)
	if err != nil {
		return nil, err
	}
	// what the page shows until the job's turn
	p := Progress{Job: job.ID, Started: tz.Now().UTC(), Steps: stepRows(), Problems: []string{}}
	if pkg != nil {
		p.Steps[0].State, p.Steps[0].Text = "running", fmt.Sprintf("Installing (job %d)", pkg.ID)
	}
	m.runMu.Lock()
	defer m.runMu.Unlock()
	if m.cur == nil || m.cur.job != job.ID {
		m.cur = nil
		m.save(&run{p: p})
	}
	return job, nil
}

// ErrStale: the review changed since it was read (409).
var ErrStale = errors.New("what the restore would do changed since you reviewed it; review it again")

func (r *Review) firstOpen() string {
	for _, q := range r.Questions {
		if q.Answer == "" {
			return q.Title
		}
	}
	return ""
}

// ---- Following the run -----------------------------------------------------

// Step is a row of the progress.
type Step struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	State string `json:"state"` // waiting, running, done, failed
	Text  string `json:"text,omitempty"`
}

// Progress is how far the last restore is.
type Progress struct {
	Job     int64     `json:"job"`
	Started time.Time `json:"started"`
	Steps   []Step    `json:"steps"`
	Over    bool      `json:"over"`
	Outcome string    `json:"outcome,omitempty"`
	Result  string    `json:"result,omitempty"`
	// Problems are what didn't work, for the result page.
	Problems []string `json:"problems"`
}

type run struct {
	job  int64
	p    Progress
	log  []string
	stop bool
	over bool
}

// Progress reads how far the restore is, also after a restart (nil: none).
func (m *Manager) Progress() (*Progress, error) {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	if m.cur != nil {
		p := m.cur.p
		p.Steps, p.Problems = slices.Clone(p.Steps), slices.Clone(p.Problems)
		return &p, nil
	}
	var p Progress
	if err := readJSON(filepath.Join(m.Dir, "progress.json"), &p); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	// it was canceled, or packratd stopped, before it was over
	if !p.Over && m.Active != nil && !m.Active(p.Job) {
		p.Over, p.Outcome, p.Result = true, "warn", "It stopped before it was done. What is done stays; run it again to go on"
	}
	return &p, nil
}

// Follow: see jobs.Recoverer.
func (m *Manager) Follow(job int64) jobs.RecoveryState {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	if m.cur == nil || m.cur.job != job {
		m.cur = &run{job: job, p: Progress{Job: job, Started: tz.Now().UTC(), Steps: stepRows(), Problems: []string{}}}
		go m.run(context.Background(), m.cur)
	}
	c := m.cur
	st := jobs.RecoveryState{Log: c.log, Done: c.over, Outcome: c.p.Outcome, Result: c.p.Result}
	c.log = nil
	n := 0
	for _, s := range c.p.Steps {
		switch s.State {
		case "done", "failed":
			n++
		case "running":
			st.Text = s.Title
		}
	}
	st.Percent = float64(n) / float64(len(c.p.Steps)) * 100
	return st
}

// Stop: see jobs.Recoverer.
func (m *Manager) Stop(job int64) {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	if m.cur != nil && m.cur.job == job {
		m.cur.stop = true
	}
}

func (m *Manager) logf(c *run, f string, a ...any) {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	c.log = append(c.log, fmt.Sprintf(f, a...))
}

func (m *Manager) set(c *run, i int, state, text string) {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	c.p.Steps[i].State, c.p.Steps[i].Text = state, text
	m.save(c)
}

// save keeps the progress beside the backup (under runMu).
func (m *Manager) save(c *run) {
	b, err := json.Marshal(c.p)
	if err == nil {
		err = os.WriteFile(filepath.Join(m.Dir, "progress.json"), b, 0o600)
	}
	if err != nil {
		c.log = append(c.log, "saving the progress: "+err.Error())
	}
}
