package recovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"packrat/internal/config"
	"packrat/internal/inventory"
	"packrat/internal/manage"
	"packrat/internal/restic"
	"packrat/internal/sys"
)

// What becomes of a group or one thing in it.
const (
	Restored = "restored" // made anew here
	Same     = "here"     // already here, as in the backup
	Differs  = "differs"  // here, but not as in the backup: this one's is kept
	Waits    = "waits"    // for a pool that isn't here
	Missing  = "missing"  // a pool whose disks aren't here
	Ask      = "question" // the person decides first
	Left     = "left-out"
	Cannot   = "cannot"
)

// The groups, in the order the restore does them.
const (
	GroupPools  = "pools"
	GroupUsers  = "users"
	GroupShares = "shares"
	GroupJobs   = "jobs"
	GroupStacks = "stacks"
	GroupNotify = "notify"
	GroupRemote = "remote"
	GroupAdmin  = "admin"
	GroupNet    = "network"
	GroupTail   = "tailscale"
)

// Item is one thing in a group: a pool, a user, a share, a plan.
type Item struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
	// Pool is the pool it waits for.
	Pool string `json:"pool,omitempty"`
}

// Group is a part of the settings, restored or left out as one.
type Group struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	State string `json:"state"`
	Items []Item `json:"items"`
	// Fixed: it can't be picked (the network, Tailscale).
	Fixed    bool     `json:"fixed,omitempty"`
	Commands []string `json:"commands"`
	Files    []string `json:"files"` // written, or changed
	Notes    []string `json:"notes"`
}

// Option is an answer to a question.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Question is something only the person knows, asked in its group.
type Question struct {
	ID      string   `json:"id"`
	Group   string   `json:"group"`
	Title   string   `json:"title"`
	Why     string   `json:"why"`
	Options []Option `json:"options"`
	Answer  string   `json:"answer,omitempty"`
}

// Choices are what the person decided in the review.
type Choices struct {
	LeaveOut []string          `json:"leave_out"`
	Answers  map[string]string `json:"answers"`
}

// Review is what a restore would do.
type Review struct {
	Backup       Info                 `json:"backup"`
	Packrat      string               `json:"packrat"`      // that made it
	Distribution string               `json:"distribution"` // of the old system
	Here         string               `json:"here"`         // this one's
	Groups       []Group              `json:"groups"`
	Questions    []Question           `json:"questions"`
	Open         int                  `json:"open"` // questions without an answer
	Network      []restic.MachinePort `json:"network"`
	Unknown      []string             `json:"unknown"` // what the backup couldn't say
	// Packages are the tools installed first, for what comes back.
	Packages *Needs `json:"packages,omitempty"`
	Revision string `json:"revision"`
}

// Group finds a group.
func (r *Review) Group(key string) *Group {
	for i := range r.Groups {
		if r.Groups[i].Key == key {
			return &r.Groups[i]
		}
	}
	return nil
}

// Here is the system the backup is restored on, as it is now.
type Here struct {
	Distribution string
	Store        *config.Store
	Pools        []inventory.Pool   // running ZFS pools with their IDs (inventory.ZFSIDs)
	Users        []SysUser          // /etc/passwd
	Groups       []SysUser          // /etc/group (GID in ID)
	SMB          bool               // Samba is installed
	Found        []manage.Candidate // SnapRAID arrays the disk probe found
	Root         string             // "" is this system (tests: a folder)
	Ran          bool               // the pools' step is over: one that isn't here now stays away
}

func (h Here) root() string {
	if h.Root == "" {
		return "/"
	}
	return h.Root
}

// settingsItem is the settings backup among the plans.
const settingsItem = "This NAS's settings"

// SysUser is a user or a group of this system.
type SysUser struct {
	Name string
	ID   int
}

func byName(us []SysUser, n string) (SysUser, bool) {
	i := slices.IndexFunc(us, func(u SysUser) bool { return u.Name == n })
	if i < 0 {
		return SysUser{}, false
	}
	return us[i], true
}

func byID(us []SysUser, id int) (SysUser, bool) {
	i := slices.IndexFunc(us, func(u SysUser) bool { return u.ID == id })
	if i < 0 {
		return SysUser{}, false
	}
	return us[i], true
}

// reviewer works a review out.
type reviewer struct {
	b    *Backup
	h    Here
	c    Choices
	r    *Review
	gone map[string]bool // pools (by name) that won't be here after the restore
	left map[string]bool // users that won't be
	was  config.Restored // what an earlier run paused or turned off
}

// MakeReview works out what restoring the backup would do here. It reads
// both sides' settings and changes nothing.
func MakeReview(b *Backup, h Here, c Choices) (*Review, error) {
	v := &reviewer{b: b, h: h, c: c, gone: map[string]bool{}, left: map[string]bool{}}
	if was, err := h.Store.Restored(); err != nil {
		return nil, err
	} else if was != nil {
		v.was = *was
	}
	v.r = &Review{Backup: b.Info, Packrat: b.Machine.Packrat, Distribution: b.Machine.Distribution, Here: h.Distribution,
		Groups: []Group{}, Questions: []Question{}, Network: b.Machine.Network, Unknown: b.Machine.Unknown}
	if v.r.Network == nil {
		v.r.Network = []restic.MachinePort{}
	}
	if v.r.Unknown == nil {
		v.r.Unknown = []string{}
	}
	for _, f := range []func() error{v.admin, v.pools, v.users, v.shares, v.jobs, v.stacks, v.notify, v.remote, v.others} {
		if err := f(); err != nil {
			return nil, err
		}
	}
	for _, q := range v.r.Questions {
		if q.Answer == "" {
			v.r.Open++
		}
	}
	j, err := json.Marshal(v.r)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(j)
	v.r.Revision = hex.EncodeToString(sum[:])[:16]
	return v.r, nil
}

func (v *reviewer) out(key string) bool { return slices.Contains(v.c.LeaveOut, key) }

// held: remote access an earlier run brought back turned off.
func (v *reviewer) held(kind, name string) bool {
	return slices.Contains(v.was.Off, config.HeldAccess{Kind: kind, Name: name})
}

func (v *reviewer) paused(kind string) bool {
	return slices.ContainsFunc(v.was.Paused, func(p config.PausedJob) bool { return p.Kind == kind })
}

// add files a group that has something in it.
func (v *reviewer) add(g Group) {
	if len(g.Items) == 0 {
		return
	}
	for _, s := range []*[]string{&g.Commands, &g.Files, &g.Notes} {
		if *s == nil {
			*s = []string{}
		}
	}
	if !g.Fixed && v.out(g.Key) {
		g.State = Left
		g.Commands, g.Files = []string{}, []string{}
		for i := range g.Items {
			g.Items[i].State, g.Items[i].Why, g.Items[i].Pool = Left, "", ""
		}
	}
	if g.State == "" {
		g.State = groupState(g.Items)
	}
	v.r.Groups = append(v.r.Groups, g)
}

// groupState is the one its items say together: what needs attention first.
func groupState(items []Item) string {
	for _, s := range []string{Ask, Missing, Waits, Cannot, Differs, Restored, Left} {
		if slices.ContainsFunc(items, func(i Item) bool { return i.State == s }) {
			return s
		}
	}
	return Same
}

// ask adds a question, with the answer given if it's one of the options.
func (v *reviewer) ask(q Question) string {
	if v.out(q.Group) {
		return ""
	}
	a := v.c.Answers[q.ID]
	if slices.ContainsFunc(q.Options, func(o Option) bool { return o.Value == a }) {
		q.Answer = a
	}
	v.r.Questions = append(v.r.Questions, q)
	return q.Answer
}

// ---- Admin logins -------------------------------------------------------

func (v *reviewer) admin() error {
	old, err := v.b.Store.Users()
	if err != nil {
		return err
	}
	now, err := v.h.Store.Users()
	if err != nil {
		return err
	}
	g := Group{Key: GroupAdmin, Title: "Admin login", Files: []string{"/etc/packrat/users.toml"}}
	for _, u := range old {
		it := Item{Kind: "admin", Name: u.Name, State: Restored, Why: "with its password"}
		if u.TOTPSecret != "" {
			it.Why = "with its password and two-factor code"
		}
		if i := slices.IndexFunc(now, func(x config.User) bool { return x.Name == u.Name }); i >= 0 {
			it.State, it.Why = Same, ""
			if now[i] != u {
				it.State, it.Why = Differs, "this NAS's own password stays"
			}
		}
		g.Items = append(g.Items, it)
	}
	v.add(g)
	return nil
}

// ---- Pools --------------------------------------------------------------

// machinePool is a pool's description in the backup, by its record.
func (b *Backup) machinePool(rec config.ManagedPool) (restic.MachinePool, bool) {
	for _, p := range b.Machine.Pools {
		if p.Engine == rec.Engine && (rec.UUID != "" && strings.EqualFold(p.UUID, rec.UUID) || p.Name == rec.Name) {
			return p, true
		}
	}
	return restic.MachinePool{}, false
}

// findPool is the pool of the backup among this system's: by its UUID, or
// for SnapRAID, which has none, by its name.
func findPool(pools []inventory.Pool, rec config.ManagedPool, was restic.MachinePool) (inventory.Pool, bool) {
	id := was.UUID
	if id == "" {
		id = rec.UUID
	}
	for _, p := range pools {
		if p.Engine != rec.Engine {
			continue
		}
		if id != "" && p.UUID != "" {
			if strings.EqualFold(p.UUID, id) {
				return p, true
			}
			continue
		}
		if id == "" && rec.Engine == "snapraid" && p.Name == rec.Name {
			return p, true
		}
	}
	return inventory.Pool{}, false
}

// findSnap finds a SnapRAID pool's disks among those the disk probe looked
// into, by their filesystems' UUIDs: gone are the ones that aren't here.
func findSnap(found []manage.Candidate, rec config.ManagedPool) (c manage.Candidate, gone int, ok bool) {
	gone = len(rec.Disks)
	for _, x := range found {
		n := 0
		for _, d := range rec.Disks {
			if d.UUID != "" && slices.ContainsFunc(x.SnapRAID.Filesystems, func(f manage.ProbedFS) bool { return strings.EqualFold(f.UUID, d.UUID) }) {
				n++
			}
		}
		if n > 0 && len(rec.Disks)-n < gone {
			c, gone, ok = x, len(rec.Disks)-n, true
		}
	}
	return c, gone, ok
}

// OtherSystem: the system that used the pool last never let go of it, and
// may still be running.
func OtherSystem(p inventory.Pool) bool {
	return p.Engine == "zfs" && !p.Imported && p.NotExported
}

func (v *reviewer) pools() error {
	recs, err := v.b.Store.Pools()
	if err != nil {
		return err
	}
	mine, err := v.h.Store.Pools()
	if err != nil {
		return err
	}
	g := Group{Key: GroupPools, Title: "Pools", Files: []string{"/etc/packrat/pools.toml"}}
	for _, rec := range recs {
		was, _ := v.b.machinePool(rec)
		it := Item{Kind: "pool", Name: rec.Name, State: Restored, Why: "imported as it is"}
		p, ok := findPool(v.h.Pools, rec, was)
		snapGone := 0
		if !ok && rec.Engine == "snapraid" {
			var c manage.Candidate
			var some bool
			if c, snapGone, some = findSnap(v.h.Found, rec); some && snapGone == 0 {
				p, ok = c.Pool, true
			} else if !some {
				snapGone = 0
			}
		}
		managed := slices.ContainsFunc(mine, func(m config.ManagedPool) bool { return ok && m.Is(p.ID, p.Engine, p.UUID) })
		switch {
		case !ok:
			it.State, it.Why = Missing, "none of its disks was found"
			if n := len(was.Disks); n > 0 {
				it.Why = fmt.Sprintf("its %d disks weren't found", n)
			}
			if was.UUID == "" && rec.UUID == "" && rec.Engine != "snapraid" {
				it.Why = "the backup doesn't say its ID, so it can't be told from another: import it under Storage"
			}
			if snapGone > 0 {
				it.Why = fmt.Sprintf("%d of its %d disks weren't found", snapGone, len(rec.Disks))
			} else if rec.Engine == "snapraid" && len(rec.Disks) == 0 {
				it.Why = "the backup doesn't say which disks it had: import it under Storage"
			}
		case managed && p.Imported:
			it.State, it.Why = Same, ""
		case p.Imported:
			it.Why = "it is running already: Packrat manages it again"
		case OtherSystem(p):
			a := v.ask(Question{ID: "force:" + rec.Name, Group: GroupPools, Title: rec.Name + " was last used by the old NAS, which never let go of it",
				Why: "Two systems using one pool at the same time destroy it. Make sure the old NAS is off, or no longer has these disks, before you go on.",
				Options: []Option{{"yes", "The old NAS is off: import " + rec.Name + " here"},
					{"no", "Leave " + rec.Name + " out for now. What is on it waits"}}})
			switch a {
			case "yes":
				it.Why = "imported with force: you said the old NAS is off"
			case "no":
				it.State, it.Why = Left, ""
			default:
				it.State, it.Why = Ask, "last used by the old NAS"
			}
		}
		// what is on it must not be made on the system disk instead
		if v.h.Ran && ok && !p.Imported && it.State != Left {
			it.State, it.Why = Missing, "it wasn't imported"
		}
		if v.out(GroupPools) && it.State != Same && (!ok || !p.Imported) || it.State == Missing || it.State == Left {
			v.gone[rec.Name] = true
		}
		g.Items = append(g.Items, it)
	}
	// pools that ran there without Packrat managing them: there's no record
	// to bring back, but what is on them waits all the same
	for _, was := range v.b.Machine.Pools {
		rec := config.ManagedPool{Name: was.Name, Engine: was.Engine, UUID: was.UUID}
		if slices.ContainsFunc(recs, func(r config.ManagedPool) bool {
			m, ok := v.b.machinePool(r)
			return ok && m.Name == was.Name && m.Engine == was.Engine
		}) || was.Mountpoint == "" {
			continue
		}
		it := Item{Kind: "unmanaged", Name: was.Name, State: Missing, Why: "Packrat didn't manage it: import it under Storage, if its disks are here"}
		if p, ok := findPool(v.h.Pools, rec, was); ok && p.Imported && p.Mountpoint != "" {
			it.State, it.Why = Same, ""
		} else {
			v.gone[was.Name] = true
		}
		g.Items = append(g.Items, it)
	}
	g.Notes = []string{"No pool is created or formatted."}
	v.add(g)
	return nil
}

// poolOf is the pool a folder of the old NAS was on ("" for the system disk).
func (v *reviewer) poolOf(dir string) string {
	best, name := 0, ""
	for _, p := range v.b.Machine.Pools {
		for _, m := range append([]string{p.Mountpoint}, p.Mounts...) {
			if len(m) > max(best, 1) && (dir == m || strings.HasPrefix(dir, m+"/")) {
				best, name = len(m), p.Name
			}
		}
	}
	return name
}

// waits marks an item whose pools (by folder or dataset) aren't here.
func (v *reviewer) waits(it *Item, places ...string) {
	for _, p := range places {
		pool := ""
		if path.IsAbs(p) {
			pool = v.poolOf(p)
		} else {
			pool, _, _ = strings.Cut(p, "/")
		}
		if v.gone[pool] {
			it.State, it.Pool, it.Why = Waits, pool, "waits for "+pool
			return
		}
	}
}

// ---- Users --------------------------------------------------------------

// firstMoved is where a user of this system goes whose number a restored
// one needs.
const firstMoved = 1900

// Move gives a user of this system another number.
type Move struct {
	Name     string
	From, To int
	Group    bool // it has a group of its own with that number
}

// Moves are the users that give up their number, as answered.
func (r *Review) Moves(h Here) []Move {
	var out []Move
	for _, q := range r.Questions {
		if to, ok := strings.CutPrefix(q.Answer, "move:"); ok {
			name, n, _ := strings.Cut(to, ":")
			u, _ := byName(h.Users, name)
			g, has := byName(h.Groups, name)
			id, _ := strconv.Atoi(n)
			out = append(out, Move{Name: name, From: u.ID, To: id, Group: has && g.ID == u.ID})
		}
	}
	return out
}

func (v *reviewer) free(taken map[int]bool) int {
	for n := firstMoved; ; n++ {
		_, u := byID(v.h.Users, n)
		_, g := byID(v.h.Groups, n)
		if !u && !g && !taken[n] {
			taken[n] = true
			return n
		}
	}
}

func (v *reviewer) users() error {
	accs, grps, err := v.b.Store.Accounts()
	if err != nil {
		return err
	}
	now, nowG, err := v.h.Store.Accounts()
	if err != nil {
		return err
	}
	taken := map[int]bool{}
	for _, a := range accs {
		taken[a.UID], taken[a.GID] = true, true
	}
	for _, x := range grps {
		taken[x.GID] = true
	}
	g := Group{Key: GroupUsers, Title: "Users and groups", Files: []string{"/etc/packrat/users.toml"}}
	for _, x := range grps {
		it := Item{Kind: "group", Name: x.Name, State: Restored, Why: fmt.Sprintf("with its number, %d", x.GID)}
		here, ok := byName(v.h.Groups, x.Name)
		other, used := byID(v.h.Groups, x.GID)
		switch {
		case ok && here.ID == x.GID && slices.ContainsFunc(nowG, func(n config.Group) bool { return n.Name == x.Name }):
			it.State, it.Why = Same, ""
		case ok && here.ID == x.GID:
			it.Why = "it's here with the same number: Packrat manages it again"
		case ok:
			it.State, it.Why = Differs, fmt.Sprintf("it's here with number %d instead of %d: files on your pools keep the old number", here.ID, x.GID)
		case used:
			it.State, it.Why = Cannot, fmt.Sprintf("its number, %d, belongs to %s here", x.GID, other.Name)
		default:
			g.Commands = append(g.Commands, fmt.Sprintf("groupadd --gid %d %s", x.GID, x.Name))
		}
		g.Items = append(g.Items, it)
	}
	smb, smbCmds := 0, []string(nil)
	for _, a := range accs {
		it := Item{Kind: "user", Name: a.Name, State: Restored, Why: fmt.Sprintf("with number %d", a.UID)}
		here, ok := byName(v.h.Users, a.Name)
		other, used := byID(v.h.Users, a.UID)
		if !used {
			other, used = byID(v.h.Groups, a.GID)
			used = used && other.Name != a.Name
		}
		switch {
		case ok && here.ID == a.UID && slices.ContainsFunc(now, func(n config.Account) bool { return n.Name == a.Name }):
			it.State, it.Why = Same, ""
		case ok && here.ID == a.UID:
			it.Why = "already on this system with the same number: Packrat manages it again"
		case ok:
			it.State, it.Why = Differs, fmt.Sprintf("it's here with number %d instead of %d: files on your pools keep the old number", here.ID, a.UID)
		case used && !v.movable(other, now, nowG):
			it.State, it.Why = Cannot, fmt.Sprintf("its number, %d, belongs to %s here", a.UID, other.Name)
			v.left[a.Name] = true
		case used:
			to := v.free(taken)
			ans := v.ask(Question{ID: "uid:" + a.Name, Group: GroupUsers,
				Title: fmt.Sprintf("%s had number %d, and here it belongs to %s", a.Name, a.UID, other.Name),
				Why:   "Files on your pools belong to numbers, not names. Choose before you go on.",
				Options: []Option{{fmt.Sprintf("move:%s:%d", other.Name, to), fmt.Sprintf("Give %s number %d here, with its home folder, and %s %d again", other.Name, to, a.Name, a.UID)},
					{"leave", fmt.Sprintf("Leave %s out for now. The files keep number %d, so here they'd belong to %s", a.Name, a.UID, other.Name)}}})
			switch {
			case ans == "":
				it.State, it.Why = Ask, "its number belongs to "+other.Name+" here"
			case ans == "leave":
				it.State, it.Why = Left, ""
				v.left[a.Name] = true
			default:
				g.Commands = append(g.Commands, commands(MoveSteps(v.r.Moves(v.h)[len(v.r.Moves(v.h))-1]))...)
			}
		}
		if it.State == Restored && !ok {
			g.Commands = append(g.Commands, fmt.Sprintf("groupadd --gid %d %s", a.GID, a.Name), fmt.Sprintf("useradd --uid %d --gid %d … %s", a.UID, a.GID, a.Name))
		}
		if a.SMB && it.State == Restored {
			smb++
			smbCmds = append(smbCmds, strings.Join(sys.SambaImport(a.Name), " "))
		}
		if v.out(GroupUsers) && !ok {
			v.left[a.Name] = true
		}
		g.Items = append(g.Items, it)
	}
	if smb > 0 {
		g.Commands = append(g.Commands, smbCmds...)
		g.Notes = append(g.Notes, "SMB passwords come back too: nobody has to choose a new one.")
		if !v.h.SMB {
			g.Notes = append(g.Notes, "Installs Samba, which keeps them.")
		}
	}
	v.add(g)
	return nil
}

// movable: a user of this system that may get another number: one people
// made (or the cloud image did), that Packrat doesn't manage.
func (v *reviewer) movable(u SysUser, accs []config.Account, grps []config.Group) bool {
	_, isUser := byName(v.h.Users, u.Name)
	return isUser && sys.AccountName(u.Name) && u.ID >= 1000 &&
		!slices.ContainsFunc(accs, func(a config.Account) bool { return a.Name == u.Name }) &&
		!slices.ContainsFunc(grps, func(g config.Group) bool { return g.Name == u.Name })
}

// MoveSteps are the commands that give a user another number.
func MoveSteps(m Move) [][]string {
	to, from := strconv.Itoa(m.To), strconv.Itoa(m.From)
	out := [][]string{}
	if m.Group {
		out = append(out, []string{"groupmod", "--gid", to, m.Name})
	}
	out = append(out, []string{"usermod", "--uid", to, m.Name}) // its home folder's files too
	if m.Group {
		out = append(out, []string{"chown", "--recursive", "--no-dereference", "--from=:" + from, ":" + to, "/home/" + m.Name})
	}
	return out
}

func commands(steps [][]string) []string {
	var out []string
	for _, s := range steps {
		out = append(out, strings.Join(s, " "))
	}
	return out
}

// ---- Shares -------------------------------------------------------------

func (v *reviewer) shares() error {
	old, err := v.b.Store.Shares()
	if err != nil {
		return err
	}
	now, err := v.h.Store.Shares()
	if err != nil {
		return err
	}
	g := Group{Key: GroupShares, Title: "Shares", Files: []string{"/etc/packrat/shares.toml"}}
	smb, nfs := false, false
	for _, s := range old.Shares {
		it := Item{Kind: "share", Name: s.Name, State: Restored}
		if i := slices.IndexFunc(now.Shares, func(x config.Share) bool { return strings.EqualFold(x.Name, s.Name) || x.Path == s.Path }); i >= 0 {
			it.State = Same
			if !sameJSON(now.Shares[i], s) {
				it.State, it.Why = Differs, "this NAS's own stays as it is"
			}
		} else {
			v.waits(&it, s.Path)
			if it.State == Restored {
				smb, nfs = smb || s.SMB.On, nfs || s.NFS.On
				var who []string
				for n := range s.Access {
					if v.left[n] {
						who = append(who, n)
					}
				}
				if len(who) > 0 {
					slices.Sort(who)
					it.Why = "without " + strings.Join(who, ", ") + ", who isn't restored"
				}
			}
		}
		g.Items = append(g.Items, it)
	}
	if smb {
		g.Files = append(g.Files, "/etc/samba/smb.conf")
	}
	if nfs {
		g.Files = append(g.Files, "/etc/exports")
	}
	if smb || nfs {
		g.Notes = append(g.Notes, "Installs what the shares need, and opens the firewall for them.")
	}
	v.add(g)
	return nil
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// ---- Plans, jobs and schedules --------------------------------------------

func (v *reviewer) jobs() error {
	old, err := v.b.Store.Backups()
	if err != nil {
		return err
	}
	now, err := v.h.Store.Backups()
	if err != nil {
		return err
	}
	oldS, err := v.b.Store.Syncs()
	if err != nil {
		return err
	}
	nowS, err := v.h.Store.Syncs()
	if err != nil {
		return err
	}
	g := Group{Key: GroupJobs, Title: "Backup plans and sync jobs", Files: []string{"/etc/packrat/backups.toml", "/etc/packrat/syncs.toml"},
		Notes: []string{"All of them come back paused. Nothing runs until you press Resume."}}
	// what waits for a pool takes along what uses it: a plan without its
	// repository, or without the job it runs after
	repoAt := map[string]string{}
	for _, r := range old.Repos {
		if _, here := now.Repo(r.Name); !here && r.Repo.Kind == "local" {
			repoAt[r.Name] = r.Repo.Path
		}
	}
	jobAt := map[string][]string{}
	for _, j := range oldS.Rclone {
		for _, d := range []string{j.From, j.To} {
			if path.IsAbs(d) {
				jobAt[j.Name] = append(jobAt[j.Name], d)
			}
		}
	}
	linkedTo := map[string]string{} // replication plans to a linked system
	add := func(kind, name string, on, here bool, places ...string) {
		it := Item{Kind: kind, Name: name, State: Restored, Why: "paused"}
		if !on {
			it.Why = "it was off, and stays off"
		} else if kind == "replication" || kind == "bisync" {
			it.Why = "turned off: it must not run on two systems"
		}
		if sy := linkedTo[name]; sy != "" && kind == "replication" {
			it.Why += ", and " + sy + " has to be linked again first"
		}
		if here {
			it.State, it.Why = Same, "this NAS has one called that: it stays as it is"
		} else {
			v.waits(&it, places...)
		}
		g.Items = append(g.Items, it)
	}
	for _, p := range old.Snapshots {
		add("snapshot", p.Name, p.Enabled, slices.ContainsFunc(now.Snapshots, func(x config.SnapshotPlan) bool { return x.Name == p.Name }), append(slices.Clone(p.Datasets), p.Subvolumes...)...)
	}
	for _, r := range old.Repos {
		it := Item{Kind: "repository", Name: r.Name, State: Restored, Why: "a repository, with its password and keys"}
		if _, ok := now.Repo(r.Name); ok {
			it.State, it.Why = Same, "this NAS has one called that: it stays as it is"
		} else if r.Repo.Kind == "local" {
			v.waits(&it, r.Repo.Path)
		}
		g.Items = append(g.Items, it)
	}
	for _, p := range old.Restic {
		add("restic", p.Name, p.Enabled, slices.ContainsFunc(now.Restic, func(x config.ResticPlan) bool { return x.Name == p.Name }),
			slices.Concat(p.Sources, []string{repoAt[p.Repository]}, jobAt[p.After])...)
	}
	for _, c := range old.Copies {
		add("restic-copy", c.Name, c.Enabled, slices.ContainsFunc(now.Copies, func(x config.ResticCopy) bool { return x.Name == c.Name }), repoAt[c.From], repoAt[c.To])
	}
	for _, p := range old.Replication {
		places := slices.Clone(p.Sources())
		if p.Target.Kind == "local" {
			places = append(places, p.Target.Place())
		}
		if p.Target.Kind == "linked" {
			linkedTo[p.Name] = p.Target.System
		}
		add("replication", p.Name, p.Enabled, slices.ContainsFunc(now.Replication, func(x config.ReplicationPlan) bool { return x.Name == p.Name }), places...)
	}
	for _, j := range oldS.Rsync {
		add("rsync", j.Name, j.Enabled, slices.ContainsFunc(nowS.Rsync, func(x config.RsyncJob) bool { return x.Name == j.Name }), j.Local)
	}
	for _, j := range oldS.Rclone {
		kind := "rclone"
		if j.Mode == "bisync" {
			kind = "bisync"
		}
		add(kind, j.Name, j.Enabled, slices.ContainsFunc(nowS.Rclone, func(x config.RcloneJob) bool { return x.Name == j.Name }), jobAt[j.Name]...)
	}
	if old.Settings != nil {
		var places []string
		for _, n := range old.Settings.Repositories {
			places = append(places, repoAt[n])
		}
		add("settings", settingsItem, true, now.Settings != nil || v.paused("settings"), places...)
	}
	v.add(g)
	return nil
}

// ---- Stacks -------------------------------------------------------------

func (v *reviewer) stacks() error {
	old, err := v.b.Store.Stacks()
	if err != nil {
		return err
	}
	now, err := v.h.Store.Stacks()
	if err != nil {
		return err
	}
	g := Group{Key: GroupStacks, Title: "Stacks", Files: []string{"/etc/packrat/stacks.toml"},
		Notes: []string{"No stack is started. Their containers' data comes back with your pools, or from your own backups."}}
	for _, s := range old.Stacks {
		it := Item{Kind: "stack", Name: s.Name, State: Restored, Why: "in " + s.Dir}
		if slices.ContainsFunc(now.Stacks, func(x config.Stack) bool { return x.Name == s.Name }) {
			it.State, it.Why = Same, ""
		} else {
			v.waits(&it, s.Dir)
			if i := slices.IndexFunc(v.b.Machine.Stacks, func(m restic.MachineStack) bool { return m.Name == s.Name }); i >= 0 && it.State == Restored {
				it.Why = "its files go back to " + s.Dir
				if n := len(v.b.Machine.Stacks[i].LeftOut); n > 0 {
					it.Why += fmt.Sprintf("; %d large files weren't in the backup", n)
				}
				for _, p := range v.b.Machine.Stacks[i].Files {
					g.Files = append(g.Files, p)
				}
			}
		}
		g.Items = append(g.Items, it)
	}
	slices.Sort(g.Files)
	v.add(g)
	return nil
}

// ---- Notifications, maintenance, updates ------------------------------------

func (b *Backup) has(name string) bool {
	return exists(b.Path("/etc/packrat/" + name))
}

func (v *reviewer) notify() error {
	g := Group{Key: GroupNotify, Title: "Notifications and maintenance"}
	for _, f := range []struct{ file, name, why string }{
		{"notifications.toml", "Notifications", "where alerts go, and which ones"},
		{"apps.toml", "Apps", ""},
		{"enclosure.toml", "Drive bays", ""},
		{"spindown.toml", "Spin-down", "when idle disks sleep"},
	} {
		if !v.b.has(f.file) {
			continue
		}
		it := Item{Kind: "file", Name: f.name, State: Restored, Why: f.why}
		if exists(v.h.Store.Dir + "/" + f.file) {
			it.State, it.Why = Differs, "this NAS's own stay as they are"
			if sameFile(v.b.Path("/etc/packrat/"+f.file), v.h.Store.Dir+"/"+f.file) {
				it.State, it.Why = Same, ""
			}
		} else {
			g.Files = append(g.Files, "/etc/packrat/"+f.file)
		}
		g.Items = append(g.Items, it)
	}
	for _, f := range []struct{ kind, name, file, why string }{
		{"smart", "Disk tests", "maintenance.toml", "SMART tests: paused"},
		{"updates", "Updates", "updates.toml", "automatic updates: paused"},
	} {
		it := Item{Kind: f.kind, Name: f.name, State: Restored, Why: f.why}
		switch {
		case v.paused(f.kind):
			it.State, it.Why = Same, "paused"
		case f.kind == "smart" && v.was.DiskTests:
			it.State, it.Why = Same, ""
		case exists(v.h.Store.Dir+"/"+f.file) && !(f.kind == "smart" && v.paused("maintenance")):
			it.State, it.Why = Differs, "this NAS's own stay as they are"
			if sameFile(v.b.Path("/etc/packrat/"+f.file), v.h.Store.Dir+"/"+f.file) {
				it.State, it.Why = Same, ""
			}
		default:
			g.Files = append(g.Files, "/etc/packrat/"+f.file)
		}
		g.Items = append(g.Items, it)
	}
	look := Item{Kind: "look", Name: "Theme and desktops", State: Restored}
	if m, err := missing(v.b, v.h.root(), lookDirs...); err != nil {
		return err
	} else if len(m) == 0 {
		look.State = Same
	}
	g.Items = append(g.Items, look)
	if v.b.has("systems.toml") {
		g.Items = append(g.Items, Item{Kind: "systems", Name: "Linked systems", State: Cannot, Why: "link them again: they know this NAS by its old certificate"})
	}
	if v.b.has("copies.toml") {
		g.Items = append(g.Items, Item{Kind: "copies", Name: "Copies from other systems", State: Cannot, Why: "allow each system again in System › Systems once it's linked: the copies on the pool are still there"})
	}
	if v.b.has("computers.toml") {
		g.Items = append(g.Items, Item{Kind: "computers", Name: "Other computers' backups", State: Cannot, Why: "turn the restic server on again under Backups › Other computers, then add each computer under its old name: the backups on the pool are still there, and each gets a new login"})
	}
	if v.b.has("beszel.toml") {
		g.Items = append(g.Items, Item{Kind: "beszel", Name: "Beszel agent", State: Cannot, Why: "connect it again under System › Beszel agent, with its token from Beszel"})
	}
	v.add(g)
	return nil
}

// lookDirs hold how Packrat looks: desktops, and the pictures on them.
var lookDirs = []string{"/etc/packrat/desktops", "/var/lib/packrat/wallpapers", "/var/lib/packrat/icons"}

// missing lists the backup's files in dirs that aren't under root.
func missing(b *Backup, root string, dirs ...string) ([]string, error) {
	var out []string
	for _, d := range dirs {
		err := filepath.WalkDir(b.Path(d), func(p string, e fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || e.IsDir() {
				return err
			}
			rel, err := filepath.Rel(b.Dir, p)
			if err == nil && !exists(filepath.Join(root, rel)) {
				out = append(out, "/"+rel)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ---- Remote access --------------------------------------------------------

func (v *reviewer) remote() error {
	g := Group{Key: GroupRemote, Title: "Remote access and names",
		Notes: []string{"All of it comes back turned off: with the old NAS still running, both would answer to the same names and keys."}}
	add := func(kind, name string, old, here bool) {
		if !old {
			return
		}
		it := Item{Kind: kind, Name: name, State: Restored, Why: "turned off"}
		if v.held(kind, name) {
			it.State = Same
		} else if here {
			it.State, it.Why = Differs, "this NAS's own stays as it is"
		}
		g.Items = append(g.Items, it)
	}
	od, err := v.b.Store.DDNS()
	if err != nil {
		return err
	}
	nd, err := v.h.Store.DDNS()
	if err != nil {
		return err
	}
	add("ddns", "Dynamic DNS", od != nil, nd != nil)
	ow, err := v.b.Store.WireGuard()
	if err != nil {
		return err
	}
	nw, err := v.h.Store.WireGuard()
	if err != nil {
		return err
	}
	add("wireguard", "WireGuard", ow != nil, nw != nil)
	oc, err := v.b.Store.WGConnections()
	if err != nil {
		return err
	}
	nc, err := v.h.Store.WGConnections()
	if err != nil {
		return err
	}
	for _, c := range oc {
		add("wg-connection", c.Name, true, slices.ContainsFunc(nc, func(x config.WGConnection) bool { return x.Name == c.Name || x.Interface == c.Interface }))
	}
	op, err := v.b.Store.Pangolin()
	if err != nil {
		return err
	}
	np, err := v.h.Store.Pangolin()
	if err != nil {
		return err
	}
	add("pangolin", "Pangolin", op != nil, np != nil)
	ox, err := v.b.Store.Proxy()
	if err != nil {
		return err
	}
	nx, err := v.h.Store.Proxy()
	if err != nil {
		return err
	}
	add("proxy", "Reverse proxy", ox.On || len(ox.Routes) > 0, nx.On || len(nx.Routes) > 0)
	v.add(g)
	return nil
}

// ---- What a restore doesn't do ----------------------------------------------

func (v *reviewer) others() error {
	g := Group{Key: GroupNet, Title: "Network", State: Cannot, Fixed: true,
		Notes: []string{"This system keeps the address it has. The old settings are listed afterwards, to set by hand."}}
	for _, p := range v.b.Machine.Network {
		g.Items = append(g.Items, Item{Kind: "port", Name: p.Name, State: Cannot, Why: "not changed"})
	}
	v.add(g)
	if slices.ContainsFunc(v.b.Machine.Network, func(p restic.MachinePort) bool { return strings.HasPrefix(p.Name, "tailscale") }) {
		v.add(Group{Key: GroupTail, Title: "Tailscale", State: Cannot, Fixed: true,
			Items: []Item{{Kind: "tailscale", Name: "Tailscale", State: Cannot, Why: "sign in again afterwards: its keys belong to the old system"}}})
	}
	return nil
}
