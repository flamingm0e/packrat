package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"packrat/internal/snapshots"
)

func writeSnapshotError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, snapshots.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, snapshots.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), snapshots.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) snapshotOverview(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Snapshots.Read(r.Context())
	if err != nil {
		writeSnapshotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// planSnapshot works in read-only mode: plans change nothing.
func (s *Server) planSnapshot(w http.ResponseWriter, r *http.Request) {
	var q snapshots.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Snapshots.Plan(r.Context(), q)
	if err != nil {
		writeSnapshotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applySnapshot(w http.ResponseWriter, r *http.Request) {
	var q snapshots.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Snapshots.Apply(r.Context(), q)
	if err != nil {
		writeSnapshotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// planSnapshotRemove works in read-only mode: plans change nothing.
func (s *Server) planSnapshotRemove(w http.ResponseWriter, r *http.Request) {
	var q snapshots.RemoveRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Snapshots.RemovePlan(r.Context(), q)
	if err != nil {
		writeSnapshotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applySnapshotRemove(w http.ResponseWriter, r *http.Request) {
	var q snapshots.RemoveRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Snapshots.RemoveApply(r.Context(), q)
	if err != nil {
		writeSnapshotError(w, err)
		return
	}
	slog.Info("snapshots removed", "user", User(r.Context()), "group", q.Group, "dataset", q.Dataset, "named", len(q.Snapshots), "removed", res.Removed, "failed", len(res.Failed))
	writeJSON(w, http.StatusOK, res)
}
