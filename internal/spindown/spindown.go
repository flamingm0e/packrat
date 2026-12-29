// Package spindown spins idle disks down (Phase 22). Packrat keeps the time
// itself, from the kernel's counts of each disk's reads and writes, and
// smartctl puts the disk to sleep: nothing is set in the drive, so what is
// chosen here is all there is. A disk wakes by itself at the next read or
// write.
package spindown

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/disks"
	"packrat/internal/inventory"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

const (
	// every is how often the counts are looked at.
	every = 10 * time.Second
	// again: how long to leave a disk that didn't sleep, and one whose
	// self-test runs.
	again     = time.Hour
	againTest = 5 * time.Minute
	// Stale: a sleeping disk's readings never get older than this (Q67).
	Stale = 7 * 24 * time.Hour
	// day is how far back wakes are counted; more than often in it gets a
	// note.
	day   = 24 * time.Hour
	often = 12
)

var (
	// ErrInput is a request that makes no sense (HTTP 400).
	ErrInput = errors.New("invalid request")
	// ErrRefused is a disk that must not be spun down (now) (HTTP 409).
	ErrRefused = errors.New("not spun down")
)

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }
func refused(f string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(f, a...))
}

// Message is an error's text for people, without its kind.
func Message(err error) string {
	return strings.TrimPrefix(strings.TrimPrefix(err.Error(), ErrInput.Error()+": "), ErrRefused.Error()+": ")
}

// Readings keeps what disks' SMART last said (inventory.Service).
type Readings interface {
	KeepSMART(byID string, s *disks.SMART)
	LastSMART(byID string) time.Time
	Look() // collect the inventory again when it's next asked for
}

// Manager watches the disks and spins the idle ones down.
type Manager struct {
	Host      sys.Runner
	Store     *config.Store
	Inventory func(ctx context.Context) (*inventory.Inventory, error)
	Readings  Readings
	// KV keeps the wakes of the last day across restarts (nil: in memory).
	KV inventory.KV
	// Using names what is using a pool or one of these disks now ("":
	// nothing Packrat knows of).
	Using func(pool string, disks []string) string
	// Managing: read-only mode spins nothing down.
	Managing func() bool
	// Window says whether the maintenance window is open, and when the
	// next one starts (zero: none).
	Window func(now time.Time) (open bool, next time.Time)
	Now    func() time.Time // tests

	// op keeps commands apart: a tick, and someone's Spin down now
	op      sync.Mutex
	mu      sync.Mutex // guards what follows
	state   map[string]*state
	other   Other
	otherAt time.Time
}

// state is what is known of one disk, by its by-id path.
type state struct {
	count   uint64 // what the kernel had counted, once counted is set
	counted bool
	io      time.Time // the last use seen (zero: none yet)
	lastUse time.Time // what idle is counted from: io, or when watching began, or a wake
	power   string    // Awake, Asleep or "" (not known yet)
	since   time.Time
	// changed is when power was last set: an older look doesn't undo it
	changed time.Time
	// next: not tried again before this
	next time.Time
	// ignored: it took the command and stayed awake
	ignored bool
	// ours: Packrat put it to sleep
	ours bool
	// wakes of the last day, oldest first; saved: also in the database
	wakes []time.Time
	saved bool
}

// The power states.
const (
	Awake  = "awake"
	Asleep = "asleep"
)

// Other is something else on the NAS that spins disks down.
type Other struct {
	Name string `json:"name"` // hd-idle, /etc/hdparm.conf, a udev rule
	What string `json:"what"` // what it does, for people
	Fix  string `json:"fix"`  // how to turn it off
}

// Overview is GET /api/v1/spindown.
type Overview struct {
	Times []int  `json:"times"` // minutes to choose from; 0 is never
	Other *Other `json:"other,omitempty"`
	Pools []Pool `json:"pools"`
	Disks []Disk `json:"disks"`
}

// Pool is one running pool's spin-down.
type Pool struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Engine       string `json:"engine"`
	AfterMinutes int    `json:"after_minutes"` // 0: never
	// Together: all of its disks sleep, or none (ZFS, mdadm, Btrfs).
	Together bool   `json:"together"`
	Can      bool   `json:"can"`
	Reason   string `json:"reason,omitempty"` // why it can't be set
	// Disks are the ones that can sleep; Cannot, the spinning ones that
	// can't.
	Disks  []string `json:"disks"`
	Cannot []string `json:"cannot,omitempty"`
	Asleep int      `json:"asleep"`
	// Wakes is how often its disks woke in the last 24 hours, together or
	// each counted; Note says when one wakes too often.
	Wakes int    `json:"wakes"`
	Note  string `json:"note,omitempty"`

	members []*disks.Disk
	record  string
	health  string
}

// Disk is one disk's spin-down.
type Disk struct {
	Name   string     `json:"name"`
	ByID   string     `json:"by_id,omitempty"`
	Can    bool       `json:"can"`
	Reason string     `json:"reason,omitempty"` // why it can't be spun down
	Power  string     `json:"power,omitempty"`  // awake, asleep, or left out: not known
	Since  *time.Time `json:"since,omitempty"`  // left out: since before Packrat looked
	// AfterMinutes is its pool's time, or its own (0: never).
	AfterMinutes int    `json:"after_minutes"`
	PoolID       string `json:"pool_id,omitempty"`
	Pool         string `json:"pool,omitempty"`
	// Together are the disks that sleep with it, itself included.
	Together []string `json:"together,omitempty"`
	// Refused is why Spin down now wouldn't do it at this moment.
	Refused string `json:"refused,omitempty"`
	// Ignored: it took the command and stayed awake.
	Ignored bool `json:"ignored,omitempty"`
	// Wakes is how often it woke in the last 24 hours.
	Wakes int    `json:"wakes"`
	Note  string `json:"note,omitempty"`
}

// Result is what a change did, or would do.
type Result struct {
	Message  string   `json:"message"`
	Commands []string `json:"commands,omitempty"`
	DryRun   bool     `json:"dry_run,omitempty"`
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return tz.Now()
}

// Why says why a disk can't be spun down ("": it can).
func Why(d *disks.Disk) string {
	switch {
	case d.System:
		return "the system runs from it"
	case !d.Rotational || strings.HasPrefix(d.Name, "nvme"):
		return "it's solid-state, with nothing to spin down"
	case !sys.ByIDDisk(d.ByID):
		return "it has no lasting name in /dev/disk/by-id"
	case d.Transport == "usb":
		return "Packrat can't rely on its USB adapter to say whether the disk is asleep. Many USB drives sleep by themselves"
	case d.SMART == nil || d.SMART.Error != "":
		return "its SMART can't be read, so Packrat can't tell whether it's asleep"
	case d.SMART.Protocol == "SCSI":
		return "Packrat can't tell yet whether a SAS or SCSI disk is asleep"
	case d.SMART.Protocol != "ATA" || !(d.SMART.Standby || d.SMART.Available):
		return "it doesn't report whether it's asleep"
	}
	return ""
}

// together: engines whose disks sleep all at once or not at all.
func together(engine string) bool { return engine == "zfs" || engine == "mdadm" || engine == "btrfs" }

// look joins the inventory, the records and the settings.
func (m *Manager) look(inv *inventory.Inventory, set config.Spindown, recs []config.ManagedPool) []Pool {
	byName := map[string]*disks.Disk{}
	for i := range inv.Disks {
		byName[inv.Disks[i].Name] = &inv.Disks[i]
	}
	in := map[string]int{} // disk → running pools it is in
	var out []Pool
	for _, p := range inv.Pools {
		if !p.Imported || p.Engine == "mergerfs" {
			continue
		}
		v := Pool{ID: p.ID, Name: p.Name, Engine: p.Engine, Together: together(p.Engine), Disks: []string{}, health: p.Health}
		for _, r := range recs {
			if r.Is(p.ID, p.Engine, p.UUID) {
				v.record, v.AfterMinutes = r.ID, set.Pool(r.ID)
			}
		}
		for _, mb := range p.Members {
			d := byName[mb.Disk]
			if d == nil || slices.Contains(v.members, d) {
				continue
			}
			v.members = append(v.members, d)
			in[d.Name]++
		}
		out = append(out, v)
	}
	for i := range out {
		v := &out[i]
		why := ""
		for _, d := range v.members {
			w := Why(d)
			if w == "" && in[d.Name] > 1 {
				w = "it's part of more than one pool"
			}
			switch {
			case w == "":
				v.Disks = append(v.Disks, d.Name)
			case d.Rotational && !strings.HasPrefix(d.Name, "nvme"):
				v.Cannot = append(v.Cannot, d.Name)
				if why == "" {
					why = d.Name + " can't be spun down: " + w
				}
			}
		}
		switch {
		case v.record == "":
			v.Reason = "Packrat doesn't manage this pool: adopt it first"
		case v.Together && len(v.Cannot) > 0:
			v.Reason = "its disks sleep together, and " + why
		case len(v.Disks) == 0 && why != "":
			v.Reason = why
		case len(v.Disks) == 0:
			v.Reason = "it has no spinning disks"
		}
		v.Can = v.Reason == ""
		if !v.Can {
			v.AfterMinutes = 0
		}
	}
	return out
}

// Overview is every pool's and disk's spin-down as it is now.
func (m *Manager) Overview(ctx context.Context) (*Overview, error) {
	inv, set, recs, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	o := &Overview{Times: config.SpindownTimes, Pools: m.look(inv, set, recs), Disks: []Disk{}}
	if other := m.others(ctx); other.Name != "" {
		o.Other = &other
	}
	m.observe(inv)
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range o.Pools {
		for _, d := range o.Pools[i].members {
			if s := m.state[d.ByID]; s != nil && s.power == Asleep {
				o.Pools[i].Asleep++
			}
		}
		m.wakes(&o.Pools[i])
	}
	for i := range inv.Disks {
		o.Disks = append(o.Disks, m.disk(&inv.Disks[i], o.Pools, set))
	}
	if o.Pools == nil {
		o.Pools = []Pool{}
	}
	return o, nil
}

func (m *Manager) read(ctx context.Context) (*inventory.Inventory, config.Spindown, []config.ManagedPool, error) {
	inv, err := m.Inventory(ctx)
	if err != nil {
		return nil, config.Spindown{}, nil, err
	}
	set, err := m.Store.Spindown()
	if err != nil {
		return nil, set, nil, err
	}
	recs, err := m.Store.Pools()
	return inv, set, recs, err
}

// disk is one disk's view. m.mu is held.
func (m *Manager) disk(d *disks.Disk, pools []Pool, set config.Spindown) Disk {
	v := Disk{Name: d.Name, ByID: d.ByID, Reason: Why(d)}
	if s := m.state[d.ByID]; s != nil && d.Rotational {
		v.Power, v.Ignored = s.power, s.ignored
		if !s.since.IsZero() {
			at := s.since
			v.Since = &at
		}
		v.Wakes = s.woke(m.now())
	}
	p := poolWith(pools, d.Name)
	if p != nil {
		v.PoolID, v.Pool, v.AfterMinutes = p.ID, p.Name, p.AfterMinutes
		if v.Reason == "" && !slices.Contains(p.Disks, d.Name) {
			v.Reason = "it's part of more than one pool"
		}
		if v.Reason == "" && p.Together {
			v.Together = p.Disks
			if len(p.Cannot) > 0 {
				v.Reason = p.Name + "'s disks sleep together, and " + strings.Join(p.Cannot, ", ") + " can't be spun down"
			}
		}
	} else if v.Reason == "" {
		if v.AfterMinutes = set.Disk(d.ByID); v.AfterMinutes > 0 && v.Wakes > often {
			v.Note = oftenNote(fmt.Sprintf("%s woke %d times", d.Name, v.Wakes))
		}
	}
	if v.Can = v.Reason == ""; v.Can {
		v.Refused = m.busy(p, group(d, p))
	}
	return v
}

// wakes counts a pool's: its disks' one by one, or for disks that sleep
// together the most any had, since one use wakes them all. m.mu is held.
func (m *Manager) wakes(p *Pool) {
	var many []string
	for _, d := range p.members {
		s := m.state[d.ByID]
		if s == nil || !d.Rotational {
			continue
		}
		n := s.woke(m.now())
		if p.Together {
			p.Wakes = max(p.Wakes, n)
			continue
		}
		p.Wakes += n
		if n > often {
			many = append(many, fmt.Sprintf("%s woke %d times", d.Name, n))
		}
	}
	if p.Together && p.Wakes > often {
		many = []string{fmt.Sprintf("%s woke %d times", p.Name, p.Wakes)}
	}
	if p.AfterMinutes > 0 && len(many) > 0 {
		p.Note = oftenNote(strings.Join(many, ", "))
	}
}

func oftenNote(who string) string {
	it := "it"
	if strings.Contains(who, ", ") {
		it = "them"
	}
	return who + " in the last 24 hours, so something keeps using " + it + ". Starting and stopping wears a disk: a longer time, or Never, is kinder to " + it + "."
}

func poolWith(pools []Pool, disk string) *Pool {
	for i := range pools {
		if slices.ContainsFunc(pools[i].members, func(d *disks.Disk) bool { return d.Name == disk }) {
			return &pools[i]
		}
	}
	return nil
}

// group is the disks that sleep when this one does.
func group(d *disks.Disk, p *Pool) []*disks.Disk {
	if p == nil || !p.Together {
		return []*disks.Disk{d}
	}
	return p.can()
}

// can is the pool's disks that can be spun down.
func (p *Pool) can() []*disks.Disk {
	return slices.DeleteFunc(slices.Clone(p.members), func(d *disks.Disk) bool { return !slices.Contains(p.Disks, d.Name) })
}

func names(ds []*disks.Disk) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Name)
	}
	return out
}

// busy says why these disks must stay awake at this moment ("": they
// needn't). m.mu is held.
func (m *Manager) busy(p *Pool, ds []*disks.Disk) string {
	pool := ""
	if p != nil {
		if p.health != "healthy" {
			return p.Name + " isn't healthy, so its disks stay awake"
		}
		pool = p.record
	}
	if u := m.Using(pool, names(ds)); u != "" {
		return u
	}
	for _, d := range ds {
		if d.SMART != nil && d.SMART.Testing {
			return "a self-test is running on " + d.Name
		}
		if s := m.state[d.ByID]; s != nil && s.power != Asleep && !s.io.IsZero() && m.now().Sub(s.io) < every {
			return d.Name + " is in use: something read or wrote it a few seconds ago"
		}
	}
	return ""
}

// ---- what people ask for ----------------------------------------------------

func when(after int) string {
	switch after {
	case 0:
		return "never"
	case 60:
		return "after 1 hour"
	case 120:
		return "after 2 hours"
	}
	return fmt.Sprintf("after %d minutes", after)
}

// are is the verb of a change made, or of a dry run's.
func are(dry bool, is string) string {
	if dry {
		return "would be"
	}
	return is
}

func (m *Manager) checkTime(ctx context.Context, after int) error {
	if !slices.Contains(config.SpindownTimes, after) {
		return inputErr("choose never, or 10, 20, 30, 60 or 120 minutes")
	}
	if other := m.others(ctx); after != 0 && other.Name != "" {
		return refused("%s already spins disks down here, and two timers would get in each other's way. Turn it off first: %s", other.Name, other.Fix)
	}
	return nil
}

// SetPool saves after how long a pool's idle disks sleep (0: never). A
// disk that sleeps now stays asleep.
func (m *Manager) SetPool(ctx context.Context, key string, after int, dry bool) (*Result, error) {
	if err := m.checkTime(ctx, after); err != nil {
		return nil, err
	}
	inv, set, recs, err := m.read(ctx)
	if err != nil {
		return nil, err
	}
	pools := m.look(inv, set, recs)
	p := findPool(inv, pools, recs, key)
	if p == nil {
		return nil, inputErr("no running pool %q", key)
	}
	if !p.Can && (after != 0 || p.record == "") {
		return nil, refused("%s can't be set to spin down: %s", p.Name, p.Reason)
	}
	res := &Result{DryRun: dry, Message: fmt.Sprintf("%s's disks %s spun down %s without a read or write", p.Name, are(dry, "are"), when(after))}
	if after == 0 {
		res.Message = fmt.Sprintf("%s's disks %s never spun down", p.Name, are(dry, "are"))
	} else if len(p.Cannot) > 0 {
		res.Message += ", except " + strings.Join(p.Cannot, ", ") + ", which can't be"
	}
	if dry {
		return res, nil
	}
	return res, m.Store.SetSpindownPool(p.record, after)
}

func findPool(inv *inventory.Inventory, pools []Pool, recs []config.ManagedPool, key string) *Pool {
	for _, as := range []func(Pool) string{func(p Pool) string { return p.ID }, func(p Pool) string { return p.Name }, func(p Pool) string { return p.record },
		func(p Pool) string { // the name Packrat knows an array by
			for _, r := range recs {
				if r.ID == p.record {
					return r.Name
				}
			}
			return ""
		}} {
		for i := range pools {
			if key != "" && as(pools[i]) == key {
				return &pools[i]
			}
		}
	}
	return nil
}

// SetDisk saves after how long a single disk sleeps (0: never).
func (m *Manager) SetDisk(ctx context.Context, key string, after int, dry bool) (*Result, error) {
	if err := m.checkTime(ctx, after); err != nil {
		return nil, err
	}
	_, d, p, err := m.find(ctx, key)
	if err != nil {
		return nil, err
	}
	if p != nil {
		return nil, refused("%s is in %s: set it for the pool (pkr pool spindown %s --after …)", d.Name, p.Name, p.Name)
	}
	if w := Why(d); w != "" && after != 0 {
		return nil, refused("%s can't be spun down: %s", d.Name, w)
	}
	res := &Result{DryRun: dry, Message: fmt.Sprintf("%s %s spun down %s without a read or write", d.Name, are(dry, "is"), when(after))}
	if after == 0 {
		res.Message = fmt.Sprintf("%s %s never spun down", d.Name, are(dry, "is"))
	}
	if dry {
		return res, nil
	}
	return res, m.Store.SetSpindownDisk(d.ByID, after)
}

func (m *Manager) find(ctx context.Context, key string) (*inventory.Inventory, *disks.Disk, *Pool, error) {
	inv, set, recs, err := m.read(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	key = strings.TrimPrefix(strings.TrimPrefix(key, "/dev/disk/by-id/"), "/dev/")
	f, ok := disks.Find(inv.Disks, key)
	if !ok {
		return nil, nil, nil, inputErr("no disk %q", key)
	}
	m.observe(inv)
	for i := range inv.Disks {
		if inv.Disks[i].Name == f.Name {
			return inv, &inv.Disks[i], poolWith(m.look(inv, set, recs), f.Name), nil
		}
	}
	return nil, nil, nil, inputErr("no disk %q", key)
}

// SleepNow spins a disk down now, with its pool's other disks when they
// sleep together.
func (m *Manager) SleepNow(ctx context.Context, key string, dry bool) (*Result, error) {
	m.op.Lock()
	defer m.op.Unlock()
	inv, d, p, err := m.find(ctx, key)
	if err != nil {
		return nil, err
	}
	var pools []Pool
	if p != nil {
		pools = []Pool{*p}
	}
	m.count(inv)
	m.mu.Lock()
	v := m.disk(d, pools, config.Spindown{})
	ds := group(d, p)
	ds = slices.DeleteFunc(slices.Clone(ds), func(d *disks.Disk) bool { s := m.state[d.ByID]; return s != nil && s.power == Asleep })
	m.mu.Unlock()
	if !v.Can {
		return nil, refused("%s can't be spun down: %s", d.Name, v.Reason)
	}
	who := strings.Join(names(ds), ", ")
	if len(ds) == 0 {
		return &Result{Message: strings.Join(names(group(d, p)), ", ") + ": already asleep", DryRun: dry}, nil
	}
	if v.Refused != "" {
		return nil, refused("can't spin down now: %s", v.Refused)
	}
	res := &Result{DryRun: dry, Message: who + ": spun down"}
	for _, d := range ds {
		res.Commands = append(res.Commands, "smartctl -s standby,now "+d.ByID)
	}
	if dry {
		res.Message = who + " would be spun down now"
		return res, nil
	}
	awake, unknown, err := m.sleep(ctx, ds)
	m.Readings.Look() // the disk list says so right away
	if err != nil {
		return nil, err
	}
	var odd []string
	if len(awake) > 0 {
		odd = append(odd, strings.Join(awake, ", ")+": took the command, but stayed awake")
	}
	if len(unknown) > 0 {
		odd = append(odd, strings.Join(unknown, ", ")+": took the command, but can't be read since, so Packrat can't tell whether it sleeps")
	}
	if len(odd) > 0 {
		res.Message = strings.Join(odd, "; ")
	}
	return res, nil
}

// ---- the commands -----------------------------------------------------------

// sleep reads each disk's SMART while it's still awake, then spins them
// down. None is, if a self-test runs on one. It names those that took the
// command and stayed awake, and those that couldn't be asked afterwards.
// m.op is held.
func (m *Manager) sleep(ctx context.Context, ds []*disks.Disk) (awake, unknown []string, err error) {
	todo := []*disks.Disk{}
	for _, d := range ds {
		s := disks.ReadSMART(ctx, m.Host, d.ByID)
		switch {
		case s.Standby:
			m.set(d.ByID, Asleep, false)
			continue
		case unread(s) != "":
			m.wait(d.ByID, again)
			return nil, nil, refused("%s's SMART can't be read: %s", d.Name, unread(s))
		case s.Testing:
			for _, d := range ds {
				m.wait(d.ByID, againTest)
			}
			return nil, nil, refused("can't spin down now: a self-test is running on %s", d.Name)
		}
		m.Readings.KeepSMART(d.ByID, s)
		todo = append(todo, d)
	}
	for _, d := range todo {
		if _, err := m.Host.Run(ctx, "smartctl", "-s", "standby,now", d.ByID); err != nil {
			m.wait(d.ByID, again)
			return nil, nil, fmt.Errorf("spinning %s down: %w", d.Name, err)
		}
		r := disks.ReadSMART(ctx, m.Host, d.ByID)
		if r.Standby {
			m.set(d.ByID, Asleep, true)
			slog.Info("disk spun down", "disk", d.Name, "id", d.ByID)
			continue
		}
		if why := unread(r); why != "" {
			unknown = append(unknown, d.Name)
			m.mu.Lock()
			s := m.at(d.ByID)
			s.power, s.since, s.changed, s.next = "", time.Time{}, m.now(), m.now().Add(again)
			m.mu.Unlock()
			slog.Warn("disk took the spin-down command, and can't be read since", "disk", d.Name, "id", d.ByID, "err", why)
			continue
		}
		awake = append(awake, d.Name)
		m.mu.Lock()
		s := m.at(d.ByID)
		s.ignored, s.next = true, m.now().Add(again)
		m.mu.Unlock()
		slog.Info("disk took the spin-down command and stayed awake", "disk", d.Name, "id", d.ByID)
	}
	return awake, unknown, nil
}

// unread is why a reading says nothing of a disk that isn't in standby, ""
// when it does. smartctl may fail and still answer, without readings.
func unread(s *disks.SMART) string {
	switch {
	case s.Error != "":
		return s.Error
	case !s.Standby && !s.Available:
		return "smartctl got no readings from it"
	}
	return ""
}

// at is a disk's state. m.mu is held.
func (m *Manager) at(byID string) *state {
	if m.state == nil {
		m.state = map[string]*state{}
	}
	s := m.state[byID]
	if s == nil {
		s = &state{lastUse: m.now(), saved: true}
		if m.KV != nil {
			if v, err := m.KV.Value("wakes:" + byID); err == nil && v != "" {
				_ = json.Unmarshal([]byte(v), &s.wakes) // unreadable: counted from now
			}
		}
		m.state[byID] = s
	}
	return s
}

func (m *Manager) set(byID, power string, ours bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.at(byID).set(m.now(), power, ours)
}

// woke is how often it woke in the day before now.
func (s *state) woke(now time.Time) int {
	n := 0
	for _, t := range s.wakes {
		if now.Sub(t) < day {
			n++
		}
	}
	return n
}

// keepWakes saves the wakes seen since the last time.
func (m *Manager) keepWakes() {
	m.mu.Lock()
	todo := map[string][]time.Time{}
	for id, s := range m.state {
		if !s.saved {
			todo[id], s.saved = slices.Clone(s.wakes), true
		}
	}
	m.mu.Unlock()
	if m.KV == nil {
		return
	}
	for id, w := range todo {
		b, err := json.Marshal(w)
		if err == nil {
			err = m.KV.SetValue("wakes:"+id, string(b))
		}
		if err != nil {
			slog.Warn("keeping how often a disk woke", "disk", id, "err", err)
		}
	}
}

func (s *state) set(now time.Time, power string, ours bool) {
	if s.power == Asleep && power == Awake {
		s.wakes = append(slices.DeleteFunc(s.wakes, func(t time.Time) bool { return now.Sub(t) >= day }), now.UTC().Truncate(time.Second))
		s.saved = false
	}
	if s.power != power {
		s.power, s.since = power, now
	}
	s.changed, s.ours, s.ignored = now, ours && power == Asleep, false
	if power == Awake {
		s.lastUse = now
	}
}

func (m *Manager) wait(byID string, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.at(byID).next = m.now().Add(d)
}

// ---- watching ---------------------------------------------------------------

// Run watches the disks until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := m.Tick(ctx); err != nil {
			slog.Warn("spin-down", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick looks at the counts, and spins down what has been idle for long
// enough.
func (m *Manager) Tick(ctx context.Context) error {
	m.op.Lock()
	defer m.op.Unlock()
	defer m.keepWakes()
	inv, set, recs, err := m.read(ctx)
	if err != nil {
		return err
	}
	m.observe(inv)
	m.count(inv)
	if !m.Managing() {
		return nil
	}
	pools := m.look(inv, set, recs)
	var errs []error
	slept := false
	if len(set.Pools)+len(set.Disks) > 0 && m.others(ctx).Name == "" {
		for _, g := range m.idle(inv, pools, set) {
			if _, _, err := m.sleep(ctx, g); err != nil && !errors.Is(err, ErrRefused) {
				errs = append(errs, err)
			}
			slept = true
		}
		if slept {
			m.Readings.Look() // the disk list says so right away
		}
	}
	m.refresh(ctx, inv, pools, set)
	return errors.Join(errs...)
}

// idle lists the groups of disks to spin down now.
func (m *Manager) idle(inv *inventory.Inventory, pools []Pool, set config.Spindown) [][]*disks.Disk {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	ready := func(p *Pool, ds []*disks.Disk, after int) []*disks.Disk {
		var up []*disks.Disk
		for _, d := range ds {
			s := m.at(d.ByID)
			if s.power == Asleep {
				continue
			}
			if now.Sub(s.lastUse) < time.Duration(after)*time.Minute || now.Before(s.next) {
				return nil
			}
			up = append(up, d)
		}
		if len(up) == 0 || m.busy(p, ds) != "" {
			return nil
		}
		return up
	}
	var out [][]*disks.Disk
	add := func(g []*disks.Disk) {
		if len(g) > 0 {
			out = append(out, g)
		}
	}
	for i := range pools {
		p := &pools[i]
		if !p.Can || p.AfterMinutes == 0 {
			continue
		}
		if p.Together {
			add(ready(p, p.can(), p.AfterMinutes))
			continue
		}
		for _, d := range p.can() {
			add(ready(p, []*disks.Disk{d}, p.AfterMinutes))
		}
	}
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if after := set.Disk(d.ByID); after > 0 && Why(d) == "" && poolWith(pools, d.Name) == nil {
			add(ready(nil, []*disks.Disk{d}, after))
		}
	}
	return out
}

// refresh wakes a sleeping disk to read its SMART, once, in the last
// maintenance window before its readings would be older than Stale (Q67).
// Only disks Packrat lets sleep: one that sleeps by its own timer is left
// alone, as it always was.
func (m *Manager) refresh(ctx context.Context, inv *inventory.Inventory, pools []Pool, set config.Spindown) {
	now := m.now()
	open, next := m.Window(now)
	if !open || next.IsZero() {
		return
	}
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if Why(d) != "" {
			continue
		}
		after := set.Disk(d.ByID)
		p := poolWith(pools, d.Name)
		if p != nil {
			after = p.AfterMinutes
		}
		m.mu.Lock()
		s := m.at(d.ByID)
		due := s.power == Asleep && (after > 0 || s.ours) && !now.Before(s.next)
		m.mu.Unlock()
		if !due || next.Before(m.Readings.LastSMART(d.ByID).Add(Stale)) {
			continue
		}
		r := disks.WakeSMART(ctx, m.Host, d.ByID)
		if why := unread(r); why != "" || r.Standby {
			m.wait(d.ByID, 24*time.Hour)
			slog.Warn("reading a sleeping disk's SMART", "disk", d.Name, "err", why)
			continue
		}
		m.Readings.KeepSMART(d.ByID, r)
		m.set(d.ByID, Awake, false)
		slog.Info("disk woken to read its SMART", "disk", d.Name, "id", d.ByID)
	}
}

// observe takes what the inventory saw: a disk that fell asleep by its own
// timer, or woke without a read the kernel counts.
func (m *Manager) observe(inv *inventory.Inventory) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.ByID == "" || d.SMART == nil || d.SMART.ReadAt == nil || d.SMART.Protocol != "ATA" || !(d.SMART.Standby || d.SMART.Available) {
			continue
		}
		s := m.at(d.ByID)
		if !d.SMART.ReadAt.After(s.changed) {
			continue // older than what is known
		}
		power := Awake
		if d.SMART.Standby {
			power = Asleep
		}
		switch {
		case s.power == "":
			s.power, s.changed = power, *d.SMART.ReadAt // since when isn't known
		case s.power != power:
			s.set(*d.SMART.ReadAt, power, false)
		}
	}
}

var whole = regexp.MustCompile(`^(sd[a-z]+|vd[a-z]+|xvd[a-z]+)$`)

// use is what /proc/diskstats says of one disk.
type use struct {
	done uint64 // reads, writes and discards finished since the start
	now  bool   // one is under way
}

// counts reads /proc/diskstats. smartctl's own commands aren't in it
// (checked on AlmaLinux 10, 2026-12-28).
func counts(data []byte) map[string]use {
	out := map[string]use{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 14 || !whole.MatchString(f[2]) {
			continue
		}
		u := use{now: f[11] != "0"}
		for _, i := range []int{3, 7, 14} {
			if i < len(f) {
				n, _ := strconv.ParseUint(f[i], 10, 64)
				u.done += n
			}
		}
		out[f[2]] = u
	}
	return out
}

// count looks at the counts: a disk whose count changed was used, and is awake.
func (m *Manager) count(inv *inventory.Inventory) {
	data, err := m.Host.ReadFile("/proc/diskstats")
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	got := counts(data)
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.ByID == "" {
			continue
		}
		s := m.at(d.ByID)
		u, ok := got[d.Name]
		switch {
		case err != nil || !ok:
			s.lastUse, s.counted = now, false // can't tell: as good as used
			continue
		case s.counted && u.done == s.count && !u.now:
			continue
		case s.counted || u.now: // one under way tells without a count to compare with
			s.io, s.lastUse, s.next = now, now, time.Time{}
			if s.power == Asleep {
				s.set(now, Awake, false)
			}
			s.ignored = false
		}
		s.count, s.counted = u.done, true
	}
}

// ---- something else that does it --------------------------------------------

var (
	hdparmConf = regexp.MustCompile(`^\s*spindown_time\s*=\s*([0-9]+)`)
	hdparmS    = regexp.MustCompile(`hdparm\s[^#]*-S\s*[1-9]`)
)

// Other is what others finds, for the plan of a new pool.
func (m *Manager) Other(ctx context.Context) Other { return m.others(ctx) }

// others finds something else on the NAS that spins disks down: hd-idle's
// service, Debian's hdparm.conf, or a udev rule running hdparm -S.
func (m *Manager) others(ctx context.Context) Other {
	m.mu.Lock()
	if !m.otherAt.IsZero() && m.now().Sub(m.otherAt) < time.Minute {
		defer m.mu.Unlock()
		return m.other
	}
	m.mu.Unlock()
	o := m.findOther(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.other, m.otherAt = o, m.now()
	return o
}

func (m *Manager) findOther(ctx context.Context) Other {
	out, _ := m.Host.Run(ctx, "systemctl", "is-active", "hd-idle")
	if strings.TrimSpace(string(out)) == "active" {
		return Other{Name: "hd-idle", What: "It runs as a service on this NAS.", Fix: "systemctl disable --now hd-idle"}
	}
	if b, err := m.Host.ReadFile("/etc/hdparm.conf"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := hdparmConf.FindStringSubmatch(l); f != nil && strings.Trim(f[1], "0") != "" {
				return Other{Name: "/etc/hdparm.conf", What: "It sets a timer in the drives when the NAS starts (" + strings.TrimSpace(l) + ").",
					Fix: "remove spindown_time from /etc/hdparm.conf, then restart the NAS"}
			}
		}
	}
	rules, _ := m.Host.Glob("/etc/udev/rules.d/*.rules")
	for _, r := range rules {
		b, err := m.Host.ReadFile(r)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); !strings.HasPrefix(l, "#") && hdparmS.MatchString(l) {
				return Other{Name: filepath.Base(r), What: "It's a udev rule that sets a timer in the drives (hdparm -S).",
					Fix: "remove the hdparm -S rule from " + r + ", then restart the NAS"}
			}
		}
	}
	return Other{}
}
