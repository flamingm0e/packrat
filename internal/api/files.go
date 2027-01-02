package api

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/files"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/remotes"
	"packrat/internal/restic"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// FolderList is GET /api/v1/files/folders: the folders directly inside a
// folder of a pool, or of a disk mounted on its own (the share folder
// picker, #113).
type FolderList struct {
	Pool    string         `json:"pool"`
	Root    string         `json:"root"` // the pool's (or disk's) mount point
	Path    string         `json:"path"`
	Items   int            `json:"items"` // everything directly inside, files and hidden ones too (-1: unreadable)
	Folders []files.Folder `json:"folders"`
}

// poolRoot finds the mounted pool whose mount point holds p (the deepest
// one, so a ZFS dataset's own mount wins over its pool's).
func poolRoot(inv *inventory.Inventory, p string) (inventory.Pool, bool) {
	p = path.Clean(p)
	var best inventory.Pool
	for _, pl := range inv.Pools {
		mp := path.Clean(pl.Mountpoint)
		if !pl.Imported || pl.Mountpoint == "" || mp == "/" {
			continue
		}
		if (p == mp || strings.HasPrefix(p, mp+"/")) && len(mp) > len(best.Mountpoint) {
			best = pl
		}
	}
	return best, best.Name != ""
}

// diskRoot is the single disk that holds p, in a pool's shape.
func diskRoot(inv *inventory.Inventory, p string) (inventory.Pool, bool) {
	d, ok := files.DiskAt(inv, p)
	return inventory.Pool{Name: d.Name, Engine: d.Engine, Mountpoint: d.Root, Imported: ok}, ok
}

// listFolders lists folders inside a pool, a single disk or a mounted
// remote only: never system folders.
func (s *Server) listFolders(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	inv := s.inv(w, r)
	if inv == nil {
		return
	}
	pl, ok := poolRoot(inv, p)
	if !ok {
		pl, ok = diskRoot(inv, p)
	}
	if !ok && s.Remotes != nil { // a mounted remote (#115) is a root too
		for _, mt := range s.Remotes.Mounts(r.Context()) {
			if mt.Active && (path.Clean(p) == mt.At || strings.HasPrefix(path.Clean(p), mt.At+"/")) {
				pl, ok = inventory.Pool{Name: mt.Remote, Engine: "rclone", Mountpoint: mt.At, Imported: true}, true
			}
		}
	}
	if !ok {
		writeError(w, http.StatusBadRequest, "not_in_pool", "pick a folder inside the mount point of a pool or a single disk")
		return
	}
	shared := map[string]string{}
	if s.Shares != nil {
		if ov, err := s.Shares.List(r.Context()); err == nil {
			for _, sh := range ov.Shares {
				shared[path.Clean(sh.Path)] = sh.Name
			}
		}
	}
	fs, err := files.Folders(pl.Mountpoint, p, shared)
	switch {
	case errors.Is(err, files.ErrOutside):
		writeError(w, http.StatusBadRequest, "not_in_pool", err.Error())
		return
	case err != nil:
		writeError(w, http.StatusNotFound, "not_found", "can't open "+path.Clean(p)+": "+err.Error())
		return
	}
	n, err := files.Count(pl.Mountpoint, p)
	if err != nil {
		n = -1
	}
	writeJSON(w, http.StatusOK, FolderList{Pool: pl.Name, Root: pl.Mountpoint, Path: path.Clean(p), Items: n, Folders: fs})
}

// ---- Files (#114) -------------------------------------------------------------

// who is the session's Files identity: admins (and pkr on the box) act
// as root across every share; a share user as themself.
func (s *Server) who(r *http.Request) files.Who {
	return files.Who{Name: User(r.Context()), Admin: s.Role(r.Context()) == "admin"}
}

// FilesPlaces is GET /api/v1/files/places.
type FilesPlaces struct {
	User   string        `json:"user"`
	Admin  bool          `json:"admin"`
	Shares []files.Place `json:"shares"`
	// Remotes: rclone remotes (admins only).
	Remotes []files.Place `json:"remotes"`
	// Pools and Disks: the mounted pools, and the disks mounted outside a
	// pool, opened as root (admins only; owner, 2026-12-20).
	Pools []files.Place `json:"pools"`
	Disks []files.Place `json:"disks"`
	// ReadOnly: Packrat is in read-only mode, so Files only browses.
	ReadOnly bool `json:"read_only"`
}

func (s *Server) filesPlaces(w http.ResponseWriter, r *http.Request) {
	who := s.who(r)
	ps, err := s.Files.Shares(r.Context(), who)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "files", err.Error())
		return
	}
	for i := range ps {
		ps[i].ID = ps[i].Name
		ps[i].CanWrite = s.Files.CanWrite(who, ps[i])
	}
	v := FilesPlaces{User: who.Name, Admin: who.Admin, Shares: nonNil(ps), Remotes: []files.Place{}, Pools: []files.Place{}, Disks: []files.Place{}, ReadOnly: !s.managing()}
	ms, err := s.Files.Mounts(r.Context(), who)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "files", err.Error())
		return
	}
	for _, m := range ms {
		m.Free = files.FreeAt(m.Root)
		if m.Kind == files.KindPool {
			v.Pools = append(v.Pools, m)
		} else {
			v.Disks = append(v.Disks, m)
		}
	}
	if who.Admin && s.Remotes != nil {
		if rs, err := s.Remotes.List(r.Context()); err == nil {
			for _, rm := range rs {
				v.Remotes = append(v.Remotes, files.Place{ID: "remote:" + rm.Name, Name: rm.Name, Kind: "remote", Root: rm.Name + ":", Engine: rm.Type, CanWrite: true})
			}
		}
	}
	writeJSON(w, http.StatusOK, v)
}

// remote reports whether a Files request names an rclone remote (admins
// only), so the handler uses rclone instead of the helper.
// A remote is named "remote:NAME" (#122): a share and a remote may have
// the same name. A plain name is the share if there is one, else the
// remote (older clients). It returns the remote's own name.
func (s *Server) remote(r *http.Request, place string) (string, bool) {
	if s.Remotes == nil || !s.who(r).Admin {
		return "", false
	}
	_, err := s.Files.Place(r.Context(), s.who(r), strings.TrimPrefix(place, "remote:"))
	rs, lerr := s.Remotes.List(r.Context())
	if lerr != nil {
		return "", false
	}
	var names []string
	for _, rm := range rs {
		names = append(names, rm.Name)
	}
	return pickRemote(place, err == nil && !strings.HasPrefix(place, "remote:"), names)
}

// pickRemote: "remote:NAME" is that remote; a plain name is a remote only
// when no share has it.
func pickRemote(place string, shareNamed bool, remotes []string) (string, bool) {
	name, explicit := strings.CutPrefix(place, "remote:")
	if !explicit && shareNamed {
		return "", false
	}
	if slices.Contains(remotes, name) {
		return name, true
	}
	return "", false
}

// streamer is the host that streams rclone's input and output; writes
// follow read-only mode like every other command.
func (s *Server) streamer() remotes.Streamer {
	return sys.Host{ReadOnly: func() bool { return !s.managing() }}
}

// filesPlace finds the place a request names, and its folder.
func (s *Server) filesPlace(w http.ResponseWriter, r *http.Request, place string) (files.Place, string, bool) {
	p, err := s.Files.Place(r.Context(), s.who(r), place)
	if err != nil {
		writeError(w, http.StatusNotFound, "no_place", err.Error())
		return p, "", false
	}
	return p, p.Root, true
}

// snapshotItems finds where items of a share (paths in it) are in a
// snapshot: the root to read from and their paths in it. The snapshot is
// of the dataset their folder is on, so they must share one.
func (s *Server) snapshotItems(w http.ResponseWriter, r *http.Request, p files.Place, snap string, paths []string) (string, []string, bool) {
	root, in := "", make([]string, 0, len(paths))
	for _, rel := range paths {
		from, at, err := s.Files.SnapshotItem(r.Context(), p, snap, rel)
		if err != nil {
			writeError(w, http.StatusNotFound, "no_snapshot", err.Error())
			return "", nil, false
		}
		if root != "" && from != root {
			writeError(w, http.StatusBadRequest, "invalid", "these are on different datasets, each with its own snapshots: take them one folder at a time")
			return "", nil, false
		}
		root, in = from, append(in, at)
	}
	return root, in, true
}

// writeReadOnly refuses a change to a share the user may only read (#168).
func writeReadOnly(w http.ResponseWriter, p files.Place) {
	if p.MountReadOnly {
		writeError(w, http.StatusForbidden, "denied", p.Root+" is mounted read-only: nothing in it can change")
		return
	}
	writeError(w, http.StatusForbidden, "denied", "you can read "+p.Name+" but not change it: its access gives you Read")
}

func writeFilesError(w http.ResponseWriter, err error) {
	var he *files.HelperError
	if errors.As(err, &he) {
		code := map[string]int{"not_found": http.StatusNotFound, "denied": http.StatusForbidden, "exists": http.StatusConflict, "changed": http.StatusConflict, "other_fs": http.StatusConflict, "invalid": http.StatusBadRequest, "full": http.StatusInsufficientStorage}[he.Code]
		if code == 0 {
			code = http.StatusInternalServerError
		}
		writeError(w, code, he.Code, he.Msg)
		return
	}
	writeError(w, http.StatusInternalServerError, "files", err.Error())
}

// FilesList is GET /api/v1/files/list.
type FilesList struct {
	Place    string       `json:"place"`
	Path     string       `json:"path"`
	Snapshot string       `json:"snapshot,omitempty"`
	Entries  []FilesEntry `json:"entries"`
	// Hidden is how many names starting with a dot were left out (not
	// counted on a remote).
	Hidden int `json:"hidden,omitempty"`
}

// FilesEntry is an entry with its owner's names.
type FilesEntry struct {
	files.Entry
	Owner string `json:"owner"` // user:group
}

func (s *Server) filesList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if rname, ok := s.remote(r, q.Get("place")); ok {
		es, err := s.Remotes.Ls(r.Context(), rname, q.Get("path"), q.Get("hidden") == "1")
		if err != nil {
			writeRemotesError(w, err)
			return
		}
		out := FilesList{Place: q.Get("place"), Path: strings.Trim(q.Get("path"), "/"), Entries: []FilesEntry{}}
		for _, e := range es {
			out.Entries = append(out.Entries, FilesEntry{Entry: files.Entry{Name: e.Name, Dir: e.Dir, Size: e.Size, MTime: e.MTime, Items: -1}, Owner: "—"})
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	if repo, id, ok := resticSnap(q.Get("snapshot")); ok {
		p, dir, ok := s.backupPlace(w, r, q.Get("place"), q.Get("path"))
		if !ok {
			return
		}
		nodes, err := s.Restic.Ls(r.Context(), repo, id, dir)
		if err != nil {
			writeResticError(w, err)
			return
		}
		out := FilesList{Place: p.Name, Path: path.Clean("/" + q.Get("path"))[1:], Snapshot: q.Get("snapshot"), Entries: []FilesEntry{}}
		for _, n := range nodes {
			owner := n.User + ":" + n.Group
			if n.User == "" {
				owner = s.Files.Names(n.UID, n.GID)
			}
			out.Entries = append(out.Entries, FilesEntry{Entry: files.Entry{Name: n.Name, Dir: n.Dir, Size: n.Size, Items: -1, MTime: n.MTime, Mode: n.Perms, UID: n.UID, GID: n.GID, Link: n.Type == "symlink"}, Owner: owner})
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	p, root, ok := s.filesPlace(w, r, q.Get("place"))
	if !ok {
		return
	}
	dir := q.Get("path")
	if snap := q.Get("snapshot"); snap != "" {
		var err error
		if root, dir, err = s.Files.SnapshotFolder(r.Context(), p, snap, dir); err != nil {
			writeError(w, http.StatusNotFound, "no_snapshot", err.Error())
			return
		}
	}
	res, err := s.Files.Run(r.Context(), s.who(r), files.Req{Op: "ls", Root: root, Path: dir, Hidden: q.Get("hidden") == "1"}, nil)
	if err != nil {
		writeFilesError(w, err)
		return
	}
	out := FilesList{Place: q.Get("place"), Path: path.Clean("/" + q.Get("path"))[1:], Snapshot: q.Get("snapshot"), Entries: []FilesEntry{}, Hidden: res.Hidden}
	for _, e := range res.Entries {
		out.Entries = append(out.Entries, FilesEntry{Entry: e, Owner: s.Files.Names(e.UID, e.GID)})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) filesSnapshots(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.remote(r, r.URL.Query().Get("place")); ok {
		writeJSON(w, http.StatusOK, map[string]any{"place": r.URL.Query().Get("place"), "snapshots": []files.Snapshot{}})
		return
	}
	p, _, ok := s.filesPlace(w, r, r.URL.Query().Get("place"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"place": p.Name, "snapshots": s.Files.Snapshots(r.Context(), p, r.URL.Query().Get("path")), "backups": s.shareBackups(r, p)})
}

// FilesBackup is a restic snapshot of a share's folder (Phase 13): its
// ID for ?snapshot= is restic:<repository>:<snapshot>. Admins only (Q25).
type FilesBackup struct {
	ID         string    `json:"id"`
	Taken      time.Time `json:"taken"`
	Repository string    `json:"repository"`
	Where      string    `json:"where"`
	Plan       string    `json:"plan"`
}

// shareBackups lists the restic snapshots of the plans that back a
// share's folder up (Q28), newest first; nothing for share users. A
// repository that can't be read, or hasn't answered yet, is left out.
func (s *Server) shareBackups(r *http.Request, p files.Place) []FilesBackup {
	out := []FilesBackup{}
	if s.Restic == nil || !s.who(r).Admin {
		return out
	}
	// the share's own snapshots come in the same answer: a repository
	// that is slow or down is left out this time instead of holding them
	late := make(chan time.Time)
	timer := time.AfterFunc(2*time.Second, func() { close(late) })
	defer timer.Stop()
	for _, plan := range s.Restic.SharePlans(p.Root) {
		snaps, _, err := s.Restic.RepoSnapshotsWithin(r.Context(), plan.Repository, false, late)
		if err != nil {
			continue
		}
		for _, sn := range snaps {
			if sn.Plan == plan.Name {
				out = append(out, FilesBackup{ID: "restic:" + plan.Repository + ":" + sn.ID, Taken: sn.Time, Repository: plan.Repository, Where: restic.Where(plan.Repo), Plan: plan.Name})
			}
		}
	}
	slices.SortFunc(out, func(a, b FilesBackup) int { return b.Taken.Compare(a.Taken) })
	return out
}

// resticSnap reads a restic snapshot's ?snapshot= (restic:REPO:ID).
func resticSnap(id string) (repo, snap string, ok bool) {
	rest, ok := strings.CutPrefix(id, "restic:")
	if !ok {
		return "", "", false
	}
	repo, snap, ok = strings.Cut(rest, ":")
	return repo, snap, ok && repo != "" && snap != ""
}

// backupPlace is a share and the full path of rel inside it, for a
// restic snapshot: admins only (Q25), and never outside the share.
func (s *Server) backupPlace(w http.ResponseWriter, r *http.Request, place, rel string) (files.Place, string, bool) {
	if s.Restic == nil || !s.who(r).Admin {
		writeError(w, http.StatusForbidden, "denied", "backups show in Files for admins only")
		return files.Place{}, "", false
	}
	p, err := s.Files.Place(r.Context(), s.who(r), place)
	if err != nil {
		writeError(w, http.StatusNotFound, "no_place", err.Error())
		return p, "", false
	}
	c := path.Clean("/" + rel)
	if strings.Contains(rel, "..") {
		writeError(w, http.StatusBadRequest, "invalid", "a path inside the share, without ..")
		return p, "", false
	}
	return p, path.Clean(p.Root + c), true
}

func (s *Server) filesVersions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if _, ok := s.remote(r, q.Get("place")); ok {
		writeJSON(w, http.StatusOK, map[string]any{"versions": []files.Version{}})
		return
	}
	if q.Get("backups") == "1" {
		s.backupVersions(w, r)
		return
	}
	p, _, ok := s.filesPlace(w, r, q.Get("place"))
	if !ok {
		return
	}
	vs, err := s.Files.Versions(r.Context(), s.who(r), p, q.Get("path"))
	if err != nil {
		writeFilesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": vs})
}

// filesDownload streams one file (?path=) or a zip of several (?zip=1,
// with path repeated).
func (s *Server) filesDownload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if rname, ok := s.remote(r, q.Get("place")); ok {
		paths := q["path"]
		if len(paths) == 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "which files?")
			return
		}
		if q.Get("zip") == "" && len(paths) == 1 {
			dir, name := path.Split(strings.Trim(paths[0], "/"))
			if es, err := s.Remotes.Ls(r.Context(), rname, dir, true); err == nil {
				for _, e := range es {
					if e.Name == name && !e.Dir {
						w.Header().Set("Content-Type", "application/octet-stream")
						w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
						w.Header().Set("Content-Length", strconv.FormatInt(e.Size, 10))
						cw := &sentWriter{ResponseWriter: w}
						endStream(cw, s.Remotes.Get(r.Context(), s.streamer(), rname, paths[0], cw), writeFilesError)
						return
					}
				}
			}
		}
		g := byFolder(paths)
		if len(g) != 1 { // a remote .zip is made from one folder (as #119)
			writeError(w, http.StatusBadRequest, "invalid", "download files from one folder at a time")
			return
		}
		names, dir := g[0].names, g[0].dir
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "files.zip"}))
		cw := &sentWriter{ResponseWriter: w}
		endStream(cw, s.Remotes.Zip(r.Context(), s.streamer(), rname, dir, names, cw), writeFilesError)
		return
	}
	if repo, id, ok := resticSnap(q.Get("snapshot")); ok {
		if len(q["path"]) != 1 {
			writeError(w, http.StatusBadRequest, "invalid", "from a backup, download one file or folder at a time (a folder comes as a .zip)")
			return
		}
		_, full, ok := s.backupPlace(w, r, q.Get("place"), q["path"][0])
		if !ok {
			return
		}
		nodes, err := s.Restic.Ls(r.Context(), repo, id, path.Dir(full))
		if err != nil {
			writeResticError(w, err)
			return
		}
		i := slices.IndexFunc(nodes, func(n restic.Node) bool { return n.Path == full })
		if i < 0 {
			writeError(w, http.StatusNotFound, "not_found", q["path"][0]+" isn't in that backup")
			return
		}
		s.resticSend(w, r, repo, id, nodes[i])
		return
	}
	p, root, ok := s.filesPlace(w, r, q.Get("place"))
	if !ok {
		return
	}
	paths := q["path"]
	if len(paths) == 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "which files?")
		return
	}
	if snap := q.Get("snapshot"); snap != "" {
		if root, paths, ok = s.snapshotItems(w, r, p, snap, paths); !ok {
			return
		}
	}
	who := s.who(r)
	if q.Get("zip") == "" && len(paths) == 1 {
		st, err := s.Files.Run(r.Context(), who, files.Req{Op: "stat", Root: root, Path: paths[0], Follow: true}, nil)
		if err != nil {
			writeFilesError(w, err)
			return
		}
		if !st.Entry.Dir {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": st.Entry.Name}))
			w.Header().Set("Content-Length", strconv.FormatInt(st.Entry.Size, 10))
			w.Header().Set("X-Content-Type-Options", "nosniff")
			cw := &sentWriter{ResponseWriter: w}
			endStream(cw, s.Files.Stream(r.Context(), who, files.Req{Op: "get", Root: root, Path: paths[0]}, nil, cw), writeFilesError)
			return
		}
	}
	name := "files.zip"
	if len(paths) == 1 {
		name = path.Base(paths[0]) + ".zip"
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	cw := &sentWriter{ResponseWriter: w}
	endStream(cw, s.Files.Stream(r.Context(), who, files.Req{Op: "zip", Root: root, Paths: paths}, nil, cw), writeFilesError)
}

// sentWriter counts what a download has sent, so a failure can be told
// apart: before anything went out it's an error answer; after, the
// connection is cut, so the browser sees a broken download instead of a
// short file that looks complete (#268).
type sentWriter struct {
	http.ResponseWriter
	n int64
}

func (c *sentWriter) Write(b []byte) (int, error) {
	n, err := c.ResponseWriter.Write(b)
	c.n += int64(n)
	return n, err
}

func (c *sentWriter) Flush() {
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// endStream finishes a download that streamed into cw.
func endStream(cw *sentWriter, err error, fail func(http.ResponseWriter, error)) {
	if err == nil {
		return
	}
	if cw.n == 0 {
		h := cw.Header()
		h.Del("Content-Disposition")
		h.Del("Content-Length")
		h.Del("Content-Type")
		fail(cw.ResponseWriter, err)
		return
	}
	panic(http.ErrAbortHandler) // net/http cuts the connection without logging
}

// FilesChange is POST /api/v1/files/{mkdir,rename,trash,restore}.
type FilesChange struct {
	Place    string   `json:"place"`
	Path     string   `json:"path,omitempty"`  // mkdir, rename
	To       string   `json:"to,omitempty"`    // rename: new path; restore: the folder to restore into
	Paths    []string `json:"paths,omitempty"` // trash, restore
	Snapshot string   `json:"snapshot,omitempty"`
	Replace  bool     `json:"replace,omitempty"`
	// Plan: a restore from a backup (snapshot restic:…) answers its
	// review, changing nothing; Revision applies the one reviewed.
	Plan     bool   `json:"plan,omitempty"`
	Revision string `json:"revision,omitempty"`
}

func (s *Server) filesChange(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var c FilesChange
		if err := decode(r, &c); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if rname, ok := s.remote(r, c.Place); ok {
			var err error
			done := 1
			switch op {
			case "mkdir":
				err = s.Remotes.Mkdir(r.Context(), rname, c.Path)
			case "rename":
				err = s.Remotes.Rename(r.Context(), rname, c.Path, c.To)
			case "trash": // remotes have no recycle bin: deleting is permanent
				// each file in its own folder (#119): never a same-named file elsewhere
				done = 0
				for _, g := range byFolder(c.Paths) {
					var n int
					n, err = s.Remotes.Delete(r.Context(), rname, g.dir, g.names)
					done += n
					if err != nil {
						break
					}
				}
			default:
				err = remotes.ErrInput
			}
			if err != nil {
				writeRemotesError(w, err)
				return
			}
			slog.Info("files", "op", op, "user", s.who(r).Name, "remote", c.Place, "path", c.Path, "paths", len(c.Paths))
			writeJSON(w, http.StatusOK, files.Resp{Done: done})
			return
		}
		if repo, id, ok := resticSnap(c.Snapshot); ok && op == "restore" {
			s.restoreFromBackup(w, r, c, repo, id)
			return
		}
		p, _, ok := s.filesPlace(w, r, c.Place)
		if !ok {
			return
		}
		who := s.who(r)
		if !s.Files.CanWrite(who, p) {
			writeReadOnly(w, p)
			return
		}
		q := files.Req{Op: op, Root: p.Root, Path: c.Path, To: c.To, Paths: c.Paths, Replace: c.Replace}
		switch op {
		case "trash":
			if p.Kind == files.KindPool || p.Kind == files.KindDisk {
				s.trashMount(w, r, p, c.Paths)
				return
			}
			q.Recycle = s.Files.RecycleFor(who)
		case "restore":
			from, in, ok := s.snapshotItems(w, r, p, c.Snapshot, c.Paths)
			if !ok {
				return
			}
			q.Op, q.From, q.Paths = "copy", from, in
		}
		res, err := s.Files.Run(r.Context(), who, q, nil)
		if err != nil {
			writeFilesError(w, err)
			return
		}
		slog.Info("files", "op", op, "user", who.Name, "place", placeName(p), "path", c.Path, "paths", len(c.Paths))
		writeJSON(w, http.StatusOK, res)
	}
}

// placeName names a place in the log: a share's name, a pool's or disk's
// id.
func placeName(p files.Place) string {
	if p.ID != "" && p.Kind != "share" {
		return p.ID
	}
	return p.Name
}

// trashMount deletes items of a pool or disk to a recycle bin: an item
// inside a share's folder to that share's bin, as a delete from the share
// would; anything else to the bin at the top of the pool or disk (on ZFS,
// of its dataset). One helper run per place, in the order first seen.
func (s *Server) trashMount(w http.ResponseWriter, r *http.Request, p files.Place, paths []string) {
	who := s.who(r)
	type group struct {
		root  string
		paths []string
	}
	var groups []*group
	at := map[string]*group{}
	for _, rel := range paths {
		root, in := p.Root, rel
		if sh, inShare, ok := s.Files.ShareAt(r.Context(), p, rel); ok {
			root, in = sh.Root, inShare
		}
		g := at[root]
		if g == nil {
			g = &group{root: root}
			at[root] = g
			groups = append(groups, g)
		}
		g.paths = append(g.paths, in)
	}
	bin := s.Files.RecycleFor(who)
	total := &files.Resp{}
	for _, g := range groups {
		res, err := s.Files.Run(r.Context(), who, files.Req{Op: "trash", Root: g.root, Paths: g.paths, Recycle: bin}, nil)
		if res != nil {
			total.Done += res.Done
			if total.Recycle == "" {
				total.Recycle = res.Recycle
			}
		}
		if err != nil {
			writeFilesError(w, err)
			return
		}
	}
	slog.Info("files", "op", "trash", "user", who.Name, "place", p.ID, "paths", len(paths))
	writeJSON(w, http.StatusOK, total)
}

// filesUpload writes the request body to ?place=&path= (a new file; with
// replace=1 it may replace one).
func (s *Server) filesUpload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if rname, ok := s.remote(r, q.Get("place")); ok {
		if q.Get("keep") == "1" {
			writeError(w, http.StatusBadRequest, "invalid", "files on a remote can't be edited here: a remote has no recycle bin. Download the file, or copy it to a share")
			return
		}
		if err := s.Remotes.Put(r.Context(), s.streamer(), rname, q.Get("path"), r.Body, q.Get("replace") == "1"); err != nil {
			writeRemotesError(w, err)
			return
		}
		slog.Info("files", "op", "upload", "user", s.who(r).Name, "remote", q.Get("place"), "path", q.Get("path"))
		writeJSON(w, http.StatusOK, files.Resp{Done: 1})
		return
	}
	p, _, ok := s.filesPlace(w, r, q.Get("place"))
	if !ok {
		return
	}
	who := s.who(r)
	if !s.Files.CanWrite(who, p) {
		writeReadOnly(w, p)
		return
	}
	req, op := files.Req{Op: "put", Root: p.Root, Path: q.Get("path"), Replace: q.Get("replace") == "1"}, "upload"
	// The editor's save: only over the file that was opened, whose content
	// goes to the recycle bin a delete of it would use (owner, 2027-01-02).
	if q.Get("keep") == "1" {
		op = "save"
		if req.IfMatch = r.Header.Get("If-Match"); req.IfMatch == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "keep=1 needs If-Match: the ETag of the file that was opened")
			return
		}
		req.Replace, req.Recycle = true, s.Files.RecycleFor(who)
		if sh, in, ok := s.Files.ShareAt(r.Context(), p, req.Path); ok {
			req.Root, req.Path = sh.Root, in
		}
	}
	res, err := s.Files.Run(r.Context(), who, req, r.Body)
	if err != nil {
		writeFilesError(w, err)
		return
	}
	slog.Info("files", "op", op, "user", who.Name, "place", p.Name, "path", q.Get("path"))
	writeJSON(w, http.StatusOK, res)
}

// FilesCopy is POST /api/v1/files/copy: copy as a job (admins), between a
// place on the NAS and an rclone remote, or between shares, pools and
// disks (Phase 16), which names the review (its revision).
type FilesCopy struct {
	files.CopyRequest
	Revision string `json:"revision,omitempty"`
}

// copyPlans keeps the reviews of copies: reading a large folder again to
// start what was just reviewed would take as long as the review did. The
// job checks both ends and the room once more as it starts.
type copyPlans struct {
	mu sync.Mutex
	m  map[string]copyPlanned
}

type copyPlanned struct {
	pl *files.CopyPlan
	at time.Time
}

const copyPlanFor = time.Hour

func (c *copyPlans) put(pl *files.CopyPlan) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]copyPlanned{}
	}
	for k, v := range c.m {
		if time.Since(v.at) > copyPlanFor {
			delete(c.m, k)
		}
	}
	c.m[pl.Revision] = copyPlanned{pl, tz.Now()}
}

func (c *copyPlans) take(rev string) *files.CopyPlan {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[rev]
	delete(c.m, rev)
	if !ok || time.Since(v.at) > copyPlanFor {
		return nil
	}
	return v.pl
}

// filesCopyPlan is POST /api/v1/files/copy/plan: the review of a copy
// between shares, pools and disks. It changes nothing.
func (s *Server) filesCopyPlan(w http.ResponseWriter, r *http.Request) {
	var q files.CopyRequest
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	who := s.who(r)
	if !who.Admin && !q.Move {
		writeError(w, http.StatusForbidden, "admins_only", "copying between shares, pools and disks is for admins")
		return
	}
	pl, err := s.Files.PlanCopy(r.Context(), who, q)
	switch {
	case errors.Is(err, files.ErrCopy):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), files.ErrCopy.Error()+": "))
		return
	case errors.Is(err, files.ErrNoPlace):
		writeError(w, http.StatusNotFound, "no_place", err.Error())
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "files", err.Error())
		return
	}
	if pl.Problem == "" {
		s.copies.put(pl)
	}
	writeJSON(w, http.StatusOK, pl)
}

// copyLocal starts a reviewed copy between shares, pools and disks.
func (s *Server) copyLocal(w http.ResponseWriter, r *http.Request, c FilesCopy) {
	pl := s.copies.take(c.Revision)
	if pl == nil || pl.Place != c.Place || pl.ToPlace != c.ToPlace || pl.To != c.To || pl.Replace != c.Replace || pl.Move != c.Move || pl.Job.User != copyUser(s.who(r)) || !slices.Equal(pl.Paths, c.Paths) {
		writeError(w, http.StatusConflict, "review", "review this copy first: it hasn't been reviewed, or that was too long ago")
		return
	}
	verb, items := "Copy", len(pl.Paths)
	if pl.Move {
		verb, items = "Move", len(pl.Job.Srcs)
	}
	job := jobs.CopyFiles{Title: fmt.Sprintf("%s %d %s from %s to %s", verb, items, map[bool]string{true: "item", false: "items"}[items == 1], c.Place, c.ToPlace),
		Key: copyKey(pl.Job), Job: pl.Job, Cmd: pl.Command}
	// What the copy uses is reserved: without the inventory that isn't known,
	// so it doesn't start (#477). The review stays good for another try.
	if s.Jobs.Config != nil {
		inv, err := s.Inventory(r.Context())
		if err != nil {
			s.copies.put(pl)
			writeError(w, http.StatusServiceUnavailable, "inventory", "Packrat can't read the disks and pools now, so the copy wasn't started: "+err.Error()+". Try again in a moment")
			return
		}
		recs, err := s.Jobs.Config.Pools()
		if err != nil {
			s.copies.put(pl)
			writeError(w, http.StatusInternalServerError, "config", err.Error())
			return
		}
		for _, p := range append([]string{pl.Job.Dst}, pl.Job.Srcs...) {
			use := ""
			if pool, ok := poolRoot(inv, p); ok {
				i := slices.IndexFunc(recs, func(m config.ManagedPool) bool { return m.Is(pool.ID, pool.Engine, pool.UUID) })
				if i < 0 {
					continue
				}
				if use = recs[i].ID; pool.Engine == "snapraid" && !slices.Contains(job.SnapRAID, use) {
					job.SnapRAID = append(job.SnapRAID, use)
				}
			} else if d, ok := files.DiskAt(inv, p); ok {
				use = jobs.DiskUse(d.Root)
			} else if len(inv.Unread) > 0 {
				s.copies.put(pl)
				writeError(w, http.StatusServiceUnavailable, "inventory", "Packrat can't tell which pool "+p+" is on, because it can't read every pool now ("+strings.Join(inv.Unread, ", ")+"), so the copy wasn't started. Try again in a moment")
				return
			}
			if use != "" && !slices.Contains(job.Uses, use) {
				job.Uses = append(job.Uses, use)
			}
		}
	}
	j, err := s.Jobs.SubmitCopy(r.Context(), job, User(r.Context()))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), jobs.ErrInput.Error()+": "))
		return
	}
	slog.Info("files", "op", strings.ToLower(verb), "user", s.who(r).Name, "place", c.Place, "to", c.ToPlace, "job", j.ID)
	writeJSON(w, http.StatusOK, j)
}

// copyKey names a copy by its two ends, the same each time it's run.
func copyKey(c files.CopyJob) string {
	ends := strings.Join(c.Srcs, "\n") + "\n\n" + c.Dst
	if c.Move {
		ends += "\nmove"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(ends)))[:16]
}

// copyUser is whose account a move runs as ("" = root).
func copyUser(who files.Who) string {
	if who.Admin {
		return ""
	}
	return who.Name
}

// filesJob finds the copy or move a request names. A share user's session
// reaches only Files, and there only the moves they started: any other
// job isn't there for them.
func (s *Server) filesJob(w http.ResponseWriter, r *http.Request) (*jobs.Job, bool) {
	id, ok := jobID(w, r)
	if !ok {
		return nil, false
	}
	who := s.who(r)
	j, err := s.Jobs.Get(id)
	if err == nil {
		if user, ok := jobs.CopyOwner(j); ok && (who.Admin || user == who.Name && user != "") {
			return j, true
		}
	}
	writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("no job %d in Files", id))
	return nil, false
}

func (s *Server) getFilesJob(w http.ResponseWriter, r *http.Request) {
	if j, ok := s.filesJob(w, r); ok {
		writeJSON(w, http.StatusOK, j)
	}
}

func (s *Server) cancelFilesJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.filesJob(w, r); ok {
		s.cancelJob(w, r)
	}
}

func (s *Server) filesCopy(w http.ResponseWriter, r *http.Request) {
	var c FilesCopy
	if err := decode(r, &c); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !s.who(r).Admin && !c.Move || s.Jobs == nil {
		writeError(w, http.StatusForbidden, "admins_only", "copying to other places is for admins")
		return
	}
	_, fromRemote := s.remote(r, c.Place)
	_, toRemote := s.remote(r, c.ToPlace)
	if !fromRemote && !toRemote {
		s.copyLocal(w, r, c)
		return
	}
	if c.Move {
		writeError(w, http.StatusBadRequest, "invalid", "files can't be moved to or from a remote: copy them, look at the copy, then delete the originals")
		return
	}
	// A local review must never turn into an unreviewed remote copy (#485).
	if c.Revision != "" {
		writeError(w, http.StatusConflict, "review", "this review is for a local copy. Choose the remote and confirm the copy again")
		return
	}
	if c.Replace != "" {
		writeError(w, http.StatusBadRequest, "invalid", "replace is for copies between shares, pools and disks: to or from a remote, files that changed are always replaced")
		return
	}
	var real []jobs.RealPath // the NAS's side of the step being made
	end := func(place, p string) (string, bool) {
		if rname, ok := s.remote(r, place); ok {
			t, err := remotes.Target(rname, p)
			return t, err == nil
		}
		pl, err := s.Files.Place(r.Context(), s.who(r), place)
		if err != nil {
			return "", false
		}
		rel, err := files.Rel(pl.Root, path.Join(pl.Root, p))
		if err != nil {
			return "", false
		}
		real = []jobs.RealPath{{Root: pl.Root, Path: rel}}
		return path.Clean(path.Join(pl.Root, rel)), true
	}
	if len(c.Paths) == 0 || len(c.Paths) > 26 {
		writeError(w, http.StatusBadRequest, "invalid", "copy 1 to 26 items at a time (or the folder they're in)")
		return
	}
	src0, ok1 := end(c.Place, "")
	dst, ok2 := end(c.ToPlace, c.To)
	if !ok1 || !ok2 || strings.HasPrefix(src0, "/") == strings.HasPrefix(dst, "/") {
		writeError(w, http.StatusBadRequest, "invalid", "copy between a place on the NAS and a remote (one of each)")
		return
	}
	var steps []jobs.Step
	for _, p := range c.Paths {
		src, ok := end(c.Place, p)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid", "no "+p+" in "+c.Place)
			return
		}
		to := dst
		dir, err := s.isDirPlace(r, c.Place, p)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid", "nothing was copied: Packrat can't look at "+p+" in "+c.Place+": "+err.Error())
			return
		}
		if dir { // a folder keeps its name at the destination
			to = joinEnd(dst, path.Base(p))
		}
		at := slices.Clone(real)
		if fromRemote && dir {
			at[0].Path = path.Join(at[0].Path, path.Base(p))
		}
		for _, x := range at {
			if err := files.NoLinks(x.Root, x.Path); err != nil {
				writeError(w, http.StatusBadRequest, "invalid", "nothing was copied: "+err.Error())
				return
			}
		}
		steps = append(steps, jobs.Step{Kind: "unit", Real: at, Label: "Copy " + path.Base(p), Cmd: append([]string{"rclone", "copy", src, to}, sys.RcloneCopySuffix...)})
	}
	j, err := s.Jobs.SubmitDiskJob(r.Context(), jobs.DiskJob{Task: "copy-files", Title: fmt.Sprintf("Copy %d %s from %s to %s", len(steps), map[bool]string{true: "item", false: "items"}[len(steps) == 1], c.Place, c.ToPlace),
		Disks: []string{"remote " + c.Place + " " + c.ToPlace}, Steps: steps}, User(r.Context()))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, j)
}

// folderNames is the files picked in one folder.
type folderNames struct {
	dir   string
	names []string
}

// byFolder groups paths by their folder, in the order first seen.
func byFolder(paths []string) []folderNames {
	var out []folderNames
	at := map[string]int{}
	for _, p := range paths {
		d, n := path.Split(strings.Trim(p, "/"))
		d = strings.Trim(d, "/")
		i, ok := at[d]
		if !ok {
			i = len(out)
			at[d] = i
			out = append(out, folderNames{dir: d})
		}
		out[i].names = append(out[i].names, n)
	}
	return out
}

// joinEnd adds a name to a copy end: a folder on a pool or a remote target.
func joinEnd(end, name string) string {
	if strings.HasSuffix(end, ":") {
		return end + name
	}
	return end + "/" + name
}

// isDirPlace reports whether p in a share or remote is a folder. An error
// when it can't be told: rclone would copy a folder taken for a file
// straight into the destination, over files of the same name (#492).
func (s *Server) isDirPlace(r *http.Request, place, p string) (bool, error) {
	if rname, ok := s.remote(r, place); ok {
		return s.Remotes.IsDir(r.Context(), rname, p)
	}
	pl, err := s.Files.Place(r.Context(), s.who(r), place)
	if err != nil {
		return false, err
	}
	res, err := s.Files.Run(r.Context(), s.who(r), files.Req{Op: "stat", Root: pl.Root, Path: p}, nil)
	if err != nil {
		return false, err
	}
	if res.Entry == nil {
		return false, errors.New(p + " isn't there")
	}
	return res.Entry.Dir, nil
}

// restoreFromBackup restores files of a share from a restic snapshot into
// the folder the person is in (To), as a job (Phase 13, Q29): nothing is
// overwritten, so Replace isn't offered. The review is the restore's own
// (POST /api/v1/files/restore with plan=true answers it, changing nothing).
func (s *Server) restoreFromBackup(w http.ResponseWriter, r *http.Request, c FilesChange, repo, id string) {
	if c.Replace {
		writeError(w, http.StatusBadRequest, "invalid", "a restore from a backup never replaces: a name that's taken gets (restored)")
		return
	}
	p, to, ok := s.backupPlace(w, r, c.Place, c.To)
	if !ok {
		return
	}
	q := restic.RestoreRequest{Repository: repo, Snapshot: id, To: to, Revision: c.Revision}
	for _, rel := range c.Paths {
		_, full, ok := s.backupPlace(w, r, c.Place, rel)
		if !ok {
			return
		}
		q.Paths = append(q.Paths, full)
	}
	if c.Plan {
		pl, err := s.Restic.PlanRestore(r.Context(), q, s.poolFree)
		if err != nil {
			writeResticError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"plan": pl})
		return
	}
	j, pl, err := s.queueRestore(r, q)
	if err != nil {
		writeResticError(w, err)
		return
	}
	slog.Info("files", "op", "restore", "user", s.who(r).Name, "place", p.Name, "backup", c.Snapshot, "paths", len(c.Paths))
	writeJSON(w, http.StatusOK, map[string]any{"plan": pl, "job": j})
}

// backupVersions finds a file of a share in its plans' newest backups
// (Look in backups, Q27): one restic find per plan.
func (s *Server) backupVersions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p, full, ok := s.backupPlace(w, r, q.Get("place"), q.Get("path"))
	if !ok {
		return
	}
	cur, curErr := s.Restic.Stat(full)
	out := []files.Version{}
	for _, plan := range s.Restic.SharePlans(p.Root) {
		found, err := s.Restic.Find(r.Context(), plan.Repository, plan.Name, full)
		if err != nil {
			writeResticError(w, err)
			return
		}
		for _, f := range found {
			state := "changed"
			if curErr == nil && cur.Truncate(time.Second).Equal(f.MTime.Truncate(time.Second)) {
				state = "same"
			}
			out = append(out, files.Version{Snapshot: "restic:" + plan.Repository + ":" + f.Snapshot, Taken: f.Time, State: state, Size: f.Size, MTime: f.MTime})
		}
	}
	slices.SortFunc(out, func(a, b files.Version) int { return b.Taken.Compare(a.Taken) })
	writeJSON(w, http.StatusOK, map[string]any{"versions": out})
}
