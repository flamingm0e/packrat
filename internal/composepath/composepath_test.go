package composepath

import (
	"slices"
	"testing"
)

func TestRewrite(t *testing.T) {
	m := Move{From: "/opt/stacks/app", To: "/tank/apps/app", Dir: "/opt/stacks/app"}
	for _, c := range []struct {
		name, in, want string
		left           []int
	}{
		{"bind", "      - /opt/stacks/app/data:/data", "      - /tank/apps/app/data:/data", nil},
		{"quoted", `      - "/opt/stacks/app/data:/data:ro"`, `      - "/tank/apps/app/data:/data:ro"`, nil},
		{"the folder itself", "      - /opt/stacks/app:/x", "      - /tank/apps/app:/x", nil},
		{"relative stays", "      - ./data:/data", "      - ./data:/data", nil},
		{"container side stays", "      - /opt/stacks/app/d:/opt/stacks/app/d", "      - /tank/apps/app/d:/opt/stacks/app/d", []int{1}},
		{"another folder's name", "      - /opt/stacks/app2/d:/d", "      - /opt/stacks/app2/d:/d", nil},
		{"a longer name", "      - /opt/stacks/app-old:/d", "      - /opt/stacks/app-old:/d", nil},
		{"inside a longer path", "      - /mnt/opt/stacks/app:/d", "      - /mnt/opt/stacks/app:/d", nil},
		{"long form", "      - type: bind\n        source: /opt/stacks/app/d\n        target: /opt/stacks/app/d", "      - type: bind\n        source: /tank/apps/app/d\n        target: /opt/stacks/app/d", []int{3}},
		{"environment", "    environment:\n      - DIR=/opt/stacks/app/d\n      X: /opt/stacks/app\n    volumes:\n      - /opt/stacks/app/d:/d", "    environment:\n      - DIR=/opt/stacks/app/d\n      X: /opt/stacks/app\n    volumes:\n      - /tank/apps/app/d:/d", []int{2, 3}},
		{"environment list at its key's indent", "    environment:\n    - DIR=/opt/stacks/app/d\n    volumes:\n    - /opt/stacks/app/d:/d", "    environment:\n    - DIR=/opt/stacks/app/d\n    volumes:\n    - /tank/apps/app/d:/d", []int{2}},
		{".env", "DATA=/opt/stacks/app/d\nPASS=x", "DATA=/tank/apps/app/d\nPASS=x", nil},
		{"leaves the folder", "      - ../media:/media", "      - /opt/stacks/media:/media", nil},
		{"leaves it further down", `      - "./../../lib:/lib"`, `      - "/opt/lib:/lib"`, nil},
		{"goes up and stays", "      - ./a/../b:/b", "      - ./a/../b:/b", nil},
		{"comment", "# /opt/stacks/app/d", "# /opt/stacks/app/d", nil},
	} {
		got, left := Rewrite(c.in, m)
		if got != c.want || !slices.Equal(left, c.left) {
			t.Errorf("%s:\n%s\n%v, want\n%s\n%v", c.name, got, left, c.want, c.left)
		}
	}
}

// Dockge's stacks folder keeps one path inside and out, and going back
// gives the same text.
func TestRewriteBoth(t *testing.T) {
	in := "    volumes:\n      - ./data:/app/data\n      - /opt/stacks:/opt/stacks\n    environment:\n      - DOCKGE_STACKS_DIR=/opt/stacks\n"
	want := "    volumes:\n      - ./data:/app/data\n      - /tank/stacks:/tank/stacks\n    environment:\n      - DOCKGE_STACKS_DIR=/tank/stacks\n"
	got, left := Rewrite(in, Move{From: "/opt/stacks", To: "/tank/stacks", Both: true})
	if got != want || left != nil {
		t.Errorf("%s %v", got, left)
	}
	if back, _ := Rewrite(got, Move{From: "/tank/stacks", To: "/opt/stacks", Both: true}); back != in {
		t.Errorf("back: %s", back)
	}
	if d := Diff(in, want); len(d) != 4 || d[1] != "+       - /tank/stacks:/tank/stacks" {
		t.Errorf("diff: %q", d)
	}
}
