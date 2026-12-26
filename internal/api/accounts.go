package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"packrat/internal/accounts"
	"packrat/internal/auth"
)

func writeAccountError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, accounts.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), accounts.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Accounts.List(r.Context())
	if err != nil {
		writeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// planAccount works in read-only mode: plans change nothing.
func (s *Server) planAccount(w http.ResponseWriter, r *http.Request) {
	var q accounts.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	q.Password = "" // a plan never needs it
	pl, err := s.Accounts.Plan(r.Context(), q)
	if err != nil {
		writeAccountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyAccount(w http.ResponseWriter, r *http.Request) {
	var q accounts.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Accounts.Apply(r.Context(), q)
	if err != nil {
		writeAccountError(w, err)
		return
	}
	// Even after a step failed: part of the change may have been made.
	if s.Auth != nil {
		for _, n := range q.EndsSessions() {
			s.Auth.Sessions.DeleteRole(n, auth.RoleUser)
		}
	}
	// A deleted account's desktop and picture are set aside, so a new
	// account with the same name starts with the default (#330). Only once
	// the deletion worked; stopping managing an account keeps them.
	if res.OK && q.Kind == "user" && q.Action == "delete" && s.Auth != nil {
		for _, n := range q.EndsSessions() {
			if err := s.archiveDesktop(auth.RoleUser, n); err != nil {
				slog.Warn("a deleted account's desktop couldn't be set aside", "user", n, "err", err)
			}
		}
	}
	writeJSON(w, http.StatusOK, res)
}
