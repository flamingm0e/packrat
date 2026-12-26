package sys

import (
	"os"
	"path"
	"strings"
	"sync"
)

// Mount aliases: on some systems (ostree and bootc based ones, for
// instance) /mnt, /srv and /media are symlinks (to var/mnt, var/srv and
// run/media). Packrat's records, fstab lines and plans use /mnt/…; the
// kernel, findmnt and lsblk report the resolved path (/var/mnt/…), and
// systemd names a mount unit after it (var-mnt-x.mount). RealMount maps a
// path Packrat uses to the one the system reports; ShownMount maps back,
// for everything read from the system. Where they aren't symlinks, both
// return the path unchanged.

var mountRoots = []string{"/mnt", "/srv", "/media"}

var (
	aliasMu sync.RWMutex
	aliases = map[string]string{} // "/mnt" → "/var/mnt"
)

// DetectMountAliases reads where /mnt, /srv and /media point (packratd,
// at start). It only reads links.
func DetectMountAliases() {
	m := map[string]string{}
	for _, d := range mountRoots {
		if t, err := os.Readlink(d); err == nil {
			if !path.IsAbs(t) {
				t = path.Join("/", t)
			}
			m[d] = path.Clean(t)
		}
	}
	SetMountAliases(m)
}

// SetMountAliases replaces the aliases (DetectMountAliases; tests).
func SetMountAliases(m map[string]string) {
	aliasMu.Lock()
	defer aliasMu.Unlock()
	aliases = map[string]string{}
	for k, v := range m {
		aliases[path.Clean(k)] = path.Clean(v)
	}
}

// RealMount is the path the system reports for a mount point Packrat uses
// (/mnt/tank → /var/mnt/tank where /mnt is a link).
func RealMount(p string) string {
	aliasMu.RLock()
	defer aliasMu.RUnlock()
	for from, to := range aliases {
		if p == from || strings.HasPrefix(p, from+"/") {
			return to + strings.TrimPrefix(p, from)
		}
	}
	return p
}

// ShownMount is the path Packrat uses for one the system reports
// (/var/mnt/tank → /mnt/tank where /mnt is a link).
func ShownMount(p string) string {
	aliasMu.RLock()
	defer aliasMu.RUnlock()
	for from, to := range aliases {
		if p == to || strings.HasPrefix(p, to+"/") {
			return from + strings.TrimPrefix(p, to)
		}
	}
	return p
}
