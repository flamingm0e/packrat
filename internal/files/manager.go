package files

// The packratd side of Files: which shares a user may open (places),
// starting the helper with that user's IDs, ZFS snapshots for "view as
// of" and earlier versions, and emptying recycle bins after 14 days.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"packrat/internal/shares"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Place is somewhere Files can open: a share, an rclone remote, or (for
// admins) a pool or a disk mounted outside a pool.
type Place struct {
	// ID names it in requests: a share's name, "remote:NAME" (#122),
	// "pool/NAME" or "disk/NAME".
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"` // share, remote, pool, disk
	Root string `json:"root"` // the share's folder; a pool's or disk's mount point
	// Pool: the pool a share is on, or a pool's own name; a disk's device
	// name (sdj). Engine: the pool's engine; a disk's filesystem.
	Pool   string `json:"pool,omitempty"`
	Engine string `json:"engine,omitempty"`
	// Snapshots: the folder is on ZFS, so earlier versions can be shown.
	Snapshots bool `json:"snapshots"`
	// CanWrite: the person opening it may change it (their access to the
	// share is rw, or they're an admin), so Files offers writing (#271).
	CanWrite bool `json:"can_write"`
	// MountReadOnly: a pool or disk mounted read-only, so nothing in it
	// can change.
	MountReadOnly bool `json:"mount_read_only,omitempty"`
	// Free: the room on a pool or disk, in bytes (admins).
	Free *int64 `json:"free,omitempty"`
	// Access, from the share: user or @group → r | rw; everyone
	Access map[string]string `json:"-"`
}

// Who is the signed-in user.
type Who struct {
	Name  string
	Admin bool // admins see every share and act as root
}

// Manager serves Files.
type Manager struct {
	Host sys.Runner
	// Places lists every share (name, folder, pool, engine, access).
	Places func(ctx context.Context) ([]Place, error)
	// MountList lists the mounted pools and disks (MountPlaces), which
	// admins open too (nil: none).
	MountList func(ctx context.Context) ([]Place, error)
	// Exe is packratd itself (the helper is "packratd files-helper").
	Exe string
	Now func() time.Time
	// Managing says whether Packrat may change the system: in read-only
	// mode the recycle bins aren't purged (#291). nil: managing (tests).
	Managing func() bool
	// BtrfsSnapshots lists the snapshots of the Btrfs subvolume holding a
	// folder, each with the folder inside it (nil: none).
	BtrfsSnapshots func(ctx context.Context, dir string) []Snapshot
	// LookupUID finds a user's UID (nil: the system's accounts; tests).
	LookupUID func(name string) (int, error)
	// GroupsOf names a user's groups (nil: the system's accounts; tests).
	GroupsOf func(name string) []string
	// Credential is the IDs the helper runs with for a share user (nil:
	// the system's accounts; tests, which can't switch users, give their
	// own and nil).
	Credential func(name string) (*syscall.Credential, error)
	// Mountinfo reads /proc/self/mountinfo (nil: the system's; tests).
	Mountinfo func() []byte

	mu    sync.Mutex
	names map[int]string // uid → user name
	gname map[int]string // gid → group name
}

// RecycleDays is how long deleted files stay in a share's recycle bin.
const RecycleDays = 14

// RecycleDir is the recycle bin folder at the top of each share.
const RecycleDir = ".recycle"

var (
	ErrNoPlace = errors.New("no such share, or you can't open it")
	ErrNoSnap  = errors.New("no such snapshot")
)

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// Shares returns the places who may open: every share for an admin; for a
// share user, the shares their access list (or their groups', or
// everyone's) allows.
func (m *Manager) Shares(ctx context.Context, who Who) ([]Place, error) {
	all, err := m.Places(ctx)
	if err != nil {
		return nil, err
	}
	if who.Admin {
		return all, nil
	}
	groups := m.groupsOf(who.Name)
	out := []Place{}
	for _, p := range all {
		if level(p.Access, who.Name, groups) != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

// CanWrite reports whether who may change files in p (upload, new
// folder, rename, delete, restore): what the share allows over SMB, not
// only what Linux permissions on its folder allow, so a Read share stays
// read-only in Files too (#168). Admins act as root.
func (m *Manager) CanWrite(who Who, p Place) bool {
	if p.MountReadOnly {
		return false
	}
	return who.Admin || level(p.Access, who.Name, m.groupsOf(who.Name)) == "rw"
}

// groupsOf names a user's Linux groups.
func (m *Manager) groupsOf(name string) []string {
	if m.GroupsOf != nil {
		return m.GroupsOf(name)
	}
	var out []string
	if u, err := user.Lookup(name); err == nil {
		if ids, err := u.GroupIds(); err == nil {
			for _, id := range ids {
				if g, err := user.LookupGroupId(id); err == nil {
					out = append(out, g.Name)
				}
			}
		}
	}
	return out
}

// level is a user's access to a share, as Samba gives it from the share's
// settings (shares.renderSMB): "rw", "r" or "" (none). Everyone's
// access (with guests, the larger of the two) applies to every user;
// the user's own entry and their groups' add to it. Write needs rw from
// one of them, as in Samba's read only and write list.
func level(a map[string]string, name string, groups []string) string {
	everyone := a["everyone"]
	if g := a["guest"]; g == "r" || g == "rw" {
		everyone = shares.Effective(a)
	}
	lv := ""
	if everyone == "r" || everyone == "rw" {
		lv = everyone
	}
	own := []string{a[name]}
	for _, g := range groups {
		own = append(own, a["@"+g])
	}
	for _, v := range own {
		switch {
		case v == "rw":
			return "rw"
		case v == "r" && lv == "":
			lv = "r"
		}
	}
	return lv
}

// Place finds one of who's places by name: a share, or a pool or disk by
// its id (pool/NAME, disk/NAME; admins only).
func (m *Manager) Place(ctx context.Context, who Who, name string) (Place, error) {
	if IsMountID(name) {
		ms, err := m.Mounts(ctx, who)
		if err != nil {
			return Place{}, err
		}
		for _, p := range ms {
			if p.ID == name {
				return p, nil
			}
		}
		return Place{}, ErrNoPlace
	}
	ps, err := m.Shares(ctx, who)
	if err != nil {
		return Place{}, err
	}
	for _, p := range ps {
		if p.Name == name {
			return p, nil
		}
	}
	return Place{}, ErrNoPlace
}

// HelperError is an error the helper reported (its Code says which kind).
type HelperError struct{ Msg, Code string }

func (e *HelperError) Error() string { return e.Msg }

// Run runs one helper request as who and decodes its JSON answer.
func (m *Manager) Run(ctx context.Context, who Who, q Req, stdin io.Reader) (*Resp, error) {
	var out bytes.Buffer
	if err := m.Stream(ctx, who, q, stdin, &out); err != nil {
		var r Resp
		if json.Unmarshal(out.Bytes(), &r) == nil && r.Error != "" {
			return &r, &HelperError{Msg: r.Error, Code: r.Code}
		}
		return nil, err
	}
	var r Resp
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return nil, fmt.Errorf("files helper: %w", err)
	}
	return &r, nil
}

// Stream runs one helper request as who, its stdout going to w (get, zip).
func (m *Manager) Stream(ctx context.Context, who Who, q Req, stdin io.Reader, w io.Writer) error {
	b, err := json.Marshal(q)
	if err != nil {
		return err
	}
	exe := m.Exe
	if exe == "" {
		exe = "/proc/self/exe"
	}
	cmd := exec.CommandContext(ctx, exe, "files-helper")
	cmd.Env = []string{HelperEnv + "=" + string(b), "PATH=/usr/sbin:/usr/bin"}
	cmd.Stdout, cmd.Stderr = w, io.Discard
	cmd.Dir = "/"
	if !who.Admin {
		lookup := credential
		if m.Credential != nil {
			lookup = m.Credential
		}
		cred, err := lookup(who.Name)
		if err != nil {
			return err
		}
		if cred != nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
		}
	}
	if stdin == nil {
		return cmd.Run()
	}
	return feed(cmd, stdin)
}

// readErr remembers the error reading the input (an upload's body), as
// opposed to one writing it to the helper.
type readErr struct {
	r   io.Reader
	err error
}

func (e *readErr) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF {
		e.err = err
	}
	return n, err
}

// feed runs cmd with in on its stdin. The helper takes the end of its
// stdin for the end of the upload and commits the file, so an input
// that fails (a browser that went away, a body cut short) must never
// end its stdin: the helper is killed first, and its stdin closed only
// once it's gone. A failed upload leaves no file, and the file it was
// to replace as it was (#166).
func feed(cmd *exec.Cmd, in io.Reader) error {
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdin = pr
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		return err
	}
	pr.Close() // the helper has its own copy
	src := &readErr{r: in}
	failed := make(chan error, 1)
	go func() {
		io.Copy(pw, src) //nolint:errcheck // a write error: the helper stopped reading, and its answer says why
		if src.err != nil {
			failed <- src.err  // first, so it's there when Wait returns
			cmd.Process.Kill() //nolint:errcheck
			return             // stdin stays open until the helper is gone
		}
		pw.Close()
		failed <- nil
	}()
	werr := cmd.Wait()
	pw.Close() // the helper is gone (or never read its input)
	select {
	case err := <-failed:
		if err != nil {
			return fmt.Errorf("reading the upload: %w", err)
		}
	default:
		// the helper answered without reading everything (a refusal):
		// its answer stands; the copy ends with the request
	}
	return werr
}

// credential is a share user's UID, GID and groups. Packrat never runs
// the helper as root for a share user.
func credential(name string) (*syscall.Credential, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return nil, fmt.Errorf("no Linux account %s: %w", name, err)
	}
	uid, _ := strconv.ParseUint(u.Uid, 10, 32)
	gid, _ := strconv.ParseUint(u.Gid, 10, 32)
	if uid == 0 {
		return nil, errors.New("Files never acts as root for a share user")
	}
	c := &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	if ids, err := u.GroupIds(); err == nil {
		for _, id := range ids {
			if g, err := strconv.ParseUint(id, 10, 32); err == nil && g != 0 {
				c.Groups = append(c.Groups, uint32(g))
			}
		}
	}
	return c, nil
}

// Names turns owner IDs into user and group names ("robin:family").
func (m *Manager) Names(uid, gid int) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.names == nil {
		m.names, m.gname = map[int]string{}, map[int]string{}
	}
	un, ok := m.names[uid]
	if !ok {
		un = strconv.Itoa(uid)
		if u, err := user.LookupId(un); err == nil {
			un = u.Username
		}
		m.names[uid] = un
	}
	gn, ok := m.gname[gid]
	if !ok {
		gn = strconv.Itoa(gid)
		if g, err := user.LookupGroupId(gn); err == nil {
			gn = g.Name
		}
		m.gname[gid] = gn
	}
	return un + ":" + gn
}

// Snapshot is one ZFS snapshot of the dataset a folder of a share is on.
type Snapshot struct {
	ID    string    `json:"id"` // the snapshot's name after @
	Taken time.Time `json:"taken"`
	root  string    // the share's folder inside it, or the dataset's own
	// under is where the dataset is mounted inside the share, when it is a
	// dataset below the share's folder: root is then the dataset's own top,
	// so a path in the share loses this much to become a path in root.
	under string
}

// NewSnapshot is a snapshot whose copy of the share's folder is at root
// (for BtrfsSnapshots).
func NewSnapshot(id string, taken time.Time, root string) Snapshot {
	return Snapshot{ID: id, Taken: taken.UTC(), root: root}
}

// in is rel, a path in the share, as a path under the snapshot's root.
func (s Snapshot) in(rel string) string {
	rel = path.Clean("/" + rel)[1:]
	if s.under == "" {
		return rel
	}
	return strings.TrimPrefix(strings.TrimPrefix(rel, s.under), "/")
}

// dataset finds the ZFS dataset holding dir (the deepest mount point).
func (m *Manager) dataset(ctx context.Context, dir string) (name, mount string) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-H", "-t", "filesystem", "-o", "name,mountpoint")
	if err != nil {
		return "", ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 2 || !strings.HasPrefix(f[1], "/") {
			continue
		}
		mp := path.Clean(f[1])
		if (dir == mp || mp == "/" || strings.HasPrefix(dir, mp+"/")) && len(mp) > len(mount) {
			name, mount = f[0], mp
		}
	}
	return name, mount
}

// Snapshots lists the snapshots that hold a folder of a share (rel; ""
// is the share's own folder), newest first. They are the snapshots of the
// dataset that folder is on, which isn't always the share's: a share on
// NASPool reaches NASPool/apps/dockge too, and a snapshot of a dataset
// never holds the datasets inside it.
func (m *Manager) Snapshots(ctx context.Context, p Place, rel string) []Snapshot {
	_, snaps := m.snapshots(ctx, p, rel)
	return snaps
}

// snapshots is Snapshots with the dataset's name ("" on Btrfs).
func (m *Manager) snapshots(ctx context.Context, p Place, rel string) (string, []Snapshot) {
	root := path.Clean(p.Root)
	ds, mp := m.dataset(ctx, path.Join(root, path.Clean("/"+rel)))
	if ds == "" {
		if m.BtrfsSnapshots != nil {
			snaps := m.BtrfsSnapshots(ctx, root)
			slices.SortFunc(snaps, func(a, b Snapshot) int { return b.Taken.Compare(a.Taken) })
			return "", snaps
		}
		return "", []Snapshot{}
	}
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-t", "snapshot", "-d", "1", "-o", "name,creation", ds)
	if err != nil {
		return ds, []Snapshot{}
	}
	// the share's folder is in the dataset, or the dataset is in the share
	inside, under := "", ""
	if root == mp || mp == "/" || strings.HasPrefix(root, mp+"/") {
		inside = strings.TrimPrefix(root, mp)
	} else {
		under = strings.TrimPrefix(strings.TrimPrefix(mp, root), "/")
	}
	snaps := []Snapshot{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 2 {
			continue
		}
		_, id, ok := strings.Cut(f[0], "@")
		secs, err := strconv.ParseInt(f[1], 10, 64)
		if !ok || err != nil {
			continue
		}
		snaps = append(snaps, Snapshot{ID: id, Taken: time.Unix(secs, 0).UTC(), root: path.Join(mp, ".zfs/snapshot", id, inside), under: under})
	}
	slices.SortFunc(snaps, func(a, b Snapshot) int { return b.Taken.Compare(a.Taken) })
	return ds, snaps
}

// SnapshotFolder is a folder of a share (rel) as it was in snapshot id:
// the root to read from, and the folder's path in it. The snapshot is one
// of the dataset the folder is on.
func (m *Manager) SnapshotFolder(ctx context.Context, p Place, id, rel string) (root, in string, err error) {
	ds, snaps := m.snapshots(ctx, p, rel)
	for _, s := range snaps {
		if s.ID == id {
			return s.root, s.in(rel), nil
		}
	}
	if ds == "" {
		return "", "", ErrNoSnap
	}
	return "", "", noSnapshot{ds, id}
}

// noSnapshot is ErrNoSnap for a folder on a dataset that has other
// snapshots, or none: it names the dataset.
type noSnapshot struct{ dataset, id string }

func (e noSnapshot) Error() string {
	return e.dataset + ", the dataset this folder is on, has no snapshot " + e.id
}
func (e noSnapshot) Is(target error) bool { return target == ErrNoSnap }

// SnapshotItem is a file or folder of a share (rel) as it was in snapshot
// id, where its folder's listing shows it: in a snapshot of the dataset
// the folder it is in is on. (A dataset mounted in that folder is an empty
// folder there; opening it reads the dataset's own snapshot.)
func (m *Manager) SnapshotItem(ctx context.Context, p Place, id, rel string) (root, in string, err error) {
	rel = path.Clean("/" + rel)[1:]
	root, dir, err := m.SnapshotFolder(ctx, p, id, path.Dir("/" + rel)[1:])
	if err != nil {
		return "", "", err
	}
	return root, path.Join(dir, path.Base("/"+rel)), nil
}

// Version is a file as it was in one snapshot.
type Version struct {
	Snapshot string    `json:"snapshot"`
	Taken    time.Time `json:"taken"`
	State    string    `json:"state"` // same, changed, missing
	Size     int64     `json:"size,omitempty"`
	MTime    time.Time `json:"mtime,omitempty"`
}

// Versions compares a file with its copies in the newest snapshots (at
// most 12) of the dataset its folder is on, each read as who.
func (m *Manager) Versions(ctx context.Context, who Who, p Place, rel string) ([]Version, error) {
	cur, err := m.Run(ctx, who, Req{Op: "stat", Root: p.Root, Path: rel}, nil)
	if err != nil {
		return nil, err
	}
	rel = path.Clean("/" + rel)[1:]
	out := []Version{}
	for i, s := range m.Snapshots(ctx, p, path.Dir("/" + rel)[1:]) {
		if i == 12 {
			break
		}
		v := Version{Snapshot: s.ID, Taken: s.Taken, State: "missing"}
		if r, err := m.Run(ctx, who, Req{Op: "stat", Root: s.root, Path: s.in(rel)}, nil); err == nil && r.Entry != nil {
			v.Size, v.MTime, v.State = r.Entry.Size, r.Entry.MTime, "changed"
			if r.Entry.Size == cur.Entry.Size && r.Entry.MTime.Equal(cur.Entry.MTime) {
				v.State = "same"
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// RecycleFor is the recycle bin folder for one delete by who.
func (m *Manager) RecycleFor(who Who) string {
	n := who.Name
	if who.Admin {
		n = "admin-" + n
	}
	return RecycleDir + "/" + n + "/" + m.now().UTC().Format("20060102-150405")
}

// Purge empties recycle bins: folders deleted more than RecycleDays ago
// (their name is the time of the delete). It runs as root, so it never
// follows a symlink a share user could have planted (#157): .recycle and
// each user's folder in it must be real directories, a user's folder must
// belong to that user (admin-… folders to root), and each is opened on
// its own, so what's deleted stays inside that user's own folder.
func (m *Manager) Purge(ctx context.Context) (int, error) {
	if !m.managing() {
		return 0, nil
	}
	ps, err := m.Places(ctx)
	if err != nil {
		return 0, err
	}
	cut := m.now().UTC().Add(-RecycleDays * 24 * time.Hour)
	mi := m.mountinfo()
	// and the pools' and disks' bins (2026-12-20)
	if m.MountList != nil {
		if ms, err := m.MountList(ctx); err == nil {
			ps = append(ps, ms...)
		}
	}
	n := 0
	done := map[string]bool{}
	for _, p := range ps {
		// the share's bin, and the bin at the top of each dataset mounted
		// inside it, where Files puts what's deleted there (2026-12-19)
		for _, top := range append([]string{path.Clean(p.Root)}, mountsUnder(p.Root, mi)...) {
			if done[top] {
				continue
			}
			done[top] = true
			r, err := os.OpenRoot(top)
			if err != nil {
				continue
			}
			n += m.purgeShare(r, cut)
			r.Close()
		}
	}
	return n, nil
}

func (m *Manager) mountinfo() []byte {
	if m.Mountinfo != nil {
		return m.Mountinfo()
	}
	mi, _ := os.ReadFile("/proc/self/mountinfo")
	return mi
}

// BinTops are the folders of a share with a recycle bin Files may put
// things in, as paths in it: its own folder ("."), and each dataset
// mounted inside it. A pool or disk has those too, and the folder of
// each share inside it, where its deletes there went (2026-12-20).
func (m *Manager) BinTops(ctx context.Context, p Place) []string {
	root := path.Clean(p.Root)
	tops := []string{"."}
	under := mountsUnder(root, m.mountinfo())
	if p.Kind == KindPool || p.Kind == KindDisk {
		if shares, err := m.Places(ctx); err == nil {
			for _, s := range shares {
				if sr := path.Clean(s.Root); strings.HasPrefix(sr, root+"/") && !slices.Contains(under, sr) {
					under = append(under, sr)
				}
			}
		}
	}
	for _, mp := range under {
		tops = append(tops, strings.TrimPrefix(mp, root+"/"))
	}
	return tops
}

// BinUser is whose deletes who may reach in a share's recycle bins: a
// share user only their own; an admin anyone's (want, a bin folder's name
// like robin or admin-alex; "" for everyone's).
func BinUser(who Who, want string) string {
	if !who.Admin {
		return who.Name
	}
	return want
}

// mountsUnder lists the mount points inside root, from
// /proc/self/mountinfo (its fifth field, with \040 for a space and so
// on).
func mountsUnder(root string, mountinfo []byte) []string {
	root = strings.TrimSuffix(root, "/")
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(mountinfo), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		mp := unescapeMount(f[4])
		if strings.HasPrefix(mp, root+"/") && !seen[mp] && !strings.Contains(mp, "/.zfs/") && !strings.Contains(mp, "/"+RecycleDir+"/") {
			seen[mp] = true
			out = append(out, mp)
		}
	}
	return out
}

// unescapeMount undoes mountinfo's octal escapes (\040 is a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func (m *Manager) purgeShare(share *os.Root, cut time.Time) int {
	bins, ok := openDir(share, RecycleDir, -1)
	if !ok {
		return 0
	}
	defer bins.Close()
	users, _ := readNames(bins, ".")
	n := 0
	for _, u := range users {
		uid, ok := m.binOwner(u)
		if !ok {
			continue // not a user's folder (or the user is gone): left alone
		}
		bin, ok := openDir(bins, u, uid)
		if !ok {
			continue
		}
		stamps, _ := readNames(bin, ".")
		for _, s := range stamps {
			stamp := s
			if len(stamp) > 15 && stamp[15] == '-' { // a second delete in that second: …-2
				stamp = stamp[:15]
			}
			t, err := time.Parse("20060102-150405", stamp)
			if err != nil || t.After(cut) {
				continue
			}
			if fi, err := bin.Lstat(s); err != nil || !fi.IsDir() {
				continue // each delete is a folder Files made
			}
			if !m.managing() { // switched to read-only meanwhile
				bin.Close()
				return n
			}
			if err := notMounted(bin, s); err != nil {
				// a dataset that went along with a folder deleted before
				// that was refused: what's in it is live
				slog.Warn("files: a delete stays in the recycle bin", "user", u, "delete", s, "err", err)
				continue
			}
			if bin.RemoveAll(s) == nil {
				n++
			}
		}
		bin.Close()
	}
	return n
}

// binOwner is the UID a user's recycle folder must belong to: root for an
// admin's (admin-NAME, made by the helper running as root), otherwise the
// user it's named after.
func (m *Manager) binOwner(name string) (int, bool) {
	if strings.HasPrefix(name, "admin-") {
		return 0, true
	}
	lookup := m.LookupUID
	if lookup == nil {
		lookup = func(name string) (int, error) {
			u, err := user.Lookup(name)
			if err != nil {
				return 0, err
			}
			return strconv.Atoi(u.Uid)
		}
	}
	uid, err := lookup(name)
	return uid, err == nil
}

// openDir opens name inside r as a Root of its own, only if it's a real
// directory (not a symlink) owned by uid (-1: anyone). The check is made
// on the directory actually opened, so swapping in a symlink between the
// check and the open is caught; once open, the Root stays on that
// directory whatever happens to the name.
func openDir(r *os.Root, name string, uid int) (*os.Root, bool) {
	li, err := r.Lstat(name)
	if err != nil || !li.IsDir() {
		return nil, false
	}
	sub, err := r.OpenRoot(name)
	if err != nil {
		return nil, false
	}
	fi, err := sub.Stat(".")
	if err != nil || !os.SameFile(li, fi) || (uid >= 0 && ownerUID(fi) != uid) {
		sub.Close()
		return nil, false
	}
	return sub, true
}

func ownerUID(fi os.FileInfo) int {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid)
	}
	return -1
}

func readNames(r *os.Root, dir string) ([]string, error) {
	d, err := r.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.Readdirnames(-1)
}

// RunPurge empties recycle bins every 6 hours.
func (m *Manager) managing() bool { return m.Managing == nil || m.Managing() }

func (m *Manager) RunPurge(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(6 * time.Hour):
		}
		m.Purge(ctx) //nolint:errcheck
	}
}

// Level is name's access to a share with this access map: "rw", "r" or
// "" (none), as Samba gives it (WebDAV uses it as Files does).
func (m *Manager) Level(name string, access map[string]string) string {
	return level(access, name, m.groupsOf(name))
}
