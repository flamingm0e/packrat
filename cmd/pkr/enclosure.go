package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/BurntSushi/toml"

	"packrat/internal/api"
	"packrat/internal/config"
	"packrat/internal/disks"
)

// The enclosure (owner, 2026-12-17): pkr enclosure | enclosure set FILE |
// enclosure set --model ID | enclosure models | enclosure clear. The same
// API as Storage › Disks: where each disk sits.

// diskUse is what a disk is used for, in a few words.
func diskUse(d disks.Disk) string {
	switch {
	case d.Usage != nil && d.Usage.Role != "":
		return d.Usage.Pool + " · " + d.Usage.Role
	case d.Usage != nil:
		return d.Usage.Pool
	case d.System:
		return "system"
	}
	return "unused"
}

func cmdEnclosure(c *client, out *printer) error {
	var v api.EnclosureView
	body, err := c.get("/api/v1/enclosure", &v)
	if err != nil || out.raw(body) {
		return err
	}
	if v.Enclosure == nil {
		fmt.Println("No enclosure has been drawn yet. Lay one out under Storage › Disks, or with: pkr enclosure set FILE")
		return nil
	}
	var l api.DiskList
	if _, err := c.get("/api/v1/disks", &l); err != nil {
		return err
	}
	byID := map[string]disks.Disk{}
	for _, d := range l.Disks {
		byID[d.ByID] = d
	}
	placed := map[string]bool{}
	e := *v.Enclosure
	if e.Name != "" {
		fmt.Println(e.Name)
	}
	if e.Rack != nil {
		// the rack's modules from the top, each with the U it takes
		var ml api.EnclosureModelList
		c.get("/api/v1/enclosure/models", &ml)
		rows := [][]string{{"UNITS", "MODULE"}}
		top := e.Rack.Units
		for _, m := range e.Rack.Modules {
			rows = append(rows, []string{m.Span(top), rackModuleName(ml.RackModules, m)})
			top -= m.UnitsTaken()
		}
		for ; top > 0; top-- {
			rows = append(rows, []string{fmt.Sprintf("U%d", top), "free"})
		}
		fmt.Println()
		out.table(rows)
	}
	for _, g := range e.Groups {
		fmt.Printf("\n%s\n", g.Label)
		rows := [][]string{{"BAY", "DISK", "MODEL", "SIZE", "USED FOR"}}
		for _, s := range g.Slots {
			d, here := byID[s.Disk]
			switch {
			case s.Disk == "":
				rows = append(rows, []string{s.Label, "-", "-", "-", "empty"})
			case !here:
				rows = append(rows, []string{s.Label, strings.TrimPrefix(s.Disk, config.EnclosureByID), "-", "-", "missing"})
			default:
				placed[s.Disk] = true
				rows = append(rows, []string{s.Label, d.Name, dash(d.Model), bytes(d.SizeBytes), diskUse(d)})
			}
		}
		out.table(rows)
	}
	rows := [][]string{{"DISK", "MODEL", "SIZE", "USED FOR"}}
	for _, d := range l.Disks {
		if !placed[d.ByID] {
			rows = append(rows, []string{d.Name, dash(d.Model), bytes(d.SizeBytes), diskUse(d)})
		}
	}
	if len(rows) > 1 {
		fmt.Println("\nIn no bay")
		out.table(rows)
	}
	warn(l.Warnings)
	return nil
}

// readEnclosure reads a layout in the shape of enclosure.toml; "-" is
// standard input.
func readEnclosure(file string, stdin io.Reader) (config.Enclosure, error) {
	var b []byte
	var err error
	if file == "-" {
		b, err = io.ReadAll(io.LimitReader(stdin, 1<<20))
	} else {
		b, err = os.ReadFile(file)
	}
	if err != nil {
		return config.Enclosure{}, err
	}
	var e config.Enclosure
	md, err := toml.Decode(string(b), &e)
	if err != nil {
		return config.Enclosure{}, fmt.Errorf("%s: %w", file, err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return config.Enclosure{}, fmt.Errorf("%s: %q isn't part of an enclosure (name, model, [rack] with units and [[rack.module]], [[group]] with label and columns, [[group.slot]] with label and disk)", file, u[0].String())
	}
	if err := e.Check(); err != nil {
		return config.Enclosure{}, fmt.Errorf("%s: %w", file, err)
	}
	return e, nil
}

// cmdEnclosureModels lists the known cases (GET /api/v1/enclosure/models).
func cmdEnclosureModels(c *client, out *printer) error {
	var l api.EnclosureModelList
	body, err := c.get("/api/v1/enclosure/models", &l)
	if err != nil || out.raw(body) {
		return err
	}
	rows := [][]string{{"ID", "CASE", "BAYS"}}
	for _, m := range l.Models {
		var groups []string
		for _, g := range m.Enclosure.Groups {
			groups = append(groups, fmt.Sprintf("%s: %d", g.Label, len(g.Slots)))
		}
		rows = append(rows, []string{m.ID, m.Maker + " " + m.Name, strings.Join(groups, ", ")})
	}
	out.table(rows)
	fmt.Println("\nSave one with: pkr enclosure set --model ID   (every bay empty; then say which disk sits where under Storage › Disks)")
	return nil
}

// modelEnclosure is a known case's layout, from the NAS's catalog.
func modelEnclosure(c *client, id string) (config.Enclosure, error) {
	var l api.EnclosureModelList
	if _, err := c.get("/api/v1/enclosure/models", &l); err != nil {
		return config.Enclosure{}, err
	}
	for _, m := range l.Models {
		if m.ID == id {
			return m.Enclosure, nil
		}
	}
	return config.Enclosure{}, fmt.Errorf("no case %q: pkr enclosure models lists the known ones", id)
}

func cmdEnclosureSet(c *client, out *printer, file, model string, dry bool) error {
	var e config.Enclosure
	var err error
	switch {
	case file != "" && model != "":
		return fmt.Errorf("give a FILE or --model, not both (pkr enclosure models lists the known cases)")
	case model != "":
		e, err = modelEnclosure(c, model)
	case file != "":
		e, err = readEnclosure(file, os.Stdin)
	default:
		return fmt.Errorf("usage: pkr enclosure set FILE (- for standard input), or pkr enclosure set --model ID (pkr enclosure models lists the known cases)")
	}
	if err != nil {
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
	what := fmt.Sprintf("%d bays in %d groups, %d with a disk", bays, len(e.Groups), held)
	if model != "" {
		what = fmt.Sprintf("%s, %d bays in %d groups, every bay empty", e.Name, bays, len(e.Groups))
	}
	if dry {
		out.say(fmt.Sprintf("Would save the enclosure (%s) in /etc/packrat/enclosure.toml, replacing the one there.", what), true)
		return nil
	}
	if err := c.post("/api/v1/enclosure", e, nil); err != nil {
		return err
	}
	out.say(fmt.Sprintf("Saved the enclosure: %s.", what), false)
	return nil
}

func cmdEnclosureClear(c *client, out *printer, dry bool) error {
	if dry {
		out.say("Would remove the enclosure: Storage › Disks shows the disks as a list only.", true)
		return nil
	}
	if err := c.post("/api/v1/enclosure/clear", struct{}{}, nil); err != nil {
		return err
	}
	out.say("Removed the enclosure: Storage › Disks shows the disks as a list only.", false)
	return nil
}
