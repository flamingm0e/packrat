package api

import (
	"errors"
	"log/slog"
	"mime"
	"net/http"

	"packrat/internal/computers"
	"packrat/internal/tz"
)

// The restic server other computers back up to (Phase 24, part 2).

func writeComputersError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, computers.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, computers.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", computers.Message(err))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

// getComputers: works in read-only mode.
func (s *Server) getComputers(w http.ResponseWriter, r *http.Request) {
	v, err := s.Computers.Read(r.Context())
	if err != nil {
		writeComputersError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		*computers.View
		TimeZone string `json:"time_zone"`
	}{v, tz.Name()})
}

// planComputers works in read-only mode: plans change nothing.
func (s *Server) planComputers(w http.ResponseWriter, r *http.Request) {
	var q computers.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Computers.Plan(r.Context(), q)
	if err != nil {
		writeComputersError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// applyComputers: a new login's password is in this answer only.
func (s *Server) applyComputers(w http.ResponseWriter, r *http.Request) {
	var q computers.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Computers.Apply(r.Context(), q)
	if err != nil {
		writeComputersError(w, err)
		return
	}
	slog.Info("restic server for other computers", "action", q.Action, "computer", q.Name, "ok", res.OK, "user", User(r.Context()))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}

// computersCertificate is the server's own certificate, to save on a
// computer. It isn't a secret.
func (s *Server) computersCertificate(w http.ResponseWriter, _ *http.Request) {
	b, err := s.Computers.Certificate()
	if err != nil {
		writeComputersError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": s.Computers.CertName()}))
	w.Write(b) //nolint:errcheck
}
