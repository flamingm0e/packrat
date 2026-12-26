package steps

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// host records what steps do; fail names the commands and paths that fail.
type host struct {
	ran     []string
	written map[string]string
	fail    map[string]bool
}

func (h *host) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	c := strings.Join(append([]string{name}, args...), " ")
	h.ran = append(h.ran, c)
	if h.fail[c] {
		return []byte("bad line 3"), errors.New("exit status 255")
	}
	return nil, nil
}

// The rest of sys.Runner: steps never read.
func (h *host) ReadFile(string) ([]byte, error)      { return nil, os.ErrNotExist }
func (h *host) ReadHead(string, int) ([]byte, error) { return nil, os.ErrNotExist }
func (h *host) ReadTail(string, int) ([]byte, error) { return nil, os.ErrNotExist }
func (h *host) ModTime(string) (time.Time, error)    { return time.Time{}, os.ErrNotExist }
func (h *host) Glob(string) ([]string, error)        { return nil, nil }

func (h *host) WriteFile(path string, data []byte) error {
	if h.fail[path] {
		return errors.New("read-only file system")
	}
	if h.written == nil {
		h.written = map[string]string{}
	}
	h.written[path] = string(data)
	return nil
}

func TestRunInOrder(t *testing.T) {
	h := &host{}
	log, err := Run(context.Background(), h, []Step{
		{Path: "/etc/ssh/sshd_config.d/50-packrat.conf", Data: []byte("new")},
		{Cmd: []string{"sshd", "-t"}, Check: true, Undo: map[string][]byte{"/etc/ssh/sshd_config.d/50-packrat.conf": []byte("old")}},
		{Cmd: []string{"systemctl", "reload", "sshd"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"~ /etc/ssh/sshd_config.d/50-packrat.conf", "$ sshd -t", "$ systemctl reload sshd"}; !slices.Equal(log, want) {
		t.Errorf("log = %q", log)
	}
	if h.written["/etc/ssh/sshd_config.d/50-packrat.conf"] != "new" {
		t.Errorf("written = %v", h.written)
	}
}

// A failed check puts the files back and stops: nothing after it runs.
func TestFailedCheckPutsBack(t *testing.T) {
	h := &host{fail: map[string]bool{"sshd -t": true}}
	log, err := Run(context.Background(), h, []Step{
		{Path: "/etc/a", Data: []byte("new a")},
		{Path: "/etc/b", Data: []byte("new b")},
		{Cmd: []string{"sshd", "-t"}, Check: true, Undo: map[string][]byte{"/etc/b": []byte("old b"), "/etc/a": []byte("old a")}, Fail: "the check failed"},
		{Cmd: []string{"systemctl", "reload", "sshd"}},
	})
	var se *Error
	if !errors.As(err, &se) || !strings.Contains(err.Error(), "the check failed: exit status 255") || !strings.Contains(err.Error(), "bad line 3") {
		t.Fatalf("err = %v", err)
	}
	if h.written["/etc/a"] != "old a" || h.written["/etc/b"] != "old b" {
		t.Errorf("not put back: %v", h.written)
	}
	if slices.Contains(h.ran, "systemctl reload sshd") {
		t.Error("ran past the failed check")
	}
	if want := []string{"~ /etc/a", "~ /etc/b", "$ sshd -t", "~ /etc/a (put back)", "~ /etc/b (put back)"}; !slices.Equal(log, want) {
		t.Errorf("log = %q", log)
	}
}

// A failed command that isn't a check stops without putting anything back.
func TestFailedCommandStops(t *testing.T) {
	h := &host{fail: map[string]bool{"systemctl reload sshd": true}}
	_, err := Run(context.Background(), h, []Step{
		{Cmd: []string{"systemctl", "reload", "sshd"}, Undo: map[string][]byte{"/etc/a": []byte("old")}},
		{Cmd: []string{"true"}},
	})
	if err == nil || h.written["/etc/a"] != "" || slices.Contains(h.ran, "true") {
		t.Errorf("err = %v, written %v, ran %v", err, h.written, h.ran)
	}
}

// Putting a file back can fail too: the error says so.
func TestPutBackFails(t *testing.T) {
	h := &host{fail: map[string]bool{"sshd -t": true, "/etc/a": true}}
	_, err := Run(context.Background(), h, []Step{
		{Cmd: []string{"sshd", "-t"}, Check: true, Undo: map[string][]byte{"/etc/a": []byte("old")}, Fail: "the check failed"},
	})
	if err == nil || !strings.Contains(err.Error(), "putting /etc/a back failed too") {
		t.Errorf("err = %v", err)
	}
}

// A file that can't be written stops the steps.
func TestWriteFails(t *testing.T) {
	h := &host{fail: map[string]bool{"/etc/a": true}}
	_, err := Run(context.Background(), h, []Step{{Path: "/etc/a", Data: []byte("x")}, {Cmd: []string{"true"}}})
	if err == nil || !strings.Contains(err.Error(), "writing /etc/a") || len(h.ran) != 0 {
		t.Errorf("err = %v, ran %v", err, h.ran)
	}
}

// An empty step is a bug: an error, not a panic (#165).
func TestEmptyStep(t *testing.T) {
	h := &host{}
	if _, err := Run(context.Background(), h, []Step{{}}); err == nil {
		t.Error("an empty step ran")
	}
	if _, err := Run(context.Background(), h, []Step{{Cmd: []string{}}}); err == nil {
		t.Error("an empty command ran")
	}
}

func TestCommands(t *testing.T) {
	got := Commands([]Step{{Path: "/etc/a"}, {Cmd: []string{"sshd", "-t"}}, {Cmd: []string{"systemctl", "reload", "sshd"}}})
	if want := []string{"sshd -t", "systemctl reload sshd"}; !slices.Equal(got, want) {
		t.Errorf("commands = %q", got)
	}
}

func TestDiff(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want []string
	}{
		{"", "x\ny\n", []string{"+ x", "+ y"}},
		{"x\ny\n", "x\ny\n", nil},
		{"x\ny\nz\n", "x\nz\nw\n", []string{"- y", "+ w"}},
		{"a\n", "b\n", []string{"- a", "+ b"}},
	} {
		if got := Diff(c.a, c.b); !slices.Equal(got, c.want) {
			t.Errorf("Diff(%q, %q) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}
