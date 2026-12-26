package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"packrat/internal/auth"
	"packrat/internal/config"
	"packrat/internal/docker"
	"packrat/internal/systems"
	"packrat/internal/tz"
	"packrat/internal/ws"
)

// ShellIdle ends a container shell nobody has typed in for this long.
const ShellIdle = 30 * time.Minute

// dockerShell is the terminal in the browser (Phase 10, owner 2026-12-12;
// DockerTerminal.dc.html): GET /api/v1/docker/shell?container=&shell=&
// cols=&rows= upgraded to a WebSocket. Binary messages from the browser
// are keystrokes; a text message {"resize":[cols,rows]} resizes; binary
// messages to it are the terminal's output. Admins only (the guard), the
// same origin only, never in read-only mode.
func (s *Server) dockerShell(w http.ResponseWriter, r *http.Request) {
	// A linked system's request (its token) comes from the NAS the person
	// signed in to, which checked the browser's origin there (#327).
	peer := peerOf(r.Context())
	if peer == "" && !ws.SameOrigin(r) {
		writeError(w, http.StatusForbidden, "origin", "the terminal opens only from Packrat's own pages")
		return
	}
	if s.Modes != nil && s.Modes.Get() == config.ReadOnly {
		writeError(w, http.StatusConflict, "read_only", "Packrat is in read-only mode; switch to managing to open a shell")
		return
	}
	q := r.URL.Query()
	container, shell := q.Get("container"), q.Get("shell")
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	ex, err := s.Docker.Shell(ctx, container, shell, cols, rows)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, docker.ErrInput) {
			code = http.StatusBadRequest
		}
		writeError(w, code, "shell", err.Error())
		return
	}
	defer ex.Close()
	c, err := ws.Accept(w, r)
	if err != nil {
		return
	}
	user := User(r.Context())
	slog.Info("container shell opened", "container", container, "shell", shell, "user", user, "addr", clientAddr(r))
	start := tz.Now()
	var once sync.Once
	end := func(code int, why string) {
		once.Do(func() {
			cancel()
			ex.Close()
			c.Close(code, why)
			slog.Info("container shell closed", "container", container, "user", user, "after", time.Since(start).Round(time.Second).String(), "why", why)
		})
	}
	// Check before forwarding each input and also close quiet connections.
	cookie, _ := r.Cookie(sessionCookie)
	local := IsLocal(r.Context())
	// Typing counts as activity and keeps the login alive; the timer doesn't.
	allowed := func(typing bool) bool { return s.shellAllowed(local, cookie, user, typing) }
	if peer != "" {
		// a linked system has no login here: its link must still be there,
		// with full control
		tok, _ := bearer(r)
		allowed = func(bool) bool { return s.peerShellAllowed(tok, peer) }
	}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !allowed(false) {
					end(1008, "shell access ended")
					return
				}
			}
		}
	}()
	// the shell's output to the browser
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := ex.Read(buf)
			if n > 0 {
				if c.Write(ws.Binary, buf[:n]) != nil {
					end(1001, "the browser went away")
					return
				}
			}
			if err != nil {
				end(1000, "the shell ended")
				return
			}
		}
	}()
	// idle: no keystroke for ShellIdle ends it
	idle := time.AfterFunc(ShellIdle, func() { end(1000, "no input for 30 minutes") })
	defer idle.Stop()
	for {
		op, msg, err := c.Read()
		if err != nil {
			end(1000, "the browser closed it")
			return
		}
		if !allowed(true) {
			end(1008, "shell access ended")
			return
		}
		idle.Reset(ShellIdle)
		if op == ws.Text {
			var m struct {
				Resize [2]int `json:"resize"`
			}
			if json.Unmarshal(msg, &m) == nil && m.Resize[0] > 0 {
				ex.Resize(ctx, m.Resize[0], m.Resize[1]) //nolint:errcheck
				continue
			}
		}
		if _, err := ex.Write(msg); err != nil {
			end(1000, "the shell ended")
			return
		}
	}
}

// peerShellAllowed rechecks a linked system's shell: its token still
// works, for the same system, with full control, in managing mode.
func (s *Server) peerShellAllowed(tok, name string) bool {
	if s.Modes != nil && s.Modes.Get() == config.ReadOnly {
		return false
	}
	if s.Systems == nil {
		return false
	}
	p, ok := s.Systems.Authenticate(tok, "")
	return ok && p.Name == name && p.Access == systems.Full
}

// shellAllowed rechecks the login that opened a shell. typing refreshes it,
// as any other request from the page would.
func (s *Server) shellAllowed(local bool, cookie *http.Cookie, user string, typing bool) bool {
	if s.Modes != nil && s.Modes.Get() == config.ReadOnly {
		return false
	}
	if local || s.Auth == nil {
		return true
	}
	if cookie == nil {
		return false
	}
	look := s.Auth.Sessions.Peek
	if typing {
		look = s.Auth.Sessions.Get
	}
	session, ok := look(cookie.Value, s.Auth.now())
	return ok && session.User == user && session.Role == auth.RoleAdmin
}
