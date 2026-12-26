package ddns

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/dnsapi"
	"packrat/internal/sys"
)

type kv map[string]string

func (k kv) Value(key string) (string, error) { return k[key], nil }
func (k kv) SetValue(key, v string) error     { k[key] = v; return nil }

// web answers requests by URL prefix and records them.
type web struct {
	answers map[string]string // URL prefix → body
	codes   map[string]int
	calls   []string
}

func (w *web) Do(r *http.Request) (*http.Response, error) {
	u := r.URL.String()
	w.calls = append(w.calls, r.Method+" "+u)
	for p, b := range w.answers {
		if strings.HasPrefix(u, p) {
			code := 200
			if c, ok := w.codes[p]; ok {
				code = c
			}
			return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(b))}, nil
		}
	}
	return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func rig(t *testing.T) (*Manager, *web, *sys.Fake, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	w := &web{answers: map[string]string{IPURL: "fl=x\nip=203.0.113.48\nts=1\n"}, codes: map[string]int{}}
	f := &sys.Fake{Dir: t.TempDir(), Files: map[string]string{}}
	m := &Manager{Store: &config.Store{Dir: t.TempDir()}, Files: f, HTTP: w, KV: kv{}, Now: func() time.Time { return now }}
	return m, w, f, &now
}

// the token is written root-only, read back for updates
func serveToken(f *sys.Fake) {
	f.Files[TokenFile] = "token.txt"
}

func TestDuckDNS(t *testing.T) {
	m, w, f, now := rig(t)
	ctx := context.Background()
	w.answers["https://www.duckdns.org/update"] = "OK"
	v, err := m.Set(ctx, Request{Provider: "duckdns", Name: "Home.duckdns.org", Token: "dd-secret-token"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Written[TokenFile] != "dd-secret-token\n" {
		t.Errorf("token file = %q", f.Written[TokenFile])
	}
	// (the fake reads files from Dir: put the written token there)
	writeTo(t, f, "token.txt", f.Written[TokenFile])
	serveToken(f)
	v, _ = m.Set(ctx, Request{Provider: "duckdns", Name: "home.duckdns.org"}) // the saved token stays
	if v.IP != "203.0.113.48" || v.Error != "" || v.Name != "home.duckdns.org" {
		t.Fatalf("view = %+v (calls %q)", v, w.calls)
	}
	if last := w.calls[len(w.calls)-1]; last != "GET https://www.duckdns.org/update?domains=home&token=dd-secret-token&ip=203.0.113.48" {
		t.Errorf("update = %s", last)
	}
	// unchanged 5 minutes later: checked, not sent
	*now = now.Add(5 * time.Minute)
	n := len(w.calls)
	m.Check(ctx, false)
	if len(w.calls) != n+1 {
		t.Errorf("an unchanged address was sent again: %q", w.calls[n:])
	}
	// the address changes: sent
	w.answers[IPURL] = "ip=198.51.100.9\n"
	*now = now.Add(5 * time.Minute)
	m.Check(ctx, false)
	v, _ = m.Read()
	if v.IP != "198.51.100.9" || !v.Changed.Equal(*now) {
		t.Errorf("after the change: %+v", v)
	}
	// DuckDNS refuses: the error says so, without the token
	w.answers["https://www.duckdns.org/update"] = "KO"
	m.Check(ctx, true)
	v, _ = m.Read()
	if !strings.Contains(v.Error, "DuckDNS said \"KO\"") || strings.Contains(v.Error, "dd-secret") {
		t.Errorf("error = %q", v.Error)
	}
	// read-only mode: nothing is checked
	m.Managing = func() bool { return false }
	n = len(w.calls)
	m.Check(ctx, true)
	if len(w.calls) != n {
		t.Error("checked in read-only mode")
	}
}

func TestCloudflare(t *testing.T) {
	m, w, f, _ := rig(t)
	ctx := context.Background()
	writeTo(t, f, "token.txt", "cf-token\n")
	serveToken(f)
	w.answers[dnsapi.CloudflareAPI+"/zones?name=nas.home.example.com"] = `{"success":true,"result":[]}`
	w.answers[dnsapi.CloudflareAPI+"/zones?name=home.example.com"] = `{"success":true,"result":[]}`
	w.answers[dnsapi.CloudflareAPI+"/zones?name=example.com"] = `{"success":true,"result":[{"id":"z1"}]}`
	w.answers[dnsapi.CloudflareAPI+"/zones/z1/dns_records?type=A&name=nas.home.example.com"] = `{"success":true,"result":[{"id":"r1","content":"192.0.2.1"}]}`
	w.answers[dnsapi.CloudflareAPI+"/zones/z1/dns_records/r1"] = `{"success":true,"result":{}}`
	if _, err := m.Set(ctx, Request{Provider: "cloudflare", Name: "nas.home.example.com", Token: "cf-token"}); err != nil {
		t.Fatal(err)
	}
	v, _ := m.Read()
	if v.Error != "" || v.IP != "203.0.113.48" || w.calls[len(w.calls)-1] != "PATCH "+dnsapi.CloudflareAPI+"/zones/z1/dns_records/r1" {
		t.Errorf("view %+v, calls %q", v, w.calls)
	}
}

func TestSetChecks(t *testing.T) {
	m, _, _, _ := rig(t)
	ctx := context.Background()
	for _, q := range []Request{
		{Provider: "duckdns", Name: "home.example.com", Token: "x"},
		{Provider: "duckdns", Name: "home.duckdns.org"},
		{Provider: "url", Name: "nas.example.com", URL: "http://x.example.com/?ip={ip}"},
		{Provider: "url", Name: "nas.example.com", URL: "https://x.example.com/update"},
		{Provider: "dyn", Name: "nas.example.com", Token: "x"},
	} {
		if _, err := m.Set(ctx, q); err == nil {
			t.Errorf("accepted %+v", q)
		}
	}
}

func writeTo(t *testing.T, f *sys.Fake, name, data string) {
	t.Helper()
	if err := osWriteFile(f.Dir+"/"+name, []byte(data)); err != nil {
		t.Fatal(err)
	}
}

type pausedWeb struct {
	w             *web
	began, resume chan bool
}

func (w *pausedWeb) Do(r *http.Request) (*http.Response, error) {
	if r.URL.String() == IPURL && w.began != nil {
		close(w.began)
		w.began = nil
		<-w.resume
	}
	return w.w.Do(r)
}
func TestProviderSwitchDuringCheck(t *testing.T) {
	m, w, f, _ := rig(t)
	ctx := context.Background()
	m.KV = nil
	m.Store.SaveDDNS(&config.DDNS{Provider: "duckdns", Name: "home.duckdns.org"})
	f.WriteFile(TokenFile, []byte("dummy-first"))
	began, resume := make(chan bool), make(chan bool)
	m.HTTP = &pausedWeb{w, began, resume}
	checked, switched := make(chan bool), make(chan bool)
	go func() { m.Check(ctx, true); close(checked) }()
	<-began
	go func() {
		if _, err := m.Set(ctx, Request{Provider: "cloudflare", Name: "second.example.org", Token: "dummy-second"}); err != nil {
			t.Error(err)
		}
		close(switched)
	}()
	for i := 0; i < 100 && m.Name() != "second.example.org"; i++ {
		time.Sleep(time.Millisecond)
	}
	close(resume)
	<-checked
	<-switched
	for _, call := range w.calls {
		if strings.Contains(call, "duckdns.org") {
			if strings.Contains(call, "dummy-second") {
				t.Fatal("sent the new provider token to the old provider")
			}
		}
	}
}
