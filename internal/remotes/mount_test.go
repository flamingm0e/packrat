package remotes

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"testing"

	"packrat/internal/sys"
)

// #266: folder names with spaces (and %, $, quotes) survive the unit
// file: one argument each, read back as written.
func TestExecLineRoundTrip(t *testing.T) {
	args := []string{"/usr/bin/rclone", "mount", "gdrive:Family Photos", "/mnt/Family Photos", "--cache-dir", `/tank/odd "name" 100%$HOME\x`}
	line := execLine(args)
	if got := splitExec(line); !slices.Equal(got, args) {
		t.Fatalf("round trip:\n%s\n%q", line, got)
	}
	// a unit written before quoting reads as it did
	if got := splitExec("/usr/bin/rclone mount gdrive:docs /mnt/docs"); len(got) != 4 || got[2] != "gdrive:docs" {
		t.Fatalf("old line = %q", got)
	}
}

// #311: a remote isn't unmounted while a share uses its mount (the mount
// point itself or a folder in it); an unrelated share doesn't stop it.
func TestUnmountRefusedUnderShare(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	unit := sys.RcloneUnitPath("demo")
	f.Written = map[string]string{unit: "[Service]\nExecStart=" + execLine([]string{"/usr/bin/rclone", "mount", "demo:", "/mnt/rclone/demo"}) + "\n"}
	f.Globs = map[string][]string{"/etc/systemd/system/packrat-rclone-*.service": {unit}}
	f.OK = []string{"systemctl ", "rm -f "}
	for share, refused := range map[string]bool{"/mnt/rclone/demo": true, "/mnt/rclone/demo/photos": true, "/mnt/rclone/demo2": false} {
		m.SharesOn = func(dir string) ([]string, error) {
			if share == dir || strings.HasPrefix(share, dir+"/") {
				return []string{"family"}, nil
			}
			return nil, nil
		}
		f.Calls = nil
		err := m.Unmount(ctx, "demo")
		if refused != (err != nil) || (refused && (!errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "the share family"))) {
			t.Errorf("share at %s: %v", share, err)
		}
		if refused && slices.ContainsFunc(f.Calls, func(c string) bool { return strings.HasPrefix(c, "systemctl disable") }) {
			t.Errorf("share at %s: stopped anyway", share)
		}
	}
}

// #310: a mount that doesn't start leaves no unit behind, so trying again
// isn't refused as mounted already.
func TestFailedMountCleansUp(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	f.Written = map[string]string{sys.RcloneConfig: "[demo]\ntype = local\n"}
	unit := sys.RcloneUnitPath("demo")
	f.OK = []string{"mkdir ", "systemctl daemon-reload", "systemctl disable ", "rm -f "}
	f.Commands["systemctl enable --now "+path.Base(unit)] = ""
	f.Exit = map[string]int{"systemctl enable --now " + path.Base(unit): 1}
	q := MountRequest{Remote: "demo", At: "/mnt/rclone/demo", Cache: "off"}
	pl, err := m.PlanMount(ctx, q, nil)
	if err != nil {
		t.Fatal(err)
	}
	q.Revision = pl.Revision
	if _, err := m.ApplyMount(ctx, q, nil); err == nil {
		t.Fatal("a failed start reported success")
	}
	if !slices.Contains(f.Calls, "rm -f "+unit) {
		t.Errorf("unit left behind: %v", f.Calls)
	}
	delete(f.Written, unit) // the fake's rm doesn't remove what it served
	if _, err := m.PlanMount(ctx, q, nil); err != nil {
		t.Errorf("retry refused: %v", err)
	}
}

// #324: a remote replaced under the same name (local, then S3) makes a
// reviewed mount stale before anything is written; the revision doesn't
// carry the remote's secrets.
func TestMountStaleAfterRemoteReplaced(t *testing.T) {
	m, f := rig(t)
	ctx := context.Background()
	f.Written = map[string]string{sys.RcloneConfig: "[demo]\ntype = local\n"}
	f.OK = []string{"mkdir ", "systemctl "}
	q := MountRequest{Remote: "demo", At: "/mnt/rclone/demo", Cache: "off"}
	pl, err := m.PlanMount(ctx, q, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.Written[sys.RcloneConfig] = "[demo]\ntype = s3\nprovider = AWS\naccess_key_id = AKIAEXAMPLE\nsecret_access_key = s3cr3t\n"
	again, err := m.PlanMount(ctx, q, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.Revision == pl.Revision {
		t.Fatal("replacing the remote kept the revision")
	}
	if strings.Contains(again.UnitText+strings.Join(again.Commands, " ")+again.Revision, "s3cr3t") {
		t.Error("a secret went into the plan")
	}
	q.Revision = pl.Revision
	f.Calls = nil
	if _, err := m.ApplyMount(ctx, q, nil); !errors.Is(err, ErrStale) {
		t.Fatalf("apply = %v, want stale", err)
	}
	if len(f.Calls) > 0 {
		t.Errorf("ran before refusing: %v", f.Calls)
	}
	if _, ok := f.Written[sys.RcloneUnitPath("demo")]; ok {
		t.Error("unit written before refusing")
	}
	// the same definition keeps the revision
	same, _ := m.PlanMount(ctx, q, nil)
	if same.Revision != again.Revision {
		t.Error("revision isn't stable")
	}
}

// #325: a unit whose mount line can't be read back, or that the listing
// doesn't find, isn't stopped: the share check needs its mount point. One
// written with spaces around the = is read and checked.
func TestUnmountNeedsMountPoint(t *testing.T) {
	ctx := context.Background()
	unit := sys.RcloneUnitPath("demo")
	line := execLine([]string{"/usr/bin/rclone", "mount", "demo:", "/mnt/rclone/demo"})
	for name, tc := range map[string]struct {
		text    string
		globs   bool
		checked bool
	}{
		"spaces around =":      {"[Service]\nExecStart = " + line + "\n", false, true},
		"no listing":           {"[Service]\nExecStart=" + line + "\n", false, true},
		"unparseable":          {"[Service]\nExecStart=/usr/bin/rclone mount demo:\n", true, false},
		"no mount line":        {"[Service]\nExecStart=/usr/bin/true\n", true, false},
		"relative mount point": {"[Service]\nExecStart=/usr/bin/rclone mount demo: mnt/demo\n", true, false},
		"two mount lines":      {"[Service]\nExecStart=" + line + "\nExecStart=/usr/bin/rclone mount demo: /srv/other\n", true, false},
	} {
		m, f := rig(t)
		f.Written = map[string]string{unit: tc.text}
		if tc.globs {
			f.Globs = map[string][]string{"/etc/systemd/system/packrat-rclone-*.service": {unit}}
		}
		f.OK = []string{"systemctl ", "rm -f "}
		var asked []string
		m.SharesOn = func(dir string) ([]string, error) {
			asked = append(asked, dir)
			return []string{"family"}, nil
		}
		err := m.Unmount(ctx, "demo")
		if err == nil || !errors.Is(err, ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
		if tc.checked != slices.Equal(asked, []string{"/mnt/rclone/demo"}) {
			t.Errorf("%s: shares asked about %v", name, asked)
		}
		if tc.checked && !strings.Contains(err.Error(), "the share family") {
			t.Errorf("%s: %v", name, err)
		}
		if !tc.checked && !strings.Contains(err.Error(), "can't tell where") {
			t.Errorf("%s: %v", name, err)
		}
		if len(f.Calls) > 0 {
			t.Errorf("%s: ran %v", name, f.Calls)
		}
	}
}

// #325: a mount unit's file that can't be read is an error, not "nothing
// mounted", and nothing is stopped.
func TestUnmountReadError(t *testing.T) {
	m, f := rig(t)
	unit := sys.RcloneUnitPath("demo")
	f.Files = map[string]string{unit: "."} // a folder: reading it fails
	f.OK = []string{"systemctl ", "rm -f "}
	m.SharesOn = func(string) ([]string, error) { return nil, nil }
	if err := m.Unmount(context.Background(), "demo"); err == nil || errors.Is(err, ErrInput) {
		t.Errorf("unmount = %v", err)
	}
	if len(f.Calls) > 0 {
		t.Errorf("ran %v", f.Calls)
	}
}
