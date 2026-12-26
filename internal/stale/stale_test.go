package stale

import (
	"sync/atomic"
	"testing"
	"time"
)

func wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never happened: %s", what)
		}
	}
}

// An answer past its age is returned at once, and fetched again behind
// the request, once, however many ask meanwhile.
func TestServesStaleWhileItFetches(t *testing.T) {
	var c Cache[int]
	var n atomic.Int32
	gate := make(chan struct{})
	fetch := func() int {
		v := int(n.Add(1))
		if v > 1 {
			<-gate
		}
		return v
	}
	t0 := time.Unix(1000, 0)
	if v := c.Get("a", t0, time.Minute, false, fetch); v != 1 {
		t.Fatalf("first = %d", v)
	}
	if v := c.Get("a", t0.Add(30*time.Second), time.Minute, false, fetch); v != 1 || n.Load() != 1 {
		t.Fatalf("within its age: %d after %d fetches", v, n.Load())
	}
	late := t0.Add(2 * time.Minute)
	for i := 0; i < 3; i++ {
		if v := c.Get("a", late, time.Minute, false, fetch); v != 1 { // would hang here if it waited
			t.Fatalf("past its age = %d, want the old answer", v)
		}
	}
	close(gate)
	wait(t, "the new answer", func() bool { return c.Get("a", late, time.Minute, false, fetch) == 2 })
	if n.Load() != 2 {
		t.Errorf("%d fetches, want 2", n.Load())
	}
	// keys are apart
	if v := c.Get("b", late, time.Minute, false, func() int { return 7 }); v != 7 {
		t.Errorf("another key = %d", v)
	}
}

// fresh waits for a new answer; so does the Get after Forget, and a fetch
// that began before Forget isn't kept.
func TestFreshAndForgetWait(t *testing.T) {
	var c Cache[string]
	t0 := time.Unix(1000, 0)
	c.Get("a", t0, time.Minute, false, func() string { return "old" })
	if v := c.Get("a", t0, time.Minute, true, func() string { return "fresh" }); v != "fresh" {
		t.Fatalf("fresh = %q", v)
	}

	began, gate := make(chan struct{}), make(chan struct{})
	c.Get("a", t0.Add(time.Hour), time.Minute, false, func() string { close(began); <-gate; return "before the change" })
	<-began
	c.Forget("a")
	if v := c.Get("a", t0.Add(time.Hour), time.Minute, false, func() string { return "after the change" }); v != "after the change" {
		t.Fatalf("after Forget = %q", v)
	}
	close(gate)
	time.Sleep(20 * time.Millisecond)
	if v := c.Get("a", t0.Add(time.Hour), time.Minute, false, func() string { return "again" }); v != "after the change" {
		t.Errorf("the fetch from before Forget was kept: %q", v)
	}
	c.Reset()
	if v := c.Get("a", t0.Add(time.Hour), time.Minute, false, func() string { return "after Reset" }); v != "after Reset" {
		t.Errorf("after Reset = %q", v)
	}
}

// Those who must wait share one fetch.
func TestWaitersShareAFetch(t *testing.T) {
	var c Cache[int]
	var n atomic.Int32
	gate := make(chan struct{})
	got := make(chan int, 4)
	for i := 0; i < 4; i++ {
		go func() {
			got <- c.Get("a", time.Unix(0, 0), time.Minute, false, func() int { n.Add(1); <-gate; return 5 })
		}()
	}
	wait(t, "a fetch", func() bool { return n.Load() >= 1 })
	time.Sleep(20 * time.Millisecond)
	close(gate)
	for i := 0; i < 4; i++ {
		if v := <-got; v != 5 {
			t.Errorf("waiter got %d", v)
		}
	}
	if n.Load() != 1 {
		t.Errorf("%d fetches for four waiters", n.Load())
	}
}

// GetWithin stops waiting when it is late, answers false, and the fetch
// still lands for the next Get.
func TestGetWithinGivesUpWaiting(t *testing.T) {
	var c Cache[string]
	now := time.Unix(1000, 0)
	release := make(chan struct{})
	fetch := func() string { <-release; return "answer" }
	late := make(chan time.Time)
	close(late)
	if v, ok := c.GetWithin("k", now, time.Minute, false, late, fetch); ok || v != "" {
		t.Fatalf("got %q, %v before the fetch ended", v, ok)
	}
	// still the same fetch: a second caller doesn't start another
	if v, ok := c.GetWithin("k", now, time.Minute, false, late, func() string { t.Error("second fetch"); return "" }); ok || v != "" {
		t.Fatalf("got %q, %v", v, ok)
	}
	close(release)
	if v, ok := c.GetWithin("k", now, time.Minute, false, nil, fetch); !ok || v != "answer" {
		t.Fatalf("after the fetch: %q, %v", v, ok)
	}
	// fresh and late: the answer it had, marked not new
	release = make(chan struct{})
	if v, ok := c.GetWithin("k", now, time.Minute, true, late, fetch); ok || v != "answer" {
		t.Fatalf("fresh but late: %q, %v", v, ok)
	}
	close(release)
}
