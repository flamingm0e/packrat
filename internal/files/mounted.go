package files

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

var errMounted = errors.New("a dataset or disk mounted there")

// readMounts reads the kernel's list of mounts (tests stand in their own).
var readMounts = func() ([]byte, error) { return os.ReadFile("/proc/self/mountinfo") }

// notMounted refuses a folder with a dataset, pool or disk mounted
// somewhere inside it. The kernel moves such a folder with the mount still
// in it, so a delete would take the live dataset along to the recycle bin,
// and emptying the bin would delete what's in it. p is a path in r; a link
// isn't followed.
func notMounted(r *os.Root, p string) error {
	info, err := r.Lstat(p)
	if err != nil || !info.IsDir() {
		return err
	}
	// O_PATH: a folder that can't be read can be checked too
	d, err := r.OpenFile(p, unix.O_PATH|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	// its real path, links in r's own path resolved, as mounts are listed
	real, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", d.Fd()))
	if err != nil {
		return err
	}
	b, err := readMounts()
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 5 {
			if mp := unescapeMount(f[4]); strings.HasPrefix(mp, real+"/") {
				return fmt.Errorf("%s holds %s, %w: nothing was deleted. Mount that elsewhere first, or delete only what's around it", path.Base(p), strings.TrimPrefix(mp, real+"/"), errMounted)
			}
		}
	}
	return nil
}
