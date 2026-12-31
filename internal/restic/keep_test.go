package restic

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
)

// The rule for second copies is restic's own: testdata/keep holds snapshot
// lists and what restic forget --dry-run kept of them (restic 0.18.0 and
// 0.19.1, random times, hosts and paths; dev/vm made them).
func TestKeptAsRestic(t *testing.T) {
	files, _ := filepath.Glob("testdata/keep/*.json")
	if len(files) == 0 {
		t.Fatal("no recorded answers")
	}
	n := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var rec struct {
			Snapshots []point `json:"snapshots"`
			Cases     []struct {
				Keep config.Keep `json:"keep"`
				Kept []string    `json:"kept"`
			} `json:"cases"`
		}
		if err := json.Unmarshal(b, &rec); err != nil {
			t.Fatal(f, err)
		}
		for i, c := range rec.Cases {
			n++
			got := []string{}
			for id := range kept(rec.Snapshots, c.Keep) {
				got = append(got, id)
			}
			slices.Sort(got)
			slices.Sort(c.Kept)
			if !slices.Equal(got, c.Kept) {
				t.Errorf("%s case %d %+v: kept %d, restic %d", f, i, c.Keep, len(got), len(c.Kept))
			}
		}
	}
	if n < 20 {
		t.Errorf("only %d cases", n)
	}
}

func daily(n int, from time.Time) []point {
	var out []point
	for i := range n {
		out = append(out, point{ID: fmt.Sprintf("%064x", i+1), Time: from.AddDate(0, 0, i), Hostname: "vault-01", Paths: []string{"/tank/docs"}, Tags: []string{"packrat-docs"}})
	}
	return out
}

// What a copy's rule removed isn't copied again, and the first snapshots
// of a run stay: once a run is done, the next one has nothing to do.
func TestCopySettles(t *testing.T) {
	start := time.Date(2026, 1, 1, 3, 30, 0, 0, time.UTC)
	k := config.Keep{Daily: 7, Weekly: 4, Monthly: 3}
	var target []point
	for day := 1; day <= 200; day++ {
		all := daily(day, start)
		source := all[max(0, day-14):] // main keeps two weeks
		for i, s := range toCopy(source, target, k, false) {
			target = append(target, point{ID: fmt.Sprintf("c%d-%d", day, i), Original: s.ID, Time: s.Time, Hostname: s.Hostname, Paths: s.Paths, Tags: s.Tags})
		}
		gone := toForget(target, k)
		target = slices.DeleteFunc(target, func(p point) bool {
			return slices.ContainsFunc(gone, func(g point) bool { return g.ID == p.ID })
		})
		if again := toCopy(source, target, k, false); len(again) != 0 {
			t.Fatalf("day %d: %d would be copied again", day, len(again))
		}
	}
	if len(target) < 10 || len(target) > 14 {
		t.Errorf("%d kept", len(target))
	}
}

// A snapshot made in the second repository itself is never removed, and an
// append-only server gets everything.
func TestOnlyCopiesGo(t *testing.T) {
	own := daily(30, time.Date(2026, 1, 1, 3, 30, 0, 0, time.UTC))
	if g := toForget(own, config.Keep{Daily: 1}); len(g) != 0 {
		t.Errorf("%d of its own would go", len(g))
	}
	if n := len(toCopy(own, own[:3], config.Keep{}, true)); n != 27 {
		t.Errorf("copies %d to an append-only server, want 27", n)
	}
}

func TestPickAndPattern(t *testing.T) {
	var b strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&b, `{"message_type":"node","type":"file","path":"/tank/f%04d","size":%d}`+"\n", i, 1000+i)
	}
	b.WriteString(`{"type":"file","path":"/tank/big","size":5000000}` + "\n" + `{"type":"dir","path":"/tank/dir"}` + "\n" + `{"type":"file","path":"/tank/ends in a space ","size":1}`)
	r := uint64(0)
	rank := func() uint64 { r = r*6364136223846793005 + 1442695040888963407; return r }
	s, all, big, err := pick(strings.NewReader(b.String()), resticProgram{}.item, 400_000, rank)
	if err != nil || all != 5002 || big != 1 {
		t.Fatalf("all %d big %d %v", all, big, err)
	}
	var sum int64
	for _, f := range s.files {
		sum += f.size
		if f.path == "/tank/big" || strings.HasSuffix(f.path, " ") {
			t.Errorf("picked %q", f.path)
		}
	}
	if s.Len() == 0 || s.Len() > TestFiles || sum > 400_000 || sum != s.bytes {
		t.Errorf("picked %d files, %d bytes (%d)", s.Len(), sum, s.bytes)
	}
	if got := pattern(`/tank/a [1]*?\$x`); got != `/tank/a \[1]\*\?\\$$x` {
		t.Errorf("pattern %s", got)
	}
}
