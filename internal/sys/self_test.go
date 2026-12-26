package sys

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func readAll(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, n := range []string{"packratd", "pkr", "packratd.previous", "pkr.previous"} {
		b, _ := os.ReadFile(filepath.Join(dir, n))
		out[n] = string(b)
	}
	return out
}

// #107: the previous pair is kept until the new pair is in place; a
// failure leaves both pairs as they were.
func TestReplacePair(t *testing.T) {
	dir := t.TempDir()
	SetSelfDir(dir)
	t.Cleanup(func() { SetSelfDir("") })
	for n, v := range map[string]string{"packratd": "d1", "pkr": "p1", "packratd.previous": "d0", "pkr.previous": "p0"} {
		os.WriteFile(filepath.Join(dir, n), []byte(v), 0o755)
	}
	h := Host{ReadOnly: func() bool { return false }}
	if err := h.ReplacePair(map[string][]byte{"packratd": []byte("d2"), "pkr": []byte("p2")}); err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, dir); got["packratd"] != "d2" || got["pkr"] != "p2" || got["packratd.previous"] != "d1" || got["pkr.previous"] != "p1" {
		t.Fatalf("after replace = %v", got)
	}
	// installing pkr fails (its place is a non-empty folder): nothing changes
	os.Remove(filepath.Join(dir, "pkr"))
	os.MkdirAll(filepath.Join(dir, "pkr", "x"), 0o755)
	if err := h.ReplacePair(map[string][]byte{"packratd": []byte("d3"), "pkr": []byte("p3")}); err == nil {
		t.Fatal("replacing over a folder worked")
	}
	if got := readAll(t, dir); got["packratd"] != "d2" || got["packratd.previous"] != "d1" || got["pkr.previous"] != "p1" {
		t.Errorf("after a failure = %v", got)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".*"))
	rb, _ := filepath.Glob(filepath.Join(dir, "*.rollback"))
	if len(left)+len(rb) != 0 {
		t.Errorf("left behind: %v %v", left, rb)
	}
	// going back swaps the pair
	os.RemoveAll(filepath.Join(dir, "pkr"))
	os.WriteFile(filepath.Join(dir, "pkr"), []byte("p2"), 0o755)
	if err := h.RestorePreviousPair(); err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, dir); got["packratd"] != "d1" || got["pkr"] != "p1" || got["packratd.previous"] != "d2" || got["pkr.previous"] != "p2" {
		t.Errorf("after going back = %v", got)
	}
}

// The new pair installed but the old one can't be kept as .previous: the
// install counts as done, with no .previous at all, never a mixed pair
// (#165).
func TestReplacePairWithoutPrevious(t *testing.T) {
	dir := t.TempDir()
	SetSelfDir(dir)
	t.Cleanup(func() { SetSelfDir("") })
	for n, v := range map[string]string{"packratd": "d1", "pkr": "p1", "packratd.previous": "d0"} {
		os.WriteFile(filepath.Join(dir, n), []byte(v), 0o755)
	}
	os.MkdirAll(filepath.Join(dir, "pkr.previous", "x"), 0o755) // pkr's old copy can't go there
	h := Host{ReadOnly: func() bool { return false }}
	err := h.ReplacePair(map[string][]byte{"packratd": []byte("d2"), "pkr": []byte("p2")})
	var np *ErrNoPrevious
	if !errors.As(err, &np) {
		t.Fatalf("err = %v, want ErrNoPrevious", err)
	}
	got := readAll(t, dir)
	if got["packratd"] != "d2" || got["pkr"] != "p2" {
		t.Errorf("not installed: %v", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "packratd.previous")); err == nil {
		t.Errorf("packratd.previous left beside no pkr.previous: %v", got)
	}
	if rb, _ := filepath.Glob(filepath.Join(dir, "*.rollback")); len(rb) != 0 {
		t.Errorf("left behind: %v", rb)
	}
	if h.RestorePreviousPair() == nil {
		t.Error("going back worked with no previous pair")
	}
}
