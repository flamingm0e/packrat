package api

import (
	"errors"
	"net/http"
	"strings"

	"packrat/internal/jobs"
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
	s.Shares.LookInside(r.Context(), pl, q)
	writeJSON(w, http.StatusOK, pl)
}

// planInside is POST /api/v1/shares/inside/plan: what in a share doesn't
// have its access, and what giving it that would change. It changes
// nothing, and works in read-only mode.
func (s *Server) planInside(w http.ResponseWriter, r *http.Request) {
	var q shares.InsideRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Shares.PlanInside(r.Context(), q)
	if err != nil {
		writeShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// applyInside starts the reviewed job. Files come and go between the two,
// so the review holds as long as the share and its access are the same.
func (s *Server) applyInside(w http.ResponseWriter, r *http.Request) {
	var q shares.InsideRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if s.Jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "jobs", "jobs aren't available")
		return
	}
	cmd, err := s.Shares.InsideCommand(r.Context(), q)
	if err != nil {
		writeShareError(w, err)
		return
	}
	title, label := "Apply the access of "+q.Name+" to everything inside", "Add the share's access"
	if q.Undo {
		title, label = "Undo the last change of access inside "+q.Name, "Put the permissions back"
	}
	j, err := s.Jobs.SubmitDiskJob(r.Context(), jobs.DiskJob{Task: jobs.ShareAccess, Title: title, Disks: []string{"access of share " + q.Name},
		Steps: []jobs.Step{{Kind: "unit", Label: label, Cmd: cmd}}}, User(r.Context()))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), jobs.ErrInput.Error()+": "))
		return
	}
	writeJSON(w, http.StatusOK, j)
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
