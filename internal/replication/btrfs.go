package replication

// Btrfs subvolumes in replication plans (Phase 24, part 3): each run takes
// a read-only snapshot of every subvolume into <pool>/.snapshots/<path>/,
// sends it into <folder>/<name>/ on the target, and prunes both sides. What
// was checked first is in the roadmap. What differs from ZFS:
//
//   - btrfs receive can't resume. What a broken transfer leaves is a
//     writable subvolume that was never finished; it's deleted, and the
//     next run sends that snapshot from the beginning.
//   - btrfs receive says a copy is complete before its files are on the
//     disk, and a power cut then leaves them empty. So a marker folder,
//     <copy>.unfinished, is there from before the transfer until the
//     target has written everything (btrfs filesystem sync); a copy that
//     still has one is deleted and sent again.
//   - A name says nothing about what a copy holds, so the next run starts
//     from a snapshot only when the copy's Received UUID is that snapshot's.

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/snapshots"
	"packrat/internal/subvols"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Subvols finds Btrfs pools and their subvolumes (package subvols).
type Subvols interface {
	All(ctx context.Context) []string
	List(ctx context.Context, pool string) (*subvols.Overview, error)
	At(ctx context.Context, dir string) (*subvols.Overview, error)
}

// Btrfs is a command on a Btrfs plan's target: here, or over SSH.
func Btrfs(t config.ReplTarget, cmd ...string) []string {
	if t.Kind == "ssh" {
		return sys.BtrfsSSH(t.User, t.Host, Port(t), cmd...)
	}
	return cmd
}

// btrfsCommands is what a run does, for the review and the job.
func btrfsCommands(p config.ReplicationPlan, mounts map[string]string) []string {
	snap := "packrat-repl-" + p.Name + "-<date>-<time>"
	var cmds, send, drop, prune []string
	for _, sv := range p.Subvolumes {
		pl, rel, _ := strings.Cut(sv, "/")
		mnt := mounts[pl]
		if mnt == "" {
			mnt = "<" + pl + ">"
		}
		dir, there := mnt+"/.snapshots/"+rel, TargetOf(p, sv)
		cmds = append(cmds, "btrfs subvolume snapshot -r "+mnt+"/"+rel+" "+dir+"/"+snap)
		send = append(send, "btrfs send [-p "+dir+"/<the previous run's snapshot>] "+dir+"/"+snap+" | "+strings.Join(Btrfs(p.Target, "btrfs", "receive", there), " "))
		drop = append(drop, "btrfs subvolume delete "+dir+"/packrat-repl-"+p.Name+"-…   (the older ones: the newest stays, the next run starts from it)")
		prune = append(prune, strings.Join(Btrfs(p.Target, "btrfs", "subvolume", "delete", there+"/packrat-repl-"+p.Name+"-…"), " ")+"   (the ones the plan no longer keeps: "+snapshots.KeepText(p.Keep)+")")
	}
	return slices.Concat(cmds, send, drop, prune)
}

// mounts is where each pool of the plan's subvolumes is mounted.
func mounts(ctx context.Context, sv Subvols, p config.ReplicationPlan) map[string]string {
	out := map[string]string{}
	for _, s := range p.Subvolumes {
		if n := pool(s); sv != nil && out[n] == "" {
			if ov, err := sv.List(ctx, n); err == nil {
				out[n] = ov.Mount
			}
		}
	}
	return out
}

// ---- A copy's state ---------------------------------------------------------

type copyState int

const (
	copyGone  copyState = iota
	copyWhole           // arrived: its Received UUID says of which snapshot
	copyPart            // writable, and never finished: a transfer that broke off when its marker says so, else someone's own
	copyOther           // complete once, and made writable since: someone's own now
)

// subvolInfo is what btrfs says of a snapshot here or a copy there.
type subvolInfo struct {
	uuid, received string // its own, and the one it was received from
	state          copyState
	readonly       bool
}

// sent is the UUID that a copy of this snapshot is known by there ("": it
// isn't read-only, or not understood, so nothing is sent on top of it and
// it's never deleted). One that was itself received passes that one on.
func (s subvolInfo) sent() string {
	switch {
	case s.state == copyGone || !s.readonly || !sys.FSUUID(s.uuid):
		return ""
	case s.received != "":
		return s.received
	}
	return s.uuid
}

// showCopy reads a snapshot here or a copy there.
func showCopy(ctx context.Context, h sys.Runner, t config.ReplTarget, p string) (subvolInfo, error) {
	c := Btrfs(t, "btrfs", "subvolume", "show", p)
	out, err := h.Run(ctx, c[0], c[1:]...)
	if err != nil {
		if noSuch(err) {
			return subvolInfo{}, nil
		}
		return subvolInfo{}, explainBtrfs(t, err)
	}
	f := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok {
			k = strings.TrimSpace(k)
			if _, dup := f[k]; !dup {
				f[k] = strings.TrimSpace(v)
			}
		}
	}
	s := subvolInfo{uuid: f["UUID"], received: f["Received UUID"], state: copyOther, readonly: slices.Contains(strings.Fields(f["Flags"]), "readonly")}
	if s.received == "-" {
		s.received = ""
	}
	switch {
	case !sys.FSUUID(s.uuid) || f["Receive transid"] == "" || f["Flags"] == "":
		// not understood: never a reason to delete anything
	case s.received != "" && s.readonly:
		s.state = copyWhole
	case s.received != "" || f["Receive transid"] == "0" && !s.readonly:
		// (btrfs receive notes the Received UUID just before it makes the
		// copy read-only)
		s.state = copyPart
	}
	return s, nil
}

func noSuch(err error) bool {
	var ee *sys.ExitError
	return errors.As(err, &ee) && ee.Code != 255 && strings.Contains(ee.Stderr, "No such file or directory")
}

// btrfsNames lists the plan's own snapshots in dir, oldest first, and the
// ones with a marker: not known to be all there.
func btrfsNames(ctx context.Context, h sys.Runner, t config.ReplTarget, plan, dir string) (l []snap, unfinished map[string]bool, err error) {
	unfinished = map[string]bool{}
	c := Btrfs(t, "ls", "-1", dir)
	out, err := h.Run(ctx, c[0], c[1:]...)
	if err != nil {
		if noSuch(err) {
			return nil, unfinished, nil
		}
		return nil, nil, explainBtrfs(t, err)
	}
	for _, n := range strings.Split(string(out), "\n") {
		n = strings.TrimSpace(n)
		if c, ok := strings.CutSuffix(n, sys.Unfinished); ok && sys.ReplSnapshotOf(plan, c) {
			unfinished[c] = true
			continue
		}
		if !sys.ReplSnapshotOf(plan, n) {
			continue
		}
		at := tz.StampSecondsTime(strings.TrimPrefix(n, "packrat-repl-"+plan+"-"))
		if at.IsZero() {
			continue
		}
		l = append(l, snap{name: n, created: at})
	}
	// by time, not name: 01:00:02b came after 01:30:00 (#443)
	slices.SortStableFunc(l, func(a, b snap) int { return a.created.Compare(b.created) })
	return l, unfinished, nil
}

// btrfsFolder checks the target's folder: there, and on Btrfs. When the
// disk that holds it isn't mounted, one of the two fails, so nothing is
// written to the system disk instead.
func btrfsFolder(ctx context.Context, h sys.Runner, t config.ReplTarget) error {
	c := Btrfs(t, "stat", "-f", "-c", "%T", t.Path)
	out, err := h.Run(ctx, c[0], c[1:]...)
	if err != nil {
		if noSuch(err) {
			return fmt.Errorf("%s doesn't exist on the target: is its disk mounted? If it's new, make it there first (mkdir %s)", t.Path, t.Path)
		}
		return explainBtrfs(t, err)
	}
	if fs := strings.TrimSpace(string(out)); fs != "btrfs" {
		return fmt.Errorf("%s isn't on a Btrfs filesystem (it's on %s): is its disk mounted?", t.Path, fs)
	}
	return nil
}

// explainBtrfs turns an ssh or btrfs failure into words.
func explainBtrfs(t config.ReplTarget, err error) error {
	var ee *sys.ExitError
	if !errors.As(err, &ee) {
		return err
	}
	var keep []string
	for _, l := range strings.FieldsFunc(ee.Stderr, func(r rune) bool { return r == '\n' || r == ';' }) {
		l = strings.TrimPrefix(strings.TrimSpace(l), "ERROR: ")
		if l != "" && !strings.HasPrefix(l, "At subvol ") && !strings.HasPrefix(l, "At snapshot ") {
			keep = append(keep, l)
		}
	}
	msg := strings.Join(keep, "; ")
	transfer := strings.HasPrefix(ee.Cmd, "btrfs receive on ")
	switch {
	case transfer && (ee.Code == -1 || ee.Code == 255 && (msg == "" || lostRE.MatchString(msg))):
		return errors.New("the connection to the target was lost: the next run starts the transfer again from the beginning")
	case ee.Code == 255 && (transfer || ee.Cmd == "ssh"):
		if strings.Contains(msg, "Permission denied") {
			msg += " (is Packrat's key in root's authorized_keys there?)"
		}
		return fmt.Errorf("can't reach the target over SSH: %s", orWhat(msg))
	case strings.Contains(msg, "No space left on device") || strings.Contains(msg, "Disk quota exceeded"):
		return fmt.Errorf("the target is full (%s): make room there, or keep fewer copies. The older copies are still whole", msg)
	case strings.Contains(msg, "command not found"):
		return fmt.Errorf("btrfs isn't installed on the target (%s): install btrfs-progs there", msg)
	case msg != "":
		return errors.New(msg)
	}
	return err
}

// ---- A run ------------------------------------------------------------------

// subvolumes is a Btrfs plan's run.
func (r *run) subvolumes(sv Subvols) error {
	if sv == nil {
		return errors.New("Btrfs subvolumes aren't available")
	}
	p := r.p
	at := make([][2]string, len(p.Subvolumes)) // the subvolume's folder, and its snapshots'
	for i, s := range p.Subvolumes {
		pl, rel, _ := strings.Cut(s, "/")
		ov, err := sv.List(r.ctx, pl)
		if err != nil {
			return err
		}
		if ov.ReadOnly != "" {
			return errors.New(ov.ReadOnly)
		}
		if !slices.ContainsFunc(ov.Subvolumes, func(x subvols.Subvol) bool { return x.Path == rel }) {
			return fmt.Errorf("there is no subvolume %s here any more", s)
		}
		at[i] = [2]string{ov.Mount + "/" + rel, ov.Mount + "/.snapshots/" + rel}
	}
	// before the snapshots: a target that isn't there leaves none behind
	if err := btrfsFolder(r.ctx, r.h, p.Target); err != nil {
		return err
	}
	for _, d := range at {
		for _, c := range [][]string{{"mkdir", "-p", d[1]}, {"btrfs", "subvolume", "snapshot", "-r", d[0], d[1] + "/" + r.snap}} {
			if err := r.btrfs(c); err != nil {
				return fmt.Errorf("taking the snapshot: %w", err)
			}
		}
	}
	for i, s := range p.Subvolumes {
		r.part, r.parts = i, len(p.Subvolumes)
		if err := r.subvolume(at[i][1], TargetOf(p, s)); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	return nil
}

func (r *run) btrfs(c []string) error {
	r.out("$ " + strings.Join(c, " "))
	if _, err := r.h.Run(r.ctx, c[0], c[1:]...); err != nil {
		return explainBtrfs(r.p.Target, err)
	}
	return nil
}

var here = config.ReplTarget{Kind: "local"}

// subvolume sends the run's snapshot in dir into tgt, then prunes.
func (r *run) subvolume(dir, tgt string) error {
	t := r.p.Target
	src, _, err := btrfsNames(r.ctx, r.h, here, r.p.Name, dir)
	if err != nil {
		return err
	}
	dst, unfinished, err := btrfsNames(r.ctx, r.h, t, r.p.Name, tgt)
	if err != nil {
		return err
	}
	mine := map[string]string{} // the snapshots here: name → what a copy's Received UUID is
	for _, s := range src {
		x, err := showCopy(r.ctx, r.h, here, dir+"/"+s.name)
		if err != nil {
			return err
		}
		if u := x.sent(); u != "" {
			mine[s.name] = u
		}
	}
	if mine[r.snap] == "" {
		return fmt.Errorf("the snapshot %s/%s is gone, or isn't read-only", dir, r.snap)
	}
	// newest first: a part of a broken transfer goes; the first copy that
	// was made from a snapshot still here is where this run starts. Only a
	// marker says that a transfer broke off: a writable subvolume without one
	// is someone's own (#428)
	base, left := "", 0
	for i := len(dst) - 1; i >= 0; i-- {
		if base != "" && !unfinished[dst[i].name] {
			continue
		}
		c := tgt + "/" + dst[i].name
		x, err := showCopy(r.ctx, r.h, t, c)
		if err != nil {
			return err
		}
		switch st := x.state; {
		case unfinished[dst[i].name] && (st == copyPart || st == copyWhole):
			r.out("The last transfer to " + tgt + " broke off: removing what arrived")
			if err := r.btrfs(Btrfs(t, "btrfs", "subvolume", "delete", c)); err != nil {
				return err
			}
		case st == copyWhole:
			left++
			if base == "" && mine[dst[i].name] == x.received {
				base = dst[i].name
			}
		case st == copyOther:
			left++
		}
	}
	for n := range unfinished {
		if err := r.btrfs(Btrfs(t, "rmdir", tgt+"/"+n+sys.Unfinished)); err != nil {
			return err
		}
	}
	if base == "" && left > 0 {
		return fmt.Errorf("the copies in %s come from none of the snapshots this plan kept here, so nothing can be sent on top of them. To start again, delete or move that folder's copies on the target, or give the plan another folder", tgt)
	}
	if err := r.btrfs(Btrfs(t, "mkdir", "-p", tgt)); err != nil {
		return err
	}
	from := ""
	if base != "" {
		from = dir + "/" + base
	}
	if err := r.send(from, dir+"/"+r.snap, tgt, mine[r.snap]); err != nil {
		return err
	}
	for _, s := range src {
		if s.name == r.snap {
			continue
		}
		// looked at again: the transfer may have taken hours
		x, err := showCopy(r.ctx, r.h, here, dir+"/"+s.name)
		if err == nil && x.state != copyGone {
			if u := x.sent(); u == "" || u != mine[s.name] {
				r.out(dir + "/" + s.name + " isn't the read-only snapshot Packrat took any more: it's left alone. Delete it yourself if nothing in it is needed")
				continue
			}
			err = r.btrfs([]string{"btrfs", "subvolume", "delete", dir + "/" + s.name})
		}
		if err != nil {
			r.out(WarningLine + "an older snapshot here couldn't be removed: " + err.Error())
		}
	}
	r.pruneCopies(tgt)
	return nil
}

// send transfers one snapshot and checks that it arrived whole.
func (r *run) send(base, snapshot, tgt, uuid string) error {
	t := r.p.Target
	var total int64
	if base == "" {
		// only for the percentage: without it, the job says how much was sent
		ctx, stop := context.WithTimeout(r.ctx, 2*time.Minute)
		if o, err := r.h.Run(ctx, "btrfs", "filesystem", "du", "-s", "--raw", snapshot); err == nil {
			total, _ = duTotal(string(o))
		}
		stop()
	}
	send, recv := sys.BtrfsSend(base, snapshot), Btrfs(t, "btrfs", "receive", tgt)
	arrived := tgt + "/" + path.Base(snapshot)
	// what is there already isn't this transfer's to clean up
	if x, err := showCopy(r.ctx, r.h, t, arrived); err != nil {
		return err
	} else if x.state != copyGone {
		return fmt.Errorf("%s is there already, and this run didn't make it: move it away, then run the plan again", arrived)
	}
	if err := r.btrfs(Btrfs(t, "mkdir", "-p", arrived+sys.Unfinished)); err != nil {
		return err
	}
	r.out("$ " + strings.Join(send, " ") + " | " + strings.Join(recv, " "))
	before, done := r.sent, int64(0)
	err := r.h.Pipe(r.ctx, send, recv, func(l string) {
		n, ok := strings.CutPrefix(l, "sent ")
		if !ok {
			return
		}
		done, _ = strconv.ParseInt(n, 10, 64)
		if total > 0 {
			r.out(fmt.Sprintf("%s%.1f", ProgressLine, 100*(float64(r.part)+min(float64(done)/float64(total), 0.99))/float64(max(r.parts, 1))))
		} else {
			r.out(SentLine + size(before+done))
		}
	})
	if err != nil {
		// clean up now if the target can be reached, also after Cancel;
		// else the next run does
		ctx, stop := context.WithTimeout(context.WithoutCancel(r.ctx), time.Minute)
		defer stop()
		if x, e := showCopy(ctx, r.h, t, arrived); e == nil && x.state == copyPart {
			c := Btrfs(t, "btrfs", "subvolume", "delete", arrived)
			r.out("$ " + strings.Join(c, " ") + "   (the part that arrived)")
			if _, e := r.h.Run(ctx, c[0], c[1:]...); e != nil {
				r.out("  it couldn't be removed now; the next run does it")
			} else {
				c = Btrfs(t, "rmdir", arrived+sys.Unfinished)
				r.h.Run(ctx, c[0], c[1:]...) //nolint:errcheck // the next run does
			}
		}
		if r.ctx.Err() != nil {
			return errors.New("stopped: the next run starts the transfer again from the beginning")
		}
		return explainBtrfs(t, err)
	}
	// on the disk there, before anything here relies on it
	if err := r.btrfs(Btrfs(t, "btrfs", "filesystem", "sync", tgt)); err != nil {
		return err
	}
	if x, err := showCopy(r.ctx, r.h, t, arrived); err != nil {
		return err
	} else if x.state != copyWhole || x.received != uuid {
		return fmt.Errorf("%s didn't arrive whole", arrived)
	}
	if err := r.btrfs(Btrfs(t, "rmdir", arrived+sys.Unfinished)); err != nil {
		return err
	}
	r.sent += done
	r.out("  sent " + size(done))
	return nil
}

// duTotal reads btrfs filesystem du -s --raw's Total.
func duTotal(out string) (int64, bool) {
	l := strings.Split(strings.TrimSpace(out), "\n")
	f := strings.Fields(l[len(l)-1])
	if len(f) < 4 {
		return 0, false
	}
	n, err := strconv.ParseInt(f[0], 10, 64)
	return n, err == nil
}

// pruneCopies applies the plan's keep rules on the target. Only whole,
// read-only copies go: a writable one isn't Packrat's to delete.
func (r *run) pruneCopies(tgt string) {
	t := r.p.Target
	dst, _, err := btrfsNames(r.ctx, r.h, t, r.p.Name, tgt)
	if err != nil {
		r.out(WarningLine + "the copies couldn't be listed to prune them: " + err.Error())
		return
	}
	times := make([]time.Time, len(dst))
	for i, s := range dst {
		times[i] = s.created
	}
	keep := snapshots.Keeps(times, r.p.Keep)
	for i, s := range dst {
		if keep[i] || s.name == r.snap {
			continue
		}
		c := tgt + "/" + s.name
		x, err := showCopy(r.ctx, r.h, t, c)
		if err == nil && (x.state == copyOther || x.state == copyPart) {
			r.out(c + " isn't a read-only copy Packrat sent: it's left alone")
			continue
		}
		if err == nil && x.state != copyGone {
			err = r.btrfs(Btrfs(t, "btrfs", "subvolume", "delete", c))
		}
		if err != nil {
			r.out(WarningLine + "an old copy couldn't be removed: " + err.Error())
		}
	}
}

// ---- Overview and review ----------------------------------------------------

// btrfsPoints are the restore points of a Btrfs plan's first subvolume.
func (m *Manager) btrfsPoints(ctx context.Context, p config.ReplicationPlan) cached {
	c := cached{points: []Point{}}
	if err := btrfsFolder(ctx, m.Host, p.Target); err != nil {
		c.err = err.Error()
		return c
	}
	dir := TargetOf(p, p.Subvolumes[0])
	l, unfinished, err := btrfsNames(ctx, m.Host, p.Target, p.Name, dir)
	if err != nil {
		c.err = err.Error()
		return c
	}
	// one may be arriving now, or have broken off
	l = slices.DeleteFunc(l, func(s snap) bool { return unfinished[s.name] })
	for i := len(l) - 1; i >= 0 && len(c.points) < 10; i-- {
		c.points = append(c.points, Point{Name: l[i].name, Created: l[i].created})
	}
	return c
}

// validBtrfs checks a Btrfs plan's subvolumes and target.
func (m *Manager) validBtrfs(ctx context.Context, p *config.ReplicationPlan) error {
	if len(p.Subvolumes) == 0 {
		return inputErr("%s is a folder, which takes Btrfs subvolumes: ZFS datasets go to a dataset, like backup/vault01", p.Target.Path)
	}
	if len(p.Datasets) > 0 {
		return inputErr("a plan sends ZFS datasets or Btrfs subvolumes, not both: make one for each")
	}
	if m.Subvols == nil {
		return inputErr("Btrfs subvolumes aren't available")
	}
	p.Datasets, p.Recursive = []string{}, false
	bases := map[string]string{}
	dirs := map[string]string{}
	for k, s := range p.Subvolumes {
		s = strings.Trim(s, "/")
		p.Subvolumes[k] = s
		pl, rel, ok := strings.Cut(s, "/")
		if !ok || rel == "" {
			return inputErr("%q: name a subvolume as <pool>/<path>, like shelf/photos", s)
		}
		ov, err := m.Subvols.List(ctx, pl)
		if err != nil {
			return asInput(err)
		}
		if ov.ReadOnly != "" {
			return inputErr("%s", ov.ReadOnly)
		}
		if !slices.ContainsFunc(ov.Subvolumes, func(x subvols.Subvol) bool { return x.Path == rel }) {
			return inputErr("there is no subvolume %s here", s)
		}
		if o, dup := bases[path.Base(s)]; dup {
			if o == s {
				return inputErr("%s is there twice", s)
			}
			return inputErr("%s and %s would arrive with the same name (%s): replicate them in separate plans", o, s, path.Base(s))
		}
		bases[path.Base(s)] = s
		dirs[s] = ov.Mount + "/" + rel
		if !sys.BtrfsPath(dirs[s]) {
			return inputErr("%s has characters in its name that Packrat won't pass on", s)
		}
	}
	t := &p.Target
	t.Dataset, t.System = "", ""
	if t.Path != "/" {
		t.Path = strings.TrimRight(t.Path, "/")
	}
	if !sys.BtrfsPath(t.Path) {
		return inputErr("%q isn't a folder Packrat can send to: a full path like /mnt/cold/vault01, without spaces", t.Path)
	}
	switch t.Kind {
	case "local":
		t.Host, t.User, t.Port = "", "", 0
		ov, err := m.Subvols.At(ctx, t.Path)
		if err != nil {
			return asInput(err)
		}
		if ov.ReadOnly != "" {
			return inputErr("%s", ov.ReadOnly)
		}
		if t.Path == ov.Mount+"/.snapshots" || strings.HasPrefix(t.Path, ov.Mount+"/.snapshots/") {
			return inputErr("the .snapshots folder is for snapshots taken here: pick another folder")
		}
		for s, d := range dirs {
			if a := TargetOf(*p, s); t.Path == d || strings.HasPrefix(t.Path, d+"/") || a == d {
				return inputErr("the target %s can't be %s, or inside it", t.Path, s)
			}
		}
	case "ssh":
		if !sys.SyncHost(t.Host) {
			return inputErr("%q isn't a host name or address", t.Host)
		}
		if t.User != "root" {
			return inputErr("sign in to %s as root: btrfs receive works for no other user", t.Host)
		}
		if t.Port < 0 || t.Port > 65535 {
			return inputErr("port: 1 to 65535")
		}
		if t.Port == 22 {
			t.Port = 0
		}
	case "linked":
		return inputErr("a linked system stores ZFS copies only: send Btrfs subvolumes to another pool here, or to a host over SSH")
	default:
		return inputErr("target: local or ssh")
	}
	return nil
}

// asInput keeps a mistake in the request one, when package subvols found it.
func asInput(err error) error {
	if errors.Is(err, subvols.ErrInput) {
		return inputErr("%s", strings.TrimPrefix(err.Error(), subvols.ErrInput.Error()+": "))
	}
	return err
}

// btrfsNotes explain a Btrfs plan in its review.
func (m *Manager) btrfsNotes(ctx context.Context, p config.ReplicationPlan) (notes, warnings []string) {
	where, reader := "", ""
	if p.Target.Kind == "ssh" {
		where, reader = " to "+p.Target.Host+",", ": whoever runs "+p.Target.Host+" can read the copies"
	}
	var arrive []string
	for _, s := range p.Subvolumes {
		arrive = append(arrive, TargetOf(p, s))
	}
	first := "everything"
	if n, ok := m.firstSize(p.Subvolumes); ok {
		first = size(n)
	}
	notes = []string{
		fmt.Sprintf("%s: sends %s%s into %s. The first run sends %s, so keep both sides on until it's done; each later run only what changed since the previous one. The target keeps %s of this plan's snapshots; here only the newest of each stays, for the next run to start from.",
			Describe(p), strings.Join(p.Subvolumes, ", "), where, strings.Join(arrive, ", "), first, snapshots.KeepText(p.Keep)),
		"Unlike ZFS, a transfer that breaks off starts again from the beginning: Packrat removes the part that arrived first. And Btrfs has no encryption of its own" + reader + ".",
	}
	all := m.Subvols.All(ctx)
	for _, s := range p.Subvolumes {
		var in []string
		for _, x := range all {
			if strings.HasPrefix(x, s+"/") && !slices.Contains(p.Subvolumes, x) {
				in = append(in, x)
			}
		}
		if len(in) > 0 {
			warnings = append(warnings, "Not part of "+s+"'s copy: "+strings.Join(in, ", ")+". A Btrfs snapshot stops at the subvolumes inside it. Add them to the plan if you need them.")
		}
	}
	if p.Target.Kind == "local" {
		same := false
		if ov, err := m.Subvols.At(ctx, p.Target.Path); err == nil {
			same = slices.ContainsFunc(p.Subvolumes, func(s string) bool { return pool(s) == ov.Name })
		}
		if same {
			warnings = append(warnings, "The copy is on the same pool as what it copies: it protects against mistakes, not against losing the pool. A target on another pool or another host does both.")
		} else {
			warnings = append(warnings, "Both copies are on this NAS: a copy on another host also protects against losing the NAS.")
		}
	}
	return notes, warnings
}
