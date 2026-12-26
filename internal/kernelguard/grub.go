package kernelguard

// The boot default through GRUB's own configuration (Debian): read from
// the generated menu, grub.cfg, and set with GRUB_DEFAULT in a drop-in
// (sys.GrubDropIn) and update-grub.

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"packrat/internal/platform"
	"packrat/internal/sys"
)

// grubEntry is one item of GRUB's menu: a menuentry or a submenu.
type grubEntry struct {
	title, id string
	kernel    string // the version booted by a menuentry's linux line
	sub       bool
	children  []*grubEntry
}

// parseGRUB reads a grub.cfg made by grub-mkconfig: the menu, and the
// default it sets (set default=…, "${saved_entry}" when GRUB_DEFAULT is
// saved; the one-time "${next_entry}" of grub-reboot is left out).
func parseGRUB(cfg string) (menu []*grubEntry, def string) {
	type block struct {
		e *grubEntry // nil: another block, such as a function
	}
	var stack []block
	add := func(e *grubEntry) {
		for i := len(stack) - 1; i >= 0; i-- {
			if p := stack[i].e; p != nil {
				p.children = append(p.children, e)
				return
			}
		}
		menu = append(menu, e)
	}
	current := func() *grubEntry {
		if len(stack) == 0 {
			return nil
		}
		return stack[len(stack)-1].e
	}
	for _, l := range strings.Split(cfg, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case t == "}":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case (strings.HasPrefix(t, "menuentry ") || strings.HasPrefix(t, "submenu ")) && strings.HasSuffix(t, "{"):
			w := grubWords(strings.TrimSuffix(t, "{"))
			e := &grubEntry{sub: w[0] == "submenu"}
			if len(w) > 1 {
				e.title = w[1]
			}
			for i := 2; i+1 < len(w); i++ {
				if w[i] == "$menuentry_id_option" || w[i] == "--id" {
					e.id = w[i+1]
				}
			}
			add(e)
			stack = append(stack, block{e})
		case strings.HasSuffix(t, "{"):
			stack = append(stack, block{})
		case strings.HasPrefix(t, "linux") && current() != nil && !current().sub:
			if f := strings.Fields(t); len(f) > 1 && (f[0] == "linux" || f[0] == "linuxefi") {
				current().kernel = strings.TrimPrefix(path.Base(f[1]), "vmlinuz-")
			}
		case strings.HasPrefix(t, "set default="):
			if w := grubWords(t); len(w) == 2 && w[1] != "default=${next_entry}" {
				def = strings.TrimPrefix(w[1], "default=")
			}
		}
	}
	return menu, def
}

// grubWords splits a grub.cfg line into words, with shell-like quoting
// ('…', "…", \x). Variables are kept as written.
func grubWords(s string) []string {
	var out []string
	var b strings.Builder
	in, quote, esc := false, rune(0), false
	for _, r := range s {
		switch {
		case esc:
			b.WriteRune(r)
			esc = false
		case quote != 0:
			if r == quote {
				quote = 0
			} else if r == '\\' && quote == '"' {
				esc = true
			} else {
				b.WriteRune(r)
			}
		case r == '\\':
			esc, in = true, true
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t':
			if in {
				out = append(out, b.String())
				b.Reset()
				in = false
			}
		default:
			b.WriteRune(r)
			in = true
		}
	}
	if in {
		out = append(out, b.String())
	}
	return out
}

// resolveGRUB finds the entry GRUB boots for a default: a number, an id
// or a title, with ">" into submenus. As GRUB does, a default that
// matches nothing means the first entry.
func resolveGRUB(menu []*grubEntry, def string) *grubEntry {
	level := menu
	var e *grubEntry
	for _, part := range strings.Split(def, ">") {
		if len(level) == 0 {
			return nil
		}
		e = level[0]
		if n, err := strconv.Atoi(part); err == nil {
			if n >= 0 && n < len(level) {
				e = level[n]
			}
		} else {
			for _, c := range level {
				if c.id == part || c.title == part {
					e = c
					break
				}
			}
		}
		level = e.children
	}
	if e == nil || e.sub {
		return nil
	}
	return e
}

// grubPin is the GRUB_DEFAULT path for a kernel: its own entry's id
// (gnulinux-<version>-advanced-…, never the simple entry, which follows
// the newest kernel), inside its submenu.
func grubPin(menu []*grubEntry, kver string) string {
	var find func(level []*grubEntry, prefix string) string
	find = func(level []*grubEntry, prefix string) string {
		for _, e := range level {
			if e.sub {
				if p := find(e.children, prefix+e.id+">"); p != "" {
					return p
				}
				continue
			}
			if e.kernel == kver && e.id != "" && strings.Contains(e.id, kver) && !strings.Contains(e.id, "recovery") && !strings.Contains(e.title, "recovery") {
				return prefix + e.id
			}
		}
		return ""
	}
	return find(menu, "")
}

// grubDefault is the kernel GRUB boots by default.
func (g *Guard) grubDefault() (string, error) {
	b, err := g.Host.ReadFile(platform.GRUBConfig)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", platform.GRUBConfig, err)
	}
	menu, def := parseGRUB(string(b))
	if def == "${saved_entry}" {
		def = ""
		if env, err := g.Host.ReadFile(platform.GRUBEnv); err == nil {
			for _, l := range strings.Split(string(env), "\n") {
				if v, ok := strings.CutPrefix(l, "saved_entry="); ok {
					def = v
				}
			}
		}
	}
	if def == "" {
		def = "0"
	}
	e := resolveGRUB(menu, def)
	if e == nil || e.kernel == "" {
		return "", fmt.Errorf("GRUB's default (%s) isn't a Linux kernel's entry", def)
	}
	return e.kernel, nil
}

// grubSetDefault makes a kernel GRUB's default and returns what it did.
// The newest kernel is GRUB's own first entry, so for it the pin is
// taken away (new kernels become the default again, as before Packrat
// stepped in); any other kernel is pinned by its entry's id.
func (g *Guard) grubSetDefault(ctx context.Context, kver string) (string, error) {
	w, ok := g.Host.(sys.Writer)
	if !ok {
		return "", errors.New("can't write files here")
	}
	b, err := g.Host.ReadFile(platform.GRUBConfig)
	if err != nil {
		return "", err
	}
	menu, _ := parseGRUB(string(b))
	update := g.Platform.GRUBUpdateCmd()
	apply := func(content string) error {
		if err := w.WriteFile(sys.GrubDropIn, []byte(content)); err != nil {
			return err
		}
		if out, err := g.Host.Run(ctx, update[0], update[1:]...); err != nil {
			return fmt.Errorf("%s: %w: %s", strings.Join(update, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if first := resolveGRUB(menu, "0"); first != nil && first.kernel == kver {
		if err := apply("# Packrat's kernel guard: no kernel is pinned; GRUB boots its own default.\n"); err != nil {
			return "", err
		}
		if now, err := g.grubDefault(); err == nil && now == kver {
			return "removed the pin in " + sys.GrubDropIn + ", " + strings.Join(update, " "), nil
		}
		// GRUB's own setting (/etc/default/grub) boots something else:
		// pin this kernel after all.
	}
	pin := grubPin(menu, kver)
	if pin == "" {
		return "", fmt.Errorf("no GRUB menu entry for %s in %s", kver, platform.GRUBConfig)
	}
	if err := apply(fmt.Sprintf("# Packrat's kernel guard: boot %s, which has a working ZFS module.\n"+
		"# Packrat takes this pin away once a newer kernel's ZFS module is ready.\n"+
		"# To undo it yourself: delete this file and run update-grub.\n"+
		"GRUB_DEFAULT=%q\n", kver, pin)); err != nil {
		return "", err
	}
	if now, err := g.grubDefault(); err != nil || now != kver {
		if err == nil {
			err = fmt.Errorf("GRUB still boots %s: a setting after %s overrides GRUB_DEFAULT", now, sys.GrubDropIn)
		}
		return "", err
	}
	return "GRUB_DEFAULT in " + sys.GrubDropIn + ", " + strings.Join(update, " "), nil
}

// grubHint is how to make a kernel the default by hand.
func grubHint(pin string) string {
	if pin == "" {
		pin = "<its menu entry>"
	}
	return fmt.Sprintf("echo 'GRUB_DEFAULT=\"%s\"' | sudo tee %s && sudo update-grub", pin, sys.GrubDropIn)
}
