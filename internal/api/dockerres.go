package api

import (
	"errors"
	"log/slog"
	"net/http"

	"packrat/internal/docker"
)

// ---- Docker images, volumes and networks (Phase 10) ----

func (s *Server) dockerResources(w http.ResponseWriter, r *http.Request) {
	res, err := s.Docker.ReadResources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) planDockerResource(w http.ResponseWriter, r *http.Request) {
	var q docker.ResourceRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pl, err := s.Docker.PlanResource(r.Context(), q)
	if err != nil {
		writeDockerResourceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyDockerResource(w http.ResponseWriter, r *http.Request) {
	var q docker.ResourceRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	log, err := s.Docker.ApplyResource(r.Context(), q)
	slog.Info("docker removal", "action", q.Action, "id", q.ID, "name", q.Name, "user", User(r.Context()), "ok", err == nil)
	if err != nil {
		writeDockerResourceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"log": log})
}

func writeDockerResourceError(w http.ResponseWriter, err error) {
	if errors.Is(err, docker.ErrStale) {
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
		return
	}
	if errors.Is(err, docker.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
