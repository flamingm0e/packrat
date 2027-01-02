// Package remotes manages rclone remotes (#115, owner 2026-12-06:
// Storage › Remotes). Packrat keeps them in its own root-only config,
// /etc/packrat/secrets/rclone.conf, and writes that file itself:
// secrets never go on a command line, and they are never shown again
// (passwords obscured the way rclone expects, sensitive values masked).
package remotes

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Host is what the manager needs: run rclone, read and write its config.
type Host interface {
	sys.Runner
	sys.InputRunner
	sys.Writer
}

// Manager reads and changes the remotes.
type Manager struct {
	Host Host
	Now  func() time.Time
	// UsedBy says what uses a remote (jobs, backups, mounts). An error:
	// it couldn't all be read, so the remote isn't removed (#312).
	UsedBy func(name string) ([]string, error)
	// SharesOn lists the shares in a folder or below it: a mounted
	// remote they use isn't unmounted (#311).
	SharesOn func(dir string) ([]string, error)

	mu        sync.Mutex
	cfgMu     sync.Mutex // one change to rclone.conf at a time (#308)
	providers []Provider
	checks    map[string]Check
}

// Remote is one remote as Packrat shows it: no secrets.
type Remote struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Detail is a short, non-secret description (bucket, host, account …).
	Detail string            `json:"detail,omitempty"`
	Fields map[string]string `json:"fields"` // non-secret options; secret ones as "••••"
	Check  *Check            `json:"check,omitempty"`
	UsedBy []string          `json:"used_by"`
}

// Check is the last test of a remote.
type Check struct {
	OK      bool      `json:"ok"`
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

// Provider is an rclone backend and its options (rclone config providers).
type Provider struct {
	Name        string   `json:"Name"`
	Description string   `json:"Description"`
	Options     []Option `json:"Options"`
	Hide        bool     `json:"Hide"`
}

// Option is one setting of a backend.
type Option struct {
	Name       string `json:"Name"`
	Help       string `json:"Help"`
	Provider   string `json:"Provider"` // s3: the providers it applies to ("AWS,Ceph", "!AWS")
	Required   bool   `json:"Required"`
	IsPassword bool   `json:"IsPassword"` // stored obscured, never shown
	Sensitive  bool   `json:"Sensitive"`  // rclone keeps it out of logs
	Advanced   bool   `json:"Advanced"`
	Hide       int    `json:"Hide"`
	Examples   []struct {
		Value string `json:"Value"`
		Help  string `json:"Help"`
	} `json:"Examples"`
}

var (
	ErrInput  = errors.New("invalid request")
	ErrExists = errors.New("a remote with that name exists")
	// ErrStale: a mount's plan changed since it was reviewed (409)
	ErrStale = errors.New("the plan changed since you reviewed it; review the new plan and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// Providers lists rclone's backends (read once).
func (m *Manager) Providers(ctx context.Context) ([]Provider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.providers != nil {
		return m.providers, nil
	}
	out, err := m.Host.Run(ctx, "rclone", "config", "providers")
	if err != nil {
		if sys.IsNotInstalled(err) {
			return nil, inputErr("rclone isn't installed: install it under System › Storage tools (pkr system tools install rclone)")
		}
		return nil, err
	}
	var ps []Provider
	if err := json.Unmarshal(out, &ps); err != nil {
		return nil, fmt.Errorf("reading rclone's backends: %w", err)
	}
	m.providers = ps
	return ps, nil
}

func (m *Manager) provider(ctx context.Context, typ string) (*Provider, error) {
	ps, err := m.Providers(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ps {
		if ps[i].Name == typ {
			return &ps[i], nil
		}
	}
	return nil, inputErr("rclone has no backend %q", typ)
}

// Section is one [remote] of an rclone config, in file order.
type Section struct {
	Name   string
	Fields [][2]string
}

func (s Section) get(k string) string {
	for _, f := range s.Fields {
		if f[0] == k {
			return f[1]
		}
	}
	return ""
}

// Encrypted reports an rclone config encrypted with a config password.
func Encrypted(content string) bool {
	return strings.Contains(content, "RCLONE_ENCRYPT_V0:") || strings.HasPrefix(strings.TrimSpace(content), "# Encrypted rclone configuration File")
}

// Parse reads an rclone config (INI: [name] then key = value lines).
func Parse(content string) ([]Section, error) {
	var out []Section
	sc := bufio.NewScanner(strings.NewReader(content))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		switch {
		case l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, ";"):
		case strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]"):
			out = append(out, Section{Name: strings.TrimSpace(l[1 : len(l)-1])})
		default:
			k, v, ok := strings.Cut(l, "=")
			if !ok || len(out) == 0 {
				return nil, fmt.Errorf("line %q isn't key = value inside a [remote]", l)
			}
			out[len(out)-1].Fields = append(out[len(out)-1].Fields, [2]string{strings.TrimSpace(k), strings.TrimSpace(v)})
		}
	}
	return out, sc.Err()
}

func render(secs []Section) string {
	var b strings.Builder
	for i, s := range secs {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "[%s]\n", s.Name)
		for _, f := range s.Fields {
			fmt.Fprintf(&b, "%s = %s\n", f[0], f[1])
		}
	}
	return b.String()
}

func (m *Manager) read() ([]Section, error) {
	b, err := m.Host.ReadFile(sys.RcloneConfig)
	if err != nil {
		if sys.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return Parse(string(b))
}

// secretNames are option names that hold secrets on any backend.
var secretNames = map[string]bool{"token": true, "pass": true, "password": true, "password2": true, "key": true, "secret_access_key": true,
	"session_token": true, "client_secret": true, "key_pem": true, "key_file_pass": true, "account_key": true, "sas_url": true,
	"service_account_credentials": true, "api_key": true, "bearer_token": true, "app_key": true, "secret": true}

// shownNames are options rclone calls sensitive (to keep out of logs) that
// say which account or server a remote is, and give no access.
var shownNames = map[string]bool{"access_key_id": true, "account": true, "account_id": true, "app_id": true, "apple_id": true, "client_id": true,
	"cloud_name": true, "compartment": true, "domain": true, "drive_id": true, "email": true, "host": true, "impersonate": true, "impersonate_admin": true,
	"namenode": true, "namespace": true, "plex_username": true, "project_number": true, "public_key": true, "root_folder_id": true, "service_principal_name": true,
	"spn": true, "team_drive": true, "tenant": true, "tenant_domain": true, "tenant_id": true, "url": true, "user": true, "user_id": true, "user_project": true,
	"username": true, "workspace_id": true, "workstation": true}

// secretKeys are the options of typ never to show: rclone's password
// options, the names above, and what rclone calls sensitive unless it only
// names an account or a server.
func (m *Manager) secretKeys(ctx context.Context, typ string) map[string]bool {
	out := map[string]bool{}
	for k := range secretNames {
		out[k] = true
	}
	if p, err := m.provider(ctx, typ); err == nil {
		for _, o := range p.Options {
			if o.IsPassword || o.Sensitive && !shownNames[o.Name] {
				out[o.Name] = true
			}
		}
	}
	return out
}

// List returns the remotes, without secrets.
func (m *Manager) List(ctx context.Context) ([]Remote, error) {
	secs, err := m.read()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	checks := m.checks
	m.mu.Unlock()
	mounted := map[string]string{}
	for _, mt := range m.Mounts(ctx) {
		mounted[mt.Remote] = mt.At
	}
	out := []Remote{}
	for _, s := range secs {
		typ := s.get("type")
		r := Remote{Name: s.Name, Type: typ, Fields: map[string]string{}, UsedBy: []string{}}
		sec := m.secretKeys(ctx, typ)
		for _, f := range s.Fields {
			if f[0] == "type" {
				continue
			}
			if sec[f[0]] {
				r.Fields[f[0]] = "••••"
			} else {
				r.Fields[f[0]] = f[1]
			}
		}
		for _, k := range []string{"host", "bucket", "provider", "endpoint", "remote", "user", "url", "scope"} {
			if v := r.Fields[k]; v != "" && v != "••••" {
				r.Detail = strings.TrimSpace(r.Detail + " " + k + ": " + v)
				break
			}
		}
		if c, ok := checks[s.Name]; ok {
			r.Check = &c
		}
		if at := mounted[s.Name]; at != "" {
			r.UsedBy = append(r.UsedBy, "mounted at "+at)
		}
		r.UsedBy = append(r.UsedBy, builtOn(secs, s.Name)...)
		if m.UsedBy != nil {
			used, err := m.UsedBy(s.Name)
			r.UsedBy = append(r.UsedBy, used...)
			if err != nil {
				r.UsedBy = append(r.UsedBy, "(not all checked: "+err.Error()+")")
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// AddRequest is POST /api/v1/remotes/add: a new remote of an rclone type
// with its options (secret ones in plain; Packrat obscures what rclone
// expects obscured, and never shows them again).
type AddRequest struct {
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	Options map[string]string `json:"options"`
}

// Add writes a new remote into Packrat's rclone config.
func (m *Manager) Add(ctx context.Context, q AddRequest) error {
	if !sys.RcloneRemoteName(q.Name) {
		return inputErr("a remote name is letters, digits, '.', '_' and '-' (%q)", q.Name)
	}
	p, err := m.provider(ctx, q.Type)
	if err != nil {
		return err
	}
	secs, err := m.read()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(secs, func(s Section) bool { return s.Name == q.Name }) {
		return fmt.Errorf("%w: %s", ErrExists, q.Name)
	}
	known := map[string]Option{}
	for _, o := range p.Options {
		known[o.Name] = o
	}
	sec := Section{Name: q.Name, Fields: [][2]string{{"type", q.Type}}}
	keys := make([]string, 0, len(q.Options))
	for k := range q.Options {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v := q.Options[k]
		o, ok := known[k]
		if !ok {
			return inputErr("%s has no option %q", q.Type, k)
		}
		if v == "" || strings.ContainsAny(v, "\n\r") {
			if strings.ContainsAny(v, "\n\r") {
				return inputErr("%s can't hold a line break", k)
			}
			continue
		}
		if o.IsPassword {
			out, err := m.Host.RunInput(ctx, []byte(v), "rclone", "obscure", "-")
			if err != nil {
				return fmt.Errorf("obscuring %s: %w", k, err)
			}
			v = strings.TrimSpace(string(out))
		}
		sec.Fields = append(sec.Fields, [2]string{k, v})
	}
	for _, o := range p.Options {
		if o.Required && !o.Advanced && o.Hide == 0 && optionFor(o, q.Options["provider"]) && q.Options[o.Name] == "" && len(o.Examples) == 0 {
			return inputErr("%s needs %s", q.Type, o.Name)
		}
	}
	// onto the file as it is now, not as it was before the options were
	// worked out: a remote imported or removed meanwhile stays so (#308)
	m.cfgMu.Lock()
	defer m.cfgMu.Unlock()
	if secs, err = m.read(); err != nil {
		return err
	}
	if slices.ContainsFunc(secs, func(s Section) bool { return s.Name == q.Name }) {
		return fmt.Errorf("%w: %s", ErrExists, q.Name)
	}
	return m.Host.WriteFile(sys.RcloneConfig, []byte(render(append(secs, sec))))
}

// optionFor reports whether an S3-style option applies to provider.
func optionFor(o Option, provider string) bool {
	if o.Provider == "" || provider == "" {
		return true
	}
	if neg, ok := strings.CutPrefix(o.Provider, "!"); ok {
		return !slices.Contains(strings.Split(neg, ","), provider)
	}
	return slices.Contains(strings.Split(o.Provider, ","), provider)
}

// ImportPreview is what an rclone.conf would add.
type ImportPreview struct {
	Remotes []ImportRemote `json:"remotes"`
}

// ImportRemote is one remote found in an imported file.
type ImportRemote struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Exists bool   `json:"exists"` // a remote of that name is here already: kept as it is
}

// PreviewImport reads an rclone.conf without saving anything.
func (m *Manager) PreviewImport(content string) (*ImportPreview, []Section, error) {
	if Encrypted(content) {
		return nil, nil, inputErr("this rclone.conf is encrypted with a config password. Remove the password first (rclone config encryption remove, on the machine it came from), then import it; Packrat keeps the remotes in a root-only file instead")
	}
	secs, err := Parse(content)
	if err != nil {
		return nil, nil, inputErr("%s", err.Error())
	}
	have, err := m.read()
	if err != nil {
		return nil, nil, err
	}
	pv := &ImportPreview{Remotes: []ImportRemote{}}
	seen := map[string]bool{}
	for _, s := range secs {
		if !sys.RcloneRemoteName(s.Name) || s.get("type") == "" {
			return nil, nil, inputErr("[%s] isn't a remote Packrat can keep (a name of letters, digits, '.', '_', '-' and a type)", s.Name)
		}
		// rclone itself would read one of them; which can't be told (#309)
		if seen[s.Name] {
			return nil, nil, inputErr("[%s] is in the file twice: keep one, then import it", s.Name)
		}
		seen[s.Name] = true
		pv.Remotes = append(pv.Remotes, ImportRemote{Name: s.Name, Type: s.get("type"), Exists: slices.ContainsFunc(have, func(h Section) bool { return h.Name == s.Name })})
	}
	return pv, secs, nil
}

// Import adds the picked remotes of an rclone.conf (all when pick is
// empty). Remotes already here are kept as they are. It returns the
// names added.
func (m *Manager) Import(content string, pick []string) ([]string, error) {
	m.cfgMu.Lock()
	defer m.cfgMu.Unlock()
	pv, secs, err := m.PreviewImport(content)
	if err != nil {
		return nil, err
	}
	have, err := m.read()
	if err != nil {
		return nil, err
	}
	var added []string
	for i, s := range secs {
		if pv.Remotes[i].Exists || (len(pick) > 0 && !slices.Contains(pick, s.Name)) {
			continue
		}
		have = append(have, s)
		added = append(added, s.Name)
	}
	if len(added) == 0 {
		return nil, inputErr("nothing to import: every remote in the file is here already, or none was picked")
	}
	return added, m.Host.WriteFile(sys.RcloneConfig, []byte(render(have)))
}

// Remove deletes a remote that nothing uses.
func (m *Manager) Remove(name string) error {
	m.cfgMu.Lock()
	defer m.cfgMu.Unlock()
	secs, err := m.read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(secs, func(s Section) bool { return s.Name == name })
	if i < 0 {
		return inputErr("no remote %q", name)
	}
	var used []string
	for _, mt := range m.Mounts(context.Background()) {
		if mt.Remote == name {
			used = append(used, "its mount at "+mt.At)
		}
	}
	used = append(used, builtOn(secs, name)...)
	if m.UsedBy != nil {
		more, err := m.UsedBy(name)
		if err != nil {
			return fmt.Errorf("checking what uses %s: %w; nothing was removed", name, err)
		}
		used = append(used, more...)
	}
	if len(used) > 0 {
		return inputErr("%s is used by %s: change those first", name, strings.Join(used, ", "))
	}
	// every section of that name: a file imported before #309 may hold two
	return m.Host.WriteFile(sys.RcloneConfig, []byte(render(slices.DeleteFunc(secs, func(s Section) bool { return s.Name == name }))))
}

// Test lists a remote's top folders, and remembers the result.
func (m *Manager) Test(ctx context.Context, name string) (Check, error) {
	if !sys.RcloneRemoteName(name) {
		return Check{}, inputErr("no remote %q", name)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	out, err := m.Host.Run(ctx, "rclone", "lsd", name+":", "--config", sys.RcloneConfig, "--max-depth", "1", "--contimeout", "15s", "--timeout", "30s", "--retries", "1", "--low-level-retries", "1")
	c := Check{OK: err == nil, At: m.now().UTC()}
	if err == nil {
		n := 0
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if strings.TrimSpace(l) != "" {
				n++
			}
		}
		c.Message = fmt.Sprintf("OK · %d folders at the top", n)
	} else {
		c.Message = lastLine(string(out), err)
	}
	m.mu.Lock()
	if m.checks == nil {
		m.checks = map[string]Check{}
	}
	m.checks[name] = c
	m.mu.Unlock()
	return c, nil
}

var (
	reLogPrefix = regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d (CRITICAL|ERROR|NOTICE|INFO) ?: ?`)
	reNewFs     = regexp.MustCompile(`^Failed to create file system for "[^"]*": (NewFs: )?`)
)

// lastLine is rclone's reason, without its log prefix: "couldn't connect
// SSH: …", "failed to authorize account: …".
func lastLine(out string, err error) string {
	var ee *sys.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		out = ee.Stderr
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			l = reNewFs.ReplaceAllString(reLogPrefix.ReplaceAllString(l, ""), "")
			return l
		}
	}
	return err.Error()
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:6])
}
