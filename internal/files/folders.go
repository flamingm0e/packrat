// Package files reads and changes files on Packrat's pools (owner
// requests 2026-12-06: #113 the share folder picker, #114 Files). Every
// path is opened through os.Root, so neither ".." nor a symlink can lead
// outside the pool or share it starts from.
package files

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
)

// Folder is one folder inside a pool, for the folder picker.
type Folder struct {
	Name  string `json:"name"`
	Items int    `json:"items"` // entries directly inside it (-1: unreadable)
	// SharedAs is the share that already uses exactly this folder.
	SharedAs string `json:"shared_as,omitempty"`
}

// ErrOutside: the path isn't inside the root it was asked under.
var ErrOutside = errors.New("that folder is outside the pool")

// Rel turns an absolute path under root into a path os.Root accepts
// ("." for root itself). It refuses paths outside root and ".." parts.
func Rel(root, p string) (string, error) {
	root, p = path.Clean(root), path.Clean(p)
	if !strings.HasPrefix(p, "/") || slices.Contains(strings.Split(p, "/"), "..") {
		return "", ErrOutside
	}
	switch {
	case p == root:
		return ".", nil
	case strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/"):
		return strings.TrimPrefix(p, strings.TrimSuffix(root, "/")+"/"), nil
	}
	return "", ErrOutside
}

// Count is how many entries are directly inside dir, hidden ones too.
func Count(root, dir string) (int, error) {
	rel, err := Rel(root, dir)
	if err != nil {
		return 0, err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	d, err := r.Open(rel)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	return len(names), err
}

// Folders lists the folders directly inside dir (an absolute path under
// root), sorted by name. Hidden ones (.zfs, .snapshots, .recycle …) are
// left out. shared maps share paths to share names.
func Folders(root, dir string, shared map[string]string) ([]Folder, error) {
	rel, err := Rel(root, dir)
	if err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	d, err := r.Open(rel)
	if err != nil {
		return nil, err
	}
	entries, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return nil, err
	}
	out := []Folder{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := r.Stat(path.Join(rel, e.Name())) // follows a relative symlink inside root; never one that leaves it or is absolute
		if err != nil || !info.IsDir() {
			continue
		}
		f := Folder{Name: e.Name(), Items: -1, SharedAs: shared[path.Join(path.Clean(dir), e.Name())]}
		if sub, err := r.Open(path.Join(rel, e.Name())); err == nil {
			if names, err := sub.Readdirnames(-1); err == nil || errors.Is(err, fs.ErrNotExist) {
				f.Items = len(names)
			}
			sub.Close()
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b Folder) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}
