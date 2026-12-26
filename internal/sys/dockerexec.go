package sys

// A shell in a container, for the terminal in the browser (Phase 10,
// owner 2026-12-12; DockerTerminal.dc.html): an exec with a TTY from
// Docker's Engine API over its socket, with Go's standard library (no
// pseudo-terminal package). Only /bin/sh or /bin/bash, in a container
// named plainly; never in read-only mode.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

// DockerSock is Docker's API socket (tests point it elsewhere).
var DockerSock = "/var/run/docker.sock"

// ExecShells are the shells the terminal may start.
var ExecShells = map[string]bool{"/bin/sh": true, "/bin/bash": true}

var containerRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// Exec is a running shell in a container: read its output, write its
// input, resize its terminal, close it.
type Exec struct {
	conn net.Conn
	br   *bufio.Reader
	id   string
}

func dockerClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", DockerSock)
		}}}
}

// DockerExec starts shell in container with a terminal of cols × rows.
func (h Host) DockerExec(ctx context.Context, container, shell string, cols, rows int) (*Exec, error) {
	if h.ReadOnly == nil || h.ReadOnly() {
		return nil, &ErrNotAllowed{Cmd: "a shell in " + container + " (read-only mode)"}
	}
	if !containerRef.MatchString(container) || !ExecShells[shell] {
		return nil, &ErrNotAllowed{Cmd: "a shell " + shell + " in " + container}
	}
	body, _ := json.Marshal(map[string]any{"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true,
		"Cmd": []string{shell}, "Env": []string{"TERM=xterm-256color"}})
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://docker/containers/"+url.PathEscape(container)+"/exec", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := dockerClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("reaching Docker: %w", err)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("docker: %s", dockerMessage(b, resp.Status))
	}
	var created struct{ Id string }
	if json.Unmarshal(b, &created) != nil || created.Id == "" {
		return nil, fmt.Errorf("docker gave no exec ID")
	}
	// start it on a connection of its own, upgraded to a raw stream
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", DockerSock)
	if err != nil {
		return nil, err
	}
	start := []byte(`{"Detach":false,"Tty":true}`)
	fmt.Fprintf(conn, "POST /exec/%s/start HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n%s",
		url.PathEscape(created.Id), len(start), start)
	br := bufio.NewReader(conn)
	sr, err := http.ReadResponse(br, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if sr.StatusCode != http.StatusSwitchingProtocols && sr.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(sr.Body, 1<<16))
		conn.Close()
		return nil, fmt.Errorf("docker: %s", dockerMessage(b, sr.Status))
	}
	e := &Exec{conn: conn, br: br, id: created.Id}
	e.Resize(ctx, cols, rows) //nolint:errcheck // the shell runs at Docker's default size otherwise
	return e, nil
}

func dockerMessage(b []byte, status string) string {
	var m struct{ Message string }
	if json.Unmarshal(b, &m) == nil && m.Message != "" {
		return m.Message
	}
	return status
}

func (e *Exec) Read(p []byte) (int, error)  { return e.br.Read(p) }
func (e *Exec) Write(p []byte) (int, error) { return e.conn.Write(p) }
func (e *Exec) Close() error                { return e.conn.Close() }

// Resize sets the terminal's size.
func (e *Exec) Resize(ctx context.Context, cols, rows int) error {
	if cols < 2 || rows < 2 || cols > 1000 || rows > 1000 {
		return nil
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://docker/exec/"+url.PathEscape(e.id)+"/resize?h="+strconv.Itoa(rows)+"&w="+strconv.Itoa(cols), nil)
	resp, err := dockerClient().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}
