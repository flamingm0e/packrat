// Package composepath rewrites the full paths in a stack's compose files
// and .env when its folder moves (owner, 2026-12-22). The Docker page
// shows the change; the move job makes the same one, once the files are
// in their new folder. Pure text: comments, order and layout stay.
package composepath

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"strings"
)

// Move is what to rewrite in one file.
type Move struct {
	From string // the folder that moves
	To   string // where it goes
	// Dir is the folder of the file before the move: a relative path that
	// leaves From (../media) would point elsewhere from the new folder, so
	// it becomes the full path it stood for. Empty: relative paths stay.
	Dir string
	// Both: paths inside the containers too (Dockge: its stacks folder must
	// have the same path inside and out).
	Both bool
}

// inside: compose keys whose paths are the container's own, not the NAS's.
var inside = map[string]bool{"environment": true, "target": true, "command": true, "entrypoint": true, "working_dir": true,
	"healthcheck": true, "labels": true, "annotations": true, "tmpfs": true}

var (
	key      = regexp.MustCompile(`^(\s*(?:-\s+)?)["']?([A-Za-z0-9_.-]+)["']?\s*:(?:\s|$)`)
	relative = regexp.MustCompile(`(^|[\s"'=\[,])((?:\./)*\.\.(?:/[^\s"':,\]#}]*)?)`)
)

// Rewrite returns the text with From's paths moved to To. left lists the
// 1-based lines that still name From.
func Rewrite(text string, m Move) (out string, left []int) {
	lines := strings.Split(text, "\n")
	block := -1 // the indent of the container-side key we are in, or -1
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		skip := false
		if !m.Both {
			indent := len(l) - len(strings.TrimLeft(l, " \t"))
			// a list may sit at its key's own indent
			if block >= 0 && (indent > block || indent == block && strings.HasPrefix(t, "- ")) {
				skip = true
			} else {
				block = -1
				if k := key.FindStringSubmatch(l); k != nil && inside[k[2]] {
					block, skip = len(k[1]), true
				}
			}
		}
		if !skip {
			lines[i] = replace(l, m.From, m.To, m.Both)
			if m.Dir != "" {
				lines[i] = leaving(lines[i], m)
			}
		}
		if replace(lines[i], m.From, "\x00", true) != lines[i] {
			left = append(left, i+1)
		}
	}
	return strings.Join(lines, "\n"), left
}

func pathChar(c byte) bool {
	return c == '/' || c == '.' || c == '_' || c == '-' || c == '~' || c == '}' ||
		c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

// replace swaps from for to where it is a whole path or the start of one.
// Unless both, one right after a colon stays: in host:container, that is
// the container's side.
func replace(l, from, to string, both bool) string {
	var b strings.Builder
	for at := 0; ; {
		i := strings.Index(l[at:], from)
		if i < 0 {
			b.WriteString(l[at:])
			return b.String()
		}
		i += at
		end := i + len(from)
		ok := (i == 0 || !pathChar(l[i-1])) && (end == len(l) || l[end] == '/' || !pathChar(l[end]))
		if ok && !both && i > 0 && l[i-1] == ':' {
			ok = false
		}
		b.WriteString(l[at:i])
		if ok {
			b.WriteString(to)
		} else {
			b.WriteString(from)
		}
		at = end
	}
}

// leaving turns the relative paths that leave the moved folder into full
// ones.
func leaving(l string, m Move) string {
	return relative.ReplaceAllStringFunc(l, func(s string) string {
		p := relative.FindStringSubmatch(s)
		full := path.Join(m.Dir, p[2])
		if full == m.From || strings.HasPrefix(full, m.From+"/") {
			return s
		}
		return p[1] + full
	})
}

// Hash names a file's reviewed text, so neither a plan nor a job has to
// hold what a .env says.
func Hash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Diff lists the lines that change ("- before", "+ after"), never the
// rest: a .env's other lines can hold passwords. Rewrite keeps the number
// of lines.
func Diff(a, b string) []string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	var out []string
	for i := range x {
		if i < len(y) && x[i] != y[i] {
			out = append(out, "- "+x[i], "+ "+y[i])
		}
	}
	return out
}
