package schedule

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// word is one word of a shell command line, or (end) where a command ends.
type word struct {
	text string
	end  bool
	// quoted: a part of it was in quotes, so it may be a command of its own
	// (sh -c 'zpool scrub tank').
	quoted bool
	// unsure: what the shell makes of it isn't known here ($pool, *).
	unsure bool
}

// split reads a line as the shell does: quotes, backslashes and comments,
// and where each command ends. A quote that never closes belongs to a
// command on other lines: it ends the one here (#449, #452).
func split(text string) []word {
	var out []word
	var b strings.Builder
	cur, in := word{}, false
	flush := func() {
		if in {
			cur.text = b.String()
			out = append(out, cur)
		}
		b.Reset()
		cur, in = word{}, false
	}
	end := func() { flush(); out = append(out, word{end: true}) }
	s := []rune(text)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case unicode.IsSpace(c):
			flush()
		case c == '\\':
			if i+1 < len(s) {
				i++
				b.WriteRune(s[i])
				in = true
			}
		case c == '\'' || c == '"':
			q, unsure, n := quoted(s[i+1:], c)
			if n < 0 {
				end()
				continue
			}
			b.WriteString(q)
			in, cur.quoted, cur.unsure = true, true, cur.unsure || unsure
			i += n + 1
		case c == '#' && !in:
			return out
		case strings.ContainsRune(";|&()<>`", c):
			end()
		case c == '%': // cron: what follows is the command's input
			cur.unsure = true
			end()
		default:
			b.WriteRune(c)
			in, cur.unsure = true, cur.unsure || strings.ContainsRune("$*?[{", c)
		}
	}
	flush()
	return out
}

// quoted is the text up to the quote that closes q, and where that is (-1:
// nowhere).
func quoted(s []rune, q rune) (text string, unsure bool, at int) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == q {
			return b.String(), unsure, i
		}
		if c == '\\' && i+1 < len(s) && (s[i+1] == '%' || q == '"' && strings.ContainsRune("\"\\$`", s[i+1])) {
			i++
			b.WriteRune(s[i])
			continue
		}
		unsure = unsure || c == '%' || q == '"' && (c == '$' || c == '`')
		b.WriteRune(c)
	}
	return "", false, -1
}

// command is one that was looked for, with what follows its name.
type command struct {
	name string // its last word: scrub, trim
	args []word
}

// commands finds each run of a program with these words after it ("|":
// either), also inside a quoted command.
func commands(text string, program *regexp.Regexp, names ...string) []command {
	var out []command
	ws := split(text)
	for i, w := range ws {
		if w.quoted && strings.ContainsFunc(w.text, unicode.IsSpace) {
			out = append(out, commands(w.text, program, names...)...)
			continue
		}
		if w.end || !program.MatchString(w.text) || len(ws) < i+1+len(names) {
			continue
		}
		is := true
		for n, name := range names {
			next := ws[i+1+n]
			is = is && !next.end && slices.Contains(strings.Split(name, "|"), next.text)
		}
		if !is {
			continue
		}
		rest := ws[i+1+len(names):]
		if n := slices.IndexFunc(rest, func(w word) bool { return w.end }); n >= 0 {
			rest = rest[:n]
		}
		out = append(out, command{ws[i+len(names)].text, rest})
	}
	return out
}

// split gives the words that aren't options, and the options; valued are the
// options that take the next word.
func (c command) split(valued ...string) (words []word, options []string) {
	for i := 0; i < len(c.args); i++ {
		w := c.args[i]
		w.text = plain(w.text)
		if strings.HasPrefix(w.text, "-") {
			options = append(options, w.text)
			if slices.Contains(valued, w.text) {
				i++
			}
			continue
		}
		words = append(words, w)
	}
	return words, options
}

// systemd puts a unit's instance name into a command after it split it into
// words, so nothing in the name splits it again: guard hides those characters
// (as private-use ones) and plain brings them back.
const guarded = " \t'\"\\;|&()<>`%$*?[{#"

func guard(s string) string {
	return strings.Map(func(c rune) rune {
		if strings.ContainsRune(guarded, c) {
			return 0xE000 + c
		}
		return c
	}, s)
}

func plain(s string) string {
	return strings.Map(func(c rune) rune {
		if c > 0xE000 && c < 0xE080 {
			return c - 0xE000
		}
		return c
	}, s)
}
