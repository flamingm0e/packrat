package inventory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"packrat/internal/sys"
)

func labelReads(f *sys.Fake) (n int) {
	for _, c := range f.Calls {
		if readsLabels(strings.Fields(c)) {
			n++
		}
	}
	return n
}

// lsblk with two disks of an array that isn't running, and one of a ZFS
// pool that isn't imported.
const strayDisks = `{"blockdevices":[
{"name":"sda","path":"/dev/sda","type":"disk","size":1000,"serial":"A1","children":[{"name":"sda1","path":"/dev/sda1","type":"part","size":900,"fstype":"linux_raid_member","uuid":"u1"}]},
{"name":"sdb","path":"/dev/sdb","type":"disk","size":1000,"serial":"B1","children":[{"name":"sdb1","path":"/dev/sdb1","type":"part","size":900,"fstype":"linux_raid_member","uuid":"u1"}]},
{"name":"sdc","path":"/dev/sdc","type":"disk","size":1000,"serial":"C1","children":[{"name":"sdc1","path":"/dev/sdc1","type":"part","size":900,"fstype":"zfs_member","uuid":"9"}]}]}`

// Disks of a pool that isn't running are read once, not on every look:
// that kept them from ever spinning down.
func TestLabelsReadOnce(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("lsblk", strayDisks)
	write("md", "MD_LEVEL=raid1\nMD_DEVICES=2\nMD_NAME=nas:old\nMD_UUID=a:b:c:d\n")
	f := &sys.Fake{Dir: dir,
		Commands: map[string]string{"lsblk -J -b -O": "lsblk", "zpool import": "", "mdadm --examine --export /dev/sda1": "md", "mdadm --examine --export /dev/sdb1": "md",
			"zpool list -Hp -o name,size,alloc,free,frag,cap,health,altroot": ""},
		Exit:   map[string]int{"zpool import": 1},
		Stderr: map[string]string{"zpool import": "no pools available to import"}}
	s := &Service{Runner: f}
	look := func(what string, want int) {
		t.Helper()
		f.Calls = nil
		s.mu.Lock()
		s.last = nil // the 30 seconds are over
		s.mu.Unlock()
		inv, err := s.Get(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if n := labelReads(f); n != want {
			t.Errorf("%s: %d label reads, want %d: %q", what, n, want, f.Calls)
		}
		if p, ok := inv.Pool("md/old"); !ok || len(p.Members) != 2 || p.Imported {
			t.Errorf("%s: the array isn't shown: %+v", what, inv.Pools)
		}
	}
	look("first look", 3)
	look("nothing changed", 0)
	s.Invalidate()
	look("after a change by Packrat", 3)
	look("again", 0)
	write("lsblk", strings.ReplaceAll(strayDisks, "B1", "B2"))
	look("a disk was swapped", 3)
	look("and again", 0)
	f.Stderr["zpool import"] = "internal error"
	s.Invalidate()
	look("zpool failed", 3)
	look("so it is asked again", 1)
}

// A command that failed after part of an answer is asked again a few times,
// not for ever: a disk with a damaged label must sleep too (#403).
func TestLabelsPartialAnswer(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"part": "one", "all": "one two", "none": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const cmd = "zpool import"
	start := func() (*sys.Fake, *time.Time, func() string) {
		now := time.Unix(1000, 0)
		f := &sys.Fake{Dir: dir, Commands: map[string]string{cmd: "part"}, Exit: map[string]int{cmd: 1}, Stderr: map[string]string{cmd: "I/O error"}}
		l := &labels{now: func() time.Time { return now }}
		return f, &now, func() string {
			l.use(nil, nil, nil, nil)
			out, _ := labelReader{f, l}.Run(context.Background(), "zpool", "import")
			return string(out)
		}
	}
	check := func(what string, f *sys.Fake, got, want string, reads int) {
		t.Helper()
		if got != want || len(f.Calls) != reads {
			t.Errorf("%s: %q after %d reads, want %q after %d", what, got, len(f.Calls), want, reads)
		}
	}

	f, now, look := start()
	check("failed", f, look(), "one", 1)
	f.Commands[cmd], f.Exit = "all", nil
	check("the next look", f, look(), "one two", 2)
	*now = now.Add(24 * time.Hour)
	check("a whole answer stays", f, look(), "one two", 2)

	f, now, look = start()
	look()
	f.Commands[cmd] = "none"
	check("nothing at all this time", f, look(), "one", 2)
	check("not at once again", f, look(), "one", 2)
	*now = now.Add(5 * time.Minute)
	check("after 5 minutes", f, look(), "one", 3)
	*now = now.Add(30 * time.Minute)
	check("after 30 more", f, look(), "one", 4)
	for range 3 {
		*now = now.Add(24 * time.Hour)
		check("then never", f, look(), "one", 4)
	}
}

// A running array's UUID is read once: mdadm --detail reads a member each
// time, and an idle array would never sleep (seen on the dev VM,
// 2026-12-28). Another array of the same name is read again.
func TestRunningArrayReadOnce(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("lsblk", `{"blockdevices":[]}`)
	write("detail", "MD_LEVEL=raid1\nMD_UUID=a:b:c:d\n")
	write("mdstat", "Personalities : [raid1]\nmd127 : active raid1 sdb1[1] sda1[0]\n      1000 blocks super 1.2 [2/2] [UU]\n\nunused devices: <none>\n")
	const detail = "mdadm --detail --export /dev/md127"
	f := &sys.Fake{Dir: dir, Commands: map[string]string{"lsblk -J -b -O": "lsblk", detail: "detail"}, Files: map[string]string{"/proc/mdstat": "mdstat"}}
	known := &labels{}
	for _, c := range []struct {
		what string
		want int
	}{{"first look", 1}, {"again", 0}, {"other disks", 1}, {"and again", 0}} {
		if c.what == "other disks" {
			write("mdstat", "md127 : active raid1 sdd1[1] sdc1[0]\n      1000 blocks super 1.2 [2/2] [UU]\n")
		}
		f.Calls = nil
		inv, err := collect(context.Background(), f, known)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, l := range f.Calls {
			if l == detail {
				n++
			}
		}
		if n != c.want || len(inv.Pools) != 1 || inv.Pools[0].UUID != "a:b:c:d" {
			t.Errorf("%s: read %d times, want %d: %+v", c.what, n, c.want, inv.Pools)
		}
	}
}
