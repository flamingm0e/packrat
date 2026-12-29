// Package tlscert creates and loads the self-signed certificate packratd
// uses for HTTPS, and serves HTTPS and an HTTP→HTTPS redirect on one port.
package tlscert

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"packrat/internal/tz"
)

// Ensure loads cert/key, generating a self-signed pair for hosts if
// either file is missing. It returns the certificate and its SHA-256
// fingerprint (what the UI and `pkr status` show for verification).
func Ensure(certPath, keyPath string, hosts []string) (tls.Certificate, string, error) {
	_, errC := os.Stat(certPath)
	_, errK := os.Stat(keyPath)
	if errors.Is(errC, fs.ErrNotExist) || errors.Is(errK, fs.ErrNotExist) {
		if err := generate(certPath, keyPath, hosts); err != nil {
			return tls.Certificate{}, "", err
		}
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return cert, Fingerprint(cert.Certificate[0]), nil
}

// Fingerprint formats a DER certificate's SHA-256 as AA:BB:….
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func generate(certPath, keyPath string, hosts []string) error {
	cert, key, err := New(hosts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		return err
	}
	return os.WriteFile(certPath, cert, 0o644)
}

// New makes a self-signed certificate for hosts, and its key (both PEM).
func New(hosts []string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: firstOr(hosts, "packrat"), Organization: []string{"Packrat (self-signed)"}},
		NotBefore:             tz.Now().Add(-time.Hour),
		NotAfter:              tz.Now().AddDate(5, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tpl.IPAddresses = append(tpl.IPAddresses, ip)
		} else if h != "" {
			tpl.DNSNames = append(tpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), nil
}

func firstOr(s []string, def string) string {
	if len(s) > 0 && s[0] != "" {
		return s[0]
	}
	return def
}

// LocalHosts returns names and addresses this machine is reached by:
// hostname, hostname.local, localhost and every non-loopback IP.
func LocalHosts() []string {
	var out []string
	if h, err := os.Hostname(); err == nil && h != "" {
		short, _, _ := strings.Cut(h, ".")
		out = append(out, h)
		if short != h {
			out = append(out, short)
		}
		out = append(out, short+".local")
	}
	out = append(out, "localhost", "127.0.0.1", "::1")
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				out = append(out, n.IP.String())
			}
		}
	}
	return out
}

// Split separates one TCP listener into TLS connections and plain-HTTP
// connections (first byte 0x16 = TLS handshake), so a single port can
// serve HTTPS and redirect http:// requests to it.
func Split(ln net.Listener) (tlsLn, plainLn net.Listener) {
	s := &splitter{ln: ln, tls: make(chan net.Conn), plain: make(chan net.Conn), done: make(chan struct{})}
	go s.loop()
	return &chanListener{s, s.tls}, &chanListener{s, s.plain}
}

type splitter struct {
	ln         net.Listener
	tls, plain chan net.Conn
	done       chan struct{}
}

func (s *splitter) loop() {
	defer close(s.done)
	var delay time.Duration
	for {
		c, err := s.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// Out of file descriptors and the like: wait and try again, as
			// http.Server.Serve does, instead of stopping the web UI.
			delay = min(max(2*delay, 5*time.Millisecond), time.Second)
			time.Sleep(delay)
			continue
		}
		delay = 0
		go func() {
			c.SetReadDeadline(tz.Now().Add(10 * time.Second))
			br := bufio.NewReader(c)
			b, err := br.Peek(1)
			c.SetReadDeadline(time.Time{})
			if err != nil {
				c.Close()
				return
			}
			pc := &peekedConn{Conn: c, r: br}
			ch := s.plain
			if b[0] == 0x16 {
				ch = s.tls
			}
			select {
			case ch <- pc:
			case <-s.done:
				c.Close()
			}
		}()
	}
}

type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (p *peekedConn) Read(b []byte) (int, error) { return p.r.Read(b) }

type chanListener struct {
	s  *splitter
	ch chan net.Conn
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.s.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error   { return l.s.ln.Close() }
func (l *chanListener) Addr() net.Addr { return l.s.ln.Addr() }
