package dnsapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type answers map[string]string // path → body

func (a answers) Do(r *http.Request) (*http.Response, error) {
	b, ok := a[strings.TrimPrefix(r.URL.String(), CloudflareAPI)]
	if !ok {
		b = `{"success":false,"errors":[{"message":"Invalid API Token"}]}`
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b))}, nil
}

// The token check lists zones: an account-owned token, which
// /user/tokens/verify refuses, passes; a bad token says what kind of
// token to use; a token that sees no zone says so.
func TestCloudflareVerify(t *testing.T) {
	ctx := context.Background()
	ok := answers{"/zones?per_page=5": `{"success":true,"result":[{"id":"z1"}]}`}
	if err := (Cloudflare{HTTP: ok, Token: "t"}).Verify(ctx); err != nil {
		t.Errorf("a token that sees a zone: %v", err)
	}
	if err := (Cloudflare{HTTP: answers{}, Token: "t"}).Verify(ctx); err == nil || !strings.Contains(err.Error(), "not the Global API Key") {
		t.Errorf("a bad token: %v", err)
	}
	none := answers{"/zones?per_page=5": `{"success":true,"result":[]}`}
	if err := (Cloudflare{HTTP: none, Token: "t"}).Verify(ctx); err == nil || !strings.Contains(err.Error(), "can't see any zone") {
		t.Errorf("no zones: %v", err)
	}
}
