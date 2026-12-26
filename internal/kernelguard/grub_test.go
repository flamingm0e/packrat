package kernelguard

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"packrat/internal/platform"
	"packrat/internal/sys"
)

const (
	d118 = "6.12.118+deb13-amd64"
	d121 = "6.12.121+deb13-amd64"
	d122 = "6.12.122+deb13-amd64"
	uuid = "b1088dec-0364-4f31-a97f-82da2e5da011"
)

// The Debian dev VM's grub.cfg: two kernels, GRUB_DEFAULT=0.
func TestParseDebianGRUB(t *testing.T) {
	b, err := os.ReadFile("testdata/grub-debian.cfg")
	if err != nil {
		t.Fatal(err)
	}
	menu, def := parseGRUB(string(b))
	if def != "0" {
		t.Errorf("default = %q", def)
	}
	if len(menu) != 3 || menu[0].kernel != d121 || !menu[1].sub || len(menu[1].children) != 4 || menu[2].id != "uefi-firmware" {
		t.Fatalf("menu = %+v", menu)
	}
	if e := resolveGRUB(menu, "0"); e == nil || e.kernel != d121 {
		t.Errorf("0 = %+v", e)
	}
	pin := grubPin(menu, d118)
	if pin != "gnulinux-advanced-"+uuid+">gnulinux-"+d118+"-advanced-"+uuid {
		t.Errorf("pin = %q", pin)
	}
	if e := resolveGRUB(menu, pin); e == nil || e.kernel != d118 {
		t.Errorf("pin resolves to %+v", e)
	}
	for def, want := range map[string]string{
		"1>2": d118, "1>0": d121, "Advanced options for Debian GNU/Linux>Debian GNU/Linux, with Linux " + d118: d118,
		"gnulinux-gone": d121, // no such entry: GRUB boots the first
	} {
		if e := resolveGRUB(menu, def); e == nil || e.kernel != want {
			t.Errorf("%s → %+v, want %s", def, e, want)
		}
	}
	if e := resolveGRUB(menu, "1"); e != nil {
		t.Errorf("a submenu as the default isn't a kernel: %+v", e)
	}
	if w := grubWords(`menuentry 'It'\''s "x"' --class os $menuentry_id_option 'id-1' {`); len(w) != 7 || w[1] != `It's "x"` || w[5] != "id-1" {
		t.Errorf("words = %q", w)
	}
}

// debianCfg is what update-grub makes for these kernels (newest first,
// in the Advanced options submenu) and a default.
func debianCfg(def string, kernels ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "if [ \"${next_entry}\" ] ; then\n   set default=\"${next_entry}\"\nelse\n   set default=%q\nfi\n", def)
	fmt.Fprintf(&b, "menuentry 'Debian GNU/Linux' --class debian $menuentry_id_option 'gnulinux-simple-%s' {\n\tlinux\t/boot/vmlinuz-%s root=x ro\n}\n", uuid, kernels[0])
	fmt.Fprintf(&b, "submenu 'Advanced options for Debian GNU/Linux' $menuentry_id_option 'gnulinux-advanced-%s' {\n", uuid)
	for _, k := range kernels {
		fmt.Fprintf(&b, "\tmenuentry 'Debian GNU/Linux, with Linux %s' $menuentry_id_option 'gnulinux-%s-advanced-%s' {\n\t\tlinux\t/boot/vmlinuz-%s root=x ro\n\t}\n", k, k, uuid, k)
		fmt.Fprintf(&b, "\tmenuentry 'Debian GNU/Linux, with Linux %s (recovery mode)' $menuentry_id_option 'gnulinux-%s-recovery-%s' {\n\t\tlinux\t/boot/vmlinuz-%s root=x ro single\n\t}\n", k, k, uuid, k)
	}
	b.WriteString("}\n")
	return b.String()
}

// grubFake regenerates grub.cfg on update-grub, as Debian's does: the
// kernels installed, newest first, and GRUB_DEFAULT from /etc/default/grub
// (userDefault) unless Packrat's drop-in sets it.
type grubFake struct {
	*sys.Fake
	kernels     *[]string
	userDefault string
}

var grubDefaultLine = regexp.MustCompile(`(?m)^GRUB_DEFAULT="(.*)"$`)

func (h *grubFake) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := h.Fake.Run(ctx, name, args...)
	if name == "update-grub" && err == nil {
		def := h.userDefault
		if m := grubDefaultLine.FindStringSubmatch(h.Written[sys.GrubDropIn]); m != nil {
			def = m[1]
		}
		h.Written[platform.GRUBConfig] = debianCfg(def, *h.kernels...)
	}
	return out, err
}

// debianSetup: the Debian dev VM with ZFS from DKMS for 118 and 121;
// running 121.
func debianSetup(managing bool, kernels ...string) (*Guard, *grubFake, kv) {
	ks := append([]string{}, kernels...)
	f := &sys.Fake{Dir: "testdata", Files: map[string]string{"/proc/sys/kernel/osrelease": "osrelease-d121"},
		Globs:    map[string][]string{},
		Exit:     map[string]int{},
		Written:  map[string]string{platform.GRUBConfig: debianCfg("0", ks...)},
		Commands: map[string]string{"zfs version": "zfs-version.txt", "dkms status zfs": "dkms.txt", "update-grub": ""}}
	for _, k := range ks {
		f.Globs["/boot/vmlinuz-*"] = append(f.Globs["/boot/vmlinuz-*"], "/boot/vmlinuz-"+k)
	}
	h := &grubFake{Fake: f, kernels: &ks, userDefault: "0"}
	store := kv{}
	g := &Guard{Host: h, Platform: platform.Info{Family: platform.FamilyDebian}, KV: store,
		ZFSInUse: func(context.Context) bool { return true }, Managing: func() bool { return managing },
		Now: func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }}
	return g, h, store
}

// zfsFor gives a kernel a working ZFS module (or none).
func zfsFor(f *sys.Fake, k string, ok bool) {
	vm, ver := "modinfo -k "+k+" -F vermagic zfs", "modinfo -k "+k+" -F version zfs"
	if !ok {
		f.Commands[vm], f.Exit[vm] = "empty", 1
		delete(f.Commands, ver)
		return
	}
	delete(f.Exit, vm)
	f.Commands[vm], f.Commands[ver] = "vermagic-"+k+".txt", "version.txt"
}

func updateGrubCalls(f *sys.Fake) int {
	n := 0
	for _, c := range f.Calls {
		if c == "update-grub" {
			n++
		}
	}
	return n
}

func TestDebianHealthy(t *testing.T) {
	g, h, _ := debianSetup(true, d121, d118)
	zfsFor(h.Fake, d121, true)
	zfsFor(h.Fake, d118, true)
	r, err := g.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "ok" || !r.Kernels[0].Default || r.Kernels[0].Version != d121 || updateGrubCalls(h.Fake) != 0 {
		t.Fatalf("report = %+v, calls %v", r, h.Calls)
	}
}

// apt installs 122; DKMS fails for it. update-grub made it GRUB's first
// entry, so Packrat pins 121, then takes the pin away once 122 has ZFS.
func TestDebianNewKernelPinnedThenUnpinned(t *testing.T) {
	g, h, store := debianSetup(true, d122, d121, d118)
	zfsFor(h.Fake, d122, false)
	zfsFor(h.Fake, d121, true)
	zfsFor(h.Fake, d118, true)
	r, err := g.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "protected" || !strings.Contains(r.Message, "kept "+d121) {
		t.Fatalf("report = %s: %s", r.State, r.Message)
	}
	pin := `GRUB_DEFAULT="gnulinux-advanced-` + uuid + `>gnulinux-` + d121 + `-advanced-` + uuid + `"`
	if !strings.Contains(h.Written[sys.GrubDropIn], pin) || updateGrubCalls(h.Fake) != 1 {
		t.Fatalf("drop-in = %q, calls %v", h.Written[sys.GrubDropIn], h.Calls)
	}
	if now, _ := g.grubDefault(); now != d121 || store["kernel_guard_held"] != d122 || !strings.Contains(r.Actions[0].What, "update-grub") {
		t.Errorf("default %s, store %v, actions %+v", now, store, r.Actions)
	}
	r, _ = g.Check(context.Background())
	if r.State != "waiting" || updateGrubCalls(h.Fake) != 1 {
		t.Errorf("waiting: %s: %s", r.State, r.Message)
	}
	zfsFor(h.Fake, d122, true)
	r, _ = g.Check(context.Background())
	if r.State != "ok" || !r.Kernels[0].Default || r.Kernels[0].Version != d122 || store["kernel_guard_held"] != "" {
		t.Fatalf("after the module: %s %+v %v", r.State, r.Kernels[0], store)
	}
	if strings.Contains(h.Written[sys.GrubDropIn], "GRUB_DEFAULT") || updateGrubCalls(h.Fake) != 2 {
		t.Errorf("the pin is taken away: %q", h.Written[sys.GrubDropIn])
	}
}

// While 121 is pinned, 123 arrives and builds fine (122 never does):
// the newest working kernel becomes the default, not the stuck one.
func TestDebianNewerWorkingKernelReplacesThePin(t *testing.T) {
	g, h, store := debianSetup(true, d122, d121)
	zfsFor(h.Fake, d122, false)
	zfsFor(h.Fake, d121, true)
	g.Check(context.Background()) //nolint:errcheck
	d123 := "6.12.123+deb13-amd64"
	*h.kernels = append([]string{d123}, *h.kernels...)
	h.Globs["/boot/vmlinuz-*"] = append(h.Globs["/boot/vmlinuz-*"], "/boot/vmlinuz-"+d123)
	h.Written[platform.GRUBConfig] = debianCfg(grubDefaultLine.FindStringSubmatch(h.Written[sys.GrubDropIn])[1], *h.kernels...) // the kernel's own update-grub
	zfsFor(h.Fake, d123, true)
	r, _ := g.Check(context.Background())
	if r.State != "ok" || r.Kernels[0].Version != d123 || !r.Kernels[0].Default || store["kernel_guard_held"] != "" {
		t.Fatalf("%s: %s %+v", r.State, r.Message, r.Kernels)
	}
	if strings.Contains(h.Written[sys.GrubDropIn], "GRUB_DEFAULT") {
		t.Errorf("unpinned: %q", h.Written[sys.GrubDropIn])
	}
}

// The owner's GRUB_DEFAULT boots 121: unpinning
// wouldn't boot 122, so 122 is pinned by its entry.
func TestDebianUserDefaultKeepsAPin(t *testing.T) {
	g, h, _ := debianSetup(true, d122, d121)
	zfsFor(h.Fake, d122, false)
	zfsFor(h.Fake, d121, true)
	g.Check(context.Background()) //nolint:errcheck
	h.userDefault = "1>2"         // 121, not 122
	zfsFor(h.Fake, d122, true)
	r, _ := g.Check(context.Background())
	if r.State != "ok" || !r.Kernels[0].Default || !strings.Contains(h.Written[sys.GrubDropIn], "gnulinux-"+d122+"-advanced") {
		t.Errorf("%s: %s, drop-in %q", r.State, r.Message, h.Written[sys.GrubDropIn])
	}
}

func TestDebianReadOnlyHint(t *testing.T) {
	g, h, _ := debianSetup(false, d122, d121)
	zfsFor(h.Fake, d122, false)
	zfsFor(h.Fake, d121, true)
	r, _ := g.Check(context.Background())
	if r.State != "at-risk" || !strings.Contains(r.Message, `GRUB_DEFAULT="gnulinux-advanced-`+uuid+`>gnulinux-`+d121) || updateGrubCalls(h.Fake) != 0 {
		t.Errorf("%s: %s", r.State, r.Message)
	}
}

func TestDebianSavedEntryAndUnreadable(t *testing.T) {
	g, h, _ := debianSetup(true, d121, d118)
	zfsFor(h.Fake, d121, true)
	zfsFor(h.Fake, d118, true)
	h.Written[platform.GRUBConfig] = debianCfg("${saved_entry}", d121, d118)
	h.Written[platform.GRUBEnv] = "# GRUB Environment Block\nsaved_entry=gnulinux-advanced-" + uuid + ">gnulinux-" + d118 + "-advanced-" + uuid + "\n"
	r, _ := g.Observe(context.Background())
	if r.Kernels[1].Version != d118 || !r.Kernels[1].Default {
		t.Errorf("saved_entry: %+v", r.Kernels)
	}
	delete(h.Written, platform.GRUBConfig)
	r, err := g.Observe(context.Background())
	if err != nil || r.State != "unsupported" || !strings.Contains(r.Message, "can't tell which kernel GRUB boots") {
		t.Errorf("no grub.cfg: %v %s: %s", err, r.State, r.Message)
	}
}
