package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/updates"
)

func writeUpdateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, updates.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, updates.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), updates.ErrInput.Error()+": "))
	case errors.Is(err, jobs.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), jobs.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) managing() bool { return s.Modes == nil || s.Modes.Get() == config.Managing }

// updatesView is System › Updates. It downloads nothing.
func (s *Server) updatesView(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Updates.View(r.Context(), s.managing()))
}

// updatesCheck asks dnf for updates now (repository metadata only; works
// in read-only mode) and returns the page.
func (s *Server) updatesCheck(w http.ResponseWriter, r *http.Request) {
	if s.Updates.Platform.SystemUpdates() {
		if _, err := s.Updates.Check(r.Context(), true); err != nil {
			writeUpdateError(w, err)
			return
		}
	}
	s.Updates.CheckReleases(r.Context()) //nolint:errcheck // a feed problem shows in the view
	s.updatesView(w, r)
}

// updatesCheckReleases checks the release feed only (works in read-only
// mode) and returns the page: {"now": true} checks at once (the Packrat
// card's Check for releases); without it, it is the check as the System
// page opens, done only with automatic release checks on.
func (s *Server) updatesCheckReleases(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Now bool `json:"now"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &q); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	if q.Now {
		s.Updates.CheckReleases(r.Context()) //nolint:errcheck // a feed problem shows in the view
	} else {
		s.Updates.CheckReleasesNow(r.Context()) //nolint:errcheck
	}
	s.updatesView(w, r)
}

// updatesPlan is the review. Works in read-only mode: it changes nothing.
func (s *Server) updatesPlan(w http.ResponseWriter, r *http.Request) {
	var q updates.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Updates.Plan(r.Context(), q)
	if err != nil {
		writeUpdateError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) updatesApply(w http.ResponseWriter, r *http.Request) {
	var q updates.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	j, err := s.Updates.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writeUpdateError(w, err)
		return
	}
	slog.Info("system update", "what", q.What, "job", j.ID, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) updatesRestart(w http.ResponseWriter, r *http.Request) {
	var q updates.RestartRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Updates.RequestRestart(r.Context(), q, User(r.Context()))
	if err != nil {
		writeUpdateError(w, err)
		return
	}
	slog.Info("restart", "when", q.When, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) systemShutdown(w http.ResponseWriter, r *http.Request) {
	res, err := s.Updates.RequestShutdown(r.Context(), User(r.Context()))
	if err != nil {
		writeUpdateError(w, err)
		return
	}
	slog.Info("shutdown", "job", res.Job.ID, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, res)
}

// updatesSettings changes updates.toml. Managing mode only: the settings
// make Packrat install updates and restart automatically.
func (s *Server) updatesSettings(w http.ResponseWriter, r *http.Request) {
	var q updates.SettingsChange
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	st, err := s.Updates.SaveSettings(q)
	if err != nil {
		writeUpdateError(w, err)
		return
	}
	slog.Info("update settings", "user", User(r.Context()))
	writeJSON(w, http.StatusOK, st)
}
