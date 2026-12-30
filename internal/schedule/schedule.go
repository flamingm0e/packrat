// Package schedule finds maintenance schedules that already exist on the
// host (cron lines and enabled systemd timers) and matches them to pools,
// so Packrat never runs a second scheduler next to them. It only reads
// files.
package schedule

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/storage"
	"packrat/internal/sys"
)

// Entry is one schedule found on the host.
type Entry struct {
	Kind   string `json:"kind"`   // cron | timer | script (a run-parts script)
	Source string `json:"source"` // "root crontab", "/etc/cron.d/zfsutils-linux", "zfs-scrub-monthly@tank.timer"
	File   string `json:"file"`   // the cron file, or the timer unit name
	Text   string `json:"text"`   // the line (cron) or ExecStart (timer)
	Engine string `json:"engine"` // zfs, mdadm, btrfs, snapraid
	Task   string `json:"task"`   // scrub, trim, sync, check, snapraid-runner, snapshot, …
	// Tool takes the snapshots (task snapshot): zfs-auto-snapshot, sanoid,
	// znapzend, zrepl, pyznap, or "zfs snapshot".
	Tool string `json:"tool,omitempty"`
	// Covers: the datasets the tool snapshots, when its config says
	// (sanoid.conf); nil means every pool (or Pool).
	Covers []Cover `json:"covers,omitempty"`
	// Pool is the pool the entry names; "" means every pool of the engine
	// (Debian's /usr/lib/zfs-linux/scrub, raid-check, zpool scrub -a, …).
	// For btrfs it is the folder or device the command names.
	Pool string `json:"pool,omitempty"`
	// fsUUID is the Btrfs filesystem that folder or device is on, when it
	// can be told.
	fsUUID string
	// Inert: the command points at a script that does not exist on this
	// host, so the entry never does anything (e.g. a Debian path on EL).
	Inert bool `json:"inert,omitempty"`
	// DisabledFor is set when Packrat already commented the line out for
	// that pool ID.
	DisabledFor string `json:"disabled_for,omitempty"`
}

// Marker prefixes cron lines Packrat disabled: "#packrat-disabled(<pool id>) ".
const Marker = "#packrat-disabled("

// Cron files Packrat reads. User crontabs: EL keeps root's in
// /var/spool/cron/root, Debian in /var/spool/cron/crontabs/root.
var cronFiles = []string{"/var/spool/cron/root", "/var/spool/cron/crontabs/root", "/etc/crontab"}

var (
	zpoolCmd  = regexp.MustCompile(`\bzpool\s+(scrub|trim)\s+([^;|&)>#%\n]*)`)
	poolName  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]*$`)
	btrfsCmd  = regexp.MustCompile(`\bbtrfs\s+scrub\s+start\s+([^;|&)>#%\n]*)`)
	debianZFS = regexp.MustCompile(`(/usr/lib/zfs-linux/(scrub|trim))\b`)
	// Options before the command, including those that take a value
	// (snapraid -c /etc/snapraid.conf sync, --log FILE, -p 8).
	snapraidCmd = regexp.MustCompile(`\bsnapraid\s+(?:(?:-c|--conf|-l|--log|-p|--plan|-o|--older-than|-d|--filter-disk|-f|--filter)\s+\S+\s+|-\S+\s+)*(sync|scrub|touch|diff|status|smart|fix)\b`)
	runParts    = regexp.MustCompile(`\brun-parts\s+(?:--\S+\s+)*(/\S+)`)
	runnerCmd   = regexp.MustCompile(`snapraid-runner`)
	mdCheck     = regexp.MustCompile(`(\S*(?:raid-check|checkarray|mdcheck)\S*)`)
	// Snapshot schedules (owner, 2026-12-05: the reference NAS has one).
	zfsSnap   = regexp.MustCompile(`\bzfs\s+snapshot\s+(?:(?:-o\s+\S+|-\S+)\s+)*([A-Za-z][A-Za-z0-9_.:-]*)`)
	snapTools = regexp.MustCompile(`\b(zfs-auto-snapshot|sanoid|znapzend|zrepl|pyznap)\b`)
)

// Detect lists every schedule entry for ZFS, mdadm, Btrfs or SnapRAID.
func Detect(r sys.Runner) []Entry {
	var out []Entry
	files := append([]string{}, cronFiles...)
	if more, _ := r.Glob("/etc/cron.d/*"); len(more) > 0 {
		files = append(files, more...)
	}
	for _, f := range files {
		b, err := r.ReadFile(f)
		if err != nil {
			continue
		}
		src := f
		if strings.HasPrefix(f, "/var/spool/cron/") {
			src = "root crontab"
		}
		for _, line := range strings.Split(string(b), "\n") {
			text := strings.TrimSpace(line)
			disabledFor := ""
			if rest, ok := strings.CutPrefix(text, Marker); ok {
				id, l, ok := strings.Cut(rest, ") ")
				if !ok {
					continue
				}
				disabledFor, text = id, l
			} else if text == "" || strings.HasPrefix(text, "#") || isEnv(text) {
				continue
			}
			for _, e := range match(text, r) {
				e.Kind, e.Source, e.File, e.Text, e.DisabledFor = "cron", src, f, text, disabledFor
				out = append(out, e)
			}
		}
	}
	out = append(out, scripts(r, files)...)
	out = append(out, timers(r)...)
	for i := range out {
		if out[i].Tool == "sanoid" {
			out[i].Covers = sanoidCovers(r)
		}
	}
	filesystems(r, out)
	return out
}

// filesystems finds which Btrfs filesystem each btrfs entry scrubs: the one
// mounted at its folder or above it, now or by fstab, whichever is nearer.
func filesystems(r sys.Runner, es []Entry) {
	if !slices.ContainsFunc(es, func(e Entry) bool { return e.Engine == "btrfs" }) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	mounts, _ := storage.Mounts(ctx, r) // without it: by fstab, or the mount point itself
	at := map[string]string{}
	if b, err := r.ReadFile("/etc/fstab"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) >= 3 && !strings.HasPrefix(f[0], "#") {
				id := strings.Trim(strings.TrimPrefix(strings.TrimPrefix(f[0], "/dev/disk/by-uuid/"), "UUID="), `"`)
				if strings.HasPrefix(f[0], "/dev/") && id == f[0] || strings.Contains(id, "=") {
					id = "" // some other filesystem: which one isn't known
				}
				at[sys.ShownMount(path.Clean(f[1]))] = id
			}
		}
	}
	for dir, m := range mounts {
		at[dir] = m.UUID
	}
	for i := range es {
		if es[i].Engine != "btrfs" {
			continue
		}
		p := es[i].Pool
		if id, ok := strings.CutPrefix(p, "/dev/disk/by-uuid/"); ok {
			es[i].fsUUID = id
			continue
		}
		if strings.HasPrefix(p, "/dev/") {
			for _, m := range mounts {
				if src, _, _ := strings.Cut(m.Source, "["); src == p {
					es[i].fsUUID = m.UUID
				}
			}
			continue
		}
		for d := p; ; d = path.Dir(d) {
			if id, ok := at[d]; ok {
				es[i].fsUUID = id
				break
			}
			if d == "/" {
				break
			}
		}
	}
}

// args are the words after a command's name that aren't options; valued are
// the options that take the next word. A quote ends the command (sh -c '…').
func args(text string, valued ...string) (words, options []string) {
	f := strings.Fields(text)
	for i := 0; i < len(f); i++ {
		w := strings.TrimLeft(f[i], `"'`)
		bare := strings.TrimRight(w, `"'`)
		if strings.HasPrefix(bare, "-") {
			options = append(options, bare)
			if slices.Contains(valued, bare) {
				i++
			}
		} else if bare != "" {
			words = append(words, bare)
		}
		if bare != w && w == f[i] {
			break // closes a quote opened before the command
		}
	}
	return words, options
}

// Directories of scripts cron runs: EL and Debian's cron.hourly…monthly
// (through anacron or /etc/crontab), and any run-parts directory named in
// a cron file (e.g. /etc/periodic/daily).
var scriptDirs = []string{"/etc/cron.hourly", "/etc/cron.daily", "/etc/cron.weekly", "/etc/cron.monthly"}

// scripts looks inside those directories. Their entries can't be turned
// off automatically (Packrat never edits other scripts), so they hold the
// pool's maintenance until someone removes them.
func scripts(r sys.Runner, cronFiles []string) []Entry {
	dirs := append([]string{}, scriptDirs...)
	for _, f := range append(cronFiles, "/etc/anacrontab") {
		b, err := r.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			if t := strings.TrimSpace(line); !strings.HasPrefix(t, "#") {
				for _, m := range runParts.FindAllStringSubmatch(t, -1) {
					if d := path.Clean(m[1]); !slices.Contains(dirs, d) {
						dirs = append(dirs, d)
					}
				}
			}
		}
	}
	var out []Entry
	for _, d := range dirs {
		files, _ := r.Glob(d + "/*")
		for _, f := range files {
			b, err := r.ReadHead(f, 256<<10)
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(b), "\n") {
				text := strings.TrimSpace(line)
				if text == "" || strings.HasPrefix(text, "#") {
					continue
				}
				for _, e := range match(text, r) {
					e.Kind, e.Source, e.File, e.Text = "script", f, f, text
					out = append(out, e)
				}
			}
		}
	}
	return out
}

// isEnv reports cron variable lines such as MAILTO=root.
func isEnv(l string) bool {
	k, _, ok := strings.Cut(l, "=")
	return ok && !strings.ContainsAny(k, " \t*")
}

func match(text string, r sys.Runner) []Entry {
	var out []Entry
	for _, m := range zpoolCmd.FindAllStringSubmatch(text, -1) {
		pools, options := args(m[2], "-r", "--rate", "-S", "-E")
		if slices.Contains(options, "-a") || slices.Contains(options, "--all") {
			out = append(out, Entry{Engine: "zfs", Task: m[1]})
			continue
		}
		if m[1] == "trim" && len(pools) > 1 {
			pools = pools[:1] // the rest are the pool's devices
		}
		for _, p := range pools {
			if poolName.MatchString(p) {
				out = append(out, Entry{Engine: "zfs", Task: m[1], Pool: p})
			}
		}
	}
	for _, m := range btrfsCmd.FindAllStringSubmatch(text, -1) {
		if at, _ := args(m[1], "-c", "-n", "--limit"); len(at) > 0 && strings.HasPrefix(at[0], "/") {
			out = append(out, Entry{Engine: "btrfs", Task: "scrub", Pool: sys.ShownMount(path.Clean(at[0]))})
		}
	}
	if m := debianZFS.FindStringSubmatch(text); m != nil {
		_, err := r.ModTime(m[1])
		out = append(out, Entry{Engine: "zfs", Task: m[2], Inert: err != nil})
	}
	if runnerCmd.MatchString(text) {
		out = append(out, Entry{Engine: "snapraid", Task: "snapraid-runner"})
	} else if m := snapraidCmd.FindStringSubmatch(text); m != nil {
		out = append(out, Entry{Engine: "snapraid", Task: m[1]})
	}
	if m := mdCheck.FindStringSubmatch(text); m != nil {
		out = append(out, Entry{Engine: "mdadm", Task: "check"})
	}
	if m := snapTools.FindStringSubmatch(text); m != nil {
		// sanoid also prunes and syncoid replicates: only its snapshot runs count
		if m[1] != "sanoid" || strings.Contains(text, "--cron") || strings.Contains(text, "--take-snapshots") {
			out = append(out, Entry{Engine: "zfs", Task: "snapshot", Tool: m[1]})
		}
	} else if m := zfsSnap.FindStringSubmatch(text); m != nil {
		pool, _, _ := strings.Cut(m[1], "/")
		pool, _, _ = strings.Cut(pool, "@")
		out = append(out, Entry{Engine: "zfs", Task: "snapshot", Tool: "zfs snapshot", Pool: pool})
	}
	return out
}

// timers finds enabled timers (symlinks in *.wants directories) and
// matches their service's ExecStart lines.
func timers(r sys.Runner) []Entry {
	var out []Entry
	seen := map[string]bool{}
	links, _ := r.Glob("/etc/systemd/system/*.wants/*.timer")
	for _, l := range links {
		unit := path.Base(l)
		if seen[unit] {
			continue
		}
		seen[unit] = true
		out = append(out, timer(r, unit)...)
	}
	return out
}

// Timer lists what a timer runs, enabled or not: one Packrat turned off is
// no longer in Detect's list.
func Timer(r sys.Runner, unit string) []Entry {
	out := timer(r, unit)
	filesystems(r, out)
	return out
}

func timer(r sys.Runner, unit string) []Entry {
	var out []Entry
	// The timer's Unit= names the service (zfs-scrub-monthly@tank.timer
	// starts zfs-scrub@tank.service); by default it is the same name.
	base, inst, tmpl := strings.TrimSuffix(unit, ".timer"), "", false
	if name, i, ok := strings.Cut(base, "@"); ok {
		inst, tmpl = i, true
		base = name + "@"
	}
	svc := base + ".service"
	if tmpl {
		svc = base + inst + ".service"
	}
	if u := directive(r, unit, base+".timer", "Unit="); u != "" {
		svc = strings.ReplaceAll(strings.ReplaceAll(u, "%i", inst), "%I", inst)
	}
	// the instance's own service file, if it has one, else the template's
	// (#440)
	lines, found := execStart(r, svc)
	if n, i, ok := strings.Cut(strings.TrimSuffix(svc, ".service"), "@"); ok && i != "" {
		inst = i
		if !found {
			lines, _ = execStart(r, n+"@.service")
		}
	}
	for _, line := range lines {
		line = strings.ReplaceAll(line, "%i", inst)
		line = strings.ReplaceAll(line, "%I", unescape(inst))
		line = strings.ReplaceAll(line, "%f", "/"+strings.TrimPrefix(unescape(inst), "/"))
		for _, e := range match(line, r) {
			e.Kind, e.Source, e.File, e.Text = "timer", unit, unit, line
			out = append(out, e)
		}
	}
	return out
}

// directive returns the first value of key in a unit file (instance name
// first, then the template).
func directive(r sys.Runner, names ...string) string {
	key := names[len(names)-1]
	for _, n := range names[:len(names)-1] {
		for _, dir := range []string{"/etc/systemd/system/", "/usr/lib/systemd/system/", "/lib/systemd/system/"} {
			b, err := r.ReadFile(dir + n)
			if err != nil {
				continue
			}
			for _, l := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(strings.TrimSpace(l), key); ok {
					return strings.TrimSpace(v)
				}
			}
			break
		}
	}
	return ""
}

// unescape undoes systemd's escaping of an instance name: mnt-media is
// mnt/media, and \x2d a dash.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '-' {
			b.WriteByte('/')
			continue
		}
		if s[i] == '\\' && i+3 < len(s) && s[i+1] == 'x' {
			if v, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// execStart are a service file's commands, and whether there is such a file.
func execStart(r sys.Runner, svc string) ([]string, bool) {
	for _, dir := range []string{"/etc/systemd/system/", "/usr/lib/systemd/system/", "/lib/systemd/system/"} {
		b, err := r.ReadFile(dir + svc)
		if err != nil {
			continue
		}
		var out []string
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), "ExecStart="); ok {
				out = append(out, strings.TrimLeft(v, "-@:+!"))
			}
		}
		return out, true
	}
	return nil, false
}

// Target is a pool to find schedules for.
type Target struct {
	Engine, Name string
	// FSUUID and Mount are those of its Btrfs filesystem: a Btrfs pool's, or
	// the one on an mdadm array. Either may be unknown.
	FSUUID, Mount string
}

// Covered reports whether e maintains the pool.
func (e Entry) Covered(t Target) bool {
	if e.Task == "snapshot" {
		return false
	}
	if e.Engine == "btrfs" && (t.Engine == "btrfs" || t.Engine == "mdadm") {
		// its own mount point first: until it's mounted, what is above it is
		// another filesystem
		return t.Mount != "" && e.Pool == path.Clean(t.Mount) ||
			e.fsUUID != "" && strings.EqualFold(e.fsUUID, t.FSUUID)
	}
	return e.Engine == t.Engine && (e.Pool == "" || e.Pool == t.Name)
}

// ForPool returns the entries that apply to one pool.
func ForPool(es []Entry, t Target) []Entry {
	var out []Entry
	for _, e := range es {
		if e.Covered(t) {
			out = append(out, e)
		}
	}
	return out
}

// Parse lists what a cron line or a command runs.
func Parse(r sys.Runner, text string) []Entry {
	out := match(text, r)
	filesystems(r, out)
	return out
}

// Cover is a dataset a snapshot tool snapshots.
type Cover struct {
	Dataset   string `json:"dataset"`
	Recursive bool   `json:"recursive,omitempty"`
}

// Snapshots returns the snapshot schedules that cover a ZFS pool ("" or
// the pool's name), or all of them when pool is "". sanoid's entries
// learn from sanoid.conf which datasets they cover.
func Snapshots(es []Entry, pool string) []Entry {
	var out []Entry
	for _, e := range es {
		if e.Task != "snapshot" || !(pool == "" || e.Covers != nil || e.Pool == "" || e.Pool == pool) {
			continue
		}
		if pool != "" && e.Covers != nil && !slices.ContainsFunc(e.Covers, func(c Cover) bool { return strings.SplitN(c.Dataset, "/", 2)[0] == pool }) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// CoversDataset reports whether a snapshot schedule takes snapshots of
// dataset ds, or (inside true) of a dataset inside it.
func (e Entry) CoversDataset(ds string, inside bool) bool {
	pool, _, _ := strings.Cut(ds, "/")
	if e.Covers == nil {
		return e.Pool == "" || e.Pool == pool
	}
	for _, c := range e.Covers {
		if c.Dataset == ds || (c.Recursive && strings.HasPrefix(ds, c.Dataset+"/")) || (inside && strings.HasPrefix(c.Dataset, ds+"/")) {
			return true
		}
	}
	return false
}

// SanoidConf is where sanoid reads its configuration.
const SanoidConf = "/etc/sanoid/sanoid.conf"

// sanoidCovers reads sanoid.conf: every dataset section whose autosnap is
// on (its own setting, else its templates', later ones winning, else
// sanoid's default: on), with its recursive setting. nil if unreadable.
func sanoidCovers(r sys.Runner) []Cover {
	b, err := r.ReadFile(SanoidConf)
	if err != nil {
		return nil
	}
	secs := map[string]map[string]string{}
	var order []string
	cur := ""
	for _, line := range strings.Split(string(b), "\n") {
		l := strings.TrimSpace(line)
		if l == "" || l[0] == '#' || l[0] == ';' {
			continue
		}
		if strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]") {
			cur = strings.TrimSpace(l[1 : len(l)-1])
			if _, ok := secs[cur]; !ok {
				secs[cur] = map[string]string{}
				order = append(order, cur)
			}
			continue
		}
		if k, v, ok := strings.Cut(l, "="); ok && cur != "" {
			secs[cur][strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	yes := func(v string) bool { return v == "yes" || v == "1" || v == "zfs" }
	get := func(name, key string) (string, bool) {
		if v, ok := secs[name][key]; ok {
			return v, true
		}
		tpls := strings.Split(secs[name]["use_template"], ",")
		for i := len(tpls) - 1; i >= 0; i-- {
			if v, ok := secs["template_"+strings.TrimSpace(tpls[i])][key]; ok {
				return v, true
			}
		}
		return "", false
	}
	out := []Cover{}
	for _, name := range order {
		if strings.HasPrefix(name, "template_") || !sys.DatasetName(name) {
			continue
		}
		if v, ok := get(name, "autosnap"); ok && !yes(v) {
			continue
		}
		rec, _ := get(name, "recursive")
		out = append(out, Cover{Dataset: name, Recursive: yes(rec)})
	}
	return out
}

// Active reports whether an entry still runs: not inert and not disabled.
func (e Entry) Active() bool { return !e.Inert && e.DisabledFor == "" }

// What describes the entry in a few words ("scrub · every pool").
func (e Entry) What() string {
	s := e.Task
	if e.Task == "snapshot" {
		s = "snapshots (" + e.Tool + ")"
		if e.Covers != nil {
			var ds []string
			for _, c := range e.Covers {
				ds = append(ds, c.Dataset+map[bool]string{true: " (+ inside)"}[c.Recursive])
			}
			if len(ds) == 0 {
				return s + " · no datasets in " + SanoidConf
			}
			return s + " · " + strings.Join(ds, ", ")
		}
		if e.Pool != "" {
			return s + " · " + e.Pool
		}
		return s + " · every ZFS pool"
	}
	if e.Pool == "" && e.Engine != "snapraid" {
		s += " · every " + map[string]string{"zfs": "ZFS pool", "mdadm": "array"}[e.Engine]
	}
	return s
}

// DisableLines comments out the given lines of a cron file for a pool and
// returns the new content and how many lines changed.
func DisableLines(content string, lines []string, poolID string) (string, int) {
	want := map[string]bool{}
	for _, l := range lines {
		want[l] = true
	}
	all := strings.Split(content, "\n")
	n := 0
	for i, l := range all {
		if want[strings.TrimSpace(l)] {
			all[i] = Marker + poolID + ") " + strings.TrimSpace(l)
			n++
		}
	}
	return strings.Join(all, "\n"), n
}

// RestoreLines undoes DisableLines for a pool.
func RestoreLines(content, poolID string) (string, int) {
	all := strings.Split(content, "\n")
	n := 0
	for i, l := range all {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(l), Marker+poolID+") "); ok {
			all[i] = rest
			n++
		}
	}
	return strings.Join(all, "\n"), n
}
