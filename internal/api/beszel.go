package api

import (
	"errors"
	"net/http"

	"packrat/internal/beszel"
	"packrat/internal/sys"
)

// getBeszel is System › Monitoring › Beszel agent. Read-only mode too.
func (s *Server) getBeszel(w http.ResponseWriter, r *http.Request) {
	st, err := s.Beszel.Read(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// planBeszel shows a change (connect, containers, update, restart,
// remove); it changes nothing and works in read-only mode.
func (s *Server) planBeszel(w http.ResponseWriter, r *http.Request) {
	var q beszel.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.Beszel.PlanChange(r.Context(), q)
	if err != nil {
		writeBeszelError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// applyBeszel makes a reviewed change (managing mode): connecting and
// updating the agent can start a job; the rest return its state.
func (s *Server) applyBeszel(w http.ResponseWriter, r *http.Request) {
	var q beszel.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := s.Beszel.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writeBeszelError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeBeszelError(w http.ResponseWriter, err error) {
	if errors.Is(err, beszel.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, beszel.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}

// getBeszelLog is the agent's log (the panel's Show the log).
func (s *Server) getBeszelLog(w http.ResponseWriter, r *http.Request) {
	lines, err := s.Beszel.Log(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unit": sys.BeszelUnit, "lines": lines})
}
