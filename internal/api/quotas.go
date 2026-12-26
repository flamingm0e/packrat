package api

import (
	"errors"
	"net/http"

	"packrat/internal/quotas"
)

// ---- user quotas (ZFS) ----

func (s *Server) userQuotas(w http.ResponseWriter, r *http.Request) {
	us, err := s.Quotas.ForUser(r.Context(), r.PathValue("name"))
	if err != nil {
		writeQuotaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, us)
}

func (s *Server) quotaTotals(w http.ResponseWriter, r *http.Request) {
	t, err := s.Quotas.Totals(r.Context())
	if err != nil {
		writeQuotaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) shareSpace(w http.ResponseWriter, r *http.Request) {
	sp, err := s.Quotas.ForShare(r.Context(), r.PathValue("name"))
	if err != nil {
		writeQuotaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sp)
}

func (s *Server) planQuota(w http.ResponseWriter, r *http.Request) {
	var q quotas.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.Quotas.PlanChange(r.Context(), q)
	if err != nil {
		writeQuotaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyQuota(w http.ResponseWriter, r *http.Request) {
	var q quotas.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	log, err := s.Quotas.Apply(r.Context(), q)
	if err != nil {
		writeQuotaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"log": log})
}

func writeQuotaError(w http.ResponseWriter, err error) {
	if errors.Is(err, quotas.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, quotas.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
