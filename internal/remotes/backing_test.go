package remotes

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"packrat/internal/sys"
)

const stacked = `[base]
type = drive

[wrapped]
type = alias
remote = base:archive

[secret]
type = crypt
remote = wrapped:enc

[pool]
type = alias
remote = /tank/backups

[disk]
type = local

[both]
type = union
upstreams = base:a:ro "wrapped:with space:nc" /tank/u

[tree]
type = combine
upstreams = cloud=base:c "here=/tank/my files"

[inline]
type = crypt
remote = :sftp,host="nas-02.lan",port=22:/srv

[option]
type = crypt
remote = base,shared_with_me=true:x

[lost]
type = alias
remote = nowhere:x

[ring]
type = alias
remote = ring:x
`

func TestLeaves(t *testing.T) {
	rs, err := Read(stacked)
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"base:x":       "base/drive/x",
		"secret:docs":  "base/drive/archive/enc/docs",
		"pool:restic":  "/local//tank/backups/restic",
		"disk:/srv/x":  "disk/local//srv/x",
		"both:d":       "base/drive/a/d base/drive/archive/with space/d /local//tank/u/d",
		"tree:here/d":  "/local//tank/my files/d",
		"tree:cloud/d": "base/drive/c/d",
		"tree:":        "base/drive/c /local//tank/my files",
		"tree:nothing": "tree//nothing",
		"inline:d":     "/sftp//srv/d",
		"option:d":     "base/drive/x/d",
		"lost:d":       "nowhere//x/d",
		"notthere:d":   "notthere//d",
		"secret:/a/b/": "base/drive/archive/enc/a/b",
	} {
		name, p, _ := strings.Cut(in, ":")
		var got []string
		for _, l := range Leaves(rs, name, p) {
			got = append(got, fmt.Sprintf("%s/%s/%s", l.Name, l.Type, l.Path))
		}
		if s := strings.Join(got, " "); s != want {
			t.Errorf("%s = %q, want %q", in, s, want)
		}
	}
	if l := Leaves(rs, "ring", "x"); len(l) != 1 || l[0].Type != "" {
		t.Errorf("a circle = %+v", l)
	}
	if l := Leaves(rs, "inline", ""); l[0].Fields["host"] != "nas-02.lan" {
		t.Errorf("inline = %+v", l)
	}
	// #417: settings written where a remote is used, and the remote itself
	rs, err = Read("[base]\ntype = sftp\nhost = archive.example.com\nuser = alex\n\n[here]\ntype = alias\nremote = base,host=127.0.0.1:/srv\n")
	if err != nil {
		t.Fatal(err)
	}
	for name, host := range map[string]string{"here": "127.0.0.1", "base": "archive.example.com"} {
		if l := Leaves(rs, name, "x"); len(l) != 1 || l[0].Fields["host"] != host || l[0].Fields["user"] != "alex" {
			t.Errorf("%s = %+v", name, l)
		}
	}
}

// #411: a remote others are built on can't go.
func TestRemoveBuiltOn(t *testing.T) {
	m, f := rig(t)
	f.Files = nil
	if _, err := m.Import(stacked, nil); err != nil {
		t.Fatal(err)
	}
	before := f.Written[sys.RcloneConfig]
	err := m.Remove("base")
	if !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "the remote wrapped, the remote both, the remote tree, the remote option") {
		t.Errorf("remove base = %v", err)
	}
	if f.Written[sys.RcloneConfig] != before {
		t.Error("the config changed")
	}
	rs, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(rs, func(r Remote) bool { return r.Name == "wrapped" }); !slices.Equal(rs[i].UsedBy, []string{"the remote secret", "the remote both"}) {
		t.Errorf("wrapped is used by %v", rs[i].UsedBy)
	}
	for _, n := range []string{"secret", "ring"} { // nothing is built on these
		if err := m.Remove(n); err != nil {
			t.Errorf("remove %s = %v", n, err)
		}
	}
}
