package updates

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Package is one package an update would change.
type Package struct {
	Name       string     `json:"name"`
	Arch       string     `json:"arch"`
	From       string     `json:"from,omitempty"` // installed version ("" = new, such as a kernel)
	To         string     `json:"to"`
	Repo       string     `json:"repo"`
	Group      string     `json:"group"` // kernel, security, other
	Advisories []Advisory `json:"advisories,omitempty"`
	Note       string     `json:"note,omitempty"` // what else happens: a service restarts
	// Remove: the update removes it (From is the version installed): dnf
	// removes it, or another package replaces it (Note says which).
	Remove bool `json:"remove,omitempty"`
	// Held: the package manager won't install it (a kernel newer than
	// OpenZFS supports: zfs-dkms conflicts with it, so dnf skips it). It's
	// listed, but never part of an install.
	Held bool `json:"held,omitempty"`
}

// Advisory is an erratum that covers a package.
type Advisory struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`               // security, bugfix, enhancement, newpackage
	Severity string `json:"severity,omitempty"` // Critical, Important, Moderate, Low (security)
}

// Security reports whether any advisory of the package is a security fix.
func (p Package) Security() bool {
	for _, a := range p.Advisories {
		if a.Kind == "security" {
			return true
		}
	}
	return false
}

// parseCheckUpdate reads `dnf -q check-update`: "name.arch  evr  repo",
// where a long name may stand alone on its line with the rest on the
// next. The "Obsoleting Packages" section is not an update list.
func parseCheckUpdate(out string) []Package {
	var pk []Package
	var carry string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "Obsoleting") || strings.HasPrefix(l, "Security:") {
			break
		}
		f := strings.Fields(l)
		if carry != "" {
			f = append([]string{carry}, f...)
			carry = ""
		}
		switch len(f) {
		case 1:
			if strings.Contains(f[0], ".") && !strings.HasPrefix(l, " ") {
				carry = f[0]
			}
			continue
		case 3:
		default:
			continue
		}
		dot := strings.LastIndex(f[0], ".")
		if dot <= 0 {
			continue
		}
		pk = append(pk, Package{Name: f[0][:dot], Arch: f[0][dot+1:], To: f[1], Repo: f[2]})
	}
	return pk
}

var (
	reAdvisory = regexp.MustCompile(`^(\S+)\s+(\S+)\s+(\S+)\s*$`)
	// dnf5 (Fedora): ID, type, severity, package, issued date and time
	reAdvisory5 = regexp.MustCompile(`^(\S+)\s+(security|bugfix|enhancement|newpackage|unspecified)\s+(\S+)\s+(\S+)\s+\d{4}-\d\d-\d\d \d\d:\d\d(?::\d\d)?\s*$`)
)

// parseUpdateInfo reads `dnf -q updateinfo list --updates`, as dnf4
// prints it ("ALSA-2026:9102  Important/Sec.  openssl-1:3.2.2-19.el10_3.x86_64")
// or dnf5 ("FEDORA-2026-1d60977d78 security Moderate c-ares-1.34.9-1.fc45.x86_64 2026-11-19 20:50:29").
// It returns the advisories by "name.arch".
func parseUpdateInfo(out string) map[string][]Advisory {
	m := map[string][]Advisory{}
	for _, l := range strings.Split(out, "\n") {
		g := reAdvisory.FindStringSubmatch(l)
		if g5 := reAdvisory5.FindStringSubmatch(l); g5 != nil {
			// dnf5: as dnf4's "<Severity>/Sec." for a security advisory
			t := g5[2]
			if t == "security" {
				sev := g5[3]
				if sev == "None" || sev == "" {
					sev = "Unknown"
				}
				t = sev + "/Sec."
			}
			g = []string{l, g5[1], t, g5[4]}
		}
		if g == nil {
			continue
		}
		a := Advisory{ID: g[1]}
		switch t := g[2]; {
		case strings.HasSuffix(t, "/Sec."):
			a.Kind, a.Severity = "security", strings.TrimSuffix(t, "/Sec.")
		case t == "bugfix" || t == "enhancement" || t == "newpackage" || t == "security":
			a.Kind = t
		default:
			continue
		}
		name, arch, ok := splitNEVRA(g[3])
		if !ok {
			continue
		}
		k := name + "." + arch
		dup := false
		for _, x := range m[k] {
			dup = dup || x.ID == a.ID
		}
		if !dup {
			m[k] = append(m[k], a)
		}
	}
	return m
}

// splitNEVRA splits name-[epoch:]version-release.arch.
func splitNEVRA(s string) (name, arch string, ok bool) {
	dot := strings.LastIndex(s, ".")
	if dot <= 0 {
		return "", "", false
	}
	arch, rest := s[dot+1:], s[:dot]
	i := strings.LastIndex(rest, "-")
	if i <= 0 {
		return "", "", false
	}
	j := strings.LastIndex(rest[:i], "-")
	if j <= 0 {
		return "", "", false
	}
	return rest[:j], arch, true
}

// parseRPM reads `rpm -qa --qf '%{NAME}|%{ARCH}|%{EVR}\n'` into the
// newest installed version by "name.arch" (kernels are installed side
// by side).
func parseRPM(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(l), "|")
		if len(f) != 3 || f[0] == "" {
			continue
		}
		k := f[0] + "." + f[1]
		if old, ok := m[k]; !ok || newerEVR(f[2], old) {
			m[k] = f[2]
		}
	}
	return m
}

// newerEVR compares versions the way people expect (numbers as numbers,
// the epoch first): 1:3.2.2-19 > 1:3.2.2-16, 6.12.0-264.30.1 > 6.12.0-264.22.1.
func newerEVR(a, b string) bool {
	ea, va := epoch(a)
	eb, vb := epoch(b)
	if ea != eb {
		return ea > eb
	}
	pa, pb := fields(va), fields(vb)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, ex := strconv.Atoi(pa[i])
		y, ey := strconv.Atoi(pb[i])
		switch {
		case ex == nil && ey == nil && x != y:
			return x > y
		case (ex != nil || ey != nil) && pa[i] != pb[i]:
			return pa[i] > pb[i]
		}
	}
	return len(pa) > len(pb)
}

func epoch(v string) (int, string) {
	if e, rest, ok := strings.Cut(v, ":"); ok {
		n, _ := strconv.Atoi(e)
		return n, rest
	}
	return 0, v
}

func fields(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// short drops the release's distro tag for display: 3.2.2-19.el10_3 → 3.2.2-19.
func short(evr string) string {
	if _, rest, ok := strings.Cut(evr, ":"); ok {
		evr = rest
	}
	if i := strings.Index(evr, ".el"); i > 0 {
		return evr[:i]
	}
	return evr
}

func kernelPackage(name string) bool { return name == "kernel" || strings.HasPrefix(name, "kernel-") }

// kernelBuild: the packages of a kernel build (its image, modules and
// devel files), which zfs-dkms's limit holds back; not kernel-headers
// or kernel-tools, which userland uses.
func kernelBuild(name string) bool {
	if name == "kernel" {
		return true
	}
	for _, p := range []string{"kernel-core", "kernel-modules", "kernel-devel", "kernel-uki"} {
		if name == p || strings.HasPrefix(name, p+"-") {
			return true
		}
	}
	return false
}

var reZFSKernelLimit = regexp.MustCompile(`^kernel-uname-r\s*>\s*([0-9][0-9.]*)\s*$`)

// zfsKernelLimit reads `rpm -q --conflicts zfs-dkms`: OpenZFS conflicts
// with kernels above the newest it supports ("kernel-uname-r > 7.3.999").
// "" when it says nothing.
func zfsKernelLimit(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if m := reZFSKernelLimit.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			return m[1]
		}
	}
	return ""
}

// kernelAbove: a kernel package version ("7.4.0-0.rc6….fc46") is newer
// than limit ("7.3.999"), comparing the version's numbers.
func kernelAbove(evr, limit string) bool {
	v := evr
	if i := strings.Index(v, ":"); i >= 0 {
		v = v[i+1:]
	}
	v, _, _ = strings.Cut(v, "-")
	a, b := strings.Split(v, "."), strings.Split(limit, ".")
	for i := 0; i < len(a) || i < len(b); i++ {
		x, y := 0, 0
		if i < len(a) {
			x, _ = strconv.Atoi(a[i])
		}
		if i < len(b) {
			y, _ = strconv.Atoi(b[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// holdKernels marks the kernel packages newer than OpenZFS supports:
// dnf skips them ("Skipping packages with conflicts"), so they're
// listed as held back, and never selected.
func holdKernels(pk []Package, limit string) {
	if limit == "" {
		return
	}
	for i := range pk {
		if kernelBuild(pk[i].Name) && kernelAbove(pk[i].To, limit) {
			pk[i].Held = true
			short := strings.TrimSuffix(limit, ".999")
			pk[i].Note = "held back: newer than OpenZFS supports (kernels up to " + short + "); it installs once an OpenZFS update supports it"
		}
	}
}

// notes says what else an update does, for the packages people notice.
var notes = []struct{ prefix, note string }{
	{"samba", "SMB restarts: clients reconnect within seconds"},
	{"docker-ce", "Docker restarts its containers"},
	{"containerd", "Docker restarts its containers"},
	{"glibc", "services restart; a restart of the NAS is recommended"},
	{"systemd", "a restart of the NAS is recommended"},
	{"openssh-server", "SSH restarts; open sessions stay"},
	{"nfs-utils", "NFS restarts: clients wait and carry on"},
	{"zfs", "the ZFS module is rebuilt for each kernel"},
	{"kmod-zfs", "the ZFS module for the kernel"},
}

func noteFor(name string) string {
	for _, n := range notes {
		if name == n.prefix || strings.HasPrefix(name, n.prefix+"-") {
			return n.note
		}
	}
	return ""
}

// build combines the three readings into the update list, kernel first,
// then security, then the rest, each by name.
func build(updates []Package, adv map[string][]Advisory, installed map[string]string) []Package {
	out := make([]Package, 0, len(updates))
	for _, p := range updates {
		k := p.Name + "." + p.Arch
		p.Advisories = adv[k]
		// Preserve the exact version dnf replaces or removes.
		if p.From == "" {
			p.From = installed[k]
		}
		switch {
		case kernelPackage(p.Name):
			p.Group = "kernel"
		case p.Security():
			p.Group = "security"
		default:
			p.Group = "other"
		}
		if n := noteFor(p.Name); n != "" && !p.Remove {
			p.Note = strings.TrimPrefix(p.Note+"; "+n, "; ")
		}
		out = append(out, p)
	}
	rank := map[string]int{"kernel": 0, "security": 1, "other": 2}
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].Group] != rank[out[j].Group] {
			return rank[out[i].Group] < rank[out[j].Group]
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Transaction is dnf5's resolved upgrade (Fedora): what it installs or
// upgrades (Packages: with a From for an upgrade, a Note naming what an
// obsoleting package replaces), what it removes (Removes: removed, or
// replaced by another package), and what it skips (Skipped: a kernel
// zfs-dkms conflicts with, a package with broken dependencies).
type Transaction struct {
	Packages, Removes, Skipped []Package
}

// dnf5 transaction table sections, by heading prefix.
var dnf5Sections = []struct{ prefix, kind string }{
	{"Upgrading", "upgrade"}, {"Downgrading", "downgrade"}, {"Reinstalling", "reinstall"},
	{"Installing", "install"}, {"Removing", "remove"}, {"Skipping", "skip"},
}

// dnf5Version drops a zero epoch ("0:1.34.9-1.fc45"), as check-update does.
func dnf5Version(v string) string { return strings.TrimPrefix(v, "0:") }

// parseTransaction reads `dnf -q upgrade --assumeno` (dnf5): the table of
// "Upgrading:", "Installing:" (and "Installing dependencies:"),
// "Removing…:", "Skipping packages with …:" sections, each row
// " name arch [epoch:]version repo size unit", an upgraded or obsoleted
// package under it as "   replacing name arch version repo size unit".
func parseTransaction(out string) Transaction {
	var t Transaction
	kind := ""
	for _, l := range strings.Split(out, "\n") {
		if l == "" || l[0] != ' ' {
			kind = ""
			if h, ok := strings.CutSuffix(strings.TrimSpace(l), ":"); ok {
				for _, s := range dnf5Sections {
					if strings.HasPrefix(h, s.prefix) {
						kind = s.kind
						break
					}
				}
			}
			continue
		}
		f := strings.Fields(l)
		if kind == "" || len(f) < 4 {
			continue
		}
		if f[0] == "replacing" {
			if len(f) < 5 || len(t.Packages) == 0 || (kind != "upgrade" && kind != "downgrade" && kind != "install" && kind != "reinstall") {
				continue
			}
			by := &t.Packages[len(t.Packages)-1]
			if f[1] == by.Name && f[2] == by.Arch {
				by.From = dnf5Version(f[3]) // the version upgraded
				continue
			}
			// an obsoleted package: removed, replaced by this one
			t.Removes = append(t.Removes, Package{Name: f[1], Arch: f[2], From: dnf5Version(f[3]), Repo: f[4], Remove: true, Note: "replaced by " + by.Name})
			by.Note = strings.TrimPrefix(by.Note+"; replaces "+f[1], "; ")
			continue
		}
		p := Package{Name: f[0], Arch: f[1], To: dnf5Version(f[2]), Repo: f[3]}
		switch kind {
		case "remove":
			p.From, p.To, p.Remove, p.Note = p.To, "", true, "removed"
			t.Removes = append(t.Removes, p)
		case "skip":
			p.Held = true
			t.Skipped = append(t.Skipped, p)
		default:
			t.Packages = append(t.Packages, p)
		}
	}
	return t
}

// dnf4 separates the columns with |; dnf5 (Fedora) with spaces, the date
// and time after the command line.
var reHistory = regexp.MustCompile(`^\s*(\d+)\s+(?:\||.*\s\d{4}-\d\d-\d\d \d\d:\d\d)`)

// parseHistory returns the newest transaction ID in `dnf history list`.
func parseHistory(out string) int {
	for _, l := range strings.Split(out, "\n") {
		if m := reHistory.FindStringSubmatch(l); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n
		}
	}
	return 0
}

// parseNeedsRestarting reads `dnf needs-restarting -r` (exit 1 when a
// restart is needed): the packages it lists. Kernels are left out when
// the kernel guard decides about them (it knows whether the new kernel
// is the boot default); with kernels, they count too (#178).
func parseNeedsRestarting(out string, kernels bool) []string {
	var pk []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if name, ok := strings.CutPrefix(l, "* "); ok && (kernels || !kernelPackage(strings.TrimSpace(name))) && name != "linux-firmware" {
			pk = append(pk, strings.TrimSpace(name))
		}
	}
	return pk
}
