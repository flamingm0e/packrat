package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"packrat/internal/auth"
	"packrat/internal/systems"
	"packrat/internal/ws"
)

// Linked systems (owner, 2026-12-14): System › Systems and pkr systems on
// this NAS, the link handshake other systems call (hello, join), what a
// linked system may call with its token (peer/…), and forwarding a
// window's requests to a linked system (/api/v1/systems/NAME/api/…).
// Packrat's own systems.toml: all of it works in read-only mode; what a
// forwarded request changes, the linked system decides in its own mode.

// SystemsView is GET /api/v1/systems.
type SystemsView struct {
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
	// URL and Port: packratd's own address, whose certificate the
	// fingerprint is; another system links to that port, not a reverse
	// proxy's name (#338)
	URL   string             `json:"url"`
	Port  string             `json:"port"`
	Links []LinkView         `json:"links"`
	Peers []systems.Peer     `json:"peers"`
	Code  *systems.CodeState `json:"code"`
}

// LinkView is a linked system, with this NAS's replication plans that send
// copies to it.
type LinkView struct {
	systems.Link
	CopyPlans []string `json:"copy_plans,omitempty"`
}

// SystemCheck is POST /api/v1/systems/check and the code in hello and join.
type SystemCheck struct {
	URL  string `json:"url,omitempty"`
	Code string `json:"code"`
}

// SystemJoin is POST /api/v1/systems/join, from the system linking.
type SystemJoin struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Access string `json:"access"`
}

// SystemName names a link or a peer; Access is a peer's cap, or what a
// peer asks for.
type SystemName struct {
	Name   string `json:"name,omitempty"`
	Access string `json:"access,omitempty"`
}

func writeSystemsError(w http.ResponseWriter, err error) {
	if errors.Is(err, systems.ErrInput) {
		writeError(w, http.StatusBadRequest, "invalid", systems.Message(err))
		return
	}
	writeError(w, http.StatusInternalServerError, "config", err.Error())
}

func (s *Server) listSystems(w http.ResponseWriter, r *http.Request) {
	// ?check=1: ask every linked system how it is first (Try again, #339)
	if r.URL.Query().Get("check") != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		s.Systems.CheckNow(ctx)
		cancel()
	}
	links, err := s.Systems.Links()
	if err != nil {
		writeSystemsError(w, err)
		return
	}
	peers, err := s.Systems.Peers()
	if err != nil {
		writeSystemsError(w, err)
		return
	}
	lv := []LinkView{}
	for _, l := range links {
		v := LinkView{Link: l}
		if s.Replication != nil {
			v.CopyPlans = s.Replication.PlansTo(l.Name)
		}
		lv = append(lv, v)
	}
	port := ""
	if u, err := url.Parse(s.Systems.URL); err == nil {
		port = u.Port()
	}
	writeJSON(w, http.StatusOK, SystemsView{Name: s.Systems.Name(), Fingerprint: s.Systems.Fingerprint, URL: s.Systems.URL, Port: port, Links: lv, Peers: peers, Code: s.Systems.PendingCode()})
}

func (s *Server) makeSystemCode(w http.ResponseWriter, r *http.Request) {
	var q SystemName
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	c, err := s.Systems.MakeCode(q.Access)
	if err != nil {
		writeSystemsError(w, err)
		return
	}
	slog.Info("link code made", "cap", c.Cap, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) cancelSystemCode(w http.ResponseWriter, r *http.Request) {
	s.Systems.CancelCode()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) checkSystem(w http.ResponseWriter, r *http.Request) {
	var q SystemCheck
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	p, err := s.Systems.Check(r.Context(), q.URL, q.Code)
	if err != nil {
		writeSystemsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) linkSystem(w http.ResponseWriter, r *http.Request) {
	var q systems.LinkRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	l, err := s.Systems.Link(r.Context(), q)
	if err != nil {
		writeSystemsError(w, err)
		return
	}
	slog.Info("system linked", "name", l.Name, "url", l.URL, "access", l.Access, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) setSystem(w http.ResponseWriter, r *http.Request) {
	var q systems.SetRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	l, err := s.Systems.Set(r.Context(), q)
	if err != nil {
		writeSystemsError(w, err)
		return
	}
	slog.Info("system link changed", "name", l.Name, "access", l.Access, "color", l.Color, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) removeSystem(w http.ResponseWriter, r *http.Request) {
	var q SystemName
	if err := decode(r, &q); err != nil || q.Name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "give the linked system's name")
		return
	}
	warn, err := s.Systems.Remove(r.Context(), q.Name)
	if err != nil {
		writeSystemsError(w, err)
		return
	}
	slog.Info("system link removed", "name", q.Name, "user", User(r.Context()))
	off := []string{}
	if s.Replication != nil {
		// nothing can be sent there any more: its plans are turned off
		names, err := s.Replication.LinkRemoved(q.Name)
		if err != nil {
			slog.Warn("turning off the plans to an unlinked system", "system", q.Name, "err", err)
		}
		off = append(off, names...)
	}
	settingsOff := false
	if s.Restic != nil {
		// nor can the settings backup go there
		if settingsOff, err = s.Restic.LinkRemoved(q.Name); err != nil {
			slog.Warn("the settings backup to an unlinked system", "system", q.Name, "err", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warning": warn, "plans_off": off, "settings_off": settingsOff})
}

func (s *Server) setSystemPeer(w http.ResponseWriter, r *http.Request) {
	var q SystemName
	if err := decode(r, &q); err != nil || q.Name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "give the system's name and access")
		return
	}
	if err := s.Systems.SetPeerCap(q.Name, q.Access); err != nil {
		writeSystemsError(w, err)
		return
	}
	slog.Info("linked system's access here changed", "name", q.Name, "cap", q.Access, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) revokeSystemPeer(w http.ResponseWriter, r *http.Request) {
	var q SystemName
	if err := decode(r, &q); err != nil || q.Name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "give the system's name")
		return
	}
	if err := s.Systems.RemovePeer(q.Name); err != nil {
		writeSystemsError(w, err)
		return
	}
	s.syncCopies()
	slog.Info("linked system revoked", "name", q.Name, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// The handshake: a system that has this NAS's link code. Public (the code
// is the check); five wrong codes end the code.

func (s *Server) systemHello(w http.ResponseWriter, r *http.Request) {
	var q SystemCheck
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	h, err := s.Systems.SayHello(q.Code)
	if err != nil {
		slog.Warn("wrong link code", "addr", clientAddr(r))
		writeSystemsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) systemJoin(w http.ResponseWriter, r *http.Request) {
	var q SystemJoin
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	j, err := s.Systems.Join(q.Code, q.Name, q.Access, clientAddr(r))
	if err != nil {
		slog.Warn("link refused", "from", q.Name, "addr", clientAddr(r), "err", err)
		writeSystemsError(w, err)
		return
	}
	s.syncCopies()
	slog.Info("a system linked to this NAS", "from", q.Name, "access", j.Access, "addr", clientAddr(r))
	writeJSON(w, http.StatusOK, j)
}

// What a linked system calls with its token about its own link.

func (s *Server) peerAccess(w http.ResponseWriter, r *http.Request) {
	name := peerOf(r.Context())
	if name == "" {
		writeError(w, http.StatusForbidden, "peers_only", "only a linked system calls this, with its token")
		return
	}
	var q SystemName
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	got, err := s.Systems.PeerAsks(name, q.Access)
	if err != nil {
		writeSystemsError(w, err)
		return
	}
	slog.Info("linked system asked for other access", "name", name, "asked", q.Access, "got", got)
	writeJSON(w, http.StatusOK, map[string]string{"access": got})
}

func (s *Server) peerUnlink(w http.ResponseWriter, r *http.Request) {
	name := peerOf(r.Context())
	if name == "" {
		writeError(w, http.StatusForbidden, "peers_only", "only a linked system calls this, with its token")
		return
	}
	if err := s.Systems.RemovePeer(name); err != nil {
		writeSystemsError(w, err)
		return
	}
	s.syncCopies()
	slog.Info("a linked system removed its link to this NAS", "name", name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func readOnlyMethod(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("Upgrade") == ""
}

// forwardSystem sends a request on to a linked system.
func (s *Server) forwardSystem(w http.ResponseWriter, r *http.Request) {
	if peerOf(r.Context()) != "" {
		writeError(w, http.StatusForbidden, "not_for_links", "a linked system can't reach this here")
		return
	}
	name := r.PathValue("name")
	h, l, err := s.Systems.Forward(name, User(r.Context()))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", systems.Message(err))
		return
	}
	if l.Access == systems.Watch && !readOnlyMethod(r) {
		writeError(w, http.StatusForbidden, "watch_only", name+" lets this NAS watch only: nothing can be changed there from here")
		return
	}
	if r.Header.Get("Upgrade") == "" {
		h.ServeHTTP(w, r)
		return
	}
	// A WebSocket (a container's shell, #327): the browser's page must be
	// this NAS's own, and for as long as it stays open, the person's login
	// here and the link (with full control) must last; otherwise it's cut.
	if !ws.SameOrigin(r) {
		writeError(w, http.StatusForbidden, "origin", "the terminal opens only from Packrat's own pages")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	cookie, _ := r.Cookie(sessionCookie)
	local, user := IsLocal(r.Context()), User(r.Context())
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !s.Systems.StillLinked(l, systems.Full) || !(local || s.Auth == nil || s.sessionStillAdmin(cookie, user)) {
					slog.Info("a linked system's WebSocket was cut", "system", name, "user", user)
					cancel()
					return
				}
			}
		}
	}()
	h.ServeHTTP(w, r.WithContext(ctx))
}

// sessionStillAdmin: the login that opened something long-lived is still
// an admin's (it isn't refreshed by this).
func (s *Server) sessionStillAdmin(c *http.Cookie, user string) bool {
	if c == nil {
		return false
	}
	ses, ok := s.Auth.Sessions.Peek(c.Value, s.Auth.now())
	return ok && ses.User == user && ses.Role == auth.RoleAdmin
}

// ---- a linked system's requests here (its token) ------------------------

const (
	peerKey  ctxKey = 4
	watchKey ctxKey = 5
)

// watching: the request is from a system that may only watch this one.
func watching(ctx context.Context) bool { return ctx.Value(watchKey) != nil }

func peerOf(ctx context.Context) string {
	n, _ := ctx.Value(peerKey).(string)
	return n
}

func bearer(r *http.Request) (string, bool) {
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return strings.TrimSpace(t), ok
}

// ownPeerRoute: the routes made for linked systems. /systems/{name}/api/…
// forwards to a system linked here, whatever its name ("peer" too): never
// for another linked system.
func ownPeerRoute(p string) bool {
	rest, ok := strings.CutPrefix(p, "/api/v1/systems/peer/")
	return ok && rest != "api" && !strings.HasPrefix(rest, "api/")
}

// contentRoute: what's in files, which is more than watching (status,
// alerts and pages): a stack's .env values, files, files in a backup.
func contentRoute(r *http.Request) bool {
	p := r.URL.Path
	return p == "/api/v1/docker/env" && r.URL.Query().Get("values") != "" ||
		p == "/api/v1/files/download" || p == "/api/v1/files/view" ||
		strings.HasPrefix(p, "/api/v1/restic/repos/") && strings.HasSuffix(p, "/dump")
}

// peerRoute: what a linked system may reach with its token. Not this NAS's
// links (no chains), its accounts' own settings, logins or setup.
func peerRoute(r *http.Request) bool {
	p := r.URL.Path
	switch {
	case !strings.HasPrefix(p, "/api/"):
		return false
	case ownPeerRoute(p):
		return true
	case p == "/api/v1/systems" || strings.HasPrefix(p, "/api/v1/systems/"):
		return false
	case p == "/api/v1/auth/state":
		return r.Method == http.MethodGet
	case strings.HasPrefix(p, "/api/v1/auth/"), strings.HasPrefix(p, "/api/v1/me/"), strings.HasPrefix(p, "/api/v1/admin/"), strings.HasPrefix(p, "/api/v1/setup/"):
		return false
	}
	return true
}

// servePeer runs a request from a linked system: as admin, or reading
// only for a watch-only link. No CSRF check: a browser never sends the
// token on its own.
func (s *Server) servePeer(w http.ResponseWriter, r *http.Request, tok string, next http.Handler) {
	p, ok := s.Systems.Authenticate(tok, clientAddr(r))
	if !ok {
		writeError(w, http.StatusUnauthorized, "link_revoked", "this NAS doesn't accept that link: it was removed or revoked here")
		return
	}
	w.Header().Set("X-Packrat-Access", p.Access)
	if !peerRoute(r) {
		writeError(w, http.StatusForbidden, "not_for_links", "a linked system can't reach this here")
		return
	}
	if p.Access == systems.Watch && logsRoute(r.URL.Path) {
		// logs can hold names, addresses and more than a status (Q70)
		writeError(w, http.StatusForbidden, "watch_only", s.Systems.Name()+" lets "+p.Name+" watch only: its logs can't be seen from there")
		return
	}
	if p.Access == systems.Watch && contentRoute(r) {
		writeError(w, http.StatusForbidden, "watch_only", s.Systems.Name()+" lets "+p.Name+" watch only: what's in its files can't be seen from there")
		return
	}
	if p.Access != systems.Watch || readOnlyMethod(r) || ownPeerRoute(r.URL.Path) {
		as := r.Header.Get("X-Packrat-As")
		if !validName(as) {
			as = "someone"
		}
		ctx := context.WithValue(r.Context(), userKey, as+" on "+p.Name)
		ctx = context.WithValue(ctx, roleKey, "admin")
		ctx = context.WithValue(ctx, peerKey, p.Name)
		if p.Access == systems.Watch {
			ctx = context.WithValue(ctx, watchKey, true)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
		return
	}
	writeError(w, http.StatusForbidden, "watch_only", s.Systems.Name()+" lets "+p.Name+" watch only: nothing can be changed here from there")
}
