package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"packrat/internal/docker"
)

func writeDockerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, docker.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, docker.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), docker.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) dockerOverview(w http.ResponseWriter, r *http.Request) {
	read := s.Docker.Read
	if r.URL.Query().Get("brief") == "1" {
		read = s.Docker.Brief
	}
	ov, err := read(r.Context())
	if err != nil {
		writeDockerError(w, err)
		return
	}
	s.Docker.SetSchemes(r.Context(), ov)
	writeJSON(w, http.StatusOK, ov)
}

// dockerTemplates lists the Docker managers New stack can deploy (#128).
func (s *Server) dockerTemplates(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"templates": docker.Templates})
}

// dockerTemplate is a template's compose.yaml for a port (and stacks folder).
func (s *Server) dockerTemplate(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	port, _ := strconv.Atoi(q.Get("port"))
	c, err := docker.TemplateCompose(q.Get("key"), port, q.Get("stacks_dir"))
	if err != nil {
		writeDockerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"compose": c})
}

// stackEnv is a managed stack's .env: its variables' names, and its text
// only with values=1.
func (s *Server) stackEnv(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query().Get("values") == "1"
	e, err := s.Docker.Env(r.URL.Query().Get("stack"), values)
	if err != nil {
		writeDockerError(w, err)
		return
	}
	if values {
		w.Header().Set("Cache-Control", "no-store")
	}
	writeJSON(w, http.StatusOK, e)
}

// startDocker starts the engine and enables it at boot (#124).
func (s *Server) startDocker(w http.ResponseWriter, r *http.Request) {
	if err := s.Docker.StartEngine(r.Context()); err != nil {
		writeDockerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// planStack works in read-only mode: plans change nothing.
func (s *Server) planStack(w http.ResponseWriter, r *http.Request) {
	var q docker.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Docker.Plan(r.Context(), q)
	if err != nil {
		writeDockerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyStack(w http.ResponseWriter, r *http.Request) {
	var q docker.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Docker.Apply(r.Context(), q, User(r.Context()))
	if err != nil {
		writeDockerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// stackLogs works in read-only mode.
func (s *Server) stackLogs(w http.ResponseWriter, r *http.Request) {
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	out, err := s.Docker.Logs(r.Context(), r.URL.Query().Get("stack"), r.URL.Query().Get("service"), tail)
	if err != nil {
		writeDockerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"log": out})
}

// checkStackUpdates asks the registries for newer images now and returns
// the Docker page. It works in read-only mode: nothing is downloaded.
func (s *Server) checkStackUpdates(w http.ResponseWriter, r *http.Request) {
	if err := s.Docker.CheckUpdates(r.Context()); err != nil {
		writeDockerError(w, err)
		return
	}
	s.dockerOverview(w, r)
}

// autoStackUpdates turns a stack's updates in the maintenance window on or
// off.
func (s *Server) autoStackUpdates(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Name string `json:"name"`
		On   *bool  `json:"on"`
	}
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if q.On == nil || q.Name == "" {
		writeError(w, http.StatusBadRequest, "invalid", "say which stack, and whether it updates by itself: {\"name\": \"dozzle\", \"on\": true}")
		return
	}
	if err := s.Docker.SetAutoUpdate(q.Name, *q.On); err != nil {
		writeDockerError(w, err)
		return
	}
	slog.Info("automatic stack updates", "stack", q.Name, "on", *q.On, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"name": q.Name, "on": *q.On})
}

// dailyStackUpdates turns the daily check on or off: Packrat's own setting.
func (s *Server) dailyStackUpdates(w http.ResponseWriter, r *http.Request) {
	var q struct {
		On *bool `json:"on"`
	}
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if q.On == nil {
		writeError(w, http.StatusBadRequest, "invalid", "say whether the daily check is on: {\"on\": true}")
		return
	}
	if err := s.Docker.SetDaily(*q.On); err != nil {
		writeDockerError(w, err)
		return
	}
	slog.Info("daily check for newer images", "on", *q.On, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"on": *q.On})
}
