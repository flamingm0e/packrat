package jobs

// rclone's output in a job's log while the job runs (owner 2026-12-06):
// each poll copies the lines rclone wrote since the last one: its
// one-line progress every 30 s, a line per file copied or deleted (-v),
// and any errors. The log stays bounded: after maxFileLines file lines it
// counts the rest, and points at the journal for the full list.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const maxFileLines = 300

var (
	reRcloneDate = regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d `)
	reRcloneInfo = regexp.MustCompile(`^INFO\s+:`)
)

// followLog adds the unit's new output lines to the job's log. done: the
// unit ended, so a count of the file lines left out is added.
func (r *Runner) followLog(j *Job, unit string, lines []string, done bool) {
	if j.Params == nil {
		j.Params = map[string]string{}
	}
	if j.Params["log-unit"] != unit { // a new step's unit: its own output
		j.Params["log-unit"], j.Params["log-last"] = unit, ""
	}
	start := 0
	if last := j.Params["log-last"]; last != "" {
		start = -1
		for i := len(lines) - 1; i >= 0; i-- {
			if lines[i] == last {
				start = i + 1
				break
			}
		}
		if start < 0 { // the window moved past what was logged
			start = 0
			j.logf(r.now(), "  …")
		}
	}
	files, _ := strconv.Atoi(j.Params["log-files"])
	skipped, _ := strconv.Atoi(j.Params["log-skipped"])
	for _, l := range lines[start:] {
		if progress2.MatchString(l) { // rsync's own progress: the bar shows it
			continue
		}
		t := reRcloneDate.ReplaceAllString(l, "")
		if rcloneStats.MatchString(t) { // the progress line, under one name
			t = "progress: " + strings.TrimSpace(t[strings.Index(t, ":")+1:])
		}
		if reRcloneInfo.MatchString(t) {
			if files >= maxFileLines {
				skipped++
				continue
			}
			files++
		}
		j.logf(r.now(), "  "+t)
	}
	if len(lines) > 0 {
		j.Params["log-last"] = lines[len(lines)-1]
	}
	j.Params["log-files"], j.Params["log-skipped"] = strconv.Itoa(files), strconv.Itoa(skipped)
	if done && skipped > 0 {
		j.logf(r.now(), fmt.Sprintf("  … and %d more file lines, not kept here: journalctl -u %s", skipped, unit))
	}
}

// isRclone: a step's command runs rclone.
func isRclone(cmd []string) bool {
	return len(cmd) > 0 && (cmd[0] == "rclone" || (len(cmd) > 1 && cmd[0] == "env" && cmd[1] == "rclone"))
}
