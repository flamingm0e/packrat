package jobs

import (
	"context"
)

// Recoverer restores a NAS's settings (package recovery, Phase 18 part 2).
// It works beside the runner, which must not hold its lock while the
// restore makes pools and users: the job follows it. The restore skips what
// is done, so after a restart it simply starts again.
type Recoverer interface {
	// Follow starts the restore for a job, or goes on with it, and says how
	// far it is.
	Follow(job int64) RecoveryState
	// Stop ends it after the step it is doing.
	Stop(job int64)
}

// RecoveryState is how far a restore is.
type RecoveryState struct {
	Log     []string // since the last call
	Percent float64
	Text    string
	Done    bool
	Outcome string // ok, warn, error
	Result  string
}

// RecoveryKey is the restore's place among the jobs: one at a time.
const RecoveryKey = "settings-restore"

// SubmitRecovery queues the restore.
func (r *Runner) SubmitRecovery(ctx context.Context, title string, commands []string, user string) (*Job, error) {
	if r.Recovery == nil {
		return nil, inputErr("restoring isn't available")
	}
	if user == "local" {
		user = "pkr on the NAS"
	}
	r.mu.Lock()
	active, err := r.Store.Active()
	if err != nil {
		r.mu.Unlock()
		return nil, err
	}
	for _, a := range active {
		if a.Pool == RecoveryKey {
			r.mu.Unlock()
			return nil, inputErr("a restore is already %s (job %d)", a.State, a.ID)
		}
	}
	// it installs packages, so it waits its turn for those
	j := &Job{Kind: "recovery", Task: "recovery", Pool: RecoveryKey, Title: title, Disks: []string{"system packages"}, State: Waiting, Progress: -1,
		By: user, Due: r.now(), Commands: commands}
	j.logf(r.now(), "Asked for by "+user)
	err = r.Store.Save(j)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	r.wake()
	return j, nil
}

func (r *Runner) recoveryPoll(j *Job) error {
	if r.Recovery == nil {
		return inputErr("restoring isn't available")
	}
	st := r.Recovery.Follow(j.ID)
	for _, l := range st.Log {
		j.logf(r.now(), l)
	}
	j.Progress, j.ProgressText = st.Percent, st.Text
	if st.Done {
		state := Done
		if st.Outcome == "error" {
			state = Failed
		}
		j.finish(r.now(), state, st.Outcome, st.Result)
	}
	return nil
}
