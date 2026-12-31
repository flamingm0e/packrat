package restic

import (
	"maps"
	"slices"
	"strings"
	"time"

	"packrat/internal/config"
)

// What a second copy keeps (Phase 24 part 1). restic's own forget sees one
// repository at a time: with it, a snapshot the copy's Keep removed would be
// copied again at every run. So the rule is worked out here, over what both
// repositories hold together: what it keeps is copied, and only copies are
// ever removed, by their IDs. It's restic's rule (forget's ApplyPolicy), and
// the tests hold it against restic's own answers.

// point is a snapshot as restic lists it.
type point struct {
	ID       string    `json:"id"`
	Original string    `json:"original"` // a copy: the ID it was copied from
	Time     time.Time `json:"time"`
	Paths    []string  `json:"paths"`
	Tags     []string  `json:"tags"`
	Hostname string    `json:"hostname"`
}

// origin is the ID a snapshot was first made with: the same for all copies.
func (p point) origin() string {
	if p.Original != "" {
		return p.Original
	}
	return p.ID
}

// kept says which of these snapshots a rule keeps, by origin: as restic
// forget does, for each host and set of paths on its own.
func kept(points []point, k config.Keep) map[string]bool {
	groups := map[string][]point{}
	for _, p := range points {
		paths := slices.Sorted(slices.Values(p.Paths))
		key := p.Hostname + "\x00" + strings.Join(paths, "\x00")
		groups[key] = append(groups[key], p)
	}
	out := map[string]bool{}
	for _, g := range groups {
		slices.SortStableFunc(g, func(a, b point) int { return b.Time.Compare(a.Time) })
		type rule struct {
			left, last int
			of         func(t time.Time, nr int) int
		}
		rules := []rule{
			{k.Frequent, -1, func(_ time.Time, nr int) int { return nr }},
			{k.Hourly, -1, func(t time.Time, _ int) int {
				return t.Year()*1000000 + int(t.Month())*10000 + t.Day()*100 + t.Hour()
			}},
			{k.Daily, -1, func(t time.Time, _ int) int { return t.Year()*10000 + int(t.Month())*100 + t.Day() }},
			{k.Weekly, -1, func(t time.Time, _ int) int { y, w := t.ISOWeek(); return y*100 + w }},
			{k.Monthly, -1, func(t time.Time, _ int) int { return t.Year()*100 + int(t.Month()) }},
			{k.Yearly, -1, func(t time.Time, _ int) int { return t.Year() }},
		}
		for nr, p := range g {
			for i := range rules {
				r := &rules[i]
				if r.left <= 0 {
					continue
				}
				// the oldest one is kept while a rule has room, so a young
				// repository doesn't lose its start
				if v := r.of(p.Time, nr); v != r.last || nr == len(g)-1 {
					out[p.origin()] = true
					r.last = v
					r.left--
				}
			}
		}
	}
	return out
}

// keptOf is kept for each plan on its own, as each plan's snapshots are in
// the first repository: two plans of the same folders don't take each
// other's places (#446).
func keptOf(points []point, k config.Keep) map[string]bool {
	plans := map[string][]point{}
	for _, p := range points {
		of := slices.DeleteFunc(slices.Clone(p.Tags), func(t string) bool { return !strings.HasPrefix(t, "packrat-") })
		if len(of) == 0 {
			of = []string{""}
		}
		for _, t := range of {
			plans[t] = append(plans[t], p)
		}
	}
	out := map[string]bool{}
	for _, l := range plans {
		maps.Copy(out, kept(l, k))
	}
	return out
}

// toCopy lists the source's snapshots the target should get, newest first:
// those the copy keeps and doesn't have. all: the target keeps everything.
func toCopy(source, target []point, k config.Keep, all bool) []point {
	have := map[string]bool{}
	for _, t := range target {
		have[t.origin()] = true
	}
	var missing []point
	for _, s := range source {
		if !have[s.origin()] {
			missing = append(missing, s)
		}
	}
	if !all {
		keep := keptOf(append(slices.Clone(target), missing...), k)
		missing = slices.DeleteFunc(missing, func(s point) bool { return !keep[s.origin()] })
	}
	slices.SortStableFunc(missing, func(a, b point) int { return b.Time.Compare(a.Time) })
	return missing
}

// toForget lists the target's copies its rule doesn't keep. Only copies: a
// snapshot made there itself is never removed, whatever its tag.
func toForget(target []point, k config.Keep) []point {
	keep := keptOf(target, k)
	var out []point
	for _, t := range target {
		if t.Original != "" && !keep[t.origin()] {
			out = append(out, t)
		}
	}
	return out
}
