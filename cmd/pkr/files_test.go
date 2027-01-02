package main

import (
	"slices"
	"testing"
)

// Files places: shares, and remotes by their explicit id (#153).
func TestSplitPlace(t *testing.T) {
	for in, want := range map[string][2]string{
		"family:Finance/budget.ods":      {"family", "Finance/budget.ods"},
		"family":                         {"family", ""},
		"family:/":                       {"family", ""},
		"archive:docs/report.txt":        {"archive", "docs/report.txt"},
		"remote:archive:docs/report.txt": {"remote:archive", "docs/report.txt"},
		"remote:archive:":                {"remote:archive", ""},
		"remote:archive:/":               {"remote:archive", ""},
		"remote:docs/report.txt":         {"remote", "docs/report.txt"},
		"pool/tank:old-nas-import":       {"pool/tank", "old-nas-import"},
		"disk/travel":                    {"disk/travel", ""},
	} {
		place, p, err := splitPlace(in)
		if err != nil || place != want[0] || p != want[1] {
			t.Errorf("splitPlace(%q) = %q %q %v, want %q", in, place, p, err, want)
		}
	}
	if _, _, err := splitPlace(""); err == nil {
		t.Error("an empty place was accepted")
	}
}

// Release notes in a terminal: links as "text (url)", no Markdown marks.
func TestPlainNotes(t *testing.T) {
	in := "- **ZFS replication:** see [Backups](https://gitea.example/docs/backups.md#replication-plans) and `pkr replication`; [not a link](javascript:x)"
	want := "- ZFS replication: see Backups (https://gitea.example/docs/backups.md#replication-plans) and pkr replication; [not a link](javascript:x)"
	if got := plainNotes(in); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestCopyRequest(t *testing.T) {
	q, err := copyRequest([]string{"pool/tank:old/Documents/", "old/Pictures", "pool/tank:a b", "disk/usb:"})
	if err != nil || q.Place != "pool/tank" || q.ToPlace != "disk/usb" || q.To != "" || !slices.Equal(q.Paths, []string{"old/Documents", "old/Pictures", "a b"}) {
		t.Errorf("%+v %v", q, err)
	}
	if q, err := copyRequest([]string{"photos:2026", "remote:b2:nas/photos"}); err != nil || q.ToPlace != "remote:b2" || q.To != "nas/photos" {
		t.Errorf("remote: %+v %v", q, err)
	}
	for _, bad := range [][]string{{}, {"photos:2026"}, {"photos:", "team:"}, {"photos:a", "team:b", "docs:"}, {"photos:a", "team"}} {
		if q, err := copyRequest(bad); err == nil {
			t.Errorf("%q: %+v", bad, q)
		}
	}
}

func TestMoveRequest(t *testing.T) {
	if _, other, err := moveRequest([]string{"photos:a", "b/c"}); other || err != nil {
		t.Errorf("a rename: %v %v", other, err)
	}
	q, other, err := moveRequest([]string{"photos:a", "b", "team:in"})
	if !other || err != nil || !q.Move || q.ToPlace != "team" || q.To != "in" || !slices.Equal(q.Paths, []string{"a", "b"}) {
		t.Errorf("%+v %v %v", q, other, err)
	}
	for _, bad := range [][]string{{"photos:a"}, {"photos:a", "b", "c"}, {"photos:a", "remote:b2:x"}, {"remote:b2:x", "photos:"}} {
		if q, _, err := moveRequest(bad); err == nil {
			t.Errorf("%q: %+v", bad, q)
		}
	}
}
