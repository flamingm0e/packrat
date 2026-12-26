package api

// The recycle bin in Files (owner, 2026-12-19): what each delete put in a
// share's recycle bins, to put back or delete for good before Packrat
// empties it after 14 days. A share user reaches only their own deletes;
// an admin everyone's. The helper does the work, as the user (files/bin.go).

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"packrat/internal/files"
	"packrat/internal/tz"
)

// FilesBin is GET /api/v1/files/bin.
type FilesBin struct {
	Place   string            `json:"place"`
	Days    int               `json:"days"` // how long a delete is kept
	Deletes []files.BinDelete `json:"deletes"`
}

// FilesBinChange is a request to restore or delete deletes, or to empty
// the bin (all of who's deletes, or, for an admin, user's; with
// OlderDays, only those older than that).
type FilesBinChange struct {
	Place     string   `json:"place"`
	IDs       []string `json:"ids,omitempty"`
	User      string   `json:"user,omitempty"`
	OlderDays int      `json:"older_days,omitempty"`
}

// FilesBinResult is what a restore, delete or empty did.
type FilesBinResult struct {
	Done int `json:"done"` // items restored, or deletes removed
	// Left: a restore: items that stayed in the bin, as something has
	// their place now (paths in the share)
	Left []string `json:"left,omitempty"`
}

// binPlace finds the share a bin request names: remotes have none.
func (s *Server) binPlace(w http.ResponseWriter, r *http.Request, place string) (files.Place, bool) {
	if _, ok := s.remote(r, place); ok {
		writeError(w, http.StatusBadRequest, "invalid", "a remote has no recycle bin: deleting there is permanent")
		return files.Place{}, false
	}
	p, _, ok := s.filesPlace(w, r, place)
	return p, ok
}

// binList lists the deletes who may reach in p, those older than
// olderDays only when it's above 0.
func (s *Server) binList(r *http.Request, p files.Place, user string, olderDays int) ([]files.BinDelete, error) {
	who := s.who(r)
	res, err := s.Files.Run(r.Context(), who, files.Req{Op: "binls", Root: p.Root, Tops: s.Files.BinTops(r.Context(), p), User: files.BinUser(who, user)}, nil)
	if err != nil {
		return nil, err
	}
	out := []files.BinDelete{}
	cut := tz.Now().Add(-time.Duration(olderDays) * 24 * time.Hour)
	for _, d := range res.Bin {
		if olderDays <= 0 || d.Deleted.Before(cut) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *Server) filesBin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p, ok := s.binPlace(w, r, q.Get("place"))
	if !ok {
		return
	}
	older := 0
	if v := q.Get("older_days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid", "older_days is a number of days")
			return
		}
		older = n
	}
	ds, err := s.binList(r, p, q.Get("user"), older)
	if err != nil {
		writeFilesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, FilesBin{Place: p.Name, Days: files.RecycleDays, Deletes: ds})
}

// filesBinChange: restore, delete (the deletes named) or empty.
func (s *Server) filesBinChange(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var c FilesBinChange
		if err := decode(r, &c); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		p, ok := s.binPlace(w, r, c.Place)
		if !ok {
			return
		}
		who := s.who(r)
		if !s.Files.CanWrite(who, p) {
			writeReadOnly(w, p)
			return
		}
		ids := c.IDs
		switch op {
		case "empty":
			if c.OlderDays < 0 {
				writeError(w, http.StatusBadRequest, "invalid", "older_days is a number of days")
				return
			}
			ds, err := s.binList(r, p, c.User, c.OlderDays)
			if err != nil {
				writeFilesError(w, err)
				return
			}
			ids = nil
			for _, d := range ds {
				ids = append(ids, d.ID)
			}
			if len(ids) == 0 {
				writeJSON(w, http.StatusOK, FilesBinResult{})
				return
			}
		default:
			if len(ids) == 0 {
				writeError(w, http.StatusBadRequest, "invalid", "name the deletes (ids, from GET /api/v1/files/bin)")
				return
			}
		}
		hop := map[string]string{"restore": "binrestore", "delete": "binrm", "empty": "binrm"}[op]
		res, err := s.Files.Run(r.Context(), who, files.Req{Op: hop, Root: p.Root, Tops: s.Files.BinTops(r.Context(), p), User: files.BinUser(who, ""), IDs: ids}, nil)
		if err != nil {
			writeFilesError(w, err)
			return
		}
		slog.Info("files", "op", "bin "+op, "user", who.Name, "place", placeName(p), "deletes", len(ids), "done", res.Done)
		writeJSON(w, http.StatusOK, FilesBinResult{Done: res.Done, Left: res.Left})
	}
}
