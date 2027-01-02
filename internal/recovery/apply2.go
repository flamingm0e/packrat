package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/restic"
	"packrat/internal/sys"
)

// ---- What is held until it's turned on -----------------------------------------

// Held files, by name in /etc/packrat/held.
const (
	heldSettings = "settings.json"
	heldDDNS     = "ddns.json"
	heldWG       = "wireguard.json"
	heldPangolin = "pangolin.json"
	heldPKI      = "caddy-pki"
)

// heldSecret is remote access that is turned off: its record, and what else
// today's setup asks for.
type heldAccess struct {
	DDNS      *config.DDNS      `json:"ddns,omitempty"`
	WireGuard *config.WireGuard `json:"wireguard,omitempty"`
	Pangolin  *config.Pangolin  `json:"pangolin,omitempty"`
	// Secret: the DNS token, WireGuard's private key or Newt's secret.
	Secret string `json:"secret,omitempty"`
	APIKey string `json:"api_key,omitempty"`
}

func (m *Manager) held(name string) string {
	return filepath.Join(m.Store.Dir, filepath.Base(sys.HeldDir), name)
}

// hold keeps something root only until it's resumed or turned on.
func (j *job) hold(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writePrivate(j.m.held(name), b)
}

func writePrivate(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(p+"~", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+"~", p)
}

// off notes remote access brought back turned off.
func (j *job) off(o ...config.HeldAccess) error {
	return j.m.Store.UpdateRestored(func(r *config.Restored) error {
		for _, x := range o {
			if !slices.Contains(r.Off, x) {
				r.Off = append(r.Off, x)
			}
		}
		return nil
	})
}

// ---- Maintenance ---------------------------------------------------------------

func switchedOff(ts []config.Schedule) (out []config.Schedule, on []string) {
	for _, t := range ts {
		if t.Enabled {
			on = append(on, t.Task)
		}
		t.Enabled = false
		out = append(out, t)
	}
	return out, on
}

func (j *job) pauseMaintenance(names []string) error {
	old, err := j.b.Store.Maintenance()
	if err != nil {
		return err
	}
	now, err := j.m.Store.Maintenance()
	if err != nil {
		return err
	}
	var paused []config.PausedJob
	added := false
	for _, n := range names {
		rec, ok := j.b.record(n)
		if !ok || slices.ContainsFunc(now.Pools, func(p config.PoolMaintenance) bool { return p.ID == rec.ID }) {
			continue
		}
		t := old.PoolTasks(rec.ID, rec.Engine)
		var on []string
		if t.Tasks, on = switchedOff(t.Tasks); len(on) > 0 && rec.Maintenance != "off" {
			paused = append(paused, config.PausedJob{Kind: "maintenance", Name: rec.ID, Tasks: on})
		}
		now.Pools = append(now.Pools, t)
		added = true
	}
	if len(paused) > 0 {
		if err := j.pause(paused...); err != nil {
			return err
		}
	}
	if !added {
		return nil
	}
	// saved also when nothing was on: without a record of its own, a pool
	// has the default schedules, which are
	return j.m.Store.SaveMaintenance(now)
}

// ---- Stacks ----------------------------------------------------------------------

func (j *job) stacks(ctx context.Context) (string, error) {
	old, err := j.b.Store.Stacks()
	if err != nil {
		return "", err
	}
	names := j.want(GroupStacks, "stack")
	var put []config.Stack
	var listed []string
	var paused []config.PausedJob
	var errs []error
	for _, s := range old.Stacks {
		if !slices.Contains(names, s.Name) {
			continue
		}
		if i := slices.IndexFunc(j.b.Machine.Stacks, func(m restic.MachineStack) bool { return m.Name == s.Name }); i >= 0 {
			if err := j.stackFiles(j.b.Machine.Stacks[i]); err != nil {
				// once listed it counts as here, and the next run would skip
				// what is missing (#400)
				errs = append(errs, fmt.Errorf("%s: not listed yet, a file is missing: %w", s.Name, err))
				continue
			}
		}
		if s.AutoUpdate {
			paused = append(paused, config.PausedJob{Kind: "stack-updates", Name: s.Name})
			s.AutoUpdate = false
		}
		s.MovedFrom = ""
		put, listed = append(put, s), append(listed, s.Name)
	}
	if err := j.pause(paused...); err != nil {
		return "", errors.Join(append(errs, err)...)
	}
	if len(put) > 0 {
		if err := j.m.Store.PutStacks(put, nil); err != nil {
			return "", errors.Join(append(errs, err)...)
		}
		j.log("~ /etc/packrat/stacks.toml   (%s, not started)", strings.Join(listed, ", "))
	}
	return done(len(put), len(names), "listed, not started", "listed, not started"), errors.Join(errs...)
}

func (j *job) stackFiles(s restic.MachineStack) error {
	var errs []error
	for n, p := range s.Files {
		if _, err := j.m.Host.ModTime(p); err == nil {
			continue // it's here
		}
		if !sys.StageFile("stacks/" + s.Name + "/" + n) {
			errs = append(errs, fmt.Errorf("%q isn't a name of a stack's file", n))
			continue
		}
		b, err := os.ReadFile(j.b.Stage("stacks/" + s.Name + "/" + n))
		if err == nil {
			err = j.m.Host.RestoreStackFile(p, b)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		j.log("~ %s", p)
	}
	return errors.Join(errs...)
}

// ---- Notifications, disk tests, updates, looks --------------------------------------

// ownFiles are Packrat's own settings, taken as they were.
var ownFiles = map[string]string{"Notifications": "notifications.toml", "Apps": "apps.toml", "Drive bays": "enclosure.toml", "Spin-down": "spindown.toml"}

func (j *job) notify(ctx context.Context) (string, error) {
	var errs []error
	n := 0
	for _, name := range j.want(GroupNotify, "file") {
		f := ownFiles[name]
		b, err := os.ReadFile(j.b.Path("/etc/packrat/" + f))
		if err == nil {
			err = writePrivate(filepath.Join(j.m.Store.Dir, f), b)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		n++
		j.log("~ /etc/packrat/%s", f)
	}
	if err := j.copyIn(sys.SecretsDir + "/release-feed.token"); err != nil {
		errs = append(errs, err)
	}
	if len(j.want(GroupNotify, "smart")) > 0 {
		if err := j.pauseSMART(); err != nil {
			errs = append(errs, err)
		} else {
			n++
		}
	}
	if len(j.want(GroupNotify, "updates")) > 0 {
		if err := j.pauseUpdates(); err != nil {
			errs = append(errs, err)
		} else {
			n++
		}
	}
	if len(j.want(GroupNotify, "look")) > 0 {
		if err := j.look(); err != nil {
			errs = append(errs, err)
		} else {
			n++
		}
	}
	return done(n, n, "restored", "restored"), errors.Join(errs...)
}

func (j *job) pauseSMART() error {
	old, err := j.b.Store.Maintenance()
	if err != nil {
		return err
	}
	now, err := j.m.Store.Maintenance()
	if err != nil {
		return err
	}
	var on []string
	now.SMART = old.SMART
	if now.SMART.Short.Enabled {
		on = append(on, "short")
	}
	if now.SMART.Long.Enabled {
		on = append(on, "long")
	}
	now.SMART.Short.Enabled, now.SMART.Long.Enabled = false, false
	if err := j.pause(config.PausedJob{Kind: "smart", Name: "smart", Tasks: on}); err != nil {
		return err
	}
	if err := j.m.Store.SaveMaintenance(now); err != nil {
		return err
	}
	return j.m.Store.UpdateRestored(func(r *config.Restored) error { r.DiskTests = true; return nil })
}

func (j *job) pauseUpdates() error {
	u, err := j.b.Store.Updates()
	if err != nil {
		return err
	}
	var on []string
	if u.Security() {
		on = append(on, "security")
	}
	if u.AutoPackrat {
		on = append(on, "packrat")
	}
	no := false
	u.AutoSecurity, u.AutoPackrat = &no, false
	if err := j.pause(config.PausedJob{Kind: "updates", Name: "updates", Tasks: on}); err != nil {
		return err
	}
	return j.m.Store.SaveUpdates(u)
}

func (j *job) look() error {
	old, err := j.b.Store.Settings()
	if err != nil {
		return err
	}
	now, err := j.m.Store.Settings()
	if err != nil {
		return err
	}
	if now.Appearance == (config.Appearance{}) && old.Appearance != now.Appearance {
		if err := j.m.Store.SetAppearance(old.Appearance.Theme, old.Appearance.Fonts); err != nil {
			return err
		}
	}
	files, err := missing(j.b, j.h.root(), lookDirs...)
	if err != nil {
		return err
	}
	for _, f := range files {
		b, err := os.ReadFile(j.b.Path(f))
		if err != nil {
			return err
		}
		to := filepath.Join(j.h.root(), f)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(to, b, 0o644); err != nil {
			return err
		}
	}
	if len(files) > 0 {
		j.log("~ %s", count(len(files), "desktop file or picture", "desktop files and pictures"))
	}
	return nil
}

// ---- Remote access -------------------------------------------------------------

func (j *job) secret(p string) (string, error) {
	b, err := os.ReadFile(j.b.Path(p))
	return strings.TrimSpace(string(b)), err
}

// value reads KEY=value (or "Key = value") from a file's text.
func value(text, key string) string {
	for _, l := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(l, "="); ok && strings.TrimSpace(k) == key {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

func (j *job) remote(ctx context.Context) (string, error) {
	var errs []error
	n := 0
	keep := func(kind, name, file string, h heldAccess, err error) {
		if err == nil {
			err = j.hold(file, h)
		}
		if err == nil {
			err = j.off(config.HeldAccess{Kind: kind, Name: name})
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			return
		}
		n++
		j.log("%s: kept, turned off", name)
	}
	for _, name := range j.want(GroupRemote, "ddns") {
		d, err := j.b.Store.DDNS()
		tok := ""
		if err == nil {
			tok, err = j.secret(sys.SecretsDir + "/ddns.token")
		}
		keep("ddns", name, heldDDNS, heldAccess{DDNS: d, Secret: tok}, err)
	}
	for _, name := range j.want(GroupRemote, "wireguard") {
		w, err := j.b.Store.WireGuard()
		conf := ""
		if err == nil {
			conf, err = j.secret(sys.WireGuardConf)
		}
		key := value(conf, "PrivateKey")
		if err == nil && key == "" {
			err = errors.New("the backup has no private key for it: set WireGuard up again")
		}
		keep("wireguard", name, heldWG, heldAccess{WireGuard: w, Secret: key}, err)
	}
	for _, name := range j.want(GroupRemote, "pangolin") {
		p, err := j.b.Store.Pangolin()
		env, api := "", ""
		if err == nil {
			env, err = j.secret(sys.NewtEnvFile)
			api, _ = j.secret(sys.PangolinKeyFile)
		}
		keep("pangolin", name, heldPangolin, heldAccess{Pangolin: p, Secret: value(env, "NEWT_SECRET"), APIKey: api}, err)
	}
	if names := j.want(GroupRemote, "wg-connection"); len(names) > 0 {
		k, err := j.connections(names)
		n += k
		errs = append(errs, err)
	}
	for _, name := range j.want(GroupRemote, "proxy") {
		if err := j.proxy(name); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		n++
	}
	return done(n, n, "restored, turned off", "restored, turned off"), errors.Join(errs...)
}

func (j *job) connections(names []string) (int, error) {
	old, err := j.b.Store.WGConnections()
	if err != nil {
		return 0, err
	}
	now, err := j.m.Store.WGConnections()
	if err != nil {
		return 0, err
	}
	var errs []error
	n := 0
	for _, c := range old {
		if !slices.Contains(names, c.Name) {
			continue
		}
		if err := j.copyIn(sys.WireGuardDir + "/" + c.Interface + ".conf"); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.Name, err))
			continue
		}
		on := c.Enabled
		c.Enabled, c.Kept = false, true
		now = append(now, c)
		n++
		if on {
			errs = append(errs, j.off(config.HeldAccess{Kind: "wg-connection", Name: c.Name}))
		}
	}
	return n, errors.Join(append(errs, j.m.Store.SaveWGConnections(now))...)
}

func (j *job) proxy(name string) error {
	p, err := j.b.Store.Proxy()
	if err != nil {
		return err
	}
	if err := j.copyIn(sys.ProxyDNSToken, sys.ACMEAccountKey, sys.SigninSecret, sys.SigninCookie, sys.SigninKey); err != nil {
		return err
	}
	// Caddy's authority waits until Caddy (and its user) is installed
	files, err := missing(j.b, j.m.held("no such folder"), sys.CaddyPKI)
	if err != nil {
		return err
	}
	for _, f := range files {
		b, err := os.ReadFile(j.b.Path(f))
		if err != nil {
			return err
		}
		if err := writePrivate(j.m.held(heldPKI+strings.TrimPrefix(f, sys.CaddyPKI)), b); err != nil {
			return err
		}
	}
	on := p.On
	p.On = false
	if err := j.m.Store.SaveProxy(p); err != nil {
		return err
	}
	j.log("~ /etc/packrat/proxy.toml   (%s, turned off)", count(len(p.Routes), "name", "names"))
	if !on {
		return nil
	}
	return j.off(config.HeldAccess{Kind: "proxy", Name: name})
}

// ---- Admin logins ----------------------------------------------------------------

func (j *job) admin(ctx context.Context) (string, error) {
	old, err := j.b.Store.Users()
	if err != nil {
		return "", err
	}
	names := j.want(GroupAdmin, "admin")
	for _, u := range old {
		if !slices.Contains(names, u.Name) {
			continue
		}
		if err := j.m.Store.SaveUser(u); err != nil {
			return "", err
		}
	}
	if len(names) > 0 {
		j.log("~ /etc/packrat/users.toml   (%s)", strings.Join(names, ", "))
	}
	return done(len(names), len(names), "restored", "restored"), nil
}
