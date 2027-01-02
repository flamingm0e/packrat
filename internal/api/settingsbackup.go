package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"packrat/internal/auth"
	"packrat/internal/restic"
)

// The backup of this NAS's settings (Phase 18 part 1): package restic's
// settings.go. A run is a job (POST /api/v1/jobs, task restic), one for
// each repository.

func (s *Server) settingsBackup(w http.ResponseWriter, r *http.Request) {
	v, err := s.Restic.SettingsRead(r.Context(), r.URL.Query().Get("fresh") == "1")
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// planSettingsBackup works in read-only mode: plans change nothing.
func (s *Server) planSettingsBackup(w http.ResponseWriter, r *http.Request) {
	var q restic.SettingsRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Restic.PlanSettings(r.Context(), q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applySettingsBackup(w http.ResponseWriter, r *http.Request) {
	var q restic.SettingsRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Restic.ApplySettings(r.Context(), q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	slog.Info("settings backup", "action", q.Action, "repositories", q.Repositories, "systems", q.Systems, "user", User(r.Context()), "ok", res.OK)
	if res.OK {
		go s.Restic.TellLinked(context.WithoutCancel(r.Context()))
	}
	writeJSON(w, http.StatusOK, res)
}

// SheetRequest is POST /api/v1/settings-backup/sheet.
type SheetRequest struct {
	Password string `json:"password,omitempty"`
	Code     string `json:"code,omitempty"`
}

// settingsSheet shows the recovery sheet. It holds the passwords to every
// secret here, so a session isn't enough: the admin's password, and the
// code when two-factor login is on, throttled like a login. pkr on the box
// is asked for neither: who may use it can already read those files, or
// set the admin's password.
func (s *Server) settingsSheet(w http.ResponseWriter, r *http.Request) {
	var q SheetRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	if !IsLocal(r.Context()) && s.Auth != nil && !s.reauth(w, r, q.Password, q.Code) {
		return
	}
	sh, err := s.Restic.SettingsSheet(r.Context())
	if err != nil {
		writeResticError(w, err)
		return
	}
	slog.Info("the recovery sheet was shown", "user", User(r.Context()), "addr", clientAddr(r))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, sh)
}

// reauth checks that the signed-in admin is who's asking. It answers the
// request itself when not.
func (s *Server) reauth(w http.ResponseWriter, r *http.Request, password, code string) bool {
	if peerOf(r.Context()) != "" {
		writeError(w, http.StatusForbidden, "not_linked", "open this NAS's own page for the recovery sheet: it asks for your password there")
		return false
	}
	a, now, name, addr := s.Auth, s.Auth.now(), User(r.Context()), clientAddr(r)
	try, wait := a.Throttle.Begin(addr, now)
	if try == nil {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "throttled", fmt.Sprintf("too many failed attempts; try again in %d s", int(wait.Seconds())+1))
		return false
	}
	defer try.Drop()
	try.For(name)
	user, err := s.findUser(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return false
	}
	if user == nil || !auth.CheckPassword(user.PasswordHash, password) {
		try.Fail(now)
		slog.Warn("wrong password for the recovery sheet", "user", name, "addr", addr)
		writeError(w, http.StatusUnauthorized, "bad_reauth", "that isn't your password")
		return false
	}
	if user.TOTPSecret != "" {
		if code == "" {
			writeError(w, http.StatusUnauthorized, "totp_required", "enter the 6-digit code from your authenticator app")
			return false
		}
		if !a.TOTPUsed.Check(name, user.TOTPSecret, code, now) {
			try.Fail(now)
			slog.Warn("wrong two-factor code for the recovery sheet", "user", name, "addr", addr)
			writeError(w, http.StatusUnauthorized, "bad_totp", "that code is not valid")
			return false
		}
	}
	try.OK()
	return true
}

// settingsSheetSaved records that the sheet with this hash was printed or
// saved, so the page can say when it no longer matches.
func (s *Server) settingsSheetSaved(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Hash string `json:"hash"`
	}
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	if err := s.Restic.SheetSaved(r.Context(), q.Hash); err != nil {
		writeResticError(w, err)
		return
	}
	slog.Info("the recovery sheet was saved", "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]string{})
}
