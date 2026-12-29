package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Backups is backups.toml: Packrat's backup plans. ZFS snapshot plans come
// first (Phase 4); restic plans join them later.
type Backups struct {
	Snapshots []SnapshotPlan `toml:"snapshot"`
	Restic    []ResticPlan   `toml:"restic"`
	// Repos are the restic repositories, set up once and picked by plans
	// (owner, 2026-12-16, Phase 13).
	Repos []ResticRepo `toml:"restic_repo"`
	// Copies copy a repository's snapshots to a second one (Phase 24).
	Copies []ResticCopy `toml:"restic_copy,omitempty"`
	// ResticNote says what the move to repositories did (plans that
	// shared a repository were joined), until it's dismissed.
	ResticNote  string            `toml:"restic_note,omitempty"`
	Replication []ReplicationPlan `toml:"replication"`
	// Settings is the backup of this NAS's own settings (Phase 18, Q50);
	// absent while it's off.
	Settings *SettingsBackup `toml:"settings,omitempty"`
	// Coverage are the owner's marks for the 3-2-1 check (Phase 18 part 4).
	Coverage Coverage `toml:"coverage,omitempty"`
}

// Coverage is what only the owner can know about the copies.
type Coverage struct {
	// NotNeeded: what can be lost, as "share:downloads", "stack:…",
	// "dataset:…" or "volume:…".
	NotNeeded []string `toml:"not_needed,omitempty"`
	// Offsite says which destinations ("repo:…", "host:…", "remote:…") are
	// away from this NAS's building. Absent: cloud storage is.
	Offsite map[string]bool `toml:"offsite,omitempty"`
}

// SettingsBackup sends /etc/packrat, Samba's users and a few more files to
// restic repositories every day (Phase 18 part 1).
type SettingsBackup struct {
	Repositories []string `toml:"repositories" json:"repositories"`
	// Systems: linked systems it goes to as well (Phase 21), each to an
	// encrypted repository there.
	Systems []SettingsSystem `toml:"system,omitempty" json:"systems"`
	Time    string           `toml:"time" json:"time"` // HH:MM
	Keep    Keep             `toml:"keep" json:"keep"`
	// Created is when it was turned on: overdue is counted from it until
	// the first run.
	Created string `toml:"created,omitempty" json:"created,omitempty"` // RFC 3339
	// Since is that time for the places added later (#409), by their names
	// in Places.
	Since map[string]string `toml:"since,omitempty" json:"since,omitempty"`
}

// Started is when this place was added.
func (s SettingsBackup) Started(place string) string {
	if t := s.Since[place]; t != "" {
		return t
	}
	return s.Created
}

// Start sets when each place was added: now, or as before for those that
// were there already (was is nil when it was off).
func (s *SettingsBackup) Start(was *SettingsBackup, now string) {
	s.Created, s.Since = now, nil
	if was == nil {
		return
	}
	had := was.Places()
	if slices.ContainsFunc(s.Places(), func(p string) bool { return slices.Contains(had, p) }) {
		s.Created = was.Created
	}
	for _, p := range s.Places() {
		t := now
		if slices.Contains(had, p) {
			t = was.Started(p)
		}
		if t != s.Created {
			if s.Since == nil {
				s.Since = map[string]string{}
			}
			s.Since[p] = t
		}
	}
}

// SettingsSystem is a linked system that stores the settings backup. How
// its SSH is reached comes from the link; each run brings it up to date.
type SettingsSystem struct {
	Name string `toml:"name" json:"name"`
	User string `toml:"user,omitempty" json:"-"`
	Host string `toml:"host,omitempty" json:"-"`
	Port int    `toml:"port,omitempty" json:"-"`
}

// SystemNames are the linked systems the settings go to.
func (s SettingsBackup) SystemNames() []string {
	out := []string{}
	for _, x := range s.Systems {
		out = append(out, x.Name)
	}
	return out
}

// Places are the names of every repository it goes to, a linked system's
// as sys.LinkedRepo has it (Backups.Repo finds them).
func (s SettingsBackup) Places() []string {
	out := slices.Clone(s.Repositories)
	for _, x := range s.Systems {
		out = append(out, linkedRepo+x.Name)
	}
	return out
}

const linkedRepo = "linked." // sys.LinkedRepo

// SettingsUses reports whether the settings backup goes to this repository.
func (b Backups) SettingsUses(repo string) bool {
	return b.Settings != nil && slices.Contains(b.Settings.Repositories, repo)
}

// ResticRepo is a restic repository: where it is, set up once and shared
// by the plans that pick it (owner, 2026-12-16, Phase 13). Its password,
// keys and certificate are restic-<name>.* in /etc/packrat/secrets, so a
// repository made from a plan keeps that plan's files.
type ResticRepo struct {
	Name    string `toml:"name" json:"name"`
	Repo    Repo   `toml:"repo" json:"repo"`
	Created string `toml:"created,omitempty" json:"created,omitempty"`
}

// Repo finds a repository by name.
func (b Backups) Repo(name string) (ResticRepo, bool) {
	for _, r := range b.Repos {
		if r.Name == name {
			return r, true
		}
	}
	// the settings backup's own, on a linked system
	if s, ok := strings.CutPrefix(name, linkedRepo); ok && b.Settings != nil {
		for _, x := range b.Settings.Systems {
			if x.Name == s {
				return ResticRepo{Name: name, Repo: LinkedRepo(x)}, true
			}
		}
	}
	return ResticRepo{}, false
}

// ResticCopy copies plans' snapshots from the repository they back up to
// (From) to a second one (To) with restic copy, without reading the source
// folders again (Phase 24 part 1). The second repository has its own
// password, and its own Keep for what was copied.
type ResticCopy struct {
	Name string `toml:"name" json:"name"`
	From string `toml:"from" json:"from"`
	To   string `toml:"to" json:"to"`
	// Plans are the ones copied; none: every plan that backs up to From.
	Plans   []string `toml:"plans,omitempty" json:"plans"`
	Every   string   `toml:"every" json:"every"` // after (each backup to From), hourly, daily (at Time), manual
	Time    string   `toml:"time,omitempty" json:"time,omitempty"`
	Enabled bool     `toml:"enabled" json:"enabled"`
	Keep    Keep     `toml:"keep" json:"keep"`
	Created string   `toml:"created,omitempty" json:"created,omitempty"`
}

// CopiedPlans are the plans a copy takes: those it names, or all, that
// back up to its source.
func (b Backups) CopiedPlans(c ResticCopy) []string {
	out := []string{}
	for _, p := range b.Restic {
		if p.Repository == c.From && (len(c.Plans) == 0 || slices.Contains(c.Plans, p.Name)) {
			out = append(out, p.Name)
		}
	}
	return out
}

// ReplicationPlan sends ZFS datasets with zfs send/receive to a dataset on
// another pool here or on another host over SSH (owner, 2026-12-07). Each
// dataset arrives as Target.Dataset/<its last name part>.
type ReplicationPlan struct {
	Name     string   `toml:"name" json:"name"`
	Datasets []string `toml:"datasets" json:"datasets"`
	// Subvolumes: instead of Datasets, Btrfs subvolumes as <pool>/<path>,
	// sent with btrfs send to the folder Target.Path (Phase 24).
	Subvolumes []string `toml:"subvolumes,omitempty" json:"subvolumes,omitempty"`
	// Recursive: with every dataset inside them (zfs send -R).
	Recursive bool       `toml:"recursive" json:"recursive"`
	Target    ReplTarget `toml:"target" json:"target"`
	Every     string     `toml:"every" json:"every"` // manual, hourly, daily (at Time)
	Time      string     `toml:"time,omitempty" json:"time,omitempty"`
	Enabled   bool       `toml:"enabled" json:"enabled"`
	// Keep: how many of the plan's snapshots the target keeps.
	Keep    Keep   `toml:"keep" json:"keep"`
	Created string `toml:"created,omitempty" json:"created,omitempty"`
}

// Btrfs: the plan sends Btrfs subvolumes, not ZFS datasets.
func (p ReplicationPlan) Btrfs() bool { return len(p.Subvolumes) > 0 }

// Sources are the plan's datasets or subvolumes.
func (p ReplicationPlan) Sources() []string {
	if p.Btrfs() {
		return p.Subvolumes
	}
	return p.Datasets
}

// Place is the dataset or folder there.
func (t ReplTarget) Place() string {
	if t.Path != "" {
		return t.Path
	}
	return t.Dataset
}

// ReplTarget is where a replication plan sends its datasets.
type ReplTarget struct {
	Kind    string `toml:"kind" json:"kind"`                     // local, ssh, linked
	Host    string `toml:"host,omitempty" json:"host,omitempty"` // ssh
	Port    int    `toml:"port,omitempty" json:"port,omitempty"` // ssh; 0 is 22
	User    string `toml:"user,omitempty" json:"user,omitempty"` // ssh
	Dataset string `toml:"dataset" json:"dataset"`               // the parent dataset there
	Path    string `toml:"path,omitempty" json:"path,omitempty"` // Btrfs: the folder there, instead of Dataset
	// System: linked, the linked system's name (Phase 20). Its address,
	// account and SSH port come from the link when they're needed.
	System string `toml:"system,omitempty" json:"system,omitempty"`
}

// ResticPlan backs folders up with restic to a repository: a folder,
// S3-compatible storage, Backblaze B2 (owner decisions 2026-12-05), an
// rclone remote (#115) or a REST server (owner, 2026-12-10). The
// repository password and any keys live in /etc/packrat/secrets.
type ResticPlan struct {
	// SourceFS is the filesystem each source folder is on, by folder,
	// recorded by the daemon (#393).
	SourceFS map[string]string `toml:"source_fs,omitempty" json:"-"`
	Name     string            `toml:"name" json:"name"`
	Sources  []string          `toml:"sources" json:"sources"`
	// Stacks: the stacks whose folders and volumes it backs up too (Phase
	// 18 part 3).
	Stacks []PlanStack `toml:"stacks,omitempty" json:"stacks,omitempty"`
	// Repository names the plan's repository (Phase 13). Repo is a copy of
	// that repository's location, filled in when backups.toml is read and
	// never written for a plan that has Repository: change a repository's
	// location in Repos. Plans saved before Phase 13 held their repository
	// here; reading moves it to Repos (migrateRestic).
	Repository string `toml:"repository,omitempty" json:"repository"`
	Repo       Repo   `toml:"repo,omitempty" json:"repo"`
	Every      string `toml:"every" json:"every"` // manual, hourly, daily (at Time), after (After)
	Time       string `toml:"time,omitempty" json:"time,omitempty"`
	// After: with Every "after", the rclone job this plan runs after: once
	// it finishes OK, and skipped when it fails (owner, 2026-12-12, #215).
	After    string   `toml:"after,omitempty" json:"after,omitempty"`
	Enabled  bool     `toml:"enabled" json:"enabled"`
	Excludes []string `toml:"excludes,omitempty" json:"excludes"`
	// Keep: restic forget --keep-last/hourly/daily/weekly/monthly/yearly
	// (Frequent is --keep-last).
	Keep    Keep   `toml:"keep" json:"keep"`
	Created string `toml:"created,omitempty" json:"created,omitempty"`
	// Test: how often a part of the newest snapshot is restored to a
	// scratch folder and checked: "monthly", or "" (off; Phase 24).
	Test string `toml:"test,omitempty" json:"test,omitempty"`
}

// PlanStack is a stack a restic plan backs up. Folders and LeftOut are its
// folders (paths) and Docker volumes (names) as they were reviewed; what the
// stack uses since then is decided as a new plan would (package appdata).
type PlanStack struct {
	Name    string   `toml:"name" json:"name"`
	Folders []string `toml:"folders,omitempty" json:"folders,omitempty"`
	LeftOut []string `toml:"left_out,omitempty" json:"left_out,omitempty"`
	// Stop: the stack is down while its snapshot is taken, or while it's
	// read where there is none. Never set by Packrat itself (Q52).
	Stop bool `toml:"stop,omitempty" json:"stop,omitempty"`
}

// Reads is every folder the plan backs up: its own, and its stacks' (not
// their Docker volumes, which are only known by name here).
func (p ResticPlan) Reads() []string {
	out := slices.Clone(p.Sources)
	for _, s := range p.Stacks {
		for _, f := range s.Folders {
			if strings.HasPrefix(f, "/") && !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out
}

// Repo is where a restic plan stores its backups.
type Repo struct {
	// Program: borg; none is restic (Phase 24 part 4). A repository's is for
	// good: another program can't read it.
	Program  string `toml:"program,omitempty" json:"program,omitempty"`
	Kind     string `toml:"kind" json:"kind"`                             // borg: local, ssh; restic: local, s3, b2, rclone, rest; linked: a linked system's, for the settings backup only
	Path     string `toml:"path,omitempty" json:"path,omitempty"`         // local; rclone: the path on the remote
	Remote   string `toml:"remote,omitempty" json:"remote,omitempty"`     // rclone: the remote (#115)
	Endpoint string `toml:"endpoint,omitempty" json:"endpoint,omitempty"` // s3: https://host[:port]
	Bucket   string `toml:"bucket,omitempty" json:"bucket,omitempty"`     // s3, b2
	Prefix   string `toml:"prefix,omitempty" json:"prefix,omitempty"`     // s3, b2: a folder in the bucket
	// URL: rest, the server and the repository's path on it, like
	// https://backup.lan:8000/nas/ (owner, 2026-12-10).
	URL string `toml:"url,omitempty" json:"url,omitempty"`
	// CACert: rest, the server's certificate is checked against its own
	// (restic-<plan>.cacert in /etc/packrat/secrets), for a self-signed one.
	CACert bool `toml:"cacert,omitempty" json:"cacert,omitempty"`
	// User, Host and Port: ssh, another machine with Borg on it. Path is
	// the folder there, or ./folder or ~/folder from the user's home.
	User string `toml:"user,omitempty" json:"user,omitempty"`
	Host string `toml:"host,omitempty" json:"host,omitempty"`
	Port int    `toml:"port,omitempty" json:"port,omitempty"`
	// AppendOnly: rest and ssh, the server refuses deletes (rest-server
	// --append-only), so runs skip forget --prune and keep everything.
	AppendOnly bool `toml:"append_only,omitempty" json:"append_only,omitempty"`
	// System: linked, and how its SSH is reached. Never saved here.
	System  string         `toml:"-" json:"system,omitempty"`
	Reached SettingsSystem `toml:"-" json:"-"`
}

// LinkedRepo is the settings repository on a linked system. It takes no
// deletes from here: that system's admin removes old copies.
func LinkedRepo(x SettingsSystem) Repo {
	return Repo{Kind: "linked", System: x.Name, AppendOnly: true, Reached: x}
}

// SnapshotPlan takes snapshots of datasets on a schedule and keeps them by
// grandfather-father-son retention (owner decisions 2026-12-05).
type SnapshotPlan struct {
	Name      string   `toml:"name" json:"name"`
	Datasets  []string `toml:"datasets" json:"datasets"`
	Recursive bool     `toml:"recursive" json:"recursive"`
	// Subvolumes: Btrfs subvolumes as <pool>/<path> (Phase 6), snapshotted
	// into <pool>/.snapshots/<path>/.
	Subvolumes []string `toml:"subvolumes,omitempty" json:"subvolumes"`
	// Every: 15min, hourly or daily (at Time, HH:MM).
	Every   string `toml:"every" json:"every"`
	Time    string `toml:"time,omitempty" json:"time,omitempty"`
	Enabled bool   `toml:"enabled" json:"enabled"`
	Keep    Keep   `toml:"keep" json:"keep"`
	// Disabled: other snapshot schedules this plan turned off, put back
	// when the plan is deleted.
	Disabled []DisabledSchedule `toml:"disabled,omitempty" json:"disabled,omitempty"`
	Created  string             `toml:"created,omitempty" json:"created,omitempty"`
}

// Keep is how many snapshots a plan keeps: the newest Frequent of any
// age, and the newest in each of the last Hourly hours, Daily days,
// Weekly ISO weeks, Monthly months and Yearly years.
type Keep struct {
	Frequent int `toml:"frequent,omitempty" json:"frequent"`
	Hourly   int `toml:"hourly,omitempty" json:"hourly"`
	Daily    int `toml:"daily,omitempty" json:"daily"`
	Weekly   int `toml:"weekly,omitempty" json:"weekly"`
	Monthly  int `toml:"monthly,omitempty" json:"monthly"`
	Yearly   int `toml:"yearly,omitempty" json:"yearly"`
}

// Backups loads backups.toml (missing: no plans).
func (s *Store) Backups() (Backups, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readBackups()
}

func (s *Store) readBackups() (Backups, error) {
	c, _, err := s.readBackupsRaw()
	return c, err
}

// readBackupsRaw reads backups.toml, moves plans saved before Phase 13 to
// repositories, and fills in each plan's Repo; migrated reports a move.
func (s *Store) readBackupsRaw() (Backups, bool, error) {
	var c Backups
	if _, err := toml.DecodeFile(s.path("backups.toml"), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Backups{}, false, fmt.Errorf("backups.toml: %w", err)
	}
	migrated := migrateRestic(&c)
	resolveRestic(&c)
	for i := range c.Restic {
		if c.Restic[i].Sources == nil {
			c.Restic[i].Sources = []string{} // a plan of stacks only: a list in the API
		}
	}
	return c, migrated, nil
}

// MigrateRestic saves the move of plans saved before Phase 13 to
// repositories, once, when packratd starts (reading already shows it).
func (s *Store) MigrateRestic() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, migrated, err := s.readBackupsRaw()
	if err != nil || !migrated {
		return false, err
	}
	return true, s.writeBackups(c)
}

// Tool is the repository's backup program, for people.
func (r Repo) Tool() string {
	if r.Program == "borg" {
		return "Borg"
	}
	return "restic"
}

// RepoKey identifies where a repository is: two plans with the same key
// write to the same repository.
func RepoKey(r Repo) string {
	trim := func(s string) string { return strings.Trim(s, "/") }
	p := path.Clean("/" + r.Path)
	if r.Kind == "ssh" { // ./nas is in the user's home, not /nas
		p = r.Path
	}
	return strings.Join([]string{r.Kind, p, r.Remote, strings.TrimSuffix(r.Endpoint, "/"), r.Bucket, trim(r.Prefix), strings.TrimSuffix(r.URL, "/"), r.User, r.Host, fmt.Sprint(r.Port)}, "|")
}

// migrateRestic moves each plan that holds its own repository (saved
// before Phase 13) to a repository named after the plan, so its password
// and keys (restic-<plan>.*) stay where they are. Plans that write to the
// same place share the first one's repository, and its password: both
// were keys to the same repository (owner, 2026-12-16).
func migrateRestic(c *Backups) bool {
	moved := false
	joined := map[string][]string{} // repository → plans joined to it
	var order []string
	for i := range c.Restic {
		p := &c.Restic[i]
		if p.Repository != "" || p.Repo.Kind == "" {
			continue
		}
		key := RepoKey(p.Repo)
		at := slices.IndexFunc(c.Repos, func(r ResticRepo) bool { return RepoKey(r.Repo) == key })
		switch {
		case at >= 0:
			p.Repository = c.Repos[at].Name
			if joined[p.Repository] == nil {
				order = append(order, p.Repository)
			}
			joined[p.Repository] = append(joined[p.Repository], p.Name)
		case slices.ContainsFunc(c.Repos, func(r ResticRepo) bool { return r.Name == p.Name }):
			continue // its name is another repository's: left as it is
		default:
			c.Repos = append(c.Repos, ResticRepo{Name: p.Name, Repo: p.Repo, Created: p.Created})
			p.Repository = p.Name
		}
		p.Repo = Repo{}
		moved = true
	}
	var notes []string
	for _, r := range order {
		notes = append(notes, "the plans "+strings.Join(append([]string{r}, joined[r]...), ", ")+" used the same repository, so they now share "+r+", with the password the plan "+r+" had")
	}
	if len(notes) > 0 && c.ResticNote == "" {
		c.ResticNote = "Packrat now keeps restic repositories on their own: " + strings.Join(notes, "; ") + ". Nothing was changed in the repositories themselves."
	}
	return moved
}

// resolveRestic fills in each plan's Repo from its repository.
func resolveRestic(c *Backups) {
	for i := range c.Restic {
		if r, ok := c.Repo(c.Restic[i].Repository); ok {
			c.Restic[i].Repo = r.Repo
		}
	}
}

// SaveBackups replaces backups.toml. A change to some plans goes through
// UpdateBackups instead, so it keeps what others saved meanwhile.
func (s *Store) SaveBackups(c Backups) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeBackups(c)
}

func (s *Store) writeBackups(c Backups) error {
	// a plan's Repo is its repository's, never saved twice
	c.Restic = slices.Clone(c.Restic)
	for i := range c.Restic {
		if c.Restic[i].Repository != "" {
			c.Restic[i].Repo = Repo{}
		}
		// folders the plan no longer has, or has under another name
		// (a stack's volumes are in there by folder, which isn't in the plan)
		fs := map[string]string{}
		for _, src := range c.Restic[i].Sources {
			if id := c.Restic[i].SourceFS[src]; id != "" {
				fs[src] = id
			}
		}
		if len(c.Restic[i].Stacks) == 0 {
			c.Restic[i].SourceFS = fs
		}
	}
	// a copy whose repository went has nothing to copy, or nowhere to
	c.Copies = slices.DeleteFunc(slices.Clone(c.Copies), func(x ResticCopy) bool {
		_, from := c.Repo(x.From)
		_, to := c.Repo(x.To)
		return !from || !to
	})
	// a repository that went (its pool was destroyed) goes from the settings
	// backup too; without any, it's off
	if c.Settings != nil {
		st := *c.Settings
		st.Repositories = slices.DeleteFunc(slices.Clone(st.Repositories), func(n string) bool { _, ok := c.Repo(n); return !ok })
		if c.Settings = &st; len(st.Repositories)+len(st.Systems) == 0 {
			c.Settings = nil
		}
	}
	return s.write("backups.toml", c, 0o644, "# Packrat's backup plans. Written by packratd; use the UI or pkr snapshot.\n")
}

// UpdateBackups reads backups.toml, lets change edit it, and writes it
// back if change reports a change, all under the store's lock: snapshot,
// restic and replication plans share the file, and an edit to one kind
// must not drop another's saved meanwhile (#169). change must not call
// the store. An error from change writes nothing and is returned.
func (s *Store) UpdateBackups(change func(*Backups) (bool, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.readBackups()
	if err != nil {
		return err
	}
	changed, err := change(&c)
	if err != nil || !changed {
		return err
	}
	if err := s.checkLinked(&c, nil); err != nil { // #285, #292
		return err
	}
	return s.writeBackups(c)
}

// ErrPlansChanged: the plans a change was reviewed against changed
// before it was saved (another edit, or a storage change that updated
// them).
var ErrPlansChanged = errors.New("the plans changed since you reviewed this change; nothing was saved: review it again")

// SamePlans reports whether two lists of plans are the same.
func SamePlans[T any](a, b []T) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}
