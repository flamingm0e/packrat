// Package ws is a small WebSocket server (RFC 6455) on Go's standard
// library, for the terminal in the browser (Phase 10, owner 2026-12-12:
// no Go module for it). Server side only: no extensions, no compression;
// client frames must be masked; fragmented messages are joined.
package ws

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"packrat/internal/tz"
)

// Message types.
const (
	Text   = 1
	Binary = 2
	close_ = 8
	ping   = 9
	pong   = 10
)

// MaxMessage bounds one message from the client.
const MaxMessage = 1 << 20

// ErrClosed means the other side closed the connection.
var ErrClosed = errors.New("websocket closed")

// Conn is an upgraded connection.
type Conn struct {
	c  net.Conn
	br *bufio.Reader
	wm sync.Mutex
}

// SameOrigin reports whether the request's Origin (if any) names the host
// it was sent to: a page elsewhere can't open a socket with the user's
// cookies (cross-site WebSocket hijacking).
func SameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true // not a browser
	}
	u, err := url.Parse(o)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

const guid = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// Accept answers a WebSocket handshake and takes over the connection.
func Accept(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	if r.Method != http.MethodGet || !headerHas(r.Header, "Connection", "upgrade") || !headerHas(r.Header, "Upgrade", "websocket") ||
		r.Header.Get("Sec-WebSocket-Version") != "13" {
		http.Error(w, "a WebSocket is expected here", http.StatusBadRequest)
		return nil, errors.New("not a websocket handshake")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if b, err := base64.StdEncoding.DecodeString(key); err != nil || len(b) != 16 {
		http.Error(w, "bad Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("bad key")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "this connection can't be upgraded", http.StatusInternalServerError)
		return nil, errors.New("not hijackable")
	}
	c, brw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + guid))
	resp := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n"
	c.SetDeadline(time.Time{}) //nolint:errcheck // the server's timeouts don't apply to a long-lived socket
	if _, err := c.Write([]byte(resp)); err != nil {
		c.Close()
		return nil, err
	}
	return &Conn{c: c, br: brw.Reader}, nil
}

func headerHas(h http.Header, k, v string) bool {
	for _, s := range h.Values(k) {
		for _, p := range strings.Split(s, ",") {
			if strings.EqualFold(strings.TrimSpace(p), v) {
				return true
			}
		}
	}
	return false
}

// Read returns the next text or binary message; pings are answered.
func (c *Conn) Read() (int, []byte, error) {
	var msg []byte
	op := 0
	for {
		fin, o, data, err := c.frame()
		if err != nil {
			return 0, nil, err
		}
		switch o {
		case ping:
			c.write(pong, data) //nolint:errcheck
			continue
		case pong:
			continue
		case close_:
			c.write(close_, data) //nolint:errcheck
			return 0, nil, ErrClosed
		case 0: // continuation
			if op == 0 {
				return 0, nil, errors.New("continuation without a start")
			}
		case Text, Binary:
			if op != 0 {
				return 0, nil, errors.New("a new message inside a fragmented one")
			}
			op = o
		default:
			return 0, nil, errors.New("unknown opcode")
		}
		if len(msg)+len(data) > MaxMessage {
			return 0, nil, errors.New("message too large")
		}
		msg = append(msg, data...)
		if fin {
			return op, msg, nil
		}
	}
}

func (c *Conn) frame() (fin bool, op int, data []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(c.br, h[:]); err != nil {
		return
	}
	fin, op = h[0]&0x80 != 0, int(h[0]&0x0f)
	if h[0]&0x70 != 0 {
		return false, 0, nil, errors.New("reserved bits set")
	}
	if h[1]&0x80 == 0 {
		return false, 0, nil, errors.New("client frames must be masked")
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(c.br, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(c.br, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if op >= 8 && (n > 125 || !fin) {
		return false, 0, nil, errors.New("bad control frame")
	}
	if n > MaxMessage {
		return false, 0, nil, errors.New("frame too large")
	}
	var mask [4]byte
	if _, err = io.ReadFull(c.br, mask[:]); err != nil {
		return
	}
	data = make([]byte, n)
	if _, err = io.ReadFull(c.br, data); err != nil {
		return
	}
	for i := range data {
		data[i] ^= mask[i%4]
	}
	return
}

// Write sends one message (Text or Binary).
func (c *Conn) Write(op int, data []byte) error { return c.write(op, data) }

func (c *Conn) write(op int, data []byte) error {
	c.wm.Lock()
	defer c.wm.Unlock()
	h := []byte{0x80 | byte(op)}
	switch n := len(data); {
	case n < 126:
		h = append(h, byte(n))
	case n < 1<<16:
		h = append(h, 126, byte(n>>8), byte(n))
	default:
		h = append(h, 127)
		h = binary.BigEndian.AppendUint64(h, uint64(n))
	}
	c.c.SetWriteDeadline(tz.Now().Add(30 * time.Second)) //nolint:errcheck
	if _, err := c.c.Write(append(h, data...)); err != nil {
		return err
	}
	return nil
}

// Close sends a close frame (1000, or code with reason) and closes.
func (c *Conn) Close(code int, reason string) error {
	if code == 0 {
		code = 1000
	}
	b := binary.BigEndian.AppendUint16(nil, uint16(code))
	c.write(close_, append(b, reason...)) //nolint:errcheck
	return c.c.Close()
}
