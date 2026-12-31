package sys

// Containers' logs from Docker's Engine API over its socket (the Docker log
// viewer, owner 2026-12-30). docker compose logs can't mix stacks, nor
// tell what a program wrote as one line; the API gives each piece apart.

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
)

// DockerLogMost is the most lines one read of a container's log asks for.
const DockerLogMost = 50_000

// mostLogPiece is more than Docker puts in one piece (16 KB and the time).
const mostLogPiece = 1 << 20

// DockerLogs reads the newest tail lines of a container's log, oldest
// first, and gives each piece: the time, a space and what was written, with
// its line end, or without one when the next piece goes on with the line.
// It only reads, so it works in read-only mode.
func DockerLogs(ctx context.Context, container string, tail int, piece func(stderr bool, b []byte)) error {
	if !containerRef.MatchString(container) || tail < 1 || tail > DockerLogMost {
		return &ErrNotAllowed{Cmd: fmt.Sprintf("%d lines of the log of %s", tail, container)}
	}
	// (no timeout of its own: ctx ends it)
	c := &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", DockerSock)
		}}}
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://docker/containers/"+url.PathEscape(container)+
		"/logs?stdout=1&stderr=1&timestamps=1&tail="+strconv.Itoa(tail), nil)
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("reaching Docker: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return fmt.Errorf("docker: %s", dockerMessage(b, resp.Status))
	}
	br := bufio.NewReaderSize(resp.Body, 64<<10)
	head, err := br.Peek(4)
	if len(head) == 0 && errors.Is(err, io.EOF) {
		return nil // an empty log
	}
	// A container with a terminal has one plain stream; the others have
	// pieces, each after 8 bytes: 1 (stdout) or 2, three zeros, its length.
	if len(head) == 4 && head[0] <= 2 && head[1] == 0 && head[2] == 0 && head[3] == 0 {
		var h [8]byte
		for {
			if _, err := io.ReadFull(br, h[:]); err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return fmt.Errorf("reading the log: %w", err)
			}
			n := binary.BigEndian.Uint32(h[4:])
			if n > mostLogPiece {
				return errors.New("docker gave a log Packrat can't read")
			}
			b := make([]byte, n)
			if _, err := io.ReadFull(br, b); err != nil {
				return fmt.Errorf("reading the log: %w", err)
			}
			piece(h[0] == 2, b)
		}
	}
	for {
		b, err := br.ReadSlice('\n')
		if len(b) > 0 {
			piece(false, b)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return fmt.Errorf("reading the log: %w", err)
		}
	}
}
