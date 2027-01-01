package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

// Desktop is one person's desktop (owner, 2026-12-14): the NAS they sign
// in to holds it, in desktops/admins/NAME.toml (admins) or
// desktops/users/NAME.toml (share users), so it follows them from browser
// to browser. desktops/default.toml is the one admins set for people who
// haven't made their own. The open windows stay in each browser.
type Desktop struct {
	// Home: icons (a clean desktop), dash (the dashboard) or both.
	Home string `toml:"home" json:"home"`
	// What the desktop shows: Packrat's apps, and the Apps shortcuts.
	ShowApps      bool `toml:"show_apps" json:"show_apps"`
	ShowShortcuts bool `toml:"show_shortcuts" json:"show_shortcuts"`
	// IconSize: s, m or l. Arrange: grid or free.
	IconSize string `toml:"icon_size" json:"icon_size"`
	Arrange  string `toml:"arrange" json:"arrange"`
	// The icons' order (grid), the hidden ones, and where each is (free).
	IconOrder  []string           `toml:"icon_order" json:"icon_order"`
	IconHidden []string           `toml:"icon_hidden" json:"icon_hidden"`
	IconPos    map[string]IconPos `toml:"icon_pos" json:"icon_pos"`
	// Wallpaper: theme, soft, contours, dots, grid, plain, or photo (the
	// person's own picture, with its fit and how much it is dimmed).
	Wallpaper    string `toml:"wallpaper" json:"wallpaper"`
	WallpaperFit string `toml:"wallpaper_fit" json:"wallpaper_fit"`
	WallpaperDim int    `toml:"wallpaper_dim" json:"wallpaper_dim"`
	// A separate layer over the wallpaper, absent on older desktops.
	Enclosure *DesktopEnclosure `toml:"enclosure,omitempty" json:"enclosure,omitempty"`
	// The dock: left, bottom or right; hidden until pointed at; magnified.
	Dock         string `toml:"dock" json:"dock"`
	DockAutohide bool   `toml:"dock_autohide" json:"dock_autohide"`
	DockMagnify  bool   `toml:"dock_magnify" json:"dock_magnify"`
	// Pinned: the apps on the dock, in order.
	Pinned []string `toml:"pinned" json:"pinned"`
	// Shortcuts of the person's own (share users' desktops).
	Shortcuts []DesktopShortcut `toml:"shortcut" json:"shortcuts"`
	// Widgets: the dashboard, in order.
	Widgets []DesktopWidget `toml:"widget" json:"widgets"`
	// Start: where signing in opens (owner, 2026-12-21): "desktop", or ""
	// for the classic view (a share user's: Files).
	Start string `toml:"start,omitempty" json:"start,omitempty"`
}

// DesktopEnclosure holds percentages only. The layout belongs to Storage.
type DesktopEnclosure struct {
	Size    int `toml:"size" json:"size"`
	Opacity int `toml:"opacity" json:"opacity"`
}

// IconPos is where an icon sits on a freely arranged desktop.
type IconPos struct {
	X int `toml:"x" json:"x"`
	Y int `toml:"y" json:"y"`
}

// DesktopShortcut is a link of the person's own.
type DesktopShortcut struct {
	ID   string `toml:"id" json:"id"`
	Name string `toml:"name" json:"name"`
	URL  string `toml:"url" json:"url"`
}

// DesktopWidget is one tile on the dashboard (owner, 2026-12-15: a grid):
// X and Y are its column (0-11) and row, W and H its width in columns and
// height in rows. Title replaces the widget's own name; Text is a note's.
// Span is the width a dashboard saved before the grid had (twelfths, in
// order): PlaceWidgets turns those into places.
type DesktopWidget struct {
	ID    string `toml:"id" json:"id"`
	Type  string `toml:"type" json:"type"`
	X     int    `toml:"x" json:"x"`
	Y     int    `toml:"y" json:"y"`
	W     int    `toml:"w" json:"w"`
	H     int    `toml:"h" json:"h"`
	Title string `toml:"title,omitempty" json:"title,omitempty"`
	Text  string `toml:"text,omitempty" json:"text,omitempty"`
	Span  int    `toml:"span,omitempty" json:"span,omitempty"`
}

// The dashboard's grid: 12 columns, rows as many as needed.
const (
	gridCols  = 12
	gridMaxY  = 1000
	gridMaxH  = 24
	gridMinW  = 2
	noteChars = 4000
)

// PlaceWidgets gives widgets saved before the grid (a span, no size) a
// place: in their order, left to right, a new row when one is full, two
// rows high (three for a half-width or wider one), as they looked.
func (d *Desktop) PlaceWidgets() {
	x, y, rowH := 0, 0, 0
	for _, w := range d.Widgets {
		if w.W > 0 {
			y = max(y, w.Y+w.H)
		}
	}
	for i := range d.Widgets {
		w := &d.Widgets[i]
		if w.W > 0 || w.Span == 0 {
			continue
		}
		span := min(max(w.Span, gridMinW), gridCols)
		if x+span > gridCols {
			x, y, rowH = 0, y+rowH, 0
		}
		h := 2
		if span >= 6 {
			h = 3
		}
		w.X, w.Y, w.W, w.H, w.Span = x, y, span, h, 0
		x += span
		rowH = max(rowH, h)
	}
}

// DesktopInfo is one saved desktop, for the admins' list.
type DesktopInfo struct {
	User    string    `json:"user"`
	Role    string    `json:"role"`
	SavedAt time.Time `json:"saved_at"`
}

// ErrDesktop is a desktop that doesn't check out.
var ErrDesktop = errors.New("desktop")

var (
	// account names as Packrat takes them (admins: validName; share
	// users: Linux names), up to 32 characters
	desktopName = regexp.MustCompile(`^[a-z0-9_.-]{1,32}$`)
	// an app on the dock: storage, files, …
	desktopApp = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	desktopID  = regexp.MustCompile(`^[A-Za-z0-9_.:@/+ -]{1,200}$`)
)

func desktopErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrDesktop, fmt.Sprintf(format, a...))
}

func oneOf(field, v string, ok ...string) error {
	if !slices.Contains(ok, v) {
		return desktopErr("%s must be one of %s, not %q", field, strings.Join(ok, ", "), v)
	}
	return nil
}

// Check refuses a desktop with values the UI doesn't know, and keeps lists
// to sizes a person makes.
func (d *Desktop) Check() error {
	for _, c := range []error{
		oneOf("home", d.Home, "icons", "dash", "both"),
		oneOf("icon_size", d.IconSize, "s", "m", "l"),
		oneOf("arrange", d.Arrange, "grid", "free"),
		oneOf("wallpaper", d.Wallpaper, "theme", "soft", "contours", "dots", "grid", "plain", "photo"),
		oneOf("wallpaper_fit", d.WallpaperFit, "fill", "fit", "center", "tile"),
		oneOf("dock", d.Dock, "left", "bottom", "right"),
	} {
		if c != nil {
			return c
		}
	}
	if d.Start != "" && d.Start != "desktop" {
		return desktopErr("start must be desktop, or empty for the classic view, not %q", d.Start)
	}
	if e := d.Enclosure; e != nil {
		if e.Size < 45 || e.Size > 100 {
			return desktopErr("enclosure size must be 45 to 100")
		}
		if e.Opacity < 25 || e.Opacity > 100 {
			return desktopErr("enclosure opacity must be 25 to 100")
		}
	}
	if d.WallpaperDim < 0 || d.WallpaperDim > 80 {
		return desktopErr("wallpaper_dim must be 0 to 80")
	}
	for _, l := range []struct {
		name string
		ids  []string
		ok   *regexp.Regexp
	}{{"icon_order", d.IconOrder, desktopID}, {"icon_hidden", d.IconHidden, desktopID}, {"pinned", d.Pinned, desktopApp}} {
		if len(l.ids) > 500 {
			return desktopErr("%s has too many entries", l.name)
		}
		for _, id := range l.ids {
			if !l.ok.MatchString(id) {
				return desktopErr("%s: %q isn't an icon or app", l.name, id)
			}
		}
	}
	if len(d.IconPos) > 500 {
		return desktopErr("icon_pos has too many entries")
	}
	for id, p := range d.IconPos {
		if !desktopID.MatchString(id) || p.X < 0 || p.Y < 0 || p.X > 20000 || p.Y > 20000 {
			return desktopErr("icon_pos: %q", id)
		}
	}
	if len(d.Shortcuts) > 200 {
		return desktopErr("too many shortcuts")
	}
	for _, c := range d.Shortcuts {
		u, err := url.Parse(c.URL)
		switch {
		case !desktopID.MatchString(c.ID):
			return desktopErr("shortcut id %q", c.ID)
		case strings.TrimSpace(c.Name) == "" || len(c.Name) > 80:
			return desktopErr("a shortcut needs a name of up to 80 characters")
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(c.URL) > 2048:
			return desktopErr("shortcut %q: the address must start with http:// or https://", c.Name)
		}
	}
	if len(d.Widgets) > 60 {
		return desktopErr("too many widgets")
	}
	for _, w := range d.Widgets {
		if !desktopID.MatchString(w.ID) || !desktopID.MatchString(w.Type) {
			return desktopErr("widget %q", w.ID)
		}
		switch {
		case w.Span != 0:
			return desktopErr("widget %q: give x, y, w and h, not span", w.ID)
		case w.W < gridMinW || w.X < 0 || w.X+w.W > gridCols:
			return desktopErr("widget %q: x and w must fit 12 columns, w at least %d", w.ID, gridMinW)
		case w.H < 1 || w.H > gridMaxH || w.Y < 0 || w.Y > gridMaxY:
			return desktopErr("widget %q: h must be 1 to %d and y 0 to %d", w.ID, gridMaxH, gridMaxY)
		case utf8.RuneCountInString(w.Title) > 60:
			return desktopErr("widget %q: a title of up to 60 characters", w.ID)
		case utf8.RuneCountInString(w.Text) > noteChars:
			return desktopErr("widget %q: a note of up to %d characters", w.ID, noteChars)
		}
	}
	return nil
}

// DesktopStem is an account's name as a file name in desktops/ and the
// wallpapers folder. A name may start with a dot or a hyphen (#337): that
// first character is written %2E or %2D, so a file is never hidden, never
// taken for an option, and . and .. never name a folder. % is in no
// account name, so stems never clash.
func DesktopStem(name string) (string, error) {
	if !desktopName.MatchString(name) {
		return "", desktopErr("%q isn't an account name", name)
	}
	if name[0] == '.' || name[0] == '-' {
		return fmt.Sprintf("%%%02X", name[0]) + name[1:], nil
	}
	return name, nil
}

func nameOfStem(stem string) (string, bool) {
	if len(stem) >= 3 && stem[0] == '%' {
		switch stem[1:3] {
		case "2E":
			stem = "." + stem[3:]
		case "2D":
			stem = "-" + stem[3:]
		default:
			return "", false
		}
	}
	return stem, desktopName.MatchString(stem)
}

// desktopFile is where a desktop is kept: role admin or user, or "" with
// name "" for the default.
func desktopFile(role, name string) (string, error) {
	if role == "" && name == "" {
		return filepath.Join("desktops", "default.toml"), nil
	}
	stem, err := DesktopStem(name)
	if err != nil {
		return "", err
	}
	switch role {
	case "admin":
		return filepath.Join("desktops", "admins", stem+".toml"), nil
	case "user":
		return filepath.Join("desktops", "users", stem+".toml"), nil
	}
	return "", desktopErr("role must be admin or user")
}

// Desktop loads a saved desktop (role "" and name "": the default); ok is
// false when there is none.
func (s *Store) Desktop(role, name string) (d Desktop, ok bool, err error) {
	f, err := desktopFile(role, name)
	if err != nil {
		return Desktop{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := toml.DecodeFile(s.path(f), &d); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Desktop{}, false, nil
		}
		return Desktop{}, false, fmt.Errorf("%s: %w", f, err)
	}
	d.PlaceWidgets()
	return d, true, nil
}

// SaveDesktop checks and writes a desktop (role "" and name "": the
// default).
func (s *Store) SaveDesktop(role, name string, d Desktop) error {
	d.PlaceWidgets()
	if err := d.Check(); err != nil {
		return err
	}
	f, err := desktopFile(role, name)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	who := "the default desktop, for people who haven't made their own"
	if name != "" {
		who = name + "'s desktop (an admin)"
		if role == "user" {
			who = name + "'s desktop (a share user)"
		}
	}
	// 0600: a share user's own shortcuts are theirs
	return s.write(f, d, 0o600, "# "+who+". Written by packratd from the desktop's settings; see pkr desktop.\n")
}

// RemoveDesktop deletes a saved desktop; none is fine.
func (s *Store) RemoveDesktop(role, name string) error {
	f, err := desktopFile(role, name)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.path(f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ArchiveDesktop renames a saved desktop to NAME.tomlSUFFIX, which Desktops
// and Desktop don't read; none is fine.
func (s *Store) ArchiveDesktop(role, name, suffix string) error {
	f, err := desktopFile(role, name)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Rename(s.path(f), s.path(f)+suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Desktops lists the saved desktops (not the default), admins first.
func (s *Store) Desktops() ([]DesktopInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []DesktopInfo
	for _, r := range []struct{ role, dir string }{{"admin", "admins"}, {"user", "users"}} {
		ents, err := os.ReadDir(s.path(filepath.Join("desktops", r.dir)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, e := range ents {
			stem, ok := strings.CutSuffix(e.Name(), ".toml")
			if !ok || e.IsDir() {
				continue
			}
			name, ok := nameOfStem(stem)
			if !ok {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, DesktopInfo{User: name, Role: r.role, SavedAt: fi.ModTime().UTC()})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Role != out[j].Role {
			return out[i].Role == "admin"
		}
		return out[i].User < out[j].User
	})
	return out, nil
}
