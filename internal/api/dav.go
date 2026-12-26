package api

import (
	"errors"
	"net/http"

	"packrat/internal/dav"
)

// ---- WebDAV passwords (Users) ----

func (s *Server) listDAVPasswords(w http.ResponseWriter, r *http.Request) {
	ps, err := s.DAV.Passwords(r.PathValue("name"))
	if err != nil {
		writeDAVError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ps)
}

// addDAVPassword makes a device's WebDAV password: the answer is the only
// time it's shown.
func (s *Server) addDAVPassword(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Name string `json:"name"`
	}
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	pw, err := s.DAV.Add(r.PathValue("name"), q.Name)
	if err != nil {
		writeDAVError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": q.Name, "password": pw})
}

func (s *Server) removeDAVPassword(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Name string `json:"name"`
	}
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	if err := s.DAV.Remove(r.PathValue("name"), q.Name); err != nil {
		writeDAVError(w, err)
		return
	}
	s.listDAVPasswords(w, r)
}

func writeDAVError(w http.ResponseWriter, err error) {
	if errors.Is(err, dav.ErrInput) {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "failed", err.Error())
}
