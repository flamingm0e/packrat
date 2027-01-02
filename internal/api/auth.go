package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/tz"
)

type ctxKey int

const localKey ctxKey = 1

// WithLocal marks a connection as coming from the local Unix socket
// (pkr on the box). packratd sets it via http.Server.ConnContext.
func WithLocal(ctx context.Context) context.Context { return context.WithValue(ctx, localKey, true) }

// IsLocal reports whether the request came over the local socket.
func IsLocal(ctx context.Context) bool { v, _ := ctx.Value(localKey).(bool); return v }

const sessionCookie = "packrat_session"

// Modes holds the current mode. ForcedReadOnly is set by --read-only and
// cannot be switched off at runtime.
type Modes struct {
	Store          *config.Store
	ForcedReadOnly bool

	mu   sync.RWMutex
	mode config.Mode
}

// Load reads the mode from packrat.toml.
func (m *Modes) Load() error {
	st, err := m.Store.Settings()
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.mode = st.Mode
	m.mu.Unlock()
	return nil
}

// Get returns the effective mode.
func (m *Modes) Get() config.Mode {
	if m.ForcedReadOnly {
		return config.ReadOnly
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.mode == "" {
		return config.ReadOnly
	}
	return m.mode
}

// Set writes the mode to packrat.toml.
func (m *Modes) Set(mode config.Mode) error {
	if m.ForcedReadOnly && mode != config.ReadOnly {
		return errors.New("packratd was started with --read-only; restart it without the flag to switch to managing")
	}
	if err := m.Store.SetMode(mode); err != nil {
		return err
	}
	m.mu.Lock()
	m.mode = mode
	m.mu.Unlock()
	return nil
}

// Auth bundles what the auth endpoints need.
type Auth struct {
	Store          *config.Store
	Sessions       *auth.Sessions
	Throttle       *auth.Throttle
	TOTPUsed       auth.TOTPGuard // codes already used to log in
	Hostname       string
	TLSFingerprint string
	Now            func() time.Time // for tests
}

// host is the current host name (it can change in setup), falling back
// to the one packratd started with.
func (a *Auth) host() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return a.Hostname
}

func (a *Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return tz.Now()
}

// public routes need no session.
func public(r *http.Request) bool {
	switch r.URL.Path {
	case "/api/v1/auth/state", "/api/v1/auth/login", "/api/v1/auth/logout",
		// first-run setup: these check the one-time setup code instead
		"/api/v1/setup/begin", "/api/v1/setup/admin", "/api/v1/recovery/begin",
		// a network change is kept with the token Apply gave out, from the
		// NAS's new address, where there's no session yet
		"/api/v1/network/confirm",
		// linking (owner, 2026-12-14): these check the link code instead
		"/api/v1/systems/hello", "/api/v1/systems/join":
		return true
	}
	return false
}

// guard enforces: local socket = trusted; otherwise a valid session, and
// for state-changing methods the X-Packrat header (CSRF protection: a
// cross-site page cannot send custom headers without a CORS preflight,
// which packratd never answers).
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsLocal(r.Context()) || s.Auth == nil {
			next.ServeHTTP(w, r)
			return
		}
		// a linked system, with the token this NAS gave it
		if tok, ok := bearer(r); ok && s.Systems != nil {
			s.servePeer(w, r, tok, next)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Packrat") == "" {
			writeError(w, http.StatusForbidden, "csrf", "missing X-Packrat header")
			return
		}
		if public(r) {
			next.ServeHTTP(w, r)
			return
		}
		if s.restoring(r) {
			ctx := context.WithValue(r.Context(), userKey, recoveryUser)
			next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, roleKey, auth.RoleAdmin)))
			return
		}
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "login_required", "log in first")
			return
		}
		ses, ok, err := s.sessionOf(c.Value)
		switch {
		case err != nil:
			writeError(w, http.StatusInternalServerError, "config", err.Error())
			return
		case !ok:
			writeError(w, http.StatusUnauthorized, "login_required", "your session has ended; log in again")
			return
		}
		if ses.Role != auth.RoleAdmin && !userRoute(r.URL.Path) {
			writeError(w, http.StatusForbidden, "admins_only", "your account can use Files only")
			return
		}
		ctx := context.WithValue(r.Context(), userKey, ses.User)
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, roleKey, ses.Role)))
	})
}

// sessionOf returns the session for a token, with its role, once it has
// checked that the account behind it may still log in: an admin account
// that still exists, or a managed share user who still has SMB access and
// isn't a service account. A session whose account no longer qualifies is
// ended (ok false). err: the accounts couldn't be read, so nothing is
// decided and the session stays.
func (s *Server) sessionOf(tok string) (auth.Session, bool, error) {
	ses, ok := s.Auth.Sessions.Get(tok, s.Auth.now())
	if !ok {
		return auth.Session{}, false, nil
	}
	admin, err := s.findUser(ses.User)
	if err != nil {
		return auth.Session{}, false, err
	}
	if ses.Role == "" {
		// Saved before roles were recorded: decide it the way it was
		// decided then, once, and keep it.
		ses.Role = auth.RoleUser
		if admin != nil {
			ses.Role = auth.RoleAdmin
		}
		s.Auth.Sessions.SetRole(tok, ses.Role)
	}
	valid := false
	switch ses.Role {
	case auth.RoleAdmin:
		valid = admin != nil
	case auth.RoleUser:
		if s.Accounts != nil {
			valid, err = s.Accounts.CanLogIn(ses.User)
			if err != nil {
				return auth.Session{}, false, err
			}
		}
	}
	if !valid {
		s.Auth.Sessions.Delete(tok)
		slog.Info("session ended: the account can no longer log in", "user", ses.User, "role", ses.Role)
		return auth.Session{}, false, nil
	}
	return ses, true, nil
}

// userRoute: what a share user's session may reach (Files, owner
// 2026-12-06). The folder picker for new shares is for admins.
func userRoute(p string) bool {
	return (strings.HasPrefix(p, "/api/v1/files/") && p != "/api/v1/files/folders") || strings.HasPrefix(p, "/api/v1/me/")
}

// Role is the session's role: admin, or user for a share user. pkr on the
// box, and a server without logins (tests), act as admin.
func (s *Server) Role(ctx context.Context) string {
	if IsLocal(ctx) || s.Auth == nil {
		return auth.RoleAdmin
	}
	if r, _ := ctx.Value(roleKey).(string); r == auth.RoleAdmin {
		return auth.RoleAdmin
	}
	return auth.RoleUser
}

const (
	userKey ctxKey = 2
	roleKey ctxKey = 3
)

// User returns the logged-in user, or "local" for the socket.
func User(ctx context.Context) string {
	if IsLocal(ctx) {
		return "local"
	}
	u, _ := ctx.Value(userKey).(string)
	return u
}

// changes wraps handlers that modify the system: refused in read-only mode.
func (s *Server) changes(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Modes != nil && s.Modes.Get() == config.ReadOnly {
			writeError(w, http.StatusConflict, "read_only", "Packrat is in read-only mode; switch to managing to apply changes")
			return
		}
		h(w, r)
	}
}

// localOnly wraps handlers that only pkr on the box may call.
func localOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !IsLocal(r.Context()) {
			writeError(w, http.StatusForbidden, "local_only", "run this with pkr on the NAS itself")
			return
		}
		h(w, r)
	}
}

func decode(r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 64<<10)
	return decodeNoLimit(r, v)
}

// decodeNoLimit decodes a JSON body whose size the caller limited.
func decodeNoLimit(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// AuthState is GET /api/v1/auth/state.
type AuthState struct {
	AdminExists bool   `json:"admin_exists"`
	Mode        string `json:"mode"`
	User        string `json:"user,omitempty"`
	// Role: admin, or user (a share user: sees only Files).
	Role     string `json:"role,omitempty"`
	Hostname string `json:"hostname"`
	// Theme is the admin's default theme (public: the login page uses it
	// when the browser has not chosen one).
	Theme string `json:"theme"`
	// Fonts is the font pair for everyone (public too: the login page).
	Fonts string `json:"fonts"`
	// TLSFingerprint lets the login page show the certificate to check.
	TLSFingerprint string `json:"tls_fingerprint,omitempty"`
	// Setup: "code" while there is no admin (the web wizard needs the
	// one-time setup code), "wizard" while first-run setup isn't finished.
	Setup string `json:"setup,omitempty"`
	// Start: "desktop" when the signed-in person opens the desktop on
	// signing in (owner, 2026-12-21; their desktop's start, or the
	// default's); absent for the classic view, or Files for a share user.
	Start string `json:"start,omitempty"`
}

// startOf is where signing in opens for this person: their own desktop's
// start, else the default desktop's.
func (s *Server) startOf(role, name string) string {
	v, err := s.desktopView(role, name)
	if err != nil || v.Desktop == nil {
		return ""
	}
	return v.Desktop.Start
}

func (s *Server) authState(w http.ResponseWriter, r *http.Request) {
	st := AuthState{Mode: string(s.Modes.Get()), Hostname: s.Auth.host(), Theme: config.Themes[0], Fonts: config.Fonts[0], TLSFingerprint: s.Auth.TLSFingerprint}
	if set, err := s.Auth.Store.Settings(); err == nil {
		st.Theme, st.Fonts = set.Appearance.Theme, set.Appearance.Fonts
	}
	users, err := s.Auth.Store.Users()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	st.AdminExists = len(users) > 0
	if s.Setup != nil {
		st.Setup = s.Setup.state(st.AdminExists)
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		if ses, ok, _ := s.sessionOf(c.Value); ok {
			st.User, st.Role = ses.User, ses.Role
			st.Start = s.startOf(ses.Role, ses.User)
		}
	}
	if IsLocal(r.Context()) {
		st.User, st.Role = "local", "admin"
	}
	if peerOf(r.Context()) != "" {
		st.User, st.Role = User(r.Context()), "admin"
	}
	writeJSON(w, http.StatusOK, st)
}

// LoginRequest is POST /api/v1/auth/login.
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Code     string `json:"code,omitempty"`
}

// clientAddr is who's asking. Behind the reverse proxy on the same box it
// is the address Caddy forwards (the last X-Forwarded-For, which Caddy
// adds), not 127.0.0.1: else everyone signing in through a proxied name
// shared one failed-login limit and one attempt at a time (2026-12-21).
// Only a request from the NAS itself is believed; as in internal/dav.
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if f := r.Header.Get("X-Forwarded-For"); f != "" {
			parts := strings.Split(f, ",")
			if p := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(p) != nil {
				return p
			}
		}
	}
	return host
}

// tryName is the account a failed login counts for (auth.Attempt.For).
func tryName(n string) string {
	if !validName(n) {
		return "?"
	}
	return n
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	a := s.Auth
	addr, now := clientAddr(r), a.now()
	try, wait := a.Throttle.Begin(addr, now)
	if try == nil {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "throttled", fmt.Sprintf("too many failed logins; try again in %d s", int(wait.Seconds())+1))
		return
	}
	defer try.Drop()
	var req LoginRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	try.For(tryName(req.Username))
	users, err := a.Store.Users()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	var user *config.User
	for i := range users {
		if users[i].Name == req.Username {
			user = &users[i]
		}
	}
	// Always run the hash check so timing doesn't reveal valid usernames.
	hash := "pbkdf2-sha256$600000$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if user != nil {
		hash = user.PasswordHash
	}
	// The slow admin check runs for every login, so timing doesn't tell
	// admin names, share users and unknown names apart.
	adminOK := auth.CheckPassword(hash, req.Password) && user != nil
	// A share user, with the SMB password (Files): a "user" session. The
	// check runs for admin names too (and the answer is dropped), so it
	// adds the same time to every login (#165).
	smbOK := false
	if s.Accounts != nil && validName(req.Username) {
		smbOK = s.Accounts.CheckSMBPassword(r.Context(), req.Username, req.Password)
	}
	shareUser := user == nil && smbOK
	if shareUser {
		try.OK()
		tok, err := a.Sessions.New(req.Username, auth.RoleUser, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "session", err.Error())
			return
		}
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		slog.Info("login", "user", req.Username, "role", "user", "addr", addr)
		writeJSON(w, http.StatusOK, loginResult{User: req.Username, Role: auth.RoleUser, Start: s.startOf(auth.RoleUser, req.Username)})
		return
	}
	if !adminOK {
		try.Fail(now)
		slog.Warn("failed login", "user", req.Username, "addr", addr)
		writeError(w, http.StatusUnauthorized, "bad_credentials", "wrong username or password")
		return
	}
	if user.TOTPSecret != "" {
		if req.Code == "" {
			writeError(w, http.StatusUnauthorized, "totp_required", "enter the 6-digit code from your authenticator app")
			return
		}
		if !a.TOTPUsed.Check(user.Name, user.TOTPSecret, req.Code, now) {
			try.Fail(now)
			writeError(w, http.StatusUnauthorized, "bad_totp", "that code is not valid")
			return
		}
	}
	try.OK()
	tok, err := a.Sessions.New(user.Name, auth.RoleAdmin, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "session", err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	slog.Info("login", "user", user.Name, "addr", addr)
	writeJSON(w, http.StatusOK, loginResult{User: user.Name, Start: s.startOf(auth.RoleAdmin, user.Name)})
}

// loginResult is POST /api/v1/auth/login's answer: Role is set for a
// share user; Start is "desktop" when signing in opens the desktop.
type loginResult struct {
	User  string `json:"user"`
	Role  string `json:"role,omitempty"`
	Start string `json:"start,omitempty"`
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.Auth.Sessions.Delete(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]string{})
}

// AccountRequest is used by the local admin endpoints.
type AccountRequest struct {
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	Secret   string `json:"secret,omitempty"`
	Code     string `json:"code,omitempty"`
	// Current: /me/totp/enable, when two-factor login is on already: a
	// code from the current authenticator (or Password instead).
	Current string `json:"current,omitempty"`
}

func (s *Server) findUser(name string) (*config.User, error) {
	users, err := s.Auth.Store.Users()
	if err != nil {
		return nil, err
	}
	for i := range users {
		if users[i].Name == name {
			return &users[i], nil
		}
	}
	return nil, nil
}

func validName(n string) bool {
	if n == "" || len(n) > 32 {
		return false
	}
	for _, r := range n {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// adminInit creates the first admin. Only over the local socket, and only
// while no account exists.
func (s *Server) adminInit(w http.ResponseWriter, r *http.Request) {
	var req AccountRequest
	if err := decode(r, &req); err != nil || !validName(req.Username) {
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
			writeError(w, http.StatusConflict, "admin_exists", "an admin account already exists; use pkr admin passwd to reset a password")
			return
		}
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	slog.Info("admin account created", "user", req.Username)
	writeJSON(w, http.StatusOK, map[string]string{"user": req.Username})
}

func (s *Server) adminPassword(w http.ResponseWriter, r *http.Request) {
	var req AccountRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	if !s.updateUser(w, req.Username, func(u *config.User) error { u.PasswordHash = hash; return nil }) {
		return
	}
	s.Auth.Sessions.DeleteRole(req.Username, auth.RoleAdmin)
	slog.Info("password changed", "user", req.Username)
	writeJSON(w, http.StatusOK, map[string]string{"user": req.Username})
}

func (s *Server) totpBegin(w http.ResponseWriter, r *http.Request) {
	var req AccountRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	if u, _ := s.findUser(req.Username); u == nil {
		writeError(w, http.StatusNotFound, "no_user", "no account "+req.Username)
		return
	}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "totp", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret, "url": auth.TOTPURL(secret, req.Username, s.Auth.host())})
}

func (s *Server) totpEnable(w http.ResponseWriter, r *http.Request) {
	var req AccountRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	if !auth.CheckTOTP(req.Secret, req.Code, s.Auth.now()) {
		writeError(w, http.StatusBadRequest, "bad_totp", "that code doesn't match; check the time on your phone and try again")
		return
	}
	if !s.updateUser(w, req.Username, func(u *config.User) error { u.TOTPSecret = req.Secret; return nil }) {
		return
	}
	s.Auth.Sessions.DeleteRole(req.Username, auth.RoleAdmin)
	slog.Info("TOTP enabled", "user", req.Username)
	writeJSON(w, http.StatusOK, map[string]string{"user": req.Username})
}

func (s *Server) totpDisable(w http.ResponseWriter, r *http.Request) {
	var req AccountRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	if !s.updateUser(w, req.Username, func(u *config.User) error { u.TOTPSecret = ""; return nil }) {
		return
	}
	slog.Info("TOTP disabled", "user", req.Username)
	writeJSON(w, http.StatusOK, map[string]string{"user": req.Username})
}

// updateUser changes one field of an account atomically, answering the
// request itself on failure.
func (s *Server) updateUser(w http.ResponseWriter, name string, change func(*config.User) error) bool {
	err := s.Auth.Store.UpdateUser(name, change)
	switch {
	case errors.Is(err, config.ErrNoUser):
		writeError(w, http.StatusNotFound, "no_user", "no account "+name)
		return false
	case err != nil:
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return false
	}
	return true
}

// ModeRequest is POST /api/v1/mode. Switching to managing needs
// confirm = "MANAGE", so it can't happen by accident.
type ModeRequest struct {
	Mode    string `json:"mode"`
	Confirm string `json:"confirm,omitempty"`
}

func (s *Server) getMode(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"mode": s.Modes.Get(), "forced_read_only": s.Modes.ForcedReadOnly})
}

func (s *Server) setMode(w http.ResponseWriter, r *http.Request) {
	var req ModeRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	mode := config.Mode(strings.TrimSpace(req.Mode))
	if mode == config.Managing && req.Confirm != "MANAGE" {
		writeError(w, http.StatusBadRequest, "confirm_required", `switching to managing needs confirm = "MANAGE"`)
		return
	}
	if err := s.Modes.Set(mode); err != nil {
		writeError(w, http.StatusConflict, "mode", err.Error())
		return
	}
	s.syncCopies()
	slog.Warn("mode changed", "mode", mode, "by", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"mode": s.Modes.Get()})
}
