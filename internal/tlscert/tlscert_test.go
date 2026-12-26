package tlscert

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestEnsureGeneratesOnceAndKeepsKeyPrivate(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "tls/cert.pem"), filepath.Join(dir, "tls/key.pem")
	_, fp1, err := Ensure(cert, key, []string{"vault-dev", "192.168.122.55"})
	if err != nil {
		t.Fatal(err)
	}
	_, fp2, _ := Ensure(cert, key, nil)
	if fp1 != fp2 || len(fp1) != 95 {
		t.Errorf("fingerprint changed or malformed: %s / %s", fp1, fp2)
	}
	if fi, _ := os.Stat(key); fi.Mode().Perm() != 0o600 {
		t.Errorf("key mode %v", fi.Mode().Perm())
	}
}

func TestSplitServesHTTPSAndRedirectsHTTP(t *testing.T) {
	dir := t.TempDir()
	cert, _, err := Ensure(filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem"), []string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	tl, pl := Split(ln)
	go (&http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "secure") })}).Serve(tls.NewListener(tl, &tls.Config{Certificates: []tls.Certificate{cert}}))
	go (&http.Server{Handler: RedirectHandler()}).Serve(pl)
	defer ln.Close()
	addr := ln.Addr().String()

	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Get("https://" + addr + "/x")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	if string(b) != "secure" {
		t.Errorf("https body %q", b)
	}
	r, err = c.Get("http://" + addr + "/storage?x=1")
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != http.StatusPermanentRedirect || !strings.HasPrefix(r.Header.Get("Location"), "https://"+addr+"/storage?x=1") {
		t.Errorf("redirect: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
}

// flakyListener fails its first Accept with EMFILE, then hands out one
// connection.
type flakyListener struct {
	net.Listener
	n int
}

func (l *flakyListener) Accept() (net.Conn, error) {
	l.n++
	if l.n == 1 {
		return nil, &net.OpError{Op: "accept", Net: "tcp", Err: syscall.EMFILE}
	}
	return l.Listener.Accept()
}

// A temporary accept error doesn't stop the listener (#72).
func TestSplitSurvivesTemporaryAcceptError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, plainLn := Split(&flakyListener{Listener: ln})
	go func() {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err == nil {
			c.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
			time.Sleep(time.Second)
			c.Close()
		}
	}()
	c, err := plainLn.Accept()
	if err != nil {
		t.Fatalf("accept after EMFILE: %v", err)
	}
	c.Close()
}
