package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"packrat/internal/apps"
)

// Overview › Apps (owner, 2026-12-13): picked Docker containers and
// shortcuts. Packrat's own settings (apps.toml), so they work in read-only
// mode too, like Appearance.

func writeAppsError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, apps.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), apps.ErrInput.Error()+": "))
	case errors.Is(err, apps.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", strings.TrimPrefix(err.Error(), apps.ErrNotFound.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) listApps(w http.ResponseWriter, r *http.Request) {
	l, err := s.Apps.List(r.Context())
	if err != nil {
		writeAppsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) appCandidates(w http.ResponseWriter, r *http.Request) {
	c, err := s.Apps.Candidates(r.Context())
	if err != nil {
		writeAppsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) addApp(w http.ResponseWriter, r *http.Request) {
	var q apps.AddRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Apps.Add(r.Context(), q)
	if err != nil {
		writeAppsError(w, err)
		return
	}
	slog.Info("app added", "app", res.App.ID, "container", res.App.Container, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) setApp(w http.ResponseWriter, r *http.Request) {
	var q apps.SetRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Apps.Set(r.Context(), q)
	if err != nil {
		writeAppsError(w, err)
		return
	}
	slog.Info("app changed", "app", q.ID, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, res)
}

// AppRef names an app (remove).
type AppRef struct {
	ID string `json:"id"`
}

func (s *Server) removeApp(w http.ResponseWriter, r *http.Request) {
	var q AppRef
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.Apps.Remove(q.ID); err != nil {
		writeAppsError(w, err)
		return
	}
	slog.Info("app removed", "app", q.ID, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// AppOrder is POST /api/v1/apps/order: every app's id, in page order.
type AppOrder struct {
	IDs []string `json:"ids"`
}

func (s *Server) orderApps(w http.ResponseWriter, r *http.Request) {
	var q AppOrder
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.Apps.Order(q.IDs); err != nil {
		writeAppsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// AppGroup is POST /api/v1/apps/group: rename a group.
type AppGroup struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (s *Server) renameAppGroup(w http.ResponseWriter, r *http.Request) {
	var q AppGroup
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.Apps.RenameGroup(q.From, q.To); err != nil {
		writeAppsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// uploadAppIcon takes the picture as the request body.
func (s *Server) uploadAppIcon(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<10+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "the picture must be up to 512 KB")
		return
	}
	res, err := s.Apps.Upload(r.PathValue("id"), b)
	if err != nil {
		writeAppsError(w, err)
		return
	}
	slog.Info("app icon uploaded", "app", r.PathValue("id"), "user", User(r.Context()))
	writeJSON(w, http.StatusOK, res)
}

func serveIcon(w http.ResponseWriter, path, ctype string) {
	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "no such icon")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = io.Copy(w, f)
}

func (s *Server) appIcon(w http.ResponseWriter, r *http.Request) {
	p, ct, err := s.Apps.UploadFile(r.PathValue("id"))
	if err != nil {
		writeAppsError(w, err)
		return
	}
	serveIcon(w, p, ct)
}

// downloadedIcon serves a dashboard-icons icon already downloaded.
func (s *Server) downloadedIcon(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutSuffix(r.PathValue("name"), ".png")
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no such icon")
		return
	}
	p, err := s.Apps.IconFile(name)
	if err != nil {
		writeAppsError(w, err)
		return
	}
	serveIcon(w, p, "image/png")
}
