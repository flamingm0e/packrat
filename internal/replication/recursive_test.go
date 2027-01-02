package replication

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// treeModel is ZFS with datasets inside datasets: a recursive send (-R)
// sends each in turn, and one that holds half a copy refuses others.
type treeModel struct {
	*zfsModel
	order []string          // the source's datasets, parents first
	half  map[string]string // target → the snapshot it holds half of
	cut   string            // the target whose transfer breaks next
}

func (z *treeModel) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	last := args[len(args)-1]
	switch {
	case slices.Contains(args, "receive_resume_token"):
		if z.half[last] != "" {
			return []byte("1-abc-d0-789c63a2\n"), nil
		}
		return []byte("-\n"), nil
	case args[0] == "list" && slices.Contains(args, "-r"):
		var b strings.Builder
		for _, d := range z.order {
			for _, s := range z.here[d] {
				fmt.Fprintf(&b, "%s@%s\n", d, s.name)
			}
		}
		return []byte(b.String()), nil
	case (args[0] == "snapshot" || args[0] == "destroy") && args[1] == "-r":
		ds, s, _ := strings.Cut(last, "@")
		for d := range z.here {
			if d == ds || strings.HasPrefix(d, ds+"/") {
				if _, err := z.zfsModel.Run(ctx, name, args[0], d+"@"+s); err != nil {
					return nil, err
				}
			}
		}
		return nil, nil
	}
	return z.zfsModel.Run(ctx, name, args...)
}

func (z *treeModel) Pipe(_ context.Context, from, to []string, _ func(string)) error {
	for _, c := range [][]string{from, to} {
		if sys.Allowed(c[0], c[1:]) != nil && sys.AllowedWrite(c[0], c[1:]) != nil {
			return fmt.Errorf("not allowed: %s", strings.Join(c, " "))
		}
	}
	z.calls = append(z.calls, strings.Join(from, " "))
	tgt, fail := to[len(to)-1], func(s string) error { return &sys.ExitError{Cmd: "zfs receive", Code: 1, Stderr: s} }
	if slices.Contains(from, "-t") {
		z.here[tgt] = append(z.here[tgt], snapAt{z.half[tgt], z.clock})
		delete(z.half, tgt)
		return nil
	}
	ds, snap, _ := strings.Cut(from[len(from)-1], "@")
	base := ""
	if i := slices.Index(from, "-i"); i >= 0 {
		base = strings.TrimPrefix(from[i+1], "@")
	}
	for _, d := range z.order {
		if d != ds && (!slices.Contains(from, "-R") || !strings.HasPrefix(d, ds+"/")) {
			continue
		}
		t := tgt + strings.TrimPrefix(d, ds)
		has := func(m []snapAt, n string) bool {
			return slices.ContainsFunc(m, func(x snapAt) bool { return x.name == n })
		}
		switch _, there := z.here[t]; {
		case z.half[t] != "":
			return fail("destination " + t + " contains partially-complete state")
		case base != "" && has(z.here[d], base) && !has(z.here[t], base):
			return fail("most recent snapshot of " + t + " does not match incremental source")
		case base == "" && there:
			return fail("destination exists")
		case z.cut == t:
			z.cut = ""
			if z.half[t] = snap; !there {
				z.here[t] = nil
			}
			return &sys.ExitError{Cmd: "zfs send", Code: 1, Stderr: "signal: terminated"}
		}
		z.here[t] = append(z.here[t], snapAt{snap, z.clock})
	}
	return nil
}

// A recursive transfer cut short inside the datasets goes on with the next
// run, whichever one it was at, and every copy ends up level (#489).
func TestRecursiveInterrupted(t *testing.T) {
	const top = "backup/vault01/photos"
	for _, cut := range []string{top, top + "/a", top + "/a/b", top + "/c"} {
		for _, later := range []bool{false, true} { // the first run, or a later one
			p := photos("local")
			p.Recursive = true
			p.Keep = config.Keep{Daily: 30}
			st := storeWith(t, p)
			order := []string{"tank/photos", "tank/photos/a", "tank/photos/a/b", "tank/photos/c"}
			z := &treeModel{zfsModel: &zfsModel{here: map[string][]snapAt{"backup/vault01": nil}}, order: order, half: map[string]string{}}
			for _, d := range order {
				z.here[d] = nil
			}
			z.there, z.clock = z.here, time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
			run := func() error {
				z.clock = z.clock.Add(24 * time.Hour)
				return Run(context.Background(), z, st, nil, nil, "offsite", revision(p), z.clock, func(string) {})
			}
			if later {
				if err := run(); err != nil {
					t.Fatal(err)
				}
			}
			z.cut = cut
			if err := run(); err == nil {
				t.Fatalf("%s: the cut run passed", cut)
			}
			for n := range 2 {
				if err := run(); err != nil {
					t.Errorf("%s later=%v: run %d after it: %v", cut, later, n+1, err)
				}
			}
			newest := z.here[top][len(z.here[top])-1].name
			for _, d := range order {
				c := z.here[top+strings.TrimPrefix(d, "tank/photos")]
				if len(c) == 0 || c[len(c)-1].name != newest {
					t.Errorf("%s later=%v: the copy of %s stayed behind: %v", cut, later, d, c)
				}
			}
			if len(z.half) != 0 {
				t.Errorf("%s: half copies left: %v", cut, z.half)
			}
		}
	}
}
