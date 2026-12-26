package api

import (
	"log/slog"
	"net/http"
	"strings"

	"packrat/internal/manage"
)

// ---- a single disk: mount, format, unmount (Storage, Phase 10) ----

func singleDiskOptions(r *http.Request) (manage.Options, bool) {
	var o manage.Options
	if err := decode(r, &o); err != nil {
		return o, false
	}
	return o, o.Action == "mount-disk" || o.Action == "format-disk" || o.Action == "unmount-disk"
}

func (s *Server) planSingleDisk(w http.ResponseWriter, r *http.Request) {
	o, ok := singleDiskOptions(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "action: mount-disk, format-disk or unmount-disk")
		return
	}
	pl, err := s.Manage.Plan(r.Context(), o)
	if err != nil {
		writeManageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applySingleDisk(w http.ResponseWriter, r *http.Request) {
	o, ok := singleDiskOptions(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "action: mount-disk, format-disk or unmount-disk")
		return
	}
	res, err := s.Manage.Apply(r.Context(), o, User(r.Context()))
	if err != nil {
		writeManageError(w, err)
		return
	}
	slog.Info("single disk", "action", o.Action, "disks", strings.Join(o.Disks, ","), "at", res.Plan.Name, "user", User(r.Context()), "ok", res.OK)
	writeJSON(w, http.StatusOK, res)
}
