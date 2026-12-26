package ws

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// client: a handshake and masked frames, as a browser sends them.
type client struct {
	c  net.Conn
	br *bufio.Reader
}

func dial(t *testing.T, url string, hdr map[string]string) (*client, *http.Response) {
	t.Helper()
	c, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 16)
	rand.Read(key) //nolint:errcheck
	req := "GET /sh HTTP/1.1\r\nHost: " + strings.TrimPrefix(url, "http://") + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: " + base64.StdEncoding.EncodeToString(key) + "\r\n"
	for k, v := range hdr {
		req += k + ": " + v + "\r\n"
	}
	c.Write([]byte(req + "\r\n")) //nolint:errcheck
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &client{c, br}, resp
}

func (cl *client) send(fin bool, op byte, data []byte) {
	b0 := op
	if fin {
		b0 |= 0x80
	}
	h := []byte{b0}
	if len(data) < 126 {
		h = append(h, 0x80|byte(len(data)))
	} else {
		h = append(h, 0x80|126)
		h = binary.BigEndian.AppendUint16(h, uint16(len(data)))
	}
	mask := []byte{1, 2, 3, 4}
	m := make([]byte, len(data))
	for i := range data {
		m[i] = data[i] ^ mask[i%4]
	}
	cl.c.Write(append(append(h, mask...), m...)) //nolint:errcheck
}

func (cl *client) recv(t *testing.T) (byte, []byte) {
	t.Helper()
	var h [2]byte
	if _, err := io.ReadFull(cl.br, h[:]); err != nil {
		t.Fatal(err)
	}
	n := int(h[1] & 0x7f)
	if n == 126 {
		var b [2]byte
		io.ReadFull(cl.br, b[:]) //nolint:errcheck
		n = int(binary.BigEndian.Uint16(b[:]))
	}
	d := make([]byte, n)
	io.ReadFull(cl.br, d) //nolint:errcheck
	return h[0] & 0x0f, d
}

func TestEcho(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !SameOrigin(r) {
			http.Error(w, "origin", http.StatusForbidden)
			return
		}
		c, err := Accept(w, r)
		if err != nil {
			return
		}
		defer c.Close(1000, "")
		for {
			op, msg, err := c.Read()
			if err != nil {
				return
			}
			c.Write(op, append([]byte("echo:"), msg...)) //nolint:errcheck
		}
	}))
	defer srv.Close()
	cl, resp := dial(t, srv.URL, nil)
	if resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") == "" {
		t.Fatalf("handshake: %v", resp.Status)
	}
	cl.send(true, Binary, []byte("ls -l\r"))
	if op, d := cl.recv(t); op != Binary || string(d) != "echo:ls -l\r" {
		t.Errorf("echo: %d %q", op, d)
	}
	// a fragmented text message, with a ping between its parts
	cl.send(false, Text, []byte("hel"))
	cl.send(true, ping, []byte("p"))
	cl.send(true, 0, []byte("lo"))
	if op, d := cl.recv(t); op != pong || string(d) != "p" {
		t.Errorf("pong: %d %q", op, d)
	}
	if op, d := cl.recv(t); op != Text || string(d) != "echo:hello" {
		t.Errorf("fragments: %d %q", op, d)
	}
	big := strings.Repeat("x", 300)
	cl.send(true, Binary, []byte(big))
	if _, d := cl.recv(t); string(d) != "echo:"+big {
		t.Errorf("long message: %d bytes", len(d))
	}
	cl.send(true, close_, []byte{0x03, 0xe8})
	if op, _ := cl.recv(t); op != close_ {
		t.Errorf("close: %d", op)
	}
	// another site's page: refused
	_, resp = dial(t, srv.URL, map[string]string{"Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin: %s", resp.Status)
	}
	_, resp = dial(t, srv.URL, map[string]string{"Origin": srv.URL})
	if resp.StatusCode != 101 {
		t.Errorf("same origin: %s", resp.Status)
	}
}

// an unmasked client frame is refused
func TestUnmasked(t *testing.T) {
	got := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := Accept(w, r)
		if err != nil {
			got <- err
			return
		}
		_, _, err = c.Read()
		got <- err
	}))
	defer srv.Close()
	cl, _ := dial(t, srv.URL, nil)
	cl.c.Write([]byte{0x82, 0x02, 'h', 'i'}) //nolint:errcheck
	if err := <-got; err == nil || !strings.Contains(err.Error(), "masked") {
		t.Errorf("unmasked: %v", err)
	}
}
