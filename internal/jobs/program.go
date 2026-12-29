package jobs

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// What a backup program's steps print, and how they end (Phase 24 part 4).
// A job's program is in Params["program"]; none is restic.

// backupOutput is what a step printed, read.
type backupOutput struct {
	last, summary *resticMsg
	kept          []string // for the job's log
	changed       []string // the settings backup's files
	unread        int      // files that couldn't be read
	moving        int      // files that changed while they were read
	why           string   // the last error it gave
}

func borgJob(j *Job) bool { return j.Params["program"] == "borg" }

// programName is the job's program, for people; command as it's typed.
func programName(j *Job) string {
	if borgJob(j) {
		return "Borg"
	}
	return "restic"
}

// stepName is what a step is called in a result.
func stepName(j *Job, step string) string {
	if borgJob(j) {
		return "borg " + map[string]string{"backup": "create", "forget": "prune", "prune": "compact", "restore": "extract"}[step]
	}
	return "restic " + step
}

// readBorg reads the lines of a borg step: --log-json's, and what create
// --json prints at the end, which is one JSON text over many lines.
func readBorg(lines []string) backupOutput {
	var o backupOutput
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if l == "{" {
			end := slices.Index(lines[i:], "}")
			if end < 0 {
				break
			}
			var c struct {
				Archive struct {
					ID    string `json:"id"`
					Name  string `json:"name"`
					Stats struct {
						Files int64 `json:"nfiles"`
						Dedup int64 `json:"deduplicated_size"`
					} `json:"stats"`
				} `json:"archive"`
			}
			if json.Unmarshal([]byte(strings.Join(lines[i:i+end+1], "\n")), &c) == nil && c.Archive.ID != "" {
				o.summary = &resticMsg{Snapshot: c.Archive.ID, FilesNew: c.Archive.Stats.Files, DataAdded: c.Archive.Stats.Dedup}
				o.kept = append(o.kept, "archive "+c.Archive.Name)
			}
			i += end
			continue
		}
		var m struct{ Type, Levelname, Message, Msgid string }
		if !strings.HasPrefix(l, "{") || json.Unmarshal([]byte(l), &m) != nil {
			o.kept = append(o.kept, l)
			continue
		}
		if m.Type != "log_message" {
			continue // progress
		}
		if m.Levelname == "WARNING" && !strings.HasPrefix(m.Message, "Remote: ") {
			if m.Msgid == "FileChangedWarning" {
				o.moving++
			} else {
				o.unread++
			}
		}
		var said []string
		for _, t := range strings.Split(strings.TrimSpace(m.Message), "\n") {
			if t = strings.TrimRight(t, " "); t != "" {
				said = append(said, t)
			}
		}
		o.kept = append(o.kept, said...)
		if (m.Levelname == "ERROR" || m.Levelname == "CRITICAL") && len(said) > 0 {
			o.why = said[0]
			if strings.HasPrefix(said[0], "Traceback") { // what went wrong is at its end
				if i := slices.IndexFunc(said, func(l string) bool { return strings.HasPrefix(l, "Platform:") }); i > 0 {
					said = said[:i]
				}
				o.why = said[len(said)-1]
			}
		}
	}
	return o
}

// backupEnd says whether a backup made its restore point, and whether some
// files are missing from it: then every older one is kept.
func backupEnd(j *Job, status int, o backupOutput) (made, partial bool) {
	if !borgJob(j) {
		return status == 0 || status == 3, status == 3
	}
	// Borg's warnings: 1, and 100 to 127, one for each kind. A file that
	// changed while it was read is in the archive.
	warned := warnedOnly(j, status)
	if status != 0 && !warned {
		return false, false
	}
	return true, warned && status != 100 && (o.unread > 0 || o.moving == 0)
}

// backedUp is a backup's result.
func backedUp(j *Job, o backupOutput) string {
	s := o.summary
	if s == nil {
		return "Backed up"
	}
	id := s.Snapshot[:min(8, len(s.Snapshot))]
	switch {
	case borgJob(j):
		t := fmt.Sprintf("Backed up: %s, %s added (archive %s)", filesText(int(s.FilesNew)), size(s.DataAdded), id)
		if o.moving > 0 {
			t += "; " + filesText(o.moving) + " changed while being read"
		}
		return t
	case strings.HasPrefix(j.Params["plan"], settingsRun):
		return fmt.Sprintf("Backed up: %s (snapshot %s)", changedText(o.changed), id)
	}
	return fmt.Sprintf("Backed up: %d new and %d changed files, %s added (snapshot %s)", s.FilesNew, s.FilesChg, size(s.DataAdded), id)
}

// borgExits are Borg's exit codes with BORG_EXIT_CODES=modern.
var borgExits = map[int]string{13: ": the repository doesn't exist", 52: ": wrong repository password", 73: ": the repository is locked by another borg",
	80: ": the connection to the machine broke off", 81: ": the connection to the machine broke off"}

// warnedOnly: Borg did what it was asked, with something to say about it.
func warnedOnly(j *Job, status int) bool {
	return borgJob(j) && (status == 1 || (status >= 100 && status <= 127))
}

// oldStay says that nothing is removed.
func oldStay(j *Job) string {
	if borgJob(j) {
		return "old archives stay"
	}
	return "old snapshots stay"
}

// checkText is what a check read.
func checkText(j *Job) string {
	switch {
	case j.Step == "fullcheck":
		return "all the data read"
	case borgJob(j):
		return "up to an hour of reading, from where the last check stopped"
	}
	return "5% of the data read"
}
