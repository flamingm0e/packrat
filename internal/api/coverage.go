package api

import (
	"errors"
	"net/http"
	"strings"

	"packrat/internal/coverage"
)

// backupCoverage is the 3-2-1 check (Phase 18 part 4): what has a copy, where
// and how old. sizes=1 measures folders too. Works in read-only mode.
func (s *Server) backupCoverage(w http.ResponseWriter, r *http.Request) {
	v, err := s.Coverage.Read(r.Context(), r.URL.Query().Get("sizes") == "1")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// markCoverage saves one of the owner's marks: an item that needs no copy, or
// a destination that is offsite.
func (s *Server) markCoverage(w http.ResponseWriter, r *http.Request) {
	var q coverage.Mark
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.Coverage.Set(r.Context(), q); errors.Is(err, coverage.ErrInput) {
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), coverage.ErrInput.Error()+": "))
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	s.backupCoverage(w, r)
}
