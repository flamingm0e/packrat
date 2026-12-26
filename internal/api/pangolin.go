package api

import (
	"errors"
	"net/http"

	"packrat/internal/pangolin"
)

// getPangolin is Network › Services › Pangolin. Read-only mode too.
func (s *Server) getPangolin(w http.ResponseWriter, r *http.Request) {
	st, err := s.Pangolin.Read(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// planPangolin shows a change (connect, update, restart, disconnect, key, forget-key, publish, edit, unpublish); it changes
// nothing and works in read-only mode.
func (s *Server) planPangolin(w http.ResponseWriter, r *http.Request) {
	var q pangolin.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.Pangolin.PlanChange(r.Context(), q)
	if err != nil {
		writePangolinError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// applyPangolin makes a reviewed change (managing mode): connecting and
// updating Newt can start a job; the rest return the site's state.
func (s *Server) applyPangolin(w http.ResponseWriter, r *http.Request) {
	var q pangolin.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := s.Pangolin.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writePangolinError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writePangolinError(w http.ResponseWriter, err error) {
	if errors.Is(err, pangolin.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, pangolin.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}

// getPangolinLog is Newt's log (the panel's Show the log).
func (s *Server) getPangolinLog(w http.ResponseWriter, r *http.Request) {
	unit, lines, err := s.Pangolin.SiteLog(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unit": unit, "lines": lines})
}
