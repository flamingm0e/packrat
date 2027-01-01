// Package docker shows and manages Docker Compose stacks where they
// already live (owner decision 2026-12-05), whatever made them: docker
// compose by hand, Portainer, Dockhand, Dockge… Packrat assumes none. It talks to Docker through the docker CLI only, so every
// action is a command shown in the plan, and it never moves a stack's
// files. Packrat acts only on stacks it has adopted; adopting runs
// nothing.
package docker

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/datasets"
	"packrat/internal/files"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/platform"
	"packrat/internal/registry"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Manager reads Docker and applies stack changes.
// Host is what the Docker page needs: commands (one with stdin, New
// stack's check) and writing a new stack's files.
type Host interface {
	sys.Runner
	sys.InputRunner
	sys.Writer
	ReplaceFile(string, []byte, []byte) error
	WriteNewFile(string, []byte) error
}

type Manager struct {
	Host      Host
	Platform  platform.Info
	Store     *config.Store
	Inventory func(context.Context) (*inventory.Inventory, error)
	Now       func() time.Time
	// LAN is the NAS's LAN subnet, to flag a Docker network clashing
	// with it (nil: not checked).
	LAN func() string
	// Usage is each running container's CPU and memory by its 12-character
	// ID, from Packrat's system monitor (owner, 2026-12-13): the page loads
	// without docker stats, which waits about a second for its samples.
	// Nil: docker stats.
	Usage func() map[string]Usage
	// Probe says whether an address answers "http" or "https" ("":
	// neither), for the Docker page's Open links (nil: they go by the port
	// number).
	Probe func(ctx context.Context, addr string) string
	// Shared lists the shares and NFS exports in a folder (nil: none), so
	// it isn't deleted under them.
	Shared func(ctx context.Context, dir string) []string
	// OpenLog reads the newest lines of a container's log (nil: Docker's
	// API; tests).
	OpenLog func(ctx context.Context, container string, tail int, piece func(stderr bool, b []byte)) error
	// Jobs runs a stack's move or delete (nil: refused).
	Jobs Jobs
	// Tree measures a folder, Free the space left where a folder is or
	// will be (nil: the system's; tests).
	Tree func(ctx context.Context, dir string) (Size, error)
	Free func(dir string) (int64, error)
	mu   sync.Mutex
	// KV keeps what the registries answered (nil: no checks for newer
	// images). Notify sends the message about new ones.
	KV     KV
	Notify func(ctx context.Context, title, detail string) error
	// lookup asks a registry (nil: the real one; tests).
	lookup func(ctx context.Context, r registry.Ref) (string, error)
	// checkMu: one check at a time, the only writer of KV.
	checkMu sync.Mutex
	// pastMu: writing what is kept of the stacks' updates.
	pastMu sync.Mutex
	// Automatic updates (autoupdate.go). Window says when the maintenance
	// window t is in ends, WindowText when it is ("Sundays 04:00–06:00").
	// SystemUpdate: one of the system's own updates waits or runs. Report
	// sends what came of them.
	Window             func(t time.Time) (time.Time, bool)
	WindowText         func() string
	SystemUpdate       func() bool
	ReadOnly           func() bool
	Report             func(ctx context.Context, problem bool, title, detail, stack string) error
	autoSeen, autoNext time.Time // RunAutoUpdates' own
	// Subvolume is the pool's mount point when dir is a Btrfs subvolume of
	// its own, else "".
	Subvolume func(ctx context.Context, dir string) string
	// Datasets plans destroying a stack's own dataset with its folder (nil:
	// the dataset is emptied).
	Datasets interface {
		Plan(ctx context.Context, q datasets.Request) (*datasets.Plan, error)
	}
	// sizes: folders measured in the last minutes, so a plan and its apply
	// don't both walk them
	sizeMu sync.Mutex
	sizes  map[string]measured
	// unstarted: stacks New stack made that didn't start, by name.
	unstarted sync.Map
}

// Jobs is the part of the job runner a move needs.
type Jobs interface {
	SubmitDiskJob(ctx context.Context, d jobs.DiskJob, user string) (*jobs.Job, error)
	StackJobs() (map[string]*jobs.Job, error)
	StackFolders() (map[string]*jobs.Job, error)
	Get(id int64) (*jobs.Job, error)
}

// Usage is a container's share of the whole NAS's CPU (0–100) and its
// processes' memory, as the system monitor counts them.
type Usage struct {
	CPU float64
	Mem int64
}

// Overview is the Docker page.
type Overview struct {
	Installed  bool    `json:"installed"`
	Running    bool    `json:"running"`
	Error      string  `json:"error,omitempty"`
	Engine     string  `json:"engine,omitempty"`
	Compose    string  `json:"compose,omitempty"`
	DataRoot   string  `json:"data_root,omitempty"`
	Containers int     `json:"containers"`
	Stacks     []Stack `json:"stacks"`
	// Updates: the check for newer images.
	Updates *Updates `json:"updates,omitempty"`
}

// Stack is a Compose project: adopted (managed) or found.
type Stack struct {
	Name    string   `json:"name"`
	Dir     string   `json:"dir"`
	Files   []string `json:"files"`
	Managed bool     `json:"managed"`
	// State: running (all containers), partial, stopped, or none (no
	// containers yet).
	State string `json:"state"`
	// Update is what the registries say about a managed stack's images
	// (Container.Update): newer when one is, else unchecked when one can't
	// be told, else built or pinned when all are, else current.
	Update string `json:"update,omitempty"`
	// Updated is the last update Packrat made, and what it can go back to.
	Updated *Updated `json:"updated,omitempty"`
	// AutoUpdate: it updates by itself in the maintenance window. With a
	// Database, or NoBack (why), Packrat doesn't take it back when that
	// doesn't come up.
	AutoUpdate bool        `json:"auto_update,omitempty"`
	Database   bool        `json:"database,omitempty"`
	NoBack     string      `json:"no_back,omitempty"`
	Running    int         `json:"running"`
	Containers []Container `json:"containers"`
	Mounts     []Mount     `json:"mounts"`
	// Devices passed to containers (GPU: /dev/dri), as service: device.
	Devices []Device `json:"devices"`
	Compose string   `json:"compose,omitempty"` // the first file's text
	// ComposeHash: what an edit starts from (Request.Base), to refuse
	// saving over a file changed on disk since it was opened.
	ComposeHash    string     `json:"compose_hash,omitempty"`
	ComposeChanged *time.Time `json:"compose_changed,omitempty"`
	ConfigError    string     `json:"config_error,omitempty"`
	Warnings       []string   `json:"warnings"`
	// OffPool: its folder isn't on a pool or a single disk (/opt/stacks).
	// It can stay there; the page offers a move.
	OffPool bool `json:"off_pool,omitempty"`
	// MovedFrom: the folder it was moved from, still there.
	MovedFrom string `json:"moved_from,omitempty"`
	// StacksDir: it's Dockge, which keeps its stacks in this folder.
	StacksDir string `json:"stacks_dir,omitempty"`
	// Job: the move that holds the stack now.
	Job *StackJob `json:"job,omitempty"`
	// oldCopy: its containers run from MovedFrom (another tool started it).
	oldCopy bool
	// volumes: the Docker volumes Compose makes for it (never external ones).
	volumes []string
	// refs: every Docker volume its compose files name, external ones too.
	refs []string
	// refsError: why nameVolumes couldn't read them.
	refsError string
}

// StackJob is a move under way.
type StackJob struct {
	Task     string `json:"task"`
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Progress string `json:"progress,omitempty"`
}

// Container is one container of a stack.
type Container struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Service string `json:"service"`
	// LogName is its name in the log viewer, after its stack's: the
	// service, or the container's own when the service has several.
	LogName string `json:"log_name"`
	Image   string `json:"image"`
	// Update: newer (the registry has another image for the tag), current,
	// pinned (to a digest), built (on this system), unchecked (UpdateNote
	// says why), or "" (not checked yet).
	Update     string `json:"update,omitempty"`
	UpdateNote string `json:"update_note,omitempty"`
	State      string `json:"state"`  // running, exited, …
	Status     string `json:"status"` // "Up 3 hours"
	Ports      string `json:"ports,omitempty"`
	// Web: what Open offers: published TCP ports reachable from the LAN.
	Web    []Web  `json:"web,omitempty"`
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
	// Shell: the command that opens a shell in it (run over SSH).
	Shell string `json:"shell"`
	// Homepage: its homepage.* labels (name, icon, description, group),
	// so Overview › Apps can start from a Homepage setup.
	Homepage map[string]string `json:"-"`
	full     string            // the whole ID
	files    []string          // the compose files it was made from
	oneOff   bool              // made by docker compose run
}

// Mount is a folder or volume a service uses, and where it lives.
type Mount struct {
	Service  string `json:"service"`
	Kind     string `json:"kind"` // bind, volume
	Host     string `json:"host"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
	Where    string `json:"where"`
	SnapRAID bool   `json:"snapraid,omitempty"`
	// volume: a Docker volume's own name (Host has the compose file's).
	volume string
}

// Web is a port a container publishes on every address, which Open
// opens at the NAS's name.
type Web struct {
	Port   int    `json:"port"`
	Scheme string `json:"scheme"` // http, or https for 443, 8443 and 9443; SetSchemes asks the port
}

// webPorts lists the TCP ports published on every address (or a LAN
// address), not only on loopback, in docker ps's form.
func webPorts(s string) []Web {
	var out []Web
	for _, p := range strings.Split(s, ", ") {
		host, ctr, ok := strings.Cut(p, "->")
		if !ok || !strings.HasSuffix(ctr, "/tcp") {
			continue
		}
		i := strings.LastIndex(host, ":")
		if i < 0 {
			continue
		}
		addr := strings.Trim(host[:i], "[]")
		if addr == "127.0.0.1" || addr == "::1" || strings.HasPrefix(addr, "127.") {
			continue
		}
		n, err := strconv.Atoi(host[i+1:])
		if err != nil || n <= 0 || strings.Contains(host[i+1:], "-") {
			continue
		}
		if slices.ContainsFunc(out, func(w Web) bool { return w.Port == n }) {
			continue
		}
		scheme := "http"
		cp := strings.TrimSuffix(ctr, "/tcp")
		if slices.Contains([]string{"443", "8443", "9443"}, cp) || slices.Contains([]int{443, 8443, 9443}, n) {
			scheme = "https"
		}
		out = append(out, Web{Port: n, Scheme: scheme})
	}
	return out
}

// SetSchemes makes each web port's scheme what the port answers. One that
// answers neither keeps the guess from its number. Only for what's shown:
// plans don't need it.
func (m *Manager) SetSchemes(ctx context.Context, ov *Overview) {
	if m.Probe == nil || ov == nil {
		return
	}
	var wg sync.WaitGroup
	for _, s := range ov.Stacks {
		for _, c := range s.Containers {
			for i := range c.Web {
				wg.Add(1)
				go func(w *Web) {
					defer wg.Done()
					if got := m.Probe(ctx, "127.0.0.1:"+strconv.Itoa(w.Port)); got != "" {
						w.Scheme = got
					}
				}(&c.Web[i])
			}
		}
	}
	wg.Wait()
}

// Device is a host device passed to a service.
type Device struct {
	Service string `json:"service"`
	Host    string `json:"host"`
	GPU     bool   `json:"gpu,omitempty"`
}

var composeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// Stopped: systemd says the engine was stopped. Asked when the engine
// doesn't answer: one that is running, starting or has failed may have left
// containers running, so only "inactive" (or no such service) counts (#476).
func (m *Manager) Stopped(ctx context.Context) bool {
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", "docker")
	s := strings.TrimSpace(string(out))
	return s == "inactive" || s == "unknown"
}

// StartEngine starts the Docker engine and enables it at boot (#124).
// When it still isn't running, the error carries the engine's last log
// lines, which say why.
func (m *Manager) StartEngine(ctx context.Context) error {
	if _, err := m.Host.Run(ctx, "docker", "--version"); errors.Is(err, sys.ErrNotInstalled) {
		return fmt.Errorf("%w: Docker isn't installed: install it under System › Storage tools", ErrInput)
	}
	_, err := m.Host.Run(ctx, "systemctl", "enable", "--now", "docker")
	for i := 0; err == nil && i < 10; i++ {
		if out, e := m.Host.Run(ctx, "systemctl", "is-active", "docker"); e == nil && strings.TrimSpace(string(out)) == "active" {
			return nil
		}
		time.Sleep(time.Second)
	}
	msg := "the Docker engine didn't start"
	if err != nil {
		msg += ": " + strings.TrimRight(strings.TrimSpace(err.Error()), ".")
	}
	if out, e := m.Host.Run(ctx, "journalctl", "-u", "docker", "-o", "cat", "--no-pager", "-n", "30"); e == nil && len(strings.TrimSpace(string(out))) > 0 {
		if strings.Contains(string(out), "INVALID_IPV") {
			msg += ". firewalld can't make Docker's network rules because iptables-nft isn't installed: install Docker again under System › Storage tools (it adds iptables-nft and restarts firewalld), then start it"
		}
		msg += ". Its last log lines:\n" + strings.TrimSpace(string(out))
	}
	return errors.New(msg)
}

func stackState(running, all int) string {
	switch {
	case all == 0:
		return "none"
	case running == all:
		return "running"
	case running == 0:
		return "stopped"
	}
	return "partial"
}

// Brief is the stacks and what runs, for a page that reads often (the
// desktop's Containers widget): one docker ps, where Read also resolves
// every stack's compose file, which loads all of a small processor's
// cores. A stack has only its name, state, whether Packrat manages it and
// its containers (without CPU and memory). A stack Packrat doesn't manage
// and that has no containers isn't listed.
func (m *Manager) Brief(ctx context.Context) (*Overview, error) {
	ov := &Overview{Stacks: []Stack{}}
	ctrs, err := m.listContainers(ctx, false, false)
	switch {
	case errors.Is(err, sys.ErrNotInstalled):
		return ov, nil
	case err != nil:
		ov.Installed, ov.Error = true, "the Docker engine isn't running"
		return ov, nil
	}
	ov.Installed, ov.Running = true, true
	rec, err := m.Store.Stacks()
	if err != nil {
		return nil, err
	}
	managed := map[string]bool{}
	for _, r := range rec.Stacks {
		managed[r.Name] = true
		if _, ok := ctrs[r.Name]; !ok {
			ctrs[r.Name] = nil
		}
	}
	for name, cs := range ctrs {
		s := Stack{Name: name, Managed: managed[name], Containers: append([]Container{}, cs...)}
		for _, c := range cs {
			if c.State == "running" {
				s.Running++
			}
		}
		s.State = stackState(s.Running, len(cs))
		ov.Containers += len(cs)
		ov.Stacks = append(ov.Stacks, s)
	}
	sort.Slice(ov.Stacks, func(i, j int) bool { return ov.Stacks[i].Name < ov.Stacks[j].Name })
	return ov, nil
}

// Read builds the overview. Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*Overview, error) {
	ov := &Overview{Stacks: []Stack{}}
	out, err := m.Host.Run(ctx, "docker", "version", "--format", "json")
	if errors.Is(err, sys.ErrNotInstalled) {
		return ov, nil
	}
	ov.Installed = true
	var ver struct {
		Server *struct {
			Version string `json:"Version"`
		} `json:"Server"`
	}
	_ = json.Unmarshal(out, &ver)
	if ver.Server == nil {
		ov.Error = "the Docker engine isn't running"
		if err != nil {
			ov.Error += ": " + strings.TrimSpace(err.Error())
		}
		return ov, nil
	}
	ov.Running, ov.Engine = true, ver.Server.Version
	if out, err := m.Host.Run(ctx, "docker", "info", "--format", "{{json .}}"); err == nil {
		var info struct {
			DockerRootDir string `json:"DockerRootDir"`
		}
		_ = json.Unmarshal(out, &info)
		ov.DataRoot = info.DockerRootDir
	}
	if out, err := m.Host.Run(ctx, "docker", "compose", "version", "--short"); err == nil {
		ov.Compose = strings.TrimSpace(string(out))
	}
	stacks, err := m.stacks(ctx)
	if err != nil {
		return nil, err
	}
	ctrs, err := m.containers(ctx)
	if err != nil {
		return nil, err
	}
	where := m.locator(ctx, ov.DataRoot)
	held := map[string]*jobs.Job{}
	if m.Jobs != nil {
		if held, err = m.Jobs.StackJobs(); err != nil {
			return nil, err
		}
	}
	for _, s := range stacks {
		if w, _ := where(s.Dir); w == notOnPool || w == dockerRoot {
			s.OffPool = true
		}
		if j := held[s.Name]; j != nil {
			s.Job = &StackJob{ID: j.ID, Task: j.Task, Title: j.Title, Progress: j.ProgressText}
		}
		s.Containers = []Container{}
		for _, c := range ctrs[s.Name] {
			s.Containers = append(s.Containers, c)
			if c.State == "running" {
				s.Running++
			}
		}
		ov.Containers += len(s.Containers)
		s.State = stackState(s.Running, len(s.Containers))
		ov.Stacks = append(ov.Stacks, s)
	}
	// one docker compose config per stack: in parallel, so the page doesn't
	// slow down with every stack added
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i := range ov.Stacks {
		wg.Add(1)
		go func(s *Stack) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			m.describe(ctx, s, where)
		}(&ov.Stacks[i])
	}
	wg.Wait()
	sort.Slice(ov.Stacks, func(i, j int) bool { return ov.Stacks[i].Name < ov.Stacks[j].Name })
	m.markUpdates(ctx, ov)
	return ov, nil
}

// stacks finds Compose projects: the ones Docker knows (they have or had
// containers), the adopted ones, and stacks with no containers in the
// folders where those are: beside a known stack (a stacks/<name>/ layout),
// in Dockge's stacks folder, and beside the old folder of a moved stack.
// Without the last two, moving the running stacks to a pool one by one hid
// the stopped ones they left behind.
func (m *Manager) stacks(ctx context.Context) ([]Stack, error) {
	byName := map[string]*Stack{}
	var order []string
	add := func(s Stack) *Stack {
		if x, ok := byName[s.Name]; ok {
			return x
		}
		byName[s.Name] = &s
		order = append(order, s.Name)
		return &s
	}
	rec, err := m.Store.Stacks()
	if err != nil {
		return nil, err
	}
	for _, r := range rec.Stacks {
		add(Stack{Name: r.Name, Dir: r.Dir, Files: r.Files, MovedFrom: r.MovedFrom}).Managed = true
	}
	if out, err := m.Host.Run(ctx, "docker", "compose", "ls", "--all", "--format", "json"); err == nil {
		var ls []struct {
			Name        string `json:"Name"`
			ConfigFiles string `json:"ConfigFiles"`
		}
		_ = json.Unmarshal(out, &ls)
		for _, p := range ls {
			files := splitFiles(p.ConfigFiles)
			if len(files) == 0 || !sys.ComposeProject(p.Name) {
				continue
			}
			x := add(Stack{Name: p.Name, Dir: filepath.Dir(files[0]), Files: files})
			if x.MovedFrom != "" && under(files[0], x.MovedFrom) {
				x.oldCopy = true
			}
		}
	}
	// old folders last: of two stacks with one name, the first is kept
	var ps, old []string
	for _, n := range order {
		s := byName[n]
		ps = append(ps, filepath.Dir(s.Dir))
		if d := m.dockgeStacks(ctx, s); d != "" {
			ps = append(ps, d)
		}
		if s.MovedFrom != "" {
			old = append(old, filepath.Dir(s.MovedFrom))
		}
	}
	slices.Sort(ps)
	slices.Sort(old)
	searched := map[string]bool{}
	for _, p := range append(ps, old...) {
		if searched[p] {
			continue
		}
		searched[p] = true
		for _, f := range m.composeIn(p + "/*") {
			name := projectName(filepath.Base(filepath.Dir(f)))
			// (a folder a stack was moved from isn't a stack of its own)
			if name != "" && !slices.ContainsFunc(order, func(n string) bool { return byName[n].Dir == filepath.Dir(f) || byName[n].MovedFrom == filepath.Dir(f) }) {
				add(Stack{Name: name, Dir: filepath.Dir(f), Files: []string{f}})
			}
		}
	}
	out := make([]Stack, 0, len(order))
	for _, n := range order {
		out = append(out, *byName[n])
	}
	return out, nil
}

// dockgeStacks is the folder where s keeps other stacks, when s is Dockge.
// Only a compose file that names Dockge's setting is resolved: this runs
// for every stack.
func (m *Manager) dockgeStacks(ctx context.Context, s *Stack) string {
	if !slices.ContainsFunc(s.Files, func(f string) bool {
		b, err := m.Host.ReadHead(f, 256<<10)
		return err == nil && strings.Contains(string(b), "DOCKGE_STACKS_DIR")
	}) {
		return ""
	}
	out, err := m.Host.Run(ctx, "docker", s.args("config", "--format", "json")...)
	if err != nil {
		return ""
	}
	var cfg composeConfig
	if json.Unmarshal(out, &cfg) != nil {
		return ""
	}
	return dockgeFolder(&cfg)
}

// composeIn lists the compose file of each folder matching dirGlob (the
// first of the usual names that exists).
func (m *Manager) composeIn(dirGlob string) []string {
	seen := map[string]bool{}
	var out []string
	for _, name := range composeNames {
		found, _ := m.Host.Glob(dirGlob + "/" + name)
		for _, f := range found {
			if d := filepath.Dir(f); !seen[d] && sys.ComposeFile(f) {
				seen[d] = true
				out = append(out, f)
			}
		}
	}
	sort.Strings(out)
	return out
}

func splitFiles(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); sys.ComposeFile(f) {
			out = append(out, f)
		}
	}
	return out
}

// projectName is the name Compose gives a project in folder base:
// lowercase letters, digits, - and _ only.
func projectName(base string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(base) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	n := strings.TrimLeft(b.String(), "-_")
	if !sys.ComposeProject(n) {
		return ""
	}
	return n
}

// containers lists every Compose container by project, with CPU and
// memory for the running ones.
// Containers is a quick read for Overview › Apps: every Compose
// container with its state and ports, grouped into stacks, from docker ps
// alone. No CPU and memory (docker stats waits about a second for its
// samples) and no compose files: a stack here has only Name and
// Containers.
func (m *Manager) Containers(ctx context.Context) (*Overview, error) {
	ov := &Overview{Stacks: []Stack{}}
	// every container, Compose or not (#275): Apps can launch a container
	// made with docker run or Portainer; it goes in a stack named ""
	ctrs, err := m.listContainers(ctx, false, true)
	switch {
	case errors.Is(err, sys.ErrNotInstalled):
		return ov, nil
	case err != nil:
		ov.Installed, ov.Error = true, "the Docker engine isn't running"
		return ov, nil
	}
	ov.Installed, ov.Running = true, true
	for name, cs := range ctrs {
		st := Stack{Name: name, Containers: cs}
		for _, c := range cs {
			if c.State == "running" {
				st.Running++
			}
		}
		ov.Containers += len(cs)
		ov.Stacks = append(ov.Stacks, st)
	}
	sort.Slice(ov.Stacks, func(i, j int) bool { return ov.Stacks[i].Name < ov.Stacks[j].Name })
	return ov, nil
}

func (m *Manager) containers(ctx context.Context) (map[string][]Container, error) {
	return m.listContainers(ctx, true, false)
}

// listContainers reads docker ps (and, withStats, CPU and memory). Only
// Compose containers, by their project, unless loose: then the others too,
// under "".
func (m *Manager) listContainers(ctx context.Context, withStats, loose bool) (map[string][]Container, error) {
	out, err := m.Host.Run(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "json")
	if err != nil {
		if errors.Is(err, sys.ErrNotInstalled) {
			return nil, err
		}
		return nil, fmt.Errorf("listing containers: %w", err)
	}
	res := map[string][]Container{}
	lines := strings.Split(string(out), "\n")
	host := m.hostListens(ctx, lines)
	for _, l := range lines {
		var c struct{ ID, Names, Image, State, Status, Ports, Labels, Networks string }
		if json.Unmarshal([]byte(l), &c) != nil || c.ID == "" {
			continue
		}
		if b, ok := host[c.ID]; ok {
			c.Ports = b
		}
		lb := labels(c.Labels)
		p := lb["com.docker.compose.project"]
		if p == "" && !loose {
			continue
		}
		ct := Container{ID: c.ID[:min(12, len(c.ID))], full: c.ID, Name: strings.Split(c.Names, ",")[0], Service: lb["com.docker.compose.service"], Image: c.Image,
			State: c.State, Status: c.Status, Ports: ports(c.Ports), Shell: "docker exec -it " + c.Names + " sh"}
		ct.files, ct.oneOff = splitFiles(lb["com.docker.compose.project.config_files"]), lb["com.docker.compose.oneoff"] == "True"
		if c.State == "running" {
			ct.Web = webPorts(c.Ports)
		}
		for k, v := range lb {
			if f, ok := strings.CutPrefix(k, "homepage."); ok && v != "" {
				if ct.Homepage == nil {
					ct.Homepage = map[string]string{}
				}
				ct.Homepage[f] = v
			}
		}
		res[p] = append(res[p], ct)
	}
	if withStats {
		m.addUsage(ctx, res)
	}
	for p := range res {
		sort.Slice(res[p], func(i, j int) bool { return res[p][i].Name < res[p][j].Name })
		names, used := logNames(p, res[p]), map[string]bool{}
		for i, c := range res[p] {
			res[p][i].LogName = strings.TrimPrefix(c.Name, p+"-")
			if s := names[res[p][i].LogName]; s != "" {
				res[p][i].LogName = s
			}
			if used[res[p][i].LogName] { // a container named as another's service
				res[p][i].LogName = c.Name
			}
			used[res[p][i].LogName] = true
		}
	}
	return res, nil
}

// addUsage fills in each running container's CPU and memory: from the
// system monitor (owner, 2026-12-13), and from docker stats, which waits
// about a second for its samples, only for containers the monitor has no
// figures for (no monitor yet, or a cgroup layout it doesn't place).
func (m *Manager) addUsage(ctx context.Context, res map[string][]Container) {
	var usage map[string]Usage
	if m.Usage != nil {
		usage = m.Usage()
	}
	missing := false
	for p := range res {
		for i := range res[p] {
			c := &res[p][i]
			if c.State != "running" {
				continue
			}
			if u, ok := usage[c.ID]; ok {
				c.CPU, c.Memory = strconv.FormatFloat(u.CPU, 'f', 1, 64)+"%", humanSize(u.Mem)
			} else {
				missing = true
			}
		}
	}
	if !missing {
		return
	}
	s, err := m.Host.Run(ctx, "docker", "stats", "--no-stream", "--no-trunc", "--format", "json")
	if err != nil {
		return
	}
	stats := map[string][2]string{}
	for _, l := range strings.Split(string(s), "\n") {
		var st struct{ ID, CPUPerc, MemUsage string }
		if json.Unmarshal([]byte(l), &st) == nil && st.ID != "" {
			mem, _, _ := strings.Cut(st.MemUsage, " / ")
			stats[st.ID[:min(12, len(st.ID))]] = [2]string{st.CPUPerc, mem}
		}
	}
	for p := range res {
		for i := range res[p] {
			c := &res[p][i]
			if st, ok := stats[c.ID]; ok && c.State == "running" && c.CPU == "" {
				c.CPU, c.Memory = st[0], st[1]
			}
		}
	}
}

// labels parses docker ps's "k=v,k=v" (values may hold commas).
func labels(s string) map[string]string {
	out := map[string]string{}
	last := ""
	for _, part := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(part, "=")
		if !ok || strings.ContainsAny(k, " ") {
			if last != "" {
				out[last] += "," + part
			}
			continue
		}
		out[k], last = v, k
	}
	return out
}

// ports keeps one entry per published port: "0.0.0.0:8082->8080/tcp,
// [::]:8082->8080/tcp" becomes "8082→8080/tcp".
func ports(s string) string {
	var out []string
	for _, p := range strings.Split(s, ", ") {
		host, ctr, ok := strings.Cut(p, "->")
		if !ok {
			continue
		}
		e := host[strings.LastIndex(host, ":")+1:] + "→" + ctr
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return strings.Join(out, ", ")
}

// composeConfig is the part of `docker compose config --format json`
// Packrat reads.
type composeConfig struct {
	Services map[string]struct {
		Volumes []struct {
			Type     string `json:"type"`
			Source   string `json:"source"`
			Target   string `json:"target"`
			ReadOnly bool   `json:"read_only"`
		} `json:"volumes"`
		Devices    []json.RawMessage  `json:"devices"`
		Image      string             `json:"image"`
		PullPolicy string             `json:"pull_policy"`
		Env        map[string]*string `json:"environment"`
		Ports      []struct {
			Published string `json:"published"`
			Target    int    `json:"target"`
		} `json:"ports"`
	} `json:"services"`
	Volumes map[string]struct {
		Name     string `json:"name"`
		External bool   `json:"external"`
	} `json:"volumes"`
}

func (s *Stack) args(rest ...string) []string {
	a := []string{"compose", "-p", s.Name}
	for _, f := range s.Files {
		a = append(a, "-f", f)
	}
	return append(a, rest...)
}

// describe adds a stack's compose text, mounts, devices and warnings.
func (m *Manager) describe(ctx context.Context, s *Stack, where func(string) (string, bool)) {
	s.Mounts, s.Devices, s.Warnings = []Mount{}, []Device{}, []string{}
	if s.oldCopy {
		s.Warnings = append(s.Warnings, "It runs from its old folder, "+s.MovedFrom+", so what it writes goes there and not to "+s.Dir+". Another tool, such as Dockge, may have started it. Update stack starts it from "+s.Dir+" again.")
	}
	if len(s.Files) > 0 {
		if b, err := m.Host.ReadHead(s.Files[0], 256<<10); err == nil {
			s.Compose, s.ComposeHash = string(b), ComposeHash(b)
		}
		if t, err := m.Host.ModTime(s.Files[0]); err == nil {
			s.ComposeChanged = &t
		}
	}
	out, err := m.Host.Run(ctx, "docker", s.args("config", "--format", "json")...)
	if err != nil {
		s.ConfigError = strings.TrimSpace(err.Error())
		return
	}
	var cfg composeConfig
	if err := json.Unmarshal(out, &cfg); err != nil {
		s.ConfigError = "reading the compose config: " + err.Error()
		return
	}
	placeConfig(&cfg, s, where)
	s.Database, s.NoBack = hasDatabase(&cfg), noBack(&cfg)
	s.StacksDir = dockgeFolder(&cfg)
	s.addVolumes(&cfg)
}

func (s *Stack) addVolumes(cfg *composeConfig) {
	for key, v := range cfg.Volumes {
		name := cmp.Or(v.Name, key)
		if !v.External && v.Name != "" && !slices.Contains(s.volumes, name) {
			s.volumes = append(s.volumes, name)
		}
		if !slices.Contains(s.refs, name) {
			s.refs = append(s.refs, name)
		}
	}
}

// nameVolumes adds the volumes of services behind a Compose profile, which
// docker compose config leaves out while the profile is off. For the checks
// before a volume is deleted.
func (m *Manager) nameVolumes(ctx context.Context, ov *Overview) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i := range ov.Stacks {
		s := &ov.Stacks[i]
		if s.refsError = s.ConfigError; s.refsError != "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var cfg composeConfig
			out, err := m.Host.Run(ctx, "docker", s.args("--profile", "*", "config", "--format", "json")...)
			if err == nil {
				err = json.Unmarshal(out, &cfg)
			}
			if err != nil {
				s.refsError = strings.TrimSpace(err.Error())
				return
			}
			s.addVolumes(&cfg)
		}()
	}
	wg.Wait()
}

// placeConfig lists a config's mounts (placed on pools), devices and the
// SnapRAID write warnings into s.
func placeConfig(cfg *composeConfig, s *Stack, where func(string) (string, bool)) {
	svcs := make([]string, 0, len(cfg.Services))
	for n := range cfg.Services {
		svcs = append(svcs, n)
	}
	sort.Strings(svcs)
	for _, n := range svcs {
		sv := cfg.Services[n]
		for _, v := range sv.Volumes {
			mt := Mount{Service: n, Kind: v.Type, Host: v.Source, Target: v.Target, ReadOnly: v.ReadOnly}
			switch v.Type {
			case "bind":
				mt.Where, mt.SnapRAID = where(v.Source)
			case "volume":
				mt.Where, mt.volume = "Docker volume", cmp.Or(cfg.Volumes[v.Source].Name, v.Source)
			default:
				continue
			}
			s.Mounts = append(s.Mounts, mt)
			if mt.SnapRAID && !mt.ReadOnly {
				s.Warnings = append(s.Warnings, n+" writes to "+mt.Host+" on a SnapRAID pool: changes there aren't protected until the next sync.")
			}
		}
		for _, raw := range sv.Devices {
			host := ""
			var str string
			if json.Unmarshal(raw, &str) == nil {
				host, _, _ = strings.Cut(str, ":")
			} else {
				var d struct {
					Source string `json:"source"`
				}
				_ = json.Unmarshal(raw, &d)
				host = d.Source
			}
			if host != "" {
				s.Devices = append(s.Devices, Device{Service: n, Host: host, GPU: strings.HasPrefix(host, "/dev/dri") || strings.HasPrefix(host, "/dev/nvidia")})
			}
		}
	}
}

const notOnPool, dockerRoot = "not on a pool", "Docker data root"

// locator says where a host path lives: a ZFS dataset, a SnapRAID pool or
// data disk, another pool, a single disk, Docker's data root, or not on a pool.
func (m *Manager) locator(ctx context.Context, dataRoot string) func(string) (string, bool) {
	type place struct {
		prefix, where string
		snapraid      bool
	}
	var ps []place
	var inv *inventory.Inventory
	if m.Inventory != nil {
		var err error
		if inv, err = m.Inventory(ctx); err != nil {
			inv = nil
		} else {
			for _, p := range inv.Pools {
				label := map[string]string{"snapraid": "SnapRAID + mergerfs", "mdadm": "mdadm", "btrfs": "Btrfs", "mergerfs": "mergerfs", "zfs": "ZFS"}[p.Engine]
				if p.Mountpoint != "" {
					ps = append(ps, place{p.Mountpoint, p.Name + " · " + label, p.Engine == "snapraid"})
				}
				for _, d := range p.Datasets {
					if strings.HasPrefix(d.Mountpoint, "/") {
						ps = append(ps, place{d.Mountpoint, d.Name + " · ZFS dataset", false})
					}
				}
				if p.Engine == "snapraid" {
					for _, mb := range p.Members {
						if strings.HasPrefix(mb.Device, "/") && mb.Role == "data" {
							ps = append(ps, place{strings.TrimSuffix(mb.Device, "/"), p.Name + " · SnapRAID data disk", true})
						}
					}
				}
			}
		}
	}
	if inv != nil {
		for _, d := range files.MountPlaces(inv) {
			if d.Kind == files.KindDisk && sys.MountDir(d.Root) {
				ps = append(ps, place{d.Root, d.Name + " · single disk", false})
			}
		}
	}
	if dataRoot != "" {
		ps = append(ps, place{dataRoot, dockerRoot, false})
	}
	return func(path string) (string, bool) {
		best := -1
		for i, p := range ps {
			if (path == p.prefix || strings.HasPrefix(path, strings.TrimSuffix(p.prefix, "/")+"/")) && (best < 0 || len(p.prefix) > len(ps[best].prefix)) {
				best = i
			}
		}
		if best < 0 {
			return notOnPool, false
		}
		return ps[best].where, ps[best].snapraid
	}
}

// Logs returns the last lines a stack's service wrote, or without a
// service the last ones of each of the stack's containers, in time order,
// each starting with its service. Allowed in read-only mode, for found
// stacks too.
func (m *Manager) Logs(ctx context.Context, stack, service string, tail int) (string, error) {
	if tail <= 0 || tail > 5000 {
		tail = 200
		if service == "" {
			tail = 100
		}
	}
	s, err := m.find(ctx, stack)
	if err != nil {
		return "", err
	}
	if service == "" {
		// (every profile: compose leaves out the containers of the others)
		out, err := m.Host.Run(ctx, "docker", s.args("--profile", "*", "logs", "--no-color", "--timestamps", "--tail", fmt.Sprint(tail))...)
		if err != nil {
			return "", err
		}
		cs, err := m.listContainers(ctx, false, false)
		if err != nil {
			return "", err
		}
		return mergeLogs(string(out), logNames(s.Name, cs[s.Name])), nil
	}
	out, err := m.Host.Run(ctx, "docker", s.args("logs", "--no-color", "--no-log-prefix", "--timestamps", "--tail", fmt.Sprint(tail), service)...)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// logNames is the service of each name docker compose logs starts a line
// with: the container's, without the project in front. Of a service with
// several containers the names stay, to tell them apart.
func logNames(project string, cs []Container) map[string]string {
	n := map[string]int{}
	for _, c := range cs {
		n[c.Service]++
	}
	names := map[string]string{}
	for _, c := range cs {
		if c.Service != "" && n[c.Service] == 1 {
			names[strings.TrimPrefix(c.Name, project+"-")] = c.Service
		}
	}
	return names
}

// mergeLogs puts the lines of docker compose logs --timestamps, which come
// container by container, in time order, with names replaced. A line
// without a time stays after the one before it.
func mergeLogs(out string, names map[string]string) string {
	type line struct {
		at         time.Time
		name, text string
	}
	var ls []line
	width := 0
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		name, text, ok := strings.Cut(l, " | ")
		if !ok {
			name, text = "", l
		}
		name = strings.TrimSpace(name)
		if s := names[name]; s != "" {
			name = s
		}
		stamp, _, _ := strings.Cut(text, " ")
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil && len(ls) > 0 {
			at = ls[len(ls)-1].at
		}
		width = max(width, len(name))
		ls = append(ls, line{at, name, text})
	}
	if out == "" {
		return ""
	}
	slices.SortStableFunc(ls, func(a, b line) int { return a.at.Compare(b.at) })
	var b strings.Builder
	for _, l := range ls {
		fmt.Fprintf(&b, "%-*s | %s\n", width, l.name, l.text)
	}
	return b.String()
}

func (m *Manager) find(ctx context.Context, name string) (*Stack, error) {
	all, err := m.stacks(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, inputErr("there is no stack %s (pkr docker lists them)", name)
}

// Request is a stack change.
type Request struct {
	// an automatic update (autoupdate.go), and when it may start at the latest
	auto  bool
	until time.Time

	Action string `json:"action"` // create, edit, env, adopt, unmanage, start, up, stop, restart, redeploy, move, delete-old, delete
	Name   string `json:"name"`
	// Dir: adopt the stack in this folder (one Packrat didn't find);
	// create: the new stack's folder, on a pool or a single disk; move:
	// where it goes.
	Dir string `json:"dir,omitempty"`
	// create (#128): the compose file (or a template's), an optional .env,
	// a new ZFS dataset or Btrfs subvolume (<pool>/<path>) for it, and a
	// template's port, Dockge's stacks folder and whether to open the port.
	Compose      string `json:"compose,omitempty"`
	Env          string `json:"env,omitempty"`
	NewDataset   string `json:"new_dataset,omitempty"`
	NewSubvolume string `json:"new_subvolume,omitempty"`
	Template     string `json:"template,omitempty"`
	Port         int    `json:"port,omitempty"`
	StacksDir    string `json:"stacks_dir,omitempty"`
	OpenPort     bool   `json:"open_port,omitempty"`
	// edit: Compose is the new text; Base the ComposeHash it was opened
	// at; Redeploy runs docker compose up -d after saving. env: the same
	// for the stack's .env, with Env as the new text and Base its
	// EnvFile.Hash.
	Base     string `json:"base,omitempty"`
	Redeploy bool   `json:"redeploy,omitempty"`
	// up: every container is made again, also those whose settings didn't
	// change.
	Recreate bool `json:"recreate,omitempty"`
	// move: Name is Dockge, and its whole stacks folder moves.
	StacksFolder bool `json:"stacks_folder,omitempty"`
	// delete: also its folder, and its Docker volumes; Confirm is its name,
	// typed.
	Folder   bool   `json:"folder,omitempty"`
	Volumes  bool   `json:"volumes,omitempty"`
	Confirm  string `json:"confirm,omitempty"`
	Revision string `json:"revision,omitempty"`
	// self is the job that plans again as it starts (Recheck): it holds the
	// stack and the folders for itself.
	self int64
}

// Plan is what a change will do.
type Plan struct {
	Action   string   `json:"action"`
	Name     string   `json:"name"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	Notes    []string `json:"notes,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	// Check: create, edit: what docker compose config made of the file.
	Check *Check `json:"check,omitempty"`
	// Diff: edit: the change ("+ line", "- line"); env: the variables
	// that change, by name only.
	Diff []string `json:"diff,omitempty"`
	// Move: move, delete-old: the folders, their size and what changes.
	Move *MovePlan `json:"move,omitempty"`
	// Delete: delete: what goes, and what could.
	Delete *DeletePlan `json:"delete,omitempty"`
	// Update: redeploy: what gets a newer image. Rollback: what it goes back to.
	Update   *UpdatePlan   `json:"update,omitempty"`
	Rollback *RollbackPlan `json:"rollback,omitempty"`
	Revision string        `json:"revision"`
	job      *jobs.DiskJob
	ops      [][]string
	sops     []stackOp  // create
	made     *unstarted // create: the stack, if it doesn't start
	content  string     // what the revision holds besides: the reviewed files' hash, the volumes' identity
	record   *config.Stacks
	// leftovers: the containers that go because their service is gone
	leftovers []string
}

// Result is what Apply did.
type Result struct {
	OK    bool     `json:"ok"`
	Plan  Plan     `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
	// Job does the rest (move, delete-old).
	Job *StackJob `json:"job,omitempty"`
}

// ErrInput is a problem with the request (400); ErrStale a plan that
// changed since it was reviewed (409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the plan changed since you reviewed it; review the new plan and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Plan works out a change. Allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	rec, err := m.Store.Stacks()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(rec.Stacks, func(s config.Stack) bool { return s.Name == q.Name })
	pl := &Plan{Action: q.Action, Name: q.Name, Commands: []string{}}
	if err := m.free(q.Name, q.self); err != nil {
		return nil, err
	}
	// A missing stack stops the entire backup, including unrelated sources.
	// Recheck at apply and when a queued delete starts (#458).
	if q.Action == "delete" || q.Action == "unmanage" {
		b, err := m.Store.Backups()
		if err != nil {
			return nil, err
		}
		var plans []string
		for _, p := range b.Restic {
			if slices.ContainsFunc(p.Stacks, func(st config.PlanStack) bool { return st.Name == q.Name }) {
				plans = append(plans, p.Name)
			}
		}
		if len(plans) > 0 {
			return nil, inputErr("remove %s from these backup plans first: %s", q.Name, strings.Join(plans, ", "))
		}
	}
	switch q.Action {
	case "move":
		if err := m.planMove(ctx, q, pl, rec); err != nil {
			return nil, err
		}
	case "delete":
		if err := m.planDelete(ctx, q, pl, rec); err != nil {
			return nil, err
		}
	case "delete-old":
		if err := m.planDeleteOld(ctx, q, pl, rec); err != nil {
			return nil, err
		}
	case "create":
		if err := m.planCreate(ctx, q, pl, rec); err != nil {
			return nil, err
		}
	case "edit":
		if err := m.planEdit(ctx, q, pl, rec); err != nil {
			return nil, err
		}
	case "env":
		if err := m.planEnv(ctx, q, pl, rec); err != nil {
			return nil, err
		}
	case "adopt":
		s, err := m.adoptable(ctx, q)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(rec.Stacks, func(r config.Stack) bool { return r.Name == s.Name }) {
			return nil, inputErr("Packrat already manages %s", s.Name)
		}
		pl.Name = s.Name
		rec.Stacks = append(slices.Clone(rec.Stacks), config.Stack{Name: s.Name, Dir: s.Dir, Files: s.Files, Adopted: m.now().UTC().Format(time.RFC3339)})
		pl.record = &rec
		pl.Pkr = "pkr stack adopt " + s.Name
		if q.Dir != "" {
			pl.Pkr = "pkr stack adopt --dir " + s.Dir
		}
		pl.Notes = append(pl.Notes, "Nothing runs: Packrat records the stack where it is ("+strings.Join(s.Files, ", ")+") and changes none of its files. Other tools that manage it keep working with it.")
		if w, _ := m.locator(ctx, "")(s.Dir); w == notOnPool {
			pl.Notes = append(pl.Notes, "It stays in "+s.Dir+", on the system disk, and works from there for as long as you like. You can move it to a pool from its page at any time.")
		}
	case "unmanage":
		if i < 0 {
			return nil, inputErr("Packrat doesn't manage %s", q.Name)
		}
		rec.Stacks = slices.Delete(slices.Clone(rec.Stacks), i, i+1)
		pl.record = &rec
		pl.Pkr = "pkr stack unmanage " + q.Name
		pl.Notes = append(pl.Notes, "Nothing runs: the stack keeps running as it is; Packrat stops managing it.")
		if i >= 0 && pl.record != nil {
			if from := m.movedFrom(q.Name); from != "" {
				pl.Notes = append(pl.Notes, "The folder it was moved from, "+from+", stays too. Packrat no longer offers to delete it.")
			}
		}
	case "redeploy":
		if err := m.planUpdate(ctx, q, pl, rec); err != nil {
			return nil, err
		}
	case "rollback":
		if err := m.planRollback(ctx, q, pl, rec); err != nil {
			return nil, err
		}
	case "start", "up", "stop", "restart":
		if i < 0 {
			return nil, inputErr("Packrat doesn't manage %s yet: adopt it first (pkr stack adopt %s)", q.Name, q.Name)
		}
		s := Stack{Name: rec.Stacks[i].Name, Files: rec.Stacks[i].Files}
		switch q.Action {
		case "start":
			pl.ops = [][]string{s.args("up", "-d")}
		case "stop":
			pl.ops = [][]string{s.args("stop")}
			pl.Notes = append(pl.Notes, "Stops the containers and keeps them, with their data; start brings them back.")
		case "restart":
			pl.ops = [][]string{s.args("restart")}
		}
		pl.Pkr = "pkr stack " + q.Action + " " + q.Name
		if q.Action == "up" { // Redeploy (owner, 2026-12-31)
			if q.Recreate {
				pl.ops = [][]string{s.args("up", "-d", "--force-recreate")}
				pl.Pkr += " --recreate"
				pl.Notes = append(pl.Notes, "Every container is stopped and made again, also those whose settings didn't change. Data in volumes and bind mounts stays.")
			} else {
				pl.ops = [][]string{s.args("up", "-d")}
				pl.Notes = append(pl.Notes, "Applies the compose file and .env as they are now: only the containers whose settings changed are made again, and stopped ones start. Data in volumes and bind mounts stays.")
			}
			if m.leftovers(ctx, pl, rec.Stacks[i], "Redeploying", func() ([]string, error) { return m.services(ctx, rec.Stacks[i]) }) {
				pl.ops[0] = append(pl.ops[0], removeOrphans)
			}
			pl.Notes = append(pl.Notes, "It doesn't look for newer images: Update stack does.")
		}
	default:
		return nil, inputErr("unknown action %q (create, edit, env, adopt, unmanage, start, up, stop, restart, redeploy, rollback, move, delete-old, delete)", q.Action)
	}
	for _, o := range pl.ops {
		pl.Commands = append(pl.Commands, "docker "+strings.Join(o, " "))
	}
	h := sha256.New()
	j, _ := json.Marshal([]any{pl.Action, pl.Name, pl.Commands, pl.Pkr, pl.content, pl.leftovers})
	h.Write(j)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
	return pl, nil
}

// adoptable finds the stack an adopt names: a found stack by name, or the
// compose file in q.Dir.
func (m *Manager) adoptable(ctx context.Context, q Request) (*Stack, error) {
	if q.Dir == "" {
		return m.find(ctx, q.Name)
	}
	dir := filepath.Clean(q.Dir)
	files := m.composeIn(dir)
	if !strings.HasPrefix(q.Dir, "/") || len(files) == 0 {
		return nil, inputErr("%s has no compose.yaml (or compose.yml, docker-compose.yaml, docker-compose.yml)", q.Dir)
	}
	name := q.Name
	if name == "" {
		name = projectName(filepath.Base(dir))
	}
	if !sys.ComposeProject(name) {
		return nil, inputErr("%q isn't a Compose project name: give one with lowercase letters, digits, - and _", name)
	}
	// A project of that name elsewhere would be taken over: compose -p
	// name would recreate its containers from this folder's file (#70).
	if found, err := m.stacks(ctx); err == nil {
		for _, s := range found {
			if s.Name == name && s.Dir != "" && filepath.Clean(s.Dir) != dir {
				return nil, inputErr("a Compose project called %s already lives in %s: give this one another name (--name)", name, s.Dir)
			}
		}
	}
	return &Stack{Name: name, Dir: dir, Files: files}, nil
}

// Apply runs the reviewed plan. Managing mode is checked by the caller
// and again by the host.
func (m *Manager) Apply(ctx context.Context, q Request, user string) (*Result, error) {
	res, err := m.apply(ctx, q, user)
	if err == nil && res.OK && res.Job == nil && slices.Contains([]string{"adopt", "create", "edit", "env", "start"}, q.Action) {
		go m.checkNew(context.WithoutCancel(ctx))
	}
	return res, err
}

func (m *Manager) apply(ctx context.Context, q Request, user string) (*Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" {
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	}
	if q.Revision != pl.Revision {
		return nil, ErrStale
	}
	if q.Action == "delete" && q.Confirm != q.Name {
		return nil, inputErr("type the stack's name, %s, to delete it", q.Name)
	}
	// with a job there is a folder to delete; without one it's gone already
	// and only forgotten
	if q.Action == "delete-old" && pl.job != nil && q.Confirm != q.Name {
		return nil, inputErr("type the stack's name, %s, to delete its old folder", q.Name)
	}
	if q.Action == "adopt" || q.Action == "create" {
		m.forgetPast(pl.Name) // another stack's of that name, long gone
	}
	res := &Result{Plan: *pl, OK: true, Log: []string{}}
	if q.Action != "create" {
		m.unstarted.Delete(pl.Name) // from here on a stack like any other
	}
	if pl.job != nil {
		if m.Jobs == nil {
			return nil, errors.New("no job runner")
		}
		if err := pl.bind(q); err != nil {
			return nil, err
		}
		pl.job.StackAuto, pl.job.Until = q.auto, q.until
		j, err := m.Jobs.SubmitDiskJob(ctx, *pl.job, user)
		if err != nil {
			return nil, err
		}
		res.Job = &StackJob{ID: j.ID, Task: j.Task, Title: j.Title}
		return res, nil
	}
	for _, o := range pl.sops { // create
		switch {
		case o.record:
			if err := m.saveRecord(pl); err != nil {
				res.OK, res.Error = false, "saving stacks.toml: "+err.Error()
				return res, nil
			}
			res.Log = append(res.Log, "~ /etc/packrat/stacks.toml")
			if pl.made != nil {
				m.unstarted.Store(pl.Name, *pl.made) // until it starts
			}
		case o.file != "":
			res.Log = append(res.Log, "~ "+o.file)
			var err error
			if o.fresh {
				err = m.Host.WriteNewFile(o.file, []byte(o.data))
			} else if o.before != nil {
				err = m.Host.ReplaceFile(o.file, []byte(o.data), o.before)
			} else {
				err = m.Host.WriteFile(o.file, []byte(o.data))
			}
			if err != nil {
				res.OK, res.Error = false, err.Error()
				return res, nil
			}
		default:
			res.Log = append(res.Log, "$ "+strings.Join(o.cmd, " "))
			if _, err := m.Host.Run(ctx, o.cmd[0], o.cmd[1:]...); err != nil {
				res.OK, res.Error = false, err.Error()
				if q.Action == "create" && slices.Contains(o.cmd, "up") {
					res.Error += ". The stack is created and managed: fix what's wrong and create it again with the same name and folder, or edit and start it from the Docker page"
				}
				return res, nil
			}
		}
	}
	if q.Action == "create" || q.Action == "edit" || q.Action == "env" {
		m.unstarted.Delete(pl.Name)
		return res, nil
	}
	for _, o := range pl.ops {
		res.Log = append(res.Log, "$ docker "+strings.Join(o, " "))
		if _, err := m.Host.Run(ctx, "docker", o...); err != nil {
			res.OK, res.Error = false, err.Error()
			return res, nil
		}
	}
	if pl.record != nil {
		if err := m.saveRecord(pl); err != nil {
			res.OK, res.Error = false, "saving stacks.toml: "+err.Error()
			return res, nil
		}
		res.Log = append(res.Log, "~ /etc/packrat/stacks.toml")
	}
	return res, nil
}

// Published is a web port a running container publishes (the reverse
// proxy's apps, and who holds ports 80 and 443).
type Published struct {
	Stack   string `json:"stack,omitempty"` // "" for a container outside Compose
	Service string `json:"service"`         // or the container's name
	Port    int    `json:"port"`
	Scheme  string `json:"scheme"`
}

// WebPorts lists the running containers' published web ports, from one
// docker ps (quick: no stats, no compose files). None without Docker.
func (m *Manager) WebPorts(ctx context.Context) []Published {
	web, _ := m.ProxyView(ctx)
	return web
}

// ProxyView is what the reverse proxy asks of Docker, from one docker ps:
// the web ports, and who holds 80 and 443 (with loopback and port ranges,
// which block Caddy's binds too).
func (m *Manager) ProxyView(ctx context.Context) (web, holders []Published) {
	out, err := m.Host.Run(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "json")
	if err != nil {
		return nil, nil
	}
	lines := strings.Split(string(out), "\n")
	// a host-networked one holding 80 or 443 shows in ss itself
	return published(lines, webPorts, m.hostListens(ctx, lines)), published(lines, proxyPorts, nil)
}

func proxyPorts(bindings string) []Web {
	var ports []Web
	for _, b := range strings.Split(bindings, ",") {
		host, ctr, ok := strings.Cut(b, "->")
		i := strings.LastIndexByte(host, ':')
		if !ok || i < 0 || !strings.HasSuffix(ctr, "/tcp") {
			continue
		}
		first, last, ranged := strings.Cut(host[i+1:], "-")
		lo, err := strconv.Atoi(first)
		if err != nil {
			continue
		}
		hi := lo
		if ranged {
			hi, err = strconv.Atoi(last)
			if err != nil {
				continue
			}
		}
		for _, port := range []int{80, 443} {
			if lo <= port && port <= hi && !slices.ContainsFunc(ports, func(w Web) bool { return w.Port == port }) {
				ports = append(ports, Web{Port: port})
			}
		}
	}
	return ports
}

// published reads docker ps's lines; host is the ports of host-networked
// containers, which docker ps doesn't show.
func published(lines []string, ports func(string) []Web, host map[string]string) []Published {
	var res []Published
	for _, l := range lines {
		var c struct{ ID, Names, State, Ports, Labels string }
		if json.Unmarshal([]byte(l), &c) != nil || c.State != "running" {
			continue
		}
		if b, ok := host[c.ID]; ok {
			c.Ports = b
		}
		lb := labels(c.Labels)
		svc := lb["com.docker.compose.service"]
		if svc == "" {
			svc = c.Names
		}
		for _, w := range ports(c.Ports) {
			res = append(res, Published{Stack: lb["com.docker.compose.project"], Service: svc, Port: w.Port, Scheme: w.Scheme})
		}
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Stack+res[i].Service < res[j].Stack+res[j].Service })
	return res
}

var ssPID = regexp.MustCompile(`pid=(\d+)`)

// hostListens finds the ports of running containers on the host's own
// network (network_mode: host): docker ps shows none for them, since no
// port is published, so they'd look portless to Apps and the reverse
// proxy. The TCP ports their processes listen on (ss), matched to the
// container by each process's cgroup, come back in docker ps's form
// ("0.0.0.0:8123->8123/tcp"), by full container ID.
func (m *Manager) hostListens(ctx context.Context, psLines []string) map[string]string {
	var ids []string
	for _, l := range psLines {
		var c struct{ ID, State, Networks string }
		if json.Unmarshal([]byte(l), &c) == nil && c.State == "running" && c.Networks == "host" && len(c.ID) >= 12 {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	out, err := m.Host.Run(ctx, "ss", "-Hltnp")
	if err != nil {
		return nil
	}
	owner := map[string]string{} // pid → container ID ("": none)
	binds := map[string][]string{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 6 {
			continue
		}
		local := f[3]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		addr, port := local[:i], local[i+1:]
		if n, err := strconv.Atoi(port); err != nil || n <= 0 {
			continue
		}
		if addr == "*" {
			addr = "0.0.0.0"
		}
		if j := strings.IndexByte(addr, '%'); j >= 0 { // 0.0.0.0%eth0
			addr = addr[:j]
		}
		for _, mm := range ssPID.FindAllStringSubmatch(l, -1) {
			pid := mm[1]
			id, seen := owner[pid]
			if !seen {
				cg, _ := m.Host.ReadFile("/proc/" + pid + "/cgroup")
				for _, cid := range ids {
					if strings.Contains(string(cg), cid) {
						id = cid
					}
				}
				owner[pid] = id
			}
			if id == "" {
				continue
			}
			b := addr + ":" + port + "->" + port + "/tcp"
			if !slices.Contains(binds[id], b) {
				binds[id] = append(binds[id], b)
			}
		}
	}
	res := map[string]string{}
	for _, id := range ids {
		sort.Strings(binds[id])
		res[id] = strings.Join(binds[id], ", ")
	}
	return res
}

// NameOf is a container's name by its full ID, "" when it's gone or Docker
// can't say.
func (m *Manager) NameOf(ctx context.Context, id string) string {
	out, err := m.Host.Run(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "json")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		var c struct{ ID, Names string }
		if json.Unmarshal([]byte(l), &c) == nil && c.ID == id {
			return strings.Split(c.Names, ",")[0]
		}
	}
	return ""
}
