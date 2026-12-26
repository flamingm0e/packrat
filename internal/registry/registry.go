// Package registry asks container registries which image a tag stands for
// now (Phase 17, owner 2026-12-25), with HEAD requests: nothing is
// downloaded, and Docker Hub doesn't count them as pulls.
package registry

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Ref is an image's name, taken apart.
type Ref struct {
	Host string // docker.io, ghcr.io, registry.lan:5000
	Repo string // library/postgres
	Tag  string
}

// Pinned: the name fixes the exact image, so no tag can move.
func Pinned(image string) bool {
	return strings.Contains(image, "@sha256:") || strings.HasPrefix(image, "sha256:")
}

var (
	repoRE = regexp.MustCompile(`^[a-z0-9]+([._/-]+[a-z0-9]+)*$`)
	tagRE  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	hostRE = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9.-]*|\[[0-9a-fA-F:]+\])(:[0-9]{1,5})?$`)
	digRE  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// Parse reads an image name as docker does: no registry is Docker Hub, no
// tag is latest.
func Parse(image string) (Ref, error) {
	r := Ref{Host: "docker.io", Repo: image, Tag: "latest"}
	if h, rest, ok := strings.Cut(image, "/"); ok && (strings.ContainsAny(h, ".:") || h == "localhost") {
		r.Host, r.Repo = h, rest
	}
	if i := strings.LastIndexByte(r.Repo, ':'); i >= 0 {
		r.Repo, r.Tag = r.Repo[:i], r.Repo[i+1:]
	}
	if r.Host == "index.docker.io" || r.Host == "registry-1.docker.io" {
		r.Host = "docker.io"
	}
	if r.Host == "docker.io" && !strings.Contains(r.Repo, "/") {
		r.Repo = "library/" + r.Repo
	}
	if !hostRE.MatchString(r.Host) || !repoRE.MatchString(r.Repo) || !tagRE.MatchString(r.Tag) {
		return Ref{}, fmt.Errorf("%q isn't an image name Packrat can look up", image)
	}
	return r, nil
}

// ErrLimited: the registry asked for fewer requests.
var ErrLimited = errors.New("the registry says there were too many requests")

// Client looks tags up.
type Client struct {
	// Logins are the user names and passwords by registry (ParseLogins).
	// Each goes only to its own registry and the token server it names.
	Logins map[string]Login
	// Insecure: registries Docker may reach without a valid certificate.
	Insecure func(host string) bool
	// base replaces https://<registry> (tests).
	base func(host string) string
	http *http.Client
}

// Login is a registry's user name and password, or a mark that Docker
// keeps it where Packrat doesn't read it.
type Login struct {
	user, pass string
	Helper     bool
}

// ParseLogins reads Docker's config.json: the logins kept in the file
// itself. Credential helpers are other programs, and aren't run.
func ParseLogins(b []byte) map[string]Login {
	var c struct {
		Auths map[string]struct {
			Auth          string `json:"auth"`
			IdentityToken string `json:"identitytoken"`
		} `json:"auths"`
		CredHelpers map[string]string `json:"credHelpers"`
	}
	out := map[string]Login{}
	if json.Unmarshal(b, &c) != nil {
		return out
	}
	host := func(k string) string {
		k = strings.TrimPrefix(strings.TrimPrefix(k, "https://"), "http://")
		k, _, _ = strings.Cut(k, "/")
		if k == "index.docker.io" || k == "registry-1.docker.io" {
			return "docker.io"
		}
		return k
	}
	for k, a := range c.Auths {
		raw, err := base64.StdEncoding.DecodeString(a.Auth)
		u, p, ok := strings.Cut(string(raw), ":")
		if err != nil || !ok || u == "" || a.IdentityToken != "" {
			out[host(k)] = Login{Helper: true}
			continue
		}
		out[host(k)] = Login{user: u, pass: strings.TrimRight(p, "\x00")}
	}
	for k := range c.CredHelpers {
		out[host(k)] = Login{Helper: true}
	}
	return out
}

// what a tag may stand for: a list of one image per platform, or one image
const accept = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

func (c *Client) client(insecure bool) *http.Client {
	if c.http != nil {
		return c.http
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	if insecure {
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // only where Docker's own settings say so
	}
	return &http.Client{Timeout: 15 * time.Second, Transport: t}
}

// Digest is the digest ref's tag has in its registry now.
func (c *Client) Digest(ctx context.Context, ref Ref) (string, error) {
	insecure := local(ref.Host) || c.Insecure != nil && c.Insecure(ref.Host)
	hc := c.client(insecure)
	bases := []string{"https://" + ref.Host}
	if ref.Host == "docker.io" {
		bases[0] = "https://registry-1.docker.io"
	} else if insecure {
		bases = append(bases, "http://"+ref.Host)
	}
	if c.base != nil {
		bases = []string{c.base(ref.Host)}
	}
	var err error
	for _, b := range bases {
		var d string
		if d, err = c.digest(ctx, hc, b, ref); err == nil || !errors.As(err, new(*url.Error)) {
			return d, err
		}
	}
	return "", reach(ref.Host, err)
}

func local(host string) bool {
	h := host
	if x, _, err := net.SplitHostPort(host); err == nil {
		h = x
	}
	return h == "localhost" || net.ParseIP(strings.Trim(h, "[]")).IsLoopback()
}

// reach says why a registry didn't answer, without the request's address.
func reach(host string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ca x509.UnknownAuthorityError
	switch {
	case errors.As(err, &ca):
		return fmt.Errorf("%s has a certificate this system doesn't trust", host)
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		return fmt.Errorf("%s didn't answer in time", host)
	}
	return fmt.Errorf("can't reach %s: %w", host, err)
}

func (c *Client) digest(ctx context.Context, hc *http.Client, base string, ref Ref) (string, error) {
	u := base + "/v2/" + ref.Repo + "/manifests/" + ref.Tag
	login := c.Logins[ref.Host]
	head := func(auth string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("User-Agent", "packrat")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := hc.Do(req)
		if err == nil {
			res.Body.Close() //nolint:errcheck
		}
		return res, err
	}
	res, err := head("")
	if err != nil {
		return "", err
	}
	if res.StatusCode == http.StatusUnauthorized {
		auth, err := c.authorize(ctx, hc, res.Header.Values("WWW-Authenticate"), ref, login)
		if err != nil {
			return "", err
		}
		if auth != "" {
			if res, err = head(auth); err != nil {
				return "", err
			}
		}
	}
	switch res.StatusCode {
	case http.StatusOK:
		d := res.Header.Get("Docker-Content-Digest")
		if !digRE.MatchString(d) {
			return "", fmt.Errorf("%s doesn't say which image the tag has", ref.Host)
		}
		return d, nil
	case http.StatusTooManyRequests:
		return "", ErrLimited
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		switch {
		case login.Helper:
			return "", fmt.Errorf("%s needs a login, and Docker keeps this one where Packrat doesn't read it", ref.Host)
		case login.user != "":
			return "", fmt.Errorf("%s doesn't have this image, or the login on this system can't see it", ref.Host)
		}
		return "", fmt.Errorf("%s doesn't have this image, or it needs a login", ref.Host)
	}
	return "", fmt.Errorf("%s answered %s", ref.Host, res.Status)
}

var challengeRE = regexp.MustCompile(`([a-zA-Z]+)="([^"]*)"`)

// authorize answers a registry's challenge: its token server gives a token
// that may read this repository only, with or without a login.
func (c *Client) authorize(ctx context.Context, hc *http.Client, challenges []string, ref Ref, login Login) (string, error) {
	basic := ""
	if login.user != "" {
		basic = "Basic " + base64.StdEncoding.EncodeToString([]byte(login.user+":"+login.pass))
	}
	for _, ch := range challenges {
		scheme, rest, _ := strings.Cut(ch, " ")
		if strings.EqualFold(scheme, "Basic") {
			return basic, nil
		}
		if !strings.EqualFold(scheme, "Bearer") {
			continue
		}
		p := map[string]string{}
		for _, m := range challengeRE.FindAllStringSubmatch(rest, -1) {
			p[strings.ToLower(m[1])] = m[2]
		}
		realm, err := url.Parse(p["realm"])
		if err != nil || realm.Host == "" || realm.Scheme != "https" && !(realm.Scheme == "http" && (local(ref.Host) || c.base != nil || c.Insecure != nil && c.Insecure(ref.Host))) {
			return "", fmt.Errorf("%s names a login address that isn't secure", ref.Host)
		}
		q := realm.Query()
		if p["service"] != "" {
			q.Set("service", p["service"])
		}
		q.Set("scope", "repository:"+ref.Repo+":pull")
		realm.RawQuery = q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "packrat")
		if basic != "" {
			req.Header.Set("Authorization", basic)
		}
		res, err := hc.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close() //nolint:errcheck
		switch {
		case res.StatusCode == http.StatusTooManyRequests:
			return "", ErrLimited
		case res.StatusCode != http.StatusOK && basic != "":
			return "", fmt.Errorf("%s refused the login on this system", ref.Host)
		case res.StatusCode != http.StatusOK:
			return "", nil // the registry's own answer says it better
		}
		var t struct {
			Token       string `json:"token"`
			AccessToken string `json:"access_token"`
		}
		if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&t); err != nil {
			return "", fmt.Errorf("%s gave no usable token", ref.Host)
		}
		if t.Token == "" {
			t.Token = t.AccessToken
		}
		return "Bearer " + t.Token, nil
	}
	return "", nil
}
