package sys

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A fake Docker API on a socket: exec create, start (upgraded to a raw
// stream that echoes in capitals) and resize.
func TestDockerExec(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	old := DockerSock
	DockerSock = sock
	defer func() { DockerSock = old }()
	var mu sync.Mutex
	var created map[string]any
	var resized string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /containers/{name}/exec", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		json.NewDecoder(r.Body).Decode(&created) //nolint:errcheck
		created["name"] = r.PathValue("name")
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"Id":"e1"}`)) //nolint:errcheck
	})
	mux.HandleFunc("POST /exec/e1/start", func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body) //nolint:errcheck // as Docker does, before the stream
		c, brw, _ := w.(http.Hijacker).Hijack()
		brw.WriteString("HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n") //nolint:errcheck
		brw.Flush()                                                                             //nolint:errcheck
		go func() {
			defer c.Close()
			buf := make([]byte, 64)
			for {
				n, err := brw.Read(buf)
				if err != nil {
					return
				}
				c.Write([]byte(strings.ToUpper(string(buf[:n])))) //nolint:errcheck
			}
		}()
	})
	mux.HandleFunc("POST /exec/e1/resize", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		resized = r.URL.RawQuery
		mu.Unlock()
	})
	go http.Serve(ln, mux) //nolint:errcheck
	h := Host{ReadOnly: func() bool { return false }}
	ctx := context.Background()
	e, err := h.DockerExec(ctx, "photos-immich-server-1", "/bin/bash", 120, 40)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.Write([]byte("ls\n")) //nolint:errcheck
	buf := make([]byte, 16)
	n, _ := io.ReadAtLeast(e, buf, 3)
	if string(buf[:n]) != "LS\n" {
		t.Errorf("stream = %q", buf[:n])
	}
	mu.Lock()
	if created["name"] != "photos-immich-server-1" || created["Tty"] != true || resized != "h=40&w=120" {
		t.Errorf("created %v, resized %q", created, resized)
	}
	mu.Unlock()
	// refused: read-only mode, another shell, a strange name
	if _, err := (Host{ReadOnly: func() bool { return true }}).DockerExec(ctx, "x", "/bin/sh", 80, 24); err == nil {
		t.Error("read-only mode")
	}
	if _, err := h.DockerExec(ctx, "x", "/usr/bin/python3", 80, 24); err == nil {
		t.Error("another program")
	}
	if _, err := h.DockerExec(ctx, "../x", "/bin/sh", 80, 24); err == nil {
		t.Error("a strange name")
	}
}
