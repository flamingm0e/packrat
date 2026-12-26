package api

import (
	"errors"
	"net/http"
	"strings"

	"packrat/internal/replication"
)

func writeReplError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, replication.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, replication.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), replication.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

// replicationOverview reads the targets (cached two minutes; ?fresh=1
// reads them again). Works in read-only mode.
func (s *Server) replicationOverview(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Replication.Read(r.Context(), r.URL.Query().Get("fresh") == "1")
	if err != nil {
		writeReplError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// planReplication works in read-only mode: plans change nothing.
func (s *Server) planReplication(w http.ResponseWriter, r *http.Request) {
	var q replication.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Replication.Plan(r.Context(), q)
	if err != nil {
		writeReplError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyReplication(w http.ResponseWriter, r *http.Request) {
	var q replication.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Replication.Apply(r.Context(), q)
	if err != nil {
		writeReplError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
