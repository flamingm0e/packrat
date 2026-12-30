package api

import (
	"errors"
	"net/http"

	"packrat/internal/proxy"
)

// ---- the reverse proxy (Network) ----

func (s *Server) getProxy(w http.ResponseWriter, r *http.Request) {
	st, err := s.Proxy.Read(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) planProxy(w http.ResponseWriter, r *http.Request) {
	var q proxy.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.Proxy.PlanChange(r.Context(), q)
	if err != nil {
		writeProxyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyProxy(w http.ResponseWriter, r *http.Request) {
	var q proxy.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	res, err := s.Proxy.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writeProxyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// getProxyPeople lists Pocket ID's groups and people, for a name's sign-in.
func (s *Server) getProxyPeople(w http.ResponseWriter, r *http.Request) {
	d, err := s.Proxy.People(r.Context())
	if err != nil {
		writeProxyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// proxyRoot serves Caddy's root certificate, for devices to trust the
// home-only names.
func (s *Server) proxyRoot(w http.ResponseWriter, r *http.Request) {
	b, err := s.Proxy.RootCA()
	if err != nil {
		writeProxyError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="packrat-proxy-root.crt"`)
	w.Write(b) //nolint:errcheck
}

// setProxyDNS sets up (or turns off) the DNS provider that proves names.
func (s *Server) setProxyDNS(w http.ResponseWriter, r *http.Request) {
	var q proxy.DNSRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	if err := s.Proxy.SetDNS(r.Context(), q); err != nil {
		writeProxyError(w, err)
		return
	}
	s.getProxy(w, r)
}

// renewProxy asks for a name's certificate now (proved with DNS), even
// if the last attempt failed lately. It answers at once: the attempt
// shows in the name's state.
func (s *Server) renewProxy(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Name string `json:"name"`
	}
	if err := decode(r, &q); err != nil || q.Name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "give the name")
		return
	}
	if err := s.Proxy.Retry(q.Name); err != nil {
		writeProxyError(w, err)
		return
	}
	s.getProxy(w, r)
}

func writeProxyError(w http.ResponseWriter, err error) {
	if errors.Is(err, proxy.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, proxy.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
