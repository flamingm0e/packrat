package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"packrat/internal/api"
	"packrat/internal/config"
)

func TestParseRackModule(t *testing.T) {
	good := map[string]config.RackModule{
		"ssd4":            {Kind: "ssd4"},
		"combo2:mirrored": {Kind: "combo2", Mirror: true},
		"plate=NASSD":     {Kind: "plate", Text: "NASSD"},
		"plate=":          {Kind: "plate"},
		"ssd10=9":         {Kind: "ssd10", Bays: 9},
		"custom=2U,5x2.5:standing:1r,2x3.5:flat:2r": {Kind: "custom", Units: 2, Groups: []config.RackBayGroup{
			{Bays: 5, Size: "2.5", Standing: true, Rows: 1}, {Bays: 2, Size: "3.5", Rows: 2}}},
		"custom=1,4x2.5:2r": {Kind: "custom", Units: 1, Groups: []config.RackBayGroup{{Bays: 4, Size: "2.5", Rows: 2}}},
	}
	for s, want := range good {
		got, err := parseRackModule(s)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v; want %+v", s, got, err, want)
		}
	}
	for _, s := range []string{"ssd4:sideways", "ssd10=many", "custom=tall,4x2.5", "custom=2U,4", "custom=2U,4x2.5:diagonal", "custom=2U,4x2.5:xr"} {
		if _, err := parseRackModule(s); err == nil {
			t.Errorf("%s: accepted", s)
		}
	}
}

// pkr enclosure rack lays the rack out on the NAS and saves it; a module
// keeps the disks of the module of its kind in the rack before, wherever
// it moved; --dry-run saves nothing.
func TestEnclosureRack(t *testing.T) {
	before := config.RackEnclosure(config.EnclosureRack{Units: 6, Modules: []config.RackModule{{Kind: "itx"}, {Kind: "vent"}, {Kind: "ssd4"}, {Kind: "combo1"}, {Kind: "plate"}}})
	for i := range before.Groups[0].Slots {
		before.Groups[0].Slots[i].Disk = "/dev/disk/by-id/ssd-" + string(rune('a'+i))
	}
	before.Groups[1].Slots[0].Disk = "/dev/disk/by-id/hdd-x"
	var saved *config.Enclosure
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/enclosure":
			json.NewEncoder(w).Encode(api.EnclosureView{Enclosure: &before})
		case "POST /api/v1/enclosure/rack":
			var rk config.EnclosureRack
			json.NewDecoder(r.Body).Decode(&rk)
			if err := rk.Check(); err != nil {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]string{"error": "invalid", "message": err.Error()})
				return
			}
			_, d := rk.Layout()
			json.NewEncoder(w).Encode(api.RackLayout{Enclosure: config.RackEnclosure(rk), Drawing: d})
		case "POST /api/v1/enclosure":
			var e config.Enclosure
			json.NewDecoder(r.Body).Decode(&e)
			saved = &e
			w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &client{base: srv.URL, http: srv.Client()}
	out := &printer{}
	capture := func(t *testing.T, f func()) string {
		s, _ := captureStdout(t, func() error { f(); return nil })
		return s
	}

	// the ssd4 moves to the top, the combo goes, a 3U of 3.5-inch bays comes
	stdout := capture(t, func() {
		if err := cmdEnclosureRack(c, out, []string{"ssd4", "hdd8", "plate=NASSD"}, 0, false); err != nil {
			t.Fatal(err)
		}
	})
	if saved == nil || saved.Rack == nil || saved.Rack.Units != 5 || len(saved.Groups) != 2 {
		t.Fatalf("saved %+v", saved)
	}
	if saved.Groups[0].Slots[3].Disk != "/dev/disk/by-id/ssd-d" || saved.Groups[1].Slots[0].Disk != "" {
		t.Errorf("disks: %+v", saved.Groups)
	}
	if !strings.Contains(stdout, "10-inch rack, 5U: 12 bays in 2 modules, 4 with a disk (kept from the rack before)") || !strings.Contains(stdout, "In no bay now: hdd-x") {
		t.Errorf("said:\n%s", stdout)
	}

	saved = nil
	capture(t, func() {
		if err := cmdEnclosureRack(c, out, []string{"ssd4"}, 2, true); err != nil {
			t.Fatal(err)
		}
	})
	if saved != nil {
		t.Error("--dry-run saved")
	}
	if err := cmdEnclosureRack(c, out, []string{"hdd8"}, 2, false); err == nil || !strings.Contains(err.Error(), "more than the rack") {
		t.Errorf("too tall: %v", err)
	}
}

// #384: a rack with no bays is refused by a dry run as by a save. #385:
// --json prints one JSON document, the hints and the disks left with no
// bay inside it.
func TestEnclosureRackNoBaysAndJSON(t *testing.T) {
	before := config.RackEnclosure(config.EnclosureRack{Units: 2, Modules: []config.RackModule{{Kind: "ssd4"}, {Kind: "combo1"}}})
	before.Groups[1].Slots[0].Disk = "/dev/disk/by-id/hdd-x"
	saves := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/enclosure":
			json.NewEncoder(w).Encode(api.EnclosureView{Enclosure: &before})
		case "GET /api/v1/disks":
			json.NewEncoder(w).Encode(api.DiskList{})
		case "POST /api/v1/enclosure/rack":
			var rk config.EnclosureRack
			json.NewDecoder(r.Body).Decode(&rk)
			_, d := rk.Layout()
			json.NewEncoder(w).Encode(api.RackLayout{Enclosure: config.RackEnclosure(rk), Drawing: d})
		case "POST /api/v1/enclosure":
			saves++
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()
	c := &client{base: srv.URL, http: srv.Client()}
	for _, dry := range []bool{true, false} {
		if err := cmdEnclosureRack(c, &printer{}, []string{"vent"}, 0, dry); err == nil || !strings.Contains(err.Error(), "no bays") {
			t.Errorf("dry %v: a rack of a vent: %v", dry, err)
		}
	}
	for _, dry := range []bool{true, false} {
		stdout, err := captureStdout(t, func() error { return cmdEnclosureRack(c, &printer{json: true}, []string{"ssd4"}, 0, dry) })
		if err != nil {
			t.Fatal(err)
		}
		var res map[string]any
		dec := json.NewDecoder(strings.NewReader(stdout))
		if err := dec.Decode(&res); err != nil || dec.More() {
			t.Fatalf("dry %v: not one JSON document: %v\n%s", dry, err, stdout)
		}
		if res["dry_run"] != dry || res["hint"] == nil || len(res["in_no_bay"].([]any)) != 1 {
			t.Errorf("dry %v: %v", dry, res)
		}
	}
	if saves != 1 {
		t.Errorf("%d saves, want 1", saves)
	}
}
