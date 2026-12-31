package datasets

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"packrat/internal/config"
)

// Holder is something that uses a dataset, so destroying or renaming it
// would fail with "dataset is busy" (or break the user of it). Owner
// request 2026-12-05: say why it's busy, and how to make it not busy.
type Holder struct {
	// Kind: share (a Packrat share on it), export (an NFS export not
	// from a Packrat share), smb (an SMB client with files open),
	// container, process.
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
	Href   string `json:"href,omitempty"`
	// Share is the Packrat share to stop first (kind share): a destroy
	// is refused while one shares the dataset.
	Share string `json:"share,omitempty"`
}

// Read both sets together so share checks and plan cleanup use the same
// configured paths. Include volumes so even a volume-only result has a root.
func (m *Manager) mounts(ctx context.Context, ds string) (mounted, configured []string, err error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-H", "-r", "-t", "filesystem,volume", "-o", "name,mountpoint,mounted", ds)
	if err != nil {
		return nil, nil, err
	}
	found := false
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 || f[1] == "" {
			return nil, nil, fmt.Errorf("incomplete mount list for %s", ds)
		}
		found = found || f[0] == ds
		if strings.HasPrefix(f[1], "/") {
			mp := filepath.Clean(f[1])
			configured = append(configured, mp)
			if f[2] == "yes" {
				mounted = append(mounted, mp)
			}
		}
	}
	if !found {
		return nil, nil, fmt.Errorf("missing %s in mount list", ds)
	}
	return mounted, configured, nil
}

func under(p string, mps []string) bool {
	p = filepath.Clean(p)
	for _, mp := range mps {
		if p == mp || strings.HasPrefix(p, mp+"/") {
			return true
		}
	}
	return false
}

// Holders lists what uses ds (and its children): Packrat shares, NFS
// exports, SMB clients with files open, containers and other processes
// with files open or their working folder in it. Read-only.
// An error means the mount points can't be read, not that nothing uses it.
func (m *Manager) Holders(ctx context.Context, ds string) ([]Holder, error) {
	mounted, configured, err := m.mounts(ctx, ds)
	if err != nil {
		return nil, err
	}
	return m.holders(ctx, ds, mounted, configured), nil
}

// HoldersAt lists what uses a folder and everything under it (a Btrfs
// subvolume), as Holders does for a dataset.
func (m *Manager) HoldersAt(ctx context.Context, dir string) []Holder {
	dir = filepath.Clean(dir)
	return m.holders(ctx, "", []string{dir}, []string{dir})
}

func (m *Manager) holders(ctx context.Context, ds string, mps, configured []string) []Holder {
	var hs []Holder
	// Packrat shares on it: they must stop first. A share given by folder
	// counts by the dataset's configured mount point, so unmounting or
	// locking the dataset doesn't hide it (#104).
	if m.Shares != nil {
		cfg, err := m.Shares()
		if err != nil {
			hs = append(hs, Holder{Kind: "share", Name: "shares.toml", Share: "", Detail: "Packrat can't read its share list (" + err.Error() + "), so it can't tell whether a share uses this dataset"})
		}
		for _, s := range cfg.Shares {
			if (ds != "" && (s.Dataset == ds || strings.HasPrefix(s.Dataset, ds+"/"))) || under(s.Path, configured) {
				hs = append(hs, Holder{Kind: "share", Name: s.Name, Share: s.Name, Href: "/shares?share=" + s.Name, Detail: shareProtocols(s)})
			}
		}
	}
	shared := map[string]bool{}
	for _, h := range hs {
		shared[h.Name] = true
	}
	// NFS exports from elsewhere (hand-written /etc/exports, other tools).
	if b, err := m.Host.ReadFile("/var/lib/nfs/etab"); err == nil {
		seen := map[string]bool{}
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) < 2 || !under(f[0], configured) || seen[f[0]] || m.sharedPath(f[0]) {
				continue
			}
			seen[f[0]] = true
			hs = append(hs, Holder{Kind: "export", Name: f[0], Detail: "exported over NFS (not by a Packrat share): remove it from /etc/exports"})
		}
	}
	// SMB clients with files open in it.
	smbPids := map[int]bool{}
	if len(mps) > 0 {
		hs = append(hs, m.smbHolders(ctx, mps, smbPids)...)
		hs = append(hs, m.procHolders(mps, smbPids)...)
	}
	return hs
}

func (m *Manager) sharedPath(p string) bool {
	if m.Shares == nil {
		return false
	}
	cfg, err := m.Shares()
	if err != nil {
		return false
	}
	for _, s := range cfg.Shares {
		if filepath.Clean(s.Path) == filepath.Clean(p) && s.NFS.On {
			return true
		}
	}
	return false
}

func shareProtocols(s config.Share) string {
	var p []string
	if s.SMB.On {
		p = append(p, "SMB")
	}
	if s.NFS.On {
		p = append(p, "NFS")
	}
	if s.Rsync {
		p = append(p, "rsync")
	}
	if len(p) == 0 {
		return "shared by Packrat"
	}
	return "shared by Packrat over " + strings.Join(p, ", ")
}

// smbOpen is the part of smbstatus --json that says who has what open.
type smbOpen struct {
	Sessions map[string]struct {
		Username      string `json:"username"`
		RemoteMachine string `json:"remote_machine"`
		ServerID      struct {
			PID string `json:"pid"`
		} `json:"server_id"`
	} `json:"sessions"`
	OpenFiles map[string]struct {
		ServicePath string `json:"service_path"`
		Opens       map[string]struct {
			ServerID struct {
				PID string `json:"pid"`
			} `json:"server_id"`
		} `json:"opens"`
	} `json:"open_files"`
}

func (m *Manager) smbHolders(ctx context.Context, mps []string, pids map[int]bool) []Holder {
	out, err := m.Host.Run(ctx, "smbstatus", "--json")
	if err != nil {
		return nil
	}
	var st smbOpen
	if json.Unmarshal(out, &st) != nil {
		return nil
	}
	who := map[string][2]string{} // smbd pid → user, machine
	for _, s := range st.Sessions {
		who[s.ServerID.PID] = [2]string{s.Username, s.RemoteMachine}
	}
	files := map[string][]string{} // "user@machine" → paths
	for p, f := range st.OpenFiles {
		if !under(p, mps) && !under(f.ServicePath, mps) {
			continue
		}
		for _, o := range f.Opens {
			n, _ := strconv.Atoi(o.ServerID.PID)
			pids[n] = true
			w := who[o.ServerID.PID]
			k := w[0] + "@" + w[1]
			if w[0] == "" {
				k = "smbd " + o.ServerID.PID
			}
			files[k] = appendOnce(files[k], strings.TrimSuffix(strings.TrimSuffix(p, "/."), "."))
		}
	}
	var hs []Holder
	for k, ps := range files {
		sort.Strings(ps)
		detail := "has " + plural(len(ps), "file or folder", "files or folders") + " open: " + strings.Join(first(ps, 3), ", ")
		hs = append(hs, Holder{Kind: "smb", Name: k, Detail: detail + ". Stopping the share disconnects it; or close it on that computer"})
	}
	sort.Slice(hs, func(i, j int) bool { return hs[i].Name < hs[j].Name })
	return hs
}

var (
	reDockerScope = regexp.MustCompile(`docker-([0-9a-f]{64})\.scope`)
	reUnit        = regexp.MustCompile(`/([^/]+)\.service`)
)

// procHolders scans /proc for processes with a file open, their working
// folder or their root in the dataset (smbd processes already named by
// smbstatus are left out).
func (m *Manager) procHolders(mps []string, skip map[int]bool) []Holder {
	root := m.ProcRoot
	if root == "" {
		root = "/"
	}
	dirs, _ := filepath.Glob(filepath.Join(root, "proc", "[0-9]*"))
	type acc struct {
		h     Holder
		pids  []string
		paths []string
	}
	groups := map[string]*acc{}
	var order []string
	for _, d := range dirs {
		pid, err := strconv.Atoi(filepath.Base(d))
		if err != nil || skip[pid] || pid == os.Getpid() {
			continue
		}
		var hits []string
		for _, l := range []string{"cwd", "root", "exe"} {
			if t, err := os.Readlink(filepath.Join(d, l)); err == nil && t != "/" && under(t, mps) {
				hits = append(hits, t)
			}
		}
		fds, _ := filepath.Glob(filepath.Join(d, "fd", "*"))
		for _, fd := range fds {
			if t, err := os.Readlink(fd); err == nil && under(strings.TrimSuffix(t, " (deleted)"), mps) {
				hits = append(hits, strings.TrimSuffix(t, " (deleted)"))
			}
		}
		if len(hits) == 0 {
			continue
		}
		comm := strings.TrimSpace(readFile(filepath.Join(d, "comm")))
		cg := readFile(filepath.Join(d, "cgroup"))
		key, h := "", Holder{Kind: "process", Name: comm}
		switch {
		case reDockerScope.MatchString(cg):
			id := reDockerScope.FindStringSubmatch(cg)[1]
			name, project := m.container(root, id)
			key = "container " + id
			h = Holder{Kind: "container", Name: name, Href: "/docker"}
			if project != "" {
				h.Href = "/docker?stack=" + project
				h.Detail = "stack " + project + ": stop it on the Docker page"
			} else {
				h.Detail = "stop it on the Docker page"
			}
		case reUnit.MatchString(cg):
			unit := reUnit.FindStringSubmatch(cg)[1]
			if strings.HasPrefix(unit, "packrat-job-") {
				h.Detail, h.Href = "a Packrat job ("+unit+"): wait for it or cancel it on the Jobs page", "/jobs"
			} else {
				h.Detail = "service " + unit
			}
			key = "unit " + unit + " " + comm
		default:
			key = "proc " + comm
			if u := uidName(root, readFile(filepath.Join(d, "status"))); u != "" {
				h.Detail = "user " + u
			}
		}
		g := groups[key]
		if g == nil {
			g = &acc{h: h}
			groups[key] = g
			order = append(order, key)
		}
		g.pids = append(g.pids, strconv.Itoa(pid))
		for _, p := range hits {
			g.paths = appendOnce(g.paths, p)
		}
	}
	var hs []Holder
	for _, k := range order {
		g := groups[k]
		h := g.h
		what := "has " + strings.Join(first(g.paths, 2), ", ") + " open"
		if len(g.paths) > 2 {
			what += fmt.Sprintf(" and %d more", len(g.paths)-2)
		}
		if h.Kind == "process" {
			what = "PID " + strings.Join(first(g.pids, 3), ", ") + " " + what
		}
		h.Detail = strings.TrimPrefix(strings.Join([]string{what, h.Detail}, " · "), " · ")
		hs = append(hs, h)
	}
	return hs
}

func (m *Manager) container(root, id string) (name, project string) {
	var c struct {
		Name   string `json:"Name"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if json.Unmarshal([]byte(readFile(filepath.Join(root, "var/lib/docker/containers", id, "config.v2.json"))), &c) == nil && c.Name != "" {
		return strings.TrimPrefix(c.Name, "/"), c.Config.Labels["com.docker.compose.project"]
	}
	return "container " + id[:12], ""
}

func uidName(root, status string) string {
	uid := ""
	for _, l := range strings.Split(status, "\n") {
		if v, ok := strings.CutPrefix(l, "Uid:"); ok {
			if f := strings.Fields(v); len(f) > 0 {
				uid = f[0]
			}
		}
	}
	for _, l := range strings.Split(readFile(filepath.Join(root, "etc/passwd")), "\n") {
		if f := strings.Split(l, ":"); len(f) > 2 && f[2] == uid {
			return f[0]
		}
	}
	return uid
}

func readFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

func appendOnce(l []string, v string) []string {
	for _, x := range l {
		if x == v {
			return l
		}
	}
	return append(l, v)
}

func first(l []string, n int) []string {
	if len(l) > n {
		return l[:n]
	}
	return l
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// describe says in one line what keeps a dataset busy.
func describe(hs []Holder) string {
	var parts []string
	for _, h := range hs {
		switch h.Kind {
		case "share":
			parts = append(parts, "share "+h.Name)
		case "smb":
			parts = append(parts, "SMB client "+h.Name)
		default:
			parts = append(parts, h.Kind+" "+h.Name)
		}
	}
	return strings.Join(parts, ", ")
}
