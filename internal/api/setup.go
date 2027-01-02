package api

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/system"
	"packrat/internal/tz"
)

// Setup holds first-run setup's one-time code (owner decision 2026-12-04,
// "First-run setup"). While no admin account exists, the web wizard needs
// this code to create one, so nobody else on the network can claim a fresh
// NAS. packratd logs it at start; `pkr setup code` shows it on the box.
// It lives only in memory and is gone once the admin exists.
type Setup struct {
	Store *config.Store

	mu   sync.Mutex
	code string
}

const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // no 0/O, 1/I

// Code returns the setup code, making one if needed. It is "" once an
// admin account exists.
func (s *Setup) Code() (string, error) {
	users, err := s.Store.Users()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(users) > 0 {
		s.code = ""
		return "", nil
	}
	if s.code == "" {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		for i := range b {
			b[i] = codeAlphabet[int(b[i])%len(codeAlphabet)]
		}
		s.code = string(b[:4]) + "-" + string(b[4:])
	}
	return s.code, nil
}

// check compares a typed code, ignoring case, spaces and hyphens.
func (s *Setup) check(typed string) bool {
	norm := func(c string) string {
		return strings.Map(func(r rune) rune {
			if r == '-' || r == ' ' {
				return -1
			}
			return r
		}, strings.ToUpper(strings.TrimSpace(c)))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code != "" && subtle.ConstantTimeCompare([]byte(norm(typed)), []byte(norm(s.code))) == 1
}

func (s *Setup) clear() {
	s.mu.Lock()
	s.code = ""
	s.mu.Unlock()
}

// state is AuthState.Setup: "code" while there is no admin, "wizard"
// while a wizard-made admin hasn't finished, "" otherwise.
func (s *Setup) state(adminExists bool) string {
	if !adminExists {
		return "code"
	}
	st, err := s.Store.Setup()
	if err == nil && st.Started && !st.Done {
		return "wizard"
	}
	return ""
}

// SetupRequest is POST /api/v1/setup/begin and /api/v1/setup/admin.
type SetupRequest struct {
	Code     string `json:"code"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

// setupCode checks the code with the login throttle; it answers the
// request itself on failure.
func (s *Server) setupCode(w http.ResponseWriter, r *http.Request, req *SetupRequest) bool {
	a := s.Auth
	addr, now := clientAddr(r), a.now()
	try, wait := a.Throttle.Begin(addr, now)
	if try == nil {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "throttled", fmt.Sprintf("too many wrong codes; try again in %d s", int(wait.Seconds())+1))
		return false
	}
	defer try.Drop()
	try.For("setup code")
	if err := decode(r, req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return false
	}
	code, err := s.Setup.Code()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return false
	}
	if code == "" {
		writeError(w, http.StatusConflict, "admin_exists", "this NAS already has an admin account; log in instead")
		return false
	}
	if !s.Setup.check(req.Code) {
		try.Fail(now)
		slog.Warn("wrong setup code", "addr", addr)
		writeError(w, http.StatusUnauthorized, "bad_code", "that setup code is not right; check the code on the NAS (sudo pkr setup code)")
		return false
	}
	try.OK()
	return true
}

// setupBegin checks the code and returns what the welcome step shows.
func (s *Server) setupBegin(w http.ResponseWriter, r *http.Request) {
	var req SetupRequest
	if !s.setupCode(w, r, &req) {
		return
	}
	if s.System == nil {
		writeJSON(w, http.StatusOK, system.View{})
		return
	}
	v, err := s.System.Read(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// setupAdmin creates the first admin with the code and logs it in.
func (s *Server) setupAdmin(w http.ResponseWriter, r *http.Request) {
	var req SetupRequest
	if !s.setupCode(w, r, &req) {
		return
	}
	if !validName(req.Username) {
		writeError(w, http.StatusBadRequest, "bad_request", "username: 1–32 characters a–z, 0–9, - _ .")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	if err := s.Auth.Store.CreateFirstUser(config.User{Name: req.Username, Role: "admin", PasswordHash: hash}); err != nil {
		if errors.Is(err, config.ErrUsersExist) {
			writeError(w, http.StatusConflict, "admin_exists", "this NAS already has an admin account; log in instead")
			return
		}
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	s.Setup.clear()
	if err := s.Auth.Store.SaveSetup(config.Setup{Started: true}); err != nil {
		slog.Warn("saving setup state", "err", err)
	}
	a := s.Auth
	tok, err := a.Sessions.New(req.Username, auth.RoleAdmin, a.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "session", err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	slog.Info("admin account created by first-run setup", "user", req.Username, "addr", clientAddr(r))
	writeJSON(w, http.StatusOK, map[string]string{"user": req.Username})
}

// setupFinish marks setup done (also in read-only mode: it is Packrat's
// own state). Skipping the wizard finishes it too.
func (s *Server) setupFinish(w http.ResponseWriter, r *http.Request) {
	st := config.Setup{Started: true, Done: true, Finished: tz.Now().UTC().Format(time.RFC3339)}
	if err := s.Auth.Store.SaveSetup(st); err != nil {
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	slog.Info("first-run setup finished", "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"done": true})
}

// setupShowCode is `pkr setup code`, on the box only.
func (s *Server) setupShowCode(w http.ResponseWriter, r *http.Request) {
	code, err := s.Setup.Code()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	if code == "" {
		writeError(w, http.StatusConflict, "admin_exists", "an admin account already exists, so there is no setup code; log in instead")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"code": code})
}

// meTOTPBegin / meTOTPEnable turn on two-factor login for the logged-in
// account itself (the setup wizard's admin step). Other sessions stay.
// Only an admin session may: a share user's session with an admin's name
// is not that admin.
func (s *Server) meTOTPBegin(w http.ResponseWriter, r *http.Request) {
	name := User(r.Context())
	if u, _ := s.findUser(name); u == nil || s.Role(r.Context()) != auth.RoleAdmin {
		writeError(w, http.StatusNotFound, "no_user", "log in with an admin account first")
		return
	}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "totp", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret, "url": auth.TOTPURL(secret, name, s.Auth.host())})
}

func (s *Server) meTOTPEnable(w http.ResponseWriter, r *http.Request) {
	var req AccountRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	name := User(r.Context())
	if s.Role(r.Context()) != auth.RoleAdmin {
		writeError(w, http.StatusNotFound, "no_user", "log in with an admin account first")
		return
	}
	a, now := s.Auth, s.Auth.now()
	user, err := s.findUser(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	if user == nil {
		writeError(w, http.StatusNotFound, "no_user", "log in with an admin account first")
		return
	}
	if user.TOTPSecret == "" {
		// the code counts as used: it can't log in again in its window
		if !a.TOTPUsed.Check(name, req.Secret, req.Code, now) {
			writeError(w, http.StatusBadRequest, "bad_totp", "that code doesn't match; check the time on your phone and try again")
			return
		}
	} else {
		// Two-factor login is on: replacing it needs more than the session
		// (#163), or a stolen session could lock the owner out. The current
		// code (once only) or the password, throttled like a login.
		if !auth.CheckTOTP(req.Secret, req.Code, now) {
			writeError(w, http.StatusBadRequest, "bad_totp", "that code doesn't match; check the time on your phone and try again")
			return
		}
		if req.Current == "" && req.Password == "" {
			writeError(w, http.StatusBadRequest, "reauth_required", "two-factor login is already on: enter the current 6-digit code from your authenticator app, or your password, to replace it")
			return
		}
		addr := clientAddr(r)
		try, wait := a.Throttle.Begin(addr, now)
		if try == nil {
			w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
			writeError(w, http.StatusTooManyRequests, "throttled", fmt.Sprintf("too many failed attempts; try again in %d s", int(wait.Seconds())+1))
			return
		}
		defer try.Drop()
		try.For(name)
		ok := false
		if req.Current != "" {
			ok = a.TOTPUsed.Check(name, user.TOTPSecret, req.Current, now)
		} else {
			ok = auth.CheckPassword(user.PasswordHash, req.Password)
		}
		if !ok {
			try.Fail(now)
			slog.Warn("failed attempt to replace two-factor login", "user", name, "addr", addr)
			writeError(w, http.StatusUnauthorized, "bad_reauth", "that isn't your current code or password")
			return
		}
		try.OK()
		a.TOTPUsed.Check(name, req.Secret, req.Code, now) // the new code is used too
	}
	if !s.updateUser(w, name, func(u *config.User) error { u.TOTPSecret = req.Secret; return nil }) {
		return
	}
	slog.Info("TOTP enabled", "user", name)
	writeJSON(w, http.StatusOK, map[string]string{"user": name})
}

// ---- system settings ---------------------------------------------------

func writeSystemError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, system.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, system.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), system.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) getSystem(w http.ResponseWriter, r *http.Request) {
	v, err := s.System.Read(r.Context())
	if err != nil {
		writeSystemError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// planSystem works in read-only mode: plans change nothing.
func (s *Server) planSystem(w http.ResponseWriter, r *http.Request) {
	var q system.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.System.Plan(r.Context(), q)
	if err != nil {
		writeSystemError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applySystem(w http.ResponseWriter, r *http.Request) {
	var q system.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.System.Apply(r.Context(), q)
	if err != nil {
		writeSystemError(w, err)
		return
	}
	slog.Info("system change", "hostname", q.Hostname, "time_zone", q.TimeZone, "start", q.Start, "user", User(r.Context()), "ok", res.OK)
	writeJSON(w, http.StatusOK, res)
}

// PasswordRequest is POST /api/v1/me/password.
type PasswordRequest struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

// mePassword changes the logged-in account's own password (owner,
// 2026-12-11): an admin's Packrat password, or a share user's SMB
// password (which is also their web login). The current password is
// checked and throttled like a login. The account's other sessions end;
// this one stays. On the box, pkr admin passwd and pkr user passwd do it.
func (s *Server) mePassword(w http.ResponseWriter, r *http.Request) {
	if IsLocal(r.Context()) {
		writeError(w, http.StatusBadRequest, "local", "on the NAS, use pkr admin passwd NAME (an admin) or pkr user passwd NAME (a share user)")
		return
	}
	var req PasswordRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	name, role := User(r.Context()), s.Role(r.Context())
	if len(req.New) < auth.MinPasswordLength || strings.ContainsAny(req.New, "\n\r") {
		writeError(w, http.StatusBadRequest, "weak_password", fmt.Sprintf("the new password needs at least %d characters, on one line", auth.MinPasswordLength))
		return
	}
	if role == auth.RoleUser && s.Modes != nil && s.Modes.Get() == config.ReadOnly {
		writeError(w, http.StatusConflict, "read_only", "Packrat is in read-only mode, so it can't change SMB passwords; ask an admin")
		return
	}
	a, now := s.Auth, s.Auth.now()
	addr := clientAddr(r)
	try, wait := a.Throttle.Begin(addr, now)
	if try == nil {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "throttled", fmt.Sprintf("too many failed attempts; try again in %d s", int(wait.Seconds())+1))
		return
	}
	defer try.Drop()
	try.For(name)
	var user *config.User
	ok := false
	if role == auth.RoleAdmin {
		var err error
		if user, err = s.findUser(name); err != nil {
			writeError(w, http.StatusInternalServerError, "config", err.Error())
			return
		}
		ok = user != nil && auth.CheckPassword(user.PasswordHash, req.Current)
	} else if s.Accounts != nil {
		ok = s.Accounts.CheckSMBPassword(r.Context(), name, req.Current)
	}
	if !ok {
		try.Fail(now)
		slog.Warn("failed password change", "user", name, "addr", addr)
		writeError(w, http.StatusUnauthorized, "bad_reauth", "that isn't your current password")
		return
	}
	try.OK()
	if role == auth.RoleAdmin {
		hash, err := auth.HashPassword(req.New)
		if err != nil {
			writeError(w, http.StatusBadRequest, "weak_password", err.Error())
			return
		}
		if !s.updateUser(w, name, func(u *config.User) error { u.PasswordHash = hash; return nil }) {
			return
		}
	} else if err := s.Accounts.SetOwnSMBPassword(r.Context(), name, req.New); err != nil {
		writeError(w, http.StatusInternalServerError, "smbpasswd", err.Error())
		return
	}
	keep := ""
	if c, err := r.Cookie(sessionCookie); err == nil {
		keep = c.Value
	}
	ended := a.Sessions.DeleteOthers(name, role, keep)
	slog.Info("own password changed", "user", name, "role", role, "ended_sessions", ended)
	writeJSON(w, http.StatusOK, map[string]any{"user": name, "ended": ended})
}
