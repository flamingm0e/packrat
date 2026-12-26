package api

import (
	"errors"
	"log/slog"
	"net/http"

	"packrat/internal/config"
)

// The enclosure (owner, 2026-12-17): where each disk sits, a layout the
// admin draws once. Packrat's own enclosure.toml, so saving and clearing
// it work in read-only mode.

// EnclosureView is GET /api/v1/enclosure.
type EnclosureView struct {
	// Enclosure is the saved layout, or null when none has been drawn.
	Enclosure *config.Enclosure `json:"enclosure"`
	// Drawing is a rack's (owner, 2026-12-19), laid out from its modules:
	// left out for any other layout, which a known case draws from the
	// catalog.
	Drawing *config.EnclosureDrawing `json:"drawing,omitempty"`
}

// RackLayout is POST /api/v1/enclosure/rack: a rack laid out, saving
// nothing. Enclosure is it as a layout to save, every bay empty; Drawing
// is it from the front.
type RackLayout struct {
	Enclosure config.Enclosure         `json:"enclosure"`
	Drawing   *config.EnclosureDrawing `json:"drawing"`
}

// EnclosureModelList is GET /api/v1/enclosure/models: the known cases,
// each with its bays as a layout to start from (every bay empty).
type EnclosureModelList struct {
	Models []config.EnclosureModel `json:"models"`
	// RackModules are what a 10-inch rack is built of (owner, 2026-12-19).
	RackModules []config.RackModuleKind `json:"rack_modules"`
}

func (s *Server) enclosureModels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, EnclosureModelList{Models: config.EnclosureModels(), RackModules: config.RackModules()})
}

// rackLayout lays a rack out: its bays and its drawing, for the builder's
// preview and pkr enclosure rack. Nothing is saved.
func (s *Server) rackLayout(w http.ResponseWriter, r *http.Request) {
	var rk config.EnclosureRack
	if err := decodeBig(r, &rk); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request: "+err.Error())
		return
	}
	if err := rk.Check(); err != nil {
		writeEnclosureError(w, err)
		return
	}
	_, d := rk.Layout()
	writeJSON(w, http.StatusOK, RackLayout{Enclosure: config.RackEnclosure(rk), Drawing: d})
}

func writeEnclosureError(w http.ResponseWriter, err error) {
	if errors.Is(err, config.ErrEnclosure) {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "config", err.Error())
}

func (s *Server) getEnclosure(w http.ResponseWriter, r *http.Request) {
	e, ok, err := s.Auth.Store.Enclosure()
	if err != nil {
		writeEnclosureError(w, err)
		return
	}
	v := EnclosureView{}
	if ok {
		if e.Groups == nil {
			e.Groups = []config.EnclosureGroup{}
		}
		for i := range e.Groups {
			if e.Groups[i].Slots == nil {
				e.Groups[i].Slots = []config.EnclosureSlot{}
			}
		}
		v.Enclosure = &e
		if e.Rack != nil && e.Rack.Check() == nil {
			_, v.Drawing = e.Rack.Layout()
		}
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) saveEnclosure(w http.ResponseWriter, r *http.Request) {
	var e config.Enclosure
	if err := decodeBig(r, &e); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request: "+err.Error())
		return
	}
	if err := s.Auth.Store.SaveEnclosure(e); err != nil {
		writeEnclosureError(w, err)
		return
	}
	bays := 0
	for _, g := range e.Groups {
		bays += len(g.Slots)
	}
	slog.Info("enclosure saved", "groups", len(e.Groups), "bays", bays, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) clearEnclosure(w http.ResponseWriter, r *http.Request) {
	if err := s.Auth.Store.RemoveEnclosure(); err != nil {
		writeEnclosureError(w, err)
		return
	}
	slog.Info("enclosure cleared", "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
