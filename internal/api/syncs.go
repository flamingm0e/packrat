package api

import (
	"errors"
	"net/http"
	"strings"

	"packrat/internal/syncs"
)

func writeSyncError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, syncs.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, syncs.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), syncs.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) syncOverview(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Syncs.Read(r.Context())
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// planSync works in read-only mode: plans change nothing.
func (s *Server) planSync(w http.ResponseWriter, r *http.Request) {
	var q syncs.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Syncs.Plan(r.Context(), q)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applySync(w http.ResponseWriter, r *http.Request) {
	var q syncs.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Syncs.Apply(r.Context(), q)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// testSync lists the remote folder of a saved job (rsync --list-only).
// It reads only, so it works in read-only mode.
func (s *Server) testSync(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name string `json:"name"`
	}
	if err := decode(r, &b); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	out, err := s.Syncs.Test(r.Context(), b.Name)
	res := map[string]any{"ok": err == nil, "output": out}
	if err != nil {
		if errors.Is(err, syncs.ErrInput) {
			writeSyncError(w, err)
			return
		}
		res["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, res)
}
