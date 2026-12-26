package api

// The OpenAPI file is the contract between packratd, the UI and pkr
// (ARCHITECTURE.md). make ci runs this: the file parses, no mapping has a key
// twice (a second one silently replaces the first), every $ref points at
// a schema that exists, and every route packratd serves is in it.

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func loadSpec(t *testing.T) *yaml.Node {
	t.Helper()
	b, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatalf("api/openapi.yaml doesn't parse: %v", err)
	}
	return &doc
}

// yget finds a key in a mapping node.
func yget(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func TestOpenAPI(t *testing.T) {
	doc := loadSpec(t)
	root := doc.Content[0]
	// duplicate keys and $refs, everywhere
	var refs []string
	var walk func(n *yaml.Node, at string)
	walk = func(n *yaml.Node, at string) {
		if n.Kind == yaml.MappingNode {
			seen := map[string]int{}
			for i := 0; i+1 < len(n.Content); i += 2 {
				k := n.Content[i]
				if l, ok := seen[k.Value]; ok {
					t.Errorf("api/openapi.yaml:%d: %q is defined twice in %s (first at line %d): the second hides the first", k.Line, k.Value, at, l)
				}
				seen[k.Value] = k.Line
				if k.Value == "$ref" {
					refs = append(refs, n.Content[i+1].Value)
				}
				walk(n.Content[i+1], at+"/"+k.Value)
			}
		}
		if n.Kind == yaml.SequenceNode {
			for _, c := range n.Content {
				walk(c, at)
			}
		}
	}
	walk(root, "")
	schemas := yget(yget(root, "components"), "schemas")
	for _, r := range refs {
		name, ok := strings.CutPrefix(r, "#/components/schemas/")
		if !ok || yget(schemas, name) == nil {
			t.Errorf("$ref %s points at no schema", r)
		}
	}

	// every route packratd serves is in the spec
	paths := yget(root, "paths")
	files, _ := filepath.Glob("*.go")
	route := regexp.MustCompile(`HandleFunc\("(GET|POST|PUT|DELETE|PATCH) (/api/[^"]+)"`)
	var missing []string
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range route.FindAllStringSubmatch(string(b), -1) {
			n++
			if yget(yget(paths, m[2]), strings.ToLower(m[1])) == nil {
				missing = append(missing, m[1]+" "+m[2])
			}
		}
	}
	t.Logf("routes checked: %d", n)
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("%s is served but not in api/openapi.yaml", m)
	}
}
