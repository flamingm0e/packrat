package snapshots

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// #367: a snapshot ZFS can't destroy because it's "busy" is usually
// mounted somewhere: often inside a container's own mount namespace (the
// container was made while ZFS had the snapshot automounted, so it got a
// copy that ZFS's automount expiry never unmounts). holders says where, so
// the job can say what to do.

var (
	dockerID = regexp.MustCompile(`(?:docker[-/]|/docker/)([0-9a-f]{64})`)
	podmanID = regexp.MustCompile(`libpod-([0-9a-f]{64})`)
)

// busy reports whether a zfs destroy failed because the snapshot is in use.
func busy(err error) bool { return err != nil && strings.Contains(err.Error(), "dataset is busy") }

// holders finds, for each snapshot (pool/fs@snap), what has it mounted:
// "this NAS" (mounted in the host's namespace: something has it open), a
// container ("the Docker container immich_server"), or another process
// ("the process immich, PID 1773580"). One pass over /proc.
func (m *Manager) holders(snaps []string) map[string][]string {
	out := map[string][]string{}
	if len(snaps) == 0 {
		return out
	}
	want := map[string]bool{}
	for _, s := range snaps {
		want[s] = true
	}
	files, err := m.Host.Glob("/proc/[0-9]*/mountinfo")
	if err != nil {
		return out
	}
	// PID 1's mounts are the host's: those are named once, as this NAS
	host := mountedSnaps(m.read("/proc/1/mountinfo"), want)
	for s := range host {
		out[s] = append(out[s], "this NAS")
	}
	seen := map[string]bool{}
	for _, f := range files {
		pid := strings.TrimSuffix(strings.TrimPrefix(f, "/proc/"), "/mountinfo")
		if pid == "1" {
			continue
		}
		for s := range mountedSnaps(m.read(f), want) {
			if host[s] {
				continue
			}
			who := m.who(pid)
			if !seen[s+"\x00"+who] {
				seen[s+"\x00"+who] = true
				out[s] = append(out[s], who)
			}
		}
	}
	for s := range out {
		slices.Sort(out[s])
	}
	return out
}

func (m *Manager) read(p string) string {
	b, err := m.Host.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

// mountedSnaps lists which of want a mountinfo has mounted (its source,
// after " - zfs ").
func mountedSnaps(mountinfo string, want map[string]bool) map[string]bool {
	got := map[string]bool{}
	for _, l := range strings.Split(mountinfo, "\n") {
		_, tail, ok := strings.Cut(l, " - ")
		if !ok {
			continue
		}
		f := strings.Fields(tail)
		if len(f) >= 2 && f[0] == "zfs" && want[f[1]] {
			got[f[1]] = true
		}
	}
	return got
}

// who names a process: its container (Docker, by name), or its command.
func (m *Manager) who(pid string) string {
	cg := m.read("/proc/" + pid + "/cgroup")
	if id := dockerID.FindStringSubmatch(cg); id != nil {
		var c struct{ Name string }
		if json.Unmarshal([]byte(m.read("/var/lib/docker/containers/"+id[1]+"/config.v2.json")), &c) == nil && c.Name != "" {
			return "the Docker container " + strings.TrimPrefix(c.Name, "/")
		}
		return "the Docker container " + id[1][:12]
	}
	if id := podmanID.FindStringSubmatch(cg); id != nil {
		return "the Podman container " + id[1][:12]
	}
	comm := strings.TrimSpace(m.read("/proc/" + pid + "/comm"))
	if comm == "" {
		comm = "unknown"
	}
	return "the process " + comm + ", PID " + pid
}

// busyText says what to do about a busy snapshot, from its holders.
func busyText(holders []string) string {
	if len(holders) == 0 {
		return "dataset is busy"
	}
	var ctr, other []string
	for _, h := range holders {
		if strings.HasPrefix(h, "the Docker container ") || strings.HasPrefix(h, "the Podman container ") {
			ctr = append(ctr, h)
		} else {
			other = append(other, h)
		}
	}
	s := "dataset is busy: mounted inside " + strings.Join(holders, ", ")
	switch {
	case len(ctr) == 1 && len(other) == 0:
		s += " (restart it to let go; it's tried again next run)"
	case len(ctr) > 1 && len(other) == 0:
		s += " (restart them to let go; it's tried again next run)"
	case slices.Contains(holders, "this NAS"):
		s = "dataset is busy: mounted on this NAS (something has a file open in it); it's tried again next run"
	}
	return s
}
