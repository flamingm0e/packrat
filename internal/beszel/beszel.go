// Package beszel runs Beszel's agent (System › Monitoring › Beszel agent,
// Phase 19, owner 2026-12-26): it sends this NAS's CPU, memory, network,
// temperatures and pool space to the owner's Beszel hub. Packrat downloads
// the pinned agent, runs it without privileges, tells it which pools to
// report, and says whether it reaches the hub.
package beszel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/jobs"
	"packrat/internal/sys"
)

// Task is the job that downloads and installs the agent.
const Task = "install-beszel"

// ErrInput is a change that can't be made as asked; ErrStale a plan
// reviewed before something changed.
var (
	ErrInput = errors.New("invalid")
	ErrStale = errors.New("review it again")
)

type inputError struct{ msg string }

func (e *inputError) Error() string   { return e.msg }
func (e *inputError) Is(t error) bool { return t == ErrInput }

func inputErr(f string, a ...any) error { return &inputError{fmt.Sprintf(f, a...)} }

// Host is what the manager needs of the system.
type Host interface {
	sys.Runner
	sys.Writer
}

// Manager reads and changes the agent.
type Manager struct {
	Host      Host
	Store     *config.Store
	Jobs      *jobs.Runner
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	Managing  func() bool
	Arch      string // GOARCH

	change sync.Mutex // one change at a time: Apply, and Follow's

	mu     sync.Mutex
	ver    string
	verAt  time.Time // the program's time when ver was read
	seen   string    // Follow: the pools at the last look
	looked bool      // Follow looked before
	found  *Found    // the agent outside Packrat (found.go)
	findAt time.Time // when it was looked for
}

// Status is GET /api/v1/beszel.
type Status struct {
	// Supported: there's an agent for this architecture.
	Supported bool   `json:"supported"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	// Available is the agent this Packrat installs; UpdateAvailable: the
	// installed one is another.
	Available       string `json:"available"`
	UpdateAvailable bool   `json:"update_available"`
	// Configured: a hub is set up (beszel.toml).
	Configured bool   `json:"configured"`
	Hub        string `json:"hub,omitempty"`
	// HubLocal: the hub's address is this NAS.
	HubLocal   bool `json:"hub_local"`
	Containers bool `json:"containers"`
	Running    bool `json:"running"`
	// State: connected, connecting (just started), down, or "" (no hub).
	State string     `json:"state"`
	Since *time.Time `json:"since,omitempty"` // connected
	// Problem, while it's down: unreachable, token, key, fingerprint,
	// stopped or other; Detail says it in a sentence or two.
	Problem string    `json:"problem,omitempty"`
	Detail  string    `json:"detail,omitempty"`
	Unit    string    `json:"unit"`
	Pools   []Pool    `json:"pools"`
	Job     *jobs.Job `json:"job,omitempty"`
	// External: an agent runs on the NAS that was set up outside Packrat.
	// With a hub set up here, only one that runs beside Packrat's.
	External *Found `json:"external,omitempty"`
}

// Pool is a pool the agent reports.
type Pool struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Skipped: why it isn't reported.
	Skipped string `json:"skipped,omitempty"`
}

// Read is the agent's state. Allowed in read-only mode.
func (m *Manager) Read(ctx context.Context) (*Status, error) {
	st, _, err := m.read(ctx)
	return st, err
}

func (m *Manager) read(ctx context.Context) (*Status, *config.Beszel, error) {
	st := &Status{Supported: sys.BeszelArch(m.Arch), Available: sys.BeszelVersion, Unit: sys.BeszelUnit, Pools: []Pool{}}
	cfg, err := m.Store.Beszel()
	if err != nil {
		return nil, nil, err
	}
	if t, err := m.Host.ModTime(sys.BeszelBin); err == nil {
		st.Installed = true
		m.mu.Lock()
		if m.ver == "" || !t.Equal(m.verAt) {
			out, _ := m.Host.Run(ctx, sys.BeszelBin, "--version")
			m.ver, m.verAt = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "beszel-agent")), t
		}
		st.Version = m.ver
		m.mu.Unlock()
		st.UpdateAvailable = st.Version != "" && st.Version != sys.BeszelVersion
	}
	if ps, err := m.pools(ctx); err == nil {
		st.Pools = ps
	}
	if m.Jobs != nil {
		if act, err := m.Jobs.Store.Active(); err == nil {
			for _, j := range act {
				if j.Task == Task {
					st.Job = j
				}
			}
		}
	}
	if st.Job != nil {
		m.forget() // what it does to the other agent shows at once
	}
	st.External = m.outside(ctx)
	if cfg == nil {
		return st, nil, nil
	}
	st.Configured, st.Hub, st.HubLocal, st.Containers = true, cfg.Hub, local(cfg.Hub), cfg.Containers || m.dockerInUnit()
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", sys.BeszelUnit)
	st.Running = strings.TrimSpace(string(out)) == "active"
	if e := st.External; e != nil {
		if e.Running && !st.Running && st.Job == nil && e.Hub == cfg.Hub {
			// a take-over that stopped halfway: the other one still reports
			st.Configured, st.Hub, st.HubLocal, st.Containers = false, "", false, false
			return st, nil, nil
		}
		if !e.Running {
			st.External = nil
		}
	}
	switch {
	case !st.Installed:
		st.State, st.Problem, st.Detail = "down", "stopped", "The agent isn't installed: connect again to install it."
	case !st.Running:
		st.State, st.Problem, st.Detail = "down", "stopped", sys.BeszelUnit+" isn't running: restart it, or see its log."
	default:
		lines, _ := m.Log(ctx)
		st.State, st.Since, st.Problem, st.Detail = logState(lines, cfg.Hub)
	}
	return st, cfg, nil
}

var logTime = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d[+-]\d\d:?\d\d`)

func lineTime(l string) *time.Time {
	s := logTime.FindString(l)
	for _, f := range []string{"2006-01-02T15:04:05-07:00", "2006-01-02T15:04:05-0700"} {
		if t, err := time.Parse(f, s); err == nil {
			return &t
		}
	}
	return nil
}

// logState tells from the agent's log whether it reaches the hub: it has
// no other way to ask (its health command says only that it runs). The
// agent writes a line when it connects and when it's cut off, and one
// every 10 seconds while it tries, so a log with neither (the line about
// connecting is long gone) means it's connected.
func logState(lines []string, hub string) (state string, since *time.Time, problem, detail string) {
	errText, key := "", false
	down := false
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if strings.Contains(l, " systemd[") {
			if strings.Contains(l, ": Started ") {
				break // the run now starts here
			}
			continue
		}
		if strings.Contains(l, "WebSocket connected") {
			if !down {
				return "connected", lineTime(l), "", ""
			}
			break
		}
		switch {
		case strings.Contains(l, "invalid signature"):
			down, key = true, true
		case strings.Contains(l, "WebSocket connection failed"), strings.Contains(l, "Connection closed"):
			down = true
			if _, e, ok := strings.Cut(l, "err="); ok && errText == "" {
				errText = strings.Trim(e, `"`)
			}
		case strings.Contains(l, "Disconnected from hub"), strings.Contains(l, "Error creating WebSocket client"):
			down = true
		}
	}
	if !down {
		if n := len(lines); n > 0 && startedNow(lines) {
			return "connecting", nil, "", ""
		}
		return "connected", nil, "", ""
	}
	problem, detail = explain(errText, key, hub)
	return "down", nil, problem, detail
}

// startedNow: the log's last run began and said nothing of the hub yet.
func startedNow(lines []string) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], " systemd[") && strings.Contains(lines[i], ": Started ") {
			return true
		}
	}
	return false
}

func explain(e string, key bool, hub string) (problem, detail string) {
	at := hostOf(hub)
	const keeps = " The agent keeps trying by itself."
	switch {
	case key:
		return "key", "The hub at " + at + " doesn't match the public key given here. Copy the key again from Beszel (Add system shows it)."
	case strings.Contains(e, "status code: 401"), strings.Contains(e, "no matching fingerprints"):
		return "token", "The hub doesn't know this token. Copy it again from Beszel (Settings › Tokens & Fingerprints)."
	case strings.Contains(e, "fingerprint mismatch"):
		return "fingerprint", "The hub knows this token as another system's. In Beszel, open Settings › Tokens & Fingerprints and delete the system's fingerprint; the agent then connects by itself. Or add the NAS as a system of its own and use its token."
	case strings.Contains(e, "connection refused"):
		if local(hub) {
			return "unreachable", at + " refused the connection. Check that the hub's stack is running." + keeps
		}
		return "unreachable", at + " refused the connection. Check that the hub is running." + keeps
	case strings.Contains(e, "no such host"), strings.Contains(e, "server misbehaving"):
		return "unreachable", "The name " + at + " isn't found. Check the hub's address." + keeps
	case strings.Contains(e, "timeout"), strings.Contains(e, "no route to host"), strings.Contains(e, "network is unreachable"), strings.Contains(e, "deadline exceeded"):
		return "unreachable", at + " doesn't answer. Check that the hub is on and that its port is open." + keeps
	case strings.Contains(e, "x509"), strings.Contains(e, "certificate"), strings.Contains(e, "tls:"):
		return "other", "This NAS doesn't trust the certificate of " + at + ": " + e + "."
	case e == "", e == "EOF":
		return "unreachable", "The hub at " + at + " closed the connection." + keeps
	}
	return "other", "The hub at " + at + " can't be reached: " + e + "." + keeps
}

func hostOf(hub string) string {
	if u, err := url.Parse(hub); err == nil {
		return u.Host
	}
	return hub
}

// local: the hub's address is this NAS itself.
func local(hub string) bool {
	u, err := url.Parse(hub)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return strings.EqualFold(u.Hostname(), "localhost") || ip != nil && ip.IsLoopback()
}

// Log is the agent's last lines (Show the log).
func (m *Manager) Log(ctx context.Context) ([]string, error) {
	out, err := m.Host.Run(ctx, "journalctl", sys.BeszelLogArgs...)
	if err != nil && len(out) == 0 {
		return nil, err
	}
	s := strings.TrimSpace(string(out))
	if s == "" || strings.HasPrefix(s, "-- No entries --") {
		return []string{}, nil
	}
	return strings.Split(s, "\n"), nil
}

// pools are the pools Packrat knows that are mounted now.
func (m *Manager) pools(ctx context.Context) ([]Pool, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, err
	}
	if len(inv.Unread) > 0 {
		return nil, fmt.Errorf("some pools couldn't be read: %s", strings.Join(inv.Unread, ", "))
	}
	b, err := m.Host.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	mounted := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 4 {
			mounted[unescape(f[4])] = true
		}
	}
	out := []Pool{}
	for _, p := range inv.Pools {
		if p.Mountpoint == "" || p.Mountpoint == "/" || !mounted[p.Mountpoint] {
			continue
		}
		mounted[p.Mountpoint] = false // once, whoever else names it
		x := Pool{Name: p.Name, Path: p.Mountpoint}
		if _, ok := sys.BeszelFilesystem(p.Mountpoint, p.Name); !ok {
			x.Skipped = "Beszel's agent can't take a path with a comma, a quote or two underscores in a row"
		}
		out = append(out, x)
	}
	return out, nil
}

// unescape: mountinfo writes a space as \040.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// filesystems is EXTRA_FILESYSTEMS for these pools.
func filesystems(ps []Pool) string {
	var fs []string
	for _, p := range ps {
		if s, ok := sys.BeszelFilesystem(p.Path, p.Name); ok {
			fs = append(fs, s)
		}
	}
	return strings.Join(fs, ",")
}

// Request is a change: connect (or change the hub), take-over (of an agent
// set up outside Packrat), containers (the switch), update, restart, remove.
type Request struct {
	Action string `json:"action"`
	// connect: the hub's address, its public key and the system's token.
	// The key and token are never shown; left out, the saved ones stay, for
	// the same hub.
	Hub   string `json:"hub,omitempty"`
	Key   string `json:"key,omitempty"`
	Token string `json:"token,omitempty"`
	// Containers: connect (left out: as it is, off at first), take-over
	// (left out: off) and containers.
	Containers *bool  `json:"containers,omitempty"`
	Revision   string `json:"revision,omitempty"`
}

// Plan is a planned change.
type Plan struct {
	Action   string   `json:"action"`
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	// Warning: containers on.
	Warning  string `json:"warning,omitempty"`
	Revision string `json:"revision"`
	Pkr      string `json:"pkr"`
	steps    []jobs.Step
	job      bool
	do       func(ctx context.Context) error
}

// Result is a change made: the job installing the agent, or the state.
type Result struct {
	Job    *jobs.Job `json:"job,omitempty"`
	Status *Status   `json:"status,omitempty"`
}

// ContainersWarning is what the switch means (design).
const ContainersWarning = "With this on, whoever controls the agent can control this NAS through Docker."

// unit is a step that can take a while, in a unit of its own; quick one
// the job runs itself, without waiting for its next look at the unit.
func unit(label string, cmd ...string) jobs.Step {
	return jobs.Step{Kind: "unit", Label: label, Cmd: cmd}
}

func quick(label string, cmd ...string) jobs.Step {
	return jobs.Step{Kind: "run", Label: label, Cmd: cmd}
}

// downloadSteps download the agent, check it and put it in place.
func (m *Manager) downloadSteps(ctx context.Context) []jobs.Step {
	s := []jobs.Step{}
	if _, err := m.Host.Run(ctx, "tar", "--version"); sys.IsNotInstalled(err) {
		s = append(s, unit("install tar (to unpack the agent)", sys.TarInstallCmd...)) // a minimal AlmaLinux has none
	}
	return append(s,
		quick("make the agent's folder", sys.BeszelDirCmd...),
		unit("download the Beszel agent "+sys.BeszelVersion+" from GitHub", sys.BeszelFetch(m.Arch)...),
		jobs.Step{Kind: "file", Label: "write the release's checksum", Dir: sys.BeszelSumFile, New: sys.BeszelSum(m.Arch)},
		quick("check the download against it", "sha256sum", "-c", "--strict", sys.BeszelSumFile),
		quick("unpack it", sys.BeszelUnpackCmd...),
		quick("make it a program", "chmod", "0755", sys.BeszelNew),
		quick("put it in place", "mv", "-f", sys.BeszelNew, sys.BeszelBin),
		quick("remove the download", "rm", "-f", sys.BeszelSumFile, sys.BeszelDownload),
	)
}

// serviceSteps write the service and start it. fp is the fingerprint to give
// it ("": it has one, or makes its own); stop goes just before the start.
func (m *Manager) serviceSteps(containers bool, fp string, stop ...jobs.Step) []jobs.Step {
	s := []jobs.Step{}
	if fp != "" {
		s = append(s, quick("make the folder systemd keeps private state in", sys.BeszelPrivateCmd...), quick("make the agent's own", sys.BeszelStateCmd...),
			jobs.Step{Kind: "file", Label: "write the NAS's fingerprint", Dir: sys.BeszelFingerprint, New: fp})
	}
	s = append(s,
		jobs.Step{Kind: "file", Label: "write the service", Dir: sys.BeszelUnitFile, New: sys.BeszelUnitText(containers)},
		quick("read the service", "systemctl", "daemon-reload"))
	return append(append(s, stop...),
		quick("start the agent at boot", "systemctl", "enable", sys.BeszelUnit),
		quick("start the agent", "systemctl", "restart", sys.BeszelUnit),
	)
}

// fingerprint is what an agent run by root (Beszel's container) calls this
// system: a hash of the board's UUID, which only root may read. The hub
// ties a token to it, so a NAS that reported from a container keeps its
// system and history only if Packrat's agent, which isn't root, is given
// the same one. "" when it has one already, or the board has no UUID of
// its own (the agent then makes the same one either way).
func (m *Manager) fingerprint() string {
	if _, err := m.Host.ModTime(sys.BeszelFingerprint); err == nil {
		return ""
	}
	b, err := m.Host.ReadFile("/sys/class/dmi/id/product_uuid")
	id := strings.ToLower(strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0]))
	if err != nil || id == "" || id == "03000200-0400-0500-0006-000700080009" {
		return ""
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:24])
}

func (m *Manager) runSteps(ctx context.Context, steps []jobs.Step) error {
	for _, s := range steps {
		if s.Kind == "file" {
			if err := m.Host.WriteFile(s.Dir, []byte(s.New)); err != nil {
				return fmt.Errorf("%s: %w", s.Label, err)
			}
			continue
		}
		if out, err := m.Host.Run(ctx, s.Cmd[0], s.Cmd[1:]...); err != nil {
			return fmt.Errorf("%s: %w %s", s.Label, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// PlanChange plans a change. It changes nothing.
func (m *Manager) PlanChange(ctx context.Context, q Request) (*Plan, error) {
	m.forget() // a plan is of what is there now
	st, cfg, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	if st.Job != nil {
		return nil, inputErr("job %d (%s) is installing the agent: wait for it", st.Job.ID, st.Job.Title)
	}
	if q.Action != "connect" && q.Action != "take-over" && cfg == nil && !(q.Action == "remove" && st.Installed) {
		return nil, inputErr("the NAS isn't connected to a Beszel hub")
	}
	pl := &Plan{Action: q.Action, Commands: []string{}, Notes: []string{}}
	switch q.Action {
	case "connect":
		err = m.planConnect(ctx, pl, q, st, cfg)
	case "take-over":
		err = m.planTakeOver(ctx, pl, q, st)
	case "containers":
		if q.Containers == nil {
			return nil, inputErr("say whether to show containers in Beszel")
		}
		if on := *q.Containers; on == cfg.Containers && on == m.dockerInUnit() {
			return nil, inputErr("containers are %s in Beszel already", map[bool]string{true: "shown", false: "not shown"}[on])
		}
		if !st.Installed {
			return nil, inputErr("the agent isn't installed: connect again")
		}
		if err := m.docker(*q.Containers); err != nil {
			return nil, err
		}
		n := *cfg
		n.Containers = *q.Containers
		pl.steps = m.serviceSteps(n.Containers, m.fingerprint())
		m.containersNote(pl, n.Containers)
		pl.Commands = append(pl.Commands, fmt.Sprintf("~ /etc/packrat/beszel.toml\n  containers = %t", n.Containers))
		pl.Pkr = "pkr beszel containers " + map[bool]string{true: "on", false: "off"}[n.Containers]
		pl.do = func(context.Context) error { return m.Store.SaveBeszel(&n) }
	case "update":
		if !st.Installed || !st.UpdateAvailable {
			return nil, inputErr("agent %s is the one this Packrat installs: there's nothing to update", st.Version)
		}
		pl.steps, pl.job = append(m.downloadSteps(ctx), m.serviceSteps(cfg.Containers, m.fingerprint())...), true
		pl.Notes = append(pl.Notes, "Runs as a job. The agent is off for a few seconds.")
		pl.Pkr = "pkr beszel update"
	case "restart":
		if !st.Installed {
			return nil, inputErr("the agent isn't installed: connect again")
		}
		pl.steps = []jobs.Step{quick("read the service", "systemctl", "daemon-reload"), quick("restart the agent", "systemctl", "restart", sys.BeszelUnit)}
		pl.Notes = append(pl.Notes, "The agent connects again to "+hostOf(st.Hub)+" within a few seconds.")
		pl.Pkr = "pkr beszel restart"
	case "remove":
		if _, err := m.Host.ModTime(sys.BeszelUnitFile); err == nil {
			pl.steps = append(pl.steps, quick("stop the agent", "systemctl", "disable", "--now", sys.BeszelUnit), quick("remove the service", "rm", "-f", sys.BeszelUnitFile), quick("read the services", "systemctl", "daemon-reload"))
		}
		for _, c := range sys.BeszelRemoveCmds {
			pl.steps = append(pl.steps, quick("remove "+c[len(c)-1], c...))
		}
		pl.Commands = append(pl.Commands, "- /etc/packrat/beszel.toml")
		pl.do = func(context.Context) error { return m.Store.SaveBeszel(nil) }
		pl.Notes = append(pl.Notes, "Stops the agent and removes it, with the hub's key and the token. The system and its history stay in Beszel, shown as down: delete it there if you're done with it.")
		pl.Pkr = "pkr beszel remove"
	default:
		return nil, inputErr("action: connect, take-over, containers, update, restart or remove")
	}
	if err != nil {
		return nil, err
	}
	for _, s := range pl.steps {
		pl.Commands = append(pl.Commands, s.Text())
	}
	sum := sha256.Sum256([]byte(q.Action + "\n" + strings.Join(pl.Commands, "\n")))
	pl.Revision = hex.EncodeToString(sum[:8])
	return pl, nil
}

// dockerInUnit: the service gives the agent Docker's socket, whatever the
// setting says: a change that failed halfway must not look done (#401).
func (m *Manager) dockerInUnit() bool {
	b, err := m.Host.ReadFile(sys.BeszelUnitFile)
	return err == nil && strings.Contains(string(b), "\nSupplementaryGroups=docker\n")
}

// docker: showing containers needs Docker's group, or the service wouldn't
// start.
func (m *Manager) docker(on bool) error {
	if !on {
		return nil
	}
	b, err := m.Host.ReadFile("/etc/group")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(string(b), "docker:") && !strings.Contains(string(b), "\ndocker:") {
		return inputErr("Docker isn't installed on this NAS, so there are no containers to show")
	}
	return nil
}

func (m *Manager) containersNote(pl *Plan, on bool) {
	if on {
		pl.Warning = ContainersWarning
	}
}

func (m *Manager) planConnect(ctx context.Context, pl *Plan, q Request, st *Status, cfg *config.Beszel) error {
	if !st.Supported {
		return inputErr("there's no Beszel agent release for this system's architecture (%s)", m.Arch)
	}
	n := config.Beszel{Hub: strings.TrimRight(strings.TrimSpace(q.Hub), "/")}
	if n.Hub != "" && !strings.Contains(n.Hub, "://") {
		n.Hub = "http://" + n.Hub // localhost:8090
	}
	if !sys.BeszelHub(n.Hub) {
		return inputErr("the hub's address is like http://localhost:8090, or https://beszel.example.com")
	}
	key, token := strings.TrimSpace(q.Key), strings.TrimSpace(q.Token)
	if f := strings.Fields(key); len(f) > 2 {
		key = f[0] + " " + f[1] // a key's comment
	}
	if cfg != nil && cfg.Hub == n.Hub && (key == "" || token == "") {
		b, err := m.Host.ReadFile(sys.BeszelEnvFile)
		if err != nil {
			return inputErr("the saved key and token can't be read: give them again")
		}
		was := sys.ParseBeszelEnv(string(b))
		if key == "" {
			key = was.Key
		}
		if token == "" {
			token = was.Token
		}
	}
	if !sys.BeszelKey(key) {
		return inputErr("the public key is the one Beszel shows when you add a system: it starts with ssh-ed25519")
	}
	if !sys.BeszelToken(token) {
		return inputErr("the token is the one Beszel shows when you add a system (letters, digits and dashes)")
	}
	if e := st.External; e != nil && e.Running {
		if token == e.token {
			return inputErr("%s reports with this token already, set up outside Packrat. Take it over instead (pkr beszel take-over), or stop it yourself", e.Unit)
		}
		pl.Notes = append(pl.Notes, e.Unit+" keeps reporting outside Packrat too, with its own token: the NAS is in Beszel twice until you stop it.")
	}
	if cfg != nil {
		n.Containers = cfg.Containers
	}
	if q.Containers != nil {
		n.Containers = *q.Containers
	}
	if err := m.docker(n.Containers); err != nil {
		return err
	}
	ps, err := m.pools(ctx)
	if err != nil {
		pl.Notes = append(pl.Notes, "Packrat can't read the pools right now ("+err.Error()+"): the agent gets them once it can.")
	}
	set := sys.BeszelSettings{Hub: n.Hub, Key: key, Token: token, Filesystems: filesystems(ps)}
	pl.Commands = append(pl.Commands, "+ "+sys.BeszelEnvFile+" (root only)\n  HUB_URL="+n.Hub+"\n  KEY="+key+"\n  TOKEN=…\n  EXTRA_FILESYSTEMS="+set.Filesystems,
		fmt.Sprintf("+ /etc/packrat/beszel.toml\n  hub = \"%s\"\n  containers = %t", n.Hub, n.Containers))
	if !st.Installed || st.UpdateAvailable {
		pl.steps, pl.job = m.downloadSteps(ctx), true
	}
	pl.steps = append(pl.steps, m.serviceSteps(n.Containers, m.fingerprint())...)
	pl.Notes = append(pl.Notes, "The agent connects out to the hub, so no port is opened. It runs as a user of its own, not root, and its token is kept root-only in "+sys.SecretsDir+". Newer agents come with Packrat's updates.")
	if cfg == nil {
		pl.Notes = append(pl.Notes, "If the agent already runs in a container on this NAS, stop it first: with both, the NAS reports twice. With the same token, the NAS keeps its system and history in Beszel.")
	} else if cfg.Hub != n.Hub {
		pl.Notes = append(pl.Notes, "The NAS stops reporting to "+hostOf(cfg.Hub)+".")
	}
	m.containersNote(pl, n.Containers)
	pl.Pkr = "pkr beszel connect --hub " + n.Hub
	if n.Containers {
		pl.Pkr += " --containers"
	}
	pl.do = func(context.Context) error {
		if err := m.Host.WriteFile(sys.BeszelEnvFile, []byte(sys.BeszelEnv(set))); err != nil {
			return err
		}
		return m.Store.SaveBeszel(&n)
	}
	return nil
}

// Apply makes a reviewed change (managing mode).
func (m *Manager) Apply(ctx context.Context, q Request, user string) (*Result, error) {
	m.change.Lock()
	defer m.change.Unlock()
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != pl.Revision {
		return nil, fmt.Errorf("the Beszel agent changed since you reviewed this plan: %w", ErrStale)
	}
	ctx = context.WithoutCancel(ctx)
	defer m.forget()
	if pl.job && m.Jobs == nil {
		return nil, inputErr("jobs aren't available")
	}
	if q.Action == "remove" || q.Action == "containers" { // the settings go last, so it can be tried again
		if err := m.runSteps(ctx, pl.steps); err != nil {
			return nil, err
		}
		pl.steps = nil
	}
	if pl.do != nil {
		if err := pl.do(ctx); err != nil {
			return nil, err
		}
	}
	if pl.job {
		title := map[string]string{"connect": "Set up the Beszel agent", "take-over": "Take over the Beszel agent", "update": "Update the Beszel agent to " + sys.BeszelVersion}[q.Action]
		j, err := m.Jobs.SubmitDiskJob(ctx, jobs.DiskJob{Task: Task, Title: title, Disks: []string{"beszel agent"}, Steps: pl.steps}, user)
		if err != nil {
			return nil, err
		}
		return &Result{Job: j}, nil
	}
	if err := m.runSteps(ctx, pl.steps); err != nil {
		return nil, err
	}
	st, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	return &Result{Status: st}, nil
}

// Watch keeps the agent's pools as Packrat's are.
func (m *Manager) Watch(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		m.Follow(ctx) //nolint:errcheck // tried again at the next look
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Follow gives the agent the pools there are now: it reads them only when
// it starts, so a pool made, imported, unlocked or removed later needs its
// list changed and the agent restarted. A change counts once two looks in
// a row see it. At the first look soon after the NAS started, the agent
// may have started before its pools were mounted, so it's restarted once
// whatever its list says.
func (m *Manager) Follow(ctx context.Context) error {
	if m.Managing != nil && !m.Managing() {
		return nil
	}
	m.change.Lock()
	defer m.change.Unlock()
	st, cfg, err := m.read(ctx)
	if err != nil || cfg == nil || !st.Installed || st.Job != nil {
		return err
	}
	ps, err := m.pools(ctx)
	if err != nil {
		return err
	}
	now := filesystems(ps)
	m.mu.Lock()
	settled, first := m.looked && m.seen == now, !m.looked
	m.seen, m.looked = now, true
	m.mu.Unlock()
	b, err := m.Host.ReadFile(sys.BeszelEnvFile)
	if err != nil {
		return err
	}
	s := sys.ParseBeszelEnv(string(b))
	switch {
	case s.Filesystems != now && settled:
		s.Filesystems = now
		if err := m.Host.WriteFile(sys.BeszelEnvFile, []byte(sys.BeszelEnv(s))); err != nil {
			return err
		}
	case first && m.uptime() < 10*time.Minute:
	default:
		return nil
	}
	_, err = m.Host.Run(ctx, "systemctl", "try-restart", sys.BeszelUnit)
	return err
}

// uptime is how long the system has run (unknown: long).
func (m *Manager) uptime() time.Duration {
	b, err := m.Host.ReadFile("/proc/uptime")
	if f := strings.Fields(string(b)); err == nil && len(f) > 0 {
		if s, err := strconv.ParseFloat(f[0], 64); err == nil {
			return time.Duration(s * float64(time.Second))
		}
	}
	return 24 * time.Hour
}
