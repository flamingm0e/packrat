// Package stale keeps the last answer of a slow question (a repository in
// the cloud, another host, every snapshot of a pool) so a page never waits
// for an answer it already has: an answer past its age is still returned,
// and asked for again behind the request, once. A page that polls more
// often than the answer ages would otherwise wait on every expiry.
//
// Only the first question, a fresh one, and the one after Forget wait, and
// with GetWithin only so long: what is asked may never answer (a server
// that is down), and the page must still come up.
package stale

import (
	"sync"
	"time"
)

// Cache holds answers by key. The zero value is ready to use.
type Cache[V any] struct {
	mu sync.Mutex
	m  map[string]*entry[V]
}

type entry[V any] struct {
	v      V
	at     time.Time
	has    bool
	flight *flight[V]
}

// flight is one fetch; everyone who must wait for it shares it.
type flight[V any] struct {
	done chan struct{}
	v    V
}

// Get returns key's answer. One younger than ttl at now is returned as it
// is; an older one is returned too, and fetch runs behind it. With no
// answer yet, or fresh, Get waits for fetch (one fetch for all who wait).
// fetch outlives the request that started it: it must not use a context
// that ends with the request.
func (c *Cache[V]) Get(key string, now time.Time, ttl time.Duration, fresh bool, fetch func() V) V {
	v, _ := c.GetWithin(key, now, ttl, fresh, nil, fetch)
	return v
}

// GetWithin is Get that stops waiting when late is closed or sent to (nil:
// it waits like Get). It then answers false, with the answer it had before
// if any (the zero value if none), and fetch goes on: its answer is there
// for the next Get.
func (c *Cache[V]) GetWithin(key string, now time.Time, ttl time.Duration, fresh bool, late <-chan time.Time, fetch func() V) (V, bool) {
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]*entry[V]{}
	}
	e := c.m[key]
	if e == nil {
		e = &entry[V]{}
		c.m[key] = e
	}
	if e.has && !fresh {
		if now.Sub(e.at) >= ttl {
			c.start(key, e, now, fetch)
		}
		v := e.v
		c.mu.Unlock()
		return v, true
	}
	f := c.start(key, e, now, fetch)
	old := e.v
	c.mu.Unlock()
	select {
	case <-f.done:
		return f.v, true
	case <-late:
		return old, false
	}
}

// start runs fetch for e unless a fetch runs; c.mu is held.
func (c *Cache[V]) start(key string, e *entry[V], now time.Time, fetch func() V) *flight[V] {
	if e.flight != nil {
		return e.flight
	}
	f := &flight[V]{done: make(chan struct{})}
	e.flight = f
	go func() {
		f.v = fetch()
		c.mu.Lock()
		e.flight = nil
		// not after Forget or Reset: this fetch began before the change
		if c.m[key] == e {
			e.v, e.at, e.has = f.v, now, true
		}
		c.mu.Unlock()
		close(f.done)
	}()
	return f
}

// Forget drops key's answer (what it describes changed): the next Get
// waits for a new one, and a fetch that runs now isn't kept.
func (c *Cache[V]) Forget(key string) {
	c.mu.Lock()
	delete(c.m, key)
	c.mu.Unlock()
}

// Reset drops every answer.
func (c *Cache[V]) Reset() {
	c.mu.Lock()
	c.m = nil
	c.mu.Unlock()
}
