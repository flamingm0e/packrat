package main

import (
	"slices"
	"testing"
)

func TestSigninRule(t *testing.T) {
	mk := func(who, header, skip string, none, tell bool) signinFlags {
		e, b := "", false
		return signinFlags{who: &who, header: &header, skip: &skip, client: &e, app: &e, provider: &e, lasts: &e, none: &none, tell: &tell, key: &b, noKey: &b}
	}
	r, err := mk("group:family, robin@example.com", "X-WebAuth-User", "/a/*,/b", false, true).rule()
	if err != nil || !r.Require || !slices.Equal(r.Groups, []string{"family"}) || !slices.Equal(r.People, []string{"robin@example.com"}) || !slices.Equal(r.Skip, []string{"/a/*", "/b"}) || !r.Tell {
		t.Errorf("%+v %v", r, err)
	}
	if r, err = mk("anyone", "", "", false, false).rule(); err != nil || !r.Anyone {
		t.Errorf("%+v %v", r, err)
	}
	if r, err = mk("", "", "", true, false).rule(); err != nil || r == nil || r.Require {
		t.Errorf("%+v %v", r, err)
	}
	if r, err = mk("", "", "", false, false).rule(); err != nil || r != nil {
		t.Errorf("%+v %v", r, err)
	}
	for _, f := range []signinFlags{mk("anyone", "", "", true, false), mk("", "", "/a", false, false), mk("anyone", "X-User", "", false, false)} {
		if _, err := f.rule(); err == nil {
			t.Error("taken")
		}
	}
	for s, want := range map[string]int{"24h": 24, "30d": 720, "48": 48, "x": 0, "-1d": 0} {
		if h, err := lastsHours(s); h != want || (err != nil) != (want == 0) {
			t.Errorf("%s: %d %v", s, h, err)
		}
	}
}
