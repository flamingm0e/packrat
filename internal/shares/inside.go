package shares

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
	"packrat/internal/treeacl"
	"packrat/internal/tz"
)

// Access inside a share (owner, 2027-01-02): Packrat sets the permissions
// of a share's folder, and what was in it before keeps its own, so a user
// the share lets in may be refused further down. This finds what refuses
// them and, after a review, adds the share's access to it, as a job. It
// only adds, and can be undone.

// InsideRequest asks for the share's access on everything inside it, or
// (undo) for the permissions from before the last time.
type InsideRequest struct {
	Name     string `json:"name"`
	Undo     bool   `json:"undo,omitempty"`
	Revision string `json:"revision,omitempty"`
	// Of is how many files and folders the review looked at, for the job's
	// progress
	Of int `json:"of,omitempty"`
}

// InsidePlan is what would change.
type InsidePlan struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Undo bool   `json:"undo,omitempty"`
	// Problem: it can't be done, and why
	Problem string `json:"problem,omitempty"`
	// Folders and Files are the entries each gets, as setfacl writes them
	Folders string         `json:"folders,omitempty"`
	Files   string         `json:"files,omitempty"`
	Found   *treeacl.Found `json:"found,omitempty"`
	// Summary says what was found in words
	Summary  []string `json:"summary"`
	Warnings []string `json:"warnings,omitempty"`
	Notes    []string `json:"notes,omitempty"`
	Commands []string `json:"commands"`
	Pkr      string   `json:"pkr"`
	// UndoAt is when the last run that can be undone was
	UndoAt   *time.Time `json:"undo_at,omitempty"`
	Revision string     `json:"revision"`

	want treeacl.Want
	opts treeacl.Opts
	file string
}

// Nothing reports whether there is nothing to do.
func (p *InsidePlan) Nothing() bool {
	return p.Problem != "" || (!p.Undo && (p.Found == nil || p.Found.Changes() == 0))
}

// lookup finds an account by its name in the share's access.
func lookup(name string) (treeacl.Who, error) {
	w := treeacl.Who{Name: name}
	id := func(s string) (uint32, error) {
		n, err := strconv.ParseUint(s, 10, 32)
		return uint32(n), err
	}
	if g, ok := strings.CutPrefix(name, "@"); ok {
		w.Group = true
		x, err := user.LookupGroup(g)
		if err != nil {
			return w, fmt.Errorf("there is no group %s on this system", g)
		}
		w.ID, err = id(x.Gid)
		return w, err
	}
	u, err := user.Lookup(name)
	if err != nil {
		return w, fmt.Errorf("there is no user %s on this system", name)
	}
	if w.ID, err = id(u.Uid); err != nil {
		return w, err
	}
	ids, err := u.GroupIds()
	if err != nil {
		return w, fmt.Errorf("the groups of %s: %w", name, err)
	}
	for _, s := range ids {
		if n, err := id(s); err == nil {
			w.Groups = append(w.Groups, n)
		}
	}
	slices.Sort(w.Groups)
	return w, nil
}

func (m *Manager) want(access map[string]string) (treeacl.Want, error) {
	find := lookup
	if m.Lookup != nil {
		find = m.Lookup
	}
	w := treeacl.Want{}
	if e := Effective(access); e == "r" || e == "rw" {
		w.Everyone = e
	}
	for _, p := range principals(access) {
		who, err := find(p)
		if err != nil {
			return w, err
		}
		if who.ID == 0 {
			continue // root needs no permission
		}
		who.Write = access[p] == "rw"
		w.Who = append(w.Who, who)
	}
	return w, nil
}

// within are the folders of other shares inside p, relative to it.
func within(p string, paths []string) []string {
	var out []string
	for _, x := range paths {
		if r, err := filepath.Rel(p, filepath.Clean(x)); err == nil && filepath.IsAbs(x) && r != "." && r != ".." && !strings.HasPrefix(r, "../") && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	slices.Sort(out)
	return out
}

func (st *state) paths() []string {
	var out []string
	for _, s := range st.cfg.Shares {
		out = append(out, s.Path)
	}
	for _, f := range found(st) {
		if !f.Special {
			out = append(out, f.Path)
		}
	}
	return out
}

// forced is the account Samba works as in a share, whoever signs in.
func forced(lines []string) string {
	v, _ := get(options(lines), "force user")
	return v
}

// inside works out the plan up to the check itself.
func (m *Manager) inside(ctx context.Context, q InsideRequest) (*InsidePlan, error) {
	st, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	i := -1
	for n, s := range st.cfg.Shares {
		if s.Name == q.Name {
			i = n
		}
	}
	if i < 0 {
		return nil, inputErr("Packrat manages no share called %s", q.Name)
	}
	s := st.cfg.Shares[i]
	pl := &InsidePlan{Name: s.Name, Path: s.Path, Undo: q.Undo, Summary: []string{}, Commands: []string{}, Pkr: "pkr share apply-access " + s.Name}
	saved := treeacl.List(m.savedDir(), s.Name)
	if len(saved) > 0 {
		pl.UndoAt = &saved[0].At
	}
	rev := []any{s.Path, q.Undo}
	if q.Undo {
		pl.Pkr = "pkr share undo-access " + s.Name
		if len(saved) == 0 {
			return nil, inputErr("there is nothing to undo in %s", s.Name)
		}
		pl.file = saved[0].File
		if saved[0].Path != s.Path {
			pl.Problem = fmt.Sprintf("The saved permissions are of %s, and the share is at %s now.", saved[0].Path, s.Path)
		}
		pl.Summary = append(pl.Summary, "Puts back the permissions from before "+saved[0].At.In(tz.Local()).Format("Jan 2, 2006, 3:04 PM")+".")
		pl.Notes = append(pl.Notes, "Files and folders whose permissions were changed again since then are left as they are, and so is what was made since.")
		rev = append(rev, filepath.Base(pl.file))
	} else {
		if _, fstype := m.mountOf(ctx, s.Path); fstype == "fuse.rclone" {
			pl.Problem = rcloneNote
		} else if w := m.mergerfsACLWarning(ctx, s.Path, fstype); w != "" {
			pl.Problem = w
		}
		v := view(s, "")
		lines := append(slices.Clone(s.SMB.Raw), s.SMB.Extra...)
		access := clean(v.Access)
		switch who := forced(lines); {
		case pl.Problem != "":
		case v.SMB.Custom:
			pl.Problem = "This share was adopted with Samba settings Packrat can't show as users and groups, so there is no access to apply."
		case who != "":
			pl.Problem = "Samba works as " + who + " in this share, whoever signs in (force user in its settings), so the permissions inside don't decide what each user can do."
		case len(access) == 0:
			pl.Problem = "Nobody has access to this share yet."
		}
		if pl.Problem == "" {
			if pl.want, err = m.want(access); err != nil {
				pl.Problem = "Packrat can't apply the access: " + err.Error() + "."
			}
		}
		pl.opts.Except = within(s.Path, st.paths())
		pl.Folders, pl.Files = pl.want.Entries(true), pl.want.Entries(false)
		rev = append(rev, pl.want, pl.opts.Except)
	}
	b, err := json.Marshal(rev)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	pl.Revision = hex.EncodeToString(sum[:])[:16]
	return pl, nil
}

// PlanInside checks everything in the share. It changes nothing, and takes
// as long as reading every folder does.
func (m *Manager) PlanInside(ctx context.Context, q InsideRequest) (*InsidePlan, error) {
	pl, err := m.inside(ctx, q)
	if err != nil || pl.Problem != "" {
		return pl, err
	}
	of := 0
	if !pl.Undo {
		f, err := treeacl.Check(ctx, pl.Path, pl.want, pl.opts)
		if errors.Is(err, treeacl.ErrNoACL) {
			pl.Problem = noACL(pl.Path)
			return pl, nil
		}
		if err != nil {
			return nil, err
		}
		pl.Found, pl.Summary = f, summary(f)
		of = f.Folders + f.Files
		if f.Changes() == 0 {
			return pl, nil
		}
		pl.Notes = append(pl.Notes, "Only adds the access this share gives. Owners stay, and everyone keeps the access they have.",
			"The permissions from before are saved first, so this can be undone (the last "+strconv.Itoa(treeacl.Keep)+" times).")
		if l := f.Skips.Shares; len(l) > 0 {
			pl.Notes = append(pl.Notes, "Left alone, as shares with their own access: "+list(l, len(l))+".")
		}
		if l := f.Skips.Mounts; len(l) > 0 {
			pl.Notes = append(pl.Notes, "Left alone, as other datasets, subvolumes or disks: "+list(l, len(l))+".")
		}
		if f.Private > 0 {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s open to the owner only now, maybe on purpose. SSH keys and some databases stop working when others can open their files.", count(f.Private, "of them is", "of them are")))
		}
		if f.Linked > 0 {
			pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s another name somewhere (a hard link), maybe outside this share. It's the same file, so it gets the access there too.", count(f.Linked, "of the files has", "of the files have")))
		}
		if f.Skips.Unread > 0 {
			pl.Warnings = append(pl.Warnings, count(f.Skips.Unread, "file or folder", "files and folders")+" couldn't be read, and will be left alone.")
		}
	}
	pl.Commands = append(pl.Commands, strings.Join(sys.InsideRunCmd(pl.Name, pl.Revision, of, pl.Undo), " "))
	return pl, nil
}

// InsideCommand is what the job of a reviewed plan runs.
func (m *Manager) InsideCommand(ctx context.Context, q InsideRequest) ([]string, error) {
	pl, err := m.inside(ctx, q)
	switch {
	case err != nil:
		return nil, err
	case pl.Problem != "":
		return nil, inputErr("%s", pl.Problem)
	case q.Revision == "":
		return nil, inputErr("apply needs the revision of the plan you reviewed")
	case q.Revision != pl.Revision:
		return nil, ErrStale
	}
	return sys.InsideRunCmd(pl.Name, pl.Revision, min(max(q.Of, 0), 1e9), q.Undo), nil
}

func noACL(p string) string {
	return "The filesystem of " + p + " keeps no per-user permissions (POSIX ACLs). On ZFS, changing who can access the share turns them on."
}

// LookInside adds to a plan that gives access to a folder that exists what
// in it won't let those users in. It takes a few seconds at most, so it
// may not have seen everything.
func (m *Manager) LookInside(ctx context.Context, pl *Plan, q Request) {
	if pl.Action != "create" && (pl.Action != "set" || q.Access == nil) {
		return
	}
	for _, s := range pl.cfg.Shares {
		if s.Name != pl.Name || len(s.SMB.Raw) > 0 || forced(s.SMB.Extra) != "" {
			continue
		}
		if _, fstype := m.mountOf(ctx, s.Path); fstype == "fuse.rclone" || m.mergerfsACLWarning(ctx, s.Path, fstype) != "" {
			return // it couldn't be applied (the plan warns about mergerfs)
		}
		want, err := m.want(s.Access)
		if err != nil {
			return
		}
		st := &state{cfg: pl.cfg}
		f, err := treeacl.Quick(ctx, s.Path, want, treeacl.Opts{Except: within(s.Path, st.paths()), Modes: true, Inner: true}, 2*time.Second)
		if err != nil || len(f.Refused) == 0 {
			return // nothing to say: a folder that isn't there yet, too
		}
		pl.Inside = append(refusals(f), "They keep their own permissions. To add this share's access to them, save first, then use Apply to everything inside… (pkr share apply-access "+s.Name+").")
		return
	}
}

func (m *Manager) savedDir() string {
	if m.SavedDir != "" {
		return m.SavedDir
	}
	return treeacl.Dir
}

// RunInside is the job itself (packratd -share-access, in its unit).
func (m *Manager) RunInside(ctx context.Context, q InsideRequest, say func(string)) error {
	pl, err := m.inside(ctx, q)
	if err != nil {
		return err
	}
	if pl.Problem != "" {
		return errors.New(pl.Problem)
	}
	if pl.Revision != q.Revision {
		return ErrStale
	}
	last := 0
	seen := func(n int) {
		// more may be there than at the review, so never quite done
		if p := min(n*100/max(q.Of, 1), 99); q.Of > 0 && p > last {
			last = p
			say("progress " + strconv.Itoa(p) + "%") // the job leaves these out of its log
		}
	}
	var r *treeacl.Run
	if q.Undo {
		r, err = treeacl.Undo(ctx, pl.file, seen)
	} else {
		r, err = treeacl.Apply(ctx, m.savedDir(), pl.Name, pl.Path, pl.want, pl.opts, m.now(), seen)
	}
	if r == nil {
		return err
	}
	for _, e := range r.Errors {
		say("couldn't change " + e)
	}
	did := "Added the share's access to "
	if q.Undo {
		did = "Put back the permissions of "
	}
	say(did + count(r.Folders, "folder", "folders") + " and " + count(r.Files, "file", "files") + ".")
	if r.Gone > 0 {
		say(count(r.Gone, "was", "were") + " deleted or moved since.")
	}
	if r.Since > 0 {
		say(count(r.Since, "was", "were") + " changed again since, and left alone.")
	}
	switch {
	case errors.Is(err, treeacl.ErrNoACL):
		return errors.New(noACL(pl.Path))
	case errors.Is(err, context.Canceled):
		if q.Undo {
			return errors.New("stopped before the end. Undo again to put back the rest")
		}
		return errors.New("stopped before the end. What is done stays: undo it with pkr share undo-access " + pl.Name)
	case err != nil:
		return err
	case r.Failed > 0:
		return errors.New(count(r.Failed, "file or folder", "files and folders") + " couldn't be changed")
	}
	return nil
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// list names the first few of n.
func list(l []string, n int) string {
	const most = 5
	s := strings.Join(l[:min(len(l), most)], ", ")
	if n > most {
		s += fmt.Sprintf(" and %d more", n-most)
	}
	return s
}

// refusals says who doesn't have the share's access where.
func refusals(f *treeacl.Found) []string {
	out := []string{}
	for _, r := range f.Refused {
		who := strings.TrimPrefix(r.Name, "@")
		if r.Name != who {
			who = "the group " + who
		}
		if len(r.Top) > 0 && r.Top[0] == "." {
			out = append(out, "The share's folder itself doesn't give "+who+" the share's access.")
			continue
		}
		n := count(r.TopCount, "place inside doesn't give ", "places inside don't give ")
		if f.Partial {
			n = "At least " + n
		}
		out = append(out, n+who+" the share's access: "+list(r.Top, r.TopCount)+".")
	}
	return out
}

// summary says what a check found.
func summary(f *treeacl.Found) []string {
	out := refusals(f)
	all := count(f.Folders, "folder", "folders") + " and " + count(f.Files, "file", "files")
	switch {
	case f.Partial:
	case f.Changes() == 0:
		out = append(out, "Everything inside has the share's access ("+all+").")
	case len(f.Refused) == 0:
		out = append(out, "Everyone the share lets in can use what is inside. New files made in "+count(f.ChangeFolders, "folder", "folders")+" wouldn't get the share's access.")
		fallthrough
	default:
		out = append(out, count(f.ChangeFolders, "folder", "folders")+" and "+count(f.ChangeFiles, "file", "files")+" will change, of "+all+".")
	}
	return out
}
