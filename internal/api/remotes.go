package api

import (
	"errors"
	"io/fs"
	"net/http"

	"packrat/internal/remotes"
)

// Storage › Remotes (#115): rclone remotes. Admins only (a share user's
// session never reaches these routes).

// RemotesView is GET /api/v1/remotes.
type RemotesView struct {
	Installed bool             `json:"installed"` // rclone is installed
	Remotes   []remotes.Remote `json:"remotes"`
	Mounts    []remotes.Mount  `json:"mounts"`
	// PoolRoots are the mount points a mount's cache may go on.
	PoolRoots []string `json:"pool_roots"`
	Error     string   `json:"error,omitempty"`
}

func writeRemotesError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, remotes.ErrStale):
		writeError(w, http.StatusConflict, "plan_changed", err.Error())
	case errors.Is(err, remotes.ErrInput):
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, remotes.ErrExists), errors.Is(err, fs.ErrExist):
		writeError(w, http.StatusConflict, "exists", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "remotes", err.Error())
	}
}

func (s *Server) listRemotes(w http.ResponseWriter, r *http.Request) {
	v := RemotesView{Remotes: []remotes.Remote{}}
	_, err := s.Remotes.Providers(r.Context())
	v.Installed = err == nil
	if rs, err := s.Remotes.List(r.Context()); err != nil {
		v.Error = err.Error()
	} else {
		v.Remotes = rs
	}
	v.Mounts = s.Remotes.Mounts(r.Context())
	v.PoolRoots = s.poolRoots(r)
	writeJSON(w, http.StatusOK, v)
}

// poolRoots are the mount points of the mounted pools.
func (s *Server) poolRoots(r *http.Request) []string {
	out := []string{}
	if inv, err := s.Inventory(r.Context()); err == nil {
		for _, p := range inv.Pools {
			if p.Imported && p.Mountpoint != "" && p.Mountpoint != "/" && p.Engine != "mergerfs" {
				out = append(out, p.Mountpoint)
			}
		}
	}
	return out
}

func (s *Server) mountRemote(apply bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q remotes.MountRequest
		if err := decode(r, &q); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		var pl *remotes.MountPlan
		var err error
		if apply {
			pl, err = s.Remotes.ApplyMount(r.Context(), q, s.poolRoots(r))
		} else {
			pl, err = s.Remotes.PlanMount(r.Context(), q, s.poolRoots(r))
		}
		if err != nil {
			writeRemotesError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, pl)
	}
}

func (s *Server) unmountRemote(w http.ResponseWriter, r *http.Request) {
	var q RemoteName
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.Remotes.Unmount(r.Context(), q.Name); err != nil {
		writeRemotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"unmounted": q.Name})
}

// ProviderView is a backend for the New remote form: its main options.
type ProviderView struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Options     []remotes.Option `json:"options"`
}

func (s *Server) remoteProviders(w http.ResponseWriter, r *http.Request) {
	ps, err := s.Remotes.Providers(r.Context())
	if err != nil {
		writeRemotesError(w, err)
		return
	}
	out := []ProviderView{}
	for _, p := range ps {
		if p.Hide {
			continue
		}
		v := ProviderView{Name: p.Name, Description: p.Description, Options: []remotes.Option{}}
		for _, o := range p.Options {
			if !o.Advanced && o.Hide == 0 {
				v.Options = append(v.Options, o)
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) addRemote(w http.ResponseWriter, r *http.Request) {
	var q remotes.AddRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.Remotes.Add(r.Context(), q); err != nil {
		writeRemotesError(w, err)
		return
	}
	c, _ := s.Remotes.Test(r.Context(), q.Name)
	writeJSON(w, http.StatusOK, map[string]any{"name": q.Name, "check": c})
}

// RemoteImport is POST /api/v1/remotes/import/preview and /import.
type RemoteImport struct {
	Content string   `json:"content"`
	Pick    []string `json:"pick,omitempty"`
}

func decodeBig(r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 1<<20)
	return decodeNoLimit(r, v)
}

func (s *Server) previewImport(w http.ResponseWriter, r *http.Request) {
	var q RemoteImport
	if err := decodeBig(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	pv, _, err := s.Remotes.PreviewImport(q.Content)
	if err != nil {
		writeRemotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pv)
}

func (s *Server) importRemotes(w http.ResponseWriter, r *http.Request) {
	var q RemoteImport
	if err := decodeBig(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	added, err := s.Remotes.Import(q.Content, q.Pick)
	if err != nil {
		writeRemotesError(w, err)
		return
	}
	checks := map[string]remotes.Check{}
	for _, n := range added {
		checks[n], _ = s.Remotes.Test(r.Context(), n)
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added, "checks": checks})
}

// RemoteName is POST /api/v1/remotes/test and /remove.
type RemoteName struct {
	Name string `json:"name"`
}

func (s *Server) testRemote(w http.ResponseWriter, r *http.Request) {
	var q RemoteName
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	c, err := s.Remotes.Test(r.Context(), q.Name)
	if err != nil {
		writeRemotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) removeRemote(w http.ResponseWriter, r *http.Request) {
	var q RemoteName
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.Remotes.Remove(q.Name); err != nil {
		writeRemotesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": q.Name})
}
