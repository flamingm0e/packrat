package api

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"packrat/internal/spindown"
)

// Spinning idle disks down (Phase 22): the time per pool or single disk,
// and Spin down now.

// SpindownRequest is POST /api/v1/pools/{pool}/spindown and
// /api/v1/disks/{disk}/spindown.
type SpindownRequest struct {
	// AfterMinutes saves the time: 0 (never), 10, 20, 30, 60 or 120. Left
	// out for a disk: spin it down now.
	AfterMinutes *int `json:"after_minutes,omitempty"`
	DryRun       bool `json:"dry_run,omitempty"`
}

func (s *Server) getSpindown(w http.ResponseWriter, r *http.Request) {
	o, err := s.Spindown.Overview(r.Context())
	if err != nil {
		writeSpindownError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

// spindownChange decodes the request, and refuses it in read-only mode
// unless it's a dry run.
func (s *Server) spindownChange(do func(r *http.Request, q SpindownRequest) (*spindown.Result, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q SpindownRequest
		if err := decode(r, &q); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid request: "+err.Error())
			return
		}
		run := func(w http.ResponseWriter, r *http.Request) {
			res, err := do(r, q)
			if err != nil {
				writeSpindownError(w, err)
				return
			}
			if !q.DryRun {
				slog.Info("spin-down", "what", res.Message, "user", User(r.Context()))
			}
			writeJSON(w, http.StatusOK, res)
		}
		if !q.DryRun {
			run = s.changes(run)
		}
		run(w, r)
	}
}

func (s *Server) spindownPool(r *http.Request, q SpindownRequest) (*spindown.Result, error) {
	if q.AfterMinutes == nil {
		return nil, errNoTime
	}
	return s.Spindown.SetPool(r.Context(), r.PathValue("pool"), *q.AfterMinutes, q.DryRun)
}

func (s *Server) spindownDisk(r *http.Request, q SpindownRequest) (*spindown.Result, error) {
	if q.AfterMinutes == nil {
		return s.Spindown.SleepNow(r.Context(), r.PathValue("disk"), q.DryRun)
	}
	return s.Spindown.SetDisk(r.Context(), r.PathValue("disk"), *q.AfterMinutes, q.DryRun)
}

var errNoTime = fmt.Errorf("%w: after_minutes is missing", spindown.ErrInput)

func writeSpindownError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, spindown.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", spindown.Message(err))
	case errors.Is(err, spindown.ErrRefused):
		writeError(w, http.StatusConflict, "refused", spindown.Message(err))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}
