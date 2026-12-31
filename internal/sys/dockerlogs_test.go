package sys

import (
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDockerLogs(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	old := DockerSock
	DockerSock = sock
	defer func() { DockerSock = old }()
	frame := func(kind byte, s string) string {
		h := []byte{kind, 0, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
		return string(h) + s
	}
	body := map[string]string{
		"plain": "2026-12-28T15:20:22Z one\r\n2026-12-28T15:20:23Z two", "empty": "",
		"pieces": frame(1, "2026-12-28T15:20:22Z out\n") + frame(2, "2026-12-28T15:20:23Z err\n"),
		"cut":    frame(1, "2026-12-28T15:20:22Z out\n") + "\x01\x00",
		"huge":   "\x01\x00\x00\x00\xff\xff\xff\xff",
	}
	var query string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/{name}/logs", func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		b, ok := body[r.PathValue("name")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"No such container: x"}`)) //nolint:errcheck
			return
		}
		w.Write([]byte(b)) //nolint:errcheck
	})
	go http.Serve(ln, mux) //nolint:errcheck
	read := func(name string) ([]string, error) {
		var got []string
		err := DockerLogs(context.Background(), name, 20, func(stderr bool, b []byte) {
			s := string(b)
			if stderr {
				s = "E " + s
			}
			got = append(got, s)
		})
		return got, err
	}
	for name, want := range map[string][]string{
		"plain":  {"2026-12-28T15:20:22Z one\r\n", "2026-12-28T15:20:23Z two"},
		"pieces": {"2026-12-28T15:20:22Z out\n", "E 2026-12-28T15:20:23Z err\n"}, "empty": nil} {
		if got, err := read(name); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s = %q %v", name, got, err)
		}
	}
	if query != "stdout=1&stderr=1&timestamps=1&tail=20" {
		t.Errorf("asked %s", query)
	}
	for _, name := range []string{"cut", "huge"} {
		if _, err := read(name); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := read("gone"); err == nil || !strings.Contains(err.Error(), "No such container") {
		t.Errorf("gone: %v", err)
	}
	if _, err := read("../x"); err == nil {
		t.Error("a strange name")
	}
	if err := DockerLogs(context.Background(), "plain", DockerLogMost+1, nil); err == nil {
		t.Error("too many lines")
	}
}
