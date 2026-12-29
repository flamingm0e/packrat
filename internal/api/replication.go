package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"packrat/internal/jobs"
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

// replicationSizes are the Btrfs subvolumes' sizes known now; it starts
// measuring the others.
func (s *Server) replicationSizes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Replication.Sizes(r.Context()))
}

// replicationSystems asks the linked systems which of them store this
// NAS's copies: the targets to pick from.
func (s *Server) replicationSystems(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"systems": s.Replication.Systems(r.Context())})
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

// replicationHeld lists this NAS's copies on the linked systems, asked now.
// Works in read-only mode.
func (s *Server) replicationHeld(w http.ResponseWriter, r *http.Request) {
	v, err := s.Replication.Held(r.Context())
	if err != nil {
		writeReplError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// planBringBack works in read-only mode: plans change nothing.
func (s *Server) planBringBack(w http.ResponseWriter, r *http.Request) {
	var q replication.BackRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Replication.PlanBack(r.Context(), q)
	if err != nil {
		writeReplError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// applyBringBack queues the reviewed one as a job.
func (s *Server) applyBringBack(w http.ResponseWriter, r *http.Request) {
	var q replication.BackRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if s.Jobs == nil || q.Revision == "" {
		writeError(w, http.StatusBadRequest, "invalid", "apply needs the revision of the plan you reviewed")
		return
	}
	pl, err := s.Replication.PlanBack(r.Context(), q)
	if err == nil && pl.Revision != q.Revision {
		err = replication.ErrStale
	}
	if err != nil {
		writeReplError(w, err)
		return
	}
	j, err := s.Jobs.SubmitBack(jobs.BackJob{System: pl.System, From: pl.From(), As: pl.As, Commands: pl.Commands}, User(r.Context()))
	if err != nil {
		writeJobError(w, err)
		return
	}
	slog.Info("bringing a copy back", "from", pl.System, "copy", pl.From(), "as", pl.As, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"plan": pl, "job": j})
}
