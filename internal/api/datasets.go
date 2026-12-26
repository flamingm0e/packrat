package api

import (
	"errors"
	"net/http"
	"strings"

	"packrat/internal/datasets"
)

func writeDatasetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, datasets.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, datasets.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), datasets.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

func (s *Server) listDatasets(w http.ResponseWriter, r *http.Request) {
	ds, err := s.Datasets.List(r.Context(), r.URL.Query().Get("pool"))
	if err != nil {
		writeDatasetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pool": r.URL.Query().Get("pool"), "datasets": ds, "presets": datasets.PresetNames})
}

func (s *Server) listSnapshots(w http.ResponseWriter, r *http.Request) {
	sn, err := s.Datasets.Snapshots(r.Context(), r.URL.Query().Get("name"))
	if err != nil {
		writeDatasetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": sn})
}

// planDataset works in read-only mode: plans change nothing.
func (s *Server) planDataset(w http.ResponseWriter, r *http.Request) {
	var q datasets.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Datasets.Plan(r.Context(), q)
	if err != nil {
		writeDatasetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyDataset(w http.ResponseWriter, r *http.Request) {
	var q datasets.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Datasets.Apply(r.Context(), q)
	if err != nil {
		writeDatasetError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
