// Package computers is the restic server other computers back up to
// (Phase 24, part 2): rclone serve restic, over HTTPS, with a login and a
// dataset of its own for each computer. It only takes backups in: a
// computer can't delete any, not even its own, and can't see another's.
// Its backups are encrypted before they come here, so Packrat can't read
// them: it counts them, by the files restic keeps.
package computers

import (
	"context"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // htpasswd's {SHA}, over a random password
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/copies"
	"packrat/internal/firewall"
	"packrat/internal/platform"
	"packrat/internal/steps"
	"packrat/internal/sys"
	"packrat/internal/tlscert"
	"packrat/internal/tz"
)

// What a new server and a new computer get unless asked otherwise.
const (
	DefaultPort    = 8210
	DefaultDataset = "computers"
	DefaultOverdue = 3
	// Full: a computer's space is almost full from this part of it on.
	Full = 0.9
)

// KV remembers which certificate the server was started with.
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

const certKey = "computers_cert"

// Manager keeps the server and its computers.
type Manager struct {
	Host     steps.Host
	Store    *config.Store
	Platform platform.Info
	KV       KV
	Managing func() bool
	Self     func() string // this NAS's name
	Now      func() time.Time
	// Names are this NAS's names and addresses (nil: tlscert.LocalHosts).
	Names func() []string
	// Settle is how long a started server gets to fail (0: 1.5 s).
	Settle time.Duration

	mu sync.Mutex
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

func (m *Manager) names() []string {
	if m.Names != nil {
		return m.Names()
	}
	return tlscert.LocalHosts()
}

// ErrInput is a problem with the request (400); ErrStale a plan that
// changed since it was reviewed (409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("something changed since you reviewed this; review it again and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Message is an error without ErrInput's prefix.
func Message(err error) string { return strings.TrimPrefix(err.Error(), ErrInput.Error()+": ") }

// Request changes the server or its computers.
type Request struct {
	// Action: on (also changes the server's settings), off, add, set,
	// login (a new password), remove.
	Action string `json:"action"`
	// on
	Pool    string `json:"pool,omitempty"`
	Dataset string `json:"dataset,omitempty"` // its name in the pool
	Port    int    `json:"port,omitempty"`
	// Host: the name or address computers reach this NAS at ("": as it
	// is, or one that fits).
	Host string `json:"host,omitempty"`
	// Cert: own, or a name of the reverse proxy's ("": as it is).
	Cert string `json:"cert,omitempty"`
	// add, set, login, remove
	Name    string `json:"name,omitempty"`
	Space   string `json:"space,omitempty"`
	Overdue *int   `json:"overdue_days,omitempty"` // 0: never warn
	// Confirm: remove, the computer's name typed.
	Confirm  string `json:"confirm,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// Plan is what a change will do.
type Plan struct {
	Action   string   `json:"action"`
	Name     string   `json:"name,omitempty"`
	Dataset  string   `json:"dataset"`
	Address  string   `json:"address"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	Notes    []string `json:"notes"`
	Warnings []string `json:"warnings"`
	Revision string   `json:"revision"`

	after config.Computers
	steps []steps.Step
	fw    *firewall.Plan
	// starts: the server is started, so it's looked at afterwards
	starts   bool
	password string
}

// Login is what a computer needs, shown once.
type Login struct {
	Name     string `json:"name"`
	Address  string `json:"address"`
	Password string `json:"password"`
	// Certificate is the file restic needs to trust this NAS ("": none, a
	// public authority signed it).
	Certificate string `json:"certificate,omitempty"`
	// Commands set a computer up and back it up a first time.
	Commands []string `json:"commands"`
}

// Result is what Apply did.
type Result struct {
	OK    bool     `json:"ok"`
	Plan  Plan     `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
	Login *Login   `json:"login,omitempty"`
}

func find(c config.Computers, name string) int {
	return slices.IndexFunc(c.List, func(x config.Computer) bool { return x.Name == name })
}

// ---- small reads -------------------------------------------------------------

type dataset struct {
	mountpoint  string
	mounted     bool
	used, avail int64
	quota       int64
}

// datasets reads ds and what's in it (one level); empty when it doesn't
// exist.
func (m *Manager) datasets(ctx context.Context, ds string) (map[string]dataset, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-r", "-d", "1", "-t", "filesystem", "-o", "name,mountpoint,mounted,used,available,quota", ds)
	var ee *sys.ExitError
	if errors.As(err, &ee) && strings.Contains(ee.Stderr, "does not exist") {
		return map[string]dataset{}, nil
	}
	if err != nil {
		return nil, err
	}
	l := map[string]dataset{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 6 {
			continue
		}
		n := func(i int) int64 { v, _ := strconv.ParseInt(f[i], 10, 64); return v }
		l[f[0]] = dataset{mountpoint: f[1], mounted: f[2] == "yes", used: n(3), avail: n(4), quota: n(5)}
	}
	return l, nil
}

// place refuses a dataset (there) that is mounted, or set to be, elsewhere
// than its backups are.
func place(ds, dir string, d dataset) error {
	if d.mountpoint == "" || d.mountpoint == dir {
		return nil
	}
	return inputErr("%s has the mount point %s, not %s, so it isn't where the backups are. Nothing was changed. If it is this server's, put it back first: zfs set mountpoint=%s %s", ds, d.mountpoint, dir, dir, ds)
}

// inside lists the datasets and volumes in ds.
func (m *Manager) inside(ctx context.Context, ds string) ([]string, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-r", "-t", "filesystem,volume", "-o", "name", ds)
	if err != nil {
		return nil, err
	}
	var l []string
	for _, n := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(n, ds+"/") {
			l = append(l, n)
		}
	}
	return l, nil
}

// Pool is a ZFS pool here the backups can go to.
type Pool struct {
	Name string `json:"name"`
	Free int64  `json:"free_bytes"`
}

func (m *Manager) pools(ctx context.Context) ([]Pool, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-o", "name,available", "-d", "0")
	if errors.Is(err, sys.ErrNotInstalled) {
		return []Pool{}, nil
	}
	if err != nil {
		return []Pool{}, err
	}
	ps := []Pool{}
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Split(l, "\t"); len(f) == 2 && !strings.Contains(f[0], "/") {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			ps = append(ps, Pool{f[0], n})
		}
	}
	return ps, nil
}

func (m *Manager) active(ctx context.Context) bool {
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", sys.ComputersUnit)
	return strings.TrimSpace(string(out)) == "active"
}

func (m *Manager) hasUser(ctx context.Context) bool {
	_, err := m.Host.Run(ctx, "getent", "passwd", sys.ComputersUser)
	return err == nil
}

// Proxied are the reverse proxy's names whose certificate Packrat has.
func (m *Manager) proxied() []string {
	names := []string{}
	c, err := m.Store.Proxy()
	if err != nil {
		return names
	}
	for _, r := range c.Routes {
		if r.Cert != "dns" {
			continue
		}
		if _, err := m.Host.ModTime(sys.CaddyCertFile(r.Name)); err == nil {
			names = append(names, r.Name)
		}
	}
	return names
}

// ownCert is the server's own certificate (nil: none, or it has expired).
func (m *Manager) ownCert() *x509.Certificate {
	b, err := m.Host.ReadFile(sys.ComputersCert)
	if err != nil {
		return nil
	}
	p, _ := pem.Decode(b)
	if p == nil {
		return nil
	}
	c, err := x509.ParseCertificate(p.Bytes)
	if err != nil || m.now().After(c.NotAfter) {
		return nil
	}
	return c
}

// CertName is the certificate's file name on a computer.
func (m *Manager) CertName() string {
	n, _, _ := strings.Cut(m.Self(), ".")
	return n + ".crt"
}

// Certificate is the server's own certificate, for a computer to trust.
func (m *Manager) Certificate() ([]byte, error) {
	c, err := m.Store.Computers()
	if err != nil {
		return nil, err
	}
	if !c.On || c.ProxyCert != "" {
		return nil, inputErr("the restic server has no certificate of its own: %s", map[bool]string{true: "computers trust the reverse proxy's already", false: "it's off"}[c.On])
	}
	return m.Host.ReadFile(sys.ComputersCert)
}

func certFiles(c config.Computers) (cert, key string) {
	if c.ProxyCert != "" {
		f := sys.CaddyCertFile(c.ProxyCert)
		return f, f // the key and the chain in one file
	}
	return sys.ComputersCert, sys.ComputersKey
}

// defaultHost is a name or address computers can reach this NAS at.
func (m *Manager) defaultHost(ctx context.Context) string {
	names := m.names()
	for _, n := range names {
		if net.ParseIP(n) == nil && strings.Contains(n, ".") && !strings.HasSuffix(n, ".local") && !strings.HasSuffix(n, ".localdomain") {
			return n
		}
	}
	var nets []netip.Prefix
	for _, l := range firewall.LocalNets(ctx, m.Host) {
		if p, err := netip.ParsePrefix(l.Network); err == nil && l.Interface != "Tailscale" {
			nets = append(nets, p)
		}
	}
	for _, n := range names {
		if ip, err := netip.ParseAddr(n); err == nil && ip.Is4() && slices.ContainsFunc(nets, func(p netip.Prefix) bool { return p.Contains(ip) }) {
			return n
		}
	}
	return names[0]
}

func validHost(h string) bool {
	if ip := net.ParseIP(h); ip != nil {
		return !ip.IsLoopback() && !ip.IsUnspecified()
	}
	return h != "localhost" && sys.Hostname(h)
}

// Address is where a computer's backups go ("" name: the server's).
func Address(c config.Computers, name string) string {
	h := c.Host
	if c.ProxyCert != "" {
		h = c.ProxyCert
	}
	a := "https://" + net.JoinHostPort(h, strconv.Itoa(c.Port)) + "/"
	if name != "" {
		a += name + "/"
	}
	return a
}

// Passwords is the server's password file.
func Passwords(c config.Computers) []byte {
	var b strings.Builder
	b.WriteString("# The restic server's logins. Written by packratd (Backups, pkr computers).\n")
	for _, x := range c.List {
		if x.Hash != "" {
			b.WriteString(x.Name + ":" + x.Hash + "\n")
		}
	}
	return []byte(b.String())
}

const letters = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// newPassword is 32 random letters and digits (over 180 bits): too many to
// guess even from its hash, so the fast {SHA} form is enough. The server
// checks it at every request.
func newPassword() (string, error) {
	b := make([]byte, 32)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		if err != nil {
			return "", err
		}
		b[i] = letters[n.Int64()]
	}
	return string(b), nil
}

func hash(password string) string {
	s := sha1.Sum([]byte(password)) //nolint:gosec // see newPassword
	return "{SHA}" + base64.StdEncoding.EncodeToString(s[:])
}

// ---- plan ---------------------------------------------------------------------

func (pl *Plan) run(cmd ...string) { pl.steps = append(pl.steps, steps.Step{Cmd: cmd}) }
func (pl *Plan) write(path string, b []byte) {
	pl.steps = append(pl.steps, steps.Step{Path: path, Data: b})
}
func (pl *Plan) note(f string, a ...any) { pl.Notes = append(pl.Notes, fmt.Sprintf(f, a...)) }
func (pl *Plan) warn(f string, a ...any) { pl.Warnings = append(pl.Warnings, fmt.Sprintf(f, a...)) }

// Plan works out a change. Allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	c, err := m.Store.Computers()
	if err != nil {
		return nil, err
	}
	pl := &Plan{Action: q.Action, Name: q.Name, Commands: []string{}, Notes: []string{}, Warnings: []string{}, after: c}
	pl.after.List = slices.Clone(c.List)
	switch q.Action {
	case "on":
		err = m.planOn(ctx, q, c, pl)
	case "off":
		err = m.planOff(ctx, c, pl)
	case "add", "set", "login", "remove":
		err = m.planComputer(ctx, q, c, pl)
	default:
		err = inputErr("unknown action %q (on, off, add, set, login, remove)", q.Action)
	}
	if err != nil {
		return nil, err
	}
	pl.Dataset = pl.after.Dataset
	if pl.after.Port > 0 {
		pl.Address = Address(pl.after, q.Name)
	}
	for _, s := range pl.steps {
		if s.Path != "" {
			pl.Commands = append(pl.Commands, "write "+s.Path)
		} else {
			pl.Commands = append(pl.Commands, s.Show())
		}
	}
	// what was there before, and what will be, without the new password
	after := pl.after
	after.List = slices.Clone(after.List)
	for i := range after.List {
		if after.List[i].Name == q.Name {
			after.List[i].Hash, after.List[i].Added = "", time.Time{}
		}
	}
	b, _ := json.Marshal([]any{pl.Commands, pl.Notes, pl.Warnings, pl.Pkr, c, after})
	h := sha256.Sum256(b)
	pl.Revision = hex.EncodeToString(h[:])[:16]
	return pl, nil
}

func (m *Manager) planOn(ctx context.Context, q Request, c config.Computers, pl *Plan) error {
	a := &pl.after
	a.On = true
	if _, err := m.Host.Run(ctx, "rclone", "--version"); err != nil {
		if sys.IsNotInstalled(err) {
			return inputErr("rclone isn't installed, and it runs the server: install it under System › Storage tools (pkr system tools install rclone)")
		}
		return fmt.Errorf("asking for rclone's version: %w", err)
	}
	// where
	if q.Pool == "" {
		q.Pool = c.Pool
	}
	name := q.Dataset
	if name == "" {
		if _, name, _ = strings.Cut(c.Dataset, "/"); name == "" {
			name = DefaultDataset
		}
	}
	pools, err := m.pools(ctx)
	if err != nil {
		return fmt.Errorf("reading the pools: %w", err)
	}
	if len(pools) == 0 {
		return inputErr("this needs a ZFS pool: each computer gets a dataset with a limit of its own")
	}
	if q.Pool == "" {
		return inputErr("choose the pool the backups go to")
	}
	if !slices.ContainsFunc(pools, func(p Pool) bool { return p.Name == q.Pool }) {
		return inputErr("there is no ZFS pool %s here: this needs one, as each computer gets a dataset with a limit of its own", q.Pool)
	}
	a.Pool, a.Dataset = q.Pool, q.Pool+"/"+name
	if strings.Contains(name, "/") || !sys.DatasetName(a.Dataset) || name == sys.CopiesParent {
		return inputErr("%q can't be the dataset's name", name)
	}
	if len(c.List) > 0 && a.Dataset != c.Dataset {
		return inputErr("%s's backups are in %s already: remove the computers first to use another place", c.List[0].Name, c.Dataset)
	}
	// port
	if q.Port != 0 {
		a.Port = q.Port
	}
	if a.Port == 0 {
		a.Port = DefaultPort
	}
	if !sys.ComputersPort(a.Port) {
		return inputErr("%d isn't a port the server can use: 1024 to 65535", a.Port)
	}
	if !c.On || a.Port != c.Port {
		if who := m.listens(ctx, a.Port); who != "" {
			return inputErr("port %d is in use already, by %s: choose another", a.Port, who)
		}
	}
	// certificate and address
	switch q.Cert {
	case "":
	case "own":
		a.ProxyCert = ""
	default:
		if !slices.Contains(m.proxied(), q.Cert) {
			return inputErr("the reverse proxy has no certificate here for %s: it needs a name proved with DNS (Network › Reverse proxy)", q.Cert)
		}
		a.ProxyCert = q.Cert
	}
	q.Host = strings.ToLower(strings.TrimSpace(q.Host))
	if q.Host != "" && !validHost(q.Host) {
		return inputErr("%q isn't a name or address other computers can reach this NAS at", q.Host)
	}
	if q.Host != "" {
		a.Host = q.Host
	}
	if a.Host == "" {
		a.Host = m.defaultHost(ctx)
	}

	// steps
	if !m.hasUser(ctx) {
		pl.run(sys.ComputersUseradd...)
	}
	there, err := m.datasets(ctx, a.Dataset)
	if err != nil {
		return fmt.Errorf("reading %s: %w", a.Dataset, err)
	}
	if d, ok := there[a.Dataset]; !ok {
		pl.run(sys.ComputersCreate(a.Dataset)...)
	} else {
		if d.mountpoint != sys.ComputersDir {
			return inputErr("%s exists already, for something else: choose another name for the dataset", a.Dataset)
		}
		if !d.mounted {
			pl.run("zfs", "mount", a.Dataset)
		}
		var found []string
		for ds := range there {
			if n := strings.TrimPrefix(ds, a.Dataset+"/"); ds != a.Dataset && find(c, n) < 0 {
				found = append(found, n)
			}
		}
		if slices.Sort(found); len(found) > 0 {
			pl.note("%s holds backups already, of %s. Add a computer under the same name to go on with them.", a.Dataset, strings.Join(found, ", "))
		}
	}
	for _, x := range sys.ComputersOwn {
		pl.run(x...)
	}
	cert, key := certFiles(*a)
	restart := !c.On || !m.active(ctx)
	if a.ProxyCert == "" {
		own := m.ownCert()
		if own == nil || own.VerifyHostname(a.Host) != nil {
			hosts := m.names()
			if !slices.Contains(hosts, a.Host) {
				hosts = append([]string{a.Host}, hosts...)
			}
			cb, kb, err := tlscert.New(hosts)
			if err != nil {
				return err
			}
			pl.write(key, kb)
			pl.write(cert, cb)
			restart = true
			if own != nil && len(c.List) > 0 {
				pl.warn("The certificate is made again, for %s. Every computer needs the new %s before its next backup.", a.Host, m.CertName())
			}
		}
	} else {
		pl.note("Computers reach the server at %s, so that name has to lead to this NAS where they are.", a.ProxyCert)
	}
	pl.write(sys.ComputersPasswords, Passwords(*a))
	unit := sys.ComputersUnitText(a.Port, cert, key)
	if old, err := m.Host.ReadFile(sys.ComputersUnitFile); err != nil || string(old) != unit {
		pl.write(sys.ComputersUnitFile, []byte(unit))
		pl.run("systemctl", "daemon-reload")
		restart = true
	}
	if restart {
		pl.run("systemctl", "enable", sys.ComputersUnit)
		pl.run("systemctl", "restart", sys.ComputersUnit)
		pl.starts = true
	}
	if restart && c.On && m.connected(ctx, c.Port) {
		pl.warn("The server restarts, and a computer is using it now: its backup stops and has to be run again.")
	}
	if err := m.planFirewall(ctx, pl); err != nil {
		return err
	}
	if c.On && a.Port != c.Port && len(c.List) > 0 {
		pl.warn("The port changes: every computer needs the new address before its next backup.")
	}
	pl.note("The backups are encrypted on each computer, with a password that never comes here. This NAS can't read them, and nobody can restore them if that password is lost.")
	pl.Pkr = "pkr computers on --pool " + a.Pool + " --dataset " + name + " --port " + strconv.Itoa(a.Port)
	if a.ProxyCert != "" {
		pl.Pkr += " --cert " + a.ProxyCert
	} else {
		if c.ProxyCert != "" {
			pl.Pkr += " --cert own"
		}
		if q.Host != "" && q.Host != c.Host {
			pl.Pkr += " --host " + a.Host
		}
	}
	return nil
}

// planFirewall opens the server's port to the NAS's own networks, or
// closes it, with the rest of what Packrat opens.
func (m *Manager) planFirewall(ctx context.Context, pl *Plan) error {
	sh, err := m.Store.Shares()
	if err != nil {
		return err
	}
	accs, _, err := m.Store.Accounts()
	if err != nil {
		return err
	}
	want := firewall.Want(sh, accs, pl.after)
	st, err := firewall.Read(ctx, m.Host, m.Platform, m.Store, want)
	if err != nil {
		return err
	}
	if pl.fw, err = firewall.MakePlan(ctx, m.Host, m.Platform, m.Store, want); err != nil {
		return err
	}
	pl.steps = append(pl.steps, pl.fw.Steps...)
	pl.Notes, pl.Warnings = append(pl.Notes, pl.fw.Notes...), append(pl.Warnings, pl.fw.Warnings...)
	if pl.after.On && !st.Running {
		pl.warn("No firewall runs on this NAS, so nothing limits who reaches port %d. A login is needed either way.", pl.after.Port)
	}
	return nil
}

// listens names the program on a TCP port ("": free).
func (m *Manager) listens(ctx context.Context, port int) string {
	out, _ := m.Host.Run(ctx, "ss", "-Hltnp")
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || !strings.HasSuffix(f[3], ":"+strconv.Itoa(port)) {
			continue
		}
		if _, r, ok := strings.Cut(l, `(("`); ok {
			who, _, _ := strings.Cut(r, `"`)
			return who
		}
		return "another program"
	}
	return ""
}

func (m *Manager) planOff(ctx context.Context, c config.Computers, pl *Plan) error {
	if !c.On {
		return inputErr("the restic server is off already")
	}
	pl.after.On = false
	pl.run("systemctl", "disable", "--now", sys.ComputersUnit)
	pl.run("rm", "-f", sys.ComputersUnitFile)
	pl.run("systemctl", "daemon-reload")
	if err := m.planFirewall(ctx, pl); err != nil {
		return err
	}
	if len(c.List) > 0 {
		pl.note("No computer can back up here, or restore, until it's turned on again. Every backup stays in %s, and so do the logins.", c.Dataset)
	} else {
		pl.note("%s stays, empty. Destroy it under Storage › Datasets if you don't need it.", c.Dataset)
	}
	pl.Pkr = "pkr computers off"
	return nil
}

func (m *Manager) planComputer(ctx context.Context, q Request, c config.Computers, pl *Plan) error {
	i := find(c, q.Name)
	if q.Action != "remove" && !c.On {
		return inputErr("the restic server is off: turn it on first (pkr computers on --pool POOL)")
	}
	if q.Action == "add" {
		if !sys.ComputerName(q.Name) {
			return inputErr("%q can't be a computer's name: small letters, digits and dashes, at most 32", q.Name)
		}
		if i >= 0 {
			return inputErr("%s is here already: change it, or give it a new login", q.Name)
		}
		pl.after.List = append(pl.after.List, config.Computer{Name: q.Name, Overdue: DefaultOverdue})
		slices.SortFunc(pl.after.List, func(a, b config.Computer) int { return strings.Compare(a.Name, b.Name) })
		i = find(pl.after, q.Name)
	}
	if i < 0 {
		return inputErr("no computer %q backs up here", q.Name)
	}
	x := &pl.after.List[i]
	ds := c.Dataset + "/" + q.Name
	all, err := m.datasets(ctx, c.Dataset)
	if err != nil {
		return fmt.Errorf("reading %s: %w", c.Dataset, err)
	}
	if q.Action != "remove" && !all[c.Dataset].mounted {
		return inputErr("%s isn't mounted now: open the server's settings and save them again", c.Dataset)
	}
	d, there := all[ds]
	// the quota and a removal are the dataset's, the backups are the
	// folder's: the two have to be the same storage (#431)
	if err := place(c.Dataset, sys.ComputersDir, all[c.Dataset]); err != nil {
		return err
	}
	if there {
		if err := place(ds, sys.ComputersDir+"/"+q.Name, d); err != nil {
			return err
		}
	}
	if q.Action == "remove" && there {
		in, err := m.inside(ctx, ds)
		if err != nil {
			return fmt.Errorf("reading %s: %w", ds, err)
		}
		if len(in) > 0 {
			return inputErr("%s holds datasets that Packrat didn't make: %s. Removing %s would destroy them too. Move or destroy them first, under Storage › Datasets", ds, strings.Join(in, ", "), q.Name)
		}
	}
	if q.Action == "add" || q.Action == "set" {
		if q.Space != "" {
			x.Space = strings.ToUpper(strings.TrimSpace(q.Space))
		}
		if x.Space == "" {
			return inputErr("say how much space %s may take, like 500G", q.Name)
		}
		n := copies.LimitBytes(x.Space)
		if !sys.DatasetProp("quota="+x.Space, false) || n < 1<<30 {
			return inputErr("%q isn't a size: at least 1G, like 500G or 2T", x.Space)
		}
		if there && d.used >= n {
			return inputErr("%s's backups take %s already: give it more than that", q.Name, human(d.used))
		}
		if q.Overdue != nil {
			x.Overdue = *q.Overdue
		}
		if x.Overdue < 0 || x.Overdue > 365 {
			return inputErr("warn after 1 to 365 days, or 0 for never")
		}
		if free := all[c.Dataset].avail + d.used; n > free {
			pl.warn("%s has less free now than the %s it may take.", c.Pool, human(n))
		}
		pl.Pkr = fmt.Sprintf("pkr computers %s %s --space %s --overdue %s", q.Action, q.Name, x.Space, overdueArg(x.Overdue))
		if there && d.quota != n {
			pl.run("zfs", "set", "quota="+x.Space, ds)
		}
	}
	switch q.Action {
	case "add":
		if !there {
			pl.run(sys.ComputerCreate(ds, x.Space)...)
		} else {
			if !d.mounted {
				pl.run("zfs", "mount", ds)
			}
			if d.used > 1<<20 {
				pl.warn("%s holds backups already. %s gets them, and needs the password they were encrypted with. Add it only if they're its own.", ds, q.Name)
			}
		}
		for _, s := range sys.ComputerOwn(q.Name) {
			pl.run(s...)
		}
		pl.note("%s can add backups to %s and restore its own. It can't delete any, so what it sends stays until you remove it or its space is full.", q.Name, ds)
	case "login":
		pl.note("The login %s has now stops working at once. Its backups and their own password stay as they are.", q.Name)
		pl.Pkr = "pkr computers login " + q.Name
	case "remove":
		pl.after.List = slices.Delete(pl.after.List, i, i+1)
		pl.Pkr = "pkr computers remove " + q.Name
		if there && d.used > 1<<20 { // less is an empty repository at most
			pl.warn("This deletes every backup %s has here (%s), for good. If %s has lost its data, they may be the only copy left.", q.Name, human(d.used), q.Name)
		}
	}
	if q.Action == "add" || q.Action == "login" {
		if pl.password, err = newPassword(); err != nil {
			return err
		}
		x.Hash = hash(pl.password)
	}
	if q.Action == "add" { // not a new login: no backup came with it (#433)
		x.Added = m.now().UTC()
	}
	if q.Action != "set" && c.On {
		pl.write(sys.ComputersPasswords, Passwords(pl.after))
	}
	if q.Action == "remove" && there { // after its login has ended
		pl.run("zfs", "destroy", "-r", ds)
	}
	return nil
}

func overdueArg(days int) string {
	if days == 0 {
		return "never"
	}
	return strconv.Itoa(days) + "d"
}

func human(n int64) string {
	f, u := float64(n), 0
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	for f >= 1024 && u < len(units)-1 {
		f, u = f/1024, u+1
	}
	if u == 0 || f >= 100 {
		return fmt.Sprintf("%.0f %s", f, units[u])
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", f, units[u]), ".0 ", " ", 1)
}

// ---- apply --------------------------------------------------------------------

// Apply runs the reviewed plan. Managing mode is checked by the caller and
// again by the host.
func (m *Manager) Apply(ctx context.Context, q Request) (*Result, error) {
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
	if q.Action == "remove" && q.Confirm != q.Name {
		return nil, inputErr("type %s to remove it and its backups", q.Name)
	}
	res := &Result{Plan: *pl, OK: true, Log: []string{}}
	fail := func(err error) (*Result, error) {
		res.OK, res.Error = false, err.Error()
		return res, nil
	}
	save := func() error {
		err := m.Store.UpdateComputers(func(c *config.Computers) error { *c = pl.after; return nil })
		if err == nil {
			res.Log = append(res.Log, "~ /etc/packrat/computers.toml")
		}
		return err
	}
	// Turned on, it's in the settings first: if a step fails, the page says
	// what's wrong and offers to finish it, or to turn it off. A removed
	// computer goes after its backups, so a destroy that fails can be
	// tried again.
	first := q.Action == "on"
	if first {
		if err := save(); err != nil {
			return fail(err)
		}
	}
	log, err := steps.Run(ctx, m.Host, pl.steps)
	res.Log = append(res.Log, log...)
	if err != nil {
		if q.Action == "add" || q.Action == "login" {
			// the logins as they were
			if c, e := m.Store.Computers(); e == nil {
				_ = m.Host.WriteFile(sys.ComputersPasswords, Passwords(c))
			}
		}
		return fail(err)
	}
	if !first {
		if err := save(); err != nil {
			return fail(err)
		}
	}
	if pl.fw != nil {
		if err := pl.fw.Save(m.Store); err != nil {
			return fail(err)
		}
	}
	if pl.starts {
		if err := m.settled(ctx); err != nil {
			return fail(err)
		}
		m.noteCert(pl.after)
	}
	if pl.password != "" {
		res.Login = m.login(pl.after, q.Name, pl.password)
	}
	return res, nil
}

// settled waits for a started server to fail, if it does.
func (m *Manager) settled(ctx context.Context) error {
	d := m.Settle
	if d == 0 {
		d = 1500 * time.Millisecond
	}
	time.Sleep(d)
	if m.active(ctx) {
		return nil
	}
	out, _ := m.Host.Run(ctx, "journalctl", sys.ComputersLogArgs...)
	return fmt.Errorf("the restic server didn't start:\n%s", strings.TrimSpace(string(out)))
}

func (m *Manager) login(c config.Computers, name, password string) *Login {
	l := &Login{Name: name, Address: Address(c, name), Password: password}
	restic := "restic"
	if c.ProxyCert == "" {
		l.Certificate = m.CertName()
		restic += " --cacert " + l.Certificate
	}
	l.Commands = []string{"export RESTIC_REPOSITORY=rest:" + l.Address, "export RESTIC_REST_USERNAME=" + name, "export RESTIC_REST_PASSWORD='" + password + "'", "",
		restic + " init", restic + " backup ~/Documents ~/Pictures"}
	return l
}

// ---- keeping it running ---------------------------------------------------------

func (m *Manager) certNow(c config.Computers) string {
	f, _ := certFiles(c)
	b, err := m.Host.ReadFile(f)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (m *Manager) noteCert(c config.Computers) {
	if m.KV != nil {
		_ = m.KV.SetValue(certKey, m.certNow(c))
	}
}

// Sync starts the server when its dataset is there and it isn't running (a
// pool that came up after it), and starts it again for a renewed
// certificate, which it reads only once, when no backup is running.
func (m *Manager) Sync(ctx context.Context) error {
	if m.Managing == nil || !m.Managing() {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.Store.Computers()
	if err != nil || !c.On {
		return err
	}
	if b, err := m.Host.ReadFile(sys.ComputersPasswords); err != nil || string(b) != string(Passwords(c)) {
		if err := m.Host.WriteFile(sys.ComputersPasswords, Passwords(c)); err != nil {
			return err
		}
	}
	all, err := m.datasets(ctx, c.Dataset)
	if err != nil || !all[c.Dataset].mounted {
		return err
	}
	cert := m.certNow(c)
	if cert == "" {
		return nil // the page says so
	}
	if m.active(ctx) {
		was := ""
		if m.KV != nil {
			was, _ = m.KV.Value(certKey)
		}
		if was == cert || m.connected(ctx, c.Port) {
			return nil
		}
	}
	if _, err := m.Host.Run(ctx, "systemctl", "restart", sys.ComputersUnit); err != nil {
		return err
	}
	m.noteCert(c)
	return nil
}

// connected: a computer is using the server now.
func (m *Manager) connected(ctx context.Context, port int) bool {
	out, err := m.Host.Run(ctx, "ss", "-Htn", "state", "established")
	if err != nil {
		return true
	}
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Fields(l); len(f) >= 4 && strings.HasSuffix(f[2], ":"+strconv.Itoa(port)) {
			return true
		}
	}
	return false
}

// Run keeps the server running until ctx ends.
func (m *Manager) Run(ctx context.Context, warn func(error)) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if err := m.Sync(ctx); err != nil && !os.IsNotExist(err) {
			warn(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
