package api

import (
	"errors"
	"net/http"

	"packrat/internal/zerotier"
)

// getZeroTier is Network › Remote access's ZeroTier. Read-only mode too.
func (s *Server) getZeroTier(w http.ResponseWriter, r *http.Request) {
	st, err := s.ZeroTier.Read(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// planZeroTier shows a change (setup, join, set, leave, remove); it changes
// nothing and works in read-only mode.
func (s *Server) planZeroTier(w http.ResponseWriter, r *http.Request) {
	var q zerotier.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.ZeroTier.PlanChange(r.Context(), q)
	if err != nil {
		writeZeroTierError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// applyZeroTier makes a reviewed change (managing mode): setup and
// remove start a job; join, set and leave return ZeroTier's state.
func (s *Server) applyZeroTier(w http.ResponseWriter, r *http.Request) {
	var q zerotier.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := s.ZeroTier.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writeZeroTierError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeZeroTierError(w http.ResponseWriter, err error) {
	if errors.Is(err, zerotier.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, zerotier.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
