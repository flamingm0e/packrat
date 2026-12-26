package api

import (
	"errors"
	"net/http"

	"packrat/internal/ddns"
	"packrat/internal/wireguard"
)

// ---- WireGuard (Network › Remote access) ----

func (s *Server) getWireGuard(w http.ResponseWriter, r *http.Request) {
	st, err := s.WireGuard.Read(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) planWireGuard(w http.ResponseWriter, r *http.Request) {
	var q wireguard.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.WireGuard.PlanChange(r.Context(), q)
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyWireGuard(w http.ResponseWriter, r *http.Request) {
	var q wireguard.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := s.WireGuard.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- WireGuard connections to other sites ----

func (s *Server) getWGConnections(w http.ResponseWriter, r *http.Request) {
	st, err := s.WireGuard.ReadConnections(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) planWGConnection(w http.ResponseWriter, r *http.Request) {
	var q wireguard.ConnRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.WireGuard.PlanConnection(r.Context(), q)
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyWGConnection(w http.ResponseWriter, r *http.Request) {
	var q wireguard.ConnRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := s.WireGuard.ApplyConnection(r.Context(), q, User(r.Context()))
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- dynamic DNS ----

func (s *Server) getDDNS(w http.ResponseWriter, r *http.Request) {
	v, err := s.DDNS.Read()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) setDDNS(w http.ResponseWriter, r *http.Request) {
	var q ddns.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	v, err := s.DDNS.Set(r.Context(), q)
	if err != nil {
		writeRemoteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) updateDDNS(w http.ResponseWriter, r *http.Request) {
	s.DDNS.Check(r.Context(), true)
	s.getDDNS(w, r)
}

func (s *Server) offDDNS(w http.ResponseWriter, r *http.Request) {
	if err := s.DDNS.Off(r.Context()); err != nil {
		writeRemoteError(w, err)
		return
	}
	s.getDDNS(w, r)
}

func writeRemoteError(w http.ResponseWriter, err error) {
	if errors.Is(err, wireguard.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, wireguard.ErrInput) || errors.Is(err, ddns.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
