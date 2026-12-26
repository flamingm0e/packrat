// Package steps runs the system part of a plan that several managers
// share: writing a file, running a command, and putting a file back when
// a check after it fails (sshd -t before a reload).
package steps

import (
	"context"
	"maps"
	"slices"
	"strings"

	"packrat/internal/sys"
)

// Host is what steps need from the system.
type Host interface {
	sys.Runner
	sys.Writer
}

// Step writes Path (with Data) or runs Cmd.
type Step struct {
	Cmd  []string
	Path string
	Data []byte
	// Check: the command checks what was just written. If it fails, every
	// file in Undo is written back with its content and Fail is the error.
	// Undo writes, never removes: for a file that didn't exist before,
	// give content that changes nothing (an sshd drop-in with no
	// settings, as signin does), not nil, which would leave an empty file.
	Check bool
	Undo  map[string][]byte
	Fail  string
}

// Show is how a command step reads in a plan.
func (s Step) Show() string { return strings.Join(s.Cmd, " ") }

// Commands lists the command steps as shown to people.
func Commands(list []Step) []string {
	out := []string{}
	for _, s := range list {
		if s.Cmd != nil {
			out = append(out, s.Show())
		}
	}
	return out
}

// Run runs the steps in order and stops at the first failure.
func Run(ctx context.Context, h Host, list []Step) (log []string, err error) {
	for _, s := range list {
		if s.Path == "" && len(s.Cmd) == 0 {
			return log, &Error{Msg: "a step with neither a file nor a command"} // a bug, not a panic (#165)
		}
		if s.Path != "" {
			if err := h.WriteFile(s.Path, s.Data); err != nil {
				return log, &Error{Msg: "writing " + s.Path + ": " + err.Error()}
			}
			log = append(log, "~ "+s.Path)
			continue
		}
		out, err := h.Run(ctx, s.Cmd[0], s.Cmd[1:]...)
		log = append(log, "$ "+s.Show())
		if err != nil {
			if !s.Check {
				return log, err
			}
			for _, p := range slices.Sorted(maps.Keys(s.Undo)) { // in one order, for the log
				if werr := h.WriteFile(p, s.Undo[p]); werr != nil {
					return log, &Error{Msg: s.Fail + "; putting " + p + " back failed too: " + werr.Error()}
				}
				log = append(log, "~ "+p+" (put back)")
			}
			return log, &Error{Msg: strings.TrimSpace(s.Fail + ": " + err.Error() + "\n" + strings.TrimSpace(string(out)))}
		}
	}
	return log, nil
}

// Error is a step that failed.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

// Diff is a line diff for plans: "+ line" and "- line", removals first.
func Diff(a, b string) []string {
	x, y := strings.Split(strings.TrimRight(a, "\n"), "\n"), strings.Split(strings.TrimRight(b, "\n"), "\n")
	if a == "" {
		x = nil
	}
	n, m := len(x), len(y)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []string
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && x[i] == y[j]:
			i, j = i+1, j+1
		case j < m && (i == n || lcs[i][j+1] > lcs[i+1][j]):
			out = append(out, "+ "+y[j])
			j++
		default:
			out = append(out, "- "+x[i])
			i++
		}
	}
	return out
}
