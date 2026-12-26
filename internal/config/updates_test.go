package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"slices"
	"testing"
	"time"
)

func TestWindowSpringGap(t *testing.T) {
	l, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	w := Window{Days: "sun", Start: "02:30", End: "03:00"}
	if s, e, open := w.Open(time.Date(2027, 3, 14, 12, 0, 0, 0, l)); open {
		t.Fatal(s, e)
	}
	w.Start = "23:30"
	for _, day := range []time.Time{time.Date(2027, 3, 15, 1, 0, 0, 0, l), time.Date(2027, 11, 8, 1, 0, 0, 0, l)} {
		if _, _, open := w.Open(day); !open {
			t.Fatalf("overnight window closed at %v", day)
		}
	}
}

// A feed saved as the old official address (the Gitea releases API) is
// read as the official feed, so it follows the move to packrat.jmf.tech.
// The list has only its sha256, so the test adds an address of its own.
func TestFormerOfficialFeedIsTheOfficialFeed(t *testing.T) {
	const former = "https://gitea.example.com/api/v1/repos/packrat/packrat/releases"
	sum := sha256.Sum256([]byte(former))
	was := formerOfficialFeeds
	formerOfficialFeeds = append(slices.Clone(was), hex.EncodeToString(sum[:]))
	defer func() { formerOfficialFeeds = was }()
	s := &Store{Dir: t.TempDir()}
	for _, tc := range []struct{ saved, want string }{
		{former, OfficialFeed},
		{former + "/", OfficialFeed},
		{"https://gitea.example.net/api/v1/repos/me/packrat/releases", "https://gitea.example.net/api/v1/repos/me/packrat/releases"},
		{"none", ""},
	} {
		if err := os.WriteFile(s.path("updates.toml"), []byte("feed = \""+tc.saved+"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		u, err := s.Updates()
		if err != nil {
			t.Fatal(err)
		}
		if got := u.FeedURL(); got != tc.want {
			t.Errorf("feed %q reads as %q, want %q", tc.saved, got, tc.want)
		}
	}
}
