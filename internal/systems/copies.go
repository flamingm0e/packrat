package systems

import (
	"context"
	"errors"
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
		err = inputErr("%s needs Packrat %s or newer to store copies%s: update it first", name, copies.NeedsVersion, v)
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

// CopyDrop ends a half-received copy there that can't be resumed.
func (m *Manager) CopyDrop(ctx context.Context, name, ds string) error {
	_, err := m.peerCall(ctx, name, "POST", "/drop", map[string]string{"dataset": ds}, nil)
	return err
}
