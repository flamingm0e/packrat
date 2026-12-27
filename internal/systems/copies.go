package systems

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	"packrat/internal/config"
	"packrat/internal/copies"
)

// Storing this NAS's copies on a linked system (Phase 20): what package
// replication asks that system over the link. It works over a watch-only
// link: the other system has a permission of its own for it.

// peerCall calls the linked system name about this NAS's copies there.
func (m *Manager) peerCall(ctx context.Context, name, method, path string, body, out any) (config.SystemLink, error) {
	l, err := m.link(name)
	if err != nil {
		return l, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	needs, to := copies.NeedsVersion, "store copies"
	switch path {
	case "/held":
		needs, to = copies.BackVersion, "send copies back"
	case "/settings":
		needs, to = copies.SettingsVersion, "store settings backups"
	}
	err = call(ctx, m.linked(l), method, l.URL+"/api/v1/systems/peer/copies"+path, l.Token, body, out)
	var re *remoteError
	var cc *CertChanged
	switch {
	case err == nil:
	case errors.As(err, &re) && re.Status == http.StatusUnauthorized:
		err = inputErr("%s no longer accepts this NAS's link: link it again", name)
	case errors.As(err, &re) && (re.Status == http.StatusNotFound || re.Status == http.StatusMethodNotAllowed):
		v := ""
		m.mu.Lock()
		if s := m.state[name]; s != nil && s.Version != "" {
			v = " (it has " + s.Version + ")"
		}
		m.mu.Unlock()
		err = inputErr("%s needs Packrat %s or newer to %s%s: update it first", name, needs, to, v)
	case errors.As(err, &re):
		err = inputErr("%s: %s", name, re.Message)
	case errors.As(err, &cc):
		err = inputErr("%s: %v", name, cc)
	default:
		err = inputErr("%s isn't answering: %v", name, err)
	}
	return l, err
}

// CopyInfo asks a linked system whether it stores this NAS's copies, and
// where; host is the address its SSH is reached at (the link's).
func (m *Manager) CopyInfo(ctx context.Context, name string) (in copies.Info, host string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	l, err := m.peerCall(ctx, name, "GET", "", nil, &in)
	if err != nil {
		return in, "", err
	}
	if u, err := url.Parse(l.URL); err == nil {
		host = u.Hostname()
	}
	return in, host, nil
}

// CopyKey gives a linked system the public key this NAS sends copies with.
func (m *Manager) CopyKey(ctx context.Context, name, key string) error {
	_, err := m.peerCall(ctx, name, "POST", "/key", map[string]string{"key": key}, nil)
	return err
}

// CopyPlans tells a linked system this NAS's plans that send copies to it.
func (m *Manager) CopyPlans(ctx context.Context, name string, ps []config.CopyPlan) error {
	_, err := m.peerCall(ctx, name, "POST", "/plans", map[string]any{"plans": ps}, nil)
	return err
}

// CopiesRan tells a linked system that a plan ran, so it removes the
// plan's old copies.
func (m *Manager) CopiesRan(ctx context.Context, name, plan string) (copies.Pruned, error) {
	var p copies.Pruned
	_, err := m.peerCall(ctx, name, "POST", "/ran", map[string]string{"plan": plan}, &p)
	return p, err
}

// CopySettings tells a linked system when this NAS's settings backup runs.
func (m *Manager) CopySettings(ctx context.Context, name string, on bool, at string) error {
	_, err := m.peerCall(ctx, name, "POST", "/settings", map[string]any{"settings": config.CopySettings{On: on, Time: at}}, nil)
	return err
}

// CopyDrop ends a half-received copy there that can't be resumed.
func (m *Manager) CopyDrop(ctx context.Context, name, ds string) error {
	_, err := m.peerCall(ctx, name, "POST", "/drop", map[string]string{"dataset": ds}, nil)
	return err
}

// CopiesHeld lists this NAS's copies on a linked system.
func (m *Manager) CopiesHeld(ctx context.Context, name string) (copies.Held, error) {
	var h copies.Held
	_, err := m.peerCall(ctx, name, "GET", "/held", nil, &h)
	return h, err
}

// CertificateAt is the fingerprint of the certificate the Packrat at host
// has ("": none answers on its usual port).
func CertificateAt(ctx context.Context, host string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	seen := ""
	c := client("", &seen, 3*time.Second)
	defer c.CloseIdleConnections()
	_ = call(ctx, c, "GET", "https://"+net.JoinHostPort(host, "8484")+"/api/v1/health", "", nil, nil) // only its certificate is asked for
	return seen
}
