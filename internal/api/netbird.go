package api

import (
	"errors"
	"net/http"

	"packrat/internal/netbird"
)

// getNetBird is Network › Remote access's NetBird. Read-only mode too.
func (s *Server) getNetBird(w http.ResponseWriter, r *http.Request) {
	st, err := s.NetBird.Read(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// planNetBird shows a change (setup, up, down, remove); it changes
// nothing and works in read-only mode.
func (s *Server) planNetBird(w http.ResponseWriter, r *http.Request) {
	var q netbird.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.NetBird.PlanChange(r.Context(), q)
	if err != nil {
		writeNetBirdError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// applyNetBird makes a reviewed change (managing mode): setup and
// remove start a job; up and down return NetBird's state (up: once the sign-in link is given, or connected).
func (s *Server) applyNetBird(w http.ResponseWriter, r *http.Request) {
	var q netbird.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := s.NetBird.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writeNetBirdError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeNetBirdError(w http.ResponseWriter, err error) {
	if errors.Is(err, netbird.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, netbird.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
