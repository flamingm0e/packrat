package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"packrat/internal/api"
	"packrat/internal/config"
)

// A 10-inch rack you build (owner, 2026-12-19): pkr enclosure rack
// [--units N] MODULE… | enclosure rack modules. The same API as the
// builder under Storage › Disks: POST /api/v1/enclosure/rack lays the rack
// out, POST /api/v1/enclosure saves it.

// parseRackModule reads one module: KIND, KIND:mirrored, plate=TEXT,
// ssd10=9, custom=2U,5x2.5:standing:1r,2x3.5:flat:2r.
func parseRackModule(s string) (config.RackModule, error) {
	spec, value, hasValue := strings.Cut(s, "=")
	kind, opt, _ := strings.Cut(spec, ":")
	m := config.RackModule{Kind: strings.ToLower(strings.TrimSpace(kind))}
	switch opt {
	case "":
	case "mirrored", "mirror":
		m.Mirror = true
	default:
		return m, fmt.Errorf("%q: after the module, :mirrored is the one option (pkr enclosure rack modules lists the modules)", s)
	}
	if !hasValue {
		return m, nil
	}
	switch m.Kind {
	case "plate":
		m.Text = value
	case "custom":
		parts := strings.Split(value, ",")
		u := strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(parts[0])), "U")
		n, err := strconv.Atoi(u)
		if err != nil {
			return m, fmt.Errorf("%q: a custom module starts with its height, such as custom=2U,…", s)
		}
		m.Units = n
		for _, g := range parts[1:] {
			bg, err := parseBayGroup(g)
			if err != nil {
				return m, fmt.Errorf("%q: %w", s, err)
			}
			m.Groups = append(m.Groups, bg)
		}
	default:
		n, err := strconv.Atoi(value)
		if err != nil {
			return m, fmt.Errorf("%q: %s takes a number of bays, such as %s=9", s, m.Kind, m.Kind)
		}
		m.Bays = n
	}
	return m, nil
}

// parseBayGroup reads a custom module's group: 5x2.5, 5x2.5:standing,
// 2x3.5:flat:2r (rows, 1 if left out).
func parseBayGroup(s string) (config.RackBayGroup, error) {
	f := strings.Split(strings.TrimSpace(s), ":")
	n, size, ok := strings.Cut(strings.ToLower(f[0]), "x")
	bays, err := strconv.Atoi(n)
	if !ok || err != nil {
		return config.RackBayGroup{}, fmt.Errorf("a group of bays is COUNTxSIZE[:flat|standing][:ROWSr], such as 5x2.5:standing:1r, not %q", s)
	}
	g := config.RackBayGroup{Bays: bays, Size: size, Rows: 1}
	for _, o := range f[1:] {
		switch o = strings.ToLower(o); {
		case o == "flat":
		case o == "standing" || o == "stand":
			g.Standing = true
		case strings.HasSuffix(o, "r") || strings.HasSuffix(o, "rows"):
			r, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSuffix(o, "rows"), "r"))
			if err != nil {
				return g, fmt.Errorf("%q: rows are a number, such as 2r", s)
			}
			g.Rows = r
		default:
			return g, fmt.Errorf("%q: %q isn't flat, standing or a number of rows (2r)", s, o)
		}
	}
	return g, nil
}

// rackModuleName is a module's name from the NAS's catalog.
func rackModuleName(kinds []config.RackModuleKind, m config.RackModule) string {
	for _, k := range kinds {
		if k.ID == m.Kind {
			switch {
			case m.Kind == "ssd10" && m.Bays > 0:
				return fmt.Sprintf("%d × 2.5-inch hot-swap", m.Bays)
			case m.Mirror:
				return k.Name + ", mirrored"
			case m.Text != "":
				return fmt.Sprintf("%s: %q", k.Name, m.Text)
			}
			return k.Name
		}
	}
	return m.Kind
}

// cmdRackModules lists what a rack is built of.
func cmdRackModules(c *client, out *printer) error {
	var l api.EnclosureModelList
	body, err := c.get("/api/v1/enclosure/models", &l)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"MODULE", "NAME", "HEIGHT", "BAYS", "TAKES"}}
	for _, k := range l.RackModules {
		var takes []string
		h, bays := fmt.Sprintf("%dU", k.Units), fmt.Sprint(k.Bays)
		switch {
		case k.Custom:
			h, bays = "1-4U", "yours"
			takes = append(takes, "=HEIGHT,GROUP… (custom=2U,5x2.5:standing:1r,2x3.5:flat:2r)")
		case len(k.BayCounts) > 0:
			takes = append(takes, fmt.Sprintf("=BAYS (%s)", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(k.BayCounts)), ", "), "[]")))
		}
		if k.Mirror {
			takes = append(takes, ":mirrored")
		}
		if k.Text {
			takes = append(takes, "=TEXT")
		}
		rows = append(rows, []string{k.ID, k.Name, h, bays, dash(strings.Join(takes, " "))})
	}
	out.table(rows)
	fmt.Println("\nBuild one with: pkr enclosure rack --units 6 itx vent ssd4 ssd4 plate=NASSD   (modules from the top)")
	return nil
}

// cmdEnclosureRack lays the rack out on the NAS and saves it. A module
// keeps the disks of the module of the same kind and bays in the rack
// saved before, the first not taken, so modules can be moved, added and
// removed without saying again where each disk is.
func cmdEnclosureRack(c *client, out *printer, specs []string, units int, dry bool) error {
	if len(specs) == 0 {
		return fmt.Errorf("usage: pkr enclosure rack [--units N] MODULE… (from the top; pkr enclosure rack modules lists them)")
	}
	rk := config.EnclosureRack{Units: units}
	for _, s := range specs {
		m, err := parseRackModule(s)
		if err != nil {
			return err
		}
		rk.Modules = append(rk.Modules, m)
	}
	if rk.Units == 0 {
		for _, m := range rk.Modules {
			rk.Units += m.UnitsTaken()
		}
	}
	var l api.RackLayout
	if err := c.post("/api/v1/enclosure/rack", rk, &l); err != nil {
		return err
	}
	e := l.Enclosure
	var v api.EnclosureView
	if _, err := c.get("/api/v1/enclosure", &v); err != nil {
		return err
	}
	kept, lost := keepRackDisks(v.Enclosure, &e)
	// a dry run says what a save would (#384): a layout the save refuses
	// is refused here too
	if err := e.Check(); err != nil {
		return err
	}
	bays, held := 0, 0
	for _, g := range e.Groups {
		for _, s := range g.Slots {
			bays++
			if s.Disk != "" {
				held++
			}
		}
	}
	what := fmt.Sprintf("%s: %d bays in %d modules, %d with a disk", e.Name, bays, len(e.Groups), held)
	if kept > 0 {
		what += " (kept from the rack before)"
	}
	if !dry {
		if err := c.post("/api/v1/enclosure", e, nil); err != nil {
			return err
		}
	}
	if len(lost) > 0 {
		// by their device names, where the NAS has them now
		var dl api.DiskList
		if _, err := c.get("/api/v1/disks", &dl); err == nil {
			name := map[string]string{}
			for _, d := range dl.Disks {
				name[strings.TrimPrefix(d.ByID, config.EnclosureByID)] = d.Name
			}
			for i, id := range lost {
				if n := name[id]; n != "" {
					lost[i] = n
				}
			}
		}
	}
	msg := fmt.Sprintf("Saved the enclosure: %s.", what)
	if dry {
		msg = fmt.Sprintf("Would save the enclosure (%s) in /etc/packrat/enclosure.toml, replacing the one there.", what)
	}
	hint := ""
	if held < bays {
		hint = "Say which disk sits in each bay under Storage › Disks › Edit enclosure, or with pkr enclosure set FILE."
	}
	if out.json {
		// one JSON document (#385): the message, the disks left with no
		// bay, the hint
		res := map[string]any{"ok": true, "dry_run": dry, "message": msg, "bays": bays, "with_disk": held, "in_no_bay": append([]string{}, lost...)}
		if hint != "" {
			res["hint"] = hint
		}
		b, _ := json.Marshal(res)
		fmt.Println(string(b))
		return nil
	}
	fmt.Println(msg)
	if len(lost) > 0 {
		fmt.Printf("In no bay now: %s\n", strings.Join(lost, ", "))
	}
	if hint != "" {
		fmt.Println(hint)
	}
	return nil
}

// keepRackDisks fills the new rack's bays from the saved one: each module
// with bays takes the disks of the first unused module of the same kind
// with as many bays. It says how many disks it kept and which ones lost
// their bay.
func keepRackDisks(old *config.Enclosure, e *config.Enclosure) (kept int, lost []string) {
	if old == nil {
		return 0, nil
	}
	type mod struct {
		kind  string
		group *config.EnclosureGroup
	}
	var was []mod
	if old.Rack != nil {
		gi := 0
		for _, m := range old.Rack.Modules {
			if m.BayCount() == 0 {
				continue
			}
			if gi < len(old.Groups) {
				was = append(was, mod{m.Kind, &old.Groups[gi]})
			}
			gi++
		}
	}
	used := map[int]bool{}
	gi := 0
	for _, m := range e.Rack.Modules {
		if m.BayCount() == 0 {
			continue
		}
		g := &e.Groups[gi]
		gi++
		for i, w := range was {
			if !used[i] && w.kind == m.Kind && len(w.group.Slots) == len(g.Slots) {
				used[i] = true
				for si := range g.Slots {
					if d := w.group.Slots[si].Disk; d != "" {
						g.Slots[si].Disk = d
						kept++
					}
				}
				break
			}
		}
	}
	placed := map[string]bool{}
	for _, g := range e.Groups {
		for _, s := range g.Slots {
			placed[s.Disk] = true
		}
	}
	for _, g := range old.Groups {
		for _, s := range g.Slots {
			if s.Disk != "" && !placed[s.Disk] {
				lost = append(lost, strings.TrimPrefix(s.Disk, config.EnclosureByID))
			}
		}
	}
	return kept, lost
}
