package jobs

import (
	"encoding/json"
	"time"

	"packrat/internal/tz"
)

// What a run copied, for the 3-2-1 check (Phase 18 part 4). It's noted when
// the run is queued and marked done when the copy itself went well, so a plan
// edited since doesn't claim what it hasn't copied yet.

// copies notes what the run of a plan or job reads, and where it goes.
func (r *Runner) copies(pool string, params map[string]string) {
	if r.Ends == nil || params == nil {
		return
	}
	if reads, dest := r.Ends(pool); dest != "" {
		b, _ := json.Marshal(reads)
		params["reads"], params["dest"] = string(b), dest
	}
}

// copied: the copy was made. partial: without some files that couldn't be
// read. What the run does afterward (forgetting old snapshots) may still fail.
func (j *Job) copied(partial bool) {
	j.Params["copied"] = "1"
	if partial {
		j.Params["copied"] = "partial"
	}
}

// Copy is a run that made its copy.
type Copy struct {
	At      time.Time
	Known   bool // it noted what it read and where it went
	Reads   []string
	Dest    string
	Partial bool
	// Newest: a second copy's plans, and when the newest backup it holds of
	// each was made (nil: runs that didn't note it). Lacks are the ones of
	// those that some files couldn't be read for.
	Newest map[string]time.Time
	Lacks  []string
}

const (
	// runs before the note count when they ended well, but a sync's first
	// run was a dry run
	lastCopySQL = `SELECT id,data FROM jobs WHERE state NOT IN ('waiting','running') AND json_extract(data,'$.pool')=? AND json_extract(data,'$.task')=?
AND (json_extract(data,'$.params.copied') IS NOT NULL OR (state='done' AND json_extract(data,'$.outcome')='ok' AND json_extract(data,'$.params.reads') IS NULL
AND NOT (COALESCE(json_extract(data,'$.params.first'),'')='1' AND COALESCE(json_extract(data,'$.params.mode'),'')='sync'))) ORDER BY finished DESC, id DESC LIMIT 1`
	failingSQL = `SELECT id,data FROM jobs WHERE state='failed' AND json_extract(data,'$.pool')=? AND json_extract(data,'$.task')=? AND finished>? ORDER BY finished DESC, id DESC`
)

// LastCopy is a plan's or job's last run that made its copy.
func (s *Store) LastCopy(pool, task string) (Copy, bool) {
	j := s.lastCopyJob(pool, task)
	if j == nil {
		return Copy{}, false
	}
	c := Copy{At: j.Finished.In(tz.Local()), Dest: j.Params["dest"], Partial: j.Params["copied"] == "partial"}
	json.Unmarshal([]byte(j.Params["newest"]), &c.Newest) //nolint:errcheck // not noted
	json.Unmarshal([]byte(j.Params["lacks"]), &c.Lacks)   //nolint:errcheck
	c.Known = json.Unmarshal([]byte(j.Params["reads"]), &c.Reads) == nil && c.Dest != ""
	return c, true
}

func (s *Store) lastCopyJob(pool, task string) *Job {
	js, err := s.query(lastCopySQL, pool, task)
	if err != nil || len(js) == 0 || js[0].Finished == nil {
		return nil
	}
	return js[0]
}

// Failing counts the runs that failed since then, with the last one's reason.
func (s *Store) Failing(pool, task string, since time.Time) (int, string) {
	js, err := s.query(failingSQL, pool, task, max(since.Unix(), 0))
	if err != nil || len(js) == 0 {
		return 0, ""
	}
	return len(js), js[0].Result
}
