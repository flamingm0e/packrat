package api

import (
	"encoding/json"
	"strings"
	"testing"

	"packrat/internal/config"
)

func testEnclosure() config.Enclosure {
	return config.Enclosure{Name: "A layout of my own", Groups: []config.EnclosureGroup{
		{Label: "Front", Columns: 4, Slots: []config.EnclosureSlot{
			{Label: "Bay 1", Disk: "/dev/disk/by-id/wwn-0x5000dec0de000011"},
			{Label: "Bay 2"},
		}},
	}}
}

func enclosureOf(t *testing.T, s *Server, cookie string) EnclosureView {
	t.Helper()
	rec := do(t, s, req{method: "GET", path: "/api/v1/enclosure", cookie: cookie})
	if rec.Code != 200 {
		t.Fatalf("GET enclosure: %d %s", rec.Code, rec.Body)
	}
	var v EnclosureView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The enclosure (owner, 2026-12-17): admins draw where each disk sits;
// Packrat's own file, so it works in read-only mode; share users don't
// reach it.
func TestEnclosure(t *testing.T) {
	s, _ := shareUserServer(t)
	admin := login(t, s, "admin", "admin-pass-123")
	robin := robinLogin(t, s)
	if s.Modes.Get() != config.ReadOnly {
		t.Fatal("the test means read-only mode")
	}
	save := func(cookie string, e any) (int, string) {
		rec := do(t, s, req{method: "POST", path: "/api/v1/enclosure", csrf: true, cookie: cookie, body: e})
		return rec.Code, rec.Body.String()
	}

	// none drawn yet: null, not an error
	if rec := do(t, s, req{method: "GET", path: "/api/v1/enclosure", cookie: admin}); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"enclosure":null`) {
		t.Fatalf("fresh: %d %s", rec.Code, rec.Body)
	}
	if code, body := save(admin, testEnclosure()); code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	v := enclosureOf(t, s, admin)
	if v.Enclosure == nil || v.Enclosure.Name != "A layout of my own" || len(v.Enclosure.Groups) != 1 || v.Enclosure.Groups[0].Columns != 4 ||
		v.Enclosure.Groups[0].Slots[0].Disk != "/dev/disk/by-id/wwn-0x5000dec0de000011" || v.Enclosure.Groups[0].Slots[1].Disk != "" {
		t.Errorf("saved: %+v", v.Enclosure)
	}
	// pkr on the box reads and saves it too
	if rec := do(t, s, req{method: "GET", path: "/api/v1/enclosure", local: true}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Bay 1") {
		t.Errorf("local GET: %d %s", rec.Code, rec.Body)
	}

	// each refusal is a 400 that says why, and leaves the saved one alone
	for name, c := range map[string]struct {
		change func(*config.Enclosure)
		says   string
	}{
		"a long name":         {func(e *config.Enclosure) { e.Name = strings.Repeat("n", 61) }, "name"},
		"no groups":           {func(e *config.Enclosure) { e.Groups = nil }, "groups"},
		"no group label":      {func(e *config.Enclosure) { e.Groups[0].Label = "" }, "label"},
		"no columns":          {func(e *config.Enclosure) { e.Groups[0].Columns = 0 }, "wide"},
		"too many columns":    {func(e *config.Enclosure) { e.Groups[0].Columns = 25 }, "wide"},
		"no slots":            {func(e *config.Enclosure) { e.Groups[0].Slots = nil }, "bays"},
		"too many slots":      {func(e *config.Enclosure) { e.Groups[0].Slots = make([]config.EnclosureSlot, 65) }, "bays"},
		"no slot label":       {func(e *config.Enclosure) { e.Groups[0].Slots[1].Label = "" }, "label"},
		"a long slot label":   {func(e *config.Enclosure) { e.Groups[0].Slots[1].Label = strings.Repeat("x", 41) }, "label"},
		"a kernel name":       {func(e *config.Enclosure) { e.Groups[0].Slots[1].Disk = "/dev/sdb" }, "/dev/disk/by-id/"},
		"a path with ..":      {func(e *config.Enclosure) { e.Groups[0].Slots[1].Disk = "/dev/disk/by-id/../sdb" }, "/dev/disk/by-id/"},
		"a path with a space": {func(e *config.Enclosure) { e.Groups[0].Slots[1].Disk = "/dev/disk/by-id/a b" }, "/dev/disk/by-id/"},
		"a long path":         {func(e *config.Enclosure) { e.Groups[0].Slots[1].Disk = "/dev/disk/by-id/" + strings.Repeat("w", 200) }, "longer"},
		"a disk in two bays":  {func(e *config.Enclosure) { e.Groups[0].Slots[1].Disk = e.Groups[0].Slots[0].Disk }, "two bays"},
	} {
		e := testEnclosure()
		c.change(&e)
		code, body := save(admin, e)
		if code != 400 || !strings.Contains(body, `"invalid"`) || !strings.Contains(body, c.says) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/enclosure", csrf: true, cookie: admin, body: "not an enclosure"}); rec.Code != 400 {
		t.Errorf("not an object: %d %s", rec.Code, rec.Body)
	}
	if v := enclosureOf(t, s, admin); v.Enclosure == nil || len(v.Enclosure.Groups[0].Slots) != 2 {
		t.Errorf("after the refusals: %+v", v.Enclosure)
	}

	// a share user reaches none of it
	for _, q := range []req{
		{method: "GET", path: "/api/v1/enclosure", cookie: robin},
		{method: "POST", path: "/api/v1/enclosure", csrf: true, cookie: robin, body: testEnclosure()},
		{method: "POST", path: "/api/v1/enclosure/clear", csrf: true, cookie: robin, body: struct{}{}},
	} {
		if rec := do(t, s, q); rec.Code != 403 {
			t.Errorf("share user %s %s: %d %s", q.method, q.path, rec.Code, rec.Body)
		}
	}
	// the catalog of cases: admins get it, each a layout with every bay empty
	rec := do(t, s, req{method: "GET", path: "/api/v1/enclosure/models", cookie: admin})
	var ml EnclosureModelList
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ml) != nil || len(ml.Models) == 0 {
		t.Fatalf("models: %d %s", rec.Code, rec.Body)
	}
	var n5 *config.EnclosureModel
	for i := range ml.Models {
		if ml.Models[i].ID == "jonsbo-n5" {
			n5 = &ml.Models[i]
		}
	}
	if n5 == nil || n5.Maker != "Jonsbo" || n5.Name != "N5" || n5.Enclosure.Name != "Jonsbo N5" || len(n5.Enclosure.Groups) != 3 || len(n5.Enclosure.Groups[0].Slots) != 8 {
		t.Errorf("jonsbo-n5 in the catalog: %+v", n5)
	} else if code, body := save(admin, n5.Enclosure); code != 200 {
		t.Errorf("saving a model's layout: %d %s", code, body)
	} else if code, body := save(admin, testEnclosure()); code != 200 {
		t.Errorf("saving the test layout again: %d %s", code, body)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/enclosure/models", cookie: robin}); rec.Code != 403 {
		t.Errorf("share user, models: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, s, req{method: "GET", path: "/api/v1/enclosure/models"}); rec.Code != 401 {
		t.Errorf("no session, models: %d", rec.Code)
	}
	// nor does anyone not signed in
	if rec := do(t, s, req{method: "GET", path: "/api/v1/enclosure"}); rec.Code != 401 {
		t.Errorf("no session: %d", rec.Code)
	}
	if v := enclosureOf(t, s, admin); v.Enclosure == nil {
		t.Error("a share user cleared it")
	}

	if rec := do(t, s, req{method: "POST", path: "/api/v1/enclosure/clear", csrf: true, cookie: admin, body: struct{}{}}); rec.Code != 200 {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	if v := enclosureOf(t, s, admin); v.Enclosure != nil {
		t.Errorf("after clear: %+v", v.Enclosure)
	}
	// clearing none is fine
	if rec := do(t, s, req{method: "POST", path: "/api/v1/enclosure/clear", csrf: true, cookie: admin, body: struct{}{}}); rec.Code != 200 {
		t.Errorf("clear again: %d %s", rec.Code, rec.Body)
	}
}

// A 10-inch rack (owner, 2026-12-19): POST /api/v1/enclosure/rack lays it
// out, saving nothing; saved with its disks, GET gives its drawing.
func TestEnclosureRack(t *testing.T) {
	s, _ := shareUserServer(t)
	admin := login(t, s, "admin", "admin-pass-123")
	robin := robinLogin(t, s)
	rack := config.EnclosureRack{Units: 6, Modules: []config.RackModule{{Kind: "itx"}, {Kind: "vent"}, {Kind: "ssd4"}, {Kind: "ssd4"}, {Kind: "plate", Text: "NASSD"}}}

	rec := do(t, s, req{method: "POST", path: "/api/v1/enclosure/rack", csrf: true, cookie: admin, body: rack})
	if rec.Code != 200 {
		t.Fatalf("lay out: %d %s", rec.Code, rec.Body)
	}
	var l RackLayout
	if err := json.Unmarshal(rec.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	if l.Enclosure.Rack == nil || len(l.Enclosure.Groups) != 2 || l.Drawing == nil || len(l.Drawing.Bays) != 2 || l.Enclosure.Groups[1].Slots[3].Label != "SSD 8" {
		t.Fatalf("laid out: %+v", l)
	}
	if v := enclosureOf(t, s, admin); v.Enclosure != nil {
		t.Fatalf("laying out saved %+v", v.Enclosure)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/enclosure/rack", csrf: true, cookie: admin, body: config.EnclosureRack{Units: 2, Modules: []config.RackModule{{Kind: "hdd8"}}}}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "more than the rack") {
		t.Errorf("too tall: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, s, req{method: "POST", path: "/api/v1/enclosure/rack", csrf: true, cookie: robin, body: rack}); rec.Code != 403 {
		t.Errorf("a share user: %d", rec.Code)
	}

	e := l.Enclosure
	e.Groups[0].Slots[0].Disk = "/dev/disk/by-id/wwn-0x5000dec0de000011"
	if rec := do(t, s, req{method: "POST", path: "/api/v1/enclosure", csrf: true, cookie: admin, body: e}); rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	v := enclosureOf(t, s, admin)
	if v.Enclosure == nil || v.Enclosure.Rack == nil || v.Drawing == nil || v.Drawing.Width != 282 || v.Enclosure.Groups[0].Slots[0].Disk == "" {
		t.Fatalf("saved: %+v, drawing %+v", v.Enclosure, v.Drawing)
	}
	// a layout that isn't a rack has no drawing of its own
	if rec := do(t, s, req{method: "POST", path: "/api/v1/enclosure", csrf: true, cookie: admin, body: testEnclosure()}); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if v := enclosureOf(t, s, admin); v.Drawing != nil {
		t.Errorf("a layout of one's own came with a drawing")
	}
	// the catalog lists the modules
	rec = do(t, s, req{method: "GET", path: "/api/v1/enclosure/models", cookie: admin})
	var ml EnclosureModelList
	if err := json.Unmarshal(rec.Body.Bytes(), &ml); err != nil || len(ml.RackModules) < 10 {
		t.Errorf("models: %v, %d rack modules", err, len(ml.RackModules))
	}
}
