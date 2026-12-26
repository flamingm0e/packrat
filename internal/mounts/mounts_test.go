package mounts

import (
	"context"
	"os"
	"strings"
	"testing"

	"packrat/internal/sys"
)

const (
	disk  = `{"filesystems":[{"target":"/mnt/disk/photos","fstype":"xfs","uuid":"aaaa","source":"/dev/sdm1","fsroot":"/"}]}`
	moved = `{"filesystems":[{"target":"/mnt/disk/photos","fstype":"xfs","uuid":"aaaa","source":"/dev/sdq1","fsroot":"/"}]}`
	other = `{"filesystems":[{"target":"/mnt/disk/photos","fstype":"xfs","uuid":"bbbb","source":"/dev/sdm1","fsroot":"/"}]}`
	root  = `{"filesystems":[{"target":"/","fstype":"xfs","uuid":"cccc","source":"/dev/sda3","fsroot":"/"}]}`
	zfs   = `{"filesystems":[{"target":"/NASPool","fstype":"zfs","uuid":null,"source":"NASPool","fsroot":"/"}]}`
	noid  = `{"filesystems":[{"target":"/mnt/disk/old","fstype":"ext2","uuid":null,"source":"/dev/sdm1","fsroot":"/"}]}`
)

func host(t *testing.T, p, data string) *sys.Fake {
	t.Helper()
	f := &sys.Fake{Dir: t.TempDir(), Commands: map[string]string{"findmnt -J -T " + p + " -o TARGET,FSTYPE,UUID,SOURCE,FSROOT": "m.json"}}
	if err := os.WriteFile(f.Dir+"/m.json", []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestCheckAndReview(t *testing.T) {
	const p, saved = "/mnt/disk/photos/2024", "/mnt/disk/photos|xfs|aaaa|/"
	const rootID = "/|xfs|cccc|/"
	for _, c := range []struct {
		name, path, data, was string
		check                 string // what Check says ("" when it passes)
		review, warns         string // Review's error, or its warning
	}{
		{"as saved", p, disk, saved, "", "", ""},
		{"another device name", p, moved, saved, "", "", ""},
		{"unmounted", p, root, saved, "changed or is missing", "", "isn't mounted"},
		{"replaced", p, other, saved, "changed or is missing", "", "changed since this was saved"},
		{"nothing recorded", p, disk, "", "", "", ""},
		{"nothing recorded, unmounted", p, root, "", "is on the system disk", "", "is on the system disk"},
		{"nothing recorded, a home folder", "/home/ana/docs", root, "", "", "", ""},
		{"saved on the system disk", "/srv/docs", root, rootID, "", "", ""},
		{"a disk mounted over it since", "/srv/docs", disk, rootID, "changed or is missing", "", "changed since this was saved"},
		{"a dataset", "/NASPool/a", zfs, "/NASPool|zfs|NASPool|/", "", "", ""},
		{"unreadable", p, `{}`, saved, "cannot identify", "cannot identify", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := host(t, c.path, c.data)
			id, err := Check(context.Background(), h, c.path, c.was)
			if (err == nil) != (c.check == "") || (err != nil && !strings.Contains(err.Error(), c.check)) || (err == nil) != (id != "") {
				t.Errorf("check = %q %v", id, err)
			}
			kept, warn, err := Review(context.Background(), h, c.path, c.was)
			if (err == nil) != (c.review == "") || (err != nil && !strings.Contains(err.Error(), c.review)) {
				t.Errorf("review = %v", err)
			}
			if c.name == "unmounted" && kept != saved {
				t.Errorf("an empty folder was accepted: %q", kept)
			}
			if (warn == "") != (c.warns == "") || !strings.Contains(warn, c.warns) {
				t.Errorf("warning = %q", warn)
			}
		})
	}
	// a device name is never the identity
	if m, err := Of(context.Background(), host(t, "/mnt/disk/old", noid), "/mnt/disk/old"); err != nil || m.ID != "" {
		t.Errorf("no identity = %+v %v", m, err)
	}
	if _, err := Of(context.Background(), &sys.Fake{}, p); err == nil {
		t.Error("a failed findmnt passed")
	}
}
