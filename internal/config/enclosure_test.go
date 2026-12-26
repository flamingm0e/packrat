package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testEnclosure() Enclosure {
	return Enclosure{Name: "A layout of my own", Groups: []EnclosureGroup{
		{Label: "Front", Columns: 4, Slots: []EnclosureSlot{
			{Label: "Bay 1", Disk: "/dev/disk/by-id/wwn-0x5000dec0de000011"},
			{Label: "Bay 2", Disk: "/dev/disk/by-id/wwn-0x5000dec0de000012"},
			{Label: "Bay 3"},
		}},
		{Label: "M.2", Columns: 2, Slots: []EnclosureSlot{{Label: "M.2 1", Disk: "/dev/disk/by-id/nvme-eui.0000000000000001"}}},
	}}
}

// The enclosure (owner, 2026-12-17): saved as enclosure.toml, root only,
// read back as it was; none until one is drawn, and none after clearing.
func TestEnclosureRoundTrip(t *testing.T) {
	s := &Store{Dir: t.TempDir()}
	if _, ok, err := s.Enclosure(); ok || err != nil {
		t.Fatalf("nothing saved: %v %v", ok, err)
	}
	want := testEnclosure()
	if err := s.SaveEnclosure(want); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(s.Dir, "enclosure.toml")
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("enclosure.toml: %v %v", fi, err)
	}
	b, _ := os.ReadFile(p)
	for _, part := range []string{"[[group]]", "[[group.slot]]", `label = "Bay 3"`, `disk = ""`, "columns = 4"} {
		if !strings.Contains(string(b), part) {
			t.Errorf("the file lacks %q:\n%s", part, b)
		}
	}
	got, ok, err := s.Enclosure()
	if err != nil || !ok {
		t.Fatalf("Enclosure: %v %v", ok, err)
	}
	if got.Name != want.Name || len(got.Groups) != 2 || got.Groups[0].Columns != 4 || len(got.Groups[0].Slots) != 3 ||
		got.Groups[0].Slots[1] != want.Groups[0].Slots[1] || got.Groups[0].Slots[2].Disk != "" || got.Groups[1].Slots[0] != want.Groups[1].Slots[0] {
		t.Errorf("read back: %+v", got)
	}
	if err := s.RemoveEnclosure(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Enclosure(); ok {
		t.Error("still there after RemoveEnclosure")
	}
	if err := s.RemoveEnclosure(); err != nil {
		t.Errorf("removing none: %v", err)
	}
}

func TestEnclosureCheck(t *testing.T) {
	long := strings.Repeat("x", 41)
	slots := func(n int) []EnclosureSlot {
		out := make([]EnclosureSlot, n)
		for i := range out {
			out[i].Label = "Bay"
		}
		return out
	}
	for name, change := range map[string]func(*Enclosure){
		"a long name":           func(e *Enclosure) { e.Name = strings.Repeat("n", 61) },
		"a name with a newline": func(e *Enclosure) { e.Name = "a\nb" },
		"no groups":             func(e *Enclosure) { e.Groups = nil },
		"thirteen groups": func(e *Enclosure) {
			for len(e.Groups) < 13 {
				e.Groups = append(e.Groups, EnclosureGroup{Label: "More", Columns: 1, Slots: slots(1)})
			}
		},
		"a group without a label":    func(e *Enclosure) { e.Groups[0].Label = "  " },
		"a long group label":         func(e *Enclosure) { e.Groups[0].Label = long },
		"no columns":                 func(e *Enclosure) { e.Groups[0].Columns = 0 },
		"25 columns":                 func(e *Enclosure) { e.Groups[0].Columns = 25 },
		"no slots":                   func(e *Enclosure) { e.Groups[1].Slots = nil },
		"65 slots":                   func(e *Enclosure) { e.Groups[1].Slots = slots(65) },
		"a slot without a label":     func(e *Enclosure) { e.Groups[0].Slots[2].Label = "" },
		"a long slot label":          func(e *Enclosure) { e.Groups[0].Slots[2].Label = long },
		"a control character":        func(e *Enclosure) { e.Groups[0].Slots[2].Label = "Bay\x07" },
		"a disk by its kernel name":  func(e *Enclosure) { e.Groups[0].Slots[2].Disk = "/dev/sda" },
		"only the by-id folder":      func(e *Enclosure) { e.Groups[0].Slots[2].Disk = "/dev/disk/by-id/" },
		"a disk path with ..":        func(e *Enclosure) { e.Groups[0].Slots[2].Disk = "/dev/disk/by-id/../sda" },
		"a disk path with a folder":  func(e *Enclosure) { e.Groups[0].Slots[2].Disk = "/dev/disk/by-id/a/b" },
		"a disk path with a space":   func(e *Enclosure) { e.Groups[0].Slots[2].Disk = "/dev/disk/by-id/wwn 1" },
		"a disk path with a newline": func(e *Enclosure) { e.Groups[0].Slots[2].Disk = "/dev/disk/by-id/wwn\n1" },
		"a long disk path":           func(e *Enclosure) { e.Groups[0].Slots[2].Disk = "/dev/disk/by-id/" + strings.Repeat("w", 200) },
		"a disk in two bays":         func(e *Enclosure) { e.Groups[1].Slots[0].Disk = e.Groups[0].Slots[0].Disk },
		"a disk twice in one group":  func(e *Enclosure) { e.Groups[0].Slots[2].Disk = e.Groups[0].Slots[0].Disk },
	} {
		e := testEnclosure()
		change(&e)
		if err := e.Check(); !errors.Is(err, ErrEnclosure) {
			t.Errorf("%s: %v, want it refused", name, err)
		}
		if err := (&Store{Dir: t.TempDir()}).SaveEnclosure(e); err == nil {
			t.Errorf("%s: saved", name)
		}
	}
	// the limits themselves are fine
	e := testEnclosure()
	e.Name = strings.Repeat("n", 60)
	e.Groups[0].Label, e.Groups[0].Columns = strings.Repeat("é", 40), 24
	e.Groups[1].Slots = slots(64)
	if err := e.Check(); err != nil {
		t.Errorf("at the limits: %v", err)
	}
	// no name is fine too
	e.Name = ""
	if err := e.Check(); err != nil {
		t.Errorf("no name: %v", err)
	}
}
