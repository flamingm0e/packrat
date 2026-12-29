package spindown

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/sys"
)

// drive is a simulated disk: it sleeps when told to, unless deaf.
type drive struct {
	asleep, testing, deaf bool
	unread, lost          bool // SMART gives no readings; it stops giving them once told to sleep
	now, gone             bool // a read is under way; not in /proc/diskstats
	io                    int
}

// nas is a simulated NAS. Its commands pass the real allowlists, and
// answer in smartctl 7.4's JSON.
type nas struct {
	looks int // times the inventory was to be collected again
	sys.Fake
	t      *testing.T
	drives map[string]*drive // by by-id path
	names  map[string]string // by-id path → sdX
	hdidle bool
	files  map[string]string
	sent   []string // the standby commands
	woken  []string
	inv    *inventory.Inventory
	now    time.Time
	manage bool
	using  string
	open   bool
	next   time.Time
	read   map[string]time.Time
	m      *Manager
}

func (n *nas) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	if sys.Allowed(name, args) != nil {
		if !n.manage {
			n.t.Fatalf("read-only mode ran %s %v", name, args)
		}
		if err := sys.AllowedWrite(name, args); err != nil {
			n.t.Fatalf("not allowed: %s %v", name, args)
		}
	}
	if name == "systemctl" {
		if n.hdidle {
			return []byte("active\n"), nil
		}
		return []byte("inactive\n"), &sys.ExitError{Cmd: name, Code: 4}
	}
	id := args[len(args)-1]
	d := n.drives[id]
	if d == nil {
		n.t.Fatalf("smartctl for unknown disk %s", id)
	}
	switch {
	case args[0] == "-s":
		n.sent = append(n.sent, n.names[id])
		d.asleep, d.unread = !d.deaf, d.unread || d.lost
		return nil, nil
	case d.unread:
		return []byte(`{"smartctl":{"exit_status":2},"device":{"protocol":"ATA"},"smart_support":{"available":false}}`), &sys.ExitError{Cmd: name, Code: 2}
	case d.asleep && slices.Contains(args, "standby,0"):
		return os.ReadFile("../disks/testdata/synthetic-smartctl-standby.json")
	case d.asleep:
		n.woken = append(n.woken, n.names[id])
		d.asleep = false
	}
	st := 0
	if d.testing {
		st = 249
	}
	return fmt.Appendf(nil, `{"smartctl":{"exit_status":0},"device":{"protocol":"ATA"},"smart_support":{"available":true},"smart_status":{"passed":true},"ata_smart_data":{"self_test":{"status":{"value":%d}}}}`, st), nil
}

func (n *nas) ReadFile(p string) ([]byte, error) {
	if p == "/proc/diskstats" {
		var b strings.Builder
		for id, d := range n.drives {
			now := 0
			if d.gone {
				continue
			} else if d.now {
				now = 1
			}
			fmt.Fprintf(&b, "   8  0 %s %d 0 8 0 0 0 0 0 %d 0 0 0 0 0 0 0 0\n", n.names[id], d.io, now)
		}
		return []byte(b.String()), nil
	}
	if s, ok := n.files[p]; ok {
		return []byte(s), nil
	}
	return nil, os.ErrNotExist
}

func (n *nas) Glob(string) ([]string, error) {
	var out []string
	for f := range n.files {
		if strings.HasSuffix(f, ".rules") {
			out = append(out, f)
		}
	}
	return out, nil
}
func (n *nas) KeepSMART(id string, s *disks.SMART) { n.read[id] = n.now }
func (n *nas) LastSMART(id string) time.Time       { return n.read[id] }

func (n *nas) Look() { n.looks++ }

func (n *nas) disk(name string, f ...func(*disks.Disk)) {
	id := "/dev/disk/by-id/ata-EXAMPLE_" + strings.ToUpper(name)
	n.drives[id], n.names[id] = &drive{io: 100}, name
	d := disks.Disk{Name: name, ByID: id, Rotational: true, Transport: "sata", SMART: &disks.SMART{Available: true, Protocol: "ATA"}}
	for _, g := range f {
		g(&d)
	}
	n.inv.Disks = append(n.inv.Disks, d)
}
func (n *nas) drive(name string) *drive {
	return n.drives["/dev/disk/by-id/ata-EXAMPLE_"+strings.ToUpper(name)]
}

// pass lets time go by, a tick every 10 seconds.
func (n *nas) pass(d time.Duration) {
	n.t.Helper()
	for end := n.now.Add(d); n.now.Before(end); {
		n.now = n.now.Add(every)
		if err := n.m.Tick(context.Background()); err != nil {
			n.t.Fatal(err)
		}
	}
}

// newNAS has a SnapRAID pool media (sdb, sdc, parity sdd, and an SSD), a
// ZFS mirror vault (sde, sdf), a single disk sdg and the system disk sda.
func newNAS(t *testing.T) *nas {
	n := &nas{t: t, drives: map[string]*drive{}, names: map[string]string{}, files: map[string]string{}, read: map[string]time.Time{},
		inv: &inventory.Inventory{}, now: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC), manage: true}
	n.disk("sda", func(d *disks.Disk) { d.System = true })
	for _, d := range []string{"sdb", "sdc", "sdd", "sde", "sdf", "sdg"} {
		n.disk(d)
	}
	n.disk("sdh", func(d *disks.Disk) { d.Rotational = false })
	n.disk("sdi", func(d *disks.Disk) { d.Transport = "usb" })
	pool := func(engine, name string, ds ...string) {
		p := inventory.Pool{ID: engine + "-" + name, Name: name, Engine: engine, Health: "healthy", Imported: true}
		for _, d := range ds {
			p.Members = append(p.Members, inventory.Member{Disk: d})
		}
		n.inv.Pools = append(n.inv.Pools, p)
	}
	pool("snapraid", "media", "sdb", "sdc", "sdd", "sdh")
	pool("zfs", "vault", "sde", "sdf")
	st := &config.Store{Dir: t.TempDir()}
	for _, p := range n.inv.Pools {
		if err := st.SavePool(config.ManagedPool{ID: p.ID, Name: p.Name, Engine: p.Engine}); err != nil {
			t.Fatal(err)
		}
	}
	n.m = &Manager{Host: n, Store: st, Readings: n, Now: func() time.Time { return n.now },
		Inventory: func(context.Context) (*inventory.Inventory, error) { return n.inv, nil },
		Using:     func(string, []string) string { return n.using }, Managing: func() bool { return n.manage },
		Window: func(time.Time) (bool, time.Time) { return n.open, n.next }}
	return n
}

func (n *nas) set(pool string, after int) {
	n.t.Helper()
	if _, err := n.m.SetPool(context.Background(), pool, after, false); err != nil {
		n.t.Fatal(err)
	}
}

func (n *nas) want(what string, sent ...string) {
	n.t.Helper()
	slices.Sort(n.sent)
	if !slices.Equal(n.sent, sent) {
		n.t.Errorf("%s: spun down %v, want %v", what, n.sent, sent)
	}
	n.sent = nil
}

func TestNeverUnlessChosen(t *testing.T) {
	n := newNAS(t)
	n.pass(3 * time.Hour)
	n.want("nothing set")
}

func TestIdleDisksOfAPool(t *testing.T) {
	n := newNAS(t)
	n.set("media", 20)
	n.pass(10 * time.Minute)
	n.drive("sdc").io++ // someone reads one
	n.pass(9 * time.Minute)
	n.want("before 20 minutes")
	n.pass(2 * time.Minute)
	n.want("after 20 minutes", "sdb", "sdd") // parity too, not the SSD
	if n.looks != 1 {
		t.Errorf("the disk list was refreshed %d times, want once", n.looks)
	}
	n.pass(10 * time.Minute)
	n.want("20 minutes after its read", "sdc")
	n.pass(3 * time.Hour)
	n.want("asleep: not told again")

	o, err := n.m.Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p := o.Pools[0]; p.Asleep != 3 || p.AfterMinutes != 20 || len(p.Disks) != 3 || p.Together {
		t.Errorf("media: %+v", p)
	}
	n.drive("sdb").io, n.drive("sdb").asleep = 300, false // a read wakes it
	n.pass(every)
	o, _ = n.m.Overview(context.Background())
	if d := o.Disks[1]; d.Power != Awake || !d.Since.Equal(n.now) {
		t.Errorf("sdb after a read: %+v", d)
	}
	n.pass(21 * time.Minute)
	n.want("idle again", "sdb")
}

func TestWholePoolOrNone(t *testing.T) {
	n := newNAS(t)
	n.set("vault", 10)
	for range 6 {
		n.pass(5 * time.Minute)
		n.drive("sde").io++
	}
	n.want("one is in use")
	n.pass(11 * time.Minute)
	n.want("both idle", "sde", "sdf")
	n.inv.Disks[5].Transport = "usb" // sdf
	if _, err := n.m.SetPool(context.Background(), "vault", 20, false); !errors.Is(err, ErrRefused) {
		t.Errorf("a pool with a disk that can't: %v", err)
	}
	if _, err := n.m.SleepNow(context.Background(), "sde", false); !errors.Is(err, ErrRefused) {
		t.Errorf("a disk whose pool can't: %v", err)
	}
}

func TestWaits(t *testing.T) {
	for name, hold := range map[string]func(*nas, bool){
		"a job":     func(n *nas, on bool) { n.using = map[bool]string{true: "Sync · media is running (job 7)"}[on] },
		"unhealthy": func(n *nas, on bool) { n.inv.Pools[0].Health = map[bool]string{true: "degraded", false: "healthy"}[on] },
		"a self-test": func(n *nas, on bool) {
			for _, d := range []string{"sdb", "sdc", "sdd"} {
				n.drive(d).testing = on
			}
		},
		"read-only mode": func(n *nas, on bool) { n.manage = !on },
		"hd-idle":        func(n *nas, on bool) { n.hdidle = on },
		"hdparm.conf": func(n *nas, on bool) {
			n.files["/etc/hdparm.conf"] = map[bool]string{true: "/dev/sda {\n  spindown_time = 120\n}\n", false: "# spindown_time = 24\n"}[on]
		},
		"a udev rule": func(n *nas, on bool) {
			n.files["/etc/udev/rules.d/69-hdparm.rules"] = map[bool]string{true: `ACTION=="add", RUN+="/usr/sbin/hdparm -B 127 -S 241 /dev/%k"`, false: "# hdparm -S 241"}[on]
		},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNAS(t)
			n.set("media", 10)
			hold(n, true)
			n.pass(time.Hour)
			n.want("held")
			hold(n, false)
			n.pass(20 * time.Minute)
			n.want("let go", "sdb", "sdc", "sdd")
		})
	}
}

func TestSpinDownNow(t *testing.T) {
	ctx := context.Background()
	n := newNAS(t)
	n.pass(time.Minute)
	for disk, why := range map[string]string{"sda": "system", "sdh": "solid-state", "sdi": "USB"} {
		if _, err := n.m.SleepNow(ctx, disk, false); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", disk, err)
		}
	}
	if _, err := n.m.SleepNow(ctx, "nosuch", false); !errors.Is(err, ErrInput) {
		t.Errorf("nosuch: %v", err)
	}
	n.using = "Sync · media is running (job 7)"
	if _, err := n.m.SleepNow(ctx, "sdb", false); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "job 7") {
		t.Errorf("busy: %v", err)
	}
	n.using = ""
	n.drive("sdb").io++
	if _, err := n.m.SleepNow(ctx, "sdb", false); !errors.Is(err, ErrRefused) {
		t.Errorf("just read: %v", err)
	}
	n.pass(time.Minute)
	n.drive("sdb").testing = true
	if _, err := n.m.SleepNow(ctx, "sdb", false); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "self-test") {
		t.Errorf("testing: %v", err)
	}
	n.drive("sdb").testing = false
	res, err := n.m.SleepNow(ctx, "sdb", true)
	if err != nil || len(res.Commands) != 1 || !strings.HasPrefix(res.Commands[0], "smartctl -s standby,now /dev/disk/by-id/") {
		t.Errorf("dry run: %+v %v", res, err)
	}
	n.want("refusals and dry runs")
	if _, err := n.m.SleepNow(ctx, "sdb", false); err != nil {
		t.Error(err)
	}
	n.want("one SnapRAID disk", "sdb")
	if res, err := n.m.SleepNow(ctx, "sdb", false); err != nil || !strings.Contains(res.Message, "already asleep") {
		t.Errorf("again: %+v %v", res, err)
	}
	if _, err := n.m.SleepNow(ctx, "/dev/sdf", false); err != nil {
		t.Error(err)
	}
	n.want("a mirror's disk", "sde", "sdf")
	n.drive("sdg").deaf = true
	if res, err := n.m.SleepNow(ctx, "sdg", false); err != nil || !strings.Contains(res.Message, "stayed awake") {
		t.Errorf("deaf: %+v %v", res, err)
	}
}

func TestSingleDisk(t *testing.T) {
	ctx := context.Background()
	n := newNAS(t)
	if _, err := n.m.SetDisk(ctx, "sdb", 20, false); !errors.Is(err, ErrRefused) {
		t.Errorf("a pool's disk: %v", err)
	}
	if _, err := n.m.SetDisk(ctx, "sdg", 15, false); !errors.Is(err, ErrInput) {
		t.Errorf("15 minutes: %v", err)
	}
	if _, err := n.m.SetDisk(ctx, "sdg", 30, true); err != nil {
		t.Error(err)
	}
	if set, _ := n.m.Store.Spindown(); len(set.Disks) != 0 {
		t.Error("a dry run saved")
	}
	if _, err := n.m.SetDisk(ctx, "sdg", 30, false); err != nil {
		t.Error(err)
	}
	n.drive("sdg").deaf = true
	n.pass(85 * time.Minute)
	n.want("one that stays awake is tried once an hour", "sdg")
	n.drive("sdg").deaf = false
	n.pass(time.Hour)
	n.want("then sleeps", "sdg")
	if _, err := n.m.SetDisk(ctx, "sdg", 0, false); err != nil {
		t.Error(err)
	}
	if set, _ := n.m.Store.Spindown(); len(set.Disks) != 0 {
		t.Errorf("never is still saved: %+v", set)
	}
}

func TestOldReadings(t *testing.T) {
	n := newNAS(t)
	n.set("media", 20)
	n.pass(time.Hour)
	n.want("asleep", "sdb", "sdc", "sdd")
	n.open, n.next = true, n.now.Add(24*time.Hour)
	n.pass(time.Minute)
	if len(n.woken) != 0 {
		t.Errorf("woke %v for readings of today", n.woken)
	}
	n.now = n.now.Add(6*24*time.Hour + time.Minute) // older than 7 days before the next window
	n.next, n.open = n.now.Add(24*time.Hour), false
	n.pass(time.Minute)
	if len(n.woken) != 0 {
		t.Errorf("woke %v outside the window", n.woken)
	}
	n.open = true
	n.pass(10 * time.Minute)
	slices.Sort(n.woken)
	if !slices.Equal(n.woken, []string{"sdb", "sdc", "sdd"}) {
		t.Errorf("woke %v, want each once", n.woken)
	}
	n.pass(20 * time.Minute)
	n.want("asleep again", "sdb", "sdc", "sdd")
}

// A disk that slept or woke by itself is seen in the inventory, and an
// older look doesn't undo a newer one.
func TestObserve(t *testing.T) {
	n := newNAS(t)
	seen := func(standby bool, at time.Time) string {
		s := &disks.SMART{Protocol: "ATA", Available: !standby, Standby: standby, ReadAt: &at}
		n.inv.Disks[6].SMART = s
		o, err := n.m.Overview(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return o.Disks[6].Power
	}
	t0 := n.now
	if p := seen(true, t0); p != Asleep {
		t.Error(p)
	}
	n.now = t0.Add(time.Minute)
	if p := seen(false, n.now); p != Awake {
		t.Error(p)
	}
	if p := seen(true, t0); p != Awake {
		t.Error("an older look won")
	}
}

type kv map[string]string

func (k kv) Value(s string) (string, error) { return k[s], nil }
func (k kv) SetValue(s, v string) error     { k[s] = v; return nil }

// Wakes are counted for a day, kept across a restart, and one disk that
// wakes more than 12 times gets a note.
func TestWakes(t *testing.T) {
	n := newNAS(t)
	db := kv{}
	n.m.KV = db
	n.set("media", 10)
	n.pass(11 * time.Minute)
	pool := func() Pool {
		t.Helper()
		o, err := n.m.Overview(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return o.Pools[0]
	}
	if p := pool(); p.Asleep != 3 || p.Wakes != 0 || p.Note != "" {
		t.Fatalf("asleep, never woken: %+v", p)
	}
	wake := func(name string) {
		n.drive(name).io++
		n.drive(name).asleep = false
		n.pass(every)
		n.pass(11 * time.Minute)
	}
	wake("sdb")
	for range 12 {
		wake("sdc")
	}
	if p := pool(); p.Wakes != 13 || p.Note != "" {
		t.Errorf("12 wakes of one disk are not too many: %d %q", p.Wakes, p.Note)
	}
	n.m = &Manager{Host: n.m.Host, Store: n.m.Store, Inventory: n.m.Inventory, Readings: n.m.Readings, KV: db, Using: n.m.Using, Managing: n.m.Managing, Window: n.m.Window, Now: n.m.Now}
	n.pass(11 * time.Minute)
	if p := pool(); p.Wakes != 13 {
		t.Errorf("after a restart: %d wakes, want 13", p.Wakes)
	}
	wake("sdc")
	if p := pool(); p.Wakes != 14 || !strings.HasPrefix(p.Note, "sdc woke 13 times in the last 24 hours, so something keeps using it.") {
		t.Errorf("13 wakes of one disk: %d %q", p.Wakes, p.Note)
	}
	n.pass(25 * time.Hour)
	if p := pool(); p.Wakes != 0 || p.Note != "" {
		t.Errorf("a day later: %d %q", p.Wakes, p.Note)
	}
}

// One use wakes a whole pool: that counts once.
func TestWakesTogether(t *testing.T) {
	n := newNAS(t)
	n.set("vault", 10)
	n.pass(11 * time.Minute)
	for _, d := range []string{"sde", "sdf"} {
		n.drive(d).io++
		n.drive(d).asleep = false
	}
	n.pass(every)
	o, err := n.m.Overview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range o.Pools {
		if p.Name == "vault" && p.Wakes != 1 {
			t.Errorf("vault woke %d times, want once", p.Wakes)
		}
	}
}

// #421: a read under way counts without an earlier look to compare with.
func TestReadUnderWay(t *testing.T) {
	refused := func(n *nas, disk string) {
		t.Helper()
		for _, dry := range []bool{true, false} {
			if _, err := n.m.SleepNow(context.Background(), disk, dry); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "in use") {
				t.Errorf("%s, dry %v: %v", disk, dry, err)
			}
		}
		n.want("a disk in use")
	}
	n := newNAS(t)
	n.drive("sdg").now = true
	refused(n, "sdg")

	n = newNAS(t)
	n.drive("sdf").now = true
	refused(n, "sde") // its mirror's other disk

	n = newNAS(t)
	n.pass(time.Minute)
	n.drive("sdg").gone = true
	n.pass(time.Minute)
	n.drive("sdg").gone, n.drive("sdg").now = false, true
	refused(n, "sdg")
}

// #422: smartctl failed and still answered, without readings.
func TestNoReadings(t *testing.T) {
	n := newNAS(t)
	n.pass(time.Minute)
	n.drive("sdf").unread = true
	if _, err := n.m.SleepNow(context.Background(), "sde", false); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "sdf's SMART can't be read") {
		t.Errorf("by hand: %v", err)
	}
	n.want("neither of the mirror")
	n.set("vault", 20)
	n.pass(time.Hour)
	n.want("nor by itself")

	// not known afterwards isn't awake
	n.drive("sdg").lost = true
	res, err := n.m.SleepNow(context.Background(), "sdg", false)
	if err != nil || !strings.Contains(res.Message, "can't tell") || strings.Contains(res.Message, "stayed awake") {
		t.Errorf("after the command: %+v %v", res, err)
	}
	if s := n.m.state["/dev/disk/by-id/ata-EXAMPLE_SDG"]; s.power != "" || s.ignored {
		t.Errorf("state = %+v", s)
	}
}
