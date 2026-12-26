package updates

import (
	"context"
	"slices"
	"strings"
	"testing"

	"packrat/internal/platform"
	"packrat/internal/sys"
)

var fedora45 = platform.Info{ID: "fedora", VersionID: "45", PrettyName: "Fedora Linux 45", Family: platform.FamilyEL, Supported: true}

// fedoraRig: the Fedora dev VM after dev/vm/scenarios/fedora-updates.sh,
// with a test repository offering pkrdemo-new (obsoletes the installed
// pkrdemo-old) and kernels 7.3.9 (OpenZFS supports it) and 7.4.1 (it
// doesn't: zfs-dkms conflicts with kernel-uname-r > 7.3.999).
func fedoraRig(t *testing.T) (*Manager, *sys.Fake) {
	t.Helper()
	m, f := rig(t)
	m.Platform = fedora45
	f.Stderr = map[string]string{}
	aborted := "Operation aborted by the user."
	for _, sec := range []bool{false, true} {
		file := map[bool]string{false: "fedora-resolve.txt", true: "fedora-resolve-security.txt"}[sec]
		for _, mode := range [][2]bool{{false, false}, {true, false}, {false, true}} {
			k := "dnf " + strings.Join(sys.Dnf5ResolveArgs(sec, mode[0], mode[1]), " ")
			f.Commands[k], f.Exit[k], f.Stderr[k] = file, 1, aborted
		}
	}
	f.Commands["dnf -q updateinfo list --updates"] = "fedora-updateinfo-resolve.txt"
	f.Commands["rpm -qa --qf "+sys.RPMQueryFormat] = "fedora-rpm.txt"
	f.Commands["rpm -q --conflicts zfs-dkms"] = "fedora-zfs-conflicts.txt"
	return m, f
}

func pkg(ps []Package, name, to string) *Package {
	for i := range ps {
		if ps[i].Name == name && ps[i].To == to {
			return &ps[i]
		}
	}
	return nil
}

func TestParseTransactionDnf5(t *testing.T) {
	tx := parseTransaction(readFixture(t, "fedora-resolve.txt"))
	if len(tx.Packages) != 7 || len(tx.Removes) != 1 || len(tx.Skipped) != 1 {
		t.Fatalf("transaction = %+v", tx)
	}
	if p := pkg(tx.Packages, "curl", "8.21.0-13.fc45"); p == nil || p.From != "8.21.0-6.fc45" || p.Repo != "updates" {
		t.Errorf("curl = %+v", p)
	}
	if p := pkg(tx.Packages, "docker-ce-cli", "1:29.10.2-1.fc45"); p == nil || p.From != "1:29.10.1-1.fc45" {
		t.Errorf("docker-ce-cli keeps its epoch: %+v", p)
	}
	if p := pkg(tx.Packages, "pkrdemo-new", "2.0-300.fc45"); p == nil || p.From != "" || p.Note != "replaces pkrdemo-old" {
		t.Errorf("pkrdemo-new = %+v", p)
	}
	if r := tx.Removes[0]; r.Name != "pkrdemo-old" || r.From != "1.0-300.fc45" || !r.Remove || r.Note != "replaced by pkrdemo-new" {
		t.Errorf("removed = %+v", r)
	}
	if s := tx.Skipped[0]; s.Name != "kernel-core" || s.To != "7.4.1-300.fc45" || !s.Held {
		t.Errorf("skipped = %+v", s)
	}
	if tx := parseTransaction("Nothing to do.\n"); len(tx.Packages)+len(tx.Removes)+len(tx.Skipped) != 0 {
		t.Errorf("nothing = %+v", tx)
	}
	// dnf5's removal sections
	tx = parseTransaction("Package Arch Version Repository Size\nRemoving dependent packages:\n oldlib x86_64 0:2.1-1.fc45 @System 1.0 MiB\n")
	if len(tx.Removes) != 1 || tx.Removes[0].From != "2.1-1.fc45" || tx.Removes[0].To != "" || !tx.Removes[0].Remove {
		t.Errorf("removing = %+v", tx)
	}
}

// The review is dnf's resolved transaction: the obsoleting package and
// the package it replaces are listed (#176), and the kernel OpenZFS
// supports is offered while the newest, which it doesn't, is held back
// (#180).
func TestFedoraCheckIsTheResolvedTransaction(t *testing.T) {
	m, f := fedoraRig(t)
	c, err := m.Check(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(f.Calls, func(s string) bool { return strings.Contains(s, "check-update") }) {
		t.Errorf("asked check-update: %q", f.Calls)
	}
	if !c.Resolved || c.Kernel != "7.3.9-300.fc45" {
		t.Errorf("check = %+v", c)
	}
	k := pkg(c.Packages, "kernel-core", "7.3.9-300.fc45")
	if k == nil || k.Held || k.Group != "kernel" || k.From != "7.3.8-300.fc45" {
		t.Errorf("compatible kernel = %+v", k)
	}
	if h := pkg(c.Packages, "kernel-core", "7.4.1-300.fc45"); h == nil || !h.Held || !strings.Contains(h.Note, "kernels up to 7.3") {
		t.Errorf("held kernel = %+v", h)
	}
	if n := pkg(c.Packages, "pkrdemo-new", "2.0-300.fc45"); n == nil || n.Note != "replaces pkrdemo-old" {
		t.Errorf("obsoleting = %+v", n)
	}
	if o := pkg(c.Packages, "pkrdemo-old", ""); o == nil || !o.Remove || o.From != "1.0-300.fc45" {
		t.Errorf("obsoleted = %+v", o)
	}
	sys0 := selected(c, "system")
	if len(sys0) != 8 || pkg(sys0, "kernel-core", "7.4.1-300.fc45") != nil {
		t.Errorf("system selection = %d %+v", len(sys0), sys0)
	}
	// security: dnf's --security transaction, not the system one filtered
	sec := selected(c, "security")
	if len(sec) != 4 || pkg(sec, "pkrdemo-new", "2.0-300.fc45") != nil || c.Security != 4 {
		t.Errorf("security selection = %d %+v (security %d)", len(sec), sec, c.Security)
	}
	// a real failure isn't a declined transaction
	k1 := "dnf " + strings.Join(sys.Dnf5ResolveArgs(false, false, false), " ")
	f.Stderr[k1] = "Failed to download metadata for repository \"updates\""
	if _, err := m.Check(context.Background(), false); err == nil {
		t.Error("a failing dnf is a check")
	}
}

// After the job's refresh, the recheck resolves with the metadata just
// downloaded (the upgrade uses it too: cacheonly=metadata) and refuses
// when the transaction changed, a replacement included (#176).
func TestFedoraStillReviewed(t *testing.T) {
	m, f := fedoraRig(t)
	setupJobs(t, m)
	ctx := context.Background()
	f.Commands["dnf "+strings.Join(sys.Dnf5ResolveArgs(false, true, false), " ")] = "fedora-resolve-no-obsolete.txt"
	pl, err := m.Plan(ctx, Request{What: "system"})
	if err != nil {
		t.Fatal(err)
	}
	f.Calls = nil
	err = m.StillReviewed(ctx, "system", pl.Revision)
	if !slices.Contains(f.Calls, "dnf -q upgrade --assumeno --setopt=cacheonly=metadata") {
		t.Errorf("the recheck doesn't use the downloaded metadata: %q", f.Calls)
	}
	if err == nil || !strings.Contains(err.Error(), "pkrdemo-new 2.0-300.fc45 is new") || !strings.Contains(err.Error(), "pkrdemo-old is now removed (replaced by pkrdemo-new)") {
		t.Errorf("a new replacement: %v", err)
	}
	if got := m.UpgradeCmd(false); strings.Join(got, " ") != "dnf upgrade -y --setopt=cacheonly=metadata" {
		t.Errorf("upgrade = %q", got)
	}
}

func TestFedoraEmptySecurityAndKernelRemoval(t *testing.T) {
	m, f := fedoraRig(t)
	ctx := context.Background()
	for k := range f.Commands {
		if strings.Contains(k, "--security") {
			f.Commands[k] = "empty"
			f.Exit[k] = 0
		}
	}
	c, e := m.Check(ctx, false)
	if e != nil {
		t.Fatal(e)
	}
	fresh := len(selected(c, "security"))
	m.last = nil
	if fresh != 0 || len(selected(m.Last(), "security")) != 0 {
		t.Fatal("security selection grew after restarting")
	}
	tx := parseTransaction("Installing:\n kernel-core x86_64 0:7.3.9 updates 1 MiB\nRemoving:\n kernel-core x86_64 0:7.3.1 @System 1 MiB\n")
	if len(tx.Removes) != 1 {
		t.Fatal(tx.Removes)
	}
	for _, p := range build(append(tx.Packages, tx.Removes...), nil, parseRPM("kernel-core|x86_64|7.3.1\nkernel-core|x86_64|7.3.8\n")) {
		if p.Remove && !strings.HasSuffix(p.From, "7.3.1") {
			t.Fatalf("wrong kernel removal: %+v", p)
		}
	}
}
