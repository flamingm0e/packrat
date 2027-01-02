// Package restic runs backup plans, with restic or (Phase 24 part 4) Borg:
// what differs between the two is in program.go and borg.go. It began with
// restic, whose name the package, the API's paths and backups.toml keep.
//
// restic backup plans (owner decisions 2026-12-05):
// folders backed up to a repository in a folder, on S3-compatible storage,
// on Backblaze B2, on an rclone remote (#115) or on a REST server (owner,
// 2026-12-10), on a schedule, with retention by restic forget
// --prune. restic comes from EPEL; the repository password and keys are
// root-only files in /etc/packrat/secrets and never shown again (a
// generated password is shown once). Runs are jobs whose restic runs in a
// transient unit.
package restic

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/appdata"
	"packrat/internal/config"
	"packrat/internal/mounts"
	"packrat/internal/platform"
	"packrat/internal/snapshots"
	"packrat/internal/stale"
	"packrat/internal/syncs"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Host is what restic plans need from the system.
type Host interface {
	sys.Runner
	sys.Writer
	sys.EnvRunner
	// WriteNewFile writes a file only if the path is still unused.
	WriteNewFile(path string, data []byte) error
}

// Manager plans, applies and prepares restic plans.
type Manager struct {
	Host     Host
	Store    *config.Store
	Platform platform.Info
	Now      func() time.Time
	// LastRun returns a plan's last finished run (from the job history).
	LastRun func(name string) *snapshots.Run
	// RemoteNames lists the rclone remotes (#115), for rclone repositories.
	RemoteNames func(ctx context.Context) []string
	// LastCheck returns a repository's last finished check, and LastPruned
	// when it was last pruned (from the job history; Phase 13).
	LastCheck  func(repo string) *snapshots.Run
	LastPruned func(repo string) (time.Time, bool)
	// Hostname and Alive tell a lock this NAS left whose process is gone
	// (Phase 14; nil: os.Hostname, and signal 0 to the process).
	Hostname func() string
	Alive    func(pid int) bool
	// Free is the room on the filesystem mounted at a path, which a
	// restore's staging folder goes on (nil: statfs; #371).
	Free func(mount string) (int64, error)
	// Describe says what this NAS is, PoolAt which pool a folder is on, and
	// LastGood when a plan's run last went well (the settings backup).
	Describe func(ctx context.Context) Machine
	PoolAt   func(ctx context.Context, dir string) (PoolPlace, bool)
	LastGood func(name string) (time.Time, bool)
	// Waiting are the places (config.SettingsBackup.Places) a restored
	// settings backup isn't resumed to yet, and DropWaiting forgets them:
	// a change made here replaces it (#415; nil: none).
	Waiting     func() []string
	DropWaiting func() error
	// AppData lists the managed stacks and what a plan can take of them
	// (package docker; nil: plans take folders only).
	AppData func(ctx context.Context, plan string, sizes bool) ([]appdata.Stack, error)
	// SSH reaches other machines with Packrat's sync key (package syncs), for
	// Borg repositories there.
	SSH interface {
		SSHAccess(ctx context.Context, host string, port int, user, trustKey string) (*syncs.Access, error)
		PublicKey() string
	}
	// Linked: the linked systems, for the settings backup (Phase 21).
	Linked Linked
	// LastJob returns the last finished job of a pool and task (Phase 24:
	// second copies), and Tests a plan's last test restores, newest first.
	LastJob func(pool, task string) *snapshots.Run
	Tests   func(plan string) []TestRun
	// SizeOf is a restored file's size (nil: lstat).
	SizeOf func(path string) (int64, error)
	mu     sync.Mutex
	// chunkers: each repository's chunker number, by config.RepoKey
	chunkers sync.Map

	// plans: each plan's snapshots, by plan name
	plans   stale.Cache[cached]
	cacheMu sync.Mutex
	// repos: each repository's snapshots, by repository name
	repos stale.Cache[cachedRepo]
	// folders in snapshots (kept: snapshots never change; Phase 13)
	listings map[string][]Node
}

type cached struct {
	snaps []Snapshot
	err   string
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// ---- Repositories and commands ----------------------------------------------

// RepoArg is the repository as its program writes it.
func RepoArg(r config.Repo) string {
	switch r.Kind {
	case "s3":
		s := "s3:" + strings.TrimSuffix(r.Endpoint, "/") + "/" + r.Bucket
		if p := strings.Trim(r.Prefix, "/"); p != "" {
			s += "/" + p
		}
		return s
	case "b2":
		s := "b2:" + r.Bucket
		if p := strings.Trim(r.Prefix, "/"); p != "" {
			s += ":" + p
		}
		return s
	case "rclone":
		return "rclone:" + r.Remote + ":" + strings.Trim(r.Path, "/")
	case "rest":
		return "rest:" + r.URL
	case "linked":
		return "rclone:" + r.System + ":"
	case "ssh":
		s := "ssh://" + r.User + "@" + r.Host + ":" + strconv.Itoa(cmp.Or(r.Port, 22))
		if !strings.HasPrefix(r.Path, "/") { // ./folder, ~/folder
			s += "/"
		}
		return s + r.Path
	}
	return r.Path
}

// Where describes a repository for people.
func Where(r config.Repo) string {
	switch r.Kind {
	case "s3":
		return "S3 · " + RepoArg(r)
	case "b2":
		return "Backblaze B2 · " + RepoArg(r)
	case "rclone":
		return "rclone remote · " + r.Remote + ":" + strings.Trim(r.Path, "/")
	case "rest":
		return "REST server · " + r.URL
	case "linked":
		return "Linked system · " + r.System
	case "ssh":
		return "SSH · " + r.User + "@" + r.Host + ":" + r.Path
	}
	return r.Path
}

// rcloneEnv is a plan's env file for an rclone repository: restic starts
// rclone itself, and this points it at Packrat's config (no secrets here).
var rcloneEnv = "RCLONE_CONFIG=" + sys.RcloneConfig + "\n"

// planRepo is a plan's repository.
func planRepo(p config.ResticPlan) config.ResticRepo {
	return config.ResticRepo{Name: p.Repository, Repo: p.Repo}
}

// envFile is a plan's credentials file: its repository's.
func envFile(p config.ResticPlan) string { return of(p.Repo).env(planRepo(p)) }

// restEnv is a REST server repository's env file: the login, if any, and the
// server's own certificate, if it has one. Never empty: an empty secret
// means "make a password" to Apply.
func restEnv(name, user, pass string, cacert bool) string {
	s := "# restic REST server settings, written by packratd\n"
	if user != "" {
		s += "RESTIC_REST_USERNAME=" + user + "\nRESTIC_REST_PASSWORD=" + pass + "\n"
	}
	if cacert {
		s += "RESTIC_CACERT=" + sys.ResticCACertPath(name) + "\n"
	}
	return s
}

// envValue reads a variable from an env file's text.
func envValue(text, key string) string {
	for _, l := range strings.Split(text, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), key+"="); ok {
			return v
		}
	}
	return ""
}

// checkCert accepts PEM certificates (a self-signed server's, or the CA
// that signed it).
func checkCert(s string) error {
	if len(s) > 64<<10 {
		return inputErr("the certificate is too large (64 KiB at most)")
	}
	rest, n := []byte(s), 0
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			return inputErr("the certificate file holds a %s: give only the server's certificate (never its private key)", strings.ToLower(b.Type))
		}
		if _, err := x509.ParseCertificate(b.Bytes); err != nil {
			return inputErr("the certificate can't be read: %v", err)
		}
		n++
	}
	if n == 0 {
		return inputErr("give the certificate in PEM form (-----BEGIN CERTIFICATE----- …)")
	}
	return nil
}

// common starts a plan's restic commands: its repository, with the
// repository's password (Phase 13: plans share repositories).
func common(p config.ResticPlan) []string {
	return repoCommon(config.ResticRepo{Name: p.Repository, Repo: p.Repo})
}

// backupCmd backs up a plan. host is given, so forgetCmd finds its snapshots.
func backupCmd(p config.ResticPlan, host string) []string {
	a := append(common(p), "backup", "--json", "--tag", "packrat-"+p.Name, "--host", host, "--exclude-caches")
	for _, e := range p.Excludes {
		a = append(a, "--exclude="+e)
	}
	return append(a, appdata.Outermost(p.Reads())...)
}

// forgetCmd removes the snapshots a plan no longer keeps. Only this host's:
// another NAS may have a plan of the same name in the repository (#406).
func forgetCmd(p config.ResticPlan, host string) []string {
	// never --prune: a shared repository is pruned once, on its own (Phase 13)
	return append(append(common(p), "forget", "--tag", "packrat-"+p.Name, "--host", host), keepFlags(p.Keep)...)
}

// keepFlags is a retention as restic forget takes it.
func keepFlags(k config.Keep) []string {
	var a []string
	for _, x := range []struct {
		flag string
		n    int
	}{{"--keep-last", k.Frequent}, {"--keep-hourly", k.Hourly}, {"--keep-daily", k.Daily}, {"--keep-weekly", k.Weekly}, {"--keep-monthly", k.Monthly}, {"--keep-yearly", k.Yearly}} {
		if x.n > 0 {
			a = append(a, x.flag, strconv.Itoa(x.n))
		}
	}
	return a
}

// pruneCmd prunes a repository: removes the data no snapshot uses.
func pruneCmd(r config.ResticRepo) []string { return append(repoCommon(r), "prune") }

// checkCmd checks a repository, reading 5% of its data.
func checkCmd(r config.ResticRepo) []string {
	return append(repoCommon(r), "check", "--read-data-subset=5%")
}

// checkFullCmd checks a repository reading all its data (Phase 14, Q33:
// on demand only).
func checkFullCmd(r config.ResticRepo) []string { return append(repoCommon(r), "check", "--read-data") }

// unlockCmd removes a repository's stale locks, never live ones (Phase
// 14, Q32: no --remove-all).
func unlockCmd(r config.ResticRepo) []string { return append(repoCommon(r), "unlock") }

// ---- Schedule ---------------------------------------------------------------

// Next is a plan's first slot after t (none for manual plans).
func Next(p config.ResticPlan, t time.Time) (time.Time, bool) {
	switch p.Every {
	case "hourly":
		return config.NextEvery(t, time.Hour), true
	case "daily":
		var h, mi int
		if _, err := fmt.Sscanf(p.Time, "%d:%d", &h, &mi); err != nil {
			return time.Time{}, false
		}
		return config.NextDaily(t, h, mi), true
	}
	return time.Time{}, false
}

// keepText says what a plan keeps.
func keepText(p config.ResticPlan) string {
	if p.Repo.AppendOnly {
		return "Everything (the server is append-only)"
	}
	return snapshots.KeepText(p.Keep)
}

// Describe says when a plan runs.
func Describe(p config.ResticPlan) string {
	return map[string]string{"manual": "Manual", "hourly": "Every hour", "daily": "Daily " + p.Time, "after": "After " + p.After}[p.Every]
}

// ---- Snapshots in the repository --------------------------------------------

// Snapshot is a restic snapshot (a restore point).
type Snapshot struct {
	ID    string    `json:"id"`
	Time  time.Time `json:"time"`
	Paths []string  `json:"paths"`
	// Added and Files come from the backup's summary (restic 0.17+).
	Added int64 `json:"added_bytes,omitempty"`
	Files int64 `json:"files,omitempty"`
}

// snapshotsFor is how old a plan's list of snapshots may be before it is
// read again.
const snapshotsFor = 2 * time.Minute

// How long the overview waits for a repository before it answers without
// it (the read goes on, and the next overview has it): a repository that
// answers at all does so in a second or two; one that is down would keep
// restic trying for many minutes. Refresh asks for a new answer, so it
// waits longer.
var (
	overviewWait = 3 * time.Second
	refreshWait  = 25 * time.Second
)

// lateAfter is a channel closed after d, for any number of waiters.
func lateAfter(d time.Duration) (<-chan time.Time, func()) {
	ch := make(chan time.Time)
	t := time.AfterFunc(d, func() { close(ch) })
	return ch, func() { t.Stop() }
}

// unreachable is what a read that ran out of time says.
func unreachable() string {
	return fmt.Sprintf("the repository didn't answer within %d seconds: is it running and reachable from this NAS?", int(connectTimeout.Seconds()))
}

// snapshots lists a plan's snapshots, newest first. The repository may be
// in the cloud, so the list is kept: one older than snapshotsFor is still
// returned, and read again behind the request, so the Backups page doesn't
// wait for restic except the first time and when fresh is asked for
// (Refresh), and then only until late: ready is false when the repository
// hasn't answered by then (the list is the one from before, if any).
// Forget drops it after a run.
func (m *Manager) snapshots(ctx context.Context, p config.ResticPlan, fresh bool, late <-chan time.Time) (snaps []Snapshot, problem string, ready bool) {
	ctx = context.WithoutCancel(ctx) // the read outlives the request that started it
	c, ready := m.plans.GetWithin(p.Name, m.now(), snapshotsFor, fresh, late, func() cached { return m.readSnapshots(ctx, p) })
	if c.snaps == nil {
		c.snaps = []Snapshot{}
	}
	return c.snaps, c.err, ready
}

// readSnapshots asks restic for a plan's snapshots. restic retries a
// server that doesn't answer for many minutes: the read ends after
// connectTimeout, and says so.
func (m *Manager) readSnapshots(ctx context.Context, p config.ResticPlan) cached {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if p.Repo.Program != "" {
		return m.planPoints(ctx, p)
	}
	out, err := m.Host.RunEnv(ctx, envFile(p), "restic", append(common(p), "snapshots", "--json", "--tag", "packrat-"+p.Name)...)
	c := cached{snaps: []Snapshot{}}
	if err != nil {
		c.err = explain(err)
		var ee *sys.ExitError
		if ctx.Err() != nil && !(errors.As(err, &ee) && serverWords(ee.Stderr) != "") {
			c.err = unreachable()
		}
	} else {
		var raw []struct {
			ShortID string    `json:"short_id"`
			Time    time.Time `json:"time"`
			Paths   []string  `json:"paths"`
			Summary *struct {
				DataAdded       int64 `json:"data_added"`
				TotalFilesProcd int64 `json:"total_files_processed"`
			} `json:"summary"`
		}
		_ = json.Unmarshal(out, &raw)
		for _, r := range raw {
			s := Snapshot{ID: r.ShortID, Time: r.Time, Paths: r.Paths}
			if r.Summary != nil {
				s.Added, s.Files = r.Summary.DataAdded, r.Summary.TotalFilesProcd
			}
			c.snaps = append(c.snaps, s)
		}
		sort.Slice(c.snaps, func(i, j int) bool { return c.snaps[i].Time.After(c.snaps[j].Time) })
	}
	return c
}

// planPoints is readSnapshots for a program that lists the whole repository
// at once.
func (m *Manager) planPoints(ctx context.Context, p config.ResticPlan) cached {
	c := cached{snaps: []Snapshot{}}
	r := m.readRepoSnapshots(ctx, planRepo(p))
	if r.err != nil {
		c.err = r.err.Error()
	}
	for _, s := range r.snaps {
		if s.Plan == p.Name {
			c.snaps = append(c.snaps, Snapshot{ID: s.ID, Time: s.Time, Paths: s.Paths})
		}
	}
	return c
}

// Repository is where a plan's repository is, as restic -r takes it (or a
// repository's, for a check; "" for an unknown name).
func (m *Manager) Repository(name string) string {
	cfg, err := m.Store.Backups()
	if err != nil {
		return ""
	}
	for _, p := range allPlans(cfg) {
		if p.Name == name {
			return RepoArg(p.Repo)
		}
	}
	if r, ok := cfg.Repo(name); ok {
		return RepoArg(r.Repo)
	}
	return ""
}

// RepoWhere names a repository by its own name (as restic -r takes it),
// never a plan's that happens to share the name (#373).
func (m *Manager) RepoWhere(repo string) string {
	cfg, err := m.Store.Backups()
	if err != nil {
		return ""
	}
	if r, ok := cfg.Repo(repo); ok {
		return RepoArg(r.Repo)
	}
	return ""
}

// Forget drops a plan's cached snapshot list (after a run), and its
// repository's restore points: the run added one, or forgot some.
func (m *Manager) Forget(name string) {
	repo := m.PlanRepository(name)
	m.plans.Forget(name)
	m.repos.Forget(repo)
}

// ForgetRepo drops a repository's cached restore points, and those of the
// plans that use it.
func (m *Manager) ForgetRepo(repo string) {
	m.repos.Forget(repo)
}

// explain turns restic's exit codes into words, and its messages about a
// server's login and certificate (REST servers) into advice.
func explain(err error) string {
	var ee *sys.ExitError
	if errors.As(err, &ee) {
		if w := serverWords(ee.Stderr); w != "" {
			return w
		}
		if w, ok := exitWords[ee.Code]; ok {
			return w
		}
	}
	return err.Error()
}

// serverWords explains what restic said about the server ("" if nothing
// worth explaining). restic retries certificate errors until it's stopped,
// so those are read from what it printed while retrying.
func serverWords(stderr string) string {
	switch {
	case strings.Contains(stderr, "(401)"):
		return "the server refused the login (401 Unauthorized): check the user name and password"
	case strings.Contains(stderr, "(403)"):
		return "the server refused access (403 Forbidden): with --private-repos, the repository's path must start with the user name"
	case strings.Contains(stderr, "x509: certificate signed by unknown authority"):
		return "the server's certificate isn't one the system trusts (self-signed?): give the server's own certificate"
	case strings.Contains(stderr, "x509: certificate is valid for"), strings.Contains(stderr, "x509: cannot validate certificate"):
		return "the server's certificate is for another name: use the name or address it was made for"
	case strings.Contains(stderr, "x509:"), strings.Contains(stderr, "tls: "):
		if i := strings.Index(stderr, "tls: "); i >= 0 {
			return "the secure connection to the server failed: " + strings.TrimSpace(strings.SplitN(stderr[i:], "\n", 2)[0])
		}
		return "the server's certificate can't be checked"
	case strings.Contains(stderr, "server gave HTTP response to HTTPS client"):
		return "the server speaks plain http://, not https://"
	}
	return ""
}

var exitWords = map[int]string{
	1:  "restic failed (see the log)",
	3:  "some source files couldn't be read; the snapshot was made without them",
	10: "the repository doesn't exist",
	11: "the repository is locked by another restic (a run that's still going, or a stale lock)",
	12: "wrong repository password",
}

// ---- Overview ---------------------------------------------------------------

// Overview is the restic part of the Backups page.
type Overview struct {
	Installed bool `json:"installed"`
	// Programs are the ones a plan can use, restic first (Phase 24).
	Programs []Program  `json:"programs"`
	Version  string     `json:"version,omitempty"`
	Plans    []PlanView `json:"plans"`
	Repos    []RepoView `json:"repos"`
	// Copies copy a repository to a second one (Phase 24).
	Copies []CopyView `json:"copies"`
	// Note says what the move to repositories did, until dismissed.
	Note string `json:"note,omitempty"`
}

// Program is a backup program, and whether it's installed.
type Program struct {
	Key       string `json:"key"` // as a repository has it: restic, borg
	Title     string `json:"title"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	// Source is where Packrat installs it from.
	Source string `json:"source"`
}

// programs asks which backup programs are installed. A version is the first
// thing in a program's answer that starts with a digit.
func (m *Manager) programs(ctx context.Context) []Program {
	l := []Program{}
	for _, p := range []program{resticProgram{}, borgProgram{}} {
		x := Program{Key: p.name(), Title: p.title(), Source: cmp.Or(m.Platform.ToolSource(p.name()), m.Platform.DistroName())}
		if out, err := m.Host.Run(ctx, p.name(), p.version()...); err == nil {
			x.Installed = true
			for _, f := range strings.Fields(string(out)) {
				if f[0] >= '0' && f[0] <= '9' {
					x.Version = f
					break
				}
			}
		}
		l = append(l, x)
	}
	return l
}

// PlanView is a plan with its state.
type PlanView struct {
	config.ResticPlan
	// Revision is what a manual run of it sends back as reviewed (#388).
	Revision  string         `json:"revision"`
	Where     string         `json:"where"`
	Schedule  string         `json:"schedule"`
	KeepText  string         `json:"keep_text"`
	Next      *time.Time     `json:"next,omitempty"`
	Last      *snapshots.Run `json:"last,omitempty"`
	Snapshots []Snapshot     `json:"snapshots"`
	// RepoError: the repository couldn't be read.
	RepoError string `json:"repo_error,omitempty"`
	// Reading: the repository hasn't answered yet, so Snapshots are the
	// ones from before (none the first time); ask again in a moment.
	Reading bool `json:"reading,omitempty"`
	// NextTest is the next test restore, and Tests the last ones, newest
	// first (Phase 24).
	NextTest *time.Time `json:"next_test,omitempty"`
	Tests    []TestRun  `json:"tests"`
}

// Read builds the overview (fresh: read the repositories again). Allowed
// in read-only mode.
func (m *Manager) Read(ctx context.Context, fresh bool) (*Overview, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	ov := &Overview{Plans: []PlanView{}, Repos: []RepoView{}, Copies: m.copyViews(cfg), Note: cfg.ResticNote}
	ov.Programs = m.programs(ctx)
	ov.Installed, ov.Version = ov.Programs[0].Installed, ov.Programs[0].Version
	installed := map[string]bool{}
	for _, p := range ov.Programs {
		installed[p.Key] = p.Installed
	}
	// every plan's repository is asked at once, and none is waited for
	// past late: one that is down doesn't hold the page, or the others
	wait := overviewWait
	if fresh {
		wait = refreshWait
	}
	late, stop := lateAfter(wait)
	defer stop()
	ov.Plans = make([]PlanView, len(cfg.Restic))
	var wg sync.WaitGroup
	for i, p := range cfg.Restic {
		if p.Excludes == nil {
			p.Excludes = []string{}
		}
		v := PlanView{ResticPlan: p, Revision: planRevision(p), Where: Where(p.Repo), Schedule: Describe(p), KeepText: keepText(p), Snapshots: []Snapshot{}, Tests: []TestRun{}}
		if t, ok := Next(p, m.now()); ok && p.Enabled {
			v.Next = &t
		}
		if m.LastRun != nil {
			v.Last = m.LastRun(p.Name)
		}
		if t, ok := nextTest(p, m.now()); ok {
			v.NextTest = &t
		}
		if m.Tests != nil {
			v.Tests = append(v.Tests, m.Tests(p.Name)...)
		}
		ov.Plans[i] = v
		if installed[Command(p.Repo)] {
			wg.Add(1)
			go func() {
				defer wg.Done()
				snaps, e, ready := m.snapshots(ctx, p, fresh, late)
				v := &ov.Plans[i]
				v.Snapshots, v.RepoError, v.Reading = snaps[:min(10, len(snaps))], e, !ready
			}()
		}
	}
	wg.Wait()
	for _, r := range cfg.Repos {
		v := RepoView{ResticRepo: r, Revision: repoRevision(r), Where: Where(r.Repo), Plans: usedBy(cfg, r.Name), Settings: cfg.SettingsUses(r.Name)}
		if r.Repo.Kind == "s3" {
			b, _ := m.Host.ReadFile(sys.ResticEnvPath(r.Name))
			v.Region = envValue(string(b), "AWS_DEFAULT_REGION")
		}
		if m.LastCheck != nil {
			v.LastCheck = m.LastCheck(r.Name)
		}
		if m.LastPruned != nil {
			if t, ok := m.LastPruned(r.Name); ok {
				v.LastPrune = &t
			}
		}
		if t, ok := nextCheck(cfg, r.Name, m.now()); ok {
			v.NextCheck = &t
		}
		ov.Repos = append(ov.Repos, v)
	}
	return ov, nil
}

// ---- Plan and apply ---------------------------------------------------------

// Request is a change to the restic plans. A plan picks its repository by
// name (Repository); the repository's password and keys are set up with
// RepoRequest (Phase 13).
type Request struct {
	Action string `json:"action"` // create, set, delete
	config.ResticPlan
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
	// Stacks: what the plan takes of each stack, and what its backup means
	// for it.
	Stacks    []StackReview `json:"stacks,omitempty"`
	Revision  string        `json:"revision"`
	stackArgs string
	cfg       config.Backups
	plan      config.ResticPlan
	install   [][]string
	syncs     *config.Syncs
	read      []config.ResticPlan // the restic plans as reviewed: saved only over these (#169)
	repos     []config.ResticRepo // the repositories as reviewed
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

// Message is an error without ErrInput's prefix.
func Message(err error) string { return strings.TrimPrefix(err.Error(), ErrInput.Error()+": ") }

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
	before := beforeOf(cfg.Restic, q.Name)
	read := slices.Clone(cfg.Restic)
	cfg.Restic = slices.Clone(cfg.Restic)
	i := slices.IndexFunc(cfg.Restic, func(p config.ResticPlan) bool { return p.Name == q.Name })
	pl := &Plan{Action: q.Action, Name: q.Name, Commands: []string{}, read: read, repos: slices.Clone(cfg.Repos)}
	switch q.Action {
	case "create", "set":
		p := q.ResticPlan
		if q.Action == "create" {
			if i >= 0 {
				return nil, inputErr("there is already a backup plan called %s", q.Name)
			}
			p.Created = m.now().UTC().Format(time.RFC3339)
		} else {
			if i < 0 {
				return nil, inputErr("there is no backup plan %s", q.Name)
			}
			p.Created = cfg.Restic[i].Created
		}
		if p.Repository == "" {
			return nil, inputErr("choose the repository the plan backs up to (Backups › Repositories, or pkr restic repo add)")
		}
		repo, ok := cfg.Repo(p.Repository)
		if !ok || repo.Repo.Kind == "linked" { // the settings backup's own
			return nil, inputErr("there is no repository %s: add it first (pkr restic repo add %s --repo …)", p.Repository, p.Repository)
		}
		p.Repo = repo.Repo
		prog := of(p.Repo)
		if i >= 0 && cfg.Restic[i].Repo.Program != p.Repo.Program {
			return nil, inputErr("%s backs up with %s, and %s is a %s repository: make a new plan for it", p.Name, Title(cfg.Restic[i].Repo), p.Repository, prog.title())
		}
		var job config.RcloneJob
		if p.Every == "after" {
			syncs, err := m.Store.Syncs()
			if err != nil {
				return nil, err
			}
			pl.syncs = &syncs
			job, err = afterJob(syncs, p.After)
			if err != nil {
				return nil, err
			}
		}
		if err := m.valid(ctx, &p, job); err != nil {
			return nil, err
		}
		var was map[string]string
		if i >= 0 {
			was = cfg.Restic[i].SourceFS
		}
		if err := m.reviewSources(ctx, &p, was, pl); err != nil {
			return nil, err
		}
		if err := m.reviewStacks(ctx, &p, was, pl); err != nil {
			return nil, err
		}
		if _, err := m.Host.Run(ctx, prog.name(), prog.version()...); err != nil {
			pl.install = m.Platform.InstallSteps(prog.pkg())
			for _, c := range pl.install {
				pl.Commands = append(pl.Commands, strings.Join(c, " "))
			}
			pl.Notes = append(pl.Notes, "Installs "+prog.title()+" (from EPEL on EL10).")
		}
		if i >= 0 {
			cfg.Restic[i] = p
		} else {
			cfg.Restic = append(cfg.Restic, p)
		}
		// its second copies, also one that takes every plan and so this new
		// one: their repository can't be in what it reads now (#429)
		for _, c := range cfg.Copies {
			if n, src := copyInside(cfg, c); n == p.Name {
				return nil, inputErr("%s backs up %s, and its second copies (%s) go to the repository %s inside it: each backup would hold the copies of the ones before. Leave that folder out of the plan, or send the copies elsewhere first", p.Name, src, c.Name, c.To)
			}
		}
		pl.plan = p
		pl.Pkr = pkr(q.Action, p, pl.stackArgs)
		others := []string{}
		for _, o := range usedBy(cfg, p.Repository) {
			if o != p.Name {
				others = append(others, o)
			}
		}
		pl.Notes = append(pl.Notes, planNotes(p)...)
		if p.Test != "" {
			pl.Notes = append(pl.Notes, "On the 1st of each month, restores up to 1 GB of the newest "+pointWord(p.Repo)+" to a scratch folder, checks every file and deletes the folder.")
		}
		if len(others) > 0 {
			pl.Notes = append(pl.Notes, fmt.Sprintf("The repository %s is shared with the %s %s: plans on the same repository run one at a time.", p.Repository, map[bool]string{true: "plan", false: "plans"}[len(others) == 1], strings.Join(others, ", ")))
		}
		if p.Every == "after" {
			pl.Notes = append(pl.Notes, "Runs each time "+p.After+" finishes, from its schedule or when someone starts it. If that run fails, is canceled or is only a dry run, this plan's run is skipped and the plan shows why, so a snapshot never holds a half-copied folder.")
			if !slices.ContainsFunc(p.Sources, func(s string) bool { return s == job.To || strings.HasPrefix(job.To, s+"/") }) {
				pl.Warnings = append(pl.Warnings, p.After+" copies into "+job.To+", which this plan doesn't back up. Add it to the folders to back up.")
			} else if _, err := m.Host.ModTime(job.To); err != nil {
				pl.Notes = append(pl.Notes, job.To+" doesn't exist yet: "+p.After+"'s first run makes it.")
			}
		}
	case "delete":
		if i < 0 {
			return nil, inputErr("there is no backup plan %s", q.Name)
		}
		was := cfg.Restic[i].Repo
		repoName := cfg.Restic[i].Repository
		cfg.Restic = slices.Delete(cfg.Restic, i, i+1)
		pl.Pkr = "pkr " + Command(was) + " delete " + q.Name
		for k, c := range cfg.Copies {
			// a copy of this plan alone has nothing left to copy
			if rest := slices.DeleteFunc(slices.Clone(c.Plans), func(n string) bool { return n == q.Name }); len(rest) != len(c.Plans) {
				if len(rest) == 0 {
					pl.Warnings = append(pl.Warnings, "The copy "+c.Name+" copies only this plan: it has nothing to copy afterward. Stop it on "+cfg.Copies[k].To+" too.")
				}
			}
		}
		pl.Notes = append(pl.Notes, "The plan's snapshots stay in "+repoName+" until you remove them, and the repository stays set up for other plans.")
	default:
		return nil, inputErr("unknown action %q (create, set, delete)", q.Action)
	}
	pl.cfg = cfg
	plans := slices.Clone(cfg.Restic)
	for k := range plans {
		plans[k].Created = ""
	}
	h := sha256.New()
	b, _ := json.Marshal([]any{pl.Action, pl.Name, pl.Commands, pl.Pkr, pl.Notes, pl.Warnings, plans, cfg.Repos, before, pl.plan.SourceFS})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

// planNotes says when a plan runs, what its restore points are known by, and
// what is removed.
func planNotes(p config.ResticPlan) []string {
	s := fmt.Sprintf("%s: backs up %s to %s (%s), ", Describe(p), whatOf(p), p.Repository, Where(p.Repo))
	if p.Repo.Program == "borg" {
		s += "in archives called packrat-" + p.Name + ".<this NAS>.<date>-<time>. "
		if p.Repo.AppendOnly {
			return []string{s + "The server is append-only, so Packrat keeps every archive and never runs prune or compact: old archives are removed on the server."}
		}
		return []string{s + "Keeps " + snapshots.KeepText(p.Keep) + "; borg prune removes the rest, of this plan only.",
			"The space they took is freed once a day, after the last plan that uses the repository (borg compact)."}
	}
	s += "tagged packrat-" + p.Name + ". "
	if p.Repo.AppendOnly {
		return []string{s + "The server is append-only, so Packrat keeps every snapshot and never runs forget or prune: old snapshots are removed on the server, or from a machine allowed to delete."}
	}
	return []string{s + "Keeps " + snapshots.KeepText(p.Keep) + "; restic forget removes the rest, of this plan only.",
		"The repository is pruned once a day, after the last plan that uses it (it frees the space old snapshots held)."}
}

// reviewSources records the filesystem of each folder the plan backs up,
// so a run never takes an unmounted disk's empty folder for the real one:
// its snapshots would push the good ones out (#393).
func (m *Manager) reviewSources(ctx context.Context, p *config.ResticPlan, was map[string]string, pl *Plan) error {
	p.SourceFS = map[string]string{}
	for _, s := range p.Sources {
		if _, err := m.Host.ModTime(s); err != nil {
			continue // an rclone job makes it (valid checked): recorded by the first run
		}
		id, warn, err := mounts.Review(ctx, m.Host, s, was[s])
		if err != nil {
			return inputErr("%v", err)
		}
		if warn != "" {
			pl.Warnings = append(pl.Warnings, warn)
		}
		p.SourceFS[s] = id
	}
	return nil
}

// checkSources is reviewSources' check, right before a backup: every
// folder is still on the filesystem recorded for it. One with none (from
// before this check, renamed, or made by an rclone job) gets it recorded.
func (m *Manager) checkSources(p config.ResticPlan) error {
	if len(p.Sources) == 0 {
		return nil // stacks only: Apps checks theirs
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	found := map[string]string{}
	for _, s := range p.Sources {
		id, err := mounts.Check(ctx, m.Host, s, p.SourceFS[s])
		if err != nil {
			return inputErr("%v. Nothing was backed up, and the old snapshots stay", err)
		}
		if p.SourceFS[s] == "" {
			found[s] = id
		}
	}
	if len(found) == 0 {
		return nil
	}
	return m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		for i, x := range b.Restic {
			if x.Name != p.Name {
				continue
			}
			fs := map[string]string{}
			maps.Copy(fs, x.SourceFS) // the stacks' folders too
			for _, s := range x.Sources {
				if fs[s] = x.SourceFS[s]; fs[s] == "" {
					fs[s] = found[s]
				}
			}
			b.Restic[i].SourceFS = fs
			return true, nil
		}
		return false, nil
	})
}

// keptName is where a deleted plan's password f (holding kept) is kept
// when a new plan of that name brings its own (#98), and whether a copy
// is already there. The name comes from when f was written, not from the
// clock, so the reviewed plan is the one applied (#323); a name already
// holding something else is never written over: the next free -2, -3, …
// is used.
func (m *Manager) keptName(f string, kept []byte) (string, bool, error) {
	t, err := m.Host.ModTime(f)
	if err != nil {
		return "", false, fmt.Errorf("reading when %s was written: %w (nothing was changed)", f, err)
	}
	base := f + ".kept-" + t.UTC().Format("20060102-150405")
	for n := 1; n <= 100; n++ {
		to := base
		if n > 1 {
			to = fmt.Sprintf("%s-%d", base, n)
		}
		b, err := m.Host.ReadFile(to)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return to, false, nil
		case err != nil:
			return "", false, fmt.Errorf("reading %s: %w (nothing was changed)", to, err)
		case string(b) == string(kept):
			return to, true, nil
		}
	}
	return "", false, fmt.Errorf("%s and -2 to -100 are all taken: move some of them out of %s (nothing was changed)", base, sys.SecretsDir)
}

// planRest adds a REST server repository's secrets: its login (user name
// and password, optional) and its own certificate, in the repository's env
// file and restic-<name>.cacert. was is the saved repository (nil for a
// new one).
func (m *Manager) planRest(pl *RepoPlan, p config.ResticRepo, was *config.ResticRepo, q RepoRequest) error {
	envPath, certPath := sys.ResticEnvPath(p.Name), sys.ResticCACertPath(p.Name)
	oldEnv := ""
	if b, err := m.Host.ReadFile(envPath); err == nil {
		oldEnv = string(b)
	} else if !errors.Is(err, fs.ErrNotExist) {
		// the saved login can't be read: it's never taken for none (#322)
		return fmt.Errorf("reading %s: %w (nothing was changed)", envPath, err)
	}
	user, pass := "", ""
	if was != nil { // a new repository never takes a login a deleted one left
		user, pass = envValue(oldEnv, "RESTIC_REST_USERNAME"), envValue(oldEnv, "RESTIC_REST_PASSWORD")
	}
	// A saved login belongs to the server it was given for: it's never
	// sent to another one, not even to try the new address (#170). Moving
	// the plan to another server needs that server's login, or No login.
	if user != "" && q.KeyID == "" && q.Key == "" && !q.NoLogin {
		to := server(p.Repo.URL)
		if was.Repo.Kind != "rest" {
			return inputErr("give the login for %s, or choose No login", to)
		}
		if origin(was.Repo.URL) != origin(p.Repo.URL) {
			return inputErr("the server changed from %s to %s, so the saved login isn't sent to it: give the login for %s, or choose No login", server(was.Repo.URL), to, to)
		}
	}
	if q.NoLogin {
		if q.KeyID != "" || q.Key != "" {
			return inputErr("give a login or choose No login, not both")
		}
		user, pass = "", ""
	}
	if q.KeyID != "" || q.Key != "" {
		// the same text must reach restic through packratd and through
		// systemd's EnvironmentFile: no spaces, quotes, backslashes or $
		if q.KeyID == "" || q.Key == "" || len(q.KeyID) > 200 || len(q.Key) > 200 || strings.ContainsAny(q.KeyID+q.Key, " \t\n\r\x00\"'\\$") {
			return inputErr("give both the user name and the password, each without spaces, quotes, \\ or $")
		}
		user, pass = q.KeyID, q.Key
	}
	if q.CACertPEM != "" {
		if err := checkCert(q.CACertPEM); err != nil {
			return err
		}
		cert := strings.TrimSpace(q.CACertPEM) + "\n"
		if old, err := m.Host.ReadFile(certPath); err != nil || string(old) != cert {
			pl.secrets[certPath] = cert
			pl.Commands = append(pl.Commands, "write the server's certificate to "+certPath)
		}
	} else if p.Repo.CACert {
		if _, err := m.Host.ReadHead(certPath, 1); err != nil {
			return inputErr("give the server's certificate (PEM), or let restic check it against the system's certificates")
		}
	}
	if env := restEnv(p.Name, user, pass, p.Repo.CACert); env != oldEnv {
		pl.secrets[envPath] = env
		what := "the REST server's login"
		switch {
		case user == "" && p.Repo.CACert:
			what = "where the server's certificate is"
		case user == "":
			what = "the REST server's settings (no login)"
		case p.Repo.CACert:
			what = "the REST server's login and where its certificate is"
		}
		pl.Commands = append(pl.Commands, "write "+what+" to "+envPath+" (root only)")
	}
	return nil
}

// server is a REST server address without its path, as written.
func server(u string) string {
	if x, err := url.Parse(u); err == nil && x.Host != "" {
		return x.Scheme + "://" + x.Host
	}
	return u
}

// origin is a REST server address's scheme, host and port: where a login
// may be sent.
func origin(u string) string {
	x, err := url.Parse(u)
	if err != nil || x.Host == "" {
		return u
	}
	host, port := x.Hostname(), x.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[x.Scheme]
	}
	return x.Scheme + "://" + strings.ToLower(net.JoinHostPort(host, port))
}

func (m *Manager) valid(ctx context.Context, p *config.ResticPlan, job config.RcloneJob) error {
	if !sys.SyncName(p.Name) {
		return inputErr("%q can't be a plan name: lowercase letters, digits and -, up to 31", p.Name)
	}
	if len(p.Sources)+len(p.Stacks) == 0 {
		return inputErr("choose at least one folder or stack to back up")
	}
	if p.Every != "after" {
		p.After = ""
	}
	for k, s := range p.Sources {
		s = path.Clean(s)
		p.Sources[k] = s
		if !sys.ShareDir(s) && !sys.MountDir(s) {
			return inputErr("%q: back up folders in a pool or on a single disk, like /tank/photos", s)
		}
		// the folder an rclone job copies into appears with its first run
		if _, err := m.Host.ModTime(s); err != nil && (p.Every != "after" || s != path.Clean(job.To)) {
			return inputErr("%s doesn't exist", s)
		}
	}
	if p.Repo.Kind == "local" {
		for _, src := range p.Reads() {
			if p.Repo.Path == src || strings.HasPrefix(p.Repo.Path, src+"/") {
				return inputErr("the repository %s can't be inside a folder the plan backs up (%s)", p.Repository, src)
			}
		}
	}
	switch p.Every {
	case "manual", "hourly", "after":
		p.Time = ""
	case "daily":
		if t, err := time.Parse("15:04", p.Time); err != nil || t.Format("15:04") != p.Time {
			return inputErr("daily plans need a time, like 03:30")
		}
	default:
		return inputErr("every: manual, hourly, daily or after (an rclone job)")
	}
	if p.Test != "" && p.Test != "monthly" {
		return inputErr("test: monthly, or off")
	}
	for _, e := range p.Excludes {
		if p.Repo.Program == "borg" && (strings.HasPrefix(e, "!") || strings.Trim(e, "/") == "") {
			return inputErr("exclude patterns: a name, like *.tmp or node_modules, or a whole path (%q)", e)
		}
		if e == "" || len(e) > 200 || strings.ContainsAny(e, "\n\x00") {
			return inputErr("exclude patterns: one line each, up to 200 characters")
		}
	}
	if p.Repo.AppendOnly {
		p.Keep = config.Keep{} // the server keeps everything: nothing to forget
		return nil
	}
	return validKeep(p.Keep)
}

func validKeep(k config.Keep) error {
	for _, n := range []int{k.Frequent, k.Hourly, k.Daily, k.Weekly, k.Monthly, k.Yearly} {
		if n < 0 || n > 10000 {
			return inputErr("keep counts: 0 to 10000 each") // as restic's forget step allows (#68)
		}
	}
	if k.Frequent+k.Hourly+k.Daily+k.Weekly+k.Monthly+k.Yearly <= 0 {
		return inputErr("keep at least one snapshot")
	}
	return nil
}

// validRepo checks and tidies a repository's location.
func (m *Manager) validRepo(r *config.Repo) error {
	switch r.Program {
	case "restic":
		r.Program = ""
	case "", "borg":
	default:
		return inputErr("backup program: restic or borg")
	}
	if r.Kind != "ssh" {
		r.User, r.Host, r.Port = "", "", 0
	}
	if r.Kind != "rest" {
		r.URL, r.CACert, r.AppendOnly = "", false, r.AppendOnly && r.Kind == "ssh"
	}
	if r.Program == "borg" && r.Kind != "local" && r.Kind != "ssh" {
		return inputErr("Borg stores in a folder, or on another machine with Borg over SSH: it has no cloud storage of its own")
	}
	switch r.Kind {
	case "ssh":
		if r.Program != "borg" {
			return inputErr("restic reaches another machine through a REST server or an rclone remote (SFTP), not SSH")
		}
		r.Endpoint, r.Bucket, r.Prefix, r.Remote = "", "", "", ""
		r.Host, r.Path, r.Port = strings.TrimSpace(r.Host), strings.TrimSuffix(strings.TrimSpace(r.Path), "/"), cmp.Or(r.Port, 22)
		if !sys.BorgRepo(RepoArg(*r)) {
			return inputErr("the repository's address: ssh://user@host:22/srv/borg/nas, or /./nas or /~/nas for a folder in the user's home (letters, digits, . _ - /)")
		}
		return nil
	case "local":
		r.Path = path.Clean(r.Path)
		r.Endpoint, r.Bucket, r.Prefix = "", "", ""
	case "s3":
		r.Path = ""
		if !strings.HasPrefix(r.Endpoint, "https://") && !strings.HasPrefix(r.Endpoint, "http://") {
			return inputErr("the S3 endpoint: https://host (or http:// on your own network), like https://s3.eu-central-1.amazonaws.com")
		}
	case "b2":
		r.Path, r.Endpoint = "", ""
	case "rclone":
		r.Endpoint, r.Bucket, r.Prefix = "", "", ""
		r.Path = strings.Trim(r.Path, "/")
		if m.RemoteNames != nil && !slices.Contains(m.RemoteNames(context.Background()), r.Remote) {
			return inputErr("there is no remote %q (Storage › Remotes)", r.Remote)
		}
		if r.Path == "" {
			return inputErr("give a folder on %s for the repository, like restic-nas", r.Remote)
		}
	case "rest":
		r.Path, r.Remote, r.Endpoint, r.Bucket, r.Prefix = "", "", "", "", ""
		u, err := url.Parse(strings.TrimSpace(r.URL))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return inputErr("the REST server's address: https://host:port/ and the repository's path, like https://backup.lan:8000/nas/ (http:// on your own network; no user name in it)")
		}
		r.URL = u.Scheme + "://" + u.Host + "/"
		if p := strings.Trim(u.Path, "/"); p != "" {
			r.URL += p + "/"
		}
		if r.CACert && u.Scheme != "https" {
			return inputErr("a certificate is only for https:// servers")
		}
	default:
		return inputErr("repository: local, s3, b2, rclone or rest")
	}
	if !sys.ResticRepo(RepoArg(*r)) {
		return inputErr("%q isn't a repository Packrat can use (check the folder, bucket and prefix: letters, digits, . _ - /)", RepoArg(*r))
	}
	return nil
}

// afterJob is the rclone job a plan runs after, if a plan may.
func afterJob(cfg config.Syncs, name string) (config.RcloneJob, error) {
	if name == "" {
		return config.RcloneJob{}, inputErr("choose the rclone job the plan runs after")
	}
	for _, j := range cfg.Rclone {
		if j.Name == name {
			if why := j.Followable(); why != "" {
				return j, inputErr("the plan can't run after %s: %s", name, why)
			}
			return j, nil
		}
	}
	return config.RcloneJob{}, inputErr("there is no rclone job %s (Sync jobs)", name)
}

// Following lists the enabled plans that run after an rclone job.
func (m *Manager) Following(job string) []string {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range cfg.Restic {
		if p.Enabled && p.Every == "after" && p.After == job {
			out = append(out, p.Name)
		}
	}
	return out
}

func pkr(action string, p config.ResticPlan, stacks string) string {
	s := "pkr " + Command(p.Repo) + " " + action + " " + p.Name
	if len(p.Sources) > 0 {
		s += " --sources " + strings.Join(p.Sources, ",")
	}
	s += stacks + " --repository " + p.Repository
	switch p.Every {
	case "after":
		s += " --after " + p.After
	case "daily":
		s += " --every daily --at " + p.Time
	default:
		s += " --every " + p.Every
	}
	if len(p.Excludes) > 0 {
		s += " --exclude " + strings.Join(p.Excludes, ",")
	}
	if !p.Repo.AppendOnly {
		s += " --keep " + keepArg(p.Keep)
	}
	if p.Test != "" {
		s += " --test " + p.Test
	} else if action == "set" {
		s += " --test off"
	}
	if !p.Enabled {
		s += " --off"
	}
	return s
}

// keepArg is a retention as pkr's --keep takes it.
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

// ParseRepo reads a repository as restic writes it (for pkr).
func ParseRepo(s string) (config.Repo, error) {
	switch {
	case strings.HasPrefix(s, "s3:"):
		rest := strings.TrimPrefix(s, "s3:")
		scheme, hostPath, ok := strings.Cut(rest, "://")
		if !ok {
			return config.Repo{}, fmt.Errorf("--repo: s3:https://host/bucket[/prefix]")
		}
		host, bp, _ := strings.Cut(hostPath, "/")
		bucket, prefix, _ := strings.Cut(bp, "/")
		return config.Repo{Kind: "s3", Endpoint: scheme + "://" + host, Bucket: bucket, Prefix: prefix}, nil
	case strings.HasPrefix(s, "b2:"):
		bucket, prefix, _ := strings.Cut(strings.TrimPrefix(s, "b2:"), ":")
		return config.Repo{Kind: "b2", Bucket: bucket, Prefix: prefix}, nil
	case strings.HasPrefix(s, "rclone:"):
		remote, p, _ := strings.Cut(strings.TrimPrefix(s, "rclone:"), ":")
		return config.Repo{Kind: "rclone", Remote: remote, Path: p}, nil
	case strings.HasPrefix(s, "ssh://"):
		return parseSSH(s)
	case strings.HasPrefix(s, "rest:"):
		return config.Repo{Kind: "rest", URL: strings.TrimPrefix(s, "rest:")}, nil
	case strings.HasPrefix(s, "/"):
		return config.Repo{Kind: "local", Path: s}, nil
	}
	return config.Repo{}, fmt.Errorf("--repo: a folder (/tank/backups/restic), s3:https://host/bucket[/prefix], b2:bucket[:prefix], rclone:REMOTE:PATH or rest:https://HOST:PORT/PATH/")
}

// parseSSH reads ssh://user@host[:port]/path, as Borg writes it.
func parseSSH(s string) (config.Repo, error) {
	at, p, ok := strings.Cut(strings.TrimPrefix(s, "ssh://"), "/")
	user, host, ok2 := strings.Cut(at, "@")
	port := 22
	if h, n, has := strings.Cut(host, ":"); has {
		var err error
		if host = h; true {
			port, err = strconv.Atoi(n)
		}
		ok = ok && err == nil
	}
	if !ok || !ok2 || p == "" {
		return config.Repo{}, fmt.Errorf("--repo: ssh://user@host:22/srv/borg/nas (or /./nas, in the user's home)")
	}
	if !strings.HasPrefix(p, "./") && !strings.HasPrefix(p, "~/") {
		p = "/" + p
	}
	return config.Repo{Kind: "ssh", User: user, Host: host, Port: port, Path: p}, nil
}

// connectTimeout bounds opening or creating a repository.
var connectTimeout = 90 * time.Second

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
	fail := func(msg string) (*Result, error) { res.OK, res.Error = false, msg; return res, nil }
	for _, c := range pl.install {
		res.Log = append(res.Log, "$ "+strings.Join(c, " "))
		if _, err := m.Host.Run(ctx, c[0], c[1:]...); err != nil {
			return fail("installing " + Title(pl.plan.Repo) + ": " + err.Error())
		}
	}
	update := func(b *config.Backups) (bool, error) {
		if !config.SamePlans(b.Restic, pl.read) || !config.SamePlans(b.Repos, pl.repos) {
			return false, config.ErrPlansChanged
		}
		b.Restic = pl.cfg.Restic
		return true, nil
	}
	if pl.syncs == nil {
		err = m.Store.UpdateBackups(update)
	} else {
		err = m.Store.UpdateLinked(func(y config.Syncs, b *config.Backups) (*config.Syncs, bool, error) {
			if !config.SamePlans(y.Rclone, pl.syncs.Rclone) {
				return nil, false, config.ErrJobChanged
			}
			save, err := update(b)
			return nil, save, err
		})
	}
	if err != nil {
		return fail("saving backups.toml: " + err.Error() + " (nothing was saved)")
	}
	res.Log = append(res.Log, "~ /etc/packrat/backups.toml")
	m.Forget(q.Name)
	return res, nil
}

// ---- Runs (jobs) ------------------------------------------------------------

// Slot is a plan's due run.
type Slot struct {
	Name string
	At   time.Time
}

func (m *Manager) plan(name string) (config.ResticPlan, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return config.ResticPlan{}, err
	}
	for _, p := range allPlans(cfg) {
		if p.Name == name {
			return p, nil
		}
	}
	return config.ResticPlan{}, inputErr("there is no backup plan %s", name)
}

// Due lists each enabled, scheduled plan's latest slot in (from, to].
func (m *Manager) Due(from, to time.Time) ([]Slot, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	var out []Slot
	for _, p := range allPlans(cfg) {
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
	return out, nil
}

// CheckDay and CheckAt are when repositories are checked: weekly, on
// Sunday at 05:00 (Phase 13), after the night's backups.
const (
	CheckDay = time.Sunday
	CheckAt  = "05:00"
)

// nextCheck is a repository's next weekly check: one that an enabled plan
// uses, or an enabled copy goes to, and that allows deletes (a check on an append-only server would
// leave its lock behind, blocking the backups; Borg's may remove their own).
func nextCheck(cfg config.Backups, name string, t time.Time) (time.Time, bool) {
	r, ok := cfg.Repo(name)
	used := slices.ContainsFunc(allPlans(cfg), func(p config.ResticPlan) bool { return p.Repository == name && p.Enabled }) ||
		slices.ContainsFunc(cfg.Copies, func(c config.ResticCopy) bool { return c.To == name && c.Enabled })
	if !ok || (r.Repo.AppendOnly && r.Repo.Program == "") || !used {
		return time.Time{}, false
	}
	next := config.NextDaily(t, 5, 0)
	for next.Weekday() != CheckDay {
		next = config.NextDaily(next, 5, 0)
	}
	return next, true
}

// DueChecks lists each repository's check slot in (from, to].
func (m *Manager) DueChecks(from, to time.Time) ([]Slot, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	var out []Slot
	for _, r := range cfg.Repos {
		if t, ok := nextCheck(cfg, r.Name, from); ok && !t.After(to) {
			out = append(out, Slot{Name: r.Name, At: t})
		}
	}
	return out, nil
}

// repoFor is a check's repository: name is a repository, or a plan whose
// repository is checked (pkr restic check PLAN).
func (m *Manager) repoFor(name string) (config.ResticRepo, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return config.ResticRepo{}, err
	}
	if r, ok := cfg.Repo(name); ok {
		return r, nil
	}
	for _, p := range cfg.Restic {
		if p.Name == name {
			if r, ok := cfg.Repo(p.Repository); ok {
				return r, nil
			}
		}
	}
	return config.ResticRepo{}, inputErr("there is no repository or backup plan %s", name)
}

// RepoName is the repository a check of name (a repository or a plan) is for.
func (m *Manager) RepoName(name string) string {
	r, err := m.repoFor(name)
	if err != nil {
		return ""
	}
	return r.Name
}

// PlanRepository is the repository a plan uses ("" for an unknown plan).
func (m *Manager) PlanRepository(name string) string {
	p, err := m.plan(name)
	if err != nil {
		return ""
	}
	return p.Repository
}

// PruneDue reports whether a plan's run, queued now, also prunes its
// repository: once a day, after the last plan that uses it (Phase 13).
// It prunes when the repository wasn't pruned in the last 20 hours and no
// other enabled plan on it runs later today, or when it wasn't pruned in
// 26 hours whatever runs later (so manual plans and plans that run after
// a sync job prune too). Never on an append-only server.
func (m *Manager) PruneDue(name string) bool {
	p, err := m.plan(name)
	if err != nil || p.Repo.AppendOnly {
		return false
	}
	cfg, err := m.Store.Backups()
	if err != nil {
		return false
	}
	return m.pruneDue(cfg, p.Repository)
}

func (m *Manager) pruneDue(cfg config.Backups, repo string) bool {
	now := m.now()
	var since time.Duration = 1 << 62
	if m.LastPruned != nil {
		if t, ok := m.LastPruned(repo); ok {
			since = now.Sub(t)
		}
	}
	if since < 20*time.Hour {
		return false
	}
	if since >= 26*time.Hour {
		return true
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	for _, o := range allPlans(cfg) {
		if o.Repository != repo || !o.Enabled {
			continue
		}
		// a slot that's now is this run's own (or one queued with it)
		if t, ok := Next(o, now.Add(time.Minute)); ok && t.Before(midnight) {
			return false
		}
	}
	return true
}

// Prepare is a run's title and what it does: a backup then forget (the
// runner adds a prune when PruneDue says so), or a check of a repository (name: a repository, or a
// plan whose repository is checked).
func (m *Manager) Prepare(name string, check bool) (string, []string, error) {
	if check {
		return m.PrepareRepo(name, "check")
	}
	p, err := m.plan(name)
	if err != nil {
		return "", nil, err
	}
	prog := of(p.Repo)
	title, cmds := "Backup · "+name, []string{line(prog, m.backupOf(p))}
	if len(p.Stacks) > 0 {
		cmds = stackCommands(p, cmds[0])
	}
	if isSettings(p) {
		title = "Backup · this NAS's settings to " + PlaceName(p.Repository)
		cmds = append([]string{"write machine.json and the compose files on the system disk to " + sys.SettingsStage + " (root only)",
			strings.Join(sys.SambaExport("<user>"), " ") + "   (each of Samba's users, if Samba is installed)"}, cmds...)
		if p.Repo.Kind == "linked" {
			cmds = append([]string{"ask " + p.Repo.System + " whether it still stores this NAS's settings, try the connection, and make the repository there again if its admin removed it"}, cmds...)
		}
	}
	if p.Repo.AppendOnly {
		return title, cmds, nil
	}
	// stale locks are removed before forget (Phase 14, Q31); a prune of the
	// repository follows when it's due, decided after forget
	if c := prog.unlock(planRepo(p)); c != nil {
		cmds = append(cmds, line(prog, c))
	}
	return title, append(cmds, line(prog, m.forgetOf(p))), nil
}

// PrepareRepo is a repository job's title and what it does (Phase 14):
// check (5% of the data), fullcheck (all of it) or unlock (stale locks
// only; not on an append-only server). name is a repository, or a plan
// whose repository it is.
func (m *Manager) PrepareRepo(name, task string) (string, []string, error) {
	r, err := m.repoFor(name)
	if err != nil {
		return "", nil, err
	}
	// a check removes stale locks first (Q31), unless the server refuses deletes
	var first []string
	prog := of(r.Repo)
	unlock := prog.unlock(r)
	if !r.Repo.AppendOnly && unlock != nil {
		first = []string{line(prog, unlock)}
	}
	switch task {
	case "check":
		return "Check repository · " + r.Name, append(first, line(prog, prog.check(r))), nil
	case "fullcheck":
		return "Full check · " + r.Name, append(first, line(prog, prog.checkAll(r))), nil
	case "unlock":
		if unlock == nil {
			return "", nil, inputErr("%s removes the locks this NAS leaves behind by itself. One from another machine: see the guide, Backups › Borg", prog.title())
		}
		if r.Repo.AppendOnly {
			return "", nil, inputErr("%s is on an append-only server, which refuses deletes: remove its locks on the server", r.Name)
		}
		return "Unlock · " + r.Name, first, nil
	}
	return "", nil, inputErr("unknown repository task %q", task)
}

// AppendOnly reports whether a plan's server refuses deletes: its runs
// back up and keep everything (owner, 2026-12-10).
func (m *Manager) AppendOnly(name string) bool {
	p, err := m.plan(name)
	return err == nil && p.Repo.AppendOnly
}

// Revision identifies a plan's settings: a run records it when queued and
// runs its steps only while the plan still has it, so an edit can't send a
// step (or forget) to another repository than the one the run reserved
// (#145). "" when there is no such plan. For a check, RepoRevision.
func (m *Manager) Revision(name string) string {
	p, err := m.plan(name)
	if err != nil {
		return ""
	}
	return planRevision(p)
}

func planRevision(p config.ResticPlan) string {
	// the overview has [] for a plan without excludes, the file nothing:
	// the same settings
	if len(p.Excludes) == 0 {
		p.Excludes = nil
	}
	// what the steps' commands are made of; the schedule doesn't count
	b, _ := json.Marshal(struct {
		Repository string
		Repo       config.Repo
		Sources    []string
		Excludes   []string
		Keep       config.Keep
		Stacks     []config.PlanStack `json:",omitempty"`
	}{p.Repository, p.Repo, p.Sources, p.Excludes, p.Keep, p.Stacks})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// RepoRevision identifies a repository's location ("" for none).
func (m *Manager) RepoRevision(name string) string {
	cfg, err := m.Store.Backups()
	if err != nil {
		return ""
	}
	r, ok := cfg.Repo(name)
	if !ok {
		return ""
	}
	return repoRevision(r)
}

func repoRevision(r config.ResticRepo) string {
	b, _ := json.Marshal(r.Repo)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// Step is the command of a run's step and the credentials file its unit
// loads: backup and forget for a plan (name); prune, check, fullcheck
// and unlock for a repository (name).
func (m *Manager) Step(name, step string) ([]string, string, error) {
	switch step {
	case "backup", "forget":
		p, err := m.plan(name)
		if err != nil {
			return nil, "", err
		}
		if step == "backup" {
			if !isSettings(p) { // the settings are on the system disk, always there
				if err := m.checkSources(p); err != nil {
					return nil, "", err
				}
			}
			return append([]string{of(p.Repo).name()}, m.backupOf(p)...), envFile(p), nil
		}
		return append([]string{of(p.Repo).name()}, m.forgetOf(p)...), envFile(p), nil
	case "prune", "check", "fullcheck", "unlock":
		cfg, err := m.Store.Backups()
		if err != nil {
			return nil, "", err
		}
		r, ok := cfg.Repo(name)
		if !ok {
			return nil, "", inputErr("there is no repository %s", name)
		}
		prog := of(r.Repo)
		cmd := map[string]func(config.ResticRepo) []string{"prune": prog.prune, "check": prog.check, "fullcheck": prog.checkAll, "unlock": prog.unlock}[step](r)
		if cmd == nil {
			return nil, "", nil // a step this program doesn't need
		}
		return append([]string{prog.name()}, cmd...), prog.env(r), nil
	}
	return nil, "", fmt.Errorf("unknown step %q", step)
}

// beforeOf is the plan called name as it is now (JSON; "" when there's
// none), for a review's revision (#258).
func beforeOf(plans []config.ResticPlan, name string) string {
	for _, p := range plans {
		if p.Name == name {
			b, _ := json.Marshal(p)
			return string(b)
		}
	}
	return ""
}
