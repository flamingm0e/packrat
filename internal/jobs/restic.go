package jobs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"packrat/internal/appdata"
	"packrat/internal/sys"
)

// Resticker is what restic backup plans need (package restic).
type Resticker interface {
	// Due lists each enabled, scheduled plan's latest slot in (from, to].
	Due(from, to time.Time) ([]SnapshotSlot, error)
	// Prepare is a run's title and what it does (check: a repository check).
	Prepare(name string, check bool) (string, []string, error)
	// Step is a step's command (backup, forget, check) and the
	// credentials file its unit loads.
	Step(name, step string) ([]string, string, error)
	// Forget drops the plan's cached snapshot list.
	Forget(name string)
	// Repository names the plan's repository (as restic -r takes it).
	Repository(name string) string
	// Revision identifies the plan's settings ("" for no such plan).
	Revision(name string) string
	// AppendOnly: the plan's server refuses deletes, so runs skip forget.
	AppendOnly(name string) bool
	// Following lists the enabled plans that run after an rclone job.
	Following(job string) []string
	// Phase 13: repositories shared by plans. DueChecks lists repository
	// checks due in (from, to]; RepoName is the repository a check of name
	// (a repository or a plan) is for; PlanRepository a plan's; RepoRevision
	// identifies a repository's location; PruneDue says whether a plan's
	// run, queued now, also prunes its repository.
	DueChecks(from, to time.Time) ([]SnapshotSlot, error)
	RepoName(name string) string
	PlanRepository(name string) string
	RepoRevision(name string) string
	PruneDue(name string) bool
	// RestoreStep is the restic restore of a selection into a staging
	// folder, and the credentials file its unit loads.
	RestoreStep(repo, id, stage string, paths []string) ([]string, string, error)
	// Phase 14: PrepareRepo is a repository job's title and commands
	// (check, fullcheck, unlock); LockHolders says who holds a
	// repository's locks; RepoAppendOnly: its server refuses deletes, so
	// it can't be unlocked from here.
	PrepareRepo(name, task string) (string, []string, error)
	LockHolders(ctx context.Context, repo string) []string
	RepoAppendOnly(repo string) bool
	// RepoWhere names a repository by its own name (as restic -r takes
	// it): Repository looks for a plan of that name first (#373).
	RepoWhere(repo string) string
	// RepoProgram is a repository's backup program: restic or borg (Phase 24
	// part 4). A step that program doesn't need has no command.
	RepoProgram(repo string) string
	// Stage gathers what the settings backup (settings@<repository>) adds
	// to its folders, and says what for the log; nothing for a plan.
	Stage(ctx context.Context, name string) ([]string, error)
	// Reach is the command of a first step before that (nil: none), when
	// the settings go to a linked system: it gets the way there ready, in a
	// unit, as that can take a while. Reached takes what it said.
	Reach(name string) []string
	Reached(name string, lines []string) error
	// Phase 18 part 3, stacks in a plan: StackStops lists the ones a run
	// stops; Apps works a run out (nil: the plan has no stacks); AppsStep is
	// its restic backup of these paths, and its credentials file.
	StackStops(name string) []string
	Apps(ctx context.Context, name string, job int64) (*appdata.Run, error)
	AppsStep(name string, paths []string) ([]string, string, error)
	// Phase 24 part 1, second copies: DueCopies lists the ones due in (from,
	// to], CopiesAfter the ones that follow a plan's backup; CopyEnds are
	// the repositories one reads and writes, and its plans.
	DueCopies(from, to time.Time) ([]SnapshotSlot, error)
	CopiesAfter(plan string) []string
	PrepareCopy(name string) (string, []string, error)
	CopyRevision(name string) string
	CopyEnds(name string) (from, to string, plans []string)
	CopyPruneDue(name string) bool
	// Test restores of a plan, and the places for one's scratch folder.
	DueTests(from, to time.Time) ([]SnapshotSlot, error)
	PrepareTest(plan string) (string, []string, error)
	TestPlaces(plan string) []string
	// ForgetRepo drops a repository's cached restore points.
	ForgetRepo(repo string)
}

// settingsRun starts the name of the settings backup's runs (package
// restic): settings@<repository>.
const settingsRun = "settings@"

// resticStart starts a plan's backup, or the settings backup.
func (r *Runner) resticStart(ctx context.Context, j *Job) error {
	if apps, err := r.appsStart(ctx, j); apps || err != nil {
		return err
	}
	if cmd := r.Restic.Reach(j.Params["plan"]); cmd != nil {
		if rev := j.Params["rev"]; rev != "" && r.Restic.Revision(j.Params["plan"]) != rev {
			return errPlanChanged
		}
		return r.resticUnit(ctx, j, "reach", cmd, "")
	}
	return r.settingsBackup(ctx, j)
}

// settingsBackup gathers the settings, if that's what the plan is, and
// starts restic.
func (r *Runner) settingsBackup(ctx context.Context, j *Job) error {
	log, err := r.Restic.Stage(ctx, j.Params["plan"])
	if err != nil {
		return err
	}
	for _, l := range log {
		j.logf(r.now(), l)
	}
	return r.resticStep(ctx, j, "backup")
}

// RestoreJob is a restore from a restic snapshot (Phase 13, Q29): the
// paths, the folder each goes into, and the mount point of their pool,
// where the staging folder is.
type RestoreJob struct {
	Repository string
	Snapshot   string
	Paths      []string
	Into       map[string]string
	Mount      string
	Commands   []string
}

// SubmitRestore queues a restore. It reserves the repository (a prune
// can't remove what it's reading) and waits like a backup.
func (r *Runner) SubmitRestore(ctx context.Context, q RestoreJob, user string) (*Job, error) {
	if r.Restic == nil {
		return nil, inputErr("backups aren't available")
	}
	if len(q.Paths) == 0 || q.Mount == "" {
		return nil, inputErr("nothing to restore")
	}
	paths, _ := json.Marshal(q.Paths)
	into, _ := json.Marshal(q.Into)
	disks := []string{}
	if where := r.Restic.RepoWhere(q.Repository); where != "" {
		disks = append(disks, "repository "+where)
	}
	what := path.Base(q.Paths[0])
	if len(q.Paths) > 1 {
		what = fmt.Sprintf("%d items", len(q.Paths))
	}
	j := &Job{Kind: "restic-restore", Task: "restic-restore", Pool: "restic-repo-" + q.Repository, PoolName: q.Repository,
		Title: "Restore · " + what + " from " + q.Repository, Disks: disks, State: Waiting, Progress: -1, Commands: q.Commands,
		Params: map[string]string{"repo": q.Repository, "snapshot": q.Snapshot, "paths": string(paths), "into": string(into), "mount": q.Mount,
			// the location that was reviewed: a restore that waited through
			// an edit of the repository doesn't start on another one (#369)
			"rev": r.Restic.RepoRevision(q.Repository)}}
	r.program(j.Params, q.Repository)
	if user == "local" {
		user = "pkr on the NAS"
	}
	j.By, j.Due = user, r.now()
	j.logf(r.now(), "Asked for by "+user)
	r.mu.Lock()
	err := r.Store.Save(j)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	r.wake()
	return j, nil
}

// program notes the repository's program, unless it's restic.
func (r *Runner) program(params map[string]string, repo string) {
	if p := r.Restic.RepoProgram(repo); p != "restic" {
		params["program"] = p
	}
}

// restoreStart makes the staging folder and runs restic restore into it.
func (r *Runner) restoreStart(ctx context.Context, j *Job) error {
	rs, ok := r.Host.(sys.Restorer)
	if !ok {
		return fmt.Errorf("this host can't place restored files")
	}
	if err := r.restoreSame(j); err != nil {
		return err
	}
	stage := sys.RestoreStage(j.Params["mount"], j.ID)
	if err := rs.PrepareStage(stage); err != nil {
		// not made: whatever is at the path isn't this job's, so it stays
		// (#382); only a folder the job made is removed
		return err
	}
	j.Params["stage"] = stage
	j.logf(r.now(), "Staging folder "+stage+" (root only)")
	if err := r.resticStep(ctx, j, "restore"); err != nil {
		// nothing runs: don't leave the folder on the pool (#370)
		return errors.New(err.Error() + r.restoreClean(j))
	}
	return nil
}

// errRepoChanged: the repository was edited after a restore was queued (#369).
var errRepoChanged = errors.New("the repository changed after this restore was reviewed: review the restore again")

// restoreSame checks that a restore's repository is still where it was
// when the restore was reviewed. Restores saved before that was recorded
// have no revision.
func (r *Runner) restoreSame(j *Job) error {
	if rev := j.Params["rev"]; rev != "" && r.Restic.RepoRevision(j.Params["repo"]) != rev {
		return errRepoChanged
	}
	return nil
}

// restoreClean removes a restore's staging folder, with whatever restic
// downloaded into it, once nothing writes there any more. It returns
// words for the job's result when that fails: the folder stays on the
// pool, taking room, until someone removes it (#370).
func (r *Runner) restoreClean(j *Job) string {
	stage := j.Params["stage"]
	rs, _ := r.Host.(sys.Restorer)
	if stage == "" || rs == nil {
		return ""
	}
	if err := rs.RemoveStage(stage); err != nil {
		j.logf(r.now(), "Couldn't remove "+stage+": "+err.Error())
		return "; the staging folder " + stage + " couldn't be removed (" + err.Error() + "): remove it by hand"
	}
	delete(j.Params, "stage")
	return ""
}

// restorePlace moves what restic restored into place, then removes the
// staging folder.
func (r *Runner) restorePlace(j *Job, status int) {
	now := r.now()
	rs, _ := r.Host.(sys.Restorer)
	stage := j.Params["stage"]
	if status != 0 && !warnedOnly(j, status) {
		j.finish(now, Failed, "error", fmt.Sprintf("%s failed (exit %d)%s", stepName(j, "restore"), status, resticExit(j, status))+r.restoreClean(j))
		return
	}
	if l, ok := r.Host.(interface{ RelabelStage(string) error }); ok && borgJob(j) {
		if err := l.RelabelStage(stage); err != nil {
			j.logf(r.now(), "Couldn't set the SELinux labels: "+err.Error())
		}
	}
	var paths []string
	into := map[string]string{}
	_ = json.Unmarshal([]byte(j.Params["paths"]), &paths)
	_ = json.Unmarshal([]byte(j.Params["into"]), &into)
	var done, renamed, failed []string
	for _, p := range paths {
		to, err := rs.MoveRestored(stage+p, into[p])
		if err != nil {
			failed = append(failed, p+" ("+err.Error()+")")
			j.logf(r.now(), "Couldn't move "+p+" into "+into[p]+": "+err.Error())
			continue
		}
		j.logf(r.now(), "~ "+p+" → "+to)
		done = append(done, to)
		if path.Base(to) != path.Base(p) {
			renamed = append(renamed, path.Base(to))
		}
	}
	res := fmt.Sprintf("Restored %d of %d", len(done), len(paths))
	if len(paths) == 1 && len(done) == 1 {
		res = "Restored " + done[0]
	} else if len(done) > 0 {
		res += " into " + path.Dir(done[0])
	}
	if len(renamed) > 0 {
		res += "; a name was taken, so: " + strings.Join(renamed, ", ")
	}
	left := r.restoreClean(j)
	switch {
	case len(done) == 0:
		// nothing reached its folder: a failure, so a script waiting on
		// the job (pkr … --wait) doesn't take it for a restore (#372)
		j.finish(now, Failed, "error", "Nothing was restored: "+strings.Join(failed, ", ")+left)
	case len(failed) > 0:
		j.finish(now, Done, "warn", res+"; not restored: "+strings.Join(failed, ", ")+left)
	case left != "" || status != 0:
		if status != 0 {
			res += "; " + programName(j) + " had warnings, see the log"
		}
		j.finish(now, Done, "warn", res+left)
	default:
		j.finish(now, Done, "ok", res)
	}
}

// errPlanChanged: the plan was edited after its run was queued (#145).
var errPlanChanged = errors.New("the plan changed after this run was queued: run it again to use the new settings")

// newResticJob is a backup run (backup, forget, and a prune of the
// repository once a day) or a repository check (name: a repository, or a
// plan whose repository is checked). It reserves no real disk but its
// repository, so runs that share one wait for each other instead of
// failing on restic's lock (#67): plans sharing a repository run one at a
// time (Phase 13). A plan's Pool is "restic-<plan>", a check's
// "restic-repo-<repository>".
func (r *Runner) newResticJob(name string, check bool) (*Job, error) {
	if check {
		return r.newRepoJob(name, "check")
	}
	rev := r.Restic.Revision(name) // before the commands, as newReplJob
	title, cmds, err := r.Restic.Prepare(name, false)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInput, strings.TrimPrefix(err.Error(), "invalid request: "))
	}
	disks := []string{}
	if where := r.Restic.Repository(name); where != "" {
		disks = append(disks, "repository "+where)
	}
	params := map[string]string{"plan": name, "repo": r.Restic.PlanRepository(name), "rev": rev}
	if r.Restic.AppendOnly(name) {
		params["append_only"] = "1"
	}
	r.program(params, params["repo"])
	for _, s := range r.Restic.StackStops(name) {
		disks = append(disks, StackLock(s))
	}
	shown := name
	if strings.HasPrefix(name, settingsRun) {
		// one at a time: they share the folder it's gathered in
		shown, disks = "settings", append(disks, "this NAS's settings")
	}
	r.copies("restic-"+name, params)
	return &Job{Revision: rev, Kind: "restic", Task: "restic", Pool: "restic-" + name, PoolName: shown, Title: title, Disks: disks,
		State: Waiting, Progress: -1, Commands: cmds, Params: params}, nil
}

// newRepoJob is a job on a repository (name: a repository, or a plan
// whose repository it is): a check (task check, or fullcheck: all the
// data, Phase 14) or an unlock (Phase 14). Kind restic-check or
// restic-unlock; it reserves the repository, so it takes its turn with the
// runs of the plans that use it.
func (r *Runner) newRepoJob(name, task string) (*Job, error) {
	repo := r.Restic.RepoName(name)
	rev := r.Restic.RepoRevision(repo) // before the commands, as newReplJob
	title, cmds, err := r.Restic.PrepareRepo(name, task)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInput, strings.TrimPrefix(err.Error(), "invalid request: "))
	}
	disks := []string{}
	if where := r.Restic.RepoWhere(repo); where != "" {
		disks = append(disks, "repository "+where)
	}
	kind, params := "restic-check", map[string]string{"repo": repo, "rev": rev}
	r.program(params, repo)
	switch task {
	case "fullcheck":
		params["full"] = "1"
	case "unlock":
		kind = "restic-unlock"
	}
	return &Job{Revision: rev, Kind: kind, Task: kind, Pool: "restic-repo-" + repo, PoolName: repo, Title: title, Disks: disks,
		State: Waiting, Progress: -1, Commands: cmds, Params: params}, nil
}

// repoStart starts a repository job: an unlock, or a check, which first
// removes stale locks (Phase 14, Q31) unless the server is append-only.
func (r *Runner) repoStart(ctx context.Context, j *Job) error {
	check := "check"
	if j.Params["full"] == "1" {
		check = "fullcheck"
	}
	switch {
	case j.Kind == "restic-unlock":
		return r.resticStep(ctx, j, "unlock")
	case j.Params["repo"] != "" && !r.Restic.RepoAppendOnly(j.Params["repo"]):
		j.Params["next"] = check
		return r.resticStep(ctx, j, "unlock")
	}
	return r.resticStep(ctx, j, check)
}

// followUp runs the restic plans that follow a finished rclone job (owner,
// 2026-12-12, #215): each is queued once the job finished OK, or recorded
// as skipped, with the reason, when it failed, was canceled or was only a
// dry run, so a snapshot never holds a half-copied folder. A skipped run
// sends no alert of its own: the job's failure already did.
func (r *Runner) followUp(j *Job) {
	r.copyAfter(j)
	if r.Restic == nil || j.Kind != "rsync" || j.Params["tool"] != "rclone" || j.Active() {
		return
	}
	plans := r.Restic.Following(j.PoolName)
	if len(plans) == 0 {
		return
	}
	why := ""
	switch {
	case j.State == Canceled:
		why = j.PoolName + " was canceled"
	case j.State != Done || j.Outcome == "error":
		why = j.PoolName + " failed"
		if j.Result != "" {
			why += " (" + j.Result + ")"
		}
	case j.Params["first"] == "1" && j.Params["mode"] == "sync":
		why = j.PoolName + "'s run was a dry run: nothing was copied"
	case r.Managing == nil || !r.Managing():
		why = "read-only mode"
	}
	for _, name := range plans {
		slot := fmt.Sprintf("restic-%s/after-%d", name, j.ID)
		if has, _ := r.Store.HasSlot(slot); has {
			continue
		}
		nj, err := r.newResticJob(name, false)
		if err != nil {
			slog.Warn("jobs: cannot queue", "restic plan", name, "after", j.PoolName, "err", err)
			continue
		}
		now := r.now()
		nj.Params["after"] = j.PoolName
		nj.Slot, nj.Due, nj.By = slot, now, "after "+j.PoolName
		if why != "" {
			nj.finish(now, Canceled, "warn", "Skipped: "+why)
		} else {
			nj.logf(now, fmt.Sprintf("Queued: %s finished (job %d)", j.PoolName, j.ID))
		}
		if err := r.Store.Save(nj); err != nil {
			slog.Warn("jobs: cannot queue", "restic plan", name, "err", err)
		}
	}
}

var resticLabel = map[string]string{"reach": "Reaching the linked system", "backup": "Backing up", "forget": "Removing old snapshots", "prune": "Pruning the repository", "check": "Checking the repository", "fullcheck": "Checking the repository (all the data)", "unlock": "Removing stale locks", "restore": "Restoring", "secondcopy": "Copying snapshots", "testrestore": "Testing a restore"}

// unlocked is restic unlock's report of what it removed.
var unlocked = regexp.MustCompile(`successfully removed (\d+) locks?`)

func (r *Runner) resticStep(ctx context.Context, j *Job, step string) error {
	if ownRun(j) {
		return r.ownRunStep(ctx, j)
	}
	// Each step's command comes from the plan as it is now: run it only
	// while that's the plan the job was queued (and reserved) for (#145).
	// Jobs saved before revisions were recorded have none.
	if step == "restore" {
		if err := r.restoreSame(j); err != nil {
			return err
		}
		var paths []string
		_ = json.Unmarshal([]byte(j.Params["paths"]), &paths)
		cmd, env, err := r.Restic.RestoreStep(j.Params["repo"], j.Params["snapshot"], j.Params["stage"], paths)
		if err != nil {
			return err
		}
		return r.resticUnit(ctx, j, step, cmd, env)
	}
	// A repository job's repository, or a plan's settings (#145).
	name, now := j.Params["plan"], ""
	switch step {
	case "check", "fullcheck", "prune", "unlock":
		name = j.Params["repo"]
	}
	if j.Kind == "restic" {
		now = r.Restic.Revision(j.Params["plan"])
	} else {
		now = r.Restic.RepoRevision(name)
	}
	if rev := j.Params["rev"]; rev != "" && now != rev {
		if j.Kind == "restic" && (step == "forget" || step == "prune" || step == "unlock") {
			// the backup is done; only its retention is unsafe now
			j.finish(r.now(), Done, "warn", j.Params["result"]+"; old snapshots weren't removed: the plan changed during the backup")
			return nil
		}
		return errPlanChanged
	}
	if name == "" && step == "check" {
		name = j.Params["plan"] // a check queued before Phase 13 named the plan
	}
	if run := appsOf(j); run != nil && step == "backup" {
		cmd, env, err := r.Restic.AppsStep(name, run.Paths)
		if err != nil {
			return err
		}
		// ZFS mounts a snapshot when something first looks into it: from
		// here, as systemd can't use a folder in one that isn't yet
		for _, b := range run.Binds {
			src, dir, _ := strings.Cut(b, ":")
			r.Host.ModTime(src + "/.") //nolint:errcheck // a file: the next line tells
			if _, err := r.Host.ModTime(src); err != nil {
				return fmt.Errorf("%s isn't in its snapshot: %w", dir, err)
			}
		}
		return r.resticUnit(ctx, j, step, cmd, env, run.Binds...)
	}
	cmd, env, err := r.Restic.Step(name, step)
	if err != nil {
		return err
	}
	if cmd == nil && step == "unlock" && j.Params["next"] != "" {
		return r.resticStep(ctx, j, j.Params["next"]) // this program removes its stale locks itself
	}
	return r.resticUnit(ctx, j, step, cmd, env)
}

// resticUnit runs a restic step in the job's unit. binds are the snapshots it
// reads in the place of their folders.
func (r *Runner) resticUnit(ctx context.Context, j *Job, step string, cmd []string, env string, binds ...string) error {
	j.Step = step
	j.Unit = sys.JobUnit(j.ID, step)
	j.Progress, j.ProgressText = -1, cmp.Or(resticLabel[step], j.ProgressText)
	for _, b := range binds {
		if src, dir, _ := strings.Cut(b, ":"); src != dir {
			j.logf(r.now(), dir+" is read from "+src)
		}
	}
	j.logf(r.now(), "$ "+strings.Join(cmd, " ")+"   (unit "+j.Unit+")")
	j.Launching = j.Unit
	if r.Store != nil {
		if err := r.Store.Save(j); err != nil {
			return err
		}
	}
	desc := fmt.Sprintf("Packrat job %d: %s · %s", j.ID, step, j.PoolName)
	args := sys.JobUnitArgsBinds(j.Unit, desc, env, binds, cmd)
	if step == "restore" && borgJob(j) { // it writes where it runs
		args = sys.JobUnitArgsIn(j.Unit, desc, env, j.Params["stage"], cmd)
	}
	_, err := r.Host.Run(ctx, "systemd-run", args...)
	if err != nil {
		if r.followable(ctx, j.Unit) {
			j.logf(r.now(), j.Unit+" is already running: following it")
			err = nil
		}
	}
	j.Launching = ""
	return err
}

// resticMsg is a line of restic backup --json.
type resticMsg struct {
	Type        string  `json:"message_type"`
	Percent     float64 `json:"percent_done"`
	SecondsLeft int     `json:"seconds_remaining"`
	FilesNew    int64   `json:"files_new"`
	FilesChg    int64   `json:"files_changed"`
	DataAdded   int64   `json:"data_added"`
	Snapshot    string  `json:"snapshot_id"`
	Error       *struct {
		Message string `json:"message"`
	} `json:"error"`
	Item   string `json:"item"`
	Action string `json:"action"` // verbose_status: new, modified, unchanged
}

func filesText(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// changedText names the files a settings backup found changed.
func changedText(files []string) string {
	switch n := len(files); {
	case n == 0:
		return "nothing changed"
	case n <= 3:
		return filesText(n) + " changed (" + strings.Join(files, ", ") + ")"
	default:
		return filesText(n) + " changed (" + strings.Join(files[:3], ", ") + fmt.Sprintf(" and %d more)", n-3)
	}
}

func size(n int64) string {
	f, u := float64(n), "B"
	for _, x := range []string{"KiB", "MiB", "GiB", "TiB"} {
		if f < 1024 {
			break
		}
		f, u = f/1024, x
	}
	if u == "B" {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, u)
}

// readRestic reads the lines of a restic step.
func readRestic(j *Job, lines []string) backupOutput {
	var o backupOutput
	for _, l := range lines {
		var m resticMsg
		if strings.HasPrefix(l, "{") && json.Unmarshal([]byte(l), &m) == nil {
			switch m.Type {
			case "status":
				o.last = &m
				continue
			case "summary":
				o.summary = &m
				continue
			case "verbose_status": // only the settings backup asks for these
				if (m.Action == "new" || m.Action == "modified") && !strings.HasSuffix(m.Item, "/") {
					o.changed = append(o.changed, path.Base(m.Item))
				}
				continue
			case "error":
				if m.Error != nil {
					o.kept = append(o.kept, "error: "+m.Item+": "+m.Error.Message)
				}
				continue
			}
		}
		if j.Step != "reach" || !strings.HasPrefix(l, "Reached [") { // that one is for Reached
			o.kept = append(o.kept, l)
		}
	}
	return o
}

func (r *Runner) resticPoll(ctx context.Context, j *Job) error {
	if ownRun(j) {
		return r.ownRunPoll(ctx, j)
	}
	if appsOf(j) != nil && (j.Unit == "" || appsStep(j.Step)) {
		return r.appsPoll(ctx, j)
	}
	running, status, err := r.unitState(ctx, j.Unit)
	if err != nil {
		return err
	}
	lines := r.unitOutput(ctx, j.Unit, false)
	out := readRestic(j, lines)
	if borgJob(j) {
		out = readBorg(lines)
		if delete(j.Params, "why"); out.why != "" {
			j.Params["why"] = out.why
		}
	}
	last, kept := out.last, out.kept
	if running {
		if last != nil {
			j.Progress = last.Percent * 100
			j.ProgressText = fmt.Sprintf("%s · %.0f%%", resticLabel[j.Step], last.Percent*100)
			j.ETA = ""
			if last.SecondsLeft > 0 {
				j.ETA = fmt.Sprintf("about %s left", minutes((last.SecondsLeft+59)/60))
			}
		}
		return nil
	}
	now := r.now()
	if len(kept) > 120 {
		kept = append([]string{fmt.Sprintf("… (%d lines before)", len(kept)-120)}, kept[len(kept)-120:]...)
	}
	for _, l := range kept {
		j.Log = append(j.Log, "          "+l)
	}
	unit := j.Unit
	r.Host.Run(ctx, "systemctl", "stop", unit)         //nolint:errcheck
	r.Host.Run(ctx, "systemctl", "reset-failed", unit) //nolint:errcheck
	j.Unit, j.ETA = "", ""
	if j.State == Canceled {
		return nil
	}
	if j.Step == "restore" {
		r.restorePlace(j, status)
		return nil
	}
	defer r.Restic.Forget(j.Params["plan"])
	switch j.Step {
	case "reach":
		if status != 0 {
			why := "its first step was cut short, as after a restart of the NAS"
			if len(kept) > 0 && status != -1 {
				why = strings.TrimSuffix(strings.TrimSpace(kept[len(kept)-1]), ".")
			}
			j.finish(now, Failed, "error", "Not backed up: "+why)
			return nil
		}
		if r.Managing != nil && !r.Managing() {
			j.finish(now, Canceled, "warn", "Stopped before the backup: Packrat was switched to read-only mode")
			return nil
		}
		err := r.Restic.Reached(j.Params["plan"], lines)
		if err == nil {
			err = r.settingsBackup(ctx, j)
		}
		if err != nil {
			j.Unit = ""
			j.finish(r.now(), Failed, "error", "Couldn't start the backup: "+err.Error())
		}
		return nil
	case "backup":
		if status == -1 {
			j.finish(now, Failed, "error", "The backup was cut short: its "+programName(j)+" is gone, as after a restart of the NAS")
			return nil
		}
		made, partial := backupEnd(j, status, out)
		if !made {
			j.finish(now, Failed, "error", fmt.Sprintf("%s failed (exit %d)%s", stepName(j, "backup"), status, resticExit(j, status)))
			return nil
		}
		res := backedUp(j, out)
		j.Params["result"], j.Params["outcome"] = res, "ok"
		run := appsOf(j)
		if run != nil {
			b, _ := json.Marshal(run.Paths)
			j.Params["reads"] = string(b)
		}
		j.copied(partial)
		if run != nil && len(run.Warn) > 0 {
			res += ". " + strings.Join(run.Warn, ". ")
			j.Params["result"], j.Params["outcome"] = res, "warn"
		}
		if partial {
			// The snapshot is incomplete: keep every older restore point
			// rather than let retention count it in their place (#144).
			j.finish(now, Done, "warn", res+"; some files couldn't be read (see the log), so "+strings.Replace(oldStay(j), "stay", "were kept", 1))
			return nil
		}
		if j.Params["append_only"] == "1" {
			// the server refuses deletes: forget --prune would only fail
			if strings.HasPrefix(j.Params["plan"], settingsRun+sys.LinkedRepo("")) {
				j.finish(now, Done, j.Params["outcome"], res)
				return nil
			}
			j.finish(now, Done, j.Params["outcome"], res+"; "+oldStay(j)+": the server is append-only")
			return nil
		}
		// remove stale locks first, so a run that was killed doesn't stop
		// every run after it at forget (Phase 14, Q31)
		j.Params["next"] = "forget"
		if appsOf(j) != nil {
			return r.appsNext(ctx, j) // the stacks first, then the same
		}
		return r.resticStep(ctx, j, "unlock")
	case "unlock":
		n := 0
		for _, l := range kept {
			if m := unlocked.FindStringSubmatch(l); m != nil {
				n, _ = strconv.Atoi(m[1])
			}
		}
		if j.Kind == "restic-unlock" {
			r.unlockDone(ctx, j, status, n)
			return nil
		}
		if status != 0 {
			j.logf(now, fmt.Sprintf("restic unlock failed (exit %d)%s: going on", status, resticExit(j, status)))
		} else if n > 0 {
			j.Params["unlocked"] = strconv.Itoa(n)
			j.logf(now, "Removed "+locksText(n, "stale lock")+" first")
		}
		return r.resticStep(ctx, j, j.Params["next"])
	case "forget":
		if status != 0 {
			j.finish(now, Done, "warn", j.Params["result"]+fmt.Sprintf("; removing old snapshots failed (exit %d)%s", status, r.exitWhy(ctx, j, status)))
			return nil
		}
		// whether to prune is decided now, not when the run was queued: runs
		// on one repository take turns, so one queued with this one may
		// have pruned it meanwhile (Phase 13)
		if j.Params["repo"] != "" && r.Restic.PruneDue(j.Params["plan"]) {
			j.Params["prune"] = "1"
			return r.resticStep(ctx, j, "prune")
		}
		j.finish(now, Done, j.Params["outcome"], j.Params["result"]+unlockNote(j))
	case "prune":
		if status != 0 {
			j.finish(now, Done, "warn", j.Params["result"]+fmt.Sprintf("; pruning %s failed (exit %d)%s: it's tried again after the next run", j.Params["repo"], status, r.exitWhy(ctx, j, status)))
			return nil
		}
		j.Params["pruned"] = j.Params["repo"]
		j.finish(now, Done, j.Params["outcome"], j.Params["result"]+"; pruned "+j.Params["repo"]+unlockNote(j))
	case "check", "fullcheck":
		switch {
		case status == 11 && !borgJob(j):
			j.finish(now, Failed, "error", "restic check couldn't start (exit 11)"+r.exitWhy(ctx, j, status))
		case status == -1:
			j.finish(now, Failed, "error", "The check was cut short (did the NAS restart?): it found nothing wrong up to then, and says nothing about the rest. Run it again")
		case borgJob(j) && status > 1:
			// 1 is a damaged repository; anything else, and nothing was found
			j.finish(now, Failed, "error", fmt.Sprintf("borg check didn't finish (exit %d)%s", status, resticExit(j, status)))
		case status != 0:
			// repair stays manual (Phase 14, Q34): the guide has the steps
			j.finish(now, Failed, "error", fmt.Sprintf("%s check found problems (exit %d)%s: see the log, and the guide's repair steps (Backups › When a check finds problems)", strings.ToLower(programName(j)), status, resticExit(j, status)))
		default:
			j.finish(now, Done, "ok", "The repository is fine ("+checkText(j)+")"+unlockNote(j))
		}
	}
	return nil
}

// unlockDone finishes an Unlock (Phase 14): what it removed, and who
// still holds a lock (a live one stays).
func (r *Runner) unlockDone(ctx context.Context, j *Job, status, n int) {
	now := r.now()
	if status != 0 {
		j.finish(now, Failed, "error", fmt.Sprintf("restic unlock failed (exit %d)%s", status, resticExit(j, status)))
		return
	}
	res := "No stale locks to remove"
	if n > 0 {
		res = "Removed " + locksText(n, "stale lock")
	}
	if held := r.Restic.LockHolders(ctx, j.Params["repo"]); len(held) > 0 {
		j.finish(now, Done, "warn", res+"; still locked by "+strings.Join(held, "; ")+": a live lock stays until its restic finishes, or 30 minutes after it was last refreshed")
		return
	}
	j.finish(now, Done, "ok", res)
}

// unlockNote says a run removed stale locks before its step (Q31).
func unlockNote(j *Job) string {
	n, _ := strconv.Atoi(j.Params["unlocked"])
	if n == 0 {
		return ""
	}
	return "; removed " + locksText(n, "stale lock") + " first"
}

func locksText(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// exitWhy explains an exit code; for a lock (11) it says who holds it.
func (r *Runner) exitWhy(ctx context.Context, j *Job, status int) string {
	if status == 11 && !borgJob(j) {
		if held := r.Restic.LockHolders(ctx, j.Params["repo"]); len(held) > 0 {
			return ": the repository is locked by " + strings.Join(held, "; ")
		}
	}
	return resticExit(j, status)
}

func resticExit(j *Job, code int) string {
	if borgJob(j) {
		if w := borgExits[code]; w != "" || j.Params["why"] == "" {
			return w
		}
		why := strings.Join(strings.Fields(j.Params["why"]), " ")
		if len(why) > 200 {
			why = strings.ToValidUTF8(why[:200], "") + "…"
		}
		return ": " + strings.TrimSuffix(why, ".")
	}
	w := map[int]string{10: ": the repository doesn't exist", 11: ": the repository is locked by another restic", 12: ": wrong repository password"}[code]
	return w
}
