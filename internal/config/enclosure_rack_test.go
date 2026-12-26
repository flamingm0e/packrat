package config

import (
	"strings"
	"testing"
)

// ownerRack is the owner's build: the KWS Rack v2, 6U.
func ownerRack() EnclosureRack {
	return EnclosureRack{Units: 6, Modules: []RackModule{{Kind: "itx"}, {Kind: "vent"}, {Kind: "ssd4"}, {Kind: "ssd4"}, {Kind: "plate", Text: "NASSD"}}}
}

func TestRackLayoutOwner(t *testing.T) {
	r := ownerRack()
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	groups, d := r.Layout()
	if len(groups) != 2 || groups[0].Label != "U3 · 4 × 2.5-inch hot-swap" || groups[1].Label != "U2 · 4 × 2.5-inch hot-swap" {
		t.Fatalf("groups %+v", groups)
	}
	var labels []string
	for _, g := range groups {
		for _, s := range g.Slots {
			labels = append(labels, s.Label)
		}
	}
	if got := strings.Join(labels, ","); got != "SSD 1,SSD 2,SSD 3,SSD 4,SSD 5,SSD 6,SSD 7,SSD 8" {
		t.Errorf("labels %s", got)
	}
	// SSD 1 top left, SSD 2 top right, SSD 3 under SSD 1.
	b := d.Bays[0]
	if !(b[0].Y == b[1].Y && b[0].X < b[1].X && b[2].X == b[0].X && b[2].Y > b[0].Y) {
		t.Errorf("bays of the top module: %+v", b)
	}
	if d.View != "front" || d.Width != 282 || d.Height != 288.7 {
		t.Errorf("drawing %s %g×%g", d.View, d.Width, d.Height)
	}
	units, text := 0, ""
	for _, p := range d.Parts {
		switch p.Kind {
		case "unit":
			units++
		case "panel":
			text = p.Text
		}
	}
	if units != 6 || text != "NASSD" {
		t.Errorf("%d units on the rail, plate %q", units, text)
	}
}

// Every module, in a rack of its own, fits its face, its bays don't
// overlap, and it has the bays the catalog says.
func TestRackModulesFit(t *testing.T) {
	for _, k := range RackModules() {
		var variants []RackModule
		switch {
		case k.Custom:
			variants = []RackModule{
				{Kind: k.ID, Units: 2, Groups: []RackBayGroup{{Bays: 5, Size: "2.5", Standing: true, Rows: 1}, {Bays: 2, Size: "3.5", Rows: 2}}},
				{Kind: k.ID, Units: 1, Groups: []RackBayGroup{{Bays: 24, Size: "2.5", Standing: true, Rows: 1}}},
				{Kind: k.ID, Units: 4, Groups: []RackBayGroup{{Bays: 6, Size: "3.5", Rows: 4}, {Bays: 6, Size: "2.5", Rows: 3}, {Bays: 1, Size: "2.5", Rows: 1}, {Bays: 11, Size: "3.5", Standing: true, Rows: 1}}},
			}
		default:
			variants = []RackModule{{Kind: k.ID}}
			if k.Mirror {
				variants = append(variants, RackModule{Kind: k.ID, Mirror: true})
			}
			for _, n := range k.BayCounts {
				variants = append(variants, RackModule{Kind: k.ID, Bays: n})
			}
		}
		for _, m := range variants {
			r := EnclosureRack{Units: max(m.units(), 1), Modules: []RackModule{m}}
			if err := r.Check(); err != nil {
				t.Fatalf("%+v: %v", m, err)
			}
			groups, d := r.Layout()
			want := k.Bays
			if m.Bays > 0 {
				want = m.Bays
			}
			if k.Custom {
				want = 0
				for _, g := range m.Groups {
					want += g.Bays
				}
			}
			got := 0
			for _, g := range groups {
				got += len(g.Slots)
			}
			if got != want || len(d.Bays) != len(groups) {
				t.Errorf("%+v: %d bays, want %d", m, got, want)
			}
			top, bottom := rackHandle, rackHandle+float64(r.Units)*RackU
			var all []DrawingRect
			for _, g := range d.Bays {
				all = append(all, g...)
			}
			for i, b := range all {
				if b.W <= 0 || b.H <= 0 || b.X < rackRail || b.X+b.W > rackRail+RackPanel+0.05 || b.Y < top || b.Y+b.H > bottom+0.05 {
					t.Errorf("%+v: bay %+v is off the module's face", m, b)
				}
				for _, o := range all[:i] {
					if b.X < o.X+o.W && o.X < b.X+b.W && b.Y < o.Y+o.H && o.Y < b.Y+b.H {
						t.Errorf("%+v: bays %+v and %+v overlap", m, b, o)
					}
				}
			}
		}
	}
}

// Numbering runs across the rack: 3.5-inch bays Bay 1…, 2.5-inch ones SSD
// 1…, the top module first; a mirrored module numbers by where its bays
// end up.
func TestRackNumbering(t *testing.T) {
	r := EnclosureRack{Units: 6, Modules: []RackModule{{Kind: "hdd8"}, {Kind: "combo2", Mirror: true}, {Kind: "combo1"}}}
	groups, d := r.Layout()
	var got []string
	for _, g := range groups {
		var l []string
		for _, s := range g.Slots {
			l = append(l, s.Label)
		}
		got = append(got, g.Label+": "+strings.Join(l, " "))
	}
	want := []string{
		"U6–4 · 8 × 3.5-inch hot-swap: Bay 1 Bay 2 Bay 3 Bay 4 Bay 5 Bay 6 Bay 7 Bay 8",
		"U3–2 · 5 × 2.5 + 3 × 3.5-inch hot-swap: Bay 9 Bay 10 Bay 11 SSD 1 SSD 2 SSD 3 SSD 4 SSD 5",
		"U1 · 2 × 2.5 + 1 × 3.5-inch hot-swap: Bay 12 SSD 6 SSD 7",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Mirrored: the 3.5-inch bays are on the left, the 2.5-inch on the right.
	if b := d.Bays[1]; !(b[0].X < b[3].X) {
		t.Errorf("the mirrored combo: Bay 9 at %g, SSD 1 at %g", b[0].X, b[3].X)
	}
	if _, d := (EnclosureRack{Units: 2, Modules: []RackModule{{Kind: "ssd10", Bays: 6}}}).Layout(); len(d.Bays[0]) != 6 {
		t.Errorf("ssd10 of 6: %d bays", len(d.Bays[0]))
	}
	// Units the modules don't fill are free, at the bottom.
	_, d = EnclosureRack{Units: 3, Modules: []RackModule{{Kind: "ssd4"}}}.Layout()
	var free []string
	for _, p := range d.Parts {
		if p.Kind == "free" {
			free = append(free, p.Text)
		}
	}
	if strings.Join(free, ",") != "U2 free,U1 free" {
		t.Errorf("free %v", free)
	}
}

func TestRackCheck(t *testing.T) {
	bad := map[string]EnclosureRack{
		"no height":         {Units: 0, Modules: []RackModule{{Kind: "ssd4"}}},
		"too high":          {Units: 13, Modules: []RackModule{{Kind: "ssd4"}}},
		"no modules":        {Units: 2},
		"unknown":           {Units: 2, Modules: []RackModule{{Kind: "toaster"}}},
		"too many U":        {Units: 2, Modules: []RackModule{{Kind: "hdd8"}}},
		"text on bays":      {Units: 1, Modules: []RackModule{{Kind: "ssd4", Text: "x"}}},
		"long text":         {Units: 1, Modules: []RackModule{{Kind: "plate", Text: strings.Repeat("x", 25)}}},
		"text with newline": {Units: 1, Modules: []RackModule{{Kind: "plate", Text: "a\nb"}}},
		"mirror one-way":    {Units: 1, Modules: []RackModule{{Kind: "ssd4", Mirror: true}}},
		"bays not offered":  {Units: 2, Modules: []RackModule{{Kind: "ssd10", Bays: 7}}},
		"bays on fixed":     {Units: 1, Modules: []RackModule{{Kind: "ssd4", Bays: 4}}},
		"units on fixed":    {Units: 2, Modules: []RackModule{{Kind: "ssd4", Units: 2}}},
		"custom no height":  {Units: 2, Modules: []RackModule{{Kind: "custom", Groups: []RackBayGroup{{Bays: 1, Size: "2.5", Rows: 1}}}}},
		"custom no groups":  {Units: 2, Modules: []RackModule{{Kind: "custom", Units: 1}}},
		"custom size":       {Units: 2, Modules: []RackModule{{Kind: "custom", Units: 1, Groups: []RackBayGroup{{Bays: 1, Size: "5.25", Rows: 1}}}}},
		"custom rows":       {Units: 2, Modules: []RackModule{{Kind: "custom", Units: 1, Groups: []RackBayGroup{{Bays: 2, Size: "2.5", Rows: 3}}}}},
		"custom no bays":    {Units: 2, Modules: []RackModule{{Kind: "custom", Units: 1, Groups: []RackBayGroup{{Bays: 0, Size: "2.5", Rows: 1}}}}},
		"custom too many":   {Units: 4, Modules: []RackModule{{Kind: "custom", Units: 4, Groups: []RackBayGroup{{Bays: 13, Size: "2.5", Rows: 1}, {Bays: 12, Size: "2.5", Rows: 1}}}}},
		"custom too tall":   {Units: 6, Modules: []RackModule{{Kind: "custom", Units: 5, Groups: []RackBayGroup{{Bays: 1, Size: "2.5", Rows: 1}}}}},
	}
	for name, r := range bad {
		if err := r.Check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A saved rack keeps its groups to the rack's bays: labels and disks are
// the admin's, the number of bays isn't. It round-trips through
// enclosure.toml.
func TestRackEnclosure(t *testing.T) {
	e := RackEnclosure(ownerRack())
	if e.Name != "10-inch rack, 6U" || len(e.Groups) != 2 {
		t.Fatalf("%+v", e)
	}
	e.Groups[0].Slots[0].Disk = "/dev/disk/by-id/wwn-0x1"
	e.Groups[1].Slots[3].Label = "Docker"
	if err := e.Check(); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: t.TempDir()}
	if err := s.SaveEnclosure(e); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Enclosure()
	if err != nil || !ok || got.Rack == nil || got.Rack.Units != 6 || len(got.Rack.Modules) != 5 || got.Rack.Modules[4].Text != "NASSD" ||
		got.Groups[0].Slots[0].Disk != "/dev/disk/by-id/wwn-0x1" || got.Groups[1].Slots[3].Label != "Docker" {
		t.Fatalf("loaded %+v, %v, %v", got, ok, err)
	}

	short := RackEnclosure(ownerRack())
	short.Groups[1].Slots = short.Groups[1].Slots[:3]
	if err := short.Check(); err == nil || !strings.Contains(err.Error(), "rack's bays") {
		t.Errorf("a group short of the rack's bays: %v", err)
	}
	withModel := RackEnclosure(ownerRack())
	withModel.Model = "jonsbo-n5"
	if err := withModel.Check(); err == nil {
		t.Error("a rack with a model: accepted")
	}
	none := RackEnclosure(EnclosureRack{Units: 2, Modules: []RackModule{{Kind: "itx"}}})
	if err := none.Check(); err == nil {
		t.Error("a rack with no bays: accepted")
	}
}

// #384: a rack with no bays lays out as empty lists, drawn, never null.
func TestRackNoBays(t *testing.T) {
	r := EnclosureRack{Units: 1, Modules: []RackModule{{Kind: "vent"}}}
	groups, d := r.Layout()
	if groups == nil || len(groups) != 0 || d.Bays == nil || len(d.Parts) == 0 {
		t.Fatalf("groups %#v, bays %#v", groups, d.Bays)
	}
	e := RackEnclosure(r)
	if err := e.Check(); err == nil || !strings.Contains(err.Error(), "no bays") {
		t.Errorf("saving it: %v", err)
	}
}
