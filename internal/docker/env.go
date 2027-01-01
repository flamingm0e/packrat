package docker

// A managed stack's .env (owner, 2026-12-29): read and edited like its
// compose file (edit.go), with one difference. It holds passwords, so its
// values are sent only when they're asked for, and a review names the
// variables that change, never what they hold.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"packrat/internal/config"
	"packrat/internal/sys"
)

// NoEnv is EnvFile.Hash (and Request.Base) when there is no .env yet.
const NoEnv = "none"

const envMax = 64 << 10

// EnvFile is a stack's .env: its variables' names, and its text only when
// that was asked for.
type EnvFile struct {
	File   string   `json:"file"`
	Exists bool     `json:"exists"`
	Hash   string   `json:"hash"`
	Names  []string `json:"names"`
	Text   *string  `json:"text,omitempty"`
}

// envVar is one variable: its name, and its value as written (quotes and
// all), to tell whether it changed.
type envVar struct{ name, value string }

// parseEnv finds the variables of a .env. A quoted value may go over
// several lines, as Compose allows, and its lines are not names.
func parseEnv(s string) []envVar {
	var out []envVar
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		l = strings.TrimSpace(strings.TrimPrefix(l, "export "))
		at := strings.IndexAny(l, "=:") // Compose takes KEY: VALUE too
		if at < 0 {
			if envName.MatchString(l) { // KEY alone
				out = append(out, envVar{name: l})
			}
			continue
		}
		name, v := strings.TrimSpace(l[:at]), strings.TrimSpace(l[at+1:])
		if v != "" && (v[0] == '"' || v[0] == '\'') {
			for !quoteEnds(v) && i+1 < len(lines) {
				i++
				v += "\n" + lines[i]
			}
		}
		if envName.MatchString(name) {
			out = append(out, envVar{name, v})
		}
	}
	return out
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// quoteEnds reports whether the value that starts with a quote also closes it.
func quoteEnds(v string) bool {
	for i := 1; i < len(v); i++ {
		if v[i] == '\\' {
			i++
		} else if v[i] == v[0] {
			return true
		}
	}
	return false
}

func envNames(vars []envVar) []string {
	names := []string{}
	for _, v := range vars {
		if !slices.Contains(names, v.name) {
			names = append(names, v.name)
		}
	}
	return names
}

// envDiff is a change to a .env by name: "+ NAME", "- NAME" and
// "~ NAME   (new value)". Never a value.
func envDiff(old, new string) (diff, gone []string) {
	last := func(vars []envVar) map[string]string { // the last one counts
		m := map[string]string{}
		for _, v := range vars {
			m[v.name] = v.value
		}
		return m
	}
	ov, nv := parseEnv(old), parseEnv(new)
	was, is := last(ov), last(nv)
	for _, n := range envNames(ov) {
		if v, ok := is[n]; !ok {
			diff, gone = append(diff, "- "+n), append(gone, n)
		} else if v != was[n] {
			diff = append(diff, "~ "+n+"   (new value)")
		}
	}
	for _, n := range envNames(nv) {
		if _, ok := was[n]; !ok {
			diff = append(diff, "+ "+n)
		}
	}
	if len(diff) == 0 {
		diff = []string{"~ comments, order or spacing only"}
	}
	return diff, gone
}

// managedStack is a managed stack's record and where its .env is.
func managedStack(rec config.Stacks, name string) (config.Stack, string, error) {
	i := slices.IndexFunc(rec.Stacks, func(s config.Stack) bool { return s.Name == name })
	if i < 0 {
		return config.Stack{}, "", inputErr("Packrat doesn't manage %s yet: adopt it first (pkr stack adopt %s)", name, name)
	}
	r := rec.Stacks[i]
	if len(r.Files) == 0 {
		return r, "", inputErr("%s has no compose file on record", name)
	}
	return r, path.Join(path.Dir(r.Files[0]), ".env"), nil
}

// readEnv reads a .env; exists is false when there is none.
func (m *Manager) readEnv(file string) (b []byte, exists bool, err error) {
	b, err = m.Host.ReadFile(file)
	if sys.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", file, err)
	}
	return b, true, nil
}

func envHash(b []byte, exists bool) string {
	if !exists {
		return NoEnv
	}
	return ComposeHash(b)
}

// Env reads a managed stack's .env: the names, and with values its text.
func (m *Manager) Env(name string, values bool) (*EnvFile, error) {
	rec, err := m.Store.Stacks()
	if err != nil {
		return nil, err
	}
	_, file, err := managedStack(rec, name)
	if err != nil {
		return nil, err
	}
	b, exists, err := m.readEnv(file)
	if err != nil {
		return nil, err
	}
	e := &EnvFile{File: file, Exists: exists, Hash: envHash(b, exists), Names: envNames(parseEnv(string(b)))}
	if values {
		s := string(b)
		e.Text = &s
	}
	return e, nil
}

// envProblem is what docker compose said about a .env. When it couldn't
// read the file, it quotes a piece of it, which can be a password: only
// what comes before the first quote is passed on.
func envProblem(msg string) string {
	if _, why, ok := strings.Cut(msg, sys.StackCheckEnv+": "); ok {
		why, _, _ = strings.Cut(why, `"`)
		return "it can't read it: " + strings.TrimSpace(why)
	}
	return msg
}

func (m *Manager) planEnv(ctx context.Context, q Request, pl *Plan, rec config.Stacks) error {
	r, file, err := managedStack(rec, q.Name)
	if err != nil {
		return err
	}
	if !sys.StackFile(file) {
		return inputErr("Packrat can't write %s: it edits the .env of stacks in a folder on a pool or a single disk", file)
	}
	// saving puts a new file in place, which would cut the link
	if fi, err := os.Lstat(file); err == nil && !fi.Mode().IsRegular() {
		return inputErr("%s isn't a plain file (a link to another one, maybe): edit it where it is", file)
	}
	cur, exists, err := m.readEnv(file)
	if err != nil {
		return err
	}
	if q.Base != "" && q.Base != envHash(cur, exists) {
		return inputErr(".env changed on disk since you opened it (another tool, or someone over SSH): Packrat won't save over it. Copy your changes, then open the new version")
	}
	text := strings.ReplaceAll(q.Env, "\r\n", "\n")
	if len(text) > envMax || strings.Contains(text, "\x00") {
		return inputErr(".env: text, up to 64 KB")
	}
	if strings.TrimSpace(text) == "" {
		text = ""
	} else if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if text == string(cur) {
		return inputErr("nothing to change: the .env is the same")
	}

	// the check: the compose files as they are, with the new values
	compose, err := m.Host.ReadFile(r.Files[0])
	if err != nil {
		return fmt.Errorf("reading %s: %w", r.Files[0], err)
	}
	args := []string{"compose", "-p", q.Name, "--project-directory", path.Dir(file)}
	checkMu.Lock()
	defer checkMu.Unlock()
	werr := m.Host.WriteFile(sys.StackCheckEnv, []byte(text))
	var na *sys.ErrNotAllowed
	switch {
	case werr == nil:
		defer m.Host.WriteFile(sys.StackCheckEnv, nil) //nolint:errcheck // the values don't stay behind
		args = append(args, "--env-file", sys.StackCheckEnv)
	case errors.As(werr, &na) && strings.Contains(na.Cmd, "read-only mode"):
		pl.Notes = append(pl.Notes, "The check ran without the new values (Packrat can't write them for the check in read-only mode).")
	default:
		return fmt.Errorf("staging the .env for the check (%s): %w", sys.StackCheckEnv, werr)
	}
	args = append(args, "-f", "-")
	for _, override := range r.Files[1:] {
		args = append(args, "-f", override)
	}
	args = append(args, "config", "--format", "json")
	orphans := false
	out, err := m.Host.RunInput(ctx, compose, "docker", args...)
	if err != nil {
		msg := strings.TrimSpace(err.Error())
		if ee, ok := err.(*sys.ExitError); ok && strings.TrimSpace(ee.Stderr) != "" {
			msg = strings.TrimSpace(ee.Stderr)
		}
		// a service that reads .env itself (env_file) can't be checked
		// before the file is there, which is what this change is for
		if exists || !strings.Contains(msg, file+" not found") {
			return inputErr("the stack doesn't check out with this .env (docker compose config): %s", envProblem(msg))
		}
		pl.Notes = append(pl.Notes, "Not checked with docker compose config: a service reads .env itself (env_file), and it isn't there yet.")
	} else {
		var cfg composeConfig
		if err := json.Unmarshal(out, &cfg); err != nil {
			return inputErr("reading docker compose config: %v", err)
		}
		pl.Check = m.placed(ctx, q.Name, &cfg, pl)
		orphans = m.leftovers(ctx, pl, r, "Redeploying", func() ([]string, error) {
			return serviceNames(m.Host.RunInput(ctx, compose, "docker", allProfiles(args)...))
		})
	}

	var gone []string
	pl.Diff, gone = envDiff(string(cur), text)
	for _, n := range gone {
		used := regexp.MustCompile(`\$\{?` + regexp.QuoteMeta(n) + `([^A-Za-z0-9_]|$)`)
		for i, f := range r.Files {
			b := compose
			if i > 0 {
				if b, err = m.Host.ReadFile(f); err != nil {
					continue
				}
			}
			if used.Match(b) {
				pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s still uses %s, which this takes out: without a default there, it's empty.", path.Base(f), n))
			}
		}
	}
	if exists {
		if err := m.keepVersion(pl, q.Name, file, cur); err != nil {
			return err
		}
	}
	op := stackOp{file: file, data: text, shown: "~ " + file + "   (as reviewed)"}
	if exists {
		op.before = append([]byte{}, cur...)
	} else {
		op.fresh, op.shown = true, "~ "+file+"   (new, root only)"
	}
	pl.sops = append(pl.sops, op)
	m.upAfter(pl, r, q.Redeploy, orphans)
	pl.Pkr = "pkr stack edit " + q.Name + " --env FILE"
	if q.Redeploy {
		pl.Pkr += " --redeploy"
	}
	h := sha256.Sum256([]byte(text + "\x00" + envHash(cur, exists) + "\x00" + string(out) + fmt.Sprint(q.Redeploy)))
	pl.content = hex.EncodeToString(h[:])
	return nil
}
