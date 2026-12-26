package tools

import (
	"strconv"
	"strings"

	"packrat/internal/platform"
)

// aptSources are the lines apt reads its sources from (comments and
// blank lines left out). It only reads files.
func (m *Manager) aptSources() []string {
	files := []string{"/etc/apt/sources.list"}
	for _, g := range []string{"/etc/apt/sources.list.d/*.list", "/etc/apt/sources.list.d/*.sources"} {
		more, _ := m.Host.Glob(g)
		files = append(files, more...)
	}
	var out []string
	for _, f := range files {
		b, err := m.Host.ReadFile(f)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
				out = append(out, l)
			}
		}
	}
	return out
}

// debianContrib reports whether apt's sources already use Debian's
// contrib component (OpenZFS is there).
func (m *Manager) debianContrib() bool {
	for _, l := range m.aptSources() {
		// one-line style: deb URI suite main contrib …
		if f := strings.Fields(l); len(f) > 3 && f[0] == "deb" && contains(f[3:], "contrib") {
			return true
		}
		// deb822 style: Components: main contrib
		if v, ok := strings.CutPrefix(l, "Components:"); ok && contains(strings.Fields(v), "contrib") {
			return true
		}
	}
	return false
}

// dockerRepo reports whether apt's sources already use Docker's
// repository (Docker's own install instructions add it).
func (m *Manager) dockerRepo() bool {
	for _, l := range m.aptSources() {
		if strings.Contains(l, "download.docker.com/linux/debian") {
			return true
		}
	}
	return false
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// snapraidConfs are where SnapRAID's configuration can be (the
// allowlist's list).
var snapraidConfs = []string{"/etc/snapraid.conf", "/etc/snapraid/snapraid.conf", "/usr/local/etc/snapraid.conf"}

// snapraidBridge: the installed SnapRAID is older than 14 and an array is
// configured, so its content file needs a sync with 14.x before the new
// version can read it (owner 2026-12-07). conf is the array's config.
func (m *Manager) snapraidBridge(t Tool) (bool, string) {
	have := versionRe.FindString(t.Version)
	major, err := strconv.Atoi(strings.SplitN(have, ".", 2)[0])
	if have == "" || err != nil || major >= platform.SnapRAIDBridgeBelow {
		return false, ""
	}
	for _, c := range snapraidConfs {
		b, err := m.Host.ReadFile(c)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 1 && f[0] == "content" {
				return true, c
			}
		}
	}
	return false, ""
}
