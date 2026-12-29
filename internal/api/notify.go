package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"packrat/internal/config"
	"packrat/internal/notify"
)

func writeNotifyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, notify.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), notify.ErrInput.Error()+": "))
	case errors.Is(err, notify.ErrNoChannel):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

// notifyDone answers a settings change with the new overview.
func (s *Server) notifyDone(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		writeNotifyError(w, err)
		return
	}
	ov, err := s.Notify.Overview()
	if err != nil {
		writeNotifyError(w, err)
		return
	}
	seenBy(r, ov.Open)
	seenBy(r, ov.History)
	writeJSON(w, http.StatusOK, ov)
}

// seenBy takes the log's lines out of the alerts for a system that may only
// watch this one (Q70).
func seenBy(r *http.Request, as []*notify.Alert) {
	if watching(r.Context()) {
		for i, a := range as {
			as[i] = a.WithoutLines()
		}
	}
}

func (s *Server) notifications(w http.ResponseWriter, r *http.Request) { s.notifyDone(w, r, nil) }

func (s *Server) saveChannel(w http.ResponseWriter, r *http.Request) {
	var c config.Channel
	if err := decode(r, &c); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.notifyDone(w, r, s.Notify.SaveChannel(c))
}

func (s *Server) enableChannel(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(r, &b); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.notifyDone(w, r, s.Notify.SetEnabled(r.PathValue("kind"), b.Enabled))
}

func (s *Server) removeChannel(w http.ResponseWriter, r *http.Request) {
	s.notifyDone(w, r, s.Notify.RemoveChannel(r.PathValue("kind")))
}

func (s *Server) testChannel(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Channel string `json:"channel"`
		// Draft: a channel to test without saving it (first-run setup)
		Draft *config.Channel `json:"draft"`
	}
	if err := decode(r, &b); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	var a *notify.Alert
	var err error
	if b.Draft != nil {
		a, err = s.Notify.TestDraft(r.Context(), *b.Draft)
	} else {
		a, err = s.Notify.Test(r.Context(), b.Channel)
	}
	if err != nil {
		writeNotifyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

type heartbeatRequest struct {
	Address string `json:"address"`
}

// setHeartbeat turns the heartbeat on, or changes its address.
func (s *Server) setHeartbeat(w http.ResponseWriter, r *http.Request) {
	var b heartbeatRequest
	if err := decode(r, &b); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.notifyDone(w, r, s.Notify.SetHeartbeat(b.Address))
}

func (s *Server) heartbeatOff(w http.ResponseWriter, r *http.Request) {
	s.notifyDone(w, r, s.Notify.HeartbeatOff())
}

// testHeartbeat makes a call now and answers with what came of it.
func (s *Server) testHeartbeat(w http.ResponseWriter, r *http.Request) {
	var b heartbeatRequest
	if err := decode(r, &b); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	call, err := s.Notify.TestHeartbeat(r.Context(), b.Address)
	if err != nil {
		writeNotifyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, call)
}

func (s *Server) setRule(w http.ResponseWriter, r *http.Request) {
	var rule config.Rule
	if err := decode(r, &rule); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.notifyDone(w, r, s.Notify.SetRule(rule))
}

func (s *Server) setQuiet(w http.ResponseWriter, r *http.Request) {
	var q config.QuietHours
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.notifyDone(w, r, s.Notify.SetQuiet(q))
}

func (s *Server) pause(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Minutes int `json:"minutes"`
	}
	if err := decode(r, &b); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.notifyDone(w, r, s.Notify.Pause(b.Minutes))
}

// dismissAlert takes an open alert off the open alerts.
func (s *Server) dismissAlert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid alert id")
		return
	}
	user := User(r.Context())
	if user == "local" {
		user = "pkr on the NAS"
	}
	a, err := s.Notify.Dismiss(id, user)
	if err != nil {
		writeNotifyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) alerts(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	h, err := s.Notify.HistoryBefore(limit, before)
	if err != nil {
		writeNotifyError(w, err)
		return
	}
	seenBy(r, h)
	writeJSON(w, http.StatusOK, map[string]any{"alerts": h})
}
