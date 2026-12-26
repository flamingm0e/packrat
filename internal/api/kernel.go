package api

import "net/http"

// kernel is the kernel/ZFS guard's latest report (checked now if none).
func (s *Server) kernel(w http.ResponseWriter, r *http.Request) {
	rep := s.Kernel.Last()
	if rep == nil {
		// Not checked yet: look, but never act on a status request.
		var err error
		if rep, err = s.Kernel.Observe(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "failed", err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, rep)
}

// kernelCheck checks now. In managing mode it may change the boot
// default (to a kernel with a working ZFS module); in read-only mode it
// only reports.
func (s *Server) kernelCheck(w http.ResponseWriter, r *http.Request) {
	rep, err := s.Kernel.Check(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}
