package api

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"

	"packrat/internal/auth"
	"packrat/internal/config"
)

// The desktop (owner, 2026-12-14): the NAS you sign in to holds your
// desktop, admins set a default one for people who haven't made their
// own, and share users have one too. Packrat's own files (desktops/ in
// /etc/packrat, pictures in /var/lib/packrat/wallpapers), so all of it
// works in read-only mode.

// DesktopView is GET /api/v1/me/desktop and GET /api/v1/desktop/{role}/{name}.
type DesktopView struct {
	// Desktop is the person's own, else the default, else null (the
	// UI's built-in one).
	Desktop *config.Desktop `json:"desktop"`
	// Source: own, default or none.
	Source string `json:"source"`
	// Wallpaper: a picture is there for the photo wallpaper (theirs, else
	// the default's).
	Wallpaper bool `json:"wallpaper"`
}

// DesktopList is GET /api/v1/desktop: the default and who has a desktop.
type DesktopList struct {
	Default          *config.Desktop      `json:"default"`
	DefaultWallpaper bool                 `json:"default_wallpaper"`
	Desktops         []config.DesktopInfo `json:"desktops"`
}

// DesktopFrom is POST /api/v1/desktop/default: the default becomes a copy
// of this person's desktop (and their picture). Role: admin (the default)
// or user.
type DesktopFrom struct {
	From string `json:"from"`
	Role string `json:"role,omitempty"`
}

// DesktopWho is POST /api/v1/desktop/reset: whose desktop to remove, so
// they get the default again.
type DesktopWho struct {
	User string `json:"user"`
	Role string `json:"role,omitempty"`
}

// maxWallpaper: the UI scales pictures down to 4K WebP first; this is the
// backstop.
const maxWallpaper = 8 << 20

// wallpaperPath is where a person's picture is kept ("" for a name that
// can't be one, which nothing then reads or writes).
func (s *Server) wallpaperPath(role, name string) string {
	dir := s.WallpaperDir
	if dir == "" {
		dir = "/var/lib/packrat/wallpapers"
	}
	if name == "" {
		return filepath.Join(dir, "default")
	}
	stem, err := config.DesktopStem(name)
	if err != nil {
		return ""
	}
	if role == auth.RoleAdmin {
		return filepath.Join(dir, "admins", stem)
	}
	return filepath.Join(dir, "users", stem)
}

func hasFile(p string) bool { _, err := os.Stat(p); return err == nil }

func writeDesktopError(w http.ResponseWriter, err error) {
	if errors.Is(err, config.ErrDesktop) {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "config", err.Error())
}

func roleOr(r string) string {
	if r == "" {
		return auth.RoleAdmin
	}
	return r
}

// me is the signed-in person; pkr over the socket has no desktop.
func (s *Server) me(w http.ResponseWriter, r *http.Request) (role, name string, ok bool) {
	if IsLocal(r.Context()) || User(r.Context()) == "" {
		writeError(w, http.StatusBadRequest, "no_account", "a desktop belongs to a signed-in account; use pkr desktop")
		return "", "", false
	}
	return s.Role(r.Context()), User(r.Context()), true
}

func (s *Server) desktopView(role, name string) (DesktopView, error) {
	st := s.Auth.Store
	d, own, err := st.Desktop(role, name)
	if err != nil {
		return DesktopView{}, err
	}
	v := DesktopView{Source: "own"}
	if own {
		v.Desktop = &d
	} else {
		def, ok, err := st.Desktop("", "")
		if err != nil {
			return DesktopView{}, err
		}
		v.Source = "none"
		if ok {
			v.Desktop, v.Source = &def, "default"
		}
	}
	if role == auth.RoleUser && v.Desktop != nil {
		v.Desktop.Enclosure = nil
	}
	v.Wallpaper = hasFile(s.wallpaperPath(role, name)) || hasFile(s.wallpaperPath("", ""))
	return v, nil
}

func (s *Server) getMyDesktop(w http.ResponseWriter, r *http.Request) {
	role, name, ok := s.me(w, r)
	if !ok {
		return
	}
	v, err := s.desktopView(role, name)
	if err != nil {
		writeDesktopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) saveMyDesktop(w http.ResponseWriter, r *http.Request) {
	role, name, ok := s.me(w, r)
	if !ok {
		return
	}
	var d config.Desktop
	if err := decodeBig(r, &d); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request: "+err.Error())
		return
	}
	if role == auth.RoleUser {
		d.Enclosure = nil
	}
	if err := s.Auth.Store.SaveDesktop(role, name, d); err != nil {
		writeDesktopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// archiveDesktop sets a deleted account's desktop and picture aside, named
// NAME.deleted-TIME, where nothing reads them as anyone's.
func (s *Server) archiveDesktop(role, name string) error {
	stamp := ".deleted-" + s.Auth.now().UTC().Format("20060102-150405")
	if err := s.Auth.Store.ArchiveDesktop(role, name, stamp); err != nil {
		return err
	}
	p := s.wallpaperPath(role, name)
	if err := os.Rename(p, p+stamp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// resetDesktop removes a person's desktop and picture: the default (or the
// built-in one) shows again.
func (s *Server) resetDesktop(role, name string) error {
	if err := s.Auth.Store.RemoveDesktop(role, name); err != nil {
		return err
	}
	if err := os.Remove(s.wallpaperPath(role, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Server) resetMyDesktop(w http.ResponseWriter, r *http.Request) {
	role, name, ok := s.me(w, r)
	if !ok {
		return
	}
	if err := s.resetDesktop(role, name); err != nil {
		writeDesktopError(w, err)
		return
	}
	slog.Info("desktop reset", "user", name, "role", role)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// wallpaperType is a picture's type by its bytes: JPEG, PNG or WebP only.
func wallpaperType(head []byte) string {
	switch ct := http.DetectContentType(head); ct {
	case "image/jpeg", "image/png", "image/webp":
		return ct
	}
	return ""
}

func (s *Server) getMyWallpaper(w http.ResponseWriter, r *http.Request) {
	role, name, ok := s.me(w, r)
	if !ok {
		return
	}
	p := s.wallpaperPath(role, name)
	if !hasFile(p) {
		p = s.wallpaperPath("", "")
	}
	f, err := os.Open(p)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "no picture")
		return
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	ct := wallpaperType(head[:n])
	if ct == "" {
		writeError(w, http.StatusNotFound, "not_found", "no picture")
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Cache-Control", "private, no-cache")
	_, _ = w.Write(head[:n])
	_, _ = io.Copy(w, f)
}

// writeAtomic replaces p with b (temp file, fsync, rename).
func writeAtomic(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

func (s *Server) uploadMyWallpaper(w http.ResponseWriter, r *http.Request) {
	role, name, ok := s.me(w, r)
	if !ok {
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWallpaper+1))
	if err != nil || len(b) > maxWallpaper {
		writeError(w, http.StatusBadRequest, "invalid", "the picture must be up to 8 MB")
		return
	}
	if wallpaperType(b) == "" {
		writeError(w, http.StatusBadRequest, "invalid", "use a JPEG, PNG or WebP picture")
		return
	}
	p := s.wallpaperPath(role, name)
	if p == "" {
		writeError(w, http.StatusBadRequest, "invalid", "no picture can be kept for this account's name")
		return
	}
	if err := writeAtomic(p, b); err != nil {
		writeError(w, http.StatusInternalServerError, "write", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) removeMyWallpaper(w http.ResponseWriter, r *http.Request) {
	role, name, ok := s.me(w, r)
	if !ok {
		return
	}
	if err := os.Remove(s.wallpaperPath(role, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusInternalServerError, "write", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// Admins: the default desktop, and anyone's.

func (s *Server) listDesktops(w http.ResponseWriter, r *http.Request) {
	st := s.Auth.Store
	var out DesktopList
	if d, ok, err := st.Desktop("", ""); err != nil {
		writeDesktopError(w, err)
		return
	} else if ok {
		out.Default = &d
	}
	out.DefaultWallpaper = hasFile(s.wallpaperPath("", ""))
	list, err := st.Desktops()
	if err != nil {
		writeDesktopError(w, err)
		return
	}
	out.Desktops = list
	if out.Desktops == nil {
		out.Desktops = []config.DesktopInfo{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getDesktop(w http.ResponseWriter, r *http.Request) {
	role := r.PathValue("role")
	if role != auth.RoleAdmin && role != auth.RoleUser {
		writeError(w, http.StatusNotFound, "not_found", "role must be admin or user")
		return
	}
	v, err := s.desktopView(role, r.PathValue("name"))
	if err != nil {
		writeDesktopError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// setDefaultDesktop copies a saved desktop, and its picture when it uses
// one, as the default.
func (s *Server) setDefaultDesktop(w http.ResponseWriter, r *http.Request) {
	var q DesktopFrom
	if err := decode(r, &q); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request")
		return
	}
	q.Role = roleOr(q.Role)
	st := s.Auth.Store
	d, ok, err := st.Desktop(q.Role, q.From)
	if err != nil {
		writeDesktopError(w, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", q.From+" hasn't changed their desktop yet: there is nothing to copy")
		return
	}
	// The picture the desktop shows: the person's own, else the default's
	// it inherited (#336). A file that isn't there is told apart from one
	// that can't be read, which changes nothing.
	def := s.wallpaperPath("", "")
	read := func(p string) ([]byte, bool, error) {
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return b, err == nil, err
	}
	oldPic, hadPic, err := read(def)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read", "reading the default desktop's picture: "+err.Error()+" (nothing was changed)")
		return
	}
	pic := []byte(nil)
	if d.Wallpaper == "photo" {
		own, ok, err := read(s.wallpaperPath(q.Role, q.From))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "read", "reading "+q.From+"'s picture: "+err.Error()+" (nothing was changed)")
			return
		}
		switch {
		case ok:
			pic = own
		case hadPic:
			pic = oldPic // inherited from the default: it stays
		default:
			d.Wallpaper = "theme" // no picture anywhere
		}
	}
	// a share user's own shortcuts are theirs, not everyone's
	d.Shortcuts = nil
	if err := d.Check(); err != nil {
		writeDesktopError(w, err)
		return
	}
	// the picture first, then the desktop; a desktop that can't be saved
	// puts the old picture back
	if pic != nil {
		err = writeAtomic(def, pic)
	} else if hadPic {
		err = os.Remove(def)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "write", err.Error())
		return
	}
	if err := st.SaveDesktop("", "", d); err != nil {
		if hadPic {
			_ = writeAtomic(def, oldPic)
		} else {
			_ = os.Remove(def)
		}
		writeDesktopError(w, err)
		return
	}
	slog.Info("default desktop set", "from", q.From, "role", q.Role, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) clearDefaultDesktop(w http.ResponseWriter, r *http.Request) {
	if err := s.resetDesktop("", ""); err != nil {
		writeDesktopError(w, err)
		return
	}
	slog.Info("default desktop cleared", "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) resetSomeonesDesktop(w http.ResponseWriter, r *http.Request) {
	var q DesktopWho
	if err := decode(r, &q); err != nil || q.User == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "give the account whose desktop to reset")
		return
	}
	q.Role = roleOr(q.Role)
	if q.Role != auth.RoleAdmin && q.Role != auth.RoleUser {
		writeError(w, http.StatusBadRequest, "invalid", "role must be admin or user")
		return
	}
	if err := s.resetDesktop(q.Role, q.User); err != nil {
		writeDesktopError(w, err)
		return
	}
	slog.Info("desktop reset", "for", q.User, "role", q.Role, "user", User(r.Context()))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
