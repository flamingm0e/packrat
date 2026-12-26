package updates

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"packrat/internal/platform"
	"packrat/internal/sys"
)

// Debian system updates (Phase 8, owner decisions Q17): apt, with the
// same flow as dnf: a check, a review, a job that copies /etc first, the
// kernel guard and the restart policy. Security updates are the packages
// from the system's own security archive. apt has no undo: each update
// shows its entry in apt's history (/var/log/apt/history.log).

// AptHistoryLog is apt's own record of what it installed.
const AptHistoryLog = "/var/log/apt/history.log"

// reAptInst reads an `apt-get -s` install line:
// Inst name [old] (new origin:suite [arch]) [...]
// "[old]" is missing for a package that is new (a kernel's image).
var reAptInst = regexp.MustCompile(`^Inst (\S+) (?:\[([^\]]+)\] )?\((\S+) (.+) \[([^\]]+)\]\)`)

// parseAptSimulate reads what `apt-get -s upgrade --with-new-pkgs` would
// install: name, old and new version, origin, arch.
func parseAptSimulate(out string) []Package {
	var pk []Package
	for _, l := range strings.Split(out, "\n") {
		m := reAptInst.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		pk = append(pk, Package{Name: m[1], From: m[2], To: m[3], Repo: m[4], Arch: m[5]})
	}
	return pk
}

// aptSecurity: the origin is a security archive ("Debian-Security:13/stable-security").
func aptSecurity(origin string) bool {
	return strings.Contains(origin, "-Security:") || strings.HasSuffix(origin, "-security") || strings.Contains(origin, "-security ")
}

// aptKernel: the packages a Debian kernel comes in.
func aptKernel(name string) bool {
	for _, p := range []string{"linux-image-", "linux-headers-", "linux-modules-", "linux-kbuild-"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// buildApt groups apt's list like dnf's: kernel, security, other.
func buildApt(updates []Package) []Package {
	out := make([]Package, 0, len(updates))
	for _, p := range updates {
		if aptSecurity(p.Repo) {
			p.Advisories = []Advisory{{Kind: "security"}} // Debian names no advisory per package
		}
		switch {
		case aptKernel(p.Name):
			p.Group = "kernel"
		case p.Security():
			p.Group = "security"
		default:
			p.Group = "other"
		}
		p.Note = noteFor(p.Name)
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

// aptSources are apt's sources files.
func aptSources(h sys.Runner) []string {
	files := []string{"/etc/apt/sources.list"}
	for _, g := range []string{"/etc/apt/sources.list.d/*.list", "/etc/apt/sources.list.d/*.sources"} {
		more, _ := h.Glob(g)
		files = append(files, more...)
	}
	return files
}

// securityEntries are the system's security-archive entries, copied
// from its own sources so apt reads the same downloaded lists: one-line
// entries as they are, and deb822 stanzas (.sources) as deb822, with
// every option kept (#173).
// A malformed one-line entry is an error, as it is for apt (#151).
func securityEntries(h sys.Runner) (lines, stanzas []string, err error) {
	for _, f := range aptSources(h) {
		b, err := h.ReadFile(f)
		if err != nil {
			continue
		}
		if strings.HasSuffix(f, ".sources") {
			stanzas = append(stanzas, deb822Security(string(b))...)
			continue
		}
		for n, l := range strings.Split(string(b), "\n") {
			if c := strings.IndexByte(l, '#'); c >= 0 {
				l = l[:c]
			}
			fs := strings.Fields(l)
			if len(fs) == 0 || fs[0] != "deb" {
				continue
			}
			// deb [options] URI suite [component…]
			i := 1
			if i < len(fs) && strings.HasPrefix(fs[i], "[") {
				for i < len(fs) && !strings.HasSuffix(fs[i], "]") {
					i++
				}
				i++
			}
			if len(fs) < i+2 {
				return nil, nil, fmt.Errorf("%s line %d is not a complete apt source (deb [options] URI suite [components]): %q", f, n+1, strings.TrimSpace(l))
			}
			if strings.HasSuffix(fs[i+1], "-security") {
				lines = append(lines, strings.Join(fs, " "))
			}
		}
	}
	return lines, stanzas, nil
}

// deb822Security returns the enabled deb822 stanzas that have a suite
// ending in -security, limited to those suites and to binary packages
// (Types: deb). Every other field stays as written, continuation lines
// included: Signed-By (a path, several, or an inline key), Architectures,
// Trusted, and the rest.
func deb822Security(s string) []string {
	var out []string
	for _, st := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n\n") {
		type field struct{ key, text string }
		var fs []field
		val := map[string]string{}
		for _, l := range strings.Split(st, "\n") {
			if strings.HasPrefix(l, "#") || strings.TrimSpace(l) == "" {
				continue
			}
			if strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") {
				if len(fs) > 0 {
					fs[len(fs)-1].text += "\n" + l
				}
				continue
			}
			k, v, ok := strings.Cut(l, ":")
			if !ok {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(k))
			fs = append(fs, field{key, l})
			val[key] = strings.TrimSpace(v)
		}
		if !slices.Contains(strings.Fields(val["types"]), "deb") || strings.EqualFold(val["enabled"], "no") || val["uris"] == "" {
			continue
		}
		var suites []string
		for _, su := range strings.Fields(val["suites"]) {
			if strings.HasSuffix(strings.TrimSuffix(su, "/"), "-security") {
				suites = append(suites, su)
			}
		}
		if len(suites) == 0 {
			continue
		}
		var b []string
		for _, f := range fs {
			switch f.key {
			case "types":
				b = append(b, "Types: deb")
			case "suites":
				b = append(b, "Suites: "+strings.Join(suites, " "))
			default:
				b = append(b, f.text)
			}
		}
		out = append(out, strings.Join(b, "\n"))
	}
	return out
}

// PrepareUpgrade writes what an upgrade needs before it runs: on Debian,
// the security entries a security-only upgrade uses as its sources, the
// one-line ones in AptSecurityList and the deb822 ones in
// AptSecuritySources. Both are rewritten each time, so neither keeps an
// entry the system's sources no longer have.
func (m *Manager) PrepareUpgrade(ctx context.Context, security bool) error {
	if m.Platform.Family != platform.FamilyDebian || !security {
		return nil
	}
	lines, stanzas, err := securityEntries(m.Host)
	if err != nil {
		return err
	}
	if len(lines)+len(stanzas) == 0 {
		return errors.New("apt's sources have no security archive (a suite ending in -security), so there are no security updates to install")
	}
	w, ok := m.Host.(sys.Writer)
	if !ok {
		return errors.New("can't write " + platform.AptSecurityList)
	}
	head := "# The system's security-archive entries, copied from apt's sources by Packrat\n# for security-only updates. Rewritten before each one.\n"
	list := head
	if len(lines) > 0 {
		list += strings.Join(lines, "\n") + "\n"
	}
	sources := head
	if len(stanzas) > 0 {
		sources += "\n" + strings.Join(stanzas, "\n\n") + "\n"
	}
	if err := w.WriteFile(platform.AptSecurityList, []byte(list)); err != nil {
		return err
	}
	return w.WriteFile(platform.AptSecuritySources, []byte(sources))
}

// aptHistory counts apt's history entries (Start-Date lines) and returns
// the newest one's start.
func aptHistory(h sys.Runner) (int, string) {
	b, err := h.ReadFile(AptHistoryLog)
	if err != nil {
		return 0, ""
	}
	n, last := 0, ""
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "Start-Date:"); ok {
			n++
			last = strings.Join(strings.Fields(v), " ")
		}
	}
	return n, last
}

// HistoryNote is what a finished update's result adds about its history
// entry: dnf's undo, or where apt logged it.
func (m *Manager) HistoryNote(ctx context.Context, id int) string {
	if m.Platform.Family == platform.FamilyDebian {
		if _, last := aptHistory(m.Host); last != "" {
			return fmt.Sprintf(" (apt's history: %s, in %s)", last, AptHistoryLog)
		}
		return ""
	}
	return fmt.Sprintf(" (put back with dnf history undo %d)", id)
}

// debianRestart: a newer kernel installed than the running one (until
// the guard handles Debian's boot default), or packages that asked for a
// restart (/run/reboot-required).
func debianRestart(h sys.Runner) []string {
	var why []string
	running := ""
	if b, err := h.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		running = strings.TrimSpace(string(b))
	}
	if imgs, _ := h.Glob("/boot/vmlinuz-*"); running != "" && len(imgs) > 0 {
		newest := ""
		for _, i := range imgs {
			v := strings.TrimPrefix(path.Base(i), "vmlinuz-")
			if newest == "" || newerEVR(v, newest) {
				newest = v
			}
		}
		if newest != running && newerEVR(newest, running) {
			why = append(why, "kernel "+newest+" is installed")
		}
	}
	if _, err := h.ReadFile("/run/reboot-required"); err == nil {
		pk := "packages"
		if b, err := h.ReadFile("/run/reboot-required.pkgs"); err == nil {
			if f := strings.Fields(string(b)); len(f) > 0 {
				pk = strings.Join(f, ", ")
			}
		}
		why = append(why, pk+" asked for a restart")
	}
	return why
}

// unattendedUpgrades: Debian's unattended-upgrades is installed and
// turned on, so it installs updates beside Packrat (Q17: it stays off).
func unattendedUpgrades(h sys.Runner) bool {
	if _, err := h.ModTime("/usr/bin/unattended-upgrade"); err != nil {
		return false
	}
	files, _ := h.Glob("/etc/apt/apt.conf.d/*")
	on := false
	for _, f := range files {
		b, err := h.ReadFile(f)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "//") || !strings.HasPrefix(l, "APT::Periodic::Unattended-Upgrade") {
				continue
			}
			on = strings.Contains(l, `"1"`) || strings.Contains(l, `"true"`) // the last one read wins, as in apt
		}
	}
	return on
}
