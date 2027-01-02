package syncs

// rclone jobs (#115, owner 2026-12-06): copy, sync or bisync between a
// pool folder and an rclone remote, or two remotes, on the sync jobs'
// schedule and job runner.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/mounts"
	"packrat/internal/sys"
)

// DefaultGuard is how many deletions a sync may make before it stops.
const DefaultGuard = 50

// RcloneFlags are the extra flags a job may carry: plain switches that
// change what's compared or copied. Nothing that runs commands, changes
// the config or deletes on its own.
var RcloneFlags = map[string]bool{"--checksum": true, "--fast-list": true, "--size-only": true, "--update": true, "--ignore-existing": true,
	"--track-renames": true, "--create-empty-src-dirs": true, "--no-update-modtime": true, "--ignore-size": true, "--copy-links": true, "--skip-links": true}

var (
	reBW       = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,2})?[KMG]?$`)
	reExclude  = regexp.MustCompile(`^[^\x00-\x1f]{1,200}$`)
	rcloneMode = map[string]bool{"copy": true, "sync": true, "bisync": true}
)

// rcloneEnd checks a job's from or to: a pool folder or remote:path.
func (m *Manager) rcloneEnd(ctx context.Context, s string) (bool, error) {
	if strings.HasPrefix(s, "/") {
		if !sys.ShareDir(s) {
			return false, inputErr("%q isn't a folder in a pool or on a single disk (no spaces, not a system folder)", s)
		}
		return false, nil
	}
	name, p, ok := strings.Cut(s, ":")
	if !ok || !sys.RcloneRemoteName(name) || slices.Contains(strings.Split(p, "/"), "..") {
		return false, inputErr("%q isn't a folder on this NAS or remote:path", s)
	}
	if m.RemoteNames != nil && !slices.Contains(m.RemoteNames(ctx), name) {
		return false, inputErr("there is no remote %s (Storage › Remotes)", name)
	}
	return true, nil
}

func (m *Manager) rcloneJob(name string) (config.RcloneJob, bool) {
	cfg, err := m.Store.Syncs()
	if err != nil {
		return config.RcloneJob{}, false
	}
	for _, j := range cfg.Rclone {
		if j.Name == name {
			return j, true
		}
	}
	return config.RcloneJob{}, false
}

// RcloneArgs is what a run executes (after "rclone").
func RcloneArgs(j config.RcloneJob, first bool) []string {
	a := []string{j.Mode, j.From, j.To}
	if first && j.Mode == "sync" {
		a = append(a, "--dry-run")
	}
	if first && j.Mode == "bisync" {
		a = append(a, "--resync")
	}
	a = append(a, sys.RcloneCopySuffix...)
	if j.Mode == "sync" && !first {
		g := j.Guard
		if g <= 0 {
			g = DefaultGuard
		}
		a = append(a, "--max-delete", strconv.Itoa(g))
	}
	if j.BWLimit != "" {
		a = append(a, "--bwlimit", j.BWLimit)
	}
	t := j.Transfers
	if t <= 0 {
		t = 4
	}
	a = append(a, "--transfers", strconv.Itoa(t))
	for _, e := range j.Excludes {
		a = append(a, "--exclude", e)
	}
	return append(a, j.Flags...)
}

// rcloneFirst: this run is a sync's dry run or a bisync's resync.
func rcloneFirst(j config.RcloneJob) bool {
	return (j.Mode == "sync" && !j.Checked) || (j.Mode == "bisync" && !j.Resynced)
}

// DescribeRclone is a job's schedule line.
func DescribeRclone(j config.RcloneJob) string {
	s := map[string]string{"manual": "Manual", "hourly": "Every hour", "6h": "Every 6 hours", "daily": "Daily " + j.Time}[j.Every]
	s += " · rclone " + j.Mode
	switch {
	case j.Mode == "sync" && !j.Checked:
		s += " · next run is a dry run"
	case j.Mode == "sync":
		g := j.Guard
		if g <= 0 {
			g = DefaultGuard
		}
		s += fmt.Sprintf(" · stops past %d %s", g, map[bool]string{true: "deletion", false: "deletions"}[g == 1])
	case j.Mode == "bisync" && !j.Resynced:
		s += " · first run resyncs"
	}
	return s
}

func rcloneSchedule(j config.RcloneJob) config.RsyncJob {
	return config.RsyncJob{Every: j.Every, Time: j.Time}
}

// planRclone validates a create or set of an rclone job.
func (m *Manager) planRclone(ctx context.Context, q Request, cfg *config.Syncs, pl *Plan) error {
	j := *q.Rclone
	j.Name = strings.TrimSpace(j.Name)
	if !sys.SyncName(j.Name) {
		return inputErr("a sync job's name is letters, digits, '.', '_' and '-'")
	}
	if !rcloneMode[j.Mode] {
		return inputErr("mode: copy, sync or bisync")
	}
	fromRemote, err := m.rcloneEnd(ctx, j.From)
	if err != nil {
		return err
	}
	toRemote, err := m.rcloneEnd(ctx, j.To)
	if err != nil {
		return err
	}
	if !fromRemote && !toRemote {
		return inputErr("one side must be a remote: between two pool folders, use an rsync job")
	}
	for _, p := range pl.backups.Restic {
		if j.OverlapsRepo(p.Repo) {
			return inputErr("the sync folder overlaps the local repository for %s", p.Name)
		}
	}
	if j.From == j.To {
		return inputErr("from and to are the same")
	}
	if j.Every == "" {
		j.Every = "manual"
	}
	switch j.Every {
	case "manual", "hourly", "6h":
		j.Time = ""
	case "daily":
		// strict, as for rsync jobs: Next would run 12:75 at 13:15 (#390)
		if t, err := time.Parse("15:04", j.Time); err != nil || t.Format("15:04") != j.Time {
			return inputErr("daily jobs need a time, like 02:30")
		}
	default:
		return inputErr("every: manual, hourly, 6h or daily")
	}
	if j.BWLimit != "" && !reBW.MatchString(j.BWLimit) {
		return inputErr("bandwidth limit like 20M (bytes a second; K, M or G)")
	}
	if j.Transfers < 0 || j.Transfers > 32 {
		return inputErr("transfers: 1 to 32")
	}
	if j.Guard < 0 || j.Guard > 1000000 {
		return inputErr("the delete guard is a number of files")
	}
	for _, e := range j.Excludes {
		if !reExclude.MatchString(e) {
			return inputErr("exclude %q: one pattern per line, no control characters", e)
		}
	}
	for _, f := range j.Flags {
		if !RcloneFlags[f] {
			return inputErr("flag %s isn't one Packrat allows (%s)", f, strings.Join(sortedKeys(RcloneFlags), " "))
		}
	}
	if j.Excludes == nil {
		j.Excludes = []string{}
	}
	if j.Flags == nil {
		j.Flags = []string{}
	}
	i := slices.IndexFunc(cfg.Rclone, func(x config.RcloneJob) bool { return x.Name == j.Name })
	wasFS := ""
	if i >= 0 && q.Action == "set" && cfg.Rclone[i].Guarded() == j.Guarded() {
		wasFS = cfg.Rclone[i].SourceFS
	}
	if err := m.reviewMirror(ctx, &j, wasFS, pl); err != nil {
		return err
	}
	exists := slices.ContainsFunc(cfg.Rsync, func(x config.RsyncJob) bool { return x.Name == j.Name })
	switch q.Action {
	case "create":
		if i >= 0 || exists {
			return inputErr("there is a sync job called %s already", j.Name)
		}
		j.Created = m.now().UTC().Format(time.RFC3339)
		// a new job always starts with its safe first run, whatever the
		// request says (#255: an API client echoing a saved job sent
		// checked: true and skipped the dry run)
		j.Checked, j.Resynced = false, false
		cfg.Rclone = append(cfg.Rclone, j)
	case "set":
		if i < 0 {
			return inputErr("there is no rclone job %s", j.Name)
		}
		old := cfg.Rclone[i]
		j.Created = old.Created
		// a changed sync or bisync starts over with its safe first run
		same := old.Mode == j.Mode && old.From == j.From && old.To == j.To && (wasFS == "" || wasFS == j.SourceFS)
		j.Checked, j.Resynced = same && old.Checked, same && old.Resynced
		cfg.Rclone[i] = j
		m.planFollowers(q, old, j, pl)
	}
	pl.Commands = append(pl.Commands, "~ /etc/packrat/syncs.toml  ("+q.Action+" "+j.Name+")",
		"# each run: rclone "+strings.Join(RcloneArgs(j, rcloneFirst(j)), " "))
	pl.Pkr = rclonePkr(q.Action, j)
	if slices.ContainsFunc(pl.plans, func(c planChange) bool { return !c.manual }) {
		pl.Pkr += " --backup-new-folder"
	}
	switch j.Mode {
	case "copy":
		pl.Notes = append(pl.Notes, "New and changed files go across. Nothing is ever deleted at "+j.To+".")
	case "sync":
		g := j.Guard
		if g <= 0 {
			g = DefaultGuard
		}
		pl.Warnings = append(pl.Warnings, "Sync makes "+j.To+" match "+j.From+": files gone from "+j.From+" are deleted there.")
		pl.Notes = append(pl.Notes, fmt.Sprintf("The first run is a dry run (rclone --dry-run): it changes nothing and its log lists what would be copied and deleted. Look at it, then run the job again. Every later run stops before deleting more than %d files (--max-delete).", g))
	case "bisync":
		pl.Notes = append(pl.Notes, "Two-way: changes on either side go to the other. The first run (--resync) copies both ways and deletes nothing; a file changed on both sides keeps both copies.")
	}
	return nil
}

// reviewMirror records the filesystem of the folder a sync or bisync
// mirrors from here, so a run never takes an unmounted disk's empty
// folder for the real one and deletes the other copy (#386); and of the
// folder a copy or sync writes to here (#490).
func (m *Manager) reviewMirror(ctx context.Context, j *config.RcloneJob, was string, pl *Plan) error {
	j.SourceFS = ""
	src := j.MirrorSource()
	if src == "" {
		if to := j.Guarded(); to != "" {
			id, warn, err := m.reviewDest(ctx, to, was)
			if err != nil {
				return err
			}
			if j.SourceFS = id; warn != "" {
				pl.Warnings = append(pl.Warnings, warn)
			}
		}
		return nil
	}
	if _, err := m.Host.ModTime(src); err != nil {
		if j.Mode == "bisync" && was == "" {
			return nil // its first run may make the folder; the run after records it
		}
		if j.Mode == "bisync" {
			// not made yet, and its filesystem is there
			if m.nearestMounted(ctx, src, was) {
				j.SourceFS = was
				return nil
			}
		}
		if was != "" {
			j.SourceFS = was
			pl.Warnings = append(pl.Warnings, mounts.Missing(src, was))
			return nil
		}
		return inputErr("%s doesn't exist", src)
	}
	id, warn, err := mounts.Review(ctx, m.Host, src, was)
	if err != nil {
		return inputErr("%v", err)
	}
	if warn != "" {
		pl.Warnings = append(pl.Warnings, warn)
	}
	j.SourceFS = id
	return nil
}

// checkMirror is reviewMirror's check, right before a run: the folder is
// still on the filesystem recorded for it. A job with none (saved before
// this check, or whose folder was renamed) gets it recorded.
func (m *Manager) checkMirror(j config.RcloneJob, first bool) error {
	src := j.Guarded()
	if src == "" {
		return nil
	}
	at := src
	if j.MirrorSource() == "" {
		at = m.nearest(src) // the first run may make the folder
	}
	if first && j.Mode == "bisync" && j.SourceFS == "" {
		if _, err := m.Host.ModTime(src); err != nil {
			return nil // a first bisync only copies, and may make the folder
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id, err := mounts.Check(ctx, m.Host, at, j.SourceFS)
	if err != nil {
		return inputErr("%v. Nothing was synced", err)
	}
	if j.SourceFS != "" {
		return nil
	}
	return m.Store.UpdateSyncs(func(cfg *config.Syncs) (bool, error) {
		for i, x := range cfg.Rclone {
			if x.Name == j.Name && x.SourceFS == "" && x.Guarded() == src {
				cfg.Rclone[i].SourceFS = id
				return true, nil
			}
		}
		return false, nil
	})
}

// nearest is p, or the nearest folder above it that exists.
func (m *Manager) nearest(p string) string {
	return mounts.Nearest(func(d string) bool { _, err := m.Host.ModTime(d); return err == nil }, p)
}

// nearestMounted: the filesystem was holds p, or the folder p will be made in.
func (m *Manager) nearestMounted(ctx context.Context, p, was string) bool {
	_, err := mounts.Check(ctx, m.Host, m.nearest(p), was)
	return err == nil
}

// reviewDest finds the filesystem a run will write to in the folder p
// (#490): what to record, and a warning when that needs a look. was is
// what's recorded now.
func (m *Manager) reviewDest(ctx context.Context, p, was string) (string, string, error) {
	id, warn, err := mounts.Review(ctx, m.Host, m.nearest(p), was)
	if err != nil {
		return "", "", inputErr("%v", err)
	}
	return id, warn, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// rclonePrepare is Prepare for an rclone job.
func rclonePrepare(j config.RcloneJob, at time.Time) (string, []string, map[string]string) {
	first := rcloneFirst(j)
	// the run is bound to what it was planned for: its mode and ends (#118)
	params := map[string]string{"sync": j.Name, "tool": "rclone", "at": at.UTC().Format(time.RFC3339), "mode": j.Mode, "from": j.From, "to": j.To,
		"args": rcloneRunKey(j, first)}
	if first {
		params["first"] = "1"
	}
	title := "Sync · " + j.Name
	if first && j.Mode == "sync" {
		title += " (dry run)"
	}
	return title, []string{"rclone " + strings.Join(RcloneArgs(j, first), " ")}, params
}

// rcloneRunKey sums the exact command a run was queued with.
func rcloneRunKey(j config.RcloneJob, first bool) string {
	sum := sha256.Sum256([]byte(strings.Join(RcloneArgs(j, first), "\x00")))
	return hex.EncodeToString(sum[:8])
}

// rcloneSame: the job would still run exactly what the run was queued
// with: its mode and ends (#118), whether it's the first run (a dry run
// or resync), and every setting in the command: guard, filters,
// bandwidth, transfers, flags (#286). An edit that changes and then
// restores an end still starts the job over with its first run, so a
// run queued before it doesn't match. (A run queued before these checks
// began carries none: it counts as the same.)
func rcloneSame(j config.RcloneJob, params map[string]string) bool {
	if params["mode"] == "" && params["from"] == "" && params["to"] == "" {
		return true
	}
	if params["mode"] != j.Mode || params["from"] != j.From || params["to"] != j.To {
		return false
	}
	first := params["first"] == "1"
	if rcloneFirst(j) != first {
		return false
	}
	return params["args"] == "" || params["args"] == rcloneRunKey(j, first)
}

// rcloneFinished marks a first run done and words the result.
func (m *Manager) rcloneFinished(j config.RcloneJob, params map[string]string) (string, error) {
	if !rcloneSame(j, params) {
		return "", inputErr("%s changed during this run: linked backups were skipped", j.Name)
	}
	res := map[string]string{"copy": "Copied", "sync": "Synced", "bisync": "Synced both ways"}[j.Mode] + " " + j.From + " → " + j.To
	if params["first"] != "1" {
		return res, nil
	}
	// on the jobs as they are when it's written, so an edit saved
	// meanwhile stays (#169)
	if err := m.Store.UpdateSyncs(func(cfg *config.Syncs) (bool, error) {
		changed := false
		for i := range cfg.Rclone {
			// approve only what this run checked: a job edited meanwhile
			// keeps its own first run (#118)
			if cfg.Rclone[i].Name == j.Name && rcloneSame(cfg.Rclone[i], params) {
				cfg.Rclone[i].Checked = cfg.Rclone[i].Checked || j.Mode == "sync"
				cfg.Rclone[i].Resynced = cfg.Rclone[i].Resynced || j.Mode == "bisync"
				changed = true
			}
		}
		return changed, nil
	}); err != nil {
		return res, err
	}
	if j.Mode == "sync" {
		return "Dry run done: nothing changed. The log lists what would be copied and deleted; run the job again to sync for real", nil
	}
	return "First run (resync) done: " + res, nil
}

// planFollowers says what an edit does to the restic plans that run after
// the job (#215): one that can't follow it any more goes back to Manual; a
// new folder is backed up instead of the old one only when asked.
func (m *Manager) planFollowers(q Request, old, j config.RcloneJob, pl *Plan) {
	for _, plan := range pl.backups.Restic {
		if plan.Every != "after" || plan.After != j.Name {
			continue
		}
		p := plan.Name
		if why := j.Followable(); why != "" {
			pl.plans = append(pl.plans, planChange{plan: p, manual: true})
			pl.Warnings = append(pl.Warnings, "The restic plan "+p+" runs after this job, but can't any more ("+why+"): it goes back to Manual.")
			continue
		}
		if path.Clean(old.To) == path.Clean(j.To) || !strings.HasPrefix(old.To, "/") {
			continue
		}
		if !slices.Contains(plan.Sources, path.Clean(old.To)) {
			continue
		}
		if q.BackupNewFolder {
			pl.plans = append(pl.plans, planChange{plan: p, from: path.Clean(old.To), to: path.Clean(j.To)})
			pl.Notes = append(pl.Notes, "The restic plan "+p+" backs up "+j.To+" instead of "+old.To+". Its snapshots of "+old.To+" stay.")
		} else {
			pl.Warnings = append(pl.Warnings, "The restic plan "+p+" runs after this job and still backs up "+old.To+". Tick Back up the new folder instead (pkr: --backup-new-folder) to back up "+j.To+".")
		}
	}
}

// rclonePkr is the pkr command for a reviewed rclone job: every setting
// it saves (#274: the time, on/off, guard, exclusions, bandwidth,
// transfers and flags were left out, so "daily" without --at failed and
// the rest fell back to defaults), shell-quoted.
func rclonePkr(action string, j config.RcloneJob) string {
	q := func(v string) string {
		if v != "" && strings.Trim(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._:@+=,-") == "" {
			return v
		}
		return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
	}
	parts := []string{"pkr sync", action, q(j.Name), "--rclone", j.Mode, "--from", q(j.From), "--to", q(j.To), "--every", j.Every}
	if j.Every == "daily" && j.Time != "" {
		parts = append(parts, "--at", j.Time)
	}
	if j.Enabled {
		parts = append(parts, "--on")
	} else {
		parts = append(parts, "--off")
	}
	// pkr sync set keeps what a flag doesn't name, so for set every
	// setting is named, a cleared one as its reset (0, or ''): following
	// the command gives the job as reviewed (#289)
	set := action == "set"
	if (j.Mode == "sync" && j.Guard > 0) || set {
		parts = append(parts, "--guard", strconv.Itoa(max(j.Guard, 0)))
	}
	if len(j.Excludes) > 0 || set {
		parts = append(parts, "--exclude", q(strings.Join(j.Excludes, ",")))
	}
	if j.BWLimit != "" || set {
		parts = append(parts, "--bwlimit", q(j.BWLimit))
	}
	if j.Transfers > 0 || set {
		parts = append(parts, "--transfers", strconv.Itoa(max(j.Transfers, 0)))
	}
	if len(j.Flags) > 0 || set {
		parts = append(parts, "--flags", q(strings.Join(j.Flags, ",")))
	}
	return strings.Join(parts, " ")
}
