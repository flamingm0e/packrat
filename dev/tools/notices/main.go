// Command notices writes the third-party notices for what Packrat's
// programs include (Q10, owner 2026-12-11: GPL-3.0-or-later; the MIT and
// BSD licenses ask for their copyright lines, the SIL Open Font License
// for its text): the Go modules compiled into packratd and pkr, Go's
// standard library, and what the web UI bundles (Svelte, SvelteKit, the
// fonts). make web runs it after building the UI:
//
//	go run ./dev/tools/notices web/build/third-party-notices.txt
//
// With -site, it writes the notices for the public site (site/: Svelte,
// SvelteKit, marked and the fonts it bundles); make site runs it.
package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// webBundled are the npm packages whose code or files end up in the
// built web UI (the build tools, Vite and the Svelte compiler's build
// side, don't).
var webBundled = []string{
	"svelte", "@sveltejs/kit",
	"@fontsource/inter", "@fontsource/jetbrains-mono",
	"@fontsource/ibm-plex-sans", "@fontsource/ibm-plex-mono",
	"@fontsource/atkinson-hyperlegible", "@fontsource/source-sans-3", "@fontsource/source-code-pro",
	"@xterm/xterm", "@xterm/addon-fit", // the terminal in the browser (Phase 10)
}

// siteBundled are the npm packages whose code or files end up in the
// public site (owner, 2026-12-15).
var siteBundled = []string{"svelte", "@sveltejs/kit", "marked", "@fontsource/inter", "@fontsource/jetbrains-mono"}

type part struct{ name, version, license string }

func licenseText(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var names []string
	for _, e := range entries {
		up := strings.ToUpper(e.Name())
		if !e.IsDir() && (strings.HasPrefix(up, "LICENSE") || strings.HasPrefix(up, "LICENCE") || strings.HasPrefix(up, "COPYING") || strings.HasPrefix(up, "NOTICE")) {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no license file in %s", dir)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		t, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return "", err
		}
		b.Write(bytes.TrimSpace(t))
		b.WriteString("\n")
	}
	return b.String(), nil
}

func goParts() ([]part, error) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}", "./cmd/...").Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	seen := map[string]bool{}
	var parts []part
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) != 3 || seen[f[0]] {
			continue
		}
		seen[f[0]] = true
		t, err := licenseText(f[2])
		if err != nil {
			return nil, err
		}
		parts = append(parts, part{f[0], f[1], t})
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].name < parts[j].name })
	t, err := licenseText(runtime.GOROOT())
	if err != nil {
		return nil, err
	}
	return append([]part{{"Go standard library", runtime.Version(), t}}, parts...), nil
}

func webParts() ([]part, error) { return npmParts("web", webBundled) }

func npmParts(root string, pkgs []string) ([]part, error) {
	var parts []part
	for _, p := range pkgs {
		dir := filepath.Join(root, "node_modules", p)
		var meta struct{ Version string }
		if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
			// a tiny read of "version" without encoding/json's full struct
			if i := bytes.Index(b, []byte(`"version"`)); i >= 0 {
				rest := b[i+len(`"version"`):]
				if q := bytes.IndexByte(rest, '"'); q >= 0 {
					if e := bytes.IndexByte(rest[q+1:], '"'); e >= 0 {
						meta.Version = string(rest[q+1 : q+1+e])
					}
				}
			}
		}
		t, err := licenseText(dir)
		if err != nil {
			return nil, err
		}
		parts = append(parts, part{p, meta.Version, t})
	}
	return parts, nil
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "-site" {
		if err := site(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, "notices:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: notices OUTPUT | notices -site OUTPUT")
		os.Exit(2)
	}
	gp, err := goParts()
	if err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
	wp, err := webParts()
	if err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
	var b strings.Builder
	b.WriteString("Packrat: third-party notices\n\n")
	b.WriteString("Packrat is free software under the GNU General Public License, version 3\nor (at your option) any later version: see license.txt. Its programs\ninclude the software below, each under its own license.\n\n")
	b.WriteString("Compiled into packratd and pkr:\n")
	for _, p := range gp {
		fmt.Fprintf(&b, "  %s %s\n", p.name, p.version)
	}
	b.WriteString("\nBundled in the web UI:\n")
	for _, p := range wp {
		fmt.Fprintf(&b, "  %s %s\n", p.name, p.version)
	}
	for _, p := range append(gp, wp...) {
		fmt.Fprintf(&b, "\n%s\n%s %s\n%s\n\n%s", strings.Repeat("=", 72), p.name, p.version, strings.Repeat("-", 72), p.license)
	}
	if err := os.WriteFile(os.Args[1], []byte(b.String()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

// site writes the public site's notices.
func site(out string) error {
	parts, err := npmParts("site", siteBundled)
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("packrat.jmf.tech: third-party notices\n\n")
	b.WriteString("Packrat is free software under the GNU General Public License, version 3\nor (at your option) any later version. This site includes the software\nbelow, each under its own license.\n\n")
	for _, p := range parts {
		fmt.Fprintf(&b, "  %s %s\n", p.name, p.version)
	}
	for _, p := range parts {
		fmt.Fprintf(&b, "\n%s\n%s %s\n%s\n\n%s", strings.Repeat("=", 72), p.name, p.version, strings.Repeat("-", 72), p.license)
	}
	return os.WriteFile(out, []byte(b.String()), 0o644)
}
