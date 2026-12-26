package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"packrat/internal/tools"
)

func writeToolsError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, tools.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, tools.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), tools.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

// toolsPlan reviews installing storage tools. Works in read-only mode.
func (s *Server) toolsPlan(w http.ResponseWriter, r *http.Request) {
	var q tools.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Tools.Plan(r.Context(), q)
	if err != nil {
		writeToolsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) toolsApply(w http.ResponseWriter, r *http.Request) {
	var q tools.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	j, err := s.Tools.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writeToolsError(w, err)
		return
	}
	slog.Info("install storage tools", "tools", strings.Join(q.Install, ","), "job", j.ID, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, j)
}

// toolsKeyPlan reviews enrolling DKMS's key under Secure Boot (#136).
// Works in read-only mode.
func (s *Server) toolsKeyPlan(w http.ResponseWriter, r *http.Request) {
	pl, err := s.Tools.PlanZFSKey(r.Context())
	if err != nil {
		writeToolsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// toolsKeyApply queues the key with a one-time password (never logged).
func (s *Server) toolsKeyApply(w http.ResponseWriter, r *http.Request) {
	var q tools.KeyRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Tools.ApplyZFSKey(r.Context(), q)
	if err != nil {
		writeToolsError(w, err)
		return
	}
	slog.Info("enroll the ZFS module key (Secure Boot)", "user", User(r.Context()), "ok", res.OK)
	writeJSON(w, http.StatusOK, res)
}
