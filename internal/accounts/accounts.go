// Package accounts manages the NAS users and groups: Linux accounts and
// Samba passwords, written from Packrat's own records in users.toml
// (owner decision 2026-12-04, open question 9). Existing accounts can be
// adopted as they are. Every change is a plan first (design: Users.dc.html).
package accounts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"packrat/internal/auth"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"packrat/internal/config"
	"packrat/internal/firewall"
	"packrat/internal/platform"
	"packrat/internal/signin"
	"packrat/internal/steps"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Host is what accounts need from the system.
type Host interface {
	sys.Runner
	sys.InputRunner
	sys.Writer
}

// Manager lists, plans and applies account changes.
type Manager struct {
	Host     Host
	Store    *config.Store
	Platform platform.Info
	mu       sync.Mutex
}

// First numbers Packrat suggests, so the number says what it is.
const (
	firstService = 2000
	firstGroup   = 3000
)

// User is one account: managed by Packrat, or found on the system.
type User struct {
	Name     string   `json:"name"`
	UID      int      `json:"uid"`
	GID      int      `json:"gid"`
	FullName string   `json:"full_name"`
	Home     string   `json:"home"`
	Shell    string   `json:"shell"`
	Groups   []string `json:"groups"` // every supplementary group
	Service  bool     `json:"service"`
	SMB      bool     `json:"smb"`
	Managed  bool     `json:"managed"`
	Adopted  bool     `json:"adopted"`
	// SFTP and rsync over SSH, with these keys.
	SFTP  bool      `json:"sftp"`
	Rsync bool      `json:"rsync"`
	Keys  []KeyView `json:"keys"`
	// WebDAV: how many WebDAV passwords the user has (one per device).
	WebDAV int `json:"webdav"`
	// State: ok; missing (Packrat has it, the system doesn't); changed
	// (its UID on the system differs from Packrat's record).
	State string `json:"state"`
}

// KeyView is one of an account's SSH keys.
type KeyView struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	Use         string `json:"use"` // sftp, rsync
	Share       string `json:"share,omitempty"`
	ReadOnly    bool   `json:"read_only"`
	Added       string `json:"added,omitempty"`
	// Works: the key is in the account's keys file; Why not, otherwise.
	Works bool   `json:"works"`
	Why   string `json:"why,omitempty"`
	// Folder rsync is limited to; RO: read-only in practice.
	Folder string `json:"folder,omitempty"`
	RO     bool   `json:"ro"`
}

func keyViews(a config.Account, shares []config.Share) []KeyView {
	out := []KeyView{}
	for _, l := range signin.Lines(a, shares) {
		k := l.Key
		v := KeyView{Name: k.Name, Use: k.Use, Share: k.Share, ReadOnly: k.ReadOnly, Added: k.Added, Works: l.Text != "", Why: l.Why, Folder: l.Share, RO: l.RO}
		if pk, err := signin.ParseKey(k.Key); err == nil {
			v.Type, v.Fingerprint = pk.Type, pk.Fingerprint
		}
		out = append(out, v)
	}
	return out
}

// Group is one group: managed by Packrat, or found on the system.
type Group struct {
	Name    string   `json:"name"`
	GID     int      `json:"gid"`
	Members []string `json:"members"`
	Managed bool     `json:"managed"`
	Adopted bool     `json:"adopted"`
	State   string   `json:"state"`
}

// Overview is the Users page.
type Overview struct {
	Users  []User  `json:"users"`
	Groups []Group `json:"groups"`
	// Samba: smbpasswd is installed, so users can get SMB access.
	Samba bool `json:"samba"`
	// Next free numbers for a person, a service account and a group.
	NextUID        int `json:"next_uid"`
	NextServiceUID int `json:"next_service_uid"`
	NextGID        int `json:"next_gid"`
}

// ---- reading the system -----------------------------------------------------

type pwEntry struct {
	name, gecos, home, shell string
	uid, gid                 int
}

type grEntry struct {
	name    string
	gid     int
	members []string
}

type system struct {
	users  []pwEntry
	groups []grEntry
	smb    map[string]bool
	samba  bool
	// installSamba installs Samba (its package on this system), for an
	// SMB password before any SMB share exists (nil: not offered)
	installSamba []string
	uidMin       int
	uidMax       int
	gidMin       int
	gidMax       int
}

func (s *system) user(name string) *pwEntry {
	for i := range s.users {
		if s.users[i].name == name {
			return &s.users[i]
		}
	}
	return nil
}

func (s *system) group(name string) *grEntry {
	for i := range s.groups {
		if s.groups[i].name == name {
			return &s.groups[i]
		}
	}
	return nil
}

func (s *system) uidUsed(n int) bool {
	return slices.ContainsFunc(s.users, func(u pwEntry) bool { return u.uid == n })
}

func (s *system) gidUsed(n int) bool {
	return slices.ContainsFunc(s.groups, func(g grEntry) bool { return g.gid == n })
}

// free finds the first number from start that is free as both a UID and
// a GID (a new user gets a private group with the same number).
func (s *system) free(start, max int) int {
	for n := start; n < max; n++ {
		if !s.uidUsed(n) && !s.gidUsed(n) {
			return n
		}
	}
	return 0
}

// groupsOf lists the supplementary groups a user is in.
func (s *system) groupsOf(name string) []string {
	out := []string{}
	for _, g := range s.groups {
		if slices.Contains(g.members, name) {
			out = append(out, g.name)
		}
	}
	return out
}

func (m *Manager) read(ctx context.Context) (*system, error) {
	s := &system{smb: map[string]bool{}, uidMin: 1000, uidMax: 60000, gidMin: 1000, gidMax: 60000}
	if f := m.Platform.Family; f == platform.FamilyEL || f == platform.FamilyDebian {
		s.installSamba = m.Platform.InstallCmd(m.Platform.SharePackage("smb"))
	}
	pw, err := m.Host.ReadFile("/etc/passwd")
	if err != nil {
		return nil, err
	}
	for _, l := range strings.Split(string(pw), "\n") {
		f := strings.Split(l, ":")
		if len(f) < 7 {
			continue
		}
		uid, e1 := strconv.Atoi(f[2])
		gid, e2 := strconv.Atoi(f[3])
		if e1 != nil || e2 != nil {
			continue
		}
		full, _, _ := strings.Cut(f[4], ",")
		s.users = append(s.users, pwEntry{name: f[0], uid: uid, gid: gid, gecos: full, home: f[5], shell: f[6]})
	}
	gr, err := m.Host.ReadFile("/etc/group")
	if err != nil {
		return nil, err
	}
	for _, l := range strings.Split(string(gr), "\n") {
		f := strings.Split(l, ":")
		if len(f) < 4 {
			continue
		}
		gid, err := strconv.Atoi(f[2])
		if err != nil {
			continue
		}
		g := grEntry{name: f[0], gid: gid, members: []string{}}
		for _, mbr := range strings.Split(f[3], ",") {
			if mbr != "" {
				g.members = append(g.members, mbr)
			}
		}
		s.groups = append(s.groups, g)
	}
	if defs, err := m.Host.ReadFile("/etc/login.defs"); err == nil {
		for _, l := range strings.Split(string(defs), "\n") {
			f := strings.Fields(l)
			if len(f) != 2 {
				continue
			}
			n, err := strconv.Atoi(f[1])
			if err != nil {
				continue
			}
			switch f[0] {
			case "UID_MIN":
				s.uidMin = n
			case "UID_MAX":
				s.uidMax = n
			case "GID_MIN":
				s.gidMin = n
			case "GID_MAX":
				s.gidMax = n
			}
		}
	}
	// Packrat only ever uses 1000–59999 (sys.AccountID).
	s.uidMin, s.gidMin = max(s.uidMin, 1000), max(s.gidMin, 1000)
	s.uidMax, s.gidMax = min(s.uidMax, 60000), min(s.gidMax, 60000)
	out, err := m.Host.Run(ctx, "pdbedit", "-L")
	switch {
	case errors.Is(err, sys.ErrNotInstalled):
	case err != nil:
		return nil, fmt.Errorf("reading Samba accounts: %w", err)
	default:
		s.samba = true
		for _, l := range strings.Split(string(out), "\n") {
			if name, _, ok := strings.Cut(l, ":"); ok && name != "" {
				s.smb[name] = true
			}
		}
	}
	return s, nil
}

// List shows managed accounts and groups, and the ones found on the
// system that could be adopted. Allowed in read-only mode.
func (m *Manager) List(ctx context.Context) (*Overview, error) {
	s, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	accs, grps, err := m.Store.Accounts()
	if err != nil {
		return nil, err
	}
	sh, err := m.Store.Shares()
	if err != nil {
		return nil, err
	}
	return overview(s, accs, grps, sh.Shares), nil
}

func overview(s *system, accs []config.Account, grps []config.Group, shares []config.Share) *Overview {
	ov := &Overview{Users: []User{}, Groups: []Group{}, Samba: s.samba,
		NextUID: s.free(s.uidMin, s.uidMax), NextServiceUID: s.free(max(firstService, s.uidMin), s.uidMax)}
	for n := max(firstGroup, s.gidMin); n < s.gidMax; n++ {
		if !s.gidUsed(n) {
			ov.NextGID = n
			break
		}
	}
	managed := map[string]bool{}
	for _, a := range accs {
		managed[a.Name] = true
		u := User{Name: a.Name, UID: a.UID, GID: a.GID, FullName: a.FullName, Groups: a.Groups, Service: a.Service, SMB: a.SMB,
			Managed: true, Adopted: a.Adopted, State: "missing", SFTP: a.SFTP, Rsync: a.Rsync, Keys: keyViews(a, shares), WebDAV: len(a.WebDAV)}
		if p := s.user(a.Name); p != nil {
			u.GID, u.FullName, u.Home, u.Shell, u.Groups, u.SMB, u.State = p.gid, p.gecos, p.home, p.shell, s.groupsOf(a.Name), s.smb[a.Name], "ok"
			if p.uid != a.UID {
				u.State = "changed"
			}
		}
		if u.Groups == nil {
			u.Groups = []string{}
		}
		ov.Users = append(ov.Users, u)
	}
	private := map[string]bool{}
	for _, p := range s.users {
		if g := s.group(p.name); g != nil && g.gid == p.gid {
			private[p.name] = true
		}
		if managed[p.name] || p.uid < s.uidMin || p.uid >= s.uidMax || !sys.AccountName(p.name) {
			continue
		}
		ov.Users = append(ov.Users, User{Name: p.name, UID: p.uid, GID: p.gid, FullName: p.gecos, Home: p.home, Shell: p.shell,
			Groups: s.groupsOf(p.name), SMB: s.smb[p.name], State: "ok", Keys: []KeyView{}})
	}
	mg := map[string]bool{}
	for _, g := range grps {
		mg[g.Name] = true
		out := Group{Name: g.Name, GID: g.GID, Members: []string{}, Managed: true, Adopted: g.Adopted, State: "missing"}
		if e := s.group(g.Name); e != nil {
			out.Members, out.State = e.members, "ok"
			if e.gid != g.GID {
				out.State = "changed"
			}
		}
		ov.Groups = append(ov.Groups, out)
	}
	for _, g := range s.groups {
		// A user's private group shows as the user, not as a group.
		if mg[g.name] || private[g.name] || g.gid < s.gidMin || g.gid >= s.gidMax || !sys.AccountName(g.name) {
			continue
		}
		ov.Groups = append(ov.Groups, Group{Name: g.name, GID: g.gid, Members: g.members, State: "ok"})
	}
	sort.SliceStable(ov.Users, func(i, j int) bool {
		if ov.Users[i].Managed != ov.Users[j].Managed {
			return ov.Users[i].Managed
		}
		return ov.Users[i].UID < ov.Users[j].UID
	})
	sort.SliceStable(ov.Groups, func(i, j int) bool {
		if ov.Groups[i].Managed != ov.Groups[j].Managed {
			return ov.Groups[i].Managed
		}
		return ov.Groups[i].Name < ov.Groups[j].Name
	})
	return ov
}

// ---- plans ------------------------------------------------------------------

// Request is a change to a user or a group.
type Request struct {
	Kind   string `json:"kind"`   // user, group
	Action string `json:"action"` // create, set, delete, adopt, unmanage
	Name   string `json:"name,omitempty"`
	// adopt: several at once (or Name)
	Names []string `json:"names,omitempty"`
	// create: the UID (user) or GID (group); 0 = the next free one
	ID       int     `json:"id,omitempty"`
	FullName *string `json:"full_name,omitempty"`
	Service  *bool   `json:"service,omitempty"`
	// user: the Packrat groups to be in (set: the whole list)
	Groups *[]string `json:"groups,omitempty"`
	// group: the Packrat users in it (set: the whole list)
	Members *[]string `json:"members,omitempty"`
	// user: SMB access on or off
	SMB *bool `json:"smb,omitempty"`
	// user set: give a new Samba password
	NewPassword bool `json:"new_password,omitempty"`
	// user set: SFTP and rsync over SSH on or off; add or remove a key
	SFTP      *bool       `json:"sftp,omitempty"`
	Rsync     *bool       `json:"rsync,omitempty"`
	AddKey    *KeyRequest `json:"add_key,omitempty"`
	RemoveKey string      `json:"remove_key,omitempty"`
	// apply: the Samba password, sent to smbpasswd on stdin. Never stored
	// or logged.
	Password string `json:"password,omitempty"`
	// user delete: must equal Name
	Confirm  string `json:"confirm,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// KeyRequest adds an SSH key: for SFTP, or for rsync in one share.
type KeyRequest struct {
	Name     string `json:"name"`
	Key      string `json:"key"` // the .pub line
	Use      string `json:"use"` // sftp, rsync
	Share    string `json:"share,omitempty"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// Plan is what a change will do.
type Plan struct {
	Kind     string   `json:"kind"`
	Action   string   `json:"action"`
	Names    []string `json:"names"`
	Commands []string `json:"commands"` // as shown to people
	// Records: what Packrat will note in users.toml.
	Records []string `json:"records"`
	// Files: SSH sign-in files that change.
	Files []signin.FileChange `json:"files"`
	Pkr   string              `json:"pkr"`
	// NeedsPassword: apply needs a Samba password.
	NeedsPassword bool     `json:"needs_password"`
	Warnings      []string `json:"warnings,omitempty"`
	Notes         []string `json:"notes,omitempty"`
	Revision      string   `json:"revision"`
	ops           []op
	save          func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group)
	// after: Packrat's accounts once the change is made, for SSH sign-in
	// and the firewall; extra: their steps, run after ops.
	after []config.Account
	extra []steps.Step
	fw    *firewall.Plan
	sshOK bool // set by Apply: the SSH steps ran
}

type op struct {
	cmd      []string
	password bool // the Samba password on stdin
}

// Result is what Apply did.
type Result struct {
	OK    bool     `json:"ok"`
	Plan  Plan     `json:"plan"`
	Log   []string `json:"log"`
	Error string   `json:"error,omitempty"`
}

// ErrInput is a problem with the request (HTTP 400); ErrStale means the
// plan changed since it was reviewed (409).
var (
	ErrInput = errors.New("invalid request")
	ErrStale = errors.New("the plan changed since you reviewed it; review the new plan and apply again")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Plan works out a change. Allowed in read-only mode.
func (m *Manager) Plan(ctx context.Context, q Request) (*Plan, error) {
	s, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	accs, grps, err := m.Store.Accounts()
	if err != nil {
		return nil, err
	}
	sh, err := m.Store.Shares()
	if err != nil {
		return nil, err
	}
	pl := &Plan{Kind: q.Kind, Action: q.Action, Names: []string{}, Commands: []string{}, Records: []string{}, Files: []signin.FileChange{}}
	pl.after = slices.Clone(accs)
	for i := range pl.after {
		pl.after[i].Groups = slices.Clone(pl.after[i].Groups)
		pl.after[i].Keys = slices.Clone(pl.after[i].Keys)
	}
	switch q.Kind {
	case "user":
		err = planUser(pl, s, accs, grps, sh.Shares, q)
	case "group":
		err = planGroup(pl, s, accs, grps, q)
	default:
		err = inputErr("kind: user or group")
	}
	if err != nil {
		return nil, err
	}
	// SSH sign-in and the firewall follow the accounts.
	sp, err := signin.MakePlan(ctx, m.Host, m.Platform, pl.after, sh.Shares)
	if err != nil {
		return nil, err
	}
	pl.extra, pl.Files = sp.Steps, append(pl.Files, sp.Files...)
	pl.Notes = append(pl.Notes, sp.Notes...)
	pcs, err := m.Store.Computers()
	if err != nil {
		return nil, err
	}
	if pl.fw, err = firewall.MakePlan(ctx, m.Host, m.Platform, m.Store, firewall.Want(sh, pl.after, pcs)); err != nil {
		return nil, err
	}
	pl.extra = append(pl.extra, pl.fw.Steps...)
	pl.Notes = append(pl.Notes, pl.fw.Notes...)
	if q.Kind == "user" && q.Action == "set" && len(pl.ops) == 0 && len(pl.Records) == 0 && len(pl.extra) == 0 {
		return nil, inputErr("nothing to change")
	}
	finish(pl)
	return pl, nil
}

func finish(pl *Plan) {
	for _, o := range pl.ops {
		c := shellJoin(o.cmd)
		if o.password {
			c += "    (password on stdin)"
			pl.NeedsPassword = true
		}
		pl.Commands = append(pl.Commands, c)
	}
	pl.Commands = append(pl.Commands, steps.Commands(pl.extra)...)
	h := sha256.New()
	b, _ := json.Marshal([]any{pl.Kind, pl.Action, pl.Names, pl.Commands, pl.Records, pl.Files})
	h.Write(b)
	pl.Revision = hex.EncodeToString(h.Sum(nil))[:16]
}

func shellJoin(cmd []string) string {
	out := make([]string, len(cmd))
	for i, a := range cmd {
		if a == "" || strings.ContainsAny(a, " '") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

func findAcc(accs []config.Account, name string) int {
	return slices.IndexFunc(accs, func(a config.Account) bool { return a.Name == name })
}

func findGrp(grps []config.Group, name string) int {
	return slices.IndexFunc(grps, func(g config.Group) bool { return g.Name == name })
}

func names(q Request) []string {
	if len(q.Names) > 0 {
		return q.Names
	}
	if q.Name != "" {
		return []string{q.Name}
	}
	return nil
}

func checkName(kind, n string) error {
	if !sys.AccountName(n) {
		return inputErr("%q can't be a %s name: use lowercase letters, digits, - and _, starting with a letter (and not a system name)", n, kind)
	}
	return nil
}

// membershipOps adds and removes Packrat groups so that user is in want.
func membershipOps(s *system, user string, have, want []string) []op {
	var ops []op
	for _, g := range want {
		if !slices.Contains(have, g) {
			ops = append(ops, op{cmd: []string{"gpasswd", "--add", user, g}})
		}
	}
	for _, g := range have {
		if !slices.Contains(want, g) {
			ops = append(ops, op{cmd: []string{"gpasswd", "--delete", user, g}})
		}
	}
	return ops
}

// managedGroupsOf: the Packrat groups a user is in on the system.
func managedGroupsOf(s *system, grps []config.Group, user string) []string {
	out := []string{}
	for _, g := range s.groupsOf(user) {
		if findGrp(grps, g) >= 0 {
			out = append(out, g)
		}
	}
	return out
}

// needSamba installs Samba first when a user gets an SMB password before
// any SMB share exists (a fresh system): the password lives in Samba's
// own database. The SMB service itself starts with the first SMB share.
func needSamba(pl *Plan, s *system) error {
	if s.installSamba == nil {
		return inputErr("Samba isn't installed, so there is no SMB password to set")
	}
	pl.ops = append([]op{{cmd: s.installSamba}}, pl.ops...)
	pl.Notes = append(pl.Notes, "Installs Samba first: the SMB password is kept in Samba's own database. The SMB service starts with the first SMB share.")
	s.samba = true
	return nil
}

func planUser(pl *Plan, s *system, accs []config.Account, grps []config.Group, shares []config.Share, q Request) error {
	switch q.Action {
	case "create":
		n := q.Name
		if err := checkName("user", n); err != nil {
			return err
		}
		if s.user(n) != nil || s.group(n) != nil {
			return inputErr("%s already exists on this system: adopt it instead", n)
		}
		service := q.Service != nil && *q.Service
		id := q.ID
		if id == 0 {
			id = s.free(s.uidMin, s.uidMax)
			if service {
				id = s.free(max(firstService, s.uidMin), s.uidMax)
			}
		}
		if id < s.uidMin || id >= s.uidMax {
			return inputErr("the UID must be between %d and %d", s.uidMin, s.uidMax-1)
		}
		if s.uidUsed(id) || s.gidUsed(id) {
			return inputErr("number %d is already used on this system: choose another UID", id)
		}
		full := ""
		if q.FullName != nil {
			full = strings.TrimSpace(*q.FullName)
		}
		if !sys.AccountComment(full) {
			return inputErr("the full name can use letters, digits, spaces and . ' _ - (up to 64)")
		}
		groups := []string{}
		if q.Groups != nil {
			groups = *q.Groups
		}
		for _, g := range groups {
			if findGrp(grps, g) < 0 || s.group(g) == nil {
				return inputErr("%s isn't a group Packrat manages", g)
			}
		}
		smb := q.SMB != nil && *q.SMB
		if smb && !s.samba {
			if err := needSamba(pl, s); err != nil {
				return err
			}
		}
		ids := strconv.Itoa(id)
		pl.ops = append(pl.ops, op{cmd: []string{"groupadd", "--gid", ids, n}})
		ua := []string{"useradd", "--uid", ids, "--gid", ids}
		if full != "" {
			ua = append(ua, "--comment", full)
		}
		ua = append(ua, "--shell", "/usr/sbin/nologin")
		if service {
			ua = append(ua, "--no-create-home", "--home-dir", "/nonexistent")
		} else {
			ua = append(ua, "--create-home", "--home-dir", "/home/"+n)
		}
		pl.ops = append(pl.ops, op{cmd: append(ua, n)})
		pl.ops = append(pl.ops, membershipOps(s, n, nil, groups)...)
		if smb {
			pl.ops = append(pl.ops, op{cmd: []string{"smbpasswd", "-a", "-s", n}, password: true})
		}
		pl.Names = []string{n}
		pl.after = append(pl.after, config.Account{Name: n, UID: id, GID: id, Service: service, SMB: smb, Groups: groups})
		pl.Records = append(pl.Records, fmt.Sprintf("user %s (UID %d) in /etc/packrat/users.toml", n, id))
		pk := "pkr user add " + n
		if q.ID != 0 {
			pk += " --uid " + ids
		}
		if full != "" {
			pk += " --full-name " + shellJoin([]string{full})
		}
		if service {
			pk += " --service"
		}
		if len(groups) > 0 {
			pk += " --groups " + strings.Join(groups, ",")
		}
		if smb {
			pk += " --smb"
		}
		pl.Pkr = pk
		pl.Notes = append(pl.Notes, "The Linux password stays locked: the account can't sign in to a console, or over SSH except with keys you add here. "+
			"Use the same UID on your other computers so files shared over NFS keep their owner.")
		if service {
			pl.Notes = append(pl.Notes, "A service account has no home folder. Give it to an app or a backup job.")
		}
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			if p := s.user(n); p != nil {
				accs = append(accs, config.Account{Name: n, UID: p.uid, GID: p.gid, FullName: p.gecos, Service: service,
					SMB: s.smb[n], Groups: managedGroupsOf(s, grps, n)})
			}
			return accs, grps
		}
	case "adopt":
		list := names(q)
		if len(list) == 0 {
			return inputErr("name the users to adopt")
		}
		for _, n := range list {
			p := s.user(n)
			switch {
			case p == nil:
				return inputErr("there is no user %s on this system", n)
			case findAcc(accs, n) >= 0:
				return inputErr("Packrat already manages %s", n)
			case !sys.AccountName(n) || p.uid < s.uidMin || p.uid >= s.uidMax:
				return inputErr("%s is a system account (UID %d); Packrat only adopts UIDs %d–%d", n, p.uid, s.uidMin, s.uidMax-1)
			}
			smb := "no Samba password"
			if s.smb[n] {
				smb = "keeps its Samba password"
			}
			pl.Records = append(pl.Records, fmt.Sprintf("user %s: UID %d, home %s, %s", n, p.uid, p.home, smb))
			pl.after = append(pl.after, config.Account{Name: n, UID: p.uid, GID: p.gid, Groups: managedGroupsOf(s, grps, n), Adopted: true})
		}
		pl.Names = list
		pl.Pkr = "pkr user adopt " + strings.Join(list, " ")
		pl.Notes = append(pl.Notes, "Accounts keep their UID, home, files and passwords. Packrat records them; it doesn't recreate them.")
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			for _, n := range list {
				if p := s.user(n); p != nil && findAcc(accs, n) < 0 {
					accs = append(accs, config.Account{Name: n, UID: p.uid, GID: p.gid, FullName: p.gecos, SMB: s.smb[n],
						Groups: managedGroupsOf(s, grps, n), Adopted: true})
				}
			}
			return accs, grps
		}
	case "set":
		n := q.Name
		i := findAcc(accs, n)
		if i < 0 {
			return inputErr("Packrat doesn't manage %s: adopt it first", n)
		}
		p := s.user(n)
		if p == nil {
			return inputErr("%s is missing on this system", n)
		}
		a := accs[i]
		if q.FullName != nil && strings.TrimSpace(*q.FullName) != p.gecos {
			full := strings.TrimSpace(*q.FullName)
			if !sys.AccountComment(full) {
				return inputErr("the full name can use letters, digits, spaces and . ' _ - (up to 64)")
			}
			pl.ops = append(pl.ops, op{cmd: []string{"usermod", "--comment", full, n}})
		}
		if q.Groups != nil {
			for _, g := range *q.Groups {
				if findGrp(grps, g) < 0 || s.group(g) == nil {
					return inputErr("%s isn't a group Packrat manages", g)
				}
			}
			pl.ops = append(pl.ops, membershipOps(s, n, managedGroupsOf(s, grps, n), *q.Groups)...)
			pl.after[i].Groups = slices.Clone(*q.Groups)
		}
		has := s.smb[n]
		switch {
		case q.SMB != nil && !*q.SMB && has:
			pl.ops = append(pl.ops, op{cmd: []string{"smbpasswd", "-x", n}})
			pl.Warnings = append(pl.Warnings, n+" can no longer connect to SMB shares. The Samba password is deleted.")
		case (q.SMB != nil && *q.SMB && !has) || (q.NewPassword && (has || (q.SMB != nil && *q.SMB))):
			if !s.samba {
				if err := needSamba(pl, s); err != nil {
					return err
				}
			}
			pl.ops = append(pl.ops, op{cmd: []string{"smbpasswd", "-a", "-s", n}, password: true})
		case q.NewPassword:
			return inputErr("%s has no SMB access: turn SMB on to give a password", n)
		}
		service := a.Service
		if q.Service != nil && *q.Service != a.Service {
			service = *q.Service
			pl.Records = append(pl.Records, fmt.Sprintf("user %s: %s", n, map[bool]string{true: "service account", false: "person"}[service]))
		}
		ssh, err := planSSH(pl, p, a, shares, q)
		if err != nil {
			return err
		}
		pl.after[i].SFTP, pl.after[i].Rsync, pl.after[i].Keys, pl.after[i].Shell = ssh.SFTP, ssh.Rsync, ssh.Keys, ssh.Shell
		pl.Names = []string{n}
		pl.Pkr = setPkr("pkr user set "+n, q)
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			if i := findAcc(accs, n); i >= 0 {
				accs[i].Service = service
				if !pl.sshOK {
					return accs, grps // SSH files weren't written: keep the record as the system is
				}
				accs[i].SFTP, accs[i].Rsync, accs[i].Keys = ssh.SFTP, ssh.Rsync, ssh.Keys
				for k := range accs[i].Keys {
					if accs[i].Keys[k].Added == "" {
						accs[i].Keys[k].Added = tz.Now().Format("2006-01-02")
					}
				}
				if p := s.user(n); p != nil {
					accs[i].FullName, accs[i].SMB = p.gecos, s.smb[n]
					// The shell as it really is: recorded once /bin/sh is
					// set, forgotten once the old shell is back.
					switch {
					case ssh.Shell != "" && p.shell == rsyncShell:
						accs[i].Shell = ssh.Shell
					case ssh.Shell == "" && (a.Shell == "" || p.shell == a.Shell):
						accs[i].Shell = ""
					}
				}
			}
			return accs, grps
		}
	case "delete":
		n := q.Name
		if findAcc(accs, n) < 0 {
			return inputErr("Packrat doesn't manage %s", n)
		}
		p := s.user(n)
		if p == nil {
			return inputErr("%s is already gone from this system: stop managing it instead", n)
		}
		if s.smb[n] {
			pl.ops = append(pl.ops, op{cmd: []string{"smbpasswd", "-x", n}})
		}
		pl.ops = append(pl.ops, op{cmd: []string{"userdel", n}})
		pl.after = slices.DeleteFunc(pl.after, func(a config.Account) bool { return a.Name == n })
		pl.Names = []string{n}
		pl.Records = append(pl.Records, "forget user "+n)
		pl.Pkr = "pkr user delete " + n
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s can no longer sign in to anything. Their files stay, owned by UID %d: a new account with that UID would own them.", n, p.uid))
		if p.home != "" && p.home != "/nonexistent" && p.home != "/" {
			pl.Notes = append(pl.Notes, "The home folder "+p.home+" is kept.")
		}
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			if s.user(n) == nil {
				accs = slices.DeleteFunc(accs, func(a config.Account) bool { return a.Name == n })
			}
			return accs, grps
		}
	case "unmanage":
		n := q.Name
		if findAcc(accs, n) < 0 {
			return inputErr("Packrat doesn't manage %s", n)
		}
		pl.Names = []string{n}
		pl.Records = append(pl.Records, "forget user "+n+" (the account itself stays as it is)")
		if a := accs[findAcc(accs, n)]; signin.On(a) {
			pl.Warnings = append(pl.Warnings, n+" can no longer sign in over SSH with the keys Packrat holds: Packrat removes them.")
		}
		pl.after = slices.DeleteFunc(pl.after, func(a config.Account) bool { return a.Name == n })
		pl.Pkr = "pkr user unmanage " + n
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			return slices.DeleteFunc(accs, func(a config.Account) bool { return a.Name == n }), grps
		}
	default:
		return inputErr("unknown action %q (create, set, delete, adopt, unmanage)", q.Action)
	}
	return nil
}

func setPkr(pk string, q Request) string {
	if q.NewPassword && q.FullName == nil && q.Groups == nil && q.Service == nil && q.SMB == nil {
		return strings.Replace(pk, "pkr user set", "pkr user passwd", 1)
	}
	user := strings.TrimPrefix(pk, "pkr user set ")
	if r := q.AddKey; r != nil && q.FullName == nil && q.Groups == nil && q.Service == nil && q.SMB == nil && q.SFTP == nil && q.Rsync == nil {
		k := "pkr user key add " + user + " " + shellJoin([]string{r.Name})
		if r.Use == "rsync" {
			k += " --rsync " + r.Share
			if r.ReadOnly {
				k += " --read-only"
			}
		} else {
			k += " --sftp"
		}
		return k + " --key-file <file.pub>"
	}
	if q.RemoveKey != "" && q.AddKey == nil && q.SFTP == nil && q.Rsync == nil {
		return "pkr user key remove " + user + " " + shellJoin([]string{q.RemoveKey})
	}
	if q.SFTP != nil {
		pk += map[bool]string{true: " --sftp", false: " --no-sftp"}[*q.SFTP]
	}
	if q.Rsync != nil {
		pk += map[bool]string{true: " --rsync", false: " --no-rsync"}[*q.Rsync]
	}
	if q.FullName != nil {
		pk += " --full-name " + shellJoin([]string{strings.TrimSpace(*q.FullName)})
	}
	if q.Groups != nil {
		pk += " --groups " + shellJoin([]string{strings.Join(*q.Groups, ",")})
	}
	if q.Members != nil {
		pk += " --members " + shellJoin([]string{strings.Join(*q.Members, ",")})
	}
	if q.Service != nil {
		pk += map[bool]string{true: " --service", false: " --person"}[*q.Service]
	}
	if q.SMB != nil {
		pk += map[bool]string{true: " --smb", false: " --no-smb"}[*q.SMB]
	}
	if q.NewPassword {
		pk += " --password"
	}
	return pk
}

func planGroup(pl *Plan, s *system, accs []config.Account, grps []config.Group, q Request) error {
	members := func(n string) ([]op, error) {
		if q.Members == nil {
			return nil, nil
		}
		for _, u := range *q.Members {
			if findAcc(accs, u) < 0 || s.user(u) == nil {
				return nil, inputErr("%s isn't a user Packrat manages", u)
			}
		}
		var have []string
		if g := s.group(n); g != nil {
			for _, u := range g.members {
				if findAcc(accs, u) >= 0 {
					have = append(have, u) // only Packrat's users; others stay
				}
			}
		}
		var ops []op
		for _, u := range *q.Members {
			if !slices.Contains(have, u) {
				ops = append(ops, op{cmd: []string{"gpasswd", "--add", u, n}})
			}
		}
		for _, u := range have {
			if !slices.Contains(*q.Members, u) {
				ops = append(ops, op{cmd: []string{"gpasswd", "--delete", u, n}})
			}
		}
		return ops, nil
	}
	// member: account u is (or isn't) in group g once the change is made.
	member := func(u, g string, in bool) {
		for i := range pl.after {
			if pl.after[i].Name != u {
				continue
			}
			has := slices.Contains(pl.after[i].Groups, g)
			if in && !has {
				pl.after[i].Groups = append(pl.after[i].Groups, g)
			} else if !in && has {
				pl.after[i].Groups = slices.DeleteFunc(pl.after[i].Groups, func(x string) bool { return x == g })
			}
		}
	}
	setMembers := func(g string) {
		if q.Members == nil {
			return
		}
		for _, a := range pl.after {
			member(a.Name, g, slices.Contains(*q.Members, a.Name))
		}
	}
	dropGroup := func(g string) {
		for _, a := range pl.after {
			member(a.Name, g, false)
		}
	}
	syncGroups := func(s *system, accs []config.Account, grps []config.Group) []config.Account {
		for i := range accs {
			if s.user(accs[i].Name) != nil {
				accs[i].Groups = managedGroupsOf(s, grps, accs[i].Name)
			}
		}
		return accs
	}
	switch q.Action {
	case "create":
		n := q.Name
		if err := checkName("group", n); err != nil {
			return err
		}
		if s.group(n) != nil || s.user(n) != nil {
			return inputErr("%s already exists on this system", n)
		}
		id := q.ID
		if id == 0 {
			for k := max(firstGroup, s.gidMin); k < s.gidMax; k++ {
				if !s.gidUsed(k) {
					id = k
					break
				}
			}
		}
		if id < s.gidMin || id >= s.gidMax {
			return inputErr("the GID must be between %d and %d", s.gidMin, s.gidMax-1)
		}
		if s.gidUsed(id) {
			return inputErr("GID %d is already used on this system", id)
		}
		pl.ops = append(pl.ops, op{cmd: []string{"groupadd", "--gid", strconv.Itoa(id), n}})
		ops, err := members(n)
		if err != nil {
			return err
		}
		pl.ops = append(pl.ops, ops...)
		setMembers(n)
		pl.Names = []string{n}
		pl.Records = append(pl.Records, fmt.Sprintf("group %s (GID %d) in /etc/packrat/users.toml", n, id))
		pl.Pkr = "pkr group add " + n
		if q.ID != 0 {
			pl.Pkr += " --gid " + strconv.Itoa(id)
		}
		if q.Members != nil && len(*q.Members) > 0 {
			pl.Pkr += " --members " + strings.Join(*q.Members, ",")
		}
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			if g := s.group(n); g != nil {
				grps = append(grps, config.Group{Name: n, GID: g.gid})
			}
			return syncGroups(s, accs, grps), grps
		}
	case "set":
		n := q.Name
		if findGrp(grps, n) < 0 {
			return inputErr("Packrat doesn't manage the group %s: adopt it first", n)
		}
		if s.group(n) == nil {
			return inputErr("the group %s is missing on this system", n)
		}
		if q.Members == nil {
			return inputErr("nothing to change")
		}
		ops, err := members(n)
		if err != nil {
			return err
		}
		if len(ops) == 0 {
			return inputErr("nothing to change")
		}
		pl.ops = ops
		setMembers(n)
		pl.Names = []string{n}
		pl.Pkr = setPkr("pkr group set "+n, Request{Members: q.Members})
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			return syncGroups(s, accs, grps), grps
		}
	case "delete":
		n := q.Name
		if findGrp(grps, n) < 0 {
			return inputErr("Packrat doesn't manage the group %s", n)
		}
		g := s.group(n)
		if g == nil {
			return inputErr("the group %s is already gone: stop managing it instead", n)
		}
		for _, p := range s.users {
			if p.gid == g.gid {
				return inputErr("%s is the main group of %s, so it can't be deleted", n, p.name)
			}
		}
		pl.ops = append(pl.ops, op{cmd: []string{"groupdel", n}})
		dropGroup(n)
		pl.Names = []string{n}
		pl.Records = append(pl.Records, "forget group "+n)
		pl.Pkr = "pkr group delete " + n
		if len(g.members) > 0 {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s lose what the group gave them. Files owned by the group stay, owned by GID %d.", strings.Join(g.members, ", "), g.gid))
		}
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			if s.group(n) == nil {
				grps = slices.DeleteFunc(grps, func(x config.Group) bool { return x.Name == n })
			}
			return syncGroups(s, accs, grps), grps
		}
	case "adopt":
		list := names(q)
		if len(list) == 0 {
			return inputErr("name the groups to adopt")
		}
		for _, n := range list {
			g := s.group(n)
			switch {
			case g == nil:
				return inputErr("there is no group %s on this system", n)
			case findGrp(grps, n) >= 0:
				return inputErr("Packrat already manages the group %s", n)
			case !sys.AccountName(n) || g.gid < s.gidMin || g.gid >= s.gidMax:
				return inputErr("%s is a system group (GID %d)", n, g.gid)
			}
			pl.Records = append(pl.Records, fmt.Sprintf("group %s: GID %d, %d members", n, g.gid, len(g.members)))
		}
		pl.Names = list
		pl.Pkr = "pkr group adopt " + strings.Join(list, " ")
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			for _, n := range list {
				if g := s.group(n); g != nil && findGrp(grps, n) < 0 {
					grps = append(grps, config.Group{Name: n, GID: g.gid, Adopted: true})
				}
			}
			return syncGroups(s, accs, grps), grps
		}
	case "unmanage":
		n := q.Name
		if findGrp(grps, n) < 0 {
			return inputErr("Packrat doesn't manage the group %s", n)
		}
		pl.Names = []string{n}
		pl.Records = append(pl.Records, "forget group "+n+" (the group itself stays as it is)")
		dropGroup(n)
		pl.Pkr = "pkr group unmanage " + n
		pl.save = func(s *system, accs []config.Account, grps []config.Group) ([]config.Account, []config.Group) {
			grps = slices.DeleteFunc(grps, func(x config.Group) bool { return x.Name == n })
			return syncGroups(s, accs, grps), grps
		}
	default:
		return inputErr("unknown action %q (create, set, delete, adopt, unmanage)", q.Action)
	}
	return nil
}

// Apply runs the reviewed plan, then records the result in users.toml
// from what the system now shows, so a step that failed halfway is
// recorded as it really is. Managing mode is checked by the caller and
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
	if q.Kind == "user" && q.Action == "delete" && q.Confirm != q.Name {
		return nil, inputErr("type %s to confirm", q.Name)
	}
	if pl.NeedsPassword && (len(q.Password) < 8 || strings.ContainsAny(q.Password, "\n\r")) {
		return nil, inputErr("enter an SMB password of at least 8 characters")
	}
	res := &Result{Plan: *pl, OK: true, Log: []string{}}
	for _, o := range pl.ops {
		var err error
		line := "$ " + shellJoin(o.cmd)
		if o.password {
			_, err = m.Host.RunInput(ctx, []byte(q.Password+"\n"+q.Password+"\n"), o.cmd[0], o.cmd[1:]...)
			line += "    (password on stdin)"
		} else {
			_, err = m.Host.Run(ctx, o.cmd[0], o.cmd[1:]...)
		}
		res.Log = append(res.Log, line)
		if err != nil {
			res.OK, res.Error = false, err.Error()
			break
		}
	}
	if res.OK {
		log, err := steps.Run(ctx, m.Host, pl.extra)
		res.Log = append(res.Log, log...)
		if err != nil {
			res.OK, res.Error = false, err.Error()
		} else {
			pl.sshOK = true
		}
	}
	if res.OK {
		if err := pl.fw.Save(m.Store); err != nil {
			res.OK, res.Error = false, "saving firewall.toml: "+err.Error()
		}
	}
	s, err := m.read(ctx)
	if err != nil {
		res.OK = false
		res.Error = strings.TrimSpace(res.Error + "; reading the accounts back: " + err.Error())
		return res, nil
	}
	err = m.Store.UpdateAccounts(func(accs []config.Account, grps []config.Group) ([]config.Account, []config.Group, error) {
		a, g := pl.save(s, accs, grps)
		return a, g, nil
	})
	if err != nil {
		res.OK = false
		res.Error = strings.TrimSpace(res.Error + "; saving users.toml: " + err.Error())
		return res, nil
	}
	res.Log = append(res.Log, "~ /etc/packrat/users.toml")
	return res, nil
}

// Needed sorts names a share uses (users, and groups without the @) into
// accounts Packrat could adopt: found on the system, not managed yet, in
// the range Packrat manages. Names that are missing or managed already
// are left out.
func (m *Manager) Needed(ctx context.Context, users, groups []string) ([]User, []Group, error) {
	ov, err := m.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	var us []User
	var gs []Group
	for _, u := range ov.Users {
		if !u.Managed && slices.Contains(users, u.Name) {
			us = append(us, u)
		}
	}
	for _, g := range ov.Groups {
		if !g.Managed && slices.Contains(groups, g.Name) {
			gs = append(gs, g)
		}
	}
	return us, gs, nil
}

// AdoptNames records existing accounts and groups, as "pkr user adopt"
// and "pkr group adopt" do (nothing runs on the system).
func (m *Manager) AdoptNames(ctx context.Context, users, groups []string) error {
	for _, q := range []Request{{Kind: "group", Action: "adopt", Names: groups}, {Kind: "user", Action: "adopt", Names: users}} {
		if len(q.Names) == 0 {
			continue
		}
		pl, err := m.Plan(ctx, q)
		if err != nil {
			return err
		}
		q.Revision = pl.Revision
		res, err := m.Apply(ctx, q)
		if err != nil {
			return err
		}
		if !res.OK {
			return errors.New(res.Error)
		}
	}
	return nil
}

// ---- SSH sign-in ----------------------------------------------------------------

// rsyncShell runs rrsync for rsync keys. bash started as sh doesn't read
// ~/.bashrc when sshd runs it, so a user who uploads one over SFTP can't run
// their own commands (#39). Every account with rsync on has it (#92).
const rsyncShell = "/bin/sh"

// Reconcile brings accounts with rsync on in line with what a plan would
// set up today: the shell /bin/sh (accounts from before #39 had /bin/bash;
// adopted ones kept bash or zsh until #92) and keys files in today's form.
// packratd runs it once it is managing. It reports what it changed; it
// installs nothing and leaves sshd's settings alone.
func (m *Manager) Reconcile(ctx context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	accs, _, err := m.Store.Accounts()
	if err != nil {
		return nil, err
	}
	var done []string
	var errs []error
	had := map[string]string{}
	for _, a := range accs {
		p := s.user(a.Name)
		if !a.Rsync || p == nil || p.shell == rsyncShell {
			continue
		}
		old := p.shell
		if a.Shell != "" {
			old = a.Shell
		}
		if noLogin(p.shell) || sys.AllowedWrite("usermod", []string{"--shell", old, a.Name}) != nil {
			// nologin: rsync can't work for it anyway; an odd shell
			// couldn't be put back. Neither is made worse by waiting
			// for the owner.
			if !noLogin(p.shell) {
				errs = append(errs, fmt.Errorf("%s has rsync on and the shell %s, which Packrat can't put back later: change it by hand", a.Name, p.shell))
			}
			continue
		}
		if _, err := m.Host.Run(ctx, "usermod", "--shell", rsyncShell, a.Name); err != nil {
			errs = append(errs, fmt.Errorf("usermod --shell %s %s: %w", rsyncShell, a.Name, err))
			continue
		}
		had[a.Name] = old
		done = append(done, fmt.Sprintf("%s: shell %s → %s (rsync runs through it)", a.Name, p.shell, rsyncShell))
	}
	if len(had) > 0 {
		err := m.Store.UpdateAccounts(func(accs []config.Account, grps []config.Group) ([]config.Account, []config.Group, error) {
			for i := range accs {
				if h, ok := had[accs[i].Name]; ok && accs[i].Shell == "" {
					accs[i].Shell = h
				}
			}
			return accs, grps, nil
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("saving users.toml: %w", err))
		}
	}
	sh, err := m.Store.Shares()
	if err != nil {
		return done, errors.Join(append(errs, err)...)
	}
	sp, err := signin.MakePlan(ctx, m.Host, m.Platform, accs, sh.Shares)
	if err != nil {
		return done, errors.Join(append(errs, err)...)
	}
	for _, st := range sp.Steps {
		// only keys files that exist already and differ
		if !strings.HasPrefix(st.Path, sys.SSHKeysDir) {
			continue
		}
		if _, err := m.Host.ReadFile(st.Path); err != nil {
			continue
		}
		if err := m.Host.WriteFile(st.Path, st.Data); err != nil {
			errs = append(errs, fmt.Errorf("writing %s: %w", st.Path, err))
			continue
		}
		done = append(done, st.Path+": keys rewritten")
	}
	return done, errors.Join(errs...)
}

type sshState struct {
	SFTP, Rsync bool
	Keys        []config.SSHKey
	Shell       string
}

// noLogin: a shell that refuses sign-in, so rrsync (run through the
// shell) can't work.
func noLogin(sh string) bool {
	return sh == "" || strings.HasSuffix(sh, "/nologin") || strings.HasSuffix(sh, "/false")
}

// planSSH works out SFTP, rsync and keys for "user set" (owner decision
// 2026-12-04, "SSH and SFTP").
func planSSH(pl *Plan, p *pwEntry, a config.Account, shares []config.Share, q Request) (sshState, error) {
	n := a.Name
	st := sshState{SFTP: a.SFTP, Rsync: a.Rsync, Keys: slices.Clone(a.Keys), Shell: a.Shell}
	if q.RemoveKey != "" {
		k := slices.IndexFunc(st.Keys, func(k config.SSHKey) bool { return k.Name == q.RemoveKey })
		if k < 0 {
			return st, inputErr("%s has no key called %s", n, q.RemoveKey)
		}
		st.Keys = slices.Delete(st.Keys, k, k+1)
		pl.Records = append(pl.Records, fmt.Sprintf("user %s: remove the key %s", n, q.RemoveKey))
	}
	if r := q.AddKey; r != nil {
		if !signin.KeyName.MatchString(r.Name) {
			return st, inputErr("name the key (what it's for, such as laptop or backup-02): letters, digits, . _ @ -, up to 40")
		}
		if slices.ContainsFunc(st.Keys, func(k config.SSHKey) bool { return k.Name == r.Name }) {
			return st, inputErr("%s already has a key called %s", n, r.Name)
		}
		pk, err := signin.ParseKey(r.Key)
		if err != nil {
			return st, inputErr("%s", err.Error())
		}
		if i := slices.IndexFunc(st.Keys, func(k config.SSHKey) bool { return k.Key == pk.Key }); i >= 0 {
			return st, inputErr("%s already has this key, called %s", n, st.Keys[i].Name)
		}
		k := config.SSHKey{Name: r.Name, Key: pk.Key, Use: r.Use}
		what := ""
		switch r.Use {
		case "sftp":
			what = "SFTP"
			if q.SFTP == nil {
				st.SFTP = true
			}
		case "rsync":
			i := slices.IndexFunc(shares, func(s config.Share) bool { return s.Name == r.Share })
			if i < 0 {
				return st, inputErr("there is no share called %q", r.Share)
			}
			acc := signin.Access(a, shares[i])
			if acc == "" {
				return st, inputErr("%s has no access to %s: give them Read or Read-write on the share first", n, r.Share)
			}
			k.Share, k.ReadOnly = r.Share, r.ReadOnly
			what = "rsync in " + r.Share
			if r.ReadOnly || acc == "r" {
				what += ", read-only"
			}
			if q.Rsync == nil {
				st.Rsync = true
			}
			if !shares[i].Rsync {
				pl.Warnings = append(pl.Warnings, "rsync is off for the share "+r.Share+", so this key works once you turn it on there.")
			}
		default:
			return st, inputErr("a key is for sftp or for rsync")
		}
		st.Keys = append(st.Keys, k)
		pl.Records = append(pl.Records, fmt.Sprintf("user %s: key %s (%s %s) for %s", n, r.Name, pk.Type, pk.Fingerprint, what))
	}
	if q.SFTP != nil {
		st.SFTP = *q.SFTP
	}
	if q.Rsync != nil {
		st.Rsync = *q.Rsync
	}
	onOff := map[bool]string{true: "on", false: "off"}
	if st.SFTP != a.SFTP {
		pl.Records = append(pl.Records, fmt.Sprintf("user %s: SFTP %s", n, onOff[st.SFTP]))
	}
	if st.Rsync != a.Rsync {
		pl.Records = append(pl.Records, fmt.Sprintf("user %s: rsync %s", n, onOff[st.Rsync]))
	}
	// rrsync runs through the account's shell (owner decision: a real shell,
	// with every key locked to its command and no password). It is always
	// /bin/sh while rsync is on, whatever the account had: bash and zsh
	// read files in the home folder when sshd starts them, which an SFTP
	// user can upload (#39, #92). The shell it had goes back afterwards.
	switch {
	case st.Rsync && p.shell != rsyncShell:
		had := p.shell
		if had == "" {
			had = "/usr/sbin/nologin"
		}
		if a.Shell != "" {
			had = a.Shell // already recorded (an account set up before #39)
		}
		if sys.AllowedWrite("usermod", []string{"--shell", had, n}) != nil {
			return st, inputErr("%s has the shell %s, which Packrat couldn't put back after rsync: give the account a standard shell first (usermod --shell)", n, had)
		}
		pl.ops = append(pl.ops, op{cmd: []string{"usermod", "--shell", rsyncShell, n}})
		st.Shell = had
		switch {
		case noLogin(p.shell):
			pl.Notes = append(pl.Notes, n+" gets the shell "+rsyncShell+" because rsync runs through it. Every key is locked to SFTP or rsync, and there is no password, so "+n+" still can't get a shell.")
		default:
			pl.Notes = append(pl.Notes, n+"'s shell changes from "+p.shell+" to "+rsyncShell+" while rsync is on: "+rsyncShell+" reads no files from the home folder when the SSH server starts it, so nothing uploaded over SFTP can run. Turning rsync off puts "+had+" back.")
		}
	case !st.Rsync && a.Shell != "":
		pl.ops = append(pl.ops, op{cmd: []string{"usermod", "--shell", a.Shell, n}})
		st.Shell = ""
	}
	if (st.SFTP || st.Rsync) && !signin.On(a) {
		if !noLogin(p.shell) {
			pl.Warnings = append(pl.Warnings, "From now on "+n+" signs in over SSH only with the keys Packrat holds, each limited to SFTP or rsync: keys in "+p.home+"/.ssh/authorized_keys and SSH shell access stop working.")
		}
		if !slices.ContainsFunc(st.Keys, func(k config.SSHKey) bool { return (k.Use == "sftp" && st.SFTP) || (k.Use == "rsync" && st.Rsync) }) {
			pl.Notes = append(pl.Notes, "Add an SSH key so "+n+" can sign in: SSH sign-in is by key only.")
		}
	}
	return st, nil
}

// CheckSMBPassword reports whether name is a share user Packrat manages,
// with SMB access, whose Samba password is password (web login for Files,
// owner 2026-12-06). The hash is read for this check only and never kept.
// It does the same work for every valid account name, managed or not (a
// pdbedit run and a hash check), so its timing doesn't tell share users
// from other names (#165).
func (m *Manager) CheckSMBPassword(ctx context.Context, name, password string) bool {
	if !sys.AccountName(name) {
		auth.CheckNTHash("", password)
		return false
	}
	ok := false
	if accts, _, err := m.Store.Accounts(); err == nil {
		for _, a := range accts {
			ok = ok || (a.Name == name && a.SMB && !a.Service)
		}
	}
	out, err := m.Host.Run(ctx, "pdbedit", "-L", "-w", name)
	hash := ""
	if err == nil && ok {
		hash = auth.ParsePdbeditW(out, name)
	}
	return auth.CheckNTHash(hash, password) && ok
}

// SetOwnSMBPassword gives the share user name a new Samba password, from
// their own Files session (owner, 2026-12-11): the caller has checked the
// current one. The password goes to smbpasswd on stdin and is never
// stored or logged.
func (m *Manager) SetOwnSMBPassword(ctx context.Context, name, password string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(password) < 8 || strings.ContainsAny(password, "\n\r") {
		return inputErr("the new password needs at least 8 characters, on one line")
	}
	if ok, err := m.CanLogIn(name); err != nil {
		return err
	} else if !ok {
		return inputErr("%s isn't a share user with SMB access", name)
	}
	if _, err := m.Host.RunInput(context.WithoutCancel(ctx), []byte(password+"\n"+password+"\n"), "smbpasswd", "-a", "-s", name); err != nil {
		return fmt.Errorf("smbpasswd: %w", err)
	}
	return nil
}

// CanLogIn reports whether name is still a managed share user who may log
// in to Files: SMB access on and not a service account (the same test as
// CheckSMBPassword, without the password). A share user's web session is
// checked with it on every request.
func (m *Manager) CanLogIn(name string) (bool, error) {
	accts, _, err := m.Store.Accounts()
	if err != nil {
		return false, err
	}
	for _, a := range accts {
		if a.Name == name && a.SMB && !a.Service {
			return true, nil
		}
	}
	return false, nil
}

// EndsSessions reports whether a change to a user ends their web sessions
// (Files): deleting or unmanaging them, a new Samba password (the old one
// may have leaked), SMB access off, or becoming a service account. The
// names are the users it touches.
func (q Request) EndsSessions() []string {
	if q.Kind != "user" {
		return nil
	}
	ends := false
	switch q.Action {
	case "delete", "unmanage":
		ends = true
	case "set":
		ends = q.NewPassword || (q.SMB != nil && !*q.SMB) || (q.Service != nil && *q.Service)
	}
	if !ends {
		return nil
	}
	return names(q)
}

// ShareUser returns the managed share user called name (nil: none).
func (m *Manager) ShareUser(name string) *config.Account {
	accts, _, err := m.Store.Accounts()
	if err != nil {
		return nil
	}
	for i := range accts {
		if accts[i].Name == name && !accts[i].Service {
			return &accts[i]
		}
	}
	return nil
}
