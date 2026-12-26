package updates

import (
	"os"
	"strings"
	"testing"
)

// dnf5 (Fedora 45, recorded on the Fedora dev VM after
// dev/vm/scenarios/fedora-updates.sh): its check-update has an "Upgrades"
// heading, its advisories are one table (ID, type, severity, package,
// issued), and its history has no | columns.
func TestParseDnf5(t *testing.T) {
	read := func(f string) string {
		b, err := os.ReadFile("testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	pk := parseCheckUpdate(read("fedora-check-update.txt"))
	if len(pk) != 4 || pk[0].Name != "c-ares" || pk[0].Arch != "x86_64" || pk[0].To != "1.34.9-1.fc45" || pk[0].Repo != "updates" {
		t.Errorf("check-update = %+v", pk)
	}
	adv := parseUpdateInfo(read("fedora-updateinfo.txt"))
	if a := adv["sqlite-libs.x86_64"]; len(a) != 1 || a[0].ID != "FEDORA-2026-4a1f77f0d2" || a[0].Kind != "security" || a[0].Severity != "Important" {
		t.Errorf("sqlite-libs = %+v", a)
	}
	if len(adv) != 4 || adv["curl.x86_64"][0].Severity != "Low" {
		t.Errorf("advisories = %+v", adv)
	}
	if n := parseHistory(read("fedora-history.txt")); n != 10 {
		t.Errorf("history = %d", n)
	}
	// a dnf5 advisory without a severity, and a bug fix
	adv = parseUpdateInfo("FEDORA-2026-30581e33eb security None rsync-3.5.2-2.fc45.x86_64 2026-11-08 17:08:59\nFEDORA-2026-aaaaaaaaaa bugfix None jq-1.8.1-2.fc45.x86_64 2026-11-08 17:08:59\n")
	if a := adv["rsync.x86_64"]; len(a) != 1 || a[0].Kind != "security" {
		t.Errorf("rsync = %+v", a)
	}
	if a := adv["jq.x86_64"]; len(a) != 1 || a[0].Kind != "bugfix" {
		t.Errorf("jq = %+v", a)
	}
}

// Fedora: zfs-dkms conflicts with kernels newer than OpenZFS supports, so
// dnf skips them ("Skipping packages with conflicts"); Packrat shows them
// held back, never counted or selected. kernel-headers isn't held.
func TestHoldKernels(t *testing.T) {
	limit := zfsKernelLimit("kernel-devel < 4.18\nkernel-devel > 7.3.999\nkernel-uname-r < 4.18\nkernel-uname-r > 7.3.999\n")
	if limit != "7.3.999" {
		t.Fatalf("limit = %q", limit)
	}
	pk := []Package{
		{Name: "kernel-core", To: "7.4.0-0.rc6.261210g07aa4b02beee.49.fc46", Group: "kernel"},
		{Name: "kernel-devel-matched", To: "7.4.0-0.rc6.261210g07aa4b02beee.49.fc46", Group: "kernel"},
		{Name: "kernel-headers", To: "7.4.0-0.rc6.fc46", Group: "kernel"},
		{Name: "kernel-core", To: "7.3.9-300.fc45", Group: "kernel"},
		{Name: "curl", To: "8.21.0-13.fc45", Group: "security", Advisories: []Advisory{{ID: "F", Kind: "security"}}},
	}
	holdKernels(pk, limit)
	for i, want := range []bool{true, true, false, false, false} {
		if pk[i].Held != want {
			t.Errorf("%s %s held = %v", pk[i].Name, pk[i].To, pk[i].Held)
		}
	}
	if !strings.Contains(pk[0].Note, "kernels up to 7.3") {
		t.Errorf("note = %q", pk[0].Note)
	}
	c := &Check{Packages: pk}
	if sel := selected(c, "system"); len(sel) != 3 {
		t.Errorf("selected = %+v", sel)
	}
	holdKernels(pk[3:4], "") // no zfs-dkms: nothing held
	if pk[3].Held {
		t.Error("held without a limit")
	}
}
