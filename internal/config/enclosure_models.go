package config

import (
	"fmt"
	"sort"
	"strings"
)

// EnclosureModel is a known NAS case (owner, 2026-12-17: "Can we bring in
// the Jonsbo NAS cases as options for enclosure?"): its bays as a layout
// to start from, every bay empty. Picking one saves its Enclosure; the
// admin then says which disk sits in each bay.
type EnclosureModel struct {
	ID    string `json:"id"`
	Maker string `json:"maker"`
	Name  string `json:"name"`
	// Note says what the drawing can't (which bays hot-swap).
	Note      string    `json:"note,omitempty"`
	Enclosure Enclosure `json:"enclosure"`
	// Drawing is the case as it looks (owner, 2026-12-18: "approved for
	// the N5", then "add the other Jonsbo cases"); nil for a case that is
	// drawn as a grid of bays.
	Drawing *EnclosureDrawing `json:"drawing,omitempty"`
}

// EnclosureDrawing is one view of a case, in millimeters from its top
// left corner: what the case shows there, and where each bay is. A layout
// whose Model is this case is drawn with it.
type EnclosureDrawing struct {
	// View is the side drawn: "front", or "top" for a case whose drives go
	// in from above (seen with its cover off; the case's Note says where
	// its front is).
	View   string  `json:"view"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	// Parts are what the view shows besides bays.
	Parts []DrawingPart `json:"parts"`
	// Bays holds, for each group of the case's Enclosure in order, one
	// rectangle per bay in order. A group that the view doesn't show (the
	// mounts inside the case) has none: its bays are listed beside the
	// drawing. A bay taller than wide holds a drive standing on edge.
	Bays [][]DrawingRect `json:"bays"`
}

// DrawingPart is a part of the case: Kind is "vent" (a mesh panel or a
// fan), "panel" (a plain plate) or "controls" (the power button and the
// ports), or "rail" (an ear of a 19-inch chassis); a 10-inch rack's
// drawing also has "handle", "rail", "unit" (a U of the
// rail, its number in Text), "module" (a module's face), "fan" (a round
// opening), "psu" (a power supply's face) and "free" (a free U).
type DrawingPart struct {
	Kind string `json:"kind"`
	// Text is what the part says, where it says something: a rack's plate,
	// a unit's number.
	Text string `json:"text,omitempty"`
	DrawingRect
}

// DrawingRect is a rectangle of a drawing, in millimeters (to a tenth:
// a rack unit is 44.45 mm).
type DrawingRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// bays is a case's bays in words: "Backplane of 8: 8, 2.5-inch: 4".
func (m EnclosureModel) bays() string {
	s := ""
	for i, g := range m.Enclosure.Groups {
		if i > 0 {
			s += ", "
		}
		s += fmt.Sprintf("%s: %d", g.Label, len(g.Slots))
	}
	return s
}

// modelGroup is one group of a case: its label, bays to a row, how many
// bays, and whether they are 2.5-inch ones (named SSD n, not Bay n).
type modelGroup struct {
	label   string
	columns int
	bays    int
	ssd     bool
}

// enclosureModel builds a case: 3.5-inch bays are numbered Bay 1… across
// its groups, 2.5-inch ones SSD 1…, and a group labeled "M.2" holds
// M.2 1….
func enclosureModel(id, maker, name, note string, groups ...modelGroup) EnclosureModel {
	m := EnclosureModel{ID: id, Maker: maker, Name: name, Note: note, Enclosure: Enclosure{Name: maker + " " + name, Model: id}}
	bay, ssd, m2 := 0, 0, 0
	for _, g := range groups {
		eg := EnclosureGroup{Label: g.label, Columns: g.columns, Slots: make([]EnclosureSlot, 0, g.bays)}
		for range g.bays {
			if g.label == "M.2" {
				m2++
				eg.Slots = append(eg.Slots, EnclosureSlot{Label: fmt.Sprintf("M.2 %d", m2)})
			} else if g.ssd {
				ssd++
				eg.Slots = append(eg.Slots, EnclosureSlot{Label: fmt.Sprintf("SSD %d", ssd)})
			} else {
				bay++
				eg.Slots = append(eg.Slots, EnclosureSlot{Label: fmt.Sprintf("Bay %d", bay)})
			}
		}
		m.Enclosure.Groups = append(m.Enclosure.Groups, eg)
	}
	return m
}

// jonsboN5Front is the N5 from the front, after Jonsbo's installation
// manual: the upper chamber behind a mesh panel, the strip with the power
// button and ports, and the twelve bays behind the front cover: a
// removable cage of four drives lying flat on the left, eight drives
// standing on edge on the right. The case is 355 mm wide and 350 mm high
// with its 6 mm stand. The manual numbers no bays: 1 to 8 run left to
// right on the standing drives, 9 to 12 top to bottom in the cage.
func jonsboN5Front() *EnclosureDrawing {
	d := &EnclosureDrawing{View: "front", Width: 355, Height: 344,
		Parts: []DrawingPart{{Kind: "vent", DrawingRect: DrawingRect{8, 8, 339, 148}}, {Kind: "controls", DrawingRect: DrawingRect{8, 162, 339, 26}}},
		Bays:  [][]DrawingRect{{}, {}, {}}}
	for i := range 8 {
		d.Bays[0] = append(d.Bays[0], DrawingRect{float64(115 + i*29), 194, 26, 139})
	}
	for i := range 4 {
		d.Bays[1] = append(d.Bays[1], DrawingRect{8, float64(194 + i*36), 99, 31})
	}
	return d
}

// row is n bays side by side: the first at x, each w wide and h high, pitch
// apart.
func row(n int, x, y, w, h, pitch float64) []DrawingRect {
	out := make([]DrawingRect, 0, n)
	for i := range n {
		out = append(out, DrawingRect{x + float64(i)*pitch, y, w, h})
	}
	return out
}

// stack is n bays one above another: the first at y, pitch apart.
func stack(n int, x, y, w, h, pitch float64) []DrawingRect {
	out := make([]DrawingRect, 0, n)
	for i := range n {
		out = append(out, DrawingRect{x, y + float64(i)*pitch, w, h})
	}
	return out
}

// The other Jonsbo cases (owner, 2026-12-18: "add the other Jonsbo
// cases"), each after its installation manual. No manual numbers the
// bays: the order here is Packrat's, left to right and top to bottom.

// jonsboN1Top is the N1 from above with its cover off, the front on the
// left: its drives go in from the top. Behind the front fan, five drives
// stand on edge in a row along the case; the 2.5-inch drive lies on the
// power supply's bracket at the back. 354 mm long, 170 mm wide.
func jonsboN1Top() *EnclosureDrawing {
	return &EnclosureDrawing{View: "top", Width: 354, Height: 170,
		Parts: []DrawingPart{{Kind: "vent", DrawingRect: DrawingRect{8, 15, 30, 140}}},
		Bays:  [][]DrawingRect{row(5, 48, 30, 26, 110, 30), {{232, 50, 100, 70}}}}
}

// jonsboN2Front is the N2 from the front: a plain plate, the strip with
// the ports and the power button, and five drives standing on edge behind
// the mesh cover. The 2.5-inch mount is inside. 222.5 mm wide, 224 high.
func jonsboN2Front() *EnclosureDrawing {
	return &EnclosureDrawing{View: "front", Width: 222, Height: 224,
		Parts: []DrawingPart{{Kind: "panel", DrawingRect: DrawingRect{8, 8, 206, 72}}, {Kind: "controls", DrawingRect: DrawingRect{8, 86, 206, 20}}},
		Bays:  [][]DrawingRect{row(5, 16, 112, 30, 104, 40), {}}}
}

// jonsboN3Front is the N3 from the front: the upper chamber's mesh, the
// strip, and eight drives standing on edge behind the mesh cover. The
// 2.5-inch mount is inside. 233 mm wide, 298 high.
func jonsboN3Front() *EnclosureDrawing {
	return &EnclosureDrawing{View: "front", Width: 233, Height: 298,
		Parts: []DrawingPart{{Kind: "vent", DrawingRect: DrawingRect{8, 8, 217, 120}}, {Kind: "controls", DrawingRect: DrawingRect{8, 134, 217, 22}}},
		Bays:  [][]DrawingRect{row(8, 9, 164, 24, 124, 27), {}}}
}

// jonsboN4Front is the N4 from the front: the wood plate with the power
// button and ports at its left end, and under it, behind the filter, two
// columns of drives lying flat: four on the left; on the right two, with
// the two 2.5-inch drives under them. The manual doesn't say which four
// bays the hot-swap backplane holds: the left column is taken for it.
// 286 mm wide, 228 high.
func jonsboN4Front() *EnclosureDrawing {
	return &EnclosureDrawing{View: "front", Width: 286, Height: 228,
		Parts: []DrawingPart{{Kind: "controls", DrawingRect: DrawingRect{8, 8, 30, 88}}, {Kind: "panel", DrawingRect: DrawingRect{44, 8, 234, 88}}},
		Bays:  [][]DrawingRect{stack(4, 8, 104, 130, 26, 30), stack(2, 148, 104, 130, 26, 30), stack(2, 148, 164, 90, 26, 30)}}
}

// jonsboN6Front is the N6 from the front: the upper chamber's mesh, the
// strip, and nine drive trays standing on edge behind the lower cover.
// 305 mm wide, 318 high with its 6 mm base.
func jonsboN6Front() *EnclosureDrawing {
	return &EnclosureDrawing{View: "front", Width: 305, Height: 312,
		Parts: []DrawingPart{{Kind: "vent", DrawingRect: DrawingRect{8, 8, 289, 140}}, {Kind: "controls", DrawingRect: DrawingRect{8, 154, 289, 22}}},
		Bays:  [][]DrawingRect{row(9, 10, 182, 26, 122, 32)}}
}

// The UGREEN NASync cases (owner, 2026-12-19: "add support for UGreen NAS
// enclosures"), after UGREEN's product photos and dimensions: no mock-up
// of their own. Their trays are numbered 01 to N, left to right, on the
// cases themselves, which is Packrat's numbering too. The M.2 slots are
// inside, listed beside the drawing.

// ugreenFront is a DXP or iDX case from the front: its 3.5-inch trays
// standing in a row above the strip with the power button, the drive LEDs
// and the ports. w and h are the front's width and height in mm; trays is
// the share of the width the trays take from the left (an iDX has a plain
// panel to their right).
func ugreenFront(n int, w, h, trays float64) *EnclosureDrawing {
	margin := w * 0.07
	area := (w - 2*margin) * trays
	pitch := area / float64(n)
	top, bottom := h*0.08, h*0.76
	d := &EnclosureDrawing{View: "front", Width: w, Height: h,
		Parts: []DrawingPart{{Kind: "controls", DrawingRect: DrawingRect{X: mm(margin), Y: mm(h * 0.81), W: mm(w - 2*margin), H: mm(h * 0.12)}}}}
	if trays < 1 {
		x := margin + area + pitch*0.3
		d.Parts = append(d.Parts, DrawingPart{Kind: "panel", DrawingRect: DrawingRect{X: mm(x), Y: mm(top), W: mm(w - margin - x), H: mm(bottom - top)}})
	}
	bays := make([]DrawingRect, 0, n)
	for i := range n {
		bays = append(bays, DrawingRect{X: mm(margin + float64(i)*pitch + pitch*0.06), Y: mm(top), W: mm(pitch * 0.88), H: mm(bottom - top)})
	}
	d.Bays = [][]DrawingRect{bays, {}}
	return d
}

// ugreenTop is a DH case from above with its magnetic lid off, the front
// at the bottom: its drives slide down into a row of slots across the
// case, standing on edge. w is the case's width, depth its depth.
func ugreenTop(n int, w, depth float64) *EnclosureDrawing {
	pitch := (w - 20) / float64(n)
	bays := make([]DrawingRect, 0, n)
	for i := range n {
		bays = append(bays, DrawingRect{X: mm(10 + float64(i)*pitch + pitch*0.1), Y: mm(depth * 0.12), W: mm(pitch * 0.8), H: mm(depth * 0.76)})
	}
	return &EnclosureDrawing{View: "top", Width: w, Height: depth, Parts: []DrawingPart{}, Bays: [][]DrawingRect{bays}}
}

// ugreenModels are the NASync and iDX cases.
func ugreenModels() []EnclosureModel {
	front := "The trays are numbered on the case, 01 to %d from the left; the M.2 slots are inside."
	dxp := func(id, name string, n int, w, h, trays float64) EnclosureModel {
		m := enclosureModel(id, "UGREEN", name, fmt.Sprintf(front, n),
			modelGroup{"3.5-inch bays", n, n, false}, modelGroup{"M.2", 2, 2, false})
		m.Drawing = ugreenFront(n, w, h, trays)
		return m
	}
	dh := func(id, name string, n int, w, depth float64) EnclosureModel {
		m := enclosureModel(id, "UGREEN", name, "Seen from above with the lid off: the front of the case is at the bottom. Each bay takes a 3.5-inch or a 2.5-inch drive.",
			modelGroup{"Bays", n, n, false})
		m.Drawing = ugreenTop(n, w, depth)
		return m
	}
	all := enclosureModel("ugreen-dxp480t-plus", "UGREEN", "NASync DXP480T Plus", "An all-flash NAS: its four M.2 slots are inside, so it is drawn as a grid.",
		modelGroup{"M.2", 4, 4, false})
	return []EnclosureModel{
		dh("ugreen-dh2300", "NASync DH2300", 2, 98, 151),
		dh("ugreen-dh4300-plus", "NASync DH4300 Plus", 4, 155, 155),
		dxp("ugreen-dxp2800", "NASync DXP2800", 2, 109.4, 178.4, 1),
		dxp("ugreen-dxp2800-gt", "NASync DXP2800 GT", 2, 109.4, 178.4, 1),
		dxp("ugreen-dxp4800-plus", "NASync DXP4800 Plus", 4, 178, 178, 1),
		dxp("ugreen-dxp4800-pro", "NASync DXP4800 Pro", 4, 178, 178, 1),
		dxp("ugreen-dxp4800-gt", "NASync DXP4800 GT", 4, 178, 178, 1),
		dxp("ugreen-dxp6800-ultra", "NASync DXP6800 Ultra", 6, 294, 189, 1),
		dxp("ugreen-dxp8800-plus", "NASync DXP8800 Plus", 8, 365.8, 188, 1),
		dxp("ugreen-dxp8800-ultra", "NASync DXP8800 Ultra", 8, 365, 189, 1),
		dxp("ugreen-idx6011", "iDX6011", 6, 348.8, 212, 0.72),
		dxp("ugreen-idx6011-pro", "iDX6011 Pro", 6, 348.8, 212, 0.72),
		all,
	}
}

// EnclosureModels is the catalog of known cases by maker, a fresh copy
// each call.
func EnclosureModels() []EnclosureModel {
	n5 := enclosureModel("jonsbo-n5", "Jonsbo", "N5", "The 2.5-inch mounts are inside the case, at its corners.",
		modelGroup{"Backplane of 8", 8, 8, false}, modelGroup{"Backplane of 4", 4, 4, false}, modelGroup{"2.5-inch", 4, 4, true})
	n5.Drawing = jonsboN5Front()
	n1 := enclosureModel("jonsbo-n1", "Jonsbo", "N1", "Seen from above with the cover off: the front of the case is on the left.",
		modelGroup{"3.5-inch bays", 5, 5, false}, modelGroup{"2.5-inch", 1, 1, true})
	n1.Drawing = jonsboN1Top()
	n2 := enclosureModel("jonsbo-n2", "Jonsbo", "N2", "The 2.5-inch mount is inside the case.",
		modelGroup{"3.5-inch bays", 5, 5, false}, modelGroup{"2.5-inch", 1, 1, true})
	n2.Drawing = jonsboN2Front()
	n3 := enclosureModel("jonsbo-n3", "Jonsbo", "N3", "The 2.5-inch mount is inside the case.",
		modelGroup{"3.5-inch bays", 8, 8, false}, modelGroup{"2.5-inch", 1, 1, true})
	n3.Drawing = jonsboN3Front()
	n4 := enclosureModel("jonsbo-n4", "Jonsbo", "N4", "Bays 1 to 4 are on the hot-swap backplane.",
		modelGroup{"Hot-swap bays", 4, 4, false}, modelGroup{"Bays", 2, 2, false}, modelGroup{"2.5-inch", 2, 2, true})
	n4.Drawing = jonsboN4Front()
	n6 := enclosureModel("jonsbo-n6", "Jonsbo", "N6", "Each bay takes a 3.5-inch or a 2.5-inch drive.",
		modelGroup{"Bays", 9, 9, false})
	n6.Drawing = jonsboN6Front()
	models := append([]EnclosureModel{n1, n2, n3, n4, n5, n6}, ugreenModels()...)
	models = append(append(models, diyModels()...), rackModels()...)
	// by maker, each maker's in the order above
	sort.SliceStable(models, func(i, j int) bool { return strings.ToLower(models[i].Maker) < strings.ToLower(models[j].Maker) })
	return models
}

// EnclosureModelByID finds a case in the catalog.
func EnclosureModelByID(id string) (EnclosureModel, bool) {
	for _, m := range EnclosureModels() {
		if m.ID == id {
			return m, true
		}
	}
	return EnclosureModel{}, false
}
