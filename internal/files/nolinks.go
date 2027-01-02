package files

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
)

// NoLinks refuses a path under root with a symbolic link in it: a program
// that runs as root on the plain path would follow it out of the place.
// What isn't there yet is fine.
func NoLinks(root, rel string) error {
	p := path.Clean(root)
	for _, n := range strings.Split(strings.Trim(path.Clean("/"+rel), "/"), "/") {
		if n == "" {
			continue
		}
		p = path.Join(p, n)
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link: pick the file or folder it points to instead", p)
		}
	}
	return nil
}
