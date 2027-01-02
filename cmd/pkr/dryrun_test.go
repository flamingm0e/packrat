package main

import "testing"

// #256: a command that changes things without a plan refuses --dry-run;
// reading and planning commands don't.
func TestNoDryRun(t *testing.T) {
	for _, c := range []struct {
		args  []string
		probe bool
		want  string
	}{
		{[]string{"files", "rm", "photos/a.jpg"}, false, "files rm"},
		{[]string{"notify", "test"}, false, "notify test"},
		{[]string{"mode", "manage"}, false, "mode manage"},
		{[]string{"user", "webdav", "add", "robin"}, false, "user webdav add"},
		{[]string{"user", "webdav", "list"}, false, ""},
		{[]string{"pool", "scan"}, false, ""},
		{[]string{"pool", "scan"}, true, "pool scan --probe"},
		{[]string{"pool", "create", "tank"}, false, ""},  // plans first
		{[]string{"apps", "add"}, false, ""},             // honors --dry-run
		{[]string{"stack", "start", "media"}, false, ""}, // plans first
		{[]string{"files", "ls", "photos"}, false, ""},   // reads
		{[]string{"files", "edit", "docs:a.txt"}, false, "files edit"},
		{[]string{"stack", "auto-update", "web", "on"}, false, "stack auto-update"},
		{[]string{"stack", "check", "daily", "off"}, false, "stack check"},
		{[]string{"stack", "check"}, false, ""}, // only looks
		{[]string{"backup", "coverage", "needed", "media", "no"}, false, "backup coverage needed"},
		{[]string{"backup", "coverage", "offsite", "b2", "yes"}, false, "backup coverage offsite"},
		{[]string{"backup", "coverage", "show", "media"}, false, ""},
		{[]string{"remote", "remove", "demo"}, false, "remote remove"}, // #304
		{[]string{"remote", "unmount", "demo"}, false, "remote unmount"},
		{[]string{"remote", "add", "demo", "local"}, false, "remote add"},
		{[]string{"remote", "import", "x.conf"}, false, "remote import"},
		{[]string{"remote", "mount", "demo"}, false, ""}, // plans first
		{[]string{"remote", "test", "demo"}, false, ""},  // only checks
		// #317: linked systems change at once
		{[]string{"systems", "code"}, false, "systems code"},
		{[]string{"systems", "link", "nas2"}, false, "systems link"},
		{[]string{"systems", "set", "nas2"}, false, "systems set"},
		{[]string{"systems", "remove", "nas2"}, false, "systems remove"},
		{[]string{"systems", "allow", "nas2", "watch"}, false, "systems allow"},
		{[]string{"systems", "revoke", "nas2"}, false, "systems revoke"},
		{[]string{"systems", "allow-copies", "nas2"}, false, ""}, // plans first
		{[]string{"systems", "hand-over", "nas2"}, false, ""},
		{[]string{"systems", "refuse-copies", "nas2"}, false, ""},
		{[]string{"replication", "bring-back", "p"}, false, ""},
		{[]string{"systems"}, false, ""},                       // reads
		{[]string{"desktop", "reset", "robin"}, false, ""},     // honors --dry-run
		{[]string{"enclosure", "set", "bays.toml"}, false, ""}, // honors --dry-run
		{[]string{"enclosure", "clear"}, false, ""},            // honors --dry-run
		{[]string{"enclosure", "models"}, false, ""},           // reads
		{[]string{"enclosure", "rack", "ssd4"}, false, ""},     // honors --dry-run
		{[]string{"enclosure", "rack", "modules"}, false, ""},  // reads
	} {
		if got := noDryRun(c.args, c.probe); got != c.want {
			t.Errorf("noDryRun(%q, %v) = %q, want %q", c.args, c.probe, got, c.want)
		}
	}
}
