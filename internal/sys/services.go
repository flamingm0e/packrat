package sys

import (
	"regexp"
	"strings"
)

// ServicesArgs: what systemd says of every loaded service, to find a
// program Packrat can run that was set up outside it: Newt (owner,
// 2026-12-16) and Beszel's agent (owner, 2026-12-26). It reads only.
var ServicesArgs = []string{"show", "-p", "Id", "-p", "ExecStart", "-p", "Environment", "-p", "EnvironmentFiles",
	"-p", "User", "-p", "ActiveState", "-p", "UnitFileState", "*.service"}

// ParseShow splits systemctl show's output into its units' properties.
// A property given more than once (EnvironmentFiles) keeps each, one per
// line.
func ParseShow(s string) []map[string]string {
	var units []map[string]string
	cur := map[string]string{}
	flush := func() {
		if cur["Id"] != "" {
			units = append(units, cur)
		}
		cur = map[string]string{}
	}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimRight(l, "\r")
		if l == "" {
			flush()
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		if old, ok := cur[k]; ok && old != "" && v != "" {
			v = old + "\n" + v
		}
		cur[k] = v
	}
	flush()
	return units
}

// ExecArgv finds the programs in ExecStart, with their arguments;
// EnvFileArg the files in EnvironmentFiles.
var (
	ExecArgv   = regexp.MustCompile(`path=(\S+) ; argv\[\]=(.*?) ; ignore_errors=`)
	EnvFileArg = regexp.MustCompile(`(\S+) \(ignore_errors=(?:yes|no)\)`)
)

// EnvWords splits systemd's Environment= value (space separated, a value
// with spaces quoted).
func EnvWords(s string) []string {
	var w []string
	var b strings.Builder
	q := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case q != 0 && c == q:
			q = 0
		case q == 0 && (c == '"' || c == '\''):
			q = c
		case q == 0 && (c == ' ' || c == '\n'):
			if b.Len() > 0 {
				w = append(w, b.String())
				b.Reset()
			}
		default:
			b.WriteByte(c)
		}
	}
	if b.Len() > 0 {
		w = append(w, b.String())
	}
	return w
}

// ParseEnvFile reads an env file as systemd does: KEY=VALUE lines, # comments,
// a value maybe quoted.
func ParseEnvFile(s string) map[string]string {
	env := map[string]string{}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' || l[0] == ';' {
			continue
		}
		if k, v, ok := strings.Cut(l, "="); ok {
			env[strings.TrimSpace(k)] = Unquote(strings.TrimSpace(v))
		}
	}
	return env
}

// Unquote takes a value out of its quotes.
func Unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		return v[1 : len(v)-1]
	}
	return v
}

// ClearFailed clears the failed state a service was left with when Packrat
// stopped it to take its place: monitoring would go on reporting a failed
// service. The pattern matches that one unit; by its plain name, systemctl
// fails when there's nothing to clear.
func ClearFailed(unit string) []string {
	return []string{"systemctl", "reset-failed", strings.TrimSuffix(unit, "e") + "[e]"}
}

// clearsFailed is the service a ClearFailed command is for.
func clearsFailed(name string, args []string) (string, bool) {
	if name != "systemctl" || len(args) != 2 || args[0] != "reset-failed" {
		return "", false
	}
	u, ok := strings.CutSuffix(args[1], ".servic[e]")
	return u + ".service", ok
}
