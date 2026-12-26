package beszel

// An agent set up outside Packrat (owner, 2026-12-26): a service whose
// program is beszel-agent, as Beszel's install script makes it. Packrat
// finds it and shows which hub it reports to. Take it over… runs
// Packrat's own agent in its place with the same hub, key, token and
// fingerprint, so the NAS stays the same system in Beszel. Made like the
// take-over of a Newt (internal/pangolin/found.go).

import (
	"context"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/jobs"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Found is an agent that runs outside Packrat.
type Found struct {
	Unit    string `json:"unit"`
	Program string `json:"program"`
	Running bool   `json:"running"`
	Enabled bool   `json:"enabled"`
	Hub     string `json:"hub,omitempty"`
	// State, while it runs and calls the hub: connected, connecting or
	// down, from its log.
	State string `json:"state,omitempty"`
	// Docker: it can reach Docker's socket (root, or in Docker's group).
	Docker bool `json:"docker"`
	// TakeOver: Packrat can run the agent itself in its place; WhyNot says
	// why not.
	TakeOver bool   `json:"take_over"`
	WhyNot   string `json:"why_not,omitempty"`
	// Extra: its other settings, which Packrat's agent doesn't use.
	Extra []string `json:"extra"`

	key, token, fingerprint string
}

// findFor is how long a look at the services is kept (the panel reads often).
const findFor = 15 * time.Second

// outside is the agent set up outside Packrat, a running one first.
func (m *Manager) outside(ctx context.Context) *Found {
	m.mu.Lock()
	if !m.findAt.IsZero() && tz.Now().Sub(m.findAt) < findFor {
		defer m.mu.Unlock()
		return m.found
	}
	m.mu.Unlock()
	out, _ := m.Host.Run(ctx, "systemctl", sys.ServicesArgs...)
	var list []*Found
	for _, u := range sys.ParseShow(string(out)) {
		if f := m.readFound(u); f != nil {
			list = append(list, f)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Running && !list[j].Running })
	var f *Found
	if len(list) > 0 {
		f = list[0]
		if f.Running && f.Hub != "" && sys.OtherBeszelUnit(f.Unit) {
			if log, err := m.Host.Run(ctx, "journalctl", sys.BeszelLogFor(f.Unit)...); err == nil {
				f.State, _, _, _ = logState(strings.Split(strings.TrimSpace(string(log)), "\n"), f.Hub)
			}
		}
	}
	m.mu.Lock()
	m.found, m.findAt = f, tz.Now()
	m.mu.Unlock()
	return f
}

// forget drops the last look (after a change).
func (m *Manager) forget() {
	m.mu.Lock()
	m.findAt = time.Time{}
	m.mu.Unlock()
}

// ownKeys: the agent's settings that Packrat's agent is given too, or that
// are only about where it listens and keeps its state.
var ownKeys = []string{"HUB_URL", "KEY", "KEY_FILE", "TOKEN", "TOKEN_FILE", "PORT", "LISTEN", "DATA_DIR", "DISABLE_SSH", "PACKAGE_UPDATES_INTERVAL"}

// readFound makes a Found of a service whose program is Beszel's agent.
func (m *Manager) readFound(u map[string]string) *Found {
	if u["Id"] == sys.BeszelUnit {
		return nil
	}
	var prog string
	var argv []string
	for _, x := range sys.ExecArgv.FindAllStringSubmatch(u["ExecStart"], -1) {
		if path.Base(x[1]) == "beszel-agent" {
			prog, argv = x[1], strings.Fields(x[2])
			break
		}
	}
	if prog == "" || len(argv) > 1 && !strings.HasPrefix(argv[1], "-") { // "beszel-agent update" is its updater
		return nil
	}
	f := &Found{Unit: u["Id"], Program: prog, Running: slices.Contains([]string{"active", "activating", "reloading"}, u["ActiveState"]),
		Enabled: strings.HasPrefix(u["UnitFileState"], "enabled"), Extra: []string{}}
	env := map[string]string{}
	for _, kv := range sys.EnvWords(u["Environment"]) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	for _, x := range sys.EnvFileArg.FindAllStringSubmatch(u["EnvironmentFiles"], -1) {
		if b, err := m.Host.ReadFile(x[1]); err == nil {
			for k, v := range sys.ParseEnvFile(string(b)) {
				env[k] = v
			}
		}
	}
	// the agent reads BESZEL_AGENT_KEY before KEY
	for k, v := range env {
		if s, ok := strings.CutPrefix(k, "BESZEL_AGENT_"); ok {
			delete(env, k)
			env[s] = v
		}
	}
	// its flags count before its environment
	for i := 1; i < len(argv); i++ {
		a := strings.TrimLeft(argv[i], "-")
		if a == argv[i] {
			continue
		}
		k, v, ok := strings.Cut(a, "=")
		if !ok && i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
			v, i = argv[i+1], i+1
		}
		switch k {
		case "key", "k":
			if sys.Unquote(v) == "ssh-ed25519" && i+1 < len(argv) { // systemd shows arguments without quotes
				v, i = v+" "+argv[i+1], i+1
			}
			env["KEY"] = sys.Unquote(v)
			if strings.HasPrefix(env["KEY"], "/") { // or the file it's in
				env["KEY"], env["KEY_FILE"] = "", env["KEY"]
			}
		case "token", "t":
			env["TOKEN"] = sys.Unquote(v)
		case "url", "u":
			env["HUB_URL"] = sys.Unquote(v)
		case "listen", "l":
		default:
			f.Extra = append(f.Extra, "--"+k)
		}
	}
	value := func(k string) string {
		if env[k] == "" && strings.HasPrefix(env[k+"_FILE"], "/") {
			b, _ := m.Host.ReadFile(env[k+"_FILE"])
			return strings.TrimSpace(string(b))
		}
		return strings.TrimSpace(env[k])
	}
	f.Hub, f.key, f.token = strings.TrimRight(value("HUB_URL"), "/"), value("KEY"), value("TOKEN")
	if w := strings.Fields(f.key); len(w) > 2 && !strings.Contains(f.key, "\n") {
		f.key = w[0] + " " + w[1] // a key's comment
	}
	for k := range env {
		// systemd's own, or how Packrat sets its agent's up
		if !slices.Contains(ownKeys, k) && k != "DOCKER_HOST" {
			f.Extra = append(f.Extra, k)
		}
	}
	sort.Strings(f.Extra)
	home, docker := m.user(u["User"])
	if d, set := env["DOCKER_HOST"]; docker && (!set || d != "") {
		f.Docker = true
	}
	for _, d := range []string{env["DATA_DIR"], "/var/lib/beszel-agent", home + "/.config/beszel"} {
		if !strings.HasPrefix(d, "/") {
			continue
		}
		b, err := m.Host.ReadFile(path.Join(d, "fingerprint"))
		if s := strings.TrimSpace(string(b)); err == nil && sys.BeszelFingerprintText(s) {
			f.fingerprint = s
			break
		}
	}
	switch {
	case f.Hub == "" || f.token == "":
		f.WhyNot = "the hub calls it, and Packrat's agent calls the hub. Copy the system's token from Beszel (Settings › Tokens & Fingerprints), stop " + f.Unit + ", then connect here"
	case !sys.BeszelHub(f.Hub) || !sys.BeszelToken(f.token) || !sys.BeszelKey(f.key):
		f.Hub = map[bool]string{true: f.Hub}[sys.BeszelHub(f.Hub)]
		f.WhyNot = "Packrat can't read the hub's address, its key and the token from it"
	case !sys.OtherBeszelUnit(f.Unit):
		f.WhyNot = "Packrat stops only a service named for Beszel: stop " + f.Unit + " yourself, then connect here"
	case !sys.BeszelArch(m.Arch):
		f.WhyNot = "there's no Beszel agent release for this system's architecture"
	}
	f.TakeOver = f.WhyNot == ""
	return f
}

// user is a service user's home folder, and whether it can use Docker.
func (m *Manager) user(name string) (home string, docker bool) {
	if name == "" || name == "root" {
		_, err := m.Host.ModTime("/var/run/docker.sock")
		return "/root", err == nil
	}
	b, _ := m.Host.ReadFile("/etc/passwd")
	for _, l := range strings.Split(string(b), "\n") {
		if p := strings.Split(l, ":"); len(p) > 5 && p[0] == name {
			home = p[5]
		}
	}
	b, _ = m.Host.ReadFile("/etc/group")
	for _, l := range strings.Split(string(b), "\n") {
		if p := strings.Split(l, ":"); len(p) > 3 && p[0] == "docker" && slices.Contains(strings.Split(p[3], ","), name) {
			docker = true
		}
	}
	return home, docker
}

// planTakeOver runs Packrat's agent in place of one set up outside it, as
// the same system in Beszel. The other service is stopped once Packrat's is
// ready to start; its files stay, to go back.
func (m *Manager) planTakeOver(ctx context.Context, pl *Plan, q Request, st *Status) error {
	e := st.External
	if e == nil {
		return inputErr("no Beszel agent set up outside Packrat runs on this NAS")
	}
	if !e.TakeOver {
		return inputErr("Packrat can't take %s over: %s", e.Unit, e.WhyNot)
	}
	n := config.Beszel{Hub: e.Hub, Containers: q.Containers != nil && *q.Containers}
	if err := m.docker(n.Containers); err != nil {
		return err
	}
	ps, err := m.pools(ctx)
	if err != nil {
		pl.Notes = append(pl.Notes, "Packrat can't read the pools right now ("+err.Error()+"): the agent gets them once it can.")
	}
	set := sys.BeszelSettings{Hub: e.Hub, Key: e.key, Token: e.token, Filesystems: filesystems(ps)}
	pl.Commands = append(pl.Commands, "+ "+sys.BeszelEnvFile+" (root only), from "+e.Unit+"\n  HUB_URL="+e.Hub+"\n  KEY="+e.key+"\n  TOKEN=…\n  EXTRA_FILESYSTEMS="+set.Filesystems,
		"+ /etc/packrat/beszel.toml\n  hub = \""+n.Hub+"\"\n  containers = "+map[bool]string{true: "true", false: "false"}[n.Containers])
	if !st.Installed || st.UpdateAvailable {
		pl.steps, pl.job = m.downloadSteps(ctx), true
		pl.Notes = append(pl.Notes, "Runs as a job: "+e.Unit+" keeps reporting while Packrat downloads its own agent.")
	}
	stop := []jobs.Step{}
	timer := sys.BeszelUpdateTimer(e.Unit)
	if _, err := m.Host.ModTime("/etc/systemd/system/" + timer); err == nil {
		stop = append(stop, quick("turn its automatic updates off", "systemctl", "disable", "--now", timer),
			quick("clear a failed update, if there's one", sys.ClearFailed(strings.TrimSuffix(timer, ".timer")+".service")...))
	}
	stop = append(stop, quick("stop "+e.Unit+" and turn it off at boot", "systemctl", "disable", "--now", e.Unit))
	// one that didn't end cleanly would show as a failed service in Beszel
	stop = append(stop, quick("clear its failed state, if it's left with one", sys.ClearFailed(e.Unit)...))
	fp := e.fingerprint
	if fp == "" {
		fp = m.fingerprint()
		pl.Notes = append(pl.Notes, e.Unit+" has no saved fingerprint Packrat can read. If the hub then takes this NAS for another system, delete the system's fingerprint in Beszel (Settings › Tokens & Fingerprints), and the agent connects.")
	}
	pl.steps = append(pl.steps, m.serviceSteps(n.Containers, fp, stop...)...)
	pl.Notes = append(pl.Notes, "Packrat runs the agent itself from now on, as "+sys.BeszelUnit+": a user of its own with no privileges, updated with Packrat. It has the same hub, key, token and fingerprint, so the NAS keeps its system and its history in Beszel. It's away for a few seconds.",
		"Your pools are reported under their names in Packrat. Disk health isn't sent: Packrat looks after it.",
		e.Unit+", "+e.Program+" and its settings stay where they are. To go back: remove the agent here, then systemctl enable --now "+e.Unit+".")
	if e.Docker && !n.Containers {
		pl.Notes = append(pl.Notes, e.Unit+" can use Docker. Packrat's agent can't, so Beszel stops showing containers. Turn on Show containers in Beszel if you want them.")
	}
	if len(e.Extra) > 0 {
		pl.Notes = append(pl.Notes, "Packrat's agent doesn't use these settings of "+e.Unit+": "+strings.Join(e.Extra, ", ")+".")
	}
	m.containersNote(pl, n.Containers)
	pl.Pkr = "pkr beszel take-over"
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
