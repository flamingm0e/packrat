package api

import (
	"errors"
	"net/http"

	"packrat/internal/tailscale"
)

// getTailscale is Network › Remote access's Tailscale. Read-only mode too.
func (s *Server) getTailscale(w http.ResponseWriter, r *http.Request) {
	st, err := s.Tailscale.Read(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// planTailscale shows a change (setup, up, share, down, remove); it changes
// nothing and works in read-only mode.
func (s *Server) planTailscale(w http.ResponseWriter, r *http.Request) {
	var q tailscale.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.Tailscale.PlanChange(r.Context(), q)
	if err != nil {
		writeTailscaleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// applyTailscale makes a reviewed change (managing mode): setup and
// remove start a job; up, share and down return Tailscale's state.
func (s *Server) applyTailscale(w http.ResponseWriter, r *http.Request) {
	var q tailscale.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := s.Tailscale.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writeTailscaleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeTailscaleError(w http.ResponseWriter, err error) {
	if errors.Is(err, tailscale.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, tailscale.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
