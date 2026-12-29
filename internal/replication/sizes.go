package replication

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Sizes are the Btrfs subvolumes' sizes, for the form: what a first run
// sends. Btrfs has to walk every file for one, so they're measured in the
// background, one at a time, and kept for an hour.
type Sizes struct {
	// Bytes by <pool>/<path>, without the subvolumes inside it.
	Bytes map[string]int64 `json:"bytes"`
	// Measuring: more are coming; ask again.
	Measuring bool `json:"measuring"`
}

const sizesFor = time.Hour

// Sizes returns the ones known now, and starts measuring the others.
func (m *Manager) Sizes(ctx context.Context) Sizes {
	out := Sizes{Bytes: map[string]int64{}}
	if m.Subvols == nil {
		return out
	}
	all := m.Subvols.All(ctx)
	m.sizeMu.Lock()
	defer m.sizeMu.Unlock()
	if !m.measuring && len(all) > 0 && m.now().Sub(m.sized) > sizesFor {
		m.measuring = true
		go m.measure(context.WithoutCancel(ctx), all)
	}
	for _, s := range all {
		if n, ok := m.sizes[s]; ok {
			out.Bytes[s] = n
		}
	}
	out.Measuring = m.measuring
	return out
}

// measure takes the deepest first: what's inside a subvolume counts in
// btrfs's number for it, and not in ours.
func (m *Manager) measure(ctx context.Context, all []string) {
	all = slices.Clone(all)
	slices.SortStableFunc(all, func(a, b string) int { return strings.Count(b, "/") - strings.Count(a, "/") })
	at := map[string]string{}
	whole := map[string]int64{}
	for _, s := range all {
		pl, rel, _ := strings.Cut(s, "/")
		if _, ok := at[pl]; !ok {
			at[pl] = ""
			if ov, err := m.Subvols.List(ctx, pl); err == nil {
				at[pl] = ov.Mount
			}
		}
		if at[pl] == "" {
			continue
		}
		o, err := m.Host.Run(ctx, "btrfs", "filesystem", "du", "-s", "--raw", at[pl]+"/"+rel)
		if err != nil {
			continue
		}
		n, ok := duTotal(string(o))
		if !ok {
			continue
		}
		whole[s] = n
		for x, k := range whole {
			// only the ones directly inside: theirs hold the deeper ones
			if parent(x, all) == s {
				n -= k
			}
		}
		m.sizeMu.Lock()
		if m.sizes == nil {
			m.sizes = map[string]int64{}
		}
		m.sizes[s] = max(n, 0)
		m.sizeMu.Unlock()
	}
	m.sizeMu.Lock()
	m.measuring, m.sized = false, m.now()
	m.sizeMu.Unlock()
}

// parent is the subvolume of all that s is directly inside ("": none).
func parent(s string, all []string) string {
	best := ""
	for _, x := range all {
		if strings.HasPrefix(s, x+"/") && len(x) > len(best) {
			best = x
		}
	}
	return best
}

// firstSize is what a plan's first run sends, when every size is known.
func (m *Manager) firstSize(subvolumes []string) (int64, bool) {
	m.sizeMu.Lock()
	defer m.sizeMu.Unlock()
	var sum int64
	for _, s := range subvolumes {
		n, ok := m.sizes[s]
		if !ok {
			return 0, false
		}
		sum += n
	}
	return sum, true
}
