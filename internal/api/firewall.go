package api

import (
	"errors"
	"net/http"

	"packrat/internal/firewall"
)

// planFirewall shows a firewall change (turn on or off, keep, LAN only);
// it changes nothing and works in read-only mode.
func (s *Server) planFirewall(w http.ResponseWriter, r *http.Request) {
	var q firewall.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	c, err := s.FirewallPlan(r.Context(), q)
	if err != nil {
		writeFirewallError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// applyFirewall makes a reviewed change (managing mode).
func (s *Server) applyFirewall(w http.ResponseWriter, r *http.Request) {
	var q firewall.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := s.FirewallApply(r.Context(), q)
	if err != nil {
		writeFirewallError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeFirewallError(w http.ResponseWriter, err error) {
	if errors.Is(err, firewall.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, firewall.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
