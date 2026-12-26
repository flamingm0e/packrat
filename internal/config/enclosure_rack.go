package config

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"
)

// A 10-inch rack you build (owner, 2026-12-19; design:
// canvas/enclosure-rack): its height in U, then the modules that fill it
// from the top. Packrat lays out the rack's bays and draws it from the
// front, each disk in its real bay, from the modules in rackModules. The
// saved layout keeps the rack beside its groups: one group per module with
// bays, in order, holding the disks.

// EnclosureRack is a rack: Units high, its Modules from the top. Units
// they don't fill are free, at the bottom.
type EnclosureRack struct {
	Units   int          `toml:"units" json:"units"`
	Modules []RackModule `toml:"module" json:"modules"`
}

// RackModule is one module of a rack. Kind is an id of RackModules. Text
// is what a blank plate says; Mirror swaps the sides of a module that comes
// both ways; Bays is how many bays a module printed in several sizes has;
// Units and Groups are a custom module's height and bays.
type RackModule struct {
	Kind   string         `toml:"kind" json:"kind"`
	Text   string         `toml:"text,omitempty" json:"text,omitempty"`
	Mirror bool           `toml:"mirror,omitempty" json:"mirror,omitempty"`
	Bays   int            `toml:"bays,omitempty" json:"bays,omitempty"`
	Units  int            `toml:"units,omitempty" json:"units,omitempty"`
	Groups []RackBayGroup `toml:"group,omitempty" json:"groups,omitempty"`
}

// RackBayGroup is a group of a custom module's bays: Bays of one Size
// ("2.5" or "3.5"), lying flat or Standing on edge, in Rows.
type RackBayGroup struct {
	Bays     int    `toml:"bays" json:"bays"`
	Size     string `toml:"size" json:"size"`
	Standing bool   `toml:"standing,omitempty" json:"standing,omitempty"`
	Rows     int    `toml:"rows" json:"rows"`
}

// RackModuleKind is a module the builder offers (GET
// /api/v1/enclosure/models, rack_modules).
type RackModuleKind struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Units int    `json:"units"`
	// Bays is how many bays it has (0 for a plate or a shelf); BayCounts,
	// when there is a choice, the sizes it is printed in.
	Bays      int   `json:"bays"`
	BayCounts []int `json:"bay_counts,omitempty"`
	// Mirror: it comes both ways round. Text: a plate that can say
	// something. Custom: its height and bays are the admin's.
	Mirror bool `json:"mirror,omitempty"`
	Text   bool `json:"text,omitempty"`
	Custom bool `json:"custom,omitempty"`
}

const (
	// RackPanel is a 10-inch rack's panel, in millimeters; RackU one unit.
	RackPanel = 254.0
	RackU     = 44.45

	rackRail   = 14.0 // each side rail
	rackHandle = 18.0 // the handles above the top unit
	rackFoot   = 4.0

	maxRackUnits       = 12
	maxRackText        = 24
	maxCustomUnits     = 4
	maxCustomGroups    = 4
	maxCustomBays      = 24
	maxCustomGroupRows = 4
)

// rackBay is a bay on a module's face: x, y, w, h in millimeters, and its
// drive size.
type rackBay struct {
	x, y, w, h float64
	size       string
}

// rackPart is a part of a module's face.
type rackPart struct {
	kind       string
	x, y, w, h float64
}

type rackModule struct {
	kind  RackModuleKind
	parts []rackPart
	bays  []rackBay
}

// rackRow is n bays side by side, the first at x, pitch apart.
func rackRow(n int, x, y, w, h, pitch float64, size string) []rackBay {
	out := make([]rackBay, 0, n)
	for i := range n {
		out = append(out, rackBay{x + float64(i)*pitch, y, w, h, size})
	}
	return out
}

// rackGrid is cols × rows bays, left to right then top to bottom.
func rackGrid(cols, rows int, x, y, w, h, px, py float64, size string) []rackBay {
	out := make([]rackBay, 0, cols*rows)
	for i := range cols * rows {
		out = append(out, rackBay{x + float64(i%cols)*px, y + float64(i/cols)*py, w, h, size})
	}
	return out
}

// rackModules is the catalog: the owner's build (the KWS Rack v2 with the
// 1U 4 × 2.5-inch hot-swap and the 2U Mini-ITX shelf) and the hot-swap
// modules that fit it, each from its maker's photos (Nautilus Forge, on
// MakerWorld). Faces are 254 mm wide; positions inside are from photos,
// not measured.
func rackModules() []rackModule {
	ten := func(n int) []rackBay {
		w := float64(n-1)*21 + 15
		return rackRow(n, RackPanel/2-w/2, 8, 15, 72.9, 21, "2.5")
	}
	return []rackModule{
		{RackModuleKind{ID: "ssd4", Name: "4 × 2.5-inch hot-swap", Units: 1, Bays: 4},
			[]rackPart{{"vent", 6, 4, 20, 36.45}, {"vent", 120, 4, 14, 36.45}, {"vent", 228, 4, 20, 36.45}},
			rackGrid(2, 2, 29, 4, 88, 17.2, 108, 19.2, "2.5")},
		{RackModuleKind{ID: "combo1", Name: "2 × 2.5 + 1 × 3.5-inch hot-swap", Units: 1, Bays: 3, Mirror: true},
			[]rackPart{{"vent", 6, 4, 10, 36.45}},
			append(rackGrid(1, 2, 20, 4, 96, 17.2, 0, 19.2, "2.5"), rackBay{126, 6, 122, 32.45, "3.5"})},
		{RackModuleKind{ID: "ssd10", Name: "10 × 2.5-inch hot-swap", Units: 2, Bays: 10, BayCounts: []int{10, 9, 6}},
			[]rackPart{{"vent", 6, 6, 14, 76.9}, {"vent", 234, 6, 14, 76.9}},
			ten(10)},
		{RackModuleKind{ID: "combo2", Name: "5 × 2.5 + 3 × 3.5-inch hot-swap", Units: 2, Bays: 8, Mirror: true},
			[]rackPart{{"vent", 6, 6, 10, 76.9}},
			append(rackRow(5, 20, 8, 15, 72.9, 19.5, "2.5"), rackGrid(1, 3, 120, 5, 122, 24.5, 0, 27, "3.5")...)},
		{RackModuleKind{ID: "psu", Name: "ATX power supply + 2 × 2.5-inch", Units: 2, Bays: 2, Mirror: true},
			[]rackPart{{"psu", 12, 1.5, 150, 86}},
			rackRow(2, 186, 8, 15, 72.9, 24, "2.5")},
		{RackModuleKind{ID: "hdd8", Name: "8 × 3.5-inch hot-swap", Units: 3, Bays: 8},
			[]rackPart{{"vent", 6, 6, 10, 121.35}, {"vent", 238, 6, 10, 121.35}},
			rackGrid(2, 4, 20, 6, 104, 27.5, 110, 30.6, "3.5")},
		{RackModuleKind{ID: "itx", Name: "Mini-ITX shelf", Units: 2},
			[]rackPart{{"vent", 12, 5, 230, 78.9}, {"fan", 108, 25.45, 38, 38}}, nil},
		{RackModuleKind{ID: "vent", Name: "Vented blank", Units: 1},
			[]rackPart{{"vent", 12, 5, 230, 34.45}}, nil},
		{RackModuleKind{ID: "plate", Name: "Blank plate", Units: 1, Text: true},
			[]rackPart{{"panel", 12, 5, 230, 34.45}}, nil},
		{RackModuleKind{ID: "custom", Name: "Custom module", Units: 1, Custom: true}, nil, nil},
	}
}

// RackModules is the builder's catalog of modules.
func RackModules() []RackModuleKind {
	var out []RackModuleKind
	for _, m := range rackModules() {
		out = append(out, m.kind)
	}
	return out
}

func rackModuleByID(id string) (rackModule, bool) {
	for _, m := range rackModules() {
		if m.kind.ID == id {
			return m, true
		}
	}
	return rackModule{}, false
}

// units is how many U a module takes.
func (m RackModule) units() int {
	if m.Kind == "custom" {
		return m.Units
	}
	k, _ := rackModuleByID(m.Kind)
	return k.kind.Units
}

// Check refuses a rack that can't be built: modules that don't fit its
// height, an unknown module, and a choice a module doesn't have.
func (r EnclosureRack) Check() error {
	if r.Units < 1 || r.Units > maxRackUnits {
		return enclosureErr("a rack is 1 to %dU high, not %dU", maxRackUnits, r.Units)
	}
	if len(r.Modules) == 0 {
		return enclosureErr("a rack needs at least one module")
	}
	used := 0
	for i, m := range r.Modules {
		k, ok := rackModuleByID(m.Kind)
		where := fmt.Sprintf("module %d", i+1)
		if !ok {
			return enclosureErr("%s: %q isn't a rack module (pkr enclosure rack modules lists them)", where, m.Kind)
		}
		where = fmt.Sprintf("module %d (%s)", i+1, k.kind.Name)
		switch {
		case m.Text != "" && !k.kind.Text:
			return enclosureErr("%s: only a blank plate has text", where)
		case utf8.RuneCountInString(m.Text) > maxRackText || !printable(m.Text):
			return enclosureErr("%s: the text must be up to %d characters", where, maxRackText)
		case m.Mirror && !k.kind.Mirror:
			return enclosureErr("%s comes one way round only: it can't be mirrored", where)
		case m.Bays != 0 && !contains(k.kind.BayCounts, m.Bays):
			if len(k.kind.BayCounts) == 0 {
				return enclosureErr("%s has %d bays: leave bays out", where, k.kind.Bays)
			}
			return enclosureErr("%s comes with %s bays, not %d", where, joinInts(k.kind.BayCounts), m.Bays)
		case !k.kind.Custom && (m.Units != 0 || len(m.Groups) > 0):
			return enclosureErr("%s: only a custom module has its own height and groups of bays", where)
		}
		if k.kind.Custom {
			if err := m.checkCustom(where); err != nil {
				return err
			}
		}
		used += m.units()
	}
	if used > r.Units {
		return enclosureErr("the modules take %dU, more than the rack's %dU", used, r.Units)
	}
	return nil
}

func (m RackModule) checkCustom(where string) error {
	if m.Units < 1 || m.Units > maxCustomUnits {
		return enclosureErr("%s is 1U to %dU high, not %dU", where, maxCustomUnits, m.Units)
	}
	if n := len(m.Groups); n < 1 || n > maxCustomGroups {
		return enclosureErr("%s has 1 to %d groups of bays, not %d", where, maxCustomGroups, n)
	}
	total := 0
	for j, g := range m.Groups {
		gw := fmt.Sprintf("%s, group %d", where, j+1)
		switch {
		case g.Bays < 1:
			return enclosureErr("%s needs at least one bay", gw)
		case g.Size != "2.5" && g.Size != "3.5":
			return enclosureErr("%s: size is 2.5 or 3.5, not %q", gw, g.Size)
		case g.Rows < 1 || g.Rows > maxCustomGroupRows:
			return enclosureErr("%s is in 1 to %d rows, not %d", gw, maxCustomGroupRows, g.Rows)
		case g.Rows > g.Bays:
			return enclosureErr("%s has more rows (%d) than bays (%d)", gw, g.Rows, g.Bays)
		}
		total += g.Bays
	}
	if total > maxCustomBays {
		return enclosureErr("%s has %d bays: a custom module has up to %d", where, total, maxCustomBays)
	}
	return nil
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func joinInts(xs []int) string {
	s := make([]string, len(xs))
	for i, x := range xs {
		s[i] = fmt.Sprint(x)
	}
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " or " + s[len(s)-1]
}

// face is a module's parts and bays as built: a custom module's bays laid
// out, a module printed in several sizes with its bays, a mirrored one
// with its sides swapped.
func (m RackModule) face() (RackModuleKind, []rackPart, []rackBay) {
	k, _ := rackModuleByID(m.Kind)
	parts, bays := append([]rackPart(nil), k.parts...), append([]rackBay(nil), k.bays...)
	switch {
	case k.kind.Custom:
		bays = m.customBays()
		if len(bays) == 0 {
			parts = []rackPart{{"vent", 12, 5, 230, float64(m.Units)*RackU - 10}}
		}
	case m.Kind == "ssd10" && m.Bays > 0:
		w := float64(m.Bays-1)*21 + 15
		bays = rackRow(m.Bays, RackPanel/2-w/2, 8, 15, 72.9, 21, "2.5")
	}
	if m.Mirror {
		for i := range parts {
			parts[i].x = RackPanel - parts[i].x - parts[i].w
		}
		for i := range bays {
			bays[i].x = RackPanel - bays[i].x - bays[i].w
		}
	}
	// Packrat's numbering: left to right, then top to bottom.
	sort.SliceStable(bays, func(i, j int) bool {
		if math.Abs(bays[i].y-bays[j].y) > 0.5 {
			return bays[i].y < bays[j].y
		}
		return bays[i].x < bays[j].x
	})
	return k.kind, parts, bays
}

// customBays lays out a custom module: its groups side by side across the
// panel, each given room for its bays at a real caddy's size, its bays
// spread evenly in its share and no bigger than a caddy.
func (m RackModule) customBays() []rackBay {
	type dims struct {
		g          RackBayGroup
		cols, rows int
		w0, h0     float64
	}
	face := map[string][2]float64{"2.5": {88, 17.2}, "3.5": {104, 27.5}}
	var ds []dims
	nat := 0.0
	for _, g := range m.Groups {
		f := face[g.Size]
		w0, h0 := f[0], f[1]
		if g.Standing {
			w0, h0 = h0, w0
		}
		rows := max(1, g.Rows)
		cols := (g.Bays + rows - 1) / rows
		ds = append(ds, dims{g, cols, rows, w0, h0})
		nat += float64(cols) * w0
	}
	if nat == 0 {
		return nil
	}
	avail := 230 - 6*float64(len(ds)-1)
	h := float64(m.Units) * RackU
	x := 12.0
	var out []rackBay
	for _, d := range ds {
		gw := avail * float64(d.cols) * d.w0 / nat
		cw, ch := gw/float64(d.cols), (h-8)/float64(d.rows)
		bw, bh := math.Min(d.w0, cw-2), math.Min(d.h0, ch-2)
		for i := range d.g.Bays {
			c, r := i%d.cols, i/d.cols
			out = append(out, rackBay{x + float64(c)*cw + (cw-bw)/2, 4 + float64(r)*ch + (ch-bh)/2, bw, bh, d.g.Size})
		}
		x += gw + 6
	}
	return out
}

// mm rounds to a tenth of a millimeter.
func mm(v float64) float64 { return math.Round(v*10) / 10 }

func rect(x, y, w, h float64) DrawingRect {
	return DrawingRect{X: mm(x), Y: mm(y), W: mm(w), H: mm(h)}
}

// Layout is the rack's bays, as the groups of a layout with every bay
// empty (one per module with bays, from the top: "U3 · 4 × 2.5-inch
// hot-swap"; 3.5-inch bays are Bay 1…, 2.5-inch ones SSD 1…, left to
// right and top to bottom in each module), and its drawing from the front.
// The rack must Check.
func (r EnclosureRack) Layout() ([]EnclosureGroup, *EnclosureDrawing) {
	height := rackHandle + float64(r.Units)*RackU + rackFoot
	d := &EnclosureDrawing{View: "front", Width: mm(rackRail*2 + RackPanel), Height: mm(height)}
	railH := float64(r.Units) * RackU
	d.Parts = append(d.Parts,
		DrawingPart{Kind: "handle", DrawingRect: rect(24, 0, 70, rackHandle)},
		DrawingPart{Kind: "handle", DrawingRect: rect(rackRail*2+RackPanel-24-70, 0, 70, rackHandle)},
		DrawingPart{Kind: "rail", DrawingRect: rect(0, rackHandle, rackRail, railH)},
		DrawingPart{Kind: "rail", DrawingRect: rect(rackRail+RackPanel, rackHandle, rackRail, railH)})
	for u := range r.Units {
		d.Parts = append(d.Parts, DrawingPart{Kind: "unit", Text: fmt.Sprintf("U%d", r.Units-u), DrawingRect: rect(0, rackHandle+float64(u)*RackU, rackRail, RackU)})
	}
	// empty, not nil, when no module has bays (#384): the layout is still
	// drawn, and saving it says why it can't be
	groups := []EnclosureGroup{}
	d.Bays = [][]DrawingRect{}
	count := map[string]int{}
	top := r.Units
	y := rackHandle
	for _, m := range r.Modules {
		k, parts, bays := m.face()
		n := m.units()
		span := m.Span(top)
		top -= n
		h := float64(n) * RackU
		d.Parts = append(d.Parts, DrawingPart{Kind: "module", DrawingRect: rect(rackRail, y, RackPanel, h)})
		for _, p := range parts {
			dp := DrawingPart{Kind: p.kind, DrawingRect: rect(rackRail+p.x, y+p.y, p.w, p.h)}
			switch p.kind {
			case "panel":
				dp.Text = m.Text
			case "psu":
				dp.Text = "PSU"
			}
			d.Parts = append(d.Parts, dp)
		}
		if len(bays) > 0 {
			name := k.Name
			if m.Kind == "ssd10" && m.Bays > 0 {
				name = fmt.Sprintf("%d × 2.5-inch hot-swap", m.Bays)
			}
			g := EnclosureGroup{Label: span + " · " + name, Columns: min(len(bays), maxEnclosureCols)}
			var rects []DrawingRect
			// 3.5-inch bays are numbered before 2.5-inch ones in a module
			// with both, as across the rack.
			for _, size := range []string{"3.5", "2.5"} {
				for _, b := range bays {
					if b.size != size {
						continue
					}
					count[size]++
					label := fmt.Sprintf("SSD %d", count[size])
					if size == "3.5" {
						label = fmt.Sprintf("Bay %d", count[size])
					}
					g.Slots = append(g.Slots, EnclosureSlot{Label: label})
					rects = append(rects, rect(rackRail+b.x, y+b.y, b.w, b.h))
				}
			}
			groups = append(groups, g)
			d.Bays = append(d.Bays, rects)
		}
		y += h
	}
	for u := range top {
		d.Parts = append(d.Parts, DrawingPart{Kind: "free", Text: fmt.Sprintf("U%d free", top-u), DrawingRect: rect(rackRail+12, y+float64(u)*RackU+5, 230, RackU-10)})
	}
	return groups, d
}

// RackEnclosure is a rack as a layout to save: its groups with every bay
// empty, named "10-inch rack, 6U".
func RackEnclosure(r EnclosureRack) Enclosure {
	groups, _ := r.Layout()
	rc := r
	return Enclosure{Name: fmt.Sprintf("10-inch rack, %dU", r.Units), Rack: &rc, Groups: groups}
}

// BayCount is how many bays a module has as built.
func (m RackModule) BayCount() int {
	_, _, bays := m.face()
	return len(bays)
}

// Span is the U a module takes in its rack, given the U at its top:
// "U3", "U6–5".
func (m RackModule) Span(top int) string {
	if n := m.units(); n > 1 {
		return fmt.Sprintf("U%d–%d", top, top-n+1)
	}
	return fmt.Sprintf("U%d", top)
}

// UnitsTaken is how many U the module takes.
func (m RackModule) UnitsTaken() int { return m.units() }
