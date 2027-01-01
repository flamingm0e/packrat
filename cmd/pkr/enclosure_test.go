package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"packrat/internal/api"
	"packrat/internal/config"
	"packrat/internal/disks"
)

const enclosureTOML = `name = "A layout of my own"

[[group]]
label = "Front"
columns = 4

  [[group.slot]]
  label = "Bay 1"
  disk = "/dev/disk/by-id/wwn-0x5000dec0de000011"

  [[group.slot]]
  label = "Bay 2"
  disk = "/dev/disk/by-id/wwn-0x5000dec0de000099"

  [[group.slot]]
  label = "Bay 3"
  disk = ""
`

// pkr enclosure (owner, 2026-12-17): each bay with its disk, a disk that
// isn't there as missing, then the disks in no bay; --json is the API's
// answer alone; set checks the file before sending and honors --dry-run.
func TestEnclosure(t *testing.T) {
	var saved *config.Enclosure
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/enclosure":
			json.NewEncoder(w).Encode(api.EnclosureView{Enclosure: saved})
		case "GET /api/v1/disks":
			json.NewEncoder(w).Encode(api.DiskList{Disks: []disks.Disk{
				{Name: "sda", ByID: "/dev/disk/by-id/wwn-0x5000dec0de000011", Model: "QEMU HARDDISK", SizeBytes: 8 << 30, Usage: &disks.Usage{Pool: "NASPool", Engine: "zfs", Role: "mirror"}},
				{Name: "vda", ByID: "/dev/disk/by-id/virtio-root", SizeBytes: 20 << 30, System: true},
				{Name: "sdq", ByID: "/dev/disk/by-id/wwn-0x5000dec0de000020", Model: "QEMU HARDDISK", SizeBytes: 8 << 30},
			}})
		case "POST /api/v1/enclosure":
			posts = append(posts, r.URL.Path)
			var e config.Enclosure
			json.NewDecoder(r.Body).Decode(&e)
			saved = &e
			w.Write([]byte(`{"ok":true}`))
		case "GET /api/v1/enclosure/models":
			json.NewEncoder(w).Encode(api.EnclosureModelList{Models: config.EnclosureModels()})
		case "POST /api/v1/enclosure/clear":
			posts = append(posts, r.URL.Path)
			saved = nil
			w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &client{http: srv.Client(), base: srv.URL}

	out, err := captureStdout(t, func() error { return cmdEnclosure(c, &printer{}) })
	if err != nil || !strings.Contains(out, "No enclosure has been drawn yet") {
		t.Fatalf("none: %v %q", err, out)
	}

	file := filepath.Join(t.TempDir(), "enclosure.toml")
	os.WriteFile(file, []byte(enclosureTOML), 0o600)
	out, err = captureStdout(t, func() error { return cmdEnclosureSet(c, &printer{}, file, "", true) })
	if err != nil || len(posts) != 0 || !strings.Contains(out, "Would save the enclosure (3 bays in 1 groups, 2 with a disk)") {
		t.Fatalf("--dry-run: %v, sent %v, printed %q", err, posts, out)
	}
	out, err = captureStdout(t, func() error { return cmdEnclosureSet(c, &printer{json: true}, file, "", false) })
	var said struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if err != nil || json.Unmarshal([]byte(out), &said) != nil || !said.OK || saved == nil || len(saved.Groups[0].Slots) != 3 {
		t.Fatalf("set --json: %v %q %+v", err, out, saved)
	}

	out, err = captureStdout(t, func() error { return cmdEnclosure(c, &printer{}) })
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"A layout of my own",
		"Front",
		"BAY    DISK                    MODEL          SIZE     USED FOR",
		"Bay 1  sda                     QEMU HARDDISK  8.0 GiB  NASPool · mirror",
		"Bay 2  wwn-0x5000dec0de000099  -              -        missing",
		"Bay 3  -                       -              -        empty",
		"In no bay",
		"vda   -              20.0 GiB  system",
		"sdq   QEMU HARDDISK  8.0 GiB   unused",
	} {
		if !strings.Contains(out, line+"\n") {
			t.Errorf("missing line %q in:\n%s", line, out)
		}
	}
	// --json: the API's answer and nothing else
	out, err = captureStdout(t, func() error { return cmdEnclosure(c, &printer{json: true}) })
	var v api.EnclosureView
	if err != nil || json.Unmarshal([]byte(out), &v) != nil || v.Enclosure == nil || v.Enclosure.Groups[0].Columns != 4 {
		t.Errorf("--json: %v %q", err, out)
	}

	// a file that isn't a layout never reaches the NAS
	posts = nil
	for name, body := range map[string]string{
		"a kernel name":  strings.Replace(enclosureTOML, "/dev/disk/by-id/wwn-0x5000dec0de000099", "/dev/sdb", 1),
		"a key it lacks": enclosureTOML + "\n[extra]\nx = 1\n",
		"not TOML":       "{",
	} {
		os.WriteFile(file, []byte(body), 0o600)
		if _, err := captureStdout(t, func() error { return cmdEnclosureSet(c, &printer{}, file, "", false) }); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := cmdEnclosureSet(c, &printer{}, "", "", false); err == nil || len(posts) != 0 {
		t.Errorf("no file: %v, sent %v", err, posts)
	}
	// standard input
	if e, err := readEnclosure("-", strings.NewReader(enclosureTOML)); err != nil || e.Groups[0].Slots[0].Label != "Bay 1" {
		t.Errorf("stdin: %v %+v", err, e)
	}

	out, _ = captureStdout(t, func() error { return cmdEnclosureClear(c, &printer{}, true) })
	if saved == nil || !strings.Contains(out, "Would remove") {
		t.Errorf("clear --dry-run: %q %+v", out, saved)
	}
	if _, err := captureStdout(t, func() error { return cmdEnclosureClear(c, &printer{}, false) }); err != nil || saved != nil {
		t.Errorf("clear: %v %+v", err, saved)
	}

	// the catalog of cases, and a case's layout saved with every bay empty
	posts = nil
	out, err = captureStdout(t, func() error { return cmdEnclosureModels(c, &printer{}) })
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"ID                    CASE                         BAYS",
		"jonsbo-n4             Jonsbo N4                    Hot-swap bays: 4, Bays: 2, 2.5-inch: 2",
		"jonsbo-n5             Jonsbo N5                    Backplane of 8: 8, Backplane of 4: 4, 2.5-inch: 4",
		"jonsbo-n6             Jonsbo N6                    Bays: 9",
		"ugreen-dxp4800-plus   UGREEN NASync DXP4800 Plus   3.5-inch bays: 4, M.2: 2",
		"ugreen-dxp480t-plus   UGREEN NASync DXP480T Plus   M.2: 4",
		"fractal-node-804      Fractal Design Node 804      Front cage: 4, Rear cage: 4, On the floor: 2, 2.5-inch: 2",
		"dell-r720xd-12        Dell R720xd, 12 bays         3.5-inch bays: 12, 2.5-inch at the back: 2",
		"supermicro-sc847      Supermicro SC847, 36 bays    Front bays: 24, Back bays: 12",
	} {
		if !strings.Contains(out, line+"\n") {
			t.Errorf("models: missing line %q in:\n%s", line, out)
		}
	}
	out, err = captureStdout(t, func() error { return cmdEnclosureModels(c, &printer{json: true}) })
	var ml api.EnclosureModelList
	if err != nil || json.Unmarshal([]byte(out), &ml) != nil || len(ml.Models) == 0 {
		t.Errorf("models --json: %v %q", err, out)
	}
	out, err = captureStdout(t, func() error { return cmdEnclosureSet(c, &printer{}, "", "jonsbo-n5", true) })
	if err != nil || len(posts) != 0 || saved != nil || !strings.Contains(out, "Would save the enclosure (Jonsbo N5, 16 bays in 3 groups, every bay empty)") {
		t.Errorf("set --model --dry-run: %v, sent %v, printed %q", err, posts, out)
	}
	out, err = captureStdout(t, func() error { return cmdEnclosureSet(c, &printer{}, "", "jonsbo-n5", false) })
	if err != nil || saved == nil || saved.Name != "Jonsbo N5" || len(saved.Groups) != 3 || saved.Groups[1].Slots[0].Label != "Bay 9" || saved.Groups[0].Slots[0].Disk != "" ||
		!strings.Contains(out, "Saved the enclosure: Jonsbo N5, 16 bays in 3 groups, every bay empty.") {
		t.Errorf("set --model: %v %q %+v", err, out, saved)
	}
	posts = nil
	if err := cmdEnclosureSet(c, &printer{}, "", "jonsbo-n99", false); err == nil || !strings.Contains(err.Error(), "pkr enclosure models") || len(posts) != 0 {
		t.Errorf("an unknown case: %v, sent %v", err, posts)
	}
	os.WriteFile(file, []byte(enclosureTOML), 0o600)
	if err := cmdEnclosureSet(c, &printer{}, file, "jonsbo-n5", false); err == nil || !strings.Contains(err.Error(), "pkr enclosure models") || len(posts) != 0 {
		t.Errorf("a file and a model: %v, sent %v", err, posts)
	}
}
