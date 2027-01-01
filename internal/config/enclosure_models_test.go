package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The catalog of cases (owner, 2026-12-17): every model is a layout that
// saves as it is, with every bay empty, under an id of its own.
func TestEnclosureModels(t *testing.T) {
	id := regexp.MustCompile(`^[a-z0-9-]+$`)
	seen := map[string]bool{}
	models := EnclosureModels()
	if len(models) == 0 {
		t.Fatal("no models")
	}
	for i := 1; i < len(models); i++ {
		if strings.ToLower(models[i].Maker) < strings.ToLower(models[i-1].Maker) {
			t.Errorf("%s is listed after %s: not by maker", models[i].ID, models[i-1].ID)
		}
	}
	for _, m := range models {
		if !id.MatchString(m.ID) || seen[m.ID] {
			t.Errorf("id %q: not a-z, 0-9 and -, or twice", m.ID)
		}
		seen[m.ID] = true
		if m.Maker == "" || m.Name == "" || m.Enclosure.Name != m.Maker+" "+m.Name {
			t.Errorf("%s: maker %q, name %q, layout named %q", m.ID, m.Maker, m.Name, m.Enclosure.Name)
		}
		if err := m.Enclosure.Check(); err != nil {
			t.Errorf("%s: %v", m.ID, err)
		}
		labels := map[string]bool{}
		for _, g := range m.Enclosure.Groups {
			for _, s := range g.Slots {
				if s.Disk != "" {
					t.Errorf("%s: %s holds %q", m.ID, s.Label, s.Disk)
				}
				if labels[s.Label] {
					t.Errorf("%s: two bays called %q", m.ID, s.Label)
				}
				labels[s.Label] = true
			}
		}
	}

	n5, ok := EnclosureModelByID("jonsbo-n5")
	if !ok || len(n5.Enclosure.Groups) != 3 {
		t.Fatalf("jonsbo-n5: %v %+v", ok, n5)
	}
	g := n5.Enclosure.Groups
	if len(g[0].Slots) != 8 || g[0].Columns != 8 || g[0].Slots[7].Label != "Bay 8" ||
		len(g[1].Slots) != 4 || g[1].Slots[0].Label != "Bay 9" || g[1].Slots[3].Label != "Bay 12" ||
		len(g[2].Slots) != 4 || g[2].Slots[0].Label != "SSD 1" || g[2].Slots[3].Label != "SSD 4" {
		t.Errorf("jonsbo-n5's bays: %+v", g)
	}
	if n4, _ := EnclosureModelByID("jonsbo-n4"); n4.Note == "" || n4.Enclosure.Groups[1].Slots[0].Label != "Bay 5" {
		t.Errorf("jonsbo-n4: %+v", n4)
	}
	if _, ok := EnclosureModelByID("nope"); ok {
		t.Error("found a case that isn't in the catalog")
	}
	// a fresh copy each call: changing one doesn't change the catalog
	models[0].Enclosure.Groups[0].Slots[0].Disk = "/dev/disk/by-id/x"
	if EnclosureModels()[0].Enclosure.Groups[0].Slots[0].Disk != "" {
		t.Error("the catalog was changed through a copy")
	}
}

// A layout says which case it is (owner, 2026-12-18): the model is kept in
// enclosure.toml, and a layout that isn't that case's bays can't claim it.
func TestEnclosureModelField(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	m, _ := EnclosureModelByID("jonsbo-n5")
	e := m.Enclosure
	if e.Model != "jonsbo-n5" {
		t.Fatalf("the N5's layout says it is %q", e.Model)
	}
	e.Groups[0].Slots[2] = EnclosureSlot{Label: "Third from the left", Disk: "/dev/disk/by-id/wwn-0x5000dec0de000013"} // labels and disks are the admin's
	if err := s.SaveEnclosure(e); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Enclosure()
	if err != nil || !ok || got.Model != "jonsbo-n5" || got.Groups[0].Slots[2].Label != "Third from the left" {
		t.Fatalf("read back: %+v %v %v", got, ok, err)
	}
	// a layout of one's own writes no model line
	if err := s.SaveEnclosure(testEnclosure()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir, "enclosure.toml")); strings.Contains(string(b), "model") {
		t.Errorf("a layout of one's own has a model line:\n%s", b)
	}
	for name, c := range map[string]struct {
		change func(*Enclosure)
		says   string
	}{
		"an unknown case": {func(e *Enclosure) { e.Model = "jonsbo-n99" }, "not a known case"},
		"a bay more":      {func(e *Enclosure) { e.Groups[1].Slots = append(e.Groups[1].Slots, EnclosureSlot{Label: "Bay 13"}) }, "doesn't have the bays of the Jonsbo N5"},
		"a group fewer":   {func(e *Enclosure) { e.Groups = e.Groups[:2] }, "Backplane of 8: 8, Backplane of 4: 4, 2.5-inch: 4"},
	} {
		e := m.Enclosure
		e.Groups = append([]EnclosureGroup{}, e.Groups...)
		c.change(&e)
		if err := e.Check(); !errors.Is(err, ErrEnclosure) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A case's drawing (owner, 2026-12-18): every bay it shows is inside the
// case, on no part and no other bay, and a group has a rectangle for each
// of its bays or for none (a group the view doesn't show).
func TestEnclosureDrawings(t *testing.T) {
	overlap := func(a, b DrawingRect) bool {
		return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
	}
	drawn := 0
	for _, m := range EnclosureModels() {
		d := m.Drawing
		if d == nil {
			continue
		}
		drawn++
		if (d.View != "front" && d.View != "top") || d.Width <= 0 || d.Height <= 0 || len(d.Bays) != len(m.Enclosure.Groups) {
			t.Fatalf("%s: view %q, %g×%g, bays for %d of %d groups", m.ID, d.View, d.Width, d.Height, len(d.Bays), len(m.Enclosure.Groups))
		}
		var all []DrawingRect
		for _, p := range d.Parts {
			if p.Kind != "vent" && p.Kind != "controls" && p.Kind != "panel" && p.Kind != "rail" {
				t.Errorf("%s: a part of kind %q", m.ID, p.Kind)
			}
			all = append(all, p.DrawingRect)
		}
		shown := 0
		for gi, g := range d.Bays {
			if len(g) != 0 && len(g) != len(m.Enclosure.Groups[gi].Slots) {
				t.Errorf("%s: %d rectangles for the %d bays of %s", m.ID, len(g), len(m.Enclosure.Groups[gi].Slots), m.Enclosure.Groups[gi].Label)
			}
			shown += len(g)
			all = append(all, g...)
		}
		if shown == 0 {
			t.Errorf("%s: the drawing shows no bay", m.ID)
		}
		for i, r := range all {
			if r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > d.Width || r.Y+r.H > d.Height {
				t.Errorf("%s: %+v is outside the %g×%g case", m.ID, r, d.Width, d.Height)
			}
			for _, o := range all[:i] {
				if overlap(r, o) {
					t.Errorf("%s: %+v is on %+v", m.ID, r, o)
				}
			}
		}
	}
	// every case is drawn but the DXP480T Plus, whose M.2 slots are all
	// inside: it is a grid
	if drawn != len(EnclosureModels())-1 {
		t.Fatalf("%d of %d cases have a drawing", drawn, len(EnclosureModels()))
	}
	if m, _ := EnclosureModelByID("ugreen-dxp480t-plus"); m.Drawing != nil || len(m.Enclosure.Groups) != 1 || m.Enclosure.Groups[0].Slots[3].Label != "M.2 4" {
		t.Errorf("ugreen-dxp480t-plus: %+v", m)
	}
	// the others, from their manuals: the N1 from above, every bay shown;
	// the N2, N3 and N6 a row of standing drives; the N4 two columns of
	// flat ones, the 2.5-inch drives under the right column
	shape := func(id, view string, counts ...int) [][]DrawingRect {
		m, _ := EnclosureModelByID(id)
		if m.Drawing.View != view || len(m.Drawing.Bays) != len(counts) {
			t.Fatalf("%s: view %q, %d groups", id, m.Drawing.View, len(m.Drawing.Bays))
		}
		for i, n := range counts {
			if len(m.Drawing.Bays[i]) != n {
				t.Errorf("%s: group %d shows %d bays, want %d", id, i, len(m.Drawing.Bays[i]), n)
			}
		}
		return m.Drawing.Bays
	}
	shape("jonsbo-n1", "top", 5, 1)
	shape("jonsbo-n2", "front", 5, 0)
	shape("jonsbo-n3", "front", 8, 0)
	shape("jonsbo-n6", "front", 9)
	for _, id := range []string{"jonsbo-n1", "jonsbo-n2", "jonsbo-n3", "jonsbo-n6"} {
		m, _ := EnclosureModelByID(id)
		for i, r := range m.Drawing.Bays[0] {
			if r.H <= r.W || (i > 0 && r.X <= m.Drawing.Bays[0][i-1].X) {
				t.Errorf("%s: bay %d isn't a standing drive right of the last: %+v", id, i+1, r)
			}
		}
	}
	n4 := shape("jonsbo-n4", "front", 4, 2, 2)
	for _, g := range n4 {
		for i, r := range g {
			if r.W <= r.H || (i > 0 && r.Y <= g[i-1].Y) {
				t.Errorf("jonsbo-n4: %+v isn't a flat drive under the last", r)
			}
		}
	}
	if n4[1][0].X <= n4[0][0].X || n4[2][0].Y <= n4[1][1].Y || n4[2][0].X != n4[1][0].X {
		t.Errorf("jonsbo-n4: the columns: %+v", n4)
	}
	// the UGREEN cases (owner, 2026-12-19): a DXP or iDX from the front,
	// its trays standing in a row numbered from the left, the M.2 slots
	// inside; a DH from above, its drives standing in a row of slots
	for id, n := range map[string]int{"ugreen-dxp2800": 2, "ugreen-dxp2800-gt": 2, "ugreen-dxp4800-plus": 4, "ugreen-dxp4800-pro": 4, "ugreen-dxp4800-gt": 4,
		"ugreen-dxp6800-ultra": 6, "ugreen-dxp8800-plus": 8, "ugreen-dxp8800-ultra": 8, "ugreen-idx6011": 6, "ugreen-idx6011-pro": 6} {
		b := shape(id, "front", n, 0)
		m, _ := EnclosureModelByID(id)
		if m.Enclosure.Groups[0].Slots[n-1].Label != fmt.Sprintf("Bay %d", n) || m.Enclosure.Groups[1].Slots[1].Label != "M.2 2" || m.Note == "" {
			t.Errorf("%s: %+v", id, m.Enclosure.Groups)
		}
		for i, r := range b[0] {
			if r.H <= r.W || (i > 0 && (r.X <= b[0][i-1].X || r.Y != b[0][i-1].Y)) {
				t.Errorf("%s: bay %d isn't a standing drive right of the last: %+v", id, i+1, r)
			}
		}
	}
	for id, n := range map[string]int{"ugreen-dh2300": 2, "ugreen-dh4300-plus": 4} {
		b := shape(id, "top", n)
		for i, r := range b[0] {
			if r.H <= r.W || (i > 0 && r.X <= b[0][i-1].X) {
				t.Errorf("%s: slot %d: %+v", id, i+1, r)
			}
		}
	}
	// cases to build a NAS in and 19-inch chassis (owner, 2027-01-01): the
	// drives standing behind the front (from above) or lying flat in
	// columns (from the front)
	for _, b := range append(shape("fractal-node-804", "top", 4, 4, 0, 0)[:2], shape("fractal-node-304", "top", 6)[0]) {
		for i, r := range b {
			if r.H <= r.W || (i > 0 && r.X <= b[i-1].X) {
				t.Errorf("fractal: bay %d: %+v", i+1, r)
			}
		}
	}
	n804 := shape("fractal-node-804", "top", 4, 4, 0, 0)
	if n804[0][0].Y <= n804[1][0].Y {
		t.Errorf("fractal-node-804: the front cage isn't nearer the front: %+v", n804)
	}
	cs381 := shape("silverstone-cs381", "front", 4, 4, 0)
	if cs381[1][0].X <= cs381[0][0].X {
		t.Errorf("silverstone-cs381: the right cage isn't on the right: %+v", cs381)
	}
	for _, b := range [][]DrawingRect{cs381[0], cs381[1], shape("silverstone-cs380", "front", 8)[0], shape("silverstone-cs382", "front", 8)[0], shape("silverstone-ds380", "front", 8, 0)[0]} {
		for i, r := range b {
			if r.W <= r.H || (i > 0 && (r.Y <= b[i-1].Y || r.X != b[i-1].X)) {
				t.Errorf("silverstone: tray %d isn't a flat drive under the last: %+v", i+1, r)
			}
		}
	}
	for id, c := range map[string]struct {
		u, columns int
		counts     []int
	}{"dell-r620-10": {1, 5, []int{10}}, "dell-r720-8": {2, 4, []int{8}}, "dell-r720-16": {2, 16, []int{16}}, "dell-r720xd-12": {2, 4, []int{12, 0}}, "dell-r720xd-24": {2, 24, []int{24, 0}},
		"dell-r730xd-12": {2, 4, []int{12, 0}}, "dell-r730xd-24": {2, 24, []int{24, 0}}, "dell-r740xd-12": {2, 4, []int{12, 0, 0}}, "dell-r740xd-24": {2, 24, []int{24, 0, 0}},
		"inter-tech-4u-4424": {4, 4, []int{24, 0}}, "netapp-ds4246": {4, 4, []int{24}}, "silverstone-rm43-320": {4, 4, []int{20, 0}},
		"supermicro-sc216": {2, 24, []int{24}}, "supermicro-sc826": {2, 4, []int{12}}, "supermicro-sc846": {4, 4, []int{24}}, "supermicro-sc847": {4, 4, []int{24, 0}}} {
		b := shape(id, "front", c.counts...)[0]
		m, _ := EnclosureModelByID(id)
		if m.Drawing.Height != mm(float64(c.u)*44.45) || m.Enclosure.Groups[0].Columns != c.columns || m.Note == "" {
			t.Errorf("%s: %g mm high, %d columns, note %q", id, m.Drawing.Height, m.Enclosure.Groups[0].Columns, m.Note)
		}
		for i, r := range b {
			if (r.H > r.W) != (c.columns >= 16) || (i%c.columns > 0 && (r.X <= b[i-1].X || r.Y != b[i-1].Y)) || (i >= c.columns && r.Y <= b[i-c.columns].Y) {
				t.Errorf("%s: bay %d isn't in its place from the left, top row first: %+v", id, i+1, r)
			}
		}
	}
	// the R620 with 8 bays: three over the last three of a row of five
	r620 := shape("dell-r620-8", "front", 8)[0]
	for i, r := range r620 {
		if r.W <= r.H || (i != 0 && i != 3 && (r.X <= r620[i-1].X || r.Y != r620[i-1].Y)) || (i < 3 && (r.X != r620[i+5].X || r.Y >= r620[i+5].Y)) {
			t.Errorf("dell-r620-8: bay %d: %+v", i+1, r)
		}
	}
	// NetApp's numbers are the shelf's, from 0; an SC847 goes on at the back
	if m, _ := EnclosureModelByID("netapp-ds4246"); m.Enclosure.Groups[0].Slots[0].Label != "Bay 0" || m.Enclosure.Groups[0].Slots[23].Label != "Bay 23" {
		t.Errorf("netapp-ds4246's labels: %+v", m.Enclosure.Groups[0].Slots)
	}
	if m, _ := EnclosureModelByID("supermicro-sc847"); m.Enclosure.Groups[1].Slots[0].Label != "Bay 25" || m.Enclosure.Groups[1].Slots[11].Label != "Bay 36" {
		t.Errorf("supermicro-sc847's back: %+v", m.Enclosure.Groups[1].Slots)
	}
	// the N5, from Jonsbo's manual: eight drives standing on the right,
	// numbered from the left; four lying flat in the cage on the left,
	// numbered from the top; the 2.5-inch mounts are inside
	n5, _ := EnclosureModelByID("jonsbo-n5")
	b := n5.Drawing.Bays
	if len(b[0]) != 8 || len(b[1]) != 4 || len(b[2]) != 0 || n5.Note == "" {
		t.Fatalf("jonsbo-n5's drawing: %+v, note %q", b, n5.Note)
	}
	for i, r := range b[0] {
		if r.H <= r.W || (i > 0 && r.X <= b[0][i-1].X) || r.X <= b[1][0].X+b[1][0].W {
			t.Errorf("standing bay %d: %+v", i+1, r)
		}
	}
	for i, r := range b[1] {
		if r.W <= r.H || (i > 0 && r.Y <= b[1][i-1].Y) {
			t.Errorf("cage bay %d: %+v", i+9, r)
		}
	}
}
