package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"packrat/internal/appdata"
	"packrat/internal/jobs"
	"packrat/internal/restic"
)

func writeResticError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, restic.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, restic.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), restic.ErrInput.Error()+": "))
	default:
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
	}
}

// resticOverview reads the repositories (cached two minutes; ?fresh=1
// reads them again). Works in read-only mode.
func (s *Server) resticOverview(w http.ResponseWriter, r *http.Request) {
	ov, err := s.Restic.Read(r.Context(), r.URL.Query().Get("fresh") == "1")
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// resticStacks lists the managed stacks, and what a restic plan can back up
// of each (Phase 18 part 3).
func (s *Server) resticStacks(w http.ResponseWriter, r *http.Request) {
	out := []appdata.Stack{}
	if s.Restic.AppData != nil {
		var err error
		if out, err = s.Restic.AppData(r.Context(), r.URL.Query().Get("plan"), r.URL.Query().Get("sizes") == "1"); err != nil {
			writeResticError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"stacks": out})
}

// planRestic works in read-only mode: plans change nothing.
func (s *Server) planRestic(w http.ResponseWriter, r *http.Request) {
	var q restic.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Restic.Plan(r.Context(), q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyRestic(w http.ResponseWriter, r *http.Request) {
	var q restic.Request
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Restic.Apply(r.Context(), q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// planResticRepo works in read-only mode: plans change nothing (Phase 13).
func (s *Server) planResticRepo(w http.ResponseWriter, r *http.Request) {
	var q restic.RepoRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Restic.PlanRepo(r.Context(), q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyResticRepo(w http.ResponseWriter, r *http.Request) {
	var q restic.RepoRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Restic.ApplyRepo(r.Context(), q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// planResticCopy works in read-only mode: plans change nothing (Phase 24).
func (s *Server) planResticCopy(w http.ResponseWriter, r *http.Request) {
	var q restic.CopyRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Restic.PlanCopy(r.Context(), q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) applyResticCopy(w http.ResponseWriter, r *http.Request) {
	var q restic.CopyRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	res, err := s.Restic.ApplyCopy(r.Context(), q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- Restore points (Phase 13) ------------------------------------------------
// Admins only (the guard: share users reach Files and /me), Q25. Reads
// work in read-only mode; a restore is a change (s.changes).

func (s *Server) resticRepoSnapshots(w http.ResponseWriter, r *http.Request) {
	snaps, err := s.Restic.RepoSnapshots(r.Context(), r.PathValue("name"), r.URL.Query().Get("fresh") == "1")
	if err != nil {
		writeResticError(w, err)
		return
	}
	snaps = s.Restic.InSource(r.Context(), r.PathValue("name"), snaps)
	writeJSON(w, http.StatusOK, map[string]any{"repository": r.PathValue("name"), "snapshots": snaps})
}

// resticRepoLocks reads a repository's locks (Phase 14). Works in
// read-only mode.
func (s *Server) resticRepoLocks(w http.ResponseWriter, r *http.Request) {
	ls, err := s.Restic.RepoLocks(r.Context(), r.PathValue("name"))
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ls)
}

func (s *Server) resticLs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	nodes, err := s.Restic.Ls(r.Context(), r.PathValue("name"), q.Get("snapshot"), q.Get("path"))
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"repository": r.PathValue("name"), "snapshot": q.Get("snapshot"), "path": path.Clean(q.Get("path")), "nodes": nodes})
}

// resticDump streams a file from a snapshot, or a folder as a .zip.
func (s *Server) resticDump(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := path.Clean(q.Get("path"))
	nodes, err := s.Restic.Ls(r.Context(), r.PathValue("name"), q.Get("snapshot"), path.Dir(p))
	if err != nil {
		writeResticError(w, err)
		return
	}
	i := slices.IndexFunc(nodes, func(n restic.Node) bool { return n.Path == p })
	if i < 0 {
		writeError(w, http.StatusNotFound, "not_found", p+" isn't in the snapshot")
		return
	}
	s.resticSend(w, r, r.PathValue("name"), q.Get("snapshot"), nodes[i])
}

// resticSend streams one node of a snapshot: a file as it is, a folder
// as a .zip of its contents.
func (s *Server) resticSend(w http.ResponseWriter, r *http.Request, repo, snapshot string, n restic.Node) {
	if n.Dir {
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": n.Name + ".zip"}))
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": n.Name}))
		w.Header().Set("Content-Length", strconv.FormatInt(n.Size, 10))
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	cw := &sentWriter{ResponseWriter: w}
	endStream(cw, s.Restic.Dump(r.Context(), repo, snapshot, n.Path, n.Dir, cw), func(w http.ResponseWriter, err error) { writeResticError(w, err) })
}

// poolFree is the mounted pool or single disk that holds dir and its free
// space (Q29; single disks: owner, 2026-12-22). A restore keeps the files'
// owners, which exFAT and FAT can't, and writes, so not a read-only mount.
func (s *Server) poolFree(ctx context.Context, dir string) (string, int64, error) {
	inv, err := s.Inventory(ctx)
	if err != nil {
		return "", 0, err
	}
	pl, ok := poolRoot(inv, dir)
	if !ok {
		if pl, ok = diskRoot(inv, dir); ok && (pl.Engine == "exfat" || pl.Engine == "vfat") {
			return "", 0, fmt.Errorf("%w: %s is on an exFAT or FAT disk, which can't keep the files' owners: restore into another folder", restic.ErrInput, dir)
		}
	}
	if !ok {
		return "", 0, fmt.Errorf("%w: %s isn't on a pool or a single disk: restore into a folder on one", restic.ErrInput, dir)
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(pl.Mountpoint, &st); err != nil {
		return "", 0, err
	}
	if st.Flags&1 != 0 { // ST_RDONLY
		return "", 0, fmt.Errorf("%w: %s is mounted read-only: restore into another folder", restic.ErrInput, pl.Mountpoint)
	}
	return path.Clean(pl.Mountpoint), int64(st.Bavail) * int64(st.Bsize), nil
}

func (s *Server) planResticRestore(w http.ResponseWriter, r *http.Request) {
	var q restic.RestoreRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pl, err := s.Restic.PlanRestore(r.Context(), q, s.poolFree)
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

// applyResticRestore queues the reviewed restore as a job.
func (s *Server) applyResticRestore(w http.ResponseWriter, r *http.Request) {
	var q restic.RestoreRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	j, pl, err := s.queueRestore(r, q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": pl, "job": j})
}

// queueRestore reviews a restore again and queues it, if it's the one
// reviewed (its revision).
func (s *Server) queueRestore(r *http.Request, q restic.RestoreRequest) (*jobs.Job, *restic.RestorePlan, error) {
	if s.Jobs == nil {
		return nil, nil, fmt.Errorf("%w: jobs aren't available", restic.ErrInput)
	}
	pl, err := s.Restic.PlanRestore(r.Context(), q, s.poolFree)
	if err != nil {
		return nil, nil, err
	}
	if q.Revision == "" {
		return nil, nil, fmt.Errorf("%w: apply needs the revision of the restore you reviewed", restic.ErrInput)
	}
	if q.Revision != pl.Revision {
		return nil, nil, restic.ErrStale
	}
	j, err := s.Jobs.SubmitRestore(r.Context(), jobs.RestoreJob{Repository: pl.Repository, Snapshot: pl.Snapshot, Paths: pl.Paths, Into: pl.Into, Mount: pl.Mount, Commands: pl.Commands}, User(r.Context()))
	if err != nil {
		return nil, nil, err
	}
	slog.Info("restic restore queued", "repository", pl.Repository, "snapshot", pl.Snapshot, "items", len(pl.Paths), "user", User(r.Context()))
	return j, pl, nil
}
