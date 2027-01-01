package config

import "fmt"

// Cases people build a NAS in, and 19-inch chassis and disk shelves
// (owner, 2027-01-01: "add some more enclosure designs", "DIY NAS and
// tower cases, 19-inch rack servers"), in the Jonsbo and UGREEN cases'
// manner, with no mock-ups of their own. Each arrangement is from the
// maker's manual or data sheet, or from photos of the case open; positions
// inside a front are proportions, not measured.

// grid is rows × columns of equal bays filling an area, gap apart, in
// order from the left, then down.
func grid(columns, rows int, area DrawingRect, gap float64) []DrawingRect {
	w := (area.W - gap*float64(columns-1)) / float64(columns)
	h := (area.H - gap*float64(rows-1)) / float64(rows)
	out := make([]DrawingRect, 0, columns*rows)
	for r := range rows {
		for c := range columns {
			out = append(out, DrawingRect{X: mm(area.X + float64(c)*(w+gap)), Y: mm(area.Y + float64(r)*(h+gap)), W: mm(w), H: mm(h)})
		}
	}
	return out
}

// diyModels are the Fractal Design and SilverStone cases.
func diyModels() []EnclosureModel {
	const above = "Seen from above with the cover off: the front of the case is at the bottom."

	// Node 304, 250 × 374 mm: three brackets side by side behind the front
	// fans, two drives hanging on edge from each.
	n304 := enclosureModel("fractal-node-304", "Fractal Design", "Node 304", above+" Each bracket holds two drives.",
		modelGroup{"3.5-inch bays", 6, 6, false})
	n304.Drawing = &EnclosureDrawing{View: "top", Width: 250, Height: 374,
		Parts: []DrawingPart{{Kind: "panel", DrawingRect: DrawingRect{14, 14, 222, 156}}, {Kind: "vent", DrawingRect: DrawingRect{14, 336, 222, 26}}},
		Bays:  [][]DrawingRect{row(6, 14, 180, 30, 146, 38.4)}}

	// Node 804, 344 × 389 mm: the motherboard's chamber on the left, and on
	// the right two cages of four, hanging from the top.
	n804 := enclosureModel("fractal-node-804", "Fractal Design", "Node 804", above+" The positions on the floor and the 2.5-inch ones behind the front panel aren't drawn.",
		modelGroup{"Front cage", 4, 4, false}, modelGroup{"Rear cage", 4, 4, false}, modelGroup{"On the floor", 2, 2, false}, modelGroup{"2.5-inch", 2, 2, true})
	n804.Drawing = &EnclosureDrawing{View: "top", Width: 344, Height: 389,
		Parts: []DrawingPart{{Kind: "panel", DrawingRect: DrawingRect{14, 14, 176, 361}}, {Kind: "vent", DrawingRect: DrawingRect{204, 14, 126, 90}}},
		Bays:  [][]DrawingRect{row(4, 204, 250, 28, 125, 32.6), row(4, 204, 114, 28, 125, 32.6), {}, {}}}

	// CS380, 215.3 × 426.5 mm: two 5.25-inch bays over eight trays lying
	// flat, the button and ports to their right.
	cs380 := enclosureModel("silverstone-cs380", "SilverStone", "CS380", "Drawn with the door open. Each bay takes a 3.5-inch or a 2.5-inch drive.",
		modelGroup{"Hot-swap bays", 1, 8, false})
	cs380.Drawing = &EnclosureDrawing{View: "front", Width: 215, Height: 426,
		Parts: []DrawingPart{{Kind: "panel", DrawingRect: DrawingRect{12, 14, 191, 44}}, {Kind: "panel", DrawingRect: DrawingRect{12, 64, 191, 44}},
			{Kind: "controls", DrawingRect: DrawingRect{177, 120, 26, 293}}},
		Bays: [][]DrawingRect{stack(8, 12, 120, 158, 33, 37.1)}}

	// CS381, 400 × 225 mm: the button and ports on the left, then two cages
	// of four trays lying flat.
	cs381 := enclosureModel("silverstone-cs381", "SilverStone", "CS381", "Drawn with the door open. Each hot-swap bay takes a 3.5-inch or a 2.5-inch drive; the 2.5-inch mounts are inside.",
		modelGroup{"Left cage", 1, 4, false}, modelGroup{"Right cage", 1, 4, false}, modelGroup{"2.5-inch", 4, 4, true})
	cs381.Drawing = &EnclosureDrawing{View: "front", Width: 400, Height: 225,
		Parts: []DrawingPart{{Kind: "controls", DrawingRect: DrawingRect{10, 20, 96, 182}}, {Kind: "panel", DrawingRect: DrawingRect{232, 20, 40, 182}}},
		Bays:  [][]DrawingRect{stack(4, 113, 20, 112, 41, 47), stack(4, 279, 20, 112, 41, 47), {}}}

	// CS382, 217 × 405 mm: eight trays lying flat under a slotted cover.
	// SilverStone says it holds up to 11 drives; where the other three go
	// wasn't confirmed, so only the trays are here.
	cs382 := enclosureModel("silverstone-cs382", "SilverStone", "CS382", "Drawn with the door open. Each bay takes a 3.5-inch or a 2.5-inch drive.",
		modelGroup{"Hot-swap bays", 1, 8, false})
	cs382.Drawing = &EnclosureDrawing{View: "front", Width: 217, Height: 405,
		Parts: []DrawingPart{{Kind: "controls", DrawingRect: DrawingRect{10, 14, 26, 374}}, {Kind: "vent", DrawingRect: DrawingRect{43, 14, 162, 34}}},
		Bays:  [][]DrawingRect{stack(8, 43, 55, 162, 37, 42.3)}}

	// DS380, 211 × 285 mm: eight trays lying flat, the button and ports to
	// their left.
	ds380 := enclosureModel("silverstone-ds380", "SilverStone", "DS380", "Drawn with the door open. Each hot-swap bay takes a 3.5-inch or a 2.5-inch drive; the 2.5-inch mounts are inside.",
		modelGroup{"Hot-swap bays", 1, 8, false}, modelGroup{"2.5-inch", 4, 4, true})
	ds380.Drawing = &EnclosureDrawing{View: "front", Width: 211, Height: 285,
		Parts: []DrawingPart{{Kind: "controls", DrawingRect: DrawingRect{10, 12, 26, 261}}},
		Bays:  [][]DrawingRect{stack(8, 43, 12, 156, 29, 33.1), {}}}

	return []EnclosureModel{n304, n804, cs380, cs381, cs382, ds380}
}

// rackFront is a 19-inch chassis from the front, 482.6 mm wide with its
// ears: rows × columns of bays between them, under a strip with the
// buttons when strip is over 0. hidden is how many of the chassis's groups
// the front doesn't show.
func rackFront(units, columns, rows int, strip float64, hidden int) *EnclosureDrawing {
	const width, ear = 482.6, 18.0
	h := mm(float64(units) * 44.45)
	d := &EnclosureDrawing{View: "front", Width: width, Height: h,
		Parts: []DrawingPart{{Kind: "rail", DrawingRect: DrawingRect{0, 0, ear, h}}, {Kind: "rail", DrawingRect: DrawingRect{width - ear, 0, ear, h}}}}
	area := DrawingRect{ear + 4, 4, width - 2*(ear+4), h - 8}
	if strip > 0 {
		d.Parts = append(d.Parts, DrawingPart{Kind: "vent", DrawingRect: DrawingRect{area.X, area.Y, area.W, strip}})
		area.Y += strip + 3
		area.H -= strip + 3
	}
	d.Bays = [][]DrawingRect{grid(columns, rows, area, 2)}
	for range hidden {
		d.Bays = append(d.Bays, []DrawingRect{})
	}
	return d
}

// The Dell R620 and R720, from the figures of their owner's manuals: their
// buttons, ports and LCD panel are on the front itself, not on its ears.

// r620Front8 is the R620 with 8 bays: three columns of two on the right,
// and two bays at the bottom left, under the buttons and the optical drive.
func r620Front8() *EnclosureDrawing {
	d := rackFront(1, 5, 2, 0, 0)
	b := d.Bays[0]
	const shift = 8 // the gap the information tag sits in
	w, left, right := b[0].W-shift/2, b[0].X, b[4].X+b[4].W
	at := func(col int, y float64) DrawingRect {
		x := left + float64(col)*(w+2)
		if col > 1 {
			x = right - float64(5-col)*(w+2) + 2
		}
		return DrawingRect{X: mm(x), Y: y, W: mm(w), H: b[0].H}
	}
	top, bottom := b[0].Y, b[5].Y
	d.Parts = append(d.Parts, DrawingPart{Kind: "panel", DrawingRect: DrawingRect{X: left, Y: top, W: mm(2*w + 2), H: b[0].H}})
	d.Bays = [][]DrawingRect{{at(2, top), at(3, top), at(4, top), at(0, bottom), at(1, bottom), at(2, bottom), at(3, bottom), at(4, bottom)}}
	return d
}

// r720Front8 is the R720 with 3.5-inch bays: two rows of four under the
// buttons and the optical drive.
func r720Front8() *EnclosureDrawing {
	d := rackFront(2, 4, 2, 25, 0)
	s := d.Parts[2].DrawingRect
	d.Parts[2] = DrawingPart{Kind: "controls", DrawingRect: DrawingRect{X: s.X, Y: s.Y, W: 190, H: s.H}}
	d.Parts = append(d.Parts, DrawingPart{Kind: "panel", DrawingRect: DrawingRect{X: s.X + 194, Y: s.Y, W: mm(s.W - 194), H: s.H}})
	return d
}

// r720Front16 is the R720 with 2.5-inch bays: sixteen standing on the
// right, the buttons over the tape drive's slot on the left.
func r720Front16() *EnclosureDrawing {
	d := rackFront(2, 1, 1, 0, 0)
	a := d.Bays[0][0]
	d.Parts = append(d.Parts, DrawingPart{Kind: "controls", DrawingRect: DrawingRect{X: a.X, Y: a.Y, W: 150, H: 34}},
		DrawingPart{Kind: "panel", DrawingRect: DrawingRect{X: a.X, Y: a.Y + 38, W: 150, H: mm(a.H - 38)}})
	d.Bays = [][]DrawingRect{grid(16, 1, DrawingRect{X: a.X + 154, Y: a.Y, W: a.W - 154, H: a.H}, 2)}
	return d
}

// rackModels are the 19-inch chassis and disk shelves.
func rackModels() []EnclosureModel {
	const own = "The bays are numbered from the left, top row first: the numbers of the backplane or controller may differ."
	chassis := func(id, maker, name, note string, units, columns, rows int, strip float64, groups ...modelGroup) EnclosureModel {
		m := enclosureModel(id, maker, name, note, groups...)
		m.Drawing = rackFront(units, columns, rows, strip, len(groups)-1)
		return m
	}
	// NetApp prints its bay numbers on the shelf: 0 to 23 from the left,
	// top row first.
	netapp := chassis("netapp-ds4246", "NetApp", "DS4243, DS4246", "The bays are numbered on the shelf, 0 to 23 from the left, top row first.", 4, 4, 6, 0,
		modelGroup{"3.5-inch bays", 4, 24, false})
	for i := range netapp.Enclosure.Groups[0].Slots {
		netapp.Enclosure.Groups[0].Slots[i].Label = fmt.Sprintf("Bay %d", i)
	}
	r620 := enclosureModel("dell-r620-8", "Dell", "R620, 8 bays", own+" Bays 1 to 3 are the top row, on the right.",
		modelGroup{"2.5-inch bays", 4, 8, false})
	r620.Drawing = r620Front8()
	r720 := enclosureModel("dell-r720-8", "Dell", "R720, 8 bays", own, modelGroup{"3.5-inch bays", 4, 8, false})
	r720.Drawing = r720Front8()
	r720s := enclosureModel("dell-r720-16", "Dell", "R720, 16 bays", "The bays are numbered from the left: the numbers of the backplane or controller may differ.",
		modelGroup{"2.5-inch bays", 16, 16, false})
	r720s.Drawing = r720Front16()
	return []EnclosureModel{
		r620,
		chassis("dell-r620-10", "Dell", "R620, 10 bays", own, 1, 5, 2, 0,
			modelGroup{"2.5-inch bays", 5, 10, false}),
		r720, r720s,
		chassis("dell-r720xd-12", "Dell", "R720xd, 12 bays", own+" The two bays at the back are an option.", 2, 4, 3, 0,
			modelGroup{"3.5-inch bays", 4, 12, false}, modelGroup{"2.5-inch at the back", 2, 2, true}),
		chassis("dell-r720xd-24", "Dell", "R720xd, 24 bays", "The bays are numbered from the left. The two bays at the back are an option.", 2, 24, 1, 0,
			modelGroup{"2.5-inch bays", 24, 24, false}, modelGroup{"2.5-inch at the back", 2, 2, true}),
		chassis("dell-r730xd-12", "Dell", "R730xd, 12 bays", own+" The two bays at the back are an option.", 2, 4, 3, 0,
			modelGroup{"3.5-inch bays", 4, 12, false}, modelGroup{"2.5-inch at the back", 2, 2, true}),
		chassis("dell-r730xd-24", "Dell", "R730xd, 24 bays", "The bays are numbered from the left. The two bays at the back are an option.", 2, 24, 1, 0,
			modelGroup{"2.5-inch bays", 24, 24, false}, modelGroup{"2.5-inch at the back", 2, 2, true}),
		chassis("dell-r740xd-12", "Dell", "R740xd, 12 bays", own+" The tray in the middle and the bays at the back are options.", 2, 4, 3, 0,
			modelGroup{"3.5-inch bays", 4, 12, false}, modelGroup{"Middle tray", 4, 4, false}, modelGroup{"Back", 2, 2, false}),
		chassis("dell-r740xd-24", "Dell", "R740xd, 24 bays", "The bays are numbered from the left. The tray in the middle and the bays at the back are options.", 2, 24, 1, 0,
			modelGroup{"2.5-inch bays", 24, 24, false}, modelGroup{"2.5-inch middle tray", 4, 4, false}, modelGroup{"2.5-inch at the back", 4, 4, false}),
		chassis("inter-tech-4u-4424", "Inter-Tech", "4U-4424", own+" The 2.5-inch mounts are inside.", 4, 4, 6, 0,
			modelGroup{"Hot-swap bays", 4, 24, false}, modelGroup{"2.5-inch", 2, 2, true}),
		netapp,
		chassis("silverstone-rm43-320", "SilverStone", "RM43-320-RS", own+" The 2.5-inch mounts are inside.", 4, 4, 5, 18,
			modelGroup{"Hot-swap bays", 4, 20, false}, modelGroup{"2.5-inch", 2, 2, true}),
		chassis("supermicro-sc216", "Supermicro", "SC216", "The bays are numbered from the left: the numbers of the backplane or controller may differ.", 2, 24, 1, 0,
			modelGroup{"2.5-inch bays", 24, 24, false}),
		chassis("supermicro-sc826", "Supermicro", "SC826", own, 2, 4, 3, 0,
			modelGroup{"3.5-inch bays", 4, 12, false}),
		chassis("supermicro-sc846", "Supermicro", "SC846", own, 4, 4, 6, 0,
			modelGroup{"3.5-inch bays", 4, 24, false}),
		chassis("supermicro-sc847", "Supermicro", "SC847, 36 bays", own+" Bays 25 to 36 are at the back.", 4, 4, 6, 0,
			modelGroup{"Front bays", 4, 24, false}, modelGroup{"Back bays", 4, 12, false}),
	}
}
