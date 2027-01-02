package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"packrat/internal/files"
	"packrat/internal/restic"
)

// viewFile is one file to show, wherever it is.
type viewFile struct {
	entry files.Entry
	tag   string // its ETag ("" = none)
	// read streams n bytes from off (0, size: all of it). Without parts
	// it's always read whole (a backup).
	read  func(ctx context.Context, off, n int64, w io.Writer) error
	parts bool
	fail  func(http.ResponseWriter, error)
}

// filesView sends one file for the browser to show (owner, 2027-01-02).
// Shares hold files anyone may have put there, and this answers from
// Packrat's own origin: only types that can't run as a page are named,
// everything else is plain text or refused, and the headers turn off
// whatever a file could still try when it's opened by its address.
func (s *Server) filesView(w http.ResponseWriter, r *http.Request) {
	f, ok := s.viewFile(w, r)
	if !ok {
		return
	}
	if f.entry.Dir {
		writeError(w, http.StatusBadRequest, "invalid", f.entry.Name+" is a folder")
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	typ := files.ViewType(f.entry.Name)
	policy := "frame-ancestors 'self'"
	if typ != "application/pdf" { // the browsers' PDF viewers don't work with these
		policy += "; default-src 'none'; style-src 'unsafe-inline'; img-src data:; media-src 'self'; sandbox"
	}
	h.Set("Content-Security-Policy", policy)
	if f.tag != "" {
		h.Set("ETag", f.tag)
	}
	if typ == "" || r.URL.Query().Get("text") == "1" {
		s.viewText(w, r, f)
		return
	}
	// the browser may keep it, and asks each time whether it changed
	h.Set("Cache-Control", "private, no-cache")
	h.Set("Content-Type", typ)
	if f.tag != "" && r.Header.Get("If-None-Match") == f.tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	off, n, status := int64(0), f.entry.Size, http.StatusOK
	if f.parts {
		h.Set("Accept-Ranges", "bytes")
		if rg := r.Header.Get("Range"); rg != "" && (r.Header.Get("If-Range") == "" || f.tag != "" && r.Header.Get("If-Range") == f.tag) {
			a, b, ok := files.ByteRange(rg, f.entry.Size)
			if !ok {
				h.Set("Content-Range", fmt.Sprintf("bytes */%d", f.entry.Size))
				writeError(w, http.StatusRequestedRangeNotSatisfiable, "invalid", "that part isn't in the file")
				return
			}
			off, n, status = a, b, http.StatusPartialContent
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, a+b-1, f.entry.Size))
		}
	}
	h.Set("Content-Length", strconv.FormatInt(n, 10))
	if r.Method == http.MethodHead || n == 0 {
		w.WriteHeader(status)
		return
	}
	// the status goes out with the first bytes, so a file that can't be
	// read still answers why
	cw := &sentWriter{ResponseWriter: &lateStatus{ResponseWriter: w, code: status}}
	endStream(cw, f.read(r.Context(), off, n, cw), func(_ http.ResponseWriter, err error) {
		for _, k := range []string{"Content-Range", "Accept-Ranges", "ETag", "Cache-Control"} {
			h.Del(k)
		}
		f.fail(w, err)
	})
}

// lateStatus sends its status with the first bytes.
type lateStatus struct {
	http.ResponseWriter
	code int
}

func (l *lateStatus) Write(b []byte) (int, error) {
	if l.code != 0 {
		l.ResponseWriter.WriteHeader(l.code)
		l.code = 0
	}
	return l.ResponseWriter.Write(b)
}

func (l *lateStatus) Flush() {
	if f, ok := l.ResponseWriter.(http.Flusher); ok && l.code == 0 {
		f.Flush()
	}
}

// viewText sends a file as text, whole, if that's what it is.
func (s *Server) viewText(w http.ResponseWriter, r *http.Request, f viewFile) {
	tooLarge := func() {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("%s is too large to open here (text files up to 2 MiB open): download it instead", f.entry.Name))
	}
	if f.entry.Size > files.ViewTextMax {
		tooLarge()
		return
	}
	b := &limitBuffer{max: files.ViewTextMax}
	if f.entry.Size > 0 {
		if err := f.read(r.Context(), 0, f.entry.Size, b); err != nil {
			if b.over {
				tooLarge()
				return
			}
			w.Header().Del("ETag")
			f.fail(w, err)
			return
		}
	}
	if !files.IsText(b.Bytes()) {
		writeError(w, http.StatusUnsupportedMediaType, "not_text", f.entry.Name+" isn't a file Packrat can show: it isn't UTF-8 text. Download it instead")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", files.TextType)
	w.Write(b.Bytes()) //nolint:errcheck
}

// limitBuffer keeps what's written to it, up to max.
type limitBuffer struct {
	bytes.Buffer
	max  int
	over bool
}

func (l *limitBuffer) Write(b []byte) (int, error) {
	if l.Len()+len(b) > l.max {
		l.over = true
		return 0, io.ErrShortWrite
	}
	return l.Buffer.Write(b)
}

// viewFile finds the file a request names: on a remote, in a backup, in a
// snapshot or as it is now.
func (s *Server) viewFile(w http.ResponseWriter, r *http.Request) (viewFile, bool) {
	q := r.URL.Query()
	p := q.Get("path")
	if rname, ok := s.remote(r, q.Get("place")); ok {
		dir, name := path.Split(strings.Trim(p, "/"))
		es, err := s.Remotes.Ls(r.Context(), rname, dir, true)
		if err != nil {
			writeRemotesError(w, err)
			return viewFile{}, false
		}
		for _, e := range es {
			if e.Name == name {
				return viewFile{entry: files.Entry{Name: name, Dir: e.Dir, Size: e.Size, MTime: e.MTime}, parts: true, fail: writeFilesError,
					tag: fmt.Sprintf(`"%x-%x"`, e.MTime.UnixNano(), e.Size),
					read: func(ctx context.Context, off, n int64, w io.Writer) error {
						return s.Remotes.GetPart(ctx, s.streamer(), rname, p, off, n, w)
					}}, true
			}
		}
		writeError(w, http.StatusNotFound, "not_found", "there is no "+p+" on "+rname)
		return viewFile{}, false
	}
	if repo, id, ok := resticSnap(q.Get("snapshot")); ok {
		_, full, ok := s.backupPlace(w, r, q.Get("place"), p)
		if !ok {
			return viewFile{}, false
		}
		nodes, err := s.Restic.Ls(r.Context(), repo, id, path.Dir(full))
		if err != nil {
			writeResticError(w, err)
			return viewFile{}, false
		}
		i := slices.IndexFunc(nodes, func(n restic.Node) bool { return n.Path == full })
		if i < 0 {
			writeError(w, http.StatusNotFound, "not_found", p+" isn't in that backup")
			return viewFile{}, false
		}
		n := nodes[i]
		return viewFile{entry: files.Entry{Name: n.Name, Dir: n.Dir, Size: n.Size, MTime: n.MTime}, fail: writeResticError,
			read: func(ctx context.Context, _, _ int64, w io.Writer) error {
				return s.Restic.Dump(ctx, repo, id, n.Path, false, w)
			}}, true
	}
	pl, root, ok := s.filesPlace(w, r, q.Get("place"))
	if !ok {
		return viewFile{}, false
	}
	if snap := q.Get("snapshot"); snap != "" {
		var in []string
		if root, in, ok = s.snapshotItems(w, r, pl, snap, []string{p}); !ok {
			return viewFile{}, false
		}
		p = in[0]
	}
	who := s.who(r)
	st, err := s.Files.Run(r.Context(), who, files.Req{Op: "stat", Root: root, Path: p, Follow: true}, nil)
	if err != nil {
		writeFilesError(w, err)
		return viewFile{}, false
	}
	return viewFile{entry: *st.Entry, tag: files.ETag(*st.Entry), parts: true, fail: writeFilesError,
		read: func(ctx context.Context, off, n int64, w io.Writer) error {
			return s.Files.Stream(ctx, who, files.Req{Op: "get", Root: root, Path: p, Offset: off, Length: n}, nil, w)
		}}, true
}
