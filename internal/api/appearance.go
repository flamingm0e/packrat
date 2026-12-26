package api

import (
	"log/slog"
	"net/http"
)

// AppearanceRequest is POST /api/v1/appearance: the default theme (each
// browser can still pick its own) and the fonts for everyone (owner,
// 2026-12-11, System › Appearance).
type AppearanceRequest struct {
	Theme string `json:"theme"`
	Fonts string `json:"fonts"`
}

// setAppearance saves both in packrat.toml: Packrat's own settings, so it
// works in read-only mode. Admins only (share users reach /me and Files).
func (s *Server) setAppearance(w http.ResponseWriter, r *http.Request) {
	var req AppearanceRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	set, err := s.Auth.Store.Settings()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "config", err.Error())
		return
	}
	// one of them alone keeps the other as it is (pkr system set --theme)
	if req.Theme == "" {
		req.Theme = set.Appearance.Theme
	}
	if req.Fonts == "" {
		req.Fonts = set.Appearance.Fonts
	}
	if err := s.Auth.Store.SetAppearance(req.Theme, req.Fonts); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	slog.Info("appearance changed", "theme", req.Theme, "fonts", req.Fonts, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, req)
}
