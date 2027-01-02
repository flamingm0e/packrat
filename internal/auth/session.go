package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"log/slog"
	"net"
	"sync"
	"time"

	"packrat/internal/tz"
)

// Roles a session is created with. A session keeps its role for life: a
// share user's session never becomes an admin's because an admin account
// with the same name appears later.
const (
	RoleAdmin = "admin"
	RoleUser  = "user" // a share user (Files only)
)

// Session is one logged-in browser.
type Session struct {
	User string
	// Role is RoleAdmin or RoleUser; "" for a session saved before roles
	// were recorded (the caller decides it once and pins it with SetRole).
	Role    string
	Created time.Time
	Seen    time.Time
	saved   time.Time // when Seen was last written to the database
}

// Sessions keeps the logged-in browsers. With a DB they survive a restart
// of packratd (owner decision 2026-12-05: upgrades no longer log everyone
// out); only a hash of each token is stored, so a copy of the database
// can't be used to log in.
type Sessions struct {
	Idle     time.Duration // default 12h without activity
	Absolute time.Duration // default 7 days
	// DB keeps sessions across restarts (packrat.db; nil: memory only).
	DB *sql.DB

	mu     sync.Mutex
	m      map[string]*Session // by token hash
	loaded bool
}

func (s *Sessions) limits() (time.Duration, time.Duration) {
	idle, abs := s.Idle, s.Absolute
	if idle == 0 {
		idle = 12 * time.Hour
	}
	if abs == 0 {
		abs = 7 * 24 * time.Hour
	}
	return idle, abs
}

func tokenHash(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

// load reads the saved sessions once (s.mu held).
func (s *Sessions) load(now time.Time) {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.m == nil {
		s.m = map[string]*Session{}
	}
	if s.DB == nil {
		return
	}
	if _, err := s.DB.Exec(`CREATE TABLE IF NOT EXISTS sessions (hash TEXT PRIMARY KEY, user TEXT NOT NULL, created INTEGER NOT NULL, seen INTEGER NOT NULL)`); err != nil {
		slog.Warn("sessions: can't keep them across restarts", "err", err)
		return
	}
	// Databases from before roles were recorded: add the column (an error
	// here only means it's there already).
	_, _ = s.DB.Exec(`ALTER TABLE sessions ADD COLUMN role TEXT NOT NULL DEFAULT ''`)
	idle, abs := s.limits()
	_, _ = s.DB.Exec(`DELETE FROM sessions WHERE seen < ? OR created < ?`, now.Add(-idle).Unix(), now.Add(-abs).Unix())
	rows, err := s.DB.Query(`SELECT hash, user, role, created, seen FROM sessions`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var h, u, role string
		var c, seen int64
		if rows.Scan(&h, &u, &role, &c, &seen) == nil {
			s.m[h] = &Session{User: u, Role: role, Created: time.Unix(c, 0).In(tz.Local()), Seen: time.Unix(seen, 0).In(tz.Local()), saved: time.Unix(seen, 0).In(tz.Local())}
		}
	}
}

func (s *Sessions) exec(q string, args ...any) {
	if s.DB == nil {
		return
	}
	if _, err := s.DB.Exec(q, args...); err != nil {
		slog.Warn("sessions", "err", err)
	}
}

// New creates a session for user with role (RoleAdmin or RoleUser) and
// returns its token.
func (s *Sessions) New(user, role string, now time.Time) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load(now)
	h := tokenHash(tok)
	s.m[h] = &Session{User: user, Role: role, Created: now, Seen: now, saved: now}
	s.exec(`INSERT OR REPLACE INTO sessions (hash, user, role, created, seen) VALUES (?, ?, ?, ?, ?)`, h, user, role, now.Unix(), now.Unix())
	return tok, nil
}

// Get returns the session for a token and refreshes its idle timer (saved
// at most once a minute).
func (s *Sessions) Get(tok string, now time.Time) (Session, bool) {
	return s.lookup(tok, now, true)
}

// Peek checks a long-lived connection without keeping an idle login alive.
func (s *Sessions) Peek(tok string, now time.Time) (Session, bool) {
	return s.lookup(tok, now, false)
}
func (s *Sessions) lookup(tok string, now time.Time, refresh bool) (Session, bool) {
	idle, abs := s.limits()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load(now)
	h := tokenHash(tok)
	ses, ok := s.m[h]
	if !ok {
		return Session{}, false
	}
	if now.Sub(ses.Seen) > idle || now.Sub(ses.Created) > abs {
		delete(s.m, h)
		s.exec(`DELETE FROM sessions WHERE hash = ?`, h)
		return Session{}, false
	}
	if !refresh {
		return *ses, true
	}
	ses.Seen = now
	if now.Sub(ses.saved) >= time.Minute {
		ses.saved = now
		s.exec(`UPDATE sessions SET seen = ? WHERE hash = ?`, now.Unix(), h)
	}
	return *ses, true
}

// Delete ends a session.
func (s *Sessions) Delete(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := tokenHash(tok)
	delete(s.m, h)
	s.exec(`DELETE FROM sessions WHERE hash = ?`, h)
}

// SetRole pins the role of a session saved before roles were recorded.
func (s *Sessions) SetRole(tok, role string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := tokenHash(tok)
	if ses, ok := s.m[h]; ok && ses.Role == "" {
		ses.Role = role
		s.exec(`UPDATE sessions SET role = ? WHERE hash = ?`, role, h)
	}
}

// DeleteUser ends all sessions of a user, whatever their role.
func (s *Sessions) DeleteUser(user string) {
	s.deleteWhere(user, "")
}

// DeleteRole ends the sessions of a user that have role (an admin's
// password change leaves a share user with the same name logged in, and
// the other way round). Sessions saved before roles were recorded end too.
func (s *Sessions) DeleteRole(user, role string) {
	s.deleteWhere(user, role)
}

// DeleteOthers ends the sessions of a user with role, except the one
// whose token is keep (a password change from the web UI keeps the
// session that made it), and returns how many it ended.
func (s *Sessions) DeleteOthers(user, role, keep string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load(tz.Now())
	kh, n := tokenHash(keep), 0
	for k, v := range s.m {
		if k != kh && v.User == user && (v.Role == role || v.Role == "") {
			delete(s.m, k)
			n++
		}
	}
	s.exec(`DELETE FROM sessions WHERE user = ? AND role IN (?, '') AND hash != ?`, user, role, kh)
	return n
}

func (s *Sessions) deleteWhere(user, role string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load(tz.Now())
	for k, v := range s.m {
		if v.User == user && (role == "" || v.Role == role || v.Role == "") {
			delete(s.m, k)
		}
	}
	if role == "" {
		s.exec(`DELETE FROM sessions WHERE user = ?`, user)
	} else {
		s.exec(`DELETE FROM sessions WHERE user = ? AND role IN (?, '')`, user, role)
	}
}

// Throttle slows down password guessing per client address (IPv6 per
// /64): after 5 failures, each further attempt waits a doubling delay (max
// 15 min). An attempt counts from the moment it starts, so a burst of
// parallel guesses can't all slip through while the first ones are checked.
type Throttle struct {
	mu    sync.Mutex
	m     map[string]*fails
	swept time.Time // the last sweep of old entries
}

type fails struct {
	n        int            // failures
	by       map[string]int // of them, for whom (For)
	inflight int            // attempts started and not yet decided
	until    time.Time
	last     time.Time
}

// Attempt is one login attempt that Begin let through. Decide it with Fail
// or OK; Drop (safe to defer) ends it without a verdict.
type Attempt struct {
	t    *Throttle
	key  string
	who  string
	done bool
}

// For says whose sign-in the attempt is. A success then forgets only that
// account's failures: signing in as oneself between guesses at another
// account doesn't start the count again.
func (a *Attempt) For(who string) *Attempt { a.who = who; return a }

// maxThrottled bounds the table of addresses with failed logins.
const maxThrottled = 16384

// throttleKey groups IPv6 addresses by their /64, which one client usually
// holds whole.
func throttleKey(addr string) string {
	ip := net.ParseIP(addr)
	if ip == nil || ip.To4() != nil {
		return addr
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// Begin starts a login attempt from addr, or says how long to wait.
func (t *Throttle) Begin(addr string, now time.Time) (*Attempt, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]*fails{}
	}
	// Only addresses with failed logins stay in the table (see end), and
	// those are swept once a minute, not on every login: an hour after
	// the last failure, once any lockout is over (#102).
	if now.Sub(t.swept) >= time.Minute || now.Before(t.swept) {
		t.swept = now
		for k, f := range t.m {
			if f.inflight == 0 && now.After(f.until) && now.Sub(f.last) > time.Hour {
				delete(t.m, k)
			}
		}
	}
	key := throttleKey(addr)
	f := t.m[key]
	if f == nil {
		if len(t.m) >= maxThrottled {
			return nil, time.Minute // full of failing addresses: new ones wait for the sweep
		}
		f = &fails{}
		t.m[key] = f
	}
	switch {
	case now.Before(f.until):
		return nil, f.until.Sub(now)
	case f.n >= 5 && f.inflight > 0, f.n < 5 && f.n+f.inflight >= 5:
		return nil, time.Second
	}
	f.inflight++
	f.last = now
	return &Attempt{t: t, key: key}, 0
}

func (a *Attempt) end(fn func(f *fails)) {
	if a == nil || a.done {
		return
	}
	a.done = true
	a.t.mu.Lock()
	defer a.t.mu.Unlock()
	if f := a.t.m[a.key]; f != nil {
		f.inflight = max(f.inflight-1, 0)
		fn(f)
		if f.n == 0 && f.inflight == 0 {
			delete(a.t.m, a.key) // nothing to remember about this address
		}
	}
}

// Fail records the attempt as a failure.
func (a *Attempt) Fail(now time.Time) {
	a.end(func(f *fails) {
		f.n++
		if f.by == nil {
			f.by = map[string]int{}
		}
		f.by[a.who]++
		f.last = now
		if f.n >= 5 {
			f.until = now.Add(min(time.Duration(1<<min(f.n-5, 10))*time.Second, 15*time.Minute))
		}
	})
}

// OK records a success: the address's failures for this account are
// forgotten.
func (a *Attempt) OK() {
	a.end(func(f *fails) {
		f.n -= f.by[a.who]
		delete(f.by, a.who)
		if f.n < 5 {
			f.until = time.Time{}
		}
	})
}

// Drop ends the attempt without counting it either way.
func (a *Attempt) Drop() { a.end(func(*fails) {}) }
