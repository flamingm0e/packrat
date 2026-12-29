package logalerts

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/inventory"
	"packrat/internal/notify"
	"packrat/internal/sys"
	"packrat/internal/syslogs"
)

// finder puts the lines of one check into items.
type finder struct {
	w       *Watcher
	ctx     context.Context
	inv     *inventory.Inventory
	covered func(string) bool
	now     time.Time
	disks   map[string]disk // what the names meant when the line was written
}

func (f *finder) add(l syslogs.Line, h hit) {
	items := f.w.st.Items
	var key string
	it := &item{Event: h.event, Boot: l.Boot()}
	switch h.event {
	case DiskErrors:
		key = f.disk(it, h)
		// a filesystem that failed with its disk is one alert, with both
		for _, o := range items {
			if p := (part{it.Disk, it.DiskKey, it.Boot}); o.Event == Filesystem && o.on(p) {
				o.put(p)
				o.add(l, "", f.now)
				return
			}
		}
	case Filesystem:
		var ok bool
		if key, ok = f.filesystem(it, h); !ok {
			return
		}
	case OutOfMemory:
		if h.kind == killed {
			for _, o := range items {
				if o.Event == OutOfMemory && o.PID == h.pid {
					o.line(l)
				}
			}
			return
		}
		key = f.memory(it, h)
	case Service:
		u := f.w.st.Fails[h.unit]
		if u == nil {
			u = &failures{}
			f.w.st.Fails[h.unit] = u
		}
		u.Times = append(u.Times, l.Time)
		u.Total++
		return
	}
	old := items[key]
	if old == nil && it.Dev != "" {
		// a disk plugged in a moment ago may not have been known by more
		// than its kernel name at its first line: it's the same alert
		for _, o := range items {
			if o.Event == it.Event && o.Dev == it.Dev && o.Boot == it.Boot && (o.DiskKey == "" || it.DiskKey == "") {
				old = o
			}
		}
	}
	if old == nil {
		it.Kinds = []string{h.kind}
		if f.w.covered(it, f.disks, f.covered) {
			return
		}
		it.Waits, it.Held = h.kind == reset, it.PoolID != ""
		items[key], old = it, it
	} else {
		if it.Event == Filesystem && it.Name == it.Dev && old.Name != old.Dev {
			it.Name, it.Facts = old.Name, old.Facts // unmounted since
		}
		// the disk may have another name since a restart
		old.Name, old.Disk, old.Facts, old.PID, old.In = it.Name, it.Disk, it.Facts, it.PID, it.In
		old.Dev, old.Boot = it.Dev, it.Boot
		if it.DiskKey != "" {
			old.DiskKey, old.PoolID = it.DiskKey, it.PoolID
		}
		for _, p := range it.On {
			old.put(p)
		}
	}
	old.add(l, h.kind, f.now)
}

// add counts a line.
func (it *item) add(l syslogs.Line, kind string, now time.Time) {
	if kind != "" && !slices.Contains(it.Kinds, kind) {
		it.Kinds = append(it.Kinds, kind)
	}
	if kind == readonly {
		it.Held = false // worth telling at once
	}
	if it.Waits {
		if kind == reset {
			it.Resets = append(it.Resets, l.Time)
			it.Resets = slices.DeleteFunc(it.Resets, func(t time.Time) bool { return l.Time.Sub(t) > often })
			it.First, it.Count = it.Resets[0], len(it.Resets)-1
			it.Lines = slices.DeleteFunc(it.Lines, func(o syslogs.Line) bool { return o.Time.Before(it.First) })
		}
		if kind != reset || len(it.Resets) >= tooOften {
			it.Waits, it.Resets = false, nil
		}
	}
	it.Count++
	if it.First.IsZero() || l.Time.Before(it.First) {
		it.First = l.Time
	}
	if l.Time.After(it.Latest) {
		it.Latest = l.Time
	}
	it.Seen = now
	it.line(l)
}

// line keeps a line: the first ones and the latest.
func (it *item) line(l syslogs.Line) {
	if r := []rune(l.Message); len(r) > 400 {
		l.Message = string(r[:400]) + "…"
	}
	if len(it.Lines) == firstLines+lastLines {
		it.Lines = slices.Delete(it.Lines, firstLines, firstLines+1)
		it.Dropped++
	}
	it.Lines = append(it.Lines, l)
}

// fold puts a disk's alert into that of the filesystem that failed with it.
func (w *Watcher) fold(folded map[string]bool) {
	for _, fs := range w.st.Items {
		if fs.Event != Filesystem {
			continue
		}
		for k, d := range w.st.Items {
			if d.Event != DiskErrors || !fs.on(part{d.Disk, d.DiskKey, d.Boot}) {
				continue
			}
			fs.Count += d.Count
			fs.Dropped += d.Dropped
			all := append(slices.Clone(fs.Lines), d.Lines...)
			slices.SortStableFunc(all, func(a, b syslogs.Line) int { return a.Time.Compare(b.Time) })
			fs.Lines = nil
			for _, l := range all {
				fs.line(l)
			}
			if d.First.Before(fs.First) {
				fs.First = d.First
			}
			if d.Latest.After(fs.Latest) {
				fs.Latest = d.Latest
			}
			if d.Seen.After(fs.Seen) {
				fs.Seen = d.Seen
			}
			delete(w.st.Items, k)
			folded[k] = true
		}
	}
}

// disk fills in which disk, link or controller it is, and returns its key.
func (f *finder) disk(it *item, h hit) string {
	name := h.dev
	if parent(name) == "" {
		var found []string
		for n, d := range f.disks {
			if d.Link == h.dev || d.SCSI == h.dev || strings.HasPrefix(h.dev, "nvme") && strings.HasPrefix(n, h.dev+"n") {
				found = append(found, n)
			}
		}
		if len(found) != 1 { // none, or a link with several disks behind it
			it.Name = "Disk controller " + h.dev
			if strings.HasPrefix(h.dev, "ata") {
				it.Name = "SATA link " + h.dev
			} else if h.dev[0] >= '0' && h.dev[0] <= '9' {
				it.Name = "The disk at SCSI address " + h.dev
			}
			it.Facts = []notify.Fact{{Name: "Link", Value: h.dev}}
			return DiskErrors + ":" + h.dev
		}
		name = found[0]
	}
	it.Name, it.Disk, it.Dev = "Disk "+name, name, name
	d, ok := f.disks[name]
	if !ok {
		it.Facts = []notify.Fact{{Name: "Disk", Value: name}}
		return DiskErrors + ":" + name
	}
	it.DiskKey, it.PoolID = d.Key, d.PoolID
	it.Facts = d.facts(name)
	return DiskErrors + ":" + d.Key
}

func (d disk) facts(name string) []notify.Fact {
	parts := []string{name}
	if d.Bay != "" {
		parts = append(parts, d.Bay)
	}
	if d.Size > 0 {
		parts = append(parts, size(d.Size))
	}
	out := []notify.Fact{{Name: "Disk", Value: strings.Join(parts, " · ")}}
	if d.Pool != "" {
		v := d.Pool
		if d.Role != "" {
			v += " (" + d.Role + ")"
		}
		out = append(out, notify.Fact{Name: "Pool", Value: v})
	}
	return out
}

// size as disks are sold: 8 TB.
func size(b int64) string {
	if b >= 1e12 {
		return strconv.FormatFloat(float64(b/1e11)/10, 'f', -1, 64) + " TB"
	}
	if b >= 1e9 {
		return strconv.FormatInt(b/1e9, 10) + " GB"
	}
	return strconv.FormatInt(b/1e6, 10) + " MB"
}

// filesystem fills in which filesystem it is, and returns its key; false:
// its pool's alerts were turned off.
func (f *finder) filesystem(it *item, h hit) (string, bool) {
	name := parent(h.dev)
	d, known := f.disks[name]
	at := f.mounted(h.dev)
	var pool *inventory.Pool
	for i, p := range f.inv.Pools {
		if p.ID == d.PoolID && known || p.Device != "" && p.Device == h.dev || at != "" && p.Mountpoint == at {
			pool = &f.inv.Pools[i]
			break
		}
	}
	for _, n := range []string{name, h.also} {
		if n != "" {
			it.put(part{n, f.disks[n].Key, it.Boot})
		}
	}
	it.Dev = h.dev
	it.Facts = []notify.Fact{{Name: "Filesystem", Value: h.fs + " on " + h.dev}}
	if at != "" {
		it.Facts = append(it.Facts, notify.Fact{Name: "Mounted at", Value: at})
	}
	if h.also != "" {
		name, d = h.also, f.disks[h.also]
		known = d.Key != ""
	}
	if known {
		it.Facts = append(it.Facts, d.facts(name)...)
	} else if pool != nil {
		it.Facts = append(it.Facts, notify.Fact{Name: "Pool", Value: pool.Name})
	}
	if pool != nil {
		if f.w.PoolMuted != nil && f.w.PoolMuted(*pool) {
			return "", false
		}
		it.PoolID = pool.ID
		// one filesystem for the whole pool; SnapRAID's disks have one each
		if pool.Engine == "btrfs" || pool.Engine == "mdadm" {
			it.Name = pool.Name
			return Filesystem + ":" + pool.ID, true
		}
	}
	if it.Name = at; at == "" {
		it.Name = h.dev
	}
	if dk, ok := f.disks[parent(h.dev)]; ok {
		it.DiskKey = dk.Key
		return Filesystem + ":" + dk.Key + "/" + strings.TrimPrefix(h.dev, parent(h.dev)), true
	}
	return Filesystem + ":" + h.dev, true
}

// mounted is where a device is mounted, "" when it isn't: the shortest
// path of several.
func (f *finder) mounted(dev string) string {
	if strings.ContainsAny(dev, "/.") {
		return ""
	}
	num := ""
	if b, err := f.w.Host.ReadFile("/sys/class/block/" + dev + "/dev"); err == nil {
		num = strings.TrimSpace(string(b))
	}
	b, err := f.w.Host.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return ""
	}
	best := ""
	for _, l := range strings.Split(string(b), "\n") {
		left, right, ok := strings.Cut(l, " - ")
		a, z := strings.Fields(left), strings.Fields(right)
		if !ok || len(a) < 5 || len(z) < 2 || (num == "" || a[2] != num) && z[1] != "/dev/"+dev {
			continue
		}
		at := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\134`, `\`).Replace(a[4])
		if best == "" || len(at) < len(best) {
			best = at
		}
	}
	return best
}

// memory fills in which program was ended, and where it ran.
func (f *finder) memory(it *item, h hit) string {
	it.Name, it.PID = h.program, h.pid
	it.Facts = []notify.Fact{{Name: "Program", Value: h.program}}
	key := h.program
	if id := container(h.where); id != "" {
		name := ""
		if f.w.Container != nil {
			name = f.w.Container(f.ctx, id)
		}
		if name == "" {
			name = id[:12]
		}
		it.In, key = "the container "+name, "container/"+name
		it.Facts = append(it.Facts, notify.Fact{Name: "Container", Value: name})
	} else if u := service(h.where); u != "" {
		it.Unit, it.In, key = u, "the service "+strings.TrimSuffix(u, ".service"), u
		it.Facts = append(it.Facts, notify.Fact{Name: "Service", Value: u})
	}
	return OutOfMemory + ":" + key
}

// results are systemd's words for how a service failed.
var results = map[string]string{
	"exit-code": "it exited with an error", "signal": "it was ended by a signal", "core-dump": "it crashed", "timeout": "it took too long to start or stop",
	"oom-kill": "it was ended to free memory", "watchdog": "it stopped responding", "start-limit-hit": "it failed too many times in a row", "resources": "the system couldn't give it what it needs",
}

// services looks at each service that failed lately: whether it's still
// failed, keeps failing, or runs again.
func (w *Watcher) services(ctx context.Context, now time.Time) {
	for unit, u := range w.st.Fails {
		key := Service + ":" + unit
		it := w.st.Items[key]
		b, err := w.Host.Run(ctx, "systemctl", sys.UnitStateArgs(unit)...)
		show := sys.ParseShow(string(b))
		if err != nil || len(show) != 1 {
			continue // it stays as it is
		}
		s := show[0]
		var last time.Time
		if len(u.Times) > 0 {
			last = u.Times[len(u.Times)-1]
		}
		u.Times = slices.DeleteFunc(u.Times, func(t time.Time) bool { return now.Sub(t) >= often })
		keeps := (u.Keeps || len(u.Times) >= tooOften) && now.Sub(last) < settled
		u.Keeps = keeps
		var bad bool
		switch s["ActiveState"] {
		case "failed":
			bad = true
		case "inactive": // stopped, or done
		case "activating":
			bad = keeps || it != nil
		default:
			bad = keeps
		}
		if !bad || s["LoadState"] == "not-found" {
			if it != nil {
				u.Times = nil // it's over: a new one counts from the start
			}
			delete(w.st.Items, key)
			u.Keeps = false
			if u.Total, u.Read = len(u.Times), 0; u.Total == 0 {
				delete(w.st.Fails, unit)
			}
			continue
		}
		if it == nil {
			if w.st.Items[OutOfMemory+":"+unit] != nil && s["Result"] == "oom-kill" {
				continue // the alert about the memory says it
			}
			it = &item{Event: Service, Unit: unit, Name: strings.TrimSuffix(unit, ".service"), Kinds: []string{failed}, First: last}
			if len(u.Times) > 0 {
				it.First = u.Times[0]
			}
			w.st.Items[key] = it
		}
		n, _ := strconv.Atoi(s["NRestarts"])
		it.Count = u.Total
		if last.After(it.Latest) {
			it.Latest, it.Seen = last, now
		}
		it.Facts = []notify.Fact{{Name: "Service", Value: unit}}
		if n > 0 {
			it.Facts = append(it.Facts, notify.Fact{Name: "Restarts", Value: strconv.Itoa(n)})
		}
		why := results[s["Result"]]
		if why == "" {
			why = "it stopped with an error"
		}
		times := strconv.Itoa(n) + " times"
		if n == 1 {
			times = "once"
		}
		switch {
		case s["ActiveState"] != "failed":
			it.Detail = fmt.Sprintf("It failed %d times, and systemd starts it again each time", it.Count)
		case n > 0:
			it.Detail = "systemd restarted it " + times + " and then gave up: " + why
		default:
			it.Detail = "It isn't running: " + why
		}
		if u.Read != u.Total {
			if p, err := w.Logs.Read(ctx, syslogs.Filter{Service: unit, Limit: 50}); err == nil {
				it.Lines = nil
				for _, l := range lastWords(p.Lines) {
					it.line(l)
				}
				u.Read = u.Total
			}
		}
	}
}

// lastWords are the lines that tell why a service failed, oldest first, of
// its lines newest first: the last ones it wrote itself, which say more
// than systemd's, and systemd's last ones.
func lastWords(lines []syslogs.Line) []syslogs.Line {
	var out []syslogs.Line
	own, systemd := 0, 0
	for _, l := range lines {
		if l.PID == 1 {
			if systemd < lastLines {
				out = append(out, l)
				systemd++
			}
		} else if own < firstLines {
			out = append(out, l)
			own++
		}
	}
	slices.Reverse(out)
	return out
}

func (it *item) is(kind string) bool { return slices.Contains(it.Kinds, kind) }

// condition is the item as an alert. Its words go out in messages, so they
// never hold the log's lines: those stay on the page.
func (it *item) condition() notify.Condition {
	c := notify.Condition{Event: it.Event, Log: &notify.LogPart{First: it.First, Latest: it.Latest, Count: it.Count, Dropped: it.Dropped,
		Lines: slices.Clone(it.Lines), Facts: slices.Clone(it.Facts)}}
	var about []string
	for _, f := range it.Facts {
		about = append(about, f.Value)
	}
	switch it.Event {
	case DiskErrors:
		r, wr := it.is(read), it.is(write)
		switch {
		case it.is(offline):
			c.Title = it.Name + " stopped answering"
		case r && wr:
			c.Title = it.Name + ": read and write errors"
		case r:
			c.Title = it.Name + ": read errors"
		case wr:
			c.Title = it.Name + ": write errors"
		default:
			c.Title = it.Name + " keeps being reset"
		}
		c.Detail, c.Link = strings.Join(about, " · "), "/storage"
		if it.DiskKey != "" {
			c.Link = "/storage/disks/" + it.Disk
		}
	case Filesystem:
		if c.Title = "Filesystem errors on " + it.Name; it.is(readonly) {
			c.Title = "The filesystem on " + it.Name + " stopped accepting changes"
		}
		c.Detail, c.Link = strings.Join(about, " · "), "/storage"
	case OutOfMemory:
		c.Title, c.Detail = "Out of memory: "+it.Name+" was ended", "The kernel ended it to free memory"
		if it.In != "" {
			c.Detail = "In " + it.In + " · the kernel ended it to free memory"
		}
		if it.Count > 1 {
			c.Detail += fmt.Sprintf(" · %d times", it.Count)
		}
		c.Link = "/system/logs?level=all&service=kernel"
	case Service:
		if c.Title = it.Name + " failed"; it.Count >= tooOften {
			c.Title = it.Name + " keeps failing"
		}
		c.Detail, c.Link = it.Detail, "/system/logs?level=all&service="+it.Name
	}
	if len(c.Title) > 200 {
		c.Title = strings.ToValidUTF8(c.Title[:200], "")
	}
	return c
}
