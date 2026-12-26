package pangolin

// A Newt set up outside Packrat (owner, 2026-12-16): a service whose
// program is newt, made by hand before Packrat ran the site. Packrat
// finds it, reads the site's endpoint and Newt ID from it, and shows the
// site through it; the API key works on it as it is. Take it over…
// moves the site to packrat-newt.service with the same values.

import (
	"context"
	"encoding/json"
	"path"
	"sort"
	"strings"
	"time"

	"packrat/internal/sys"
)

// Found is a Newt that runs outside Packrat.
type Found struct {
	Unit    string `json:"unit"`
	Program string `json:"program"`
	Running bool   `json:"running"`
	Enabled bool   `json:"enabled"`
	// Endpoint and NewtID: the site it is, as Newt reads its settings
	// (the environment first, then its flags, then its config.json).
	Endpoint string `json:"endpoint,omitempty"`
	NewtID   string `json:"newt_id,omitempty"`
	// From: where the settings were read (an env file, the unit's
	// command line, Newt's config.json).
	From []string `json:"from"`
	// TakeOver: Packrat can run this site itself in its place; WhyNot
	// says why not.
	TakeOver bool   `json:"take_over"`
	WhyNot   string `json:"why_not,omitempty"`
	// Extra: its other settings, which Packrat's Newt doesn't use.
	Extra []string `json:"extra"`
	// Missing: pangolin.toml names this service and it's gone.
	Missing bool `json:"missing,omitempty"`
	// Version: what Newt logged at its start, when the log still has it.
	Version string `json:"version,omitempty"`

	secret string
}

// findFor is how long a scan of the services is kept (the panel reads often).
const findFor = 15 * time.Second

// found lists the Newts outside Packrat, running ones first.
func (m *Manager) found(ctx context.Context) []Found {
	m.mu.Lock()
	if m.foundAt != (time.Time{}) && m.now().Sub(m.foundAt) < findFor {
		f := m.foundList
		m.mu.Unlock()
		return f
	}
	m.mu.Unlock()
	out, _ := m.Host.Run(ctx, "systemctl", sys.ServicesArgs...)
	var list []Found
	for _, u := range sys.ParseShow(string(out)) {
		if f, ok := m.read(u); ok {
			list = append(list, f)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Running != list[j].Running {
			return list[i].Running
		}
		return list[i].Unit < list[j].Unit
	})
	m.mu.Lock()
	m.foundList, m.foundAt = list, m.now()
	m.mu.Unlock()
	return list
}

// forget drops the scan (after a change).
func (m *Manager) forget() {
	m.mu.Lock()
	m.foundAt = time.Time{}
	m.mu.Unlock()
}

// newtKeys: Newt's settings Packrat's Newt is given (the site), or sets
// itself.
var newtKeys = map[string]bool{"PANGOLIN_ENDPOINT": true, "NEWT_ID": true, "NEWT_SECRET": true, "CONFIG_FILE": true, "HEALTH_FILE": true, "DISABLE_SSH": true}

// read makes a Found of a service whose program is newt.
func (m *Manager) read(u map[string]string) (Found, bool) {
	if u["Id"] == sys.NewtUnit {
		return Found{}, false
	}
	var prog string
	var argv []string
	for _, x := range sys.ExecArgv.FindAllStringSubmatch(u["ExecStart"], -1) {
		if path.Base(x[1]) == "newt" {
			prog, argv = x[1], strings.Fields(x[2])
			break
		}
	}
	if prog == "" {
		return Found{}, false
	}
	f := Found{Unit: u["Id"], Program: prog, Running: u["ActiveState"] == "active" || u["ActiveState"] == "activating" || u["ActiveState"] == "reloading",
		Enabled: strings.HasPrefix(u["UnitFileState"], "enabled"), From: []string{}, Extra: []string{}}
	env := map[string]string{}
	for _, kv := range sys.EnvWords(u["Environment"]) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	if len(env) > 0 {
		f.From = append(f.From, f.Unit+" (Environment=)")
	}
	for _, x := range sys.EnvFileArg.FindAllStringSubmatch(u["EnvironmentFiles"], -1) {
		b, err := m.Host.ReadFile(x[1])
		if err != nil {
			continue
		}
		f.From = append(f.From, x[1])
		for k, v := range sys.ParseEnvFile(string(b)) {
			env[k] = v
		}
	}
	// Newt reads its environment first; a flag counts only where that's empty
	flags := map[string]string{}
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
		case "id", "secret", "endpoint":
			flags[k] = sys.Unquote(v)
		default:
			f.Extra = append(f.Extra, "--"+k)
		}
	}
	if len(flags) > 0 {
		f.From = append(f.From, f.Unit+" (its command line)")
	}
	pick := func(key, flag string) string {
		if v := env[key]; v != "" {
			return v
		}
		return flags[flag]
	}
	endpoint, id, secret := pick("PANGOLIN_ENDPOINT", "endpoint"), pick("NEWT_ID", "id"), pick("NEWT_SECRET", "secret")
	// what's still missing comes from the config.json Newt saves
	cfgFile := env["CONFIG_FILE"]
	if cfgFile == "" && (u["User"] == "" || u["User"] == "root") {
		cfgFile = "/root/.config/newt-client/config.json"
	}
	if cfgFile != "" {
		if b, err := m.Host.ReadFile(cfgFile); err == nil {
			var c struct {
				ID, Secret, Endpoint, TLSClientCert string
			}
			if json.Unmarshal(b, &c) == nil {
				if endpoint == "" || id == "" || secret == "" {
					f.From = append(f.From, cfgFile)
				}
				if endpoint == "" {
					endpoint = c.Endpoint
				}
				if id == "" {
					id = c.ID
				}
				if secret == "" {
					secret = c.Secret
				}
				if c.TLSClientCert != "" {
					f.Extra = append(f.Extra, "a client certificate (tlsClientCert)")
				}
			}
		}
	}
	for k := range env {
		if !newtKeys[k] {
			f.Extra = append(f.Extra, k)
		}
	}
	sort.Strings(f.Extra)
	f.Endpoint, f.NewtID, f.secret = strings.TrimRight(endpoint, "/"), id, secret
	switch {
	case !sys.PangolinEndpoint(f.Endpoint, false) || !sys.PangolinValue(f.NewtID):
		f.WhyNot = "Packrat can't read the site's endpoint and Newt ID from it"
	case !sys.PangolinValue(f.secret):
		f.WhyNot = "Packrat can't read the site's secret from it"
	case !sys.OtherNewtUnit(f.Unit):
		f.WhyNot = "Packrat stops only a service named for Newt or Pangolin: stop " + f.Unit + " yourself, then connect here"
	case !sys.NewtArch(m.Arch):
		f.WhyNot = "there's no Newt release for this system's architecture"
	default:
		for _, e := range f.Extra {
			if strings.HasPrefix(e, "a client certificate") {
				f.WhyNot = "it uses a client certificate, which Packrat's Newt isn't given"
			}
		}
	}
	f.TakeOver = f.WhyNot == ""
	return f, true
}

// logState is the tunnel as an outside Newt's log tells it (it writes no
// health file unless told to): the last of "established" or "restored"
// (up) and "lost" or "Failed to connect" (down). A quiet log while it
// runs is up.
func logState(lines []string) (up bool, since *time.Time, version string) {
	up = true
	decided := false
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if version == "" {
			if _, v, ok := strings.Cut(l, "INFO: "); ok {
				if j := strings.Index(v, "Newt version "); j >= 0 {
					version = strings.TrimSpace(v[j+len("Newt version "):])
				}
			}
		}
		if decided {
			continue
		}
		switch {
		case strings.Contains(l, "Tunnel connection to server established") || strings.Contains(l, "Connection to server restored"):
			decided = true
			if t, err := time.Parse(time.RFC3339, strings.Fields(l)[0]); err == nil {
				since = &t
			}
		case strings.Contains(l, "Connection to server lost") || strings.Contains(l, "Failed to connect:"):
			up, decided = false, true
		}
	}
	return up, since, version
}
