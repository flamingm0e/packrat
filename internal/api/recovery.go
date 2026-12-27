package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/recovery"
	"packrat/internal/restic"
	"packrat/internal/tools"
)

// Restoring a NAS's settings (Phase 18 part 2): package recovery. An admin
// does it from System. On a fresh install nobody can log in yet, so first-run
// setup's code opens it: a cookie good for these routes (and reading a job)
// only, kept in memory until the result page is closed.

const (
	recoveryCookie = "packrat_restore"
	recoveryUser   = "first-run setup"
	recoveryFor    = 12 * time.Hour
)

type recoveryPass struct {
	mu    sync.Mutex
	token string
	until time.Time
}

func (p *recoveryPass) issue(now time.Time) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.token, p.until = base64.RawURLEncoding.EncodeToString(b), now.Add(recoveryFor)
	return p.token, nil
}

func (p *recoveryPass) end() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.token = ""
}

func (p *recoveryPass) ok(token string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.token != "" && now.Before(p.until) && subtle.ConstantTimeCompare([]byte(token), []byte(p.token)) == 1
}

// recoveryRoute: what that cookie opens, and nothing else.
func recoveryRoute(r *http.Request) bool {
	p := r.URL.Path
	if p == "/api/v1/recovery" || strings.HasPrefix(p, "/api/v1/recovery/") {
		return true
	}
	id, ok := strings.CutPrefix(p, "/api/v1/jobs/")
	return ok && r.Method == http.MethodGet && id != "" && !strings.Contains(id, "/")
}

func (s *Server) restoring(r *http.Request) bool {
	c, err := r.Cookie(recoveryCookie)
	return err == nil && recoveryRoute(r) && s.pass.ok(c.Value, s.Auth.now())
}

// recoveryBegin: the setup code opens the restore.
func (s *Server) recoveryBegin(w http.ResponseWriter, r *http.Request) {
	var req SetupRequest
	if !s.setupCode(w, r, &req) {
		return
	}
	tok, err := s.pass.issue(s.Auth.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{Name: recoveryCookie, Value: tok, Path: "/api/v1/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: int(recoveryFor.Seconds())})
	slog.Info("restoring a settings backup was opened with the setup code", "addr", clientAddr(r))
	writeJSON(w, http.StatusOK, map[string]string{})
}

// recoveryFinish closes the result page.
func (s *Server) recoveryFinish(w http.ResponseWriter, r *http.Request) {
	s.pass.end()
	if s.Recovery != nil {
		if err := s.Recovery.Close(r.Context()); err != nil {
			slog.Warn("closing the restore", "err", err)
		}
	}
	http.SetCookie(w, &http.Cookie{Name: recoveryCookie, Path: "/api/v1/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]string{})
}

func writeRecoveryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, recovery.ErrStale), errors.Is(err, tools.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, recovery.ErrInput), errors.Is(err, restic.ErrInput), errors.Is(err, tools.ErrInput), errors.Is(err, jobs.ErrInput):
		writeError(w, http.StatusBadRequest, "bad_request", strings.TrimPrefix(err.Error(), "invalid request: "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

// recoveryCall decodes a request, calls f and answers. A linked system may
// look, but restores on the NAS's own page only: passwords are typed there.
func recoveryCall[Q any](f func(ctx context.Context, q Q, user string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if peerOf(r.Context()) != "" {
			writeError(w, http.StatusForbidden, "not_linked", "open this NAS's own page to restore its settings")
			return
		}
		var q Q
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		if err := decodeNoLimit(r, &q); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		v, err := f(r.Context(), q, User(r.Context()))
		if err != nil {
			writeRecoveryError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, v)
	}
}

// manage switches a read-only Packrat to managing, when the request says the
// person was told so.
func (s *Server) recoveryManage(said bool, user string) error {
	if s.Modes == nil || s.Modes.Get() == config.Managing {
		return nil
	}
	if !said {
		return fmt.Errorf("%w: Packrat is in read-only mode, and this switches it to managing: say that it may (managing)", recovery.ErrInput)
	}
	if err := s.Modes.Set(config.Managing); err != nil {
		return err
	}
	slog.Info("mode changed", "mode", config.Managing, "user", user, "for", "restoring a settings backup")
	return nil
}

// RecoveryStatus is GET /api/v1/recovery.
type RecoveryStatus struct {
	*recovery.Status
	Mode string `json:"mode"`
	// AdminExists: someone can log in.
	AdminExists bool `json:"admin_exists"`
}

type recoveryNone struct{}

func (s *Server) recoveryStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.Recovery.Status(r.Context())
	if err != nil {
		writeRecoveryError(w, err)
		return
	}
	out := RecoveryStatus{Status: st}
	if s.Modes != nil {
		out.Mode = string(s.Modes.Get())
	}
	us, err := s.Recovery.Store.Users()
	out.AdminExists = err != nil || len(us) > 0
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) recoveryPools(w http.ResponseWriter, r *http.Request) {
	ps, err := s.Recovery.Sources(r.Context())
	if err != nil {
		writeRecoveryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pools": ps})
}

// recoveryLinked lists the linked systems the backup could be on. The
// certificate is this NAS's: the other system's admin compares it.
func (s *Server) recoveryLinked(w http.ResponseWriter, r *http.Request) {
	ls, err := s.Recovery.LinkedSources(r.Context())
	if err != nil {
		writeRecoveryError(w, err)
		return
	}
	fp := ""
	if s.Systems != nil {
		fp = s.Systems.Fingerprint
	}
	writeJSON(w, http.StatusOK, map[string]any{"systems": ls, "certificate": fp})
}

func (s *Server) recoveryLinkedCheck(ctx context.Context, q recovery.LinkedRequest, _ string) (any, error) {
	return s.Recovery.CheckLinked(ctx, q.Address, q.Code)
}

// RecoveryLink is POST /api/v1/recovery/linked.
type RecoveryLink struct {
	recovery.LinkedRequest
	Managing bool `json:"managing,omitempty"` // the person was told it switches modes
}

func (s *Server) recoveryLink(ctx context.Context, q RecoveryLink, user string) (any, error) {
	if err := s.recoveryManage(q.Managing, user); err != nil {
		return nil, err // reading the copies there needs an SSH key here
	}
	l, err := s.Recovery.LinkOld(ctx, q.LinkedRequest)
	if err != nil {
		return nil, err
	}
	slog.Info("system linked to restore from", "name", l.Name, "as", l.As, "user", user)
	return l, nil
}

func (s *Server) recoveryNeeds(w http.ResponseWriter, r *http.Request) {
	n, err := s.Recovery.Needs(r.Context(), r.URL.Query().Get("kind"))
	if err != nil {
		writeRecoveryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

// RecoveryInstall is POST /api/v1/recovery/tools.
type RecoveryInstall struct {
	Kind     string `json:"kind,omitempty"`
	Revision string `json:"revision"`
	Managing bool   `json:"managing,omitempty"` // the person was told it switches modes
}

func (s *Server) recoveryInstall(ctx context.Context, q RecoveryInstall, user string) (any, error) {
	if err := s.recoveryManage(q.Managing, user); err != nil {
		return nil, err
	}
	return s.Recovery.Install(ctx, q.Kind, q.Revision, user)
}

func (s *Server) recoveryFind(ctx context.Context, q recovery.Request, _ string) (any, error) {
	found, err := s.Recovery.Find(ctx, q)
	if err != nil {
		return nil, err
	}
	return map[string]any{"backups": found}, nil
}

// RecoveryLoad is POST /api/v1/recovery/load.
type RecoveryLoad struct {
	ID string `json:"id"`
}

func (s *Server) recoveryLoad(ctx context.Context, q RecoveryLoad, user string) (any, error) {
	if err := s.Recovery.Load(ctx, q.ID); err != nil {
		return nil, err
	}
	slog.Info("a settings backup was fetched to restore", "id", q.ID, "user", user)
	return recoveryNone{}, nil
}

func (s *Server) recoveryReview(ctx context.Context, q recovery.Choices, _ string) (any, error) {
	return s.Recovery.Review(ctx, q)
}

// RecoveryStart is POST /api/v1/recovery/start.
type RecoveryStart struct {
	Choices  recovery.Choices `json:"choices"`
	Revision string           `json:"revision"`
	Managing bool             `json:"managing,omitempty"`
}

func (s *Server) recoveryStart(ctx context.Context, q RecoveryStart, user string) (any, error) {
	if err := s.Recovery.Check(ctx, q.Choices, q.Revision); err != nil {
		return nil, err // before the mode changes
	}
	if err := s.recoveryManage(q.Managing, user); err != nil {
		return nil, err
	}
	return s.Recovery.Start(ctx, q.Choices, q.Revision, user)
}

func (s *Server) recoveryAgain(ctx context.Context, _ recoveryNone, user string) (any, error) {
	return s.Recovery.Again(ctx, user)
}

// RecoveryResume is POST /api/v1/recovery/resume.
type RecoveryResume struct {
	Items []config.PausedJob `json:"items,omitempty"`
}

func (s *Server) recoveryResume(ctx context.Context, q RecoveryResume, user string) (any, error) {
	did, err := s.Recovery.Resume(ctx, q.Items)
	slog.Info("resumed after a restore", "what", did, "user", user, "err", err)
	return recoveryDid(did, err)
}

// RecoveryTurnOn is POST /api/v1/recovery/turn-on.
type RecoveryTurnOn struct {
	Items     []config.HeldAccess `json:"items,omitempty"`
	Confirmed bool                `json:"confirmed"`
}

func (s *Server) recoveryTurnOn(ctx context.Context, q RecoveryTurnOn, user string) (any, error) {
	did, err := s.Recovery.TurnOn(ctx, q.Items, q.Confirmed, user)
	slog.Info("turned on after a restore", "what", did, "user", user, "err", err)
	return recoveryDid(did, err)
}

func (s *Server) recoveryForget(context.Context, recoveryNone, string) (any, error) {
	return recoveryNone{}, s.Recovery.Forget()
}

// recoveryDid answers with what was done and what wasn't: some of each is
// not a failure of the whole.
func recoveryDid(did []string, err error) (any, error) {
	if err != nil && len(did) == 0 {
		return nil, err
	}
	problems := []string{}
	if err != nil {
		problems = strings.Split(err.Error(), "\n")
	}
	return map[string]any{"done": did, "problems": problems}, nil
}
