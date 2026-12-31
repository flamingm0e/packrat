package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"packrat/internal/syslogs"
	"packrat/internal/tz"
)

// The system's log, the systemd journal (Phase 23): System › Logs and pkr
// logs. For admins, here and over a link with full control: servePeer
// refuses these routes to a watch-only link (Q70).

// logsRoute: the routes a watch-only link never reaches, reading included.
// The system's log, and containers' (owner, 2026-12-30).
func logsRoute(p string) bool {
	for _, r := range []string{"/api/v1/logs", "/api/v1/docker/logs", "/api/v1/docker/lines"} {
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	return false
}

// logTime reads a moment: RFC 3339 with any fraction, or a day and time as
// the NAS's clock shows it.
func logTime(name, v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t, nil
	}
	for _, f := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(f, v, tz.Now().Location()); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%w: %s is a time such as 2026-12-28 14:30, not %q", syslogs.ErrInput, name, v)
}

func logFilter(q url.Values) (syslogs.Filter, error) {
	f := syslogs.Filter{Level: q.Get("level"), Service: q.Get("service"), Boot: q.Get("boot"), Text: q.Get("search")}
	var err error
	if f.Since, err = logTime("since", q.Get("since")); err != nil {
		return f, err
	}
	if f.Until, err = logTime("until", q.Get("until")); err != nil {
		return f, err
	}
	if v := q.Get("limit"); v != "" {
		if f.Limit, err = strconv.Atoi(v); err != nil || f.Limit < 1 {
			return f, fmt.Errorf("%w: limit is a number of lines, not %q", syslogs.ErrInput, v)
		}
	}
	return f, nil
}

func (s *Server) getLogs(w http.ResponseWriter, r *http.Request) {
	f, err := logFilter(r.URL.Query())
	if err != nil {
		writeLogsError(w, r, err)
		return
	}
	f.Before = r.URL.Query().Get("before")
	p, err := s.Logs.Read(r.Context(), f)
	if err != nil {
		writeLogsError(w, r, err)
		return
	}
	s.logDisks(r.Context(), p.Lines)
	writeJSON(w, http.StatusOK, p)
}

// logDisks adds to a kernel line the disk it names, when that disk is
// there. Names such as sde are given out anew at every start, so a line
// from an earlier one gets none, nor does one whose start can't be told.
// Its time doesn't tell: the clock may have been set back.
func (s *Server) logDisks(ctx context.Context, lines []syslogs.Line) {
	named := false
	for _, l := range lines {
		named = named || l.DiskIn() != ""
	}
	if !named || s.Inventory == nil {
		return
	}
	boot := syslogs.CurrentBoot(s.Logs.Host)
	if boot == "" {
		return
	}
	inv, err := s.Inventory(ctx)
	if err != nil {
		return
	}
	bays := map[string]string{} // by the disk's stable name
	if s.Auth != nil {
		bays = s.Auth.Store.Bays()
	}
	pools, bay := map[string]string{}, map[string]string{}
	for _, d := range inv.Disks {
		pools[d.Name] = ""
		if d.ByID != "" {
			bay[d.Name] = bays[d.ByID]
		}
		if d.Usage != nil {
			pools[d.Name] = d.Usage.Pool
		}
	}
	for i, l := range lines {
		if d := l.DiskIn(); d != "" && l.Boot() == boot {
			if pool, ok := pools[d]; ok {
				lines[i].Disk, lines[i].Pool, lines[i].Bay = d, pool, bay[d]
			}
		}
	}
}

func (s *Server) aboutLogs(w http.ResponseWriter, r *http.Request) {
	a, err := s.Logs.About(r.Context())
	if err != nil {
		writeLogsError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

// downloadLogs is the lines that match as a text file, oldest first.
func (s *Server) downloadLogs(w http.ResponseWriter, r *http.Request) {
	f, err := logFilter(r.URL.Query())
	if err != nil {
		writeLogsError(w, r, err)
		return
	}
	now := tz.Now()
	started := false
	err = s.Logs.Download(r.Context(), f, now.Location(), func() {
		started = true
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="logs-`+now.Format("2006-01-02-1504")+`.txt"`)
	}, w)
	if err != nil && !started {
		writeLogsError(w, r, err)
	}
}

// keepLogs keeps the log across restarts; with dry_run, only what it does.
func (s *Server) keepLogs(w http.ResponseWriter, r *http.Request) {
	var q struct {
		DryRun bool `json:"dry_run"`
	}
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request: "+err.Error())
		return
	}
	run := func(w http.ResponseWriter, r *http.Request) {
		c, err := s.Logs.Keep(r.Context(), q.DryRun)
		if err != nil {
			writeLogsError(w, r, err)
			return
		}
		if !q.DryRun {
			slog.Info("the system's log is kept across restarts", "user", User(r.Context()))
		}
		writeJSON(w, http.StatusOK, c)
	}
	if !q.DryRun {
		run = s.changes(run)
	}
	run(w, r)
}

func writeLogsError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case r.Context().Err() != nil:
		// the page went away, or its search was stopped: nobody reads this
	case errors.Is(err, syslogs.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", syslogs.Message(err))
	case errors.Is(err, syslogs.ErrRefused):
		writeError(w, http.StatusConflict, "refused", syslogs.Message(err))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}
