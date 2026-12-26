package pangolin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Doer makes HTTP requests (tests answer them).
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// client is Pangolin's integration API (/v1), with an organization's API
// key (its ID and secret, "id.secret").
type client struct {
	http Doer
	base string // https://api.example.com/v1
	key  string
}

// apiError is an answer that isn't a success.
type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "Pangolin refused the API key (" + e.Message + ")"
	case http.StatusForbidden:
		return "the API key may not do this (" + e.Message + "): give it the permissions the guide lists, in Pangolin › API keys"
	}
	return fmt.Sprintf("Pangolin's API: %d %s", e.Status, e.Message)
}

func (c *client) call(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("Pangolin's API (%s) can't be reached: %w", req.URL.Host, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var env struct {
		Data    json.RawMessage `json:"data"`
		Success bool            `json:"success"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		if resp.StatusCode >= 300 {
			return &apiError{resp.StatusCode, strings.TrimSpace(string(b[:min(len(b), 200)]))}
		}
		return fmt.Errorf("Pangolin's API answered something else than JSON (is %s its API, ending in /v1?)", c.base)
	}
	if resp.StatusCode >= 300 || !env.Success {
		return &apiError{resp.StatusCode, env.Message}
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

type apiSite struct {
	SiteID int    `json:"siteId"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Online bool   `json:"online"`
	NewtID string `json:"newtId"`
}

func (c *client) sites(ctx context.Context, org string) ([]apiSite, error) {
	var all []apiSite
	for page := 1; page <= 50; page++ {
		var d struct {
			Sites      []apiSite `json:"sites"`
			Pagination struct {
				Total int `json:"total"`
			} `json:"pagination"`
		}
		if err := c.call(ctx, "GET", "/org/"+org+"/sites?pageSize=100&page="+strconv.Itoa(page), nil, &d); err != nil {
			return nil, err
		}
		all = append(all, d.Sites...)
		if len(d.Sites) == 0 || len(all) >= d.Pagination.Total {
			break
		}
	}
	return all, nil
}

func (c *client) site(ctx context.Context, id int) (*apiSite, error) {
	var s apiSite
	if err := c.call(ctx, "GET", "/site/"+strconv.Itoa(id), nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// boolish is a flag Pangolin sends as true/false or 1/0.
type boolish bool

func (b *boolish) UnmarshalJSON(p []byte) error {
	s := string(p)
	*b = boolish(s == "true" || (s != "0" && s != "false" && s != "null" && s != `""`))
	return nil
}

type apiTarget struct {
	TargetID int    `json:"targetId"`
	SiteID   int    `json:"siteId"`
	IP       string `json:"ip"`
	Port     int    `json:"port"`
	Enabled  bool   `json:"enabled"`
	Method   string `json:"method"`
}

type apiResource struct {
	ResourceID   int         `json:"resourceId"`
	Name         string      `json:"name"`
	FullDomain   string      `json:"fullDomain"`
	Mode         string      `json:"mode"`
	ProxyPort    *int        `json:"proxyPort"`
	Enabled      bool        `json:"enabled"`
	SSO          boolish     `json:"sso"`
	PasswordID   *int        `json:"passwordId"`
	PincodeID    *int        `json:"pincodeId"`
	HeaderAuthID *int        `json:"headerAuthId"`
	Whitelist    boolish     `json:"whitelist"`
	MTLS         boolish     `json:"mtls"`
	DomainID     string      `json:"domainId"`
	Targets      []apiTarget `json:"targets"`
}

func (c *client) resources(ctx context.Context, org string, site int) ([]apiResource, error) {
	var all []apiResource
	for page := 1; page <= 50; page++ {
		var d struct {
			Resources  []apiResource `json:"resources"`
			Pagination struct {
				Total int `json:"total"`
			} `json:"pagination"`
		}
		if err := c.call(ctx, "GET", fmt.Sprintf("/org/%s/resources?siteId=%d&pageSize=100&page=%d", org, site, page), nil, &d); err != nil {
			return nil, err
		}
		all = append(all, d.Resources...)
		if len(d.Resources) == 0 || len(all) >= d.Pagination.Total {
			break
		}
	}
	return all, nil
}

type apiDomain struct {
	DomainID   string `json:"domainId"`
	BaseDomain string `json:"baseDomain"`
	Type       string `json:"type"` // wildcard, ns, cname
	Verified   bool   `json:"verified"`
	Failed     bool   `json:"failed"`
}

func (c *client) domains(ctx context.Context, org string) ([]apiDomain, error) {
	var d struct {
		Domains []apiDomain `json:"domains"`
	}
	if err := c.call(ctx, "GET", "/org/"+org+"/domains?limit=1000", nil, &d); err != nil {
		return nil, err
	}
	return d.Domains, nil
}

type apiPolicy struct {
	ID    int     `json:"resourcePolicyId"`
	SSO   boolish `json:"sso"`
	IdpID *int    `json:"idpId"`
	Name  string  `json:"name"`
	Roles []struct {
		RoleID int `json:"roleId"`
	} `json:"roles"`
	Users []struct {
		UserID string `json:"userId"`
	} `json:"users"`
}

func (c *client) policies(ctx context.Context, resource int) (def, shared *apiPolicy, err error) {
	var d struct {
		Default *apiPolicy `json:"defaultPolicy"`
		Shared  *apiPolicy `json:"sharedPolicy"`
	}
	if err := c.call(ctx, "GET", fmt.Sprintf("/resource/%d/policies", resource), nil, &d); err != nil {
		return nil, nil, err
	}
	return d.Default, d.Shared, nil
}

// setSignIn turns Pangolin's sign-in (SSO) on or off on a policy, keeping
// who may sign in.
func (c *client) setSignIn(ctx context.Context, p *apiPolicy, on bool) error {
	body := map[string]any{"sso": on, "userIds": []string{}, "roleIds": []int{}}
	for _, r := range p.Roles {
		body["roleIds"] = append(body["roleIds"].([]int), r.RoleID)
	}
	for _, u := range p.Users {
		body["userIds"] = append(body["userIds"].([]string), u.UserID)
	}
	if p.IdpID != nil {
		body["skipToIdpId"] = *p.IdpID
	}
	return c.call(ctx, "POST", fmt.Sprintf("/resource-policy/%d/access-control", p.ID), body, nil)
}

func (c *client) createResource(ctx context.Context, org, name, subdomain, domain string) (int, error) {
	var r apiResource
	body := map[string]any{"name": name, "domainId": domain, "mode": "http"}
	if subdomain != "" {
		body["subdomain"] = subdomain
	}
	if err := c.call(ctx, "PUT", "/org/"+org+"/resource", body, &r); err != nil {
		return 0, err
	}
	if r.ResourceID == 0 {
		return 0, fmt.Errorf("Pangolin's API didn't say which resource it made")
	}
	return r.ResourceID, nil
}

func (c *client) createTarget(ctx context.Context, resource, site int, host string, port int, method string) error {
	return c.call(ctx, "PUT", fmt.Sprintf("/resource/%d/target", resource),
		map[string]any{"siteId": site, "ip": host, "port": port, "method": method, "enabled": true}, nil)
}

func (c *client) updateTarget(ctx context.Context, target int, host string, port int, method string) error {
	return c.call(ctx, "POST", fmt.Sprintf("/target/%d", target), map[string]any{"ip": host, "port": port, "method": method}, nil)
}

// hostHeader: a reverse proxy name behind the target: Pangolin asks
// Caddy for that name (TLS and Host).
func (c *client) hostHeader(ctx context.Context, resource int, name string) error {
	var v any
	if name != "" {
		v = name
	}
	return c.call(ctx, "POST", fmt.Sprintf("/resource/%d", resource), map[string]any{"tlsServerName": v, "setHostHeader": v}, nil)
}

func (c *client) deleteResource(ctx context.Context, resource int) error {
	return c.call(ctx, "DELETE", fmt.Sprintf("/resource/%d", resource), nil, nil)
}
