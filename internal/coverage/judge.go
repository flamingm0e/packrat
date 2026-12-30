package coverage

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
)

// held is a good copy of one part.
type held struct {
	src  *source
	last Copied
	late bool
}

// days says how old a copy is.
func days(d time.Duration) string {
	switch n := int(d.Hours() / 24); {
	case n > 1:
		return fmt.Sprintf("%d days", n)
	case n == 1:
		return "1 day"
	}
	return fmt.Sprintf("%d hours", int(d.Hours()))
}

// late: a scheduled copy that wasn't made in time. A second copy is late too
// when it runs, but what it holds is old. A daily one may take backups that
// are a day old already.
func (m *Manager) late(x *source) bool {
	if due(x.every) == "" {
		return false
	}
	if m.now().Sub(x.at) > Late {
		return true
	}
	most := Late
	if x.every == "daily" && x.of != "" {
		most += 24 * time.Hour
	}
	return (x.of == "" || x.keeps) && m.now().Sub(x.last.At) > most
}

func and(a []string) string {
	if len(a) < 2 {
		return strings.Join(a, "")
	}
	return strings.Join(a[:len(a)-1], ", ") + " and " + a[len(a)-1]
}

func due(every string) string {
	return map[string]string{"15min": "every 15 minutes", "hourly": "hourly", "6h": "every 6 hours", "daily": "daily"}[every]
}

// judge fills in an item's copies and what they add up to.
func (m *Manager) judge(e *entry, srcs []source, b config.Backups) {
	var on []string
	for _, p := range e.parts {
		if !slices.Contains(on, p.place.name) {
			on = append(on, p.place.name)
		}
	}
	e.Copies = append(e.Copies, Copy{Label: "Original", Text: and(on)})
	if e.State == "unknown" || len(e.parts) == 0 {
		e.State, e.Verdict, e.Summary = "unknown", "Can’t tell", "It can’t be read now"
		return
	}
	if slices.ContainsFunc(e.parts, func(p part) bool { return p.place.gone }) {
		e.State, e.Verdict, e.Summary = "unknown", "Can’t tell", "Its pool isn’t running"
		return
	}
	copies := make([][]held, len(e.parts))
	var sum, notYet []string
	for i := range srcs {
		x := &srcs[i]
		last, ran := x.last, x.ran
		whole, good, same := 0, 0, 0
		some, why := "", ""
		for k, p := range e.parts {
			all, bit := x.covers(&e.Item, p)
			if bit != "" {
				some = join(some, bit)
			}
			if !all {
				continue
			}
			whole++
			switch {
			case x.dest.unknown || (x.dest.at.key != "" && x.dest.at.key == p.place.key):
				same++
			case !ran:
				why = "it hasn’t run yet"
			case last.Known && !sameDest(last.Dest, x.to):
				why = "it hasn’t run since it goes there"
			case last.Known && !read(last.Reads, p):
				why = "it hasn’t run since this was added"
			default:
				good++
				copies[k] = append(copies[k], held{src: x, last: last, late: m.late(x)})
			}
		}
		if whole == 0 && some == "" {
			continue
		}
		c := Copy{Text: x.text + " → " + x.dest.Name, Link: x.link}
		if x.from {
			c.Text = x.text + " ← " + x.dest.Name
		}
		if x.dest.Here && !x.dest.unknown {
			c.Text += ", on this NAS"
		}
		via := x.short + " → " + x.dest.Name
		if x.from {
			via = x.short + " ← " + x.dest.Name
		}
		switch {
		case good == len(e.parts):
			c.Label = "Copy"
			if x.dest.Offsite {
				c.Label = "Offsite"
			}
			if x.from {
				c.Label = "Comes from"
			}
			sum = append(sum, via)
		case good > 0 || (whole == 0 && some != ""):
			c.Label, c.Note = "Part of it", "only "+some
			if good > 0 {
				var in []string
				for k := range e.parts {
					if slices.ContainsFunc(copies[k], func(h held) bool { return h.src == x }) {
						in = append(in, name(e.parts[k]))
					}
				}
				c.Note = "only " + strings.Join(in, ", ")
				sum = append(sum, via)
			}
		case same > 0:
			c.Label, c.Note = "Not counted", "on the same disks"
			if x.dest.unknown {
				c.Note = "on this NAS, and Packrat can’t tell on which disk"
			}
		default:
			c.Label, c.Note = "Not yet", why
			notYet = append(notYet, via+", which hasn’t copied it yet")
		}
		if good > 0 {
			at := last.At
			c.Last = &at
			c.Late = m.late(x)
			if c.Late {
				c.Note = join(c.Note, "due "+due(x.every))
			}
			if !x.enabled {
				c.Note = join(c.Note, "the plan is off")
			}
			c.Tested = x.tested
			if x.testFailed {
				c.Note = join(c.Note, "its last test restore failed")
			}
			if last.Partial {
				c.Note = join(c.Note, "some files couldn’t be read")
			}
			if len(x.excludes) > 0 {
				c.Note = join(c.Note, "without "+strings.Join(x.excludes, ", "))
			}
			if x.mirrors {
				e.Notes = append(e.Notes, x.name+" mirrors: a file deleted here is deleted there too, at the next run.")
			}
		}
		if x.fails > 0 && (good > 0 || why != "") {
			t := "The last run of " + x.name + " failed"
			if x.fails > 1 {
				t = fmt.Sprintf("The last %d runs of %s failed", x.fails, x.name)
			}
			e.Notes = append(e.Notes, t+": "+strings.TrimSuffix(x.why, ".")+".")
		}
		e.Copies = append(e.Copies, c)
	}
	m.snapshots(e, b)
	m.leftOut(e, srcs, copies)
	m.verdict(e, on, copies)
	switch {
	case len(sum) > 0:
		e.Summary = strings.Join(sum, ", ")
	case len(notYet) > 0:
		e.Summary = strings.Join(notYet, ", ")
	case len(e.Copies) > 1:
		c := e.Copies[1]
		e.Summary = c.Text + ": " + c.Note
	default:
		e.Summary = "Nothing else has it"
	}
}

func name(p part) string {
	if p.id != "" {
		return p.id
	}
	if p.path != "" {
		return p.path
	}
	return p.dataset
}

// snapshots names the plans that take snapshots of it: they aren't copies.
func (m *Manager) snapshots(e *entry, b config.Backups) {
	for _, s := range b.Snapshots {
		if s.Enabled && slices.ContainsFunc(e.parts, func(p part) bool {
			return p.dataset != "" && slices.ContainsFunc(s.Datasets, func(d string) bool { return d == p.dataset || (s.Recursive && under(p.dataset, d)) })
		}) {
			e.Copies = append(e.Copies, Copy{Label: "Not counted", Text: "Snapshots by the plan " + s.Name, Link: "/backups?plan=" + s.Name, Note: "on the same disks"})
		}
	}
}

// leftOut drops a stack's folders that were left out of the plan that backs
// the stack up: that was a choice, and it's said.
func (m *Manager) leftOut(e *entry, srcs []source, copies [][]held) {
	if e.Kind != "stack" {
		return
	}
	for k, p := range e.parts {
		if len(copies[k]) > 0 {
			continue
		}
		for i := range srcs {
			if slices.Contains(srcs[i].leaves[e.Name], p.id) {
				copies[k] = []held{{}} // counted with whatever the others have
				e.Notes = append(e.Notes, p.id+" was left out of the plan "+srcs[i].name+".")
				break
			}
		}
	}
}

func (m *Manager) verdict(e *entry, on []string, copies [][]held) {
	total, offsite := -1, -1
	var late *held
	for _, hs := range copies {
		if len(hs) == 1 && hs[0].src == nil {
			continue // left out
		}
		all, far := map[string]bool{}, map[string]bool{}
		fresh := map[string]bool{}
		for _, h := range hs {
			k := h.src.dest.key()
			all[k] = true
			fresh[k] = fresh[k] || !h.late
			if h.src.dest.Offsite {
				far[k] = true
			}
		}
		if total < 0 || len(all) < total {
			total = len(all)
		}
		if offsite < 0 || len(far) < offsite {
			offsite = len(far)
		}
		for i, h := range hs {
			if h.late && !fresh[h.src.dest.key()] {
				if late == nil || (h.src.dest.Offsite && !late.src.dest.Offsite) || (h.src.dest.Offsite == late.src.dest.Offsite && h.last.At.Before(late.last.At)) {
					late = &hs[i]
				}
				if !slices.Contains(e.late, h.src.pool) {
					e.late = append(e.late, h.src.pool)
				}
			}
		}
	}
	total, offsite = max(total, 0), max(offsite, 0)
	e.Total, e.Offsite = total+1, offsite
	switch {
	case total == 0:
		e.State, e.Verdict, e.late = "bad", "Only on "+and(on), nil
		if slices.ContainsFunc(e.Copies, func(c Copy) bool { return c.Label == "Part of it" }) {
			e.Verdict = "Only a part has a copy"
		}
	case late != nil:
		what := "Copy"
		if late.src.dest.Offsite {
			what = "Offsite copy"
		}
		e.State, e.Verdict = "late", what+" is "+days(m.now().Sub(late.last.At))+" old"
	default:
		e.State, e.Verdict = "ok", fmt.Sprintf("%d copies, none offsite", total+1)
		if offsite > 0 {
			e.Verdict = fmt.Sprintf("%d copies, %d offsite", total+1, offsite)
		}
	}
	if e.State == "bad" && slices.ContainsFunc(e.parts, func(p part) bool { return strings.HasPrefix(p.place.key, "pool:snapraid-") }) {
		e.Notes = append(e.Notes, "Parity rebuilds a failed disk. It doesn’t bring back deleted files, or a lost NAS.")
	}
}
