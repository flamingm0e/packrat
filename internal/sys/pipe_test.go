package sys

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// When the receiving end stops early (the target is full, the connection is
// lost), the sending end stops too, and the receiver's words are the error.
func TestPipeEndsWithTheReceiver(t *testing.T) {
	done := make(chan error, 1)
	go func() {
		done <- pipe(context.Background(), exec.Command("sh", "-c", "yes"), exec.Command("sh", "-c", "head -c 100000 >/dev/null; echo quota exceeded >&2; exit 1"), []string{"zfs", "send"}, []string{"zfs", "receive"}, nil)
	}()
	select {
	case err := <-done:
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Cmd != "zfs receive" || !strings.Contains(ee.Stderr, "quota exceeded") {
			t.Errorf("err = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the sender waits for a receiver that's gone")
	}
}

func TestPipe(t *testing.T) {
	var lines []string
	err := pipe(context.Background(), exec.Command("sh", "-c", "echo size 3 >&2; echo abc"), exec.Command("sh", "-c", `test "$(cat)" = abc`), []string{"zfs", "send"}, []string{"zfs", "receive"}, func(l string) { lines = append(lines, l) })
	if err != nil || strings.Join(lines, "|") != "size 3" {
		t.Errorf("%v %q", err, lines)
	}
	// a copy coming from another host: that side says why it stopped
	from := []string{"ssh", "packrat-copies-1@backup-02", "zfs", "send"}
	for _, c := range []struct{ send, recv, cmd, words string }{
		{"echo Connection reset >&2; exit 255", "echo checksum mismatch or incomplete stream. >&2; exit 1", "zfs send on backup-02", "reset"},
		{"yes; exit 255", "head -c 100000 >/dev/null; echo out of space >&2; exit 1", "zfs receive", "out of space"},
	} {
		err := pipe(context.Background(), exec.Command("sh", "-c", c.send), exec.Command("sh", "-c", c.recv), from, []string{"zfs", "receive"}, nil)
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Cmd != c.cmd || !strings.Contains(ee.Stderr, c.words) {
			t.Errorf("%s: %v", c.send, err)
		}
	}
	// the sender fails: an error, and the receiver sees the end
	if err := pipe(context.Background(), exec.Command("sh", "-c", "echo no such snapshot >&2; exit 2"), exec.Command("cat"), []string{"zfs", "send"}, []string{"zfs", "receive"}, nil); err == nil || !strings.Contains(err.Error(), "no such snapshot") {
		t.Errorf("%v", err)
	}
}
