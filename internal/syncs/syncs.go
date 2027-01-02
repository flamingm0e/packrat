// Package syncs runs rsync sync jobs (owner decisions 2026-12-05): push a
// folder to another machine or pull one from it, over SSH with Packrat's
// own key and trusted host keys, or to an rsync daemon. A pull may keep
// versions, rsnapshot style: dated folders hard-linked to the previous
// one with --link-dest, pruned like snapshot plans. Runs are jobs whose
// rsync runs in a transient systemd unit.
package syncs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/mounts"
	"packrat/internal/snapshots"
	"packrat/internal/stale"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Host is what sync jobs need from the system.
type Host interface {
	sys.Runner
	sys.Writer
}

// Manager plans, applies and prepares sync jobs.
type Manager struct {
	Host  Host
	Store *config.Store
	Now   func() time.Time
	// LastRun returns a job's last finished run (from the job history).
	LastRun func(name string) *snapshots.Run
	// RemoteNames lists the rclone remotes (#115), to check rclone jobs.
	RemoteNames func(ctx context.Context) []string
	mu          sync.Mutex
	// shown: each job's versions as the overview lists them (versionsShown)
	shown stale.Cache[[]string]
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// ---- Schedule ---------------------------------------------------------------

// Next is a job's first slot after t (none for manual jobs).
func Next(j config.RsyncJob, t time.Time) (time.Time, bool) {
	switch j.Every {
	case "hourly":
		return config.NextEvery(t, time.Hour), true
	case "6h":
		n := config.NextEvery(t, time.Hour)
		for n.Hour()%6 != 0 {
			n = config.NextEvery(n, time.Hour)
		}
		return n, true
	case "daily":
		var h, mi int
		if _, err := fmt.Sscanf(j.Time, "%d:%d", &h, &mi); err != nil {
			return time.Time{}, false
		}
		return config.NextDaily(t, h, mi), true
	}
	return time.Time{}, false
}

// Describe says when a job runs.
func Describe(j config.RsyncJob) string {
	s := map[string]string{"manual": "Manual", "hourly": "Every hour", "6h": "Every 6 hours", "daily": "Daily " + j.Time}[j.Every]
	if j.Remote.Kind == "ssh" {
		s += " · over SSH"
	} else {
		s += " · rsync daemon"
	}
	if j.Delete && j.Versions == nil {
		s += " · removes what's gone"
	}
	if j.Versions != nil {
		s += " · keeps versions"
	}
	return s
}

// ---- Remotes and rsync arguments --------------------------------------------

func port(r config.Remote) int {
	if r.Port > 0 {
		return r.Port
	}
	if r.Kind == "daemon" {
		return 873
	}
	return 22
}

// RemoteArg is the other machine as rsync writes it. A job with several
// folders there (Paths) has them comma-separated, as pkr takes them.
func RemoteArg(r config.Remote) string {
	if len(r.Paths) > 0 {
		return remoteAt(r, strings.Join(r.Paths, ","))
	}
	return remoteAt(r, r.Path)
}

// remoteAt is the other machine with folder p.
func remoteAt(r config.Remote, p string) string {
	if r.Kind == "daemon" {
		s := "rsync://"
		if r.User != "" {
			s += r.User + "@"
		}
		s += r.Host
		if r.Port > 0 && r.Port != 873 {
			s += ":" + strconv.Itoa(r.Port)
		}
		s += "/" + r.Module
		if p := strings.TrimPrefix(p, "/"); p != "" {
			s += "/" + p
		}
		return s
	}
	return r.User + "@" + r.Host + ":" + p
}

// sources are the folders there a run copies: the one folder's contents,
// or each of several folders into its own folder here.
func sources(r config.Remote) []string {
	if len(r.Paths) == 0 {
		return []string{slash(remoteAt(r, r.Path))}
	}
	out := make([]string, len(r.Paths))
	for i, p := range r.Paths {
		out[i] = remoteAt(r, p)
	}
	return out
}

func slash(s string) string {
	if strings.HasSuffix(s, "/") {
		return s
	}
	return s + "/"
}

func passwordFile(name string) string { return sys.SecretsDir + "/rsync-" + name }

// args builds rsync's arguments: copy the contents of the source folder
// into the destination folder. dst and linkDest replace the local folder
// for a version.
func args(j config.RsyncJob, local string, linkDest ...string) []string {
	a := []string{"-a", "--info=progress2", "--mkpath"} // --mkpath: the destination folder may not exist yet
	if j.Delete {
		a = append(a, "--delete-after")
	}
	for _, l := range linkDest {
		a = append(a, "--link-dest="+l)
	}
	for _, e := range j.Excludes {
		a = append(a, "--exclude="+e)
	}
	if j.Remote.Kind == "ssh" {
		a = append(a, "-e", sys.SSHCommand(port(j.Remote)))
	} else if j.Remote.Password {
		a = append(a, "--password-file="+passwordFile(j.Name))
	}
	if j.Direction == "push" {
		return append(a, slash(local), slash(RemoteArg(j.Remote)))
	}
	return append(append(a, sources(j.Remote)...), slash(local))
}

// From and To describe a job's two sides.
func FromTo(j config.RsyncJob) (string, string) {
	r := RemoteArg(j.Remote)
	if j.Direction == "push" {
		return j.Local, r
	}
	return r, j.Local
}

// ---- Versions ---------------------------------------------------------------

// versionName is a run's version folder: YYYYMMDD-HHMM, with a "b" at
// the end in the hour the autumn clock change repeats, so the second
// 01:00 run has a folder of its own (#378).
func versionName(at time.Time) string { return tz.Stamp(at) }

// versions lists a job's finished version folders, oldest first.
// shownFor is how old a job's list of versions may be before the overview
// reads it again.
const shownFor = 30 * time.Second

// versionsShown is a job's versions for the overview. They are folders on
// the job's disks, which may sleep: a list older than shownFor is still
// returned, and read again behind the request, so the page doesn't wait
// for a disk to wake. A run reads them itself (versions): it must not
// link to a version that is gone.
func (m *Manager) versionsShown(j config.RsyncJob) []string {
	return m.shown.Get(j.Name, m.now(), shownFor, false, func() []string { return m.versions(j) })
}

func (m *Manager) versions(j config.RsyncJob) []string {
	// "/." matches only folders: a file named like a version is never
	// taken for one, and never pruned (#259)
	const stamp = "/[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9]"
	found, _ := m.Host.Glob(j.Local + stamp + "/.")
	again, _ := m.Host.Glob(j.Local + stamp + "b/.") // the repeated hour's
	found = append(found, again...)
	var out []string
	for _, f := range found {
		f = strings.TrimSuffix(f, "/.")
		if sys.VersionDir(f) && !strings.HasSuffix(f, ".incomplete") {
			out = append(out, f)
		}
	}
	// by time: 0100b comes after 0145, not before 0115
	sort.SliceStable(out, func(a, b int) bool {
		ta, tb := versionTime(out[a]), versionTime(out[b])
		if ta.Equal(tb) {
			return out[a] < out[b]
		}
		return ta.Before(tb)
	})
	return out
}

// leftovers are the folders of runs that failed, newest first, without
// the one of this run (#498).
func (m *Manager) leftovers(j config.RsyncJob, current string) []string {
	const stamp = "/[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9]"
	found, _ := m.Host.Glob(j.Local + stamp + ".incomplete/.")
	again, _ := m.Host.Glob(j.Local + stamp + "b.incomplete/.")
	var out []string
	for _, f := range append(found, again...) {
		if f = strings.TrimSuffix(f, "/."); sys.VersionDir(f) && f != current {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return strings.Compare(b, a) })
	return out
}

// links are the folders a run into dst hard-links unchanged files from:
// the newest version, then what failed runs had copied already, so a
// transfer that was cut goes on instead of starting over (#498). Linking
// into a new folder, not copying into the old one: rsync would change the
// attributes of files an older version shares. rsync takes 20 at most.
func (m *Manager) links(j config.RsyncJob, dst, version string) []string {
	var out []string
	if version != "" {
		out = append(out, version)
	}
	out = append(out, m.leftovers(j, dst)...)
	return out[:min(len(out), 20)]
}

// VersionFolders are the folders on the NAS where rsync jobs keep their
// versions: the allowlist removes old versions only inside these
// (sys.SetSyncVersionFolders).
func (m *Manager) VersionFolders() []string {
	c, err := m.Store.Syncs()
	if err != nil {
		return nil
	}
	var out []string
	for _, j := range c.Rsync {
		if j.Versions != nil && j.Local != "" {
			out = append(out, j.Local)
		}
	}
	return out
}

func versionTime(dir string) time.Time {
	return tz.StampTime(path.Base(dir))
}

// ---- Host keys --------------------------------------------------------------

// HostKey is one of a host's SSH keys.
type HostKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"` // SHA256:…, as ssh-keygen -l shows it
	line        string // the known_hosts line
}

func fingerprint(b64 string) string {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

func hostPattern(host string, p int) string {
	if p == 22 {
		return host
	}
	return fmt.Sprintf("[%s]:%d", host, p)
}

// scan asks a host for its keys (ssh-keyscan; reads only).
func (m *Manager) scan(ctx context.Context, host string, p int) ([]HostKey, error) {
	out, err := m.Host.Run(ctx, "ssh-keyscan", "-p", strconv.Itoa(p), "-t", "ed25519,ecdsa,rsa", host)
	var keys []HostKey
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) != 3 || strings.HasPrefix(l, "#") {
			continue
		}
		if fp := fingerprint(f[2]); fp != "" {
			typ := strings.ToUpper(strings.TrimPrefix(f[1], "ssh-"))
			if strings.HasPrefix(f[1], "ecdsa-") {
				typ = "ECDSA"
			}
			keys = append(keys, HostKey{Type: typ, Fingerprint: fp, line: hostPattern(host, p) + " " + f[1] + " " + f[2]})
		}
	}
	// ssh-keyscan answers in any order: a stable one keeps the plan's revision
	rank := map[string]int{"ED25519": 0, "ECDSA": 1, "RSA": 2}
	sort.SliceStable(keys, func(a, b int) bool { return rank[keys[a].Type] < rank[keys[b].Type] })
	if len(keys) == 0 {
		if err == nil {
			err = errors.New("no answer")
		}
		return nil, fmt.Errorf("%s doesn't answer on port %d with an SSH key: %w", host, p, err)
	}
	return keys, nil
}

// trusted returns the fingerprints already trusted for a host.
func (m *Manager) trusted(host string, p int) []string {
	b, _ := m.Host.ReadFile(sys.SyncKnownHosts)
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) == 3 && slices.Contains(strings.Split(f[0], ","), hostPattern(host, p)) {
			out = append(out, fingerprint(f[2]))
		}
	}
	return out
}

// ---- Overview ---------------------------------------------------------------

// Overview is the Sync jobs page.
type Overview struct {
	Jobs []JobView `json:"jobs"`
	// Rclone: rclone jobs (#115).
	Rclone []RcloneView `json:"rclone"`
	// Key: Packrat's SSH key for sync jobs (its public half to add on the
	// other machine), once made.
	Key *Key `json:"key,omitempty"`
	// TimeZone: the NAS's zone; schedules run in it and the page shows
	// times in it (owner 2026-12-09).
	TimeZone string `json:"time_zone"`
}

// Key is the sync key's public half.
type Key struct {
	Public      string `json:"public"`
	Fingerprint string `json:"fingerprint"`
}

// RcloneView is an rclone job with its state.
type RcloneView struct {
	Revision string `json:"revision"`
	config.RcloneJob
	Schedule string         `json:"schedule"`
	Command  string         `json:"command"` // what the next run executes
	Next     *time.Time     `json:"next,omitempty"`
	Last     *snapshots.Run `json:"last,omitempty"`
	// FollowedBy: the restic plans that run after this job (#215).
	FollowedBy []string `json:"followed_by"`
}

// JobView is a job with its state.
type JobView struct {
	// Revision is the job's settings as shown (#381): a manual run sends
	// it, and is refused when the job changed since.
	Revision string `json:"revision"`
	config.RsyncJob
	Schedule string         `json:"schedule"`
	From     string         `json:"from"`
	To       string         `json:"to"`
	Next     *time.Time     `json:"next,omitempty"`
	Last     *snapshots.Run `json:"last,omitempty"`
	KeepText string         `json:"keep_text,omitempty"`
	// VersionList: the newest version folders (names), and how many.
	VersionList  []string `json:"version_list"`
	VersionCount int      `json:"version_count"`
	// Trusted: the host keys Packrat trusts for an SSH job.
	Trusted []string `json:"trusted"`
}

// hasPassword reports whether a daemon password is saved for the job.
func (m *Manager) hasPassword(name string) bool {
	_, err := m.Host.ModTime(passwordFile(name))
	return err == nil
}

func (m *Manager) key() *Key {
	b, err := m.Host.ReadFile(sys.SyncKey + ".pub")
	if err != nil {
		return nil
	}
	pub := strings.TrimSpace(string(b))
	f := strings.Fields(pub)
	k := &Key{Public: pub}
	if len(f) >= 2 {
		k.Fingerprint = fingerprint(f[1])
	}
	return k
}

// Read builds the overview. Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*Overview, error) {
	cfg, err := m.Store.Syncs()
	if err != nil {
		return nil, err
	}
	var b config.Backups
	if len(cfg.Rclone) > 0 {
		b, err = m.Store.Backups()
		if err != nil {
			return nil, err
		}
	}
	ov := &Overview{Jobs: []JobView{}, Rclone: []RcloneView{}, Key: m.key(), TimeZone: tz.Name()}
	for _, j := range cfg.Rclone {
		if j.Excludes == nil {
			j.Excludes = []string{}
		}
		if j.Flags == nil {
			j.Flags = []string{}
		}
		v := RcloneView{RcloneJob: j, Revision: rcloneRunKey(j, rcloneFirst(j)), Schedule: DescribeRclone(j), Command: "rclone " + strings.Join(RcloneArgs(j, rcloneFirst(j)), " "), FollowedBy: followers(b.Restic, j.Name)}
		if t, ok := Next(rcloneSchedule(j), m.now()); ok && j.Enabled {
			v.Next = &t
		}
		if m.LastRun != nil {
			v.Last = m.LastRun(j.Name)
		}
		ov.Rclone = append(ov.Rclone, v)
	}
	for _, j := range cfg.Rsync {
		rev := rsyncShape(j) // as Prepare sees the job, before the lists are filled in for JSON
		if j.Excludes == nil {
			j.Excludes = []string{}
		}
		if j.Remote.Paths == nil {
			j.Remote.Paths = []string{}
		}
		v := JobView{Revision: rev, RsyncJob: j, Schedule: Describe(j), VersionList: []string{}, Trusted: []string{}}
		v.From, v.To = FromTo(j)
		if t, ok := Next(j, m.now()); ok && j.Enabled {
			v.Next = &t
		}
		if j.Versions != nil {
			v.KeepText = snapshots.KeepText(*j.Versions)
			vs := m.versionsShown(j)
			v.VersionCount = len(vs)
			for i := len(vs) - 1; i >= 0 && len(v.VersionList) < 8; i-- {
				v.VersionList = append(v.VersionList, path.Base(vs[i]))
			}
		}
		if j.Remote.Kind == "ssh" {
			v.Trusted = append(v.Trusted, m.trusted(j.Remote.Host, port(j.Remote))...)
		}
		if m.LastRun != nil {
			v.Last = m.LastRun(j.Name)
		}
		ov.Jobs = append(ov.Jobs, v)
	}
	return ov, nil
}

// Test lists the remote folder (rsync --list-only), or each of a pull's
// folders there: checks the address, the key or password and the paths.
// Allowed in read-only mode.
func (m *Manager) Test(ctx context.Context, name string) (string, error) {
	j, err := m.job(name)
	if err != nil {
		return "", err
	}
	a := []string{"--list-only"}
	if j.Remote.Kind == "ssh" {
		a = append(a, "-e", sys.SSHCommand(port(j.Remote)))
	} else if j.Remote.Password {
		a = append(a, "--password-file="+passwordFile(j.Name))
	}
	srcs := sources(j.Remote)
	limit := 40 / len(srcs)
	var all []string
	for _, src := range srcs {
		out, err := m.Host.Run(ctx, "rsync", append(slices.Clone(a), slash(src))...)
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) > limit {
			lines = append(lines[:limit], fmt.Sprintf("… and %d more", len(lines)-limit))
		}
		if len(srcs) > 1 {
			all = append(all, src+":")
		}
		all = append(all, lines...)
		if err != nil {
			return strings.Join(all, "\n"), err
		}
	}
	return strings.Join(all, "\n"), nil
}

// sourceFS binds a deleting push to its backing mount, including the
// subvolume or bind root. Device names can change across reboots.
func (m *Manager) sourceFS(ctx context.Context, local string) (string, error) {
	fs, err := mounts.Of(ctx, m.Host, local)
	if err != nil {
		return "", inputErr("%v", err)
	}
	if fs.System() {
		return "", inputErr("mount the source filesystem for %s before using a deleting push", local)
	}
	if fs.ID == "" {
		return "", inputErr("no stable filesystem identity for %s", local)
	}
	return fs.String(), nil
}

// rsyncShape is what a run is bound to: where it copies, from where, how,
// and what it keeps. Not the schedule, nor the filesystem a pull writes
// to: that is checked, and recorded, as the run starts.
func rsyncShape(j config.RsyncJob) string {
	j.Every, j.Time, j.Enabled, j.Created = "", "", false, ""
	b, _ := json.Marshal(j)
	if j.Direction != "pull" {
		b = append(b, j.SourceFS...)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// rsyncSame: the job is still what a run was planned for. (A run queued
// before this check began carries no shape: it counts as the same.)
func rsyncSame(j config.RsyncJob, params map[string]string) bool {
	return params["shape"] == "" || params["shape"] == rsyncShape(j)
}

// ambiguous: an rsync and an rclone job have this name (possible before
// #254); which one is meant can't be told.
func (m *Manager) ambiguous(name string) bool {
	cfg, err := m.Store.Syncs()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(cfg.Rsync, func(j config.RsyncJob) bool { return j.Name == name }) &&
		slices.ContainsFunc(cfg.Rclone, func(j config.RcloneJob) bool { return j.Name == name })
}

func (m *Manager) job(name string) (config.RsyncJob, error) {
	cfg, err := m.Store.Syncs()
	if err != nil {
		return config.RsyncJob{}, err
	}
	for _, j := range cfg.Rsync {
		if j.Name == name {
			return j, nil
		}
	}
	return config.RsyncJob{}, inputErr("there is no sync job %s", name)
}

// ---- Plan and apply ---------------------------------------------------------

// Request is a change to the sync jobs.
type Request struct {
	Action string `json:"action"` // create, set, delete
	config.RsyncJob
	// Rclone: an rclone job to create or set (#115); delete names either kind.
	Rclone *config.RcloneJob `json:"rclone,omitempty"`
	// Password: a daemon password to save ("" keeps the saved one while
	// remote.password stays on).
	Password string `json:"password,omitempty"`
	// TrustKey: the host key fingerprint the person checked (SSH jobs on
	// a host Packrat doesn't trust yet).
	TrustKey string `json:"trust_key,omitempty"`
	// BackupNewFolder: an rclone job's new folder replaces its old one in
	// the restic plans that run after it (#215).
	BackupNewFolder bool   `json:"backup_new_folder,omitempty"`
	Revision        string `json:"revision,omitempty"`
}

// Plan is what a change will do.
type Plan struct {
	Action   string   `json:"action"`
	Name     string   `json:"name"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	// HostKeys: the host's keys to check, when it isn't trusted yet; apply
	// needs trust_key set to one of their fingerprints.
	HostKeys []HostKey `json:"host_keys,omitempty"`
	Revision string    `json:"revision"`
	cfg      config.Syncs
	backups  *config.Backups
	read     config.Syncs // the jobs as reviewed: this job is saved only over itself (#169)
	ops      []op
	plans    []planChange // restic plans that run after the job (#215)
}

// planChange is what an rclone job's edit or delete does to a restic plan
// that runs after it: back to Manual, or back up the job's new folder.
type planChange struct {
	plan     string
	manual   bool
	from, to string
}

type op struct {
	cmd    []string
	path   string
	data   string
	append bool // add data to the file
	secret bool // don't log data
}

// Result is what Apply did.
type Result struct {
	OK    bool     `json:"ok"`
	Plan  Plan     `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
	Key   *Key     `json:"key,omitempty"` // the sync key, once made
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
	// one name everywhere: the record, the lookups, the revision and the
	// save (#290: " another " was saved as "another" but looked up as
	// typed, so nothing was saved)
	q.Name = strings.TrimSpace(q.Name)
	if q.Rclone != nil {
		rj := *q.Rclone
		rj.Name = strings.TrimSpace(rj.Name)
		q.Rclone = &rj
	}
	cfg, err := m.Store.Syncs()
	if err != nil {
		return nil, err
	}
	// the jobs as they were reviewed go into the revision: an edit or
	// delete saved by someone else after the review changes it, so the
	// stale review saves nothing (#258)
	before := syncBefore(cfg, q)
	read := cfg
	cfg.Rsync = slices.Clone(cfg.Rsync)
	cfg.Rclone = slices.Clone(cfg.Rclone)
	i := slices.IndexFunc(cfg.Rsync, func(j config.RsyncJob) bool { return j.Name == q.Name })
	pl := &Plan{Action: q.Action, Name: q.Name, Commands: []string{}, read: read}
	ri := slices.IndexFunc(cfg.Rclone, func(j config.RcloneJob) bool { return j.Name == q.Name })
	if (q.Rclone != nil && (q.Action == "create" || q.Action == "set")) || (q.Action == "delete" && ri >= 0) {
		b, err := m.Store.Backups()
		if err != nil {
			return nil, err
		}
		pl.backups = &b
	}
	// an rsync and an rclone job with one name (allowed before #254): which
	// one is meant can't be told, so nothing runs or is deleted by that name
	if i >= 0 && ri >= 0 && q.Action == "delete" {
		return nil, inputErr("an rsync job and an rclone job are both called %s: rename one in /etc/packrat/syncs.toml first", q.Name)
	}
	switch {
	case q.Rclone != nil && (q.Action == "create" || q.Action == "set"):
		pl.Name = q.Rclone.Name
		if err := m.planRclone(ctx, q, &cfg, pl); err != nil {
			return nil, err
		}
		q.Action = "rclone-done"
	case q.Action == "delete" && ri >= 0:
		cfg.Rclone = slices.Delete(cfg.Rclone, ri, ri+1)
		pl.Pkr = "pkr sync delete " + q.Name
		pl.Notes = append(pl.Notes, "The copied files stay where they are, on both sides.")
		for _, p := range followers(pl.backups.Restic, q.Name) {
			pl.plans = append(pl.plans, planChange{plan: p, manual: true})
			pl.Notes = append(pl.Notes, "The restic plan "+p+" runs after this job: it goes back to Manual, keeping its snapshots.")
		}
		q.Action = "rclone-done"
	}
	switch q.Action {
	case "rclone-done":
	case "create", "set":
		j := q.RsyncJob
		if q.Action == "create" {
			// rsync and rclone jobs share one set of names: runs and deletes
			// find a job by its name (#254)
			if i >= 0 || ri >= 0 {
				return nil, inputErr("there is already a sync job called %s", q.Name)
			}
			j.Created = m.now().UTC().Format(time.RFC3339)
		} else {
			if i < 0 {
				return nil, inputErr("there is no sync job %s", q.Name)
			}
			j.Created = cfg.Rsync[i].Created
			// remote.password on with no new password keeps the saved one;
			// off stops using it.
		}
		if q.Password != "" {
			j.Remote.Password = true
		}
		if err := m.valid(ctx, &j); err != nil {
			return nil, err
		}
		if j.Direction == "pull" {
			was := ""
			if i >= 0 && cfg.Rsync[i].Local == j.Local {
				was = cfg.Rsync[i].SourceFS
			}
			id, warn, err := m.reviewDest(ctx, j.Local, was)
			if err != nil {
				return nil, err
			}
			if j.SourceFS = id; warn != "" {
				pl.Warnings = append(pl.Warnings, warn)
			}
		} else if j.SourceFS != "" && i >= 0 && cfg.Rsync[i].SourceFS != "" && cfg.Rsync[i].SourceFS != j.SourceFS {
			pl.Warnings = append(pl.Warnings, "The backing filesystem changed. Verify the source before accepting this new mirror source.")
		}
		// a versioned pull keeps its folder to itself: another job writing
		// there would take its versions for links and prune them (#259)
		for _, o := range cfg.Rsync {
			if o.Name == j.Name || (j.Versions == nil && o.Versions == nil) {
				continue
			}
			if strings.HasPrefix(path.Clean(j.Local)+"/", path.Clean(o.Local)+"/") || strings.HasPrefix(path.Clean(o.Local)+"/", path.Clean(j.Local)+"/") {
				return nil, inputErr("the folder overlaps the sync job %s's (%s): a job that keeps versions needs a folder of its own", o.Name, o.Local)
			}
		}
		// a pull must not write over or mirror away a restic repository (#251)
		bk, err := m.Store.Backups()
		if err != nil {
			return nil, err
		}
		for _, p := range bk.Restic {
			if j.OverlapsRepo(p.Repo) {
				return nil, inputErr("the folder overlaps the local repository for the restic plan %s: a pull could write over or delete it", p.Name)
			}
		}
		if err := m.access(ctx, j, q, pl); err != nil {
			return nil, err
		}
		if i >= 0 {
			cfg.Rsync[i] = j
		} else {
			cfg.Rsync = append(cfg.Rsync, j)
		}
		from, to := FromTo(j)
		pl.Notes = append(pl.Notes, fmt.Sprintf("%s: copies %s to %s.", Describe(j), from, to))
		if n := len(j.Remote.Paths); n > 0 {
			bases := make([]string, n)
			for k, p := range j.Remote.Paths {
				bases[k] = path.Base(p)
			}
			in := j.Local
			if j.Versions != nil {
				in = "each version"
			}
			pl.Notes = append(pl.Notes, fmt.Sprintf("Each of the %d folders lands in its own folder in %s: %s.", n, in, strings.Join(bases, ", ")))
		}
		if j.Versions != nil {
			pl.Notes = append(pl.Notes, fmt.Sprintf("Each run makes a dated folder in %s (like %s/%s), hard-linked to the one before, so unchanged files take no space twice. Keeps %s; older versions are removed.",
				j.Local, j.Local, versionName(m.now()), snapshots.KeepText(*j.Versions)))
		} else if j.Delete {
			pl.Warnings = append(pl.Warnings, "Files deleted from "+from+" are deleted from "+to+" too, at the end of each run. A copy that mirrors deletions isn't a backup on its own.")
		}
		// versions already in the folder of a job that no longer keeps
		// them: what becomes of them is said before it happens
		if j.Versions == nil && i >= 0 {
			if vs := m.versions(j); len(vs) > 0 {
				span := path.Base(vs[0])
				if len(vs) > 1 {
					span += " to " + path.Base(vs[len(vs)-1])
				}
				// a pull of one folder copies its contents into the job's
				// folder, so mirroring deletions removes everything else
				// there; a pull of several copies each folder into it, and
				// only mirrors inside those
				if j.Delete && len(j.Remote.Paths) == 0 {
					pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s holds %d versions (%s) that the job no longer keeps: they aren't part of what it copies, so its next run removes them all, as it mirrors deletions. Move what you want to keep out of them first (a snapshot of the dataset keeps them too).", j.Local, len(vs), span))
				} else {
					pl.Notes = append(pl.Notes, fmt.Sprintf("%s holds %d versions (%s) that the job no longer keeps: they stay, and the job never removes them. Remove the ones you don't want by hand.", j.Local, len(vs), span))
				}
			}
		}
		pl.Pkr = pkr(q.Action, j)
	case "delete":
		if i < 0 {
			return nil, inputErr("there is no sync job %s", q.Name)
		}
		cfg.Rsync = slices.Delete(cfg.Rsync, i, i+1)
		pl.Pkr = "pkr sync delete " + q.Name
		pl.Notes = append(pl.Notes, "The copied files (and versions) stay where they are.")
	default:
		return nil, inputErr("unknown action %q (create, set, delete)", q.Action)
	}
	if q.Action != "delete" {
		// every pair of folders that would destroy each other's data, on
		// the jobs and plans together (#288; the store checks again)
		bk := pl.backups
		if bk == nil {
			b, err := m.Store.Backups()
			if err != nil {
				return nil, err
			}
			bk = &b
		}
		if p := config.NewLinkProblem(read, *bk, cfg, *bk); p != nil {
			return nil, inputErr("%s", p.Text)
		}
	}
	pl.cfg = cfg
	for _, o := range pl.ops {
		switch {
		case o.cmd != nil:
			pl.Commands = append(pl.Commands, strings.Join(o.cmd, " "))
		case o.secret:
			pl.Commands = append(pl.Commands, "write the password to "+o.path+" (root only)")
		case o.append:
			pl.Commands = append(pl.Commands, "add the host key to "+o.path)
		}
	}
	h := sha256.New()
	jobs := slices.Clone(cfg.Rsync)
	for k := range jobs {
		h.Write([]byte(jobs[k].SourceFS + "\x00"))
		jobs[k].Created = ""
	}
	rjobs := slices.Clone(cfg.Rclone)
	for k := range rjobs {
		if rjobs[k].Name == pl.Name { // a run may record another job's meanwhile
			h.Write([]byte(rjobs[k].SourceFS + "\x00"))
		}
		rjobs[k].Created = ""
	}
	b, _ := json.Marshal([]any{pl.Action, pl.Name, pl.Commands, pl.Pkr, pl.Notes, pl.Warnings, pl.HostKeys, jobs, rjobs, pl.plansRevision(), before})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

func (m *Manager) valid(ctx context.Context, j *config.RsyncJob) error {
	if !sys.SyncName(j.Name) {
		return inputErr("%q can't be a job name: lowercase letters, digits and -, up to 31", j.Name)
	}
	if j.Direction != "push" && j.Direction != "pull" {
		return inputErr("direction: push or pull")
	}
	j.Local = path.Clean(j.Local)
	if !sys.ShareDir(j.Local) {
		return inputErr("%q: choose a folder in a pool or on a single disk, like /tank/backups/laptop (not a system folder)", j.Local)
	}
	if _, err := m.Host.ModTime(j.Local); err != nil && j.Direction == "push" {
		return inputErr("%s doesn't exist", j.Local)
	}
	j.SourceFS = ""
	if j.Direction == "push" && j.Delete {
		id, err := m.sourceFS(ctx, j.Local)
		if err != nil {
			return err
		}
		j.SourceFS = id
	}
	r := &j.Remote
	if !sys.SyncHost(r.Host) {
		return inputErr("%q isn't a host name or address", r.Host)
	}
	if r.Port < 0 || r.Port > 65535 {
		return inputErr("port: 1 to 65535")
	}
	switch r.Kind {
	case "ssh":
		if !sys.SyncUser(r.User) {
			return inputErr("an SSH job needs the user to sign in as on %s", r.Host)
		}
		if len(r.Paths) == 0 && (r.Path == "" || !sys.SyncPath(r.Path)) {
			return inputErr("the folder on %s: letters, digits and . _ - / ~ + @, no spaces or ..", r.Host)
		}
		r.Module, r.Password = "", false
	case "daemon":
		if r.User != "" && !sys.SyncUser(r.User) {
			return inputErr("%q isn't a user name", r.User)
		}
		if !sys.SyncModule(r.Module) {
			return inputErr("an rsync daemon job needs the module name, like backups")
		}
		r.Path = strings.Trim(r.Path, "/")
		if len(r.Paths) == 0 && !sys.SyncPath(r.Path) {
			return inputErr("the folder inside the module: letters, digits and . _ - / ~ + @, no spaces or ..")
		}
	default:
		return inputErr("remote: ssh or daemon")
	}
	if err := validPaths(j); err != nil {
		return err
	}
	switch j.Every {
	case "manual", "hourly", "6h":
		j.Time = ""
	case "daily":
		if t, err := time.Parse("15:04", j.Time); err != nil || t.Format("15:04") != j.Time {
			return inputErr("daily jobs need a time, like 02:30")
		}
	default:
		return inputErr("every: manual, hourly, 6h or daily")
	}
	for _, e := range j.Excludes {
		if e == "" || len(e) > 200 || strings.ContainsAny(e, "\n\x00") {
			return inputErr("exclude patterns: one line each, up to 200 characters")
		}
	}
	if j.Versions != nil {
		if j.Direction != "pull" {
			return inputErr("versions are kept for pull jobs (copies coming to this NAS)")
		}
		k := *j.Versions
		if k.Frequent+k.Hourly+k.Daily+k.Weekly+k.Monthly+k.Yearly <= 0 {
			return inputErr("keep at least one version")
		}
		j.Delete = true // each version is a full copy of the source as it was
	}
	return nil
}

// validPaths checks a job's several folders there (owner, 2026-12-08): a
// pull only, on one machine, each copied into a folder named after it, so
// no two may share a last name. One folder is the job's path.
func validPaths(j *config.RsyncJob) error {
	r := &j.Remote
	if len(r.Paths) == 1 {
		r.Path, r.Paths = r.Paths[0], nil
		if r.Kind == "daemon" {
			r.Path = strings.Trim(r.Path, "/")
		}
		if (r.Kind == "ssh" && r.Path == "") || !sys.SyncPath(r.Path) {
			return inputErr("the folder on %s: letters, digits and . _ - / ~ + @, no spaces or ..", r.Host)
		}
		return nil
	}
	if len(r.Paths) == 0 {
		r.Paths = nil
		return nil
	}
	if j.Direction != "pull" {
		return inputErr("several folders there are for pull jobs (copies coming to this NAS); a push copies one folder")
	}
	if r.Path != "" {
		return inputErr("give the folders there as paths, not path and paths")
	}
	if len(r.Paths) > 32 {
		return inputErr("up to 32 folders in one job")
	}
	seen := map[string]string{}
	for k, p := range r.Paths {
		if r.Kind == "daemon" {
			p = strings.Trim(p, "/")
		} else if p != "/" {
			p = strings.TrimSuffix(p, "/")
		}
		b := path.Base(p)
		if p == "" || !sys.SyncPath(p) || b == "/" || b == "." || b == "~" || b == ".." {
			return inputErr("%q: each folder there is a named folder: letters, digits and . _ - / ~ + @, no spaces or ..", r.Paths[k])
		}
		if o, dup := seen[b]; dup {
			return inputErr("%s and %s would both be copied to a folder called %s: pull them in separate jobs", o, p, b)
		}
		seen[b] = p
		r.Paths[k] = p
	}
	return nil
}

// access adds what the job needs to reach the other machine: the sync
// key, a trusted host key, or a daemon password.
func (m *Manager) access(ctx context.Context, j config.RsyncJob, q Request, pl *Plan) error {
	if j.Remote.Kind == "daemon" {
		if q.Password != "" {
			if strings.ContainsAny(q.Password, "\n\x00") {
				return inputErr("the password must be one line")
			}
			pl.ops = append(pl.ops, op{path: passwordFile(j.Name), data: q.Password + "\n", secret: true})
		}
		if !j.Remote.Password {
			pl.Notes = append(pl.Notes, "No password: the module must allow this NAS without one.")
		} else if q.Password == "" && !m.hasPassword(j.Name) {
			return inputErr("give the rsync daemon password (or turn the password off)")
		}
		return nil
	}
	if m.key() == nil {
		pl.ops = append(pl.ops, op{cmd: []string{"mkdir", "-p", "-m", "700", sys.KeysDir}},
			op{cmd: []string{"ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "packrat-sync", "-f", sys.SyncKey}})
		pl.Notes = append(pl.Notes, "Packrat makes its SSH key for sync jobs ("+sys.SyncKey+"). Its public half is shown once it exists: add it to ~"+j.Remote.User+"/.ssh/authorized_keys on "+j.Remote.Host+".")
	} else {
		pl.Notes = append(pl.Notes, "Add Packrat's public key to ~"+j.Remote.User+"/.ssh/authorized_keys on "+j.Remote.Host+" if it isn't there yet: "+m.key().Public)
	}
	p := port(j.Remote)
	if len(m.trusted(j.Remote.Host, p)) > 0 {
		return nil
	}
	keys, err := m.scan(ctx, j.Remote.Host, p)
	if err != nil {
		return inputErr("%s", err.Error())
	}
	pl.HostKeys = keys
	k := slices.IndexFunc(keys, func(h HostKey) bool { return h.Fingerprint == q.TrustKey })
	if k < 0 {
		pl.Warnings = append(pl.Warnings, "Packrat doesn't know "+j.Remote.Host+" yet. Check its key fingerprint (on that machine: ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub) and confirm it before saving.")
		return nil
	}
	// Only the key the user checked: another key in the same scan answer may
	// come from someone in between.
	pl.ops = append(pl.ops, op{path: sys.SyncKnownHosts, data: keys[k].line + "\n", append: true})
	return nil
}

func pkr(action string, j config.RsyncJob) string {
	s := "pkr sync " + action + " " + j.Name + " --" + j.Direction + " --local " + j.Local + " --remote " + RemoteArg(j.Remote)
	if j.Remote.Port > 0 && j.Remote.Kind == "ssh" && j.Remote.Port != 22 {
		s += " --port " + strconv.Itoa(j.Remote.Port)
	}
	s += " --every " + j.Every
	if j.Every == "daily" {
		s += " --at " + j.Time
	}
	if j.Delete && j.Versions == nil {
		s += " --delete"
	}
	if len(j.Excludes) > 0 {
		s += " --exclude " + strings.Join(j.Excludes, ",")
	}
	if j.Versions != nil {
		var parts []string
		k := *j.Versions
		for _, x := range []struct {
			n int
			k string
		}{{k.Frequent, "frequent"}, {k.Hourly, "hourly"}, {k.Daily, "daily"}, {k.Weekly, "weekly"}, {k.Monthly, "monthly"}, {k.Yearly, "yearly"}} {
			if x.n > 0 {
				parts = append(parts, fmt.Sprintf("%s=%d", x.k, x.n))
			}
		}
		s += " --keep " + strings.Join(parts, ",")
	}
	if !j.Enabled {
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
	if len(pl.HostKeys) > 0 && !slices.ContainsFunc(pl.HostKeys, func(h HostKey) bool { return h.Fingerprint == q.TrustKey }) {
		return nil, inputErr("confirm %s's host key first (trust_key)", q.Remote.Host)
	}
	res := &Result{Plan: *pl, OK: true, Log: []string{}}
	for _, o := range pl.ops {
		if o.cmd != nil {
			res.Log = append(res.Log, "$ "+strings.Join(o.cmd, " "))
			if _, err := m.Host.Run(ctx, o.cmd[0], o.cmd[1:]...); err != nil {
				res.OK, res.Error = false, err.Error()
				return res, nil
			}
			continue
		}
		data := o.data
		if o.append {
			old, _ := m.Host.ReadFile(o.path)
			data = string(old) + data
		}
		if err := m.Host.WriteFile(o.path, []byte(data)); err != nil {
			res.OK, res.Error = false, "writing "+o.path+": "+err.Error()
			return res, nil
		}
		res.Log = append(res.Log, "~ "+o.path)
	}
	// only this job is written, onto the jobs as they are now, and only
	// if it is still as reviewed: another job saved meanwhile, or a run
	// marking its first run done, stays (#169)
	update := func(y *config.Syncs) (bool, error) {
		r0, c0 := pl.read.Job(pl.Name)
		r1, c1 := y.Job(pl.Name)
		if !config.SamePlans(r0, r1) || !config.SamePlans(c0, c1) {
			return false, config.ErrJobChanged
		}
		*y = y.PutJob(pl.Name, pl.cfg)
		return true, nil
	}
	if pl.backups == nil {
		err = m.Store.UpdateSyncs(update)
	} else {
		err = m.Store.UpdateLinked(func(y config.Syncs, b *config.Backups) (*config.Syncs, bool, error) {
			if !config.SamePlans(b.Restic, pl.backups.Restic) {
				return nil, false, config.ErrPlansChanged
			}
			if _, err := update(&y); err != nil {
				return nil, false, err
			}
			for i := range b.Restic {
				p := &b.Restic[i]
				for _, c := range pl.plans {
					if p.Name != c.plan || p.Every != "after" || p.After != pl.Name {
						continue
					}
					if c.manual {
						p.Every, p.After = "manual", ""
						continue
					}
					if k := slices.Index(p.Sources, c.from); k >= 0 {
						if slices.Contains(p.Sources, c.to) {
							p.Sources = slices.Delete(p.Sources, k, k+1)
						} else {
							p.Sources[k] = c.to
						}
					}
				}
			}
			return &y, len(pl.plans) > 0, nil
		})
	}
	if err != nil {
		res.OK, res.Error = false, "saving sync settings: "+err.Error()
		return res, nil
	}
	res.Log = append(res.Log, "~ /etc/packrat/syncs.toml")
	if len(pl.plans) > 0 {
		res.Log = append(res.Log, "~ /etc/packrat/backups.toml")
	}
	res.Key = m.key()
	return res, nil
}

// followers are the restic plans that run after an rclone job (#215),
// on or off.
func followers(plans []config.ResticPlan, name string) []string {
	out := []string{}
	for _, p := range plans {
		if p.Every == "after" && p.After == name {
			out = append(out, p.Name)
		}
	}
	return out
}

// ---- Runs (the job) ---------------------------------------------------------

// Slot is a job's due run.
type Slot struct {
	Name string
	At   time.Time
}

// Due lists each enabled, scheduled job's latest slot in (from, to].
func (m *Manager) Due(from, to time.Time) ([]Slot, error) {
	cfg, err := m.Store.Syncs()
	if err != nil {
		return nil, err
	}
	var out []Slot
	for _, rj := range cfg.Rclone {
		if !rj.Enabled {
			continue
		}
		var hit time.Time
		for t, ok := Next(rcloneSchedule(rj), from); ok && !t.After(to); t, ok = Next(rcloneSchedule(rj), t) {
			hit = t
		}
		if !hit.IsZero() {
			out = append(out, Slot{Name: rj.Name, At: hit})
		}
	}
	for _, j := range cfg.Rsync {
		if !j.Enabled {
			continue
		}
		var hit time.Time
		for t, ok := Next(j, from); ok && !t.After(to); t, ok = Next(j, t) {
			hit = t
		}
		if !hit.IsZero() {
			out = append(out, Slot{Name: j.Name, At: hit})
		}
	}
	return out, nil
}

// Title is a run's title, as Prepare gives it. It reads the job's settings
// only, never its folders: the list of what runs next asks for it, and a
// disk that sleeps stays asleep.
func (m *Manager) Title(name string) string {
	if rj, ok := m.rcloneJob(name); ok && !m.ambiguous(name) {
		t, _, _ := rclonePrepare(rj, time.Time{})
		return t
	}
	return "Sync · " + name
}

// Prepare works out one run: its title, what it does, and the parameters
// the job keeps (the version folder and the one it links to).
func (m *Manager) Prepare(name string, at time.Time) (string, []string, map[string]string, error) {
	if m.ambiguous(name) {
		return "", nil, nil, inputErr("an rsync job and an rclone job are both called %s: rename one in /etc/packrat/syncs.toml first", name)
	}
	if rj, ok := m.rcloneJob(name); ok {
		t, c, p := rclonePrepare(rj, at)
		return t, c, p, nil
	}
	j, err := m.job(name)
	if err != nil {
		return "", nil, nil, err
	}
	// the run is bound to what it was planned for (#250): an edit while
	// it waits or runs mustn't send it, or its pruning, somewhere else
	params := map[string]string{"sync": name, "at": at.UTC().Format(time.RFC3339), "shape": rsyncShape(j)}
	dst, link := j.Local, ""
	var from []string
	if j.Versions != nil {
		dst = j.Local + "/" + versionName(at) + ".incomplete"
		vs := m.versions(j)
		if len(vs) > 0 {
			link = vs[len(vs)-1]
			if link == strings.TrimSuffix(dst, ".incomplete") {
				return "", nil, nil, inputErr("%s already has a version from this minute: run it again in a minute", name)
			}
		}
		params["version"], params["link"] = dst, link
		from = m.links(j, dst, link)
	}
	title := "Sync · " + name
	cmds := []string{"rsync " + strings.Join(args(j, dst, from...), " ")}
	if j.Versions != nil {
		cmds = append(cmds, "mv -T -- "+dst+" "+strings.TrimSuffix(dst, ".incomplete"),
			"rm -rf --one-file-system -- <the versions no longer kept: "+snapshots.KeepText(*j.Versions)+"; what failed runs left>")
	}
	return title, cmds, params, nil
}

// Command is the rsync command a run executes (in a transient unit).
func (m *Manager) Command(params map[string]string) ([]string, error) {
	if params["tool"] == "rclone" {
		rj, ok := m.rcloneJob(params["sync"])
		if !ok {
			return nil, inputErr("there is no sync job %s", params["sync"])
		}
		if !rcloneSame(rj, params) {
			return nil, inputErr("%s changed after this run was queued (its ends, settings or first-run check): it didn't run; the next run uses the new settings", rj.Name)
		}
		if err := m.checkMirror(rj, params["first"] == "1"); err != nil {
			return nil, err
		}
		return append([]string{"rclone"}, RcloneArgs(rj, params["first"] == "1")...), nil
	}
	j, err := m.job(params["sync"])
	if err != nil {
		return nil, err
	}
	if !rsyncSame(j, params) {
		return nil, inputErr("%s changed after this run was queued: it didn't run; the next run uses the new settings", j.Name)
	}
	if j.Direction == "push" && j.Delete {
		if j.SourceFS == "" {
			return nil, inputErr("review and save %s with the source mounted before running this deleting push", j.Name)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		id, err := m.sourceFS(ctx, j.Local)
		if err != nil {
			return nil, err
		}
		if id != j.SourceFS {
			return nil, inputErr("the filesystem under %s changed or is missing: nothing was synced", j.Local)
		}
	}
	if j.Direction == "pull" {
		if err := m.checkDest(j); err != nil {
			return nil, err
		}
	}
	if dst := params["version"]; dst != "" {
		return append([]string{"rsync"}, args(j, dst, m.links(j, dst, params["link"])...)...), nil
	}
	return append([]string{"rsync"}, args(j, j.Local)...), nil
}

// checkDest checks, right before a pull, that its folder is still on the
// filesystem recorded for it: with a pool that isn't mounted, rsync would
// fill the system disk and report success (#490). A job with none recorded
// (saved before this check, or whose folder was renamed) gets it recorded.
func (m *Manager) checkDest(j config.RsyncJob) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id, err := mounts.Check(ctx, m.Host, m.nearest(j.Local), j.SourceFS)
	if err != nil {
		return inputErr("%v. Nothing was synced", err)
	}
	if j.SourceFS != "" {
		return nil
	}
	return m.Store.UpdateSyncs(func(cfg *config.Syncs) (bool, error) {
		for i, x := range cfg.Rsync {
			if x.Name == j.Name && x.SourceFS == "" && x.Direction == "pull" && x.Local == j.Local {
				cfg.Rsync[i].SourceFS = id
				return true, nil
			}
		}
		return false, nil
	})
}

// Finished runs after rsync succeeded: a new version is renamed into place
// and the versions retention no longer keeps are returned to remove (an
// rm command for a unit, or nil). complete is false when some files
// vanished while copying (exit 24): that version may lack files the older
// ones have, so they all stay until a run copies everything (#387).
func (m *Manager) Finished(ctx context.Context, params map[string]string, complete bool, logf func(string)) ([]string, string, error) {
	defer m.shown.Forget(params["sync"]) // a version was added
	if params["tool"] == "rclone" {
		rj, ok := m.rcloneJob(params["sync"])
		if !ok {
			return nil, "", inputErr("there is no sync job %s", params["sync"])
		}
		res, err := m.rcloneFinished(rj, params)
		return nil, res, err
	}
	j, err := m.job(params["sync"])
	if err != nil {
		return nil, "", err
	}
	from, to := FromTo(j)
	// a version made by this run is finished even if versions were turned
	// off during it (#250); a run queued before shapes keeps the old rule
	if params["version"] == "" || (j.Versions == nil && rsyncSame(j, params)) {
		return nil, "Copied " + from + " to " + to, nil
	}
	done := strings.TrimSuffix(params["version"], ".incomplete")
	logf("$ mv -T -- " + params["version"] + " " + done)
	if _, err := m.Host.Run(ctx, "mv", "-T", "--", params["version"], done); err != nil {
		return nil, "", fmt.Errorf("finishing the version: %w", err)
	}
	if !rsyncSame(j, params) {
		// edited during the run: the version is finished where it was
		// made, and nothing is pruned by the new settings (#250)
		return nil, "Copied to a new version, " + path.Base(done) + "; " + j.Name + " changed during the run, so no old versions were removed", nil
	}
	if !complete {
		return nil, "Copied " + from + " to a new version, " + path.Base(done) + "; old versions were kept", nil
	}
	vs := m.versions(j)
	times := make([]time.Time, len(vs))
	for i, v := range vs {
		times[i] = versionTime(v)
	}
	keep := snapshots.Keeps(times, *j.Versions)
	var gone []string
	for i, v := range vs {
		if !keep[i] && v != done {
			gone = append(gone, v)
		}
	}
	res := "Copied " + from + " to a new version, " + path.Base(done)
	if n := len(gone); n > 0 {
		res += fmt.Sprintf("; removed %d old %s", n, map[bool]string{true: "version", false: "versions"}[n == 1])
	}
	// the new version has all that failed runs had copied
	left := m.leftovers(j, params["version"])
	if n := len(left); n > 0 {
		res += fmt.Sprintf("; removed what %d failed %s left", n, map[bool]string{true: "run", false: "runs"}[n == 1])
	}
	if gone = append(gone, left...); len(gone) == 0 {
		return nil, res, nil
	}
	return append([]string{"rm", "-rf", "--one-file-system", "--"}, gone...), res, nil
}

// ---- SSH access for others (replication) ------------------------------------

// Access is what reaching a host over SSH with Packrat's sync key needs:
// the key made (Cmds) if it doesn't exist yet, and the host's key trusted
// (KnownHost, the known_hosts line to add) once the user confirmed its
// fingerprint. ZFS replication plans use it (owner, 2026-12-07).
type Access struct {
	Cmds      [][]string
	KnownHost string
	HostKeys  []HostKey
	Notes     []string
	Warnings  []string
	// Trusted: the host's key is already in known_hosts, or will be.
	Trusted bool
}

// SSHAccess works out the access to host for a plan; trustKey is the
// fingerprint the user confirmed. It reads only.
func (m *Manager) SSHAccess(ctx context.Context, host string, p int, user, trustKey string) (*Access, error) {
	a := &Access{}
	if k := m.key(); k == nil {
		a.Cmds = [][]string{{"mkdir", "-p", "-m", "700", sys.KeysDir}, {"ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "packrat-sync", "-f", sys.SyncKey}}
		a.Notes = append(a.Notes, "Packrat makes its SSH key ("+sys.SyncKey+"). Its public half is shown once it exists: add it to ~"+user+"/.ssh/authorized_keys on "+host+".")
	} else {
		a.Notes = append(a.Notes, "Add Packrat's public key to ~"+user+"/.ssh/authorized_keys on "+host+" if it isn't there yet: "+k.Public)
	}
	if len(m.trusted(host, p)) > 0 {
		a.Trusted = true
		return a, nil
	}
	keys, err := m.scan(ctx, host, p)
	if err != nil {
		return nil, inputErr("%s", err.Error())
	}
	a.HostKeys = keys
	k := slices.IndexFunc(keys, func(h HostKey) bool { return h.Fingerprint == trustKey })
	if k < 0 {
		a.Warnings = append(a.Warnings, "Packrat doesn't know "+host+" yet. Check its key fingerprint (on that machine: ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub) and confirm it before saving.")
		return a, nil
	}
	// only the key the user checked
	a.KnownHost, a.Trusted = keys[k].line, true
	return a, nil
}

// PublicKey is the sync key's public half ("" until it's made).
func (m *Manager) PublicKey() string {
	if k := m.key(); k != nil {
		return k.Public
	}
	return ""
}

func (pl *Plan) plansRevision() []config.ResticPlan {
	if pl.backups == nil {
		return nil
	}
	return pl.backups.Restic
}

// syncBefore is the rsync and rclone jobs a request names, as they are now
// (JSON), for a review's revision (#258).
func syncBefore(cfg config.Syncs, q Request) string {
	names := []string{q.Name}
	if q.Rclone != nil {
		names = append(names, q.Rclone.Name)
	}
	var out []any
	for _, j := range cfg.Rsync {
		if slices.Contains(names, j.Name) {
			out = append(out, j, j.SourceFS)
		}
	}
	for _, j := range cfg.Rclone {
		if slices.Contains(names, j.Name) {
			out = append(out, j)
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}
