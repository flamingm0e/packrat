package auth

import (
	"fmt"
	"testing"
	"time"
)

func TestPassword(t *testing.T) {
	if _, err := HashPassword("7-chars"); err == nil {
		t.Error("7-character password accepted")
	}
	if _, err := HashPassword("8-chars!"); err != nil {
		t.Errorf("8-character password refused: %v", err)
	}
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "correct horse battery") || CheckPassword(h, "correct horse batterY") {
		t.Error("check failed")
	}
	for _, bad := range []string{"", "x$y", "pbkdf2-sha256$10$aa$bb", "md5$1$a$b"} {
		if CheckPassword(bad, "anything") {
			t.Errorf("malformed hash %q accepted", bad)
		}
	}
}

func TestTOTPRFC6238(t *testing.T) {
	// RFC 6238 Appendix B test vector: secret "12345678901234567890" (SHA1).
	secret := b32.EncodeToString([]byte("12345678901234567890"))
	for ts, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"} {
		got, err := TOTPCode(secret, time.Unix(ts, 0))
		if err != nil || got != want {
			t.Errorf("t=%d: got %s, want %s", ts, got, want)
		}
	}
	now := time.Unix(1234567890, 0)
	code, _ := TOTPCode(secret, now.Add(-30*time.Second))
	if !CheckTOTP(secret, code, now) {
		t.Error("previous step should be accepted (clock drift)")
	}
	old, _ := TOTPCode(secret, now.Add(-90*time.Second))
	if CheckTOTP(secret, old, now) {
		t.Error("a code from 90 s ago must be rejected")
	}
}

func TestSessions(t *testing.T) {
	s := &Sessions{Idle: time.Hour, Absolute: 24 * time.Hour}
	now := time.Now()
	tok, _ := s.New("admin", RoleAdmin, now)
	if _, ok := s.Get(tok, now.Add(30*time.Minute)); !ok {
		t.Fatal("fresh session missing")
	}
	if _, ok := s.Get(tok, now.Add(90*time.Minute+30*time.Minute+time.Second)); ok {
		t.Error("idle session should expire")
	}
	tok2, _ := s.New("admin", RoleAdmin, now)
	s.DeleteUser("admin")
	if _, ok := s.Get(tok2, now); ok {
		t.Error("DeleteUser should end sessions")
	}
}

func TestThrottle(t *testing.T) {
	var th Throttle
	now := time.Now()
	fail := func(addr string) {
		a, _ := th.Begin(addr, now)
		if a == nil {
			t.Fatalf("%s refused early", addr)
		}
		a.Fail(now)
	}
	for i := 0; i < 4; i++ {
		fail("1.2.3.4")
	}
	a, _ := th.Begin("1.2.3.4", now)
	if a == nil {
		t.Fatal("4 failures should not block")
	}
	a.Fail(now)
	if a, _ := th.Begin("1.2.3.4", now); a != nil {
		t.Error("5 failures should block briefly")
	}
	if a, _ := th.Begin("5.6.7.8", now); a == nil {
		t.Error("other addresses unaffected")
	} else {
		a.OK()
	}
	// after the wait, one attempt at a time
	later := now.Add(2 * time.Second)
	a, _ = th.Begin("1.2.3.4", later)
	if a == nil {
		t.Fatal("allowed again after the wait")
	}
	if b, _ := th.Begin("1.2.3.4", later); b != nil {
		t.Error("a second parallel attempt while locked out")
	}
	a.OK()
	if a, _ := th.Begin("1.2.3.4", later); a == nil {
		t.Error("success clears the throttle")
	}
}

// Parallel attempts count before they're checked (#71), and IPv6
// addresses in one /64 share a count.
func TestThrottleBurst(t *testing.T) {
	var th Throttle
	now := time.Now()
	n := 0
	for i := 0; i < 60; i++ {
		if a, _ := th.Begin(fmt.Sprintf("2001:db8::%x", i), now); a != nil {
			n++
		}
	}
	if n != 5 {
		t.Errorf("%d of 60 parallel attempts let through, want 5", n)
	}
}

func TestTOTPGuard(t *testing.T) {
	secret, _ := NewTOTPSecret()
	now := time.Now()
	code, _ := TOTPCode(secret, now)
	var g TOTPGuard
	if !g.Check("admin", secret, code, now) {
		t.Fatal("first use refused")
	}
	if g.Check("admin", secret, code, now.Add(10*time.Second)) {
		t.Error("the same code worked twice")
	}
	prev, _ := TOTPCode(secret, now.Add(-30*time.Second))
	if g.Check("admin", secret, prev, now) {
		t.Error("an earlier step's code worked after a later one")
	}
	next, _ := TOTPCode(secret, now.Add(30*time.Second))
	if !g.Check("admin", secret, next, now.Add(30*time.Second)) {
		t.Error("the next code was refused")
	}
}

// The throttle remembers only addresses with failed logins, forgets them
// an hour after the last one, and never grows without limit (#102).
func TestThrottleTableStaysSmall(t *testing.T) {
	th := &Throttle{}
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	// requests that never fail (malformed, or successful) leave nothing
	for i := 0; i < 1000; i++ {
		a, _ := th.Begin(fmt.Sprintf("2001:db8:%x::1", i), now)
		if i%2 == 0 {
			a.Drop()
		} else {
			a.OK()
		}
	}
	if len(th.m) != 0 {
		t.Fatalf("%d entries after requests without a failure", len(th.m))
	}
	// failures stay, up to the cap; past it new addresses wait
	for i := 0; i < maxThrottled+50; i++ {
		if a, _ := th.Begin(fmt.Sprintf("2001:db8:%x:%x::1", i>>16, i&0xffff), now); a != nil {
			a.Fail(now)
		}
	}
	if len(th.m) != maxThrottled {
		t.Fatalf("%d entries, want the cap %d", len(th.m), maxThrottled)
	}
	if a, wait := th.Begin("192.0.2.9", now); a != nil || wait <= 0 {
		t.Error("a new address got in while the table is full")
	}
	// an hour later they're gone, and logins work again
	later := now.Add(61 * time.Minute)
	a, _ := th.Begin("192.0.2.9", later)
	if a == nil || len(th.m) != 1 {
		t.Errorf("after an hour: attempt=%v entries=%d", a != nil, len(th.m))
	}
	a.OK()
}
