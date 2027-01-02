package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"packrat/internal/jobs"
)

func writeJobError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, jobs.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), jobs.ErrInput.Error()+": "))
	case errors.Is(err, jobs.ErrNoJob):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) maintenance(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Jobs.Overview(r.Context())
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// listJobs is the Jobs page: ?group=storage|backups|sync|disks|files|system, ?q=, ?limit=;
// ?counts=1 only counts running and waiting jobs by group (the nav).
func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("counts") == "1" {
		c, err := s.Jobs.Counts()
		if err != nil {
			writeJobError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"counts": c})
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit = max(limit, 0); r.URL.Query().Get("brief") == "1" {
		limit = jobs.NoHistory // the desktop's widget shows none (#497)
	}
	v, err := s.Jobs.List(r.Context(), r.URL.Query().Get("group"), r.URL.Query().Get("q"), limit)
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) setSchedule(w http.ResponseWriter, r *http.Request) {
	var c jobs.ScheduleChange
	if err := decode(r, &c); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	ov, err := s.Jobs.SetSchedule(r.Context(), c)
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// planJob shows what "run now" would run. Allowed in read-only mode.
func (s *Server) planJob(w http.ResponseWriter, r *http.Request) {
	var q jobs.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	j, err := s.Jobs.Prepare(r.Context(), q)
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) submitJob(w http.ResponseWriter, r *http.Request) {
	var q jobs.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	j, err := s.Jobs.Submit(r.Context(), q, User(r.Context()))
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func jobID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "not_found", "no such job")
		return 0, false
	}
	return id, true
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	j, err := s.Jobs.Get(id)
	if err != nil {
		writeJobError(w, err)
		return
	}
	if watching(r.Context()) {
		j = j.WithoutContainerLines()
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	j, err := s.Jobs.Cancel(r.Context(), id, User(r.Context()))
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

// dismissJob takes a failed or warned job off Needs attention (owner,
// 2026-12-11). It's Packrat's own history, so it works in read-only mode.
func (s *Server) dismissJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	j, err := s.Jobs.Dismiss(id, User(r.Context()))
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

// dismissJobs dismisses every job that needs attention.
func (s *Server) dismissJobs(w http.ResponseWriter, r *http.Request) {
	n, err := s.Jobs.DismissAll(User(r.Context()))
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"dismissed": n})
}
