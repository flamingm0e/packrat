package tools

import (
	"context"
	"strings"
	"testing"

	"packrat/internal/platform"
)

var fedora45 = platform.Info{ID: "fedora", Family: platform.FamilyEL, VersionID: "45", Supported: true}

const fedKernel = "7.3.8-300.fc45.x86_64"

// Phase 9: every step Fedora's Storage tools run is allowed, none uses
// EPEL or CRB (Fedora has neither), OpenZFS comes from its Fedora
// repository, and mergerfs from the newest Fedora RPM upstream has.
func TestFedoraStepsAreAllowed(t *testing.T) {
	for _, c := range catalog {
		steps := fedora45.ToolSteps(c.key, fedKernel)
		if steps == nil {
			t.Errorf("%s: no Fedora steps", c.key)
		}
		for _, s := range steps {
			line := strings.Join(s, " ")
			if strings.Contains(line, "epel-release") || strings.Contains(line, "crb") || strings.Contains(line, "kernel-modules-") {
				t.Errorf("%s: %s (not on Fedora)", c.key, line)
			}
			if err := unitAllowed(s); err != nil {
				t.Errorf("%s: %v: %v", c.key, s, err)
			}
		}
	}
	all := ""
	for _, s := range fedora45.ToolSteps("zfs", fedKernel) {
		all += strings.Join(s, " ") + "\n"
	}
	if !strings.Contains(all, "dnf install -y https://zfsonlinux.org/fedora/zfs-release-3-2.fc45.noarch.rpm\n") {
		t.Errorf("zfs:\n%s", all)
	}
	if u := fedora45.ToolURL("mergerfs", platform.MergerfsVersion); !strings.HasSuffix(u, ".fc44.x86_64.rpm") {
		t.Errorf("mergerfs on 45 = %s", u)
	}
	f43 := fedora45
	f43.VersionID = "43"
	if u := f43.ToolURL("mergerfs", platform.MergerfsVersion); !strings.HasSuffix(u, ".fc43.x86_64.rpm") {
		t.Errorf("mergerfs on 43 = %s", u)
	}
	if steps := fedora45.InstallSteps("restic"); len(steps) != 1 {
		t.Errorf("restic needs no EPEL on Fedora: %v", steps)
	}
	if fedora45.DistroName() != "Fedora" || strings.Contains(fedora45.ToolSource("zfs"), "EPEL") {
		t.Errorf("names: %q %q", fedora45.DistroName(), fedora45.ToolSource("zfs"))
	}
}

// Fedora Cloud has no firewalld: installing Docker doesn't restart it
// (systemctl failed the job: "Unit firewalld.service not found").
func TestDockerWithoutFirewalld(t *testing.T) {
	m, f := rig(t)
	m.Platform = fedora45
	f.ModTimes = nil
	pl, err := m.Plan(context.Background(), Request{Install: []string{"docker"}})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(pl.Commands, "\n")
	if strings.Contains(all, "try-restart firewalld") || !strings.Contains(all, "dnf install -y iptables-nft") {
		t.Errorf("commands:\n%s", all)
	}
}

// On a Fedora with updates waiting, the review warns to update first: a
// kernel the tools pulled in got no initramfs on a fresh Fedora 45
// (dracut failed: zstd and libzstd didn't match). Up to date: no warning.
func TestFedoraBehindWarns(t *testing.T) {
	m, f := rig(t)
	m.Platform = fedora45
	f.Commands["dnf -q check-update"] = "fedora-check-update.txt"
	if f.Exit == nil {
		f.Exit = map[string]int{}
	}
	f.Exit["dnf -q check-update"] = 100
	pl, err := m.Plan(context.Background(), Request{Install: []string{"smart"}})
	if err != nil {
		t.Fatal(err)
	}
	if w := strings.Join(pl.Warnings, " "); !strings.Contains(w, "This Fedora has 4 updates waiting") || !strings.Contains(w, "Update first") {
		t.Errorf("warnings = %q", pl.Warnings)
	}
	f.Commands["dnf -q check-update"] = "empty"
	delete(f.Exit, "dnf -q check-update")
	if pl, _ := m.Plan(context.Background(), Request{Install: []string{"smart"}}); strings.Contains(strings.Join(pl.Warnings, " "), "updates waiting") {
		t.Errorf("up to date, warned: %q", pl.Warnings)
	}
	m.Platform = el10 // AlmaLinux: not asked
	f.Commands["dnf -q check-update"] = "fedora-check-update.txt"
	f.Exit["dnf -q check-update"] = 100
	if pl, _ := m.Plan(context.Background(), Request{Install: []string{"smart"}}); strings.Contains(strings.Join(pl.Warnings, " "), "updates waiting") {
		t.Errorf("EL10 warned: %q", pl.Warnings)
	}
}
