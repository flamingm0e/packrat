package api

import (
	"errors"
	"log/slog"
	"net/http"

	"packrat/internal/config"
	"packrat/internal/copies"
	"packrat/internal/tz"
)

// Copies this NAS stores for linked systems (Phase 20): the list and the
// permission, for this NAS's admins, and what a linked system calls about
// its own copies (systems/peer/copies…), which works over a watch-only
// link too: the permission is the check.

func writeCopiesError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, copies.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, copies.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", copies.Message(err))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

// listCopies: works in read-only mode.
func (s *Server) listCopies(w http.ResponseWriter, r *http.Request) {
	v, err := s.Copies.Read(r.Context())
	if err != nil {
		writeCopiesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"senders": v.Senders, "pools": v.Pools, "time_zone": tz.Name()})
}

// notFromLinks: this NAS decides who stores copies on it. A linked system
// can't, whatever its access.
func (s *Server) notFromLinks(w http.ResponseWriter, r *http.Request) bool {
	if peerOf(r.Context()) == "" {
		return true
	}
	writeError(w, http.StatusForbidden, "not_for_links", "who may store copies on "+s.Systems.Name()+" is decided there: open "+s.Systems.Name()+"'s own web UI")
	return false
}

// planCopies works in read-only mode: plans change nothing.
func (s *Server) planCopies(w http.ResponseWriter, r *http.Request) {
	var q copies.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !s.notFromLinks(w, r) {
		return
	}
	pl, err := s.Copies.Plan(r.Context(), q)
	if err != nil {
		writeCopiesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyCopies(w http.ResponseWriter, r *http.Request) {
	var q copies.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !s.notFromLinks(w, r) {
		return
	}
	res, err := s.Copies.Apply(r.Context(), q)
	if err != nil {
		writeCopiesError(w, err)
		return
	}
	slog.Info("copies from a linked system", "action", q.Action, "from", q.Name, "ok", res.OK, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, res)
}

// syncCopies closes (or opens) the way in for copies at once, after a
// change to the links or the mode.
func (s *Server) syncCopies() {
	if s.Copies == nil {
		return
	}
	if err := s.Copies.Sync(); err != nil {
		slog.Warn("copies from linked systems", "err", err)
	}
}

// ---- called by linked systems, with their token ---------------------------

func peerOnly(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := peerOf(r.Context())
	if name == "" {
		writeError(w, http.StatusForbidden, "peers_only", "only a linked system calls this, with its token")
	}
	return name, name != ""
}

func (s *Server) peerCopies(w http.ResponseWriter, r *http.Request) {
	name, ok := peerOnly(w, r)
	if !ok {
		return
	}
	in, err := s.Copies.Info(r.Context(), name)
	if err != nil {
		writeCopiesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, in)
}

func (s *Server) peerCopiesHeld(w http.ResponseWriter, r *http.Request) {
	name, ok := peerOnly(w, r)
	if !ok {
		return
	}
	h, err := s.Copies.Held(r.Context(), name)
	if err != nil {
		writeCopiesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

// PeerCopies is what a linked system sends about its copies here.
type PeerCopies struct {
	Key     string            `json:"key,omitempty"`     // …/key
	Plans   []config.CopyPlan `json:"plans,omitempty"`   // …/plans
	Plan    string            `json:"plan,omitempty"`    // …/ran
	Dataset string            `json:"dataset,omitempty"` // …/drop
	// …/settings: when its settings backup runs
	Settings *config.CopySettings `json:"settings,omitempty"`
}

func (s *Server) peerCopiesCall(f func(r *http.Request, name string, q PeerCopies) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, ok := peerOnly(w, r)
		if !ok {
			return
		}
		var q PeerCopies
		if err := decode(r, &q); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
			return
		}
		out, err := f(r, name, q)
		if err != nil {
			writeCopiesError(w, err)
			return
		}
		if out == nil {
			out = map[string]any{"ok": true}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *Server) peerCopiesKey(r *http.Request, name string, q PeerCopies) (any, error) {
	err := s.Copies.SetKey(name, q.Key)
	if err == nil {
		slog.Info("a linked system gave its key for copies", "from", name)
	}
	return nil, err
}

func (s *Server) peerCopiesPlans(_ *http.Request, name string, q PeerCopies) (any, error) {
	return nil, s.Copies.SetPlans(name, q.Plans)
}

func (s *Server) peerCopiesSettings(_ *http.Request, name string, q PeerCopies) (any, error) {
	if q.Settings == nil {
		q.Settings = &config.CopySettings{}
	}
	return nil, s.Copies.SetSettings(name, q.Settings.On, q.Settings.Time)
}

func (s *Server) peerCopiesRan(r *http.Request, name string, q PeerCopies) (any, error) {
	return s.Copies.Ran(r.Context(), name, q.Plan)
}

func (s *Server) peerCopiesDrop(r *http.Request, name string, q PeerCopies) (any, error) {
	return nil, s.Copies.DropPartial(r.Context(), name, q.Dataset)
}
