package notify

import (
	"context"
	"log/slog"

	"packrat/internal/jobs"
)

// JobFinished raises an alert for a maintenance job that failed, was
// skipped for safety, or found problems. Good runs send nothing.
func (n *Notifier) JobFinished(j *jobs.Job) {
	if j.Kind == "update" {
		n.updateFinished(j)
		return
	}
	if j.Params[jobs.StackAuto] == "1" {
		return // internal/docker/autoupdate.go says what came of it
	}
	var event, title string
	switch {
	case j.State == jobs.Failed:
		event, title = "maintenance_problem", j.Title+" failed"
	case j.State == jobs.Skipped && j.Outcome == "error":
		event, title = "maintenance_problem", j.Title+" was skipped"
	case j.State == jobs.Done && j.Kind == "smart" && j.Outcome == "error":
		event, title = "disk_failing", "SMART "+j.Task[len("smart-"):]+" test failed on "+j.Disk
	case j.State == jobs.Done && (j.Outcome == "warn" || j.Outcome == "error"):
		event, title = "maintenance_problem", j.Title+" found problems"
		if j.Kind == "copy" {
			title = j.Title + ": some files weren't copied"
		}
	default:
		return
	}
	if recs, err := n.Config.Pools(); err == nil {
		for _, r := range recs {
			if r.ID == j.Pool && !r.Alerts {
				return // alerts turned off for this pool
			}
		}
	}
	if err := n.Event(context.Background(), event, title, j.Result+" · job "+itoa(j.ID), "/jobs?job="+itoa(j.ID)); err != nil {
		slog.Warn("alerts: job", "job", j.ID, "err", err)
	}
}

func itoa(i int64) string {
	b := []byte{}
	if i == 0 {
		return "0"
	}
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

// updateFinished: every update that installed something or failed sends
// an alert (the design: "Packrat sends an alert when it ends"). An
// automatic run with nothing to install, or skipped because a long job
// ran, sends nothing.
func (n *Notifier) updateFinished(j *jobs.Job) {
	event, title := "update_done", j.Title+" finished"
	switch {
	case j.State == jobs.Failed:
		event, title = "update_failed", j.Title+" failed"
	case j.State != jobs.Done || j.Outcome == "idle":
		return
	case j.Outcome == "warn":
		title = j.Title + ": the restart moved to the next window"
	}
	if err := n.Event(context.Background(), event, title, j.Result+" · job "+itoa(j.ID), "/system"); err != nil {
		slog.Warn("alerts: update", "job", j.ID, "err", err)
	}
}
