package api

import (
	"errors"
	"net/http"
	"strings"

	"packrat/internal/subvols"
)

// Btrfs subvolumes and snapshots (Phase 6).

func writeSubvolError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, subvols.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, subvols.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), subvols.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) listSubvols(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Subvols.List(r.Context(), r.URL.Query().Get("pool"))
	if err != nil {
		writeSubvolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"overview": ov, "presets": subvols.PresetNames})
}

// planSubvol works in read-only mode: plans change nothing.
func (s *Server) planSubvol(w http.ResponseWriter, r *http.Request) {
	var q subvols.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Subvols.Plan(r.Context(), q)
	if err != nil {
		writeSubvolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applySubvol(w http.ResponseWriter, r *http.Request) {
	var q subvols.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Subvols.Apply(r.Context(), q)
	if err != nil {
		writeSubvolError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
