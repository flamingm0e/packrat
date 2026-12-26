// Package dnsapi changes DNS records at the providers Packrat knows:
// Cloudflare (an API token with DNS edit on the zone) and DuckDNS (an
// account token). Dynamic DNS keeps an A record up to date with it; the
// reverse proxy sets the TXT records that prove a name to Let's Encrypt
// (owner, 2026-12-13).
package dnsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Doer makes HTTP requests (tests answer them).
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Get makes one request (20 seconds at most) and reads up to 1 MiB of
// the answer. A token goes as a bearer token; a body as JSON.
func Get(ctx context.Context, d Doer, agent, method, u, token string, body any) ([]byte, int, error) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", agent)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := d.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return b, res.StatusCode, err
}

// Redact keeps a secret out of an error message.
func Redact(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "…")
}

// CloudflareAPI is Cloudflare's API.
const CloudflareAPI = "https://api.cloudflare.com/client/v4"

// Cloudflare talks to Cloudflare's API with an API token.
type Cloudflare struct {
	HTTP  Doer
	Token string
	Agent string // User-Agent
}

type cfResult struct {
	Success bool `json:"success"`
	Errors  []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Result json.RawMessage `json:"result"`
}

func (c Cloudflare) call(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	b, _, err := Get(ctx, c.HTTP, c.Agent, method, CloudflareAPI+path, c.Token, body)
	if err != nil {
		return nil, fmt.Errorf("Cloudflare: %s", Redact(err.Error(), c.Token))
	}
	var r cfResult
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("Cloudflare: an answer it couldn't read")
	}
	if !r.Success {
		msg := "failed"
		if len(r.Errors) > 0 {
			msg = r.Errors[0].Message
		}
		return nil, fmt.Errorf("Cloudflare: %s", msg)
	}
	return r.Result, nil
}

// Verify checks the token can do what Packrat needs: see the zones.
// Not /user/tokens/verify: it answers "Invalid API Token" for tokens an
// account owns (made under the account's API Tokens, not My Profile),
// which work fine for DNS.
func (c Cloudflare) Verify(ctx context.Context) error {
	res, err := c.call(ctx, http.MethodGet, "/zones?per_page=5", nil)
	if err != nil {
		return fmt.Errorf("%w (use an API token with Zone · DNS · Edit on the zone, not the Global API Key)", err)
	}
	var zones []struct{ ID string }
	json.Unmarshal(res, &zones) //nolint:errcheck
	if len(zones) == 0 {
		return errors.New("Cloudflare: the token can't see any zone (give it Zone · DNS · Edit on the zone that holds your names)")
	}
	return nil
}

// Zone finds the zone that holds name: the longest suffix Cloudflare has.
func (c Cloudflare) Zone(ctx context.Context, name string) (string, error) {
	labels := strings.Split(name, ".")
	for i := 0; i < len(labels)-1; i++ {
		res, err := c.call(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(strings.Join(labels[i:], ".")), nil)
		if err != nil {
			return "", err
		}
		var zones []struct{ ID string }
		json.Unmarshal(res, &zones) //nolint:errcheck
		if len(zones) > 0 {
			return zones[0].ID, nil
		}
	}
	return "", fmt.Errorf("Cloudflare: no zone of yours holds %s (or the token can't see it)", name)
}

// Record is a DNS record.
type Record struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

// Records lists the zone's records of one type and name.
func (c Cloudflare) Records(ctx context.Context, zone, typ, name string) ([]Record, error) {
	res, err := c.call(ctx, http.MethodGet, "/zones/"+zone+"/dns_records?type="+typ+"&name="+url.QueryEscape(name), nil)
	if err != nil {
		return nil, err
	}
	var recs []Record
	json.Unmarshal(res, &recs) //nolint:errcheck
	return recs, nil
}

// Create adds a record and returns its ID.
func (c Cloudflare) Create(ctx context.Context, zone string, rec map[string]any) (string, error) {
	res, err := c.call(ctx, http.MethodPost, "/zones/"+zone+"/dns_records", rec)
	if err != nil {
		return "", err
	}
	var r Record
	json.Unmarshal(res, &r) //nolint:errcheck
	return r.ID, nil
}

// Patch changes a record.
func (c Cloudflare) Patch(ctx context.Context, zone, id string, change map[string]any) error {
	_, err := c.call(ctx, http.MethodPatch, "/zones/"+zone+"/dns_records/"+id, change)
	return err
}

// Delete removes a record.
func (c Cloudflare) Delete(ctx context.Context, zone, id string) error {
	_, err := c.call(ctx, http.MethodDelete, "/zones/"+zone+"/dns_records/"+id, nil)
	return err
}

// DuckDNSUpdate is DuckDNS's update URL.
const DuckDNSUpdate = "https://www.duckdns.org/update"

// DuckDNSSub is the DuckDNS domain a name is under: "home" for
// home.duckdns.org and for photos.home.duckdns.org ("" if none).
func DuckDNSSub(name string) string {
	rest, ok := strings.CutSuffix(name, ".duckdns.org")
	if !ok || rest == "" {
		return ""
	}
	return rest[strings.LastIndex(rest, ".")+1:]
}

// DuckDNS sends one update: query holds what changes (ip=…, or
// txt=…, or clear=true&txt=…).
func DuckDNS(ctx context.Context, d Doer, agent, sub, token, query string) error {
	u := DuckDNSUpdate + "?domains=" + url.QueryEscape(sub) + "&token=" + url.QueryEscape(token) + "&" + query
	b, code, err := Get(ctx, d, agent, http.MethodGet, u, "", nil)
	if err != nil {
		return fmt.Errorf("DuckDNS: %s", Redact(Redact(err.Error(), url.QueryEscape(token)), token))
	}
	if code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(string(b)), "OK") {
		return fmt.Errorf("DuckDNS said %q (a wrong token or name?)", strings.TrimSpace(string(b)))
	}
	return nil
}

// ErrProvider is a provider Packrat doesn't know.
var ErrProvider = errors.New("provider: cloudflare or duckdns")

// Cleanup is a TXT record to remove again: enough to do it later, after
// a restart (it holds no secret).
type Cleanup struct {
	Provider string `json:"provider"`
	FQDN     string `json:"fqdn"`
	Zone     string `json:"zone,omitempty"` // cloudflare
	ID       string `json:"id,omitempty"`   // cloudflare
	Sub      string `json:"sub,omitempty"`  // duckdns
	Tries    int    `json:"tries,omitempty"`
}

// Remove removes the record.
func (c Cleanup) Remove(ctx context.Context, d Doer, agent, token string) error {
	switch c.Provider {
	case "cloudflare":
		return Cloudflare{HTTP: d, Token: token, Agent: agent}.Delete(ctx, c.Zone, c.ID)
	case "duckdns":
		return DuckDNS(ctx, d, agent, c.Sub, token, "txt=removed&clear=true")
	}
	return ErrProvider
}

// SetTXT sets a TXT record proving a name: at Cloudflare a new record
// (others of the same name stay: Let's Encrypt accepts any), at DuckDNS
// the domain's one TXT value. The Cleanup removes it again.
func SetTXT(ctx context.Context, d Doer, agent, provider, token, fqdn, value string) (Cleanup, error) {
	switch provider {
	case "cloudflare":
		c := Cloudflare{HTTP: d, Token: token, Agent: agent}
		zone, err := c.Zone(ctx, strings.TrimPrefix(fqdn, "_acme-challenge."))
		if err != nil {
			return Cleanup{}, err
		}
		id, err := c.Create(ctx, zone, map[string]any{"type": "TXT", "name": fqdn, "content": value, "ttl": 60})
		if err != nil {
			return Cleanup{}, err
		}
		return Cleanup{Provider: provider, FQDN: fqdn, Zone: zone, ID: id}, nil
	case "duckdns":
		sub := DuckDNSSub(fqdn)
		if sub == "" {
			return Cleanup{}, fmt.Errorf("DuckDNS only holds names under duckdns.org, not %s", strings.TrimPrefix(fqdn, "_acme-challenge."))
		}
		if err := DuckDNS(ctx, d, agent, sub, token, "txt="+url.QueryEscape(value)+"&verbose=true"); err != nil {
			return Cleanup{}, err
		}
		return Cleanup{Provider: provider, FQDN: fqdn, Sub: sub}, nil
	}
	return Cleanup{}, ErrProvider
}
