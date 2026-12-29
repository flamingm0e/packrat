package remotes

import (
	"encoding/csv"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Leaf is where a remote keeps its files in the end. A crypt, alias or
// union remote only passes them on to others.
type Leaf struct {
	Name   string // the remote; "" for one written out where it's used
	Type   string // "local": Path is a folder here; "": not known
	Path   string
	Fields map[string]string
}

// target is what a remote passes its files on to: a remote and a folder
// on it, one written out (":sftp,host=x:dir"), or a folder here.
type target struct {
	dir    string // combine: the folder it shows up as
	name   string
	typ    string
	path   string
	fields map[string]string
}

// targets of a remote; none when it keeps the files itself.
func targets(typ string, fields map[string]string) (out []target) {
	switch typ {
	case "union", "combine":
		r := csv.NewReader(strings.NewReader(fields["upstreams"])) // as rclone reads it
		r.Comma, r.LazyQuotes = ' ', true
		list, _ := r.Read()
		for _, u := range list {
			if u = strings.TrimSpace(u); u == "" {
				continue
			}
			dir := ""
			if typ == "combine" {
				dir, u, _ = strings.Cut(u, "=")
			} else {
				for _, s := range []string{":ro", ":nc", ":writeback"} {
					u = strings.TrimSuffix(u, s)
				}
			}
			t := parseTarget(u)
			t.dir = dir
			out = append(out, t)
		}
	default:
		if v := strings.TrimSpace(fields["remote"]); v != "" {
			out = append(out, parseTarget(v))
		}
	}
	return out
}

// parseTarget reads REMOTE:PATH, REMOTE,option=value:PATH, :TYPE,…:PATH or
// a plain path. A value in quotes may have a colon or a comma.
func parseTarget(s string) target {
	inline := strings.HasPrefix(s, ":")
	rest := strings.TrimPrefix(s, ":")
	var parts []string
	from, quote := 0, rune(0)
	for i, c := range rest {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case (c == '"' || c == '\'') && len(parts) > 0:
			quote = c
		case c == '/' && len(parts) == 0:
			return target{typ: "local", path: s}
		case c == ',' || c == ':':
			parts = append(parts, rest[from:i])
			if from = i + 1; c == ',' {
				continue
			}
			t := target{path: rest[from:], fields: map[string]string{}}
			for _, p := range parts[1:] {
				k, v, _ := strings.Cut(p, "=")
				t.fields[strings.TrimSpace(k)] = strings.Trim(v, `"'`)
			}
			if inline {
				t.typ = parts[0]
			} else {
				t.name = parts[0]
			}
			return t
		}
	}
	return target{typ: "local", path: s}
}

func join(a, b string) string {
	if b = strings.Trim(b, "/"); b == "" || a == "" || strings.HasSuffix(a, "/") {
		return a + b
	}
	return a + "/" + b
}

// Leaves follows the remote name to where the folder p on it really is.
// More than one: any of them may hold the files.
func Leaves(rs []Remote, name, p string) []Leaf {
	return leaves(rs, target{name: name, path: p}, 0)
}

func leaves(rs []Remote, t target, depth int) []Leaf {
	typ, fields := t.typ, t.fields
	if t.name != "" {
		i := slices.IndexFunc(rs, func(r Remote) bool { return r.Name == t.name })
		if i < 0 {
			return []Leaf{{Name: t.name, Path: t.path}}
		}
		typ, fields = rs[i].Type, over(rs[i].Fields, t.fields)
	}
	next := targets(typ, fields)
	if len(next) == 0 {
		return []Leaf{{Name: t.name, Type: typ, Path: t.path, Fields: fields}}
	}
	if depth == 8 { // they go round in a circle
		return []Leaf{{Name: t.name, Path: t.path}}
	}
	if first, rest, _ := strings.Cut(strings.Trim(t.path, "/"), "/"); typ == "combine" && first != "" {
		i := slices.IndexFunc(next, func(n target) bool { return n.dir == first })
		if i < 0 {
			return []Leaf{{Name: t.name, Path: t.path}}
		}
		next, t.path = next[i:i+1], rest
	}
	var out []Leaf
	for _, n := range next {
		n.path = join(n.path, t.path)
		out = append(out, leaves(rs, n, depth+1)...)
	}
	return out
}

// over is a remote's settings with those written where it's used
// (base,host=nas-02:dir) in place of its own.
func over(own, here map[string]string) map[string]string {
	if len(here) == 0 {
		return own
	}
	out := maps.Clone(own)
	maps.Copy(out, here)
	return out
}

// Needs is the remote name and every other one it is built on, each once:
// what rclone.conf must have to use it.
func Needs(rs []Remote, name string) []string {
	var out []string
	seen := map[string]bool{}
	todo := []target{{name: name}}
	for len(todo) > 0 {
		t := todo[0]
		todo = todo[1:]
		// the same remote with other settings may be built on others
		if k := fmt.Sprintf("%q %q %q", t.name, t.typ, t.fields); seen[k] {
			continue
		} else {
			seen[k] = true
		}
		typ, fields := t.typ, t.fields
		if t.name != "" {
			i := slices.IndexFunc(rs, func(r Remote) bool { return r.Name == t.name })
			if i < 0 {
				continue
			}
			if !slices.Contains(out, t.name) {
				out = append(out, t.name)
			}
			typ, fields = rs[i].Type, over(rs[i].Fields, t.fields)
		}
		todo = append(todo, targets(typ, fields)...)
	}
	return out
}

// Read is the remotes of an rclone.conf, with their secrets: for Leaves.
func Read(conf string) ([]Remote, error) {
	secs, err := Parse(conf)
	if err != nil {
		return nil, err
	}
	var out []Remote
	for _, s := range secs {
		out = append(out, Remote{Name: s.Name, Type: s.get("type"), Fields: s.fields()})
	}
	return out, nil
}

func (s Section) fields() map[string]string {
	m := map[string]string{}
	for _, f := range s.Fields {
		m[f[0]] = f[1]
	}
	return m
}

// builtOn lists the other remotes that pass their files on to this one.
func builtOn(secs []Section, name string) (out []string) {
	for _, s := range secs {
		if s.Name != name && slices.ContainsFunc(targets(s.get("type"), s.fields()), func(t target) bool { return t.name == name }) {
			out = append(out, "the remote "+s.Name)
		}
	}
	return out
}
