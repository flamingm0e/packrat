package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"packrat/internal/network"
)

func writeNetworkError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, network.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, network.ErrToken):
		writeError(w, http.StatusForbidden, "bad_token", err.Error())
	case errors.Is(err, network.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), network.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) getNetwork(w http.ResponseWriter, r *http.Request) {
	ov, err := s.NetConfig.Overview(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) planNetwork(w http.ResponseWriter, r *http.Request) {
	var q network.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	q.Via = r.Host
	pl, err := s.NetConfig.Plan(r.Context(), q)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyNetwork(w http.ResponseWriter, r *http.Request) {
	var q network.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	q.Via = r.Host
	res, err := s.NetConfig.Apply(r.Context(), q)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	slog.Info("network change", "action", q.Action, "interface", res.Plan.Interface, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, res)
}

// confirmNetwork keeps a waiting change. It's public: the confirmation
// proves the NAS answers at its new address, where the browser has no
// session yet. The token from Apply is the proof.
func (s *Server) confirmNetwork(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Token string `json:"token"`
	}
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	p, err := s.NetConfig.Confirm(r.Context(), q.Token)
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	slog.Info("network change kept", "addr", clientAddr(r))
	writeJSON(w, http.StatusOK, p)
}

// keepNetwork keeps a waiting change for a logged-in user: a session
// where the NAS answers now proves the change works, as the token does
// (the browser at a new address never saw the token).
func (s *Server) keepNetwork(w http.ResponseWriter, r *http.Request) {
	p, err := s.NetConfig.Keep(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	slog.Info("network change kept", "user", User(r.Context()), "addr", clientAddr(r))
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) undoNetwork(w http.ResponseWriter, r *http.Request) {
	p, err := s.NetConfig.Undo(r.Context())
	if err != nil {
		writeNetworkError(w, err)
		return
	}
	slog.Info("network change undone", "user", User(r.Context()))
	writeJSON(w, http.StatusOK, p)
}
