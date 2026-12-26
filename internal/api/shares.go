package api

import (
	"errors"
	"net/http"
	"strings"

	"packrat/internal/shares"
)

func writeShareError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, shares.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, shares.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), shares.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) listShares(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Shares.List(r.Context())
	if err != nil {
		writeShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// planShare works in read-only mode: plans change nothing.
func (s *Server) planShare(w http.ResponseWriter, r *http.Request) {
	var q shares.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	pl, err := s.Shares.Plan(r.Context(), q)
	if err != nil {
		writeShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyShare(w http.ResponseWriter, r *http.Request) {
	var q shares.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Shares.Apply(r.Context(), q)
	if err != nil {
		writeShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
