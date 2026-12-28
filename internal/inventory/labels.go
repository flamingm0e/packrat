package inventory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"packrat/internal/disks"
	"packrat/internal/storage"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// labels remembers what the labels of pools that aren't running said, and
// the UUIDs of running mdadm arrays: mdadm --detail reads a member's
// superblock each time, which would keep an idle array awake (Phase 22).
// Reading them (mdadm --examine, zpool import, zdb -l) reads the disks, so
// doing it on every look kept such disks from ever spinning down. They are
// read again when the disks or the running pools change (see use), and
// after Service.Invalidate, which starts with a new one.
//
// Only one collection uses it at a time, so it needs no lock.
type labels struct {
	seen string // the disks and running pools the answers belong to
	out  map[string]labelAnswer
	now  func() time.Time // nil: tz.Now
}

// labelAnswer is what a command said. One that failed after part of an
// answer is asked again a few times (labelRetries): the failure may have
// been a passing one (#403). Then its answer stays, or a disk with a damaged
// label would never sleep.
type labelAnswer struct {
	out   []byte
	err   error
	tries int // how often it was asked again
	at    time.Time
}

// labelRetries is how long after the last try a command that failed with
// part of an answer is asked again.
var labelRetries = []time.Duration{0, 5 * time.Minute, 30 * time.Minute}

func (l *labels) time() time.Time {
	if l.now != nil {
		return l.now()
	}
	return tz.Now()
}

func (a labelAnswer) again(now time.Time) bool {
	return a.err != nil && !noPools(a.err) && a.tries < len(labelRetries) && now.Sub(a.at) >= labelRetries[a.tries]
}

// noPools: "no pools available" is a whole answer: old labels of a
// destroyed pool.
func noPools(err error) bool {
	var exit *sys.ExitError
	return errors.As(err, &exit) && strings.Contains(exit.Stderr, "no pools available")
}

// use forgets the answers if they belong to other disks or running pools.
func (l *labels) use(ds []disks.Disk, zp []storage.ZPool, md []storage.MDArray, stray []string) {
	var b strings.Builder
	for _, d := range ds {
		for _, p := range d.Partitions {
			if p.FSType == "zfs_member" || p.FSType == "linux_raid_member" {
				fmt.Fprintf(&b, "%q\n", []string{p.Path, p.FSType, p.UUID, p.Label, p.PartUUID, fmt.Sprint(p.SizeBytes), d.ByID, d.Serial})
			}
		}
	}
	for _, p := range zp {
		fmt.Fprintf(&b, "running %q\n", p.Name)
	}
	for _, a := range md {
		var in []string
		for _, m := range a.Members {
			in = append(in, m.Device)
		}
		slices.Sort(in)
		fmt.Fprintf(&b, "running array %q %q\n", a.Name, in)
	}
	fmt.Fprintf(&b, "not in a running array %q\n", stray)
	if now := b.String(); now != l.seen || l.out == nil {
		l.seen, l.out = now, map[string]labelAnswer{}
	}
}

// labelReader is a Runner that answers the commands reading labels from
// memory when it can.
type labelReader struct {
	sys.Runner
	labels *labels
}

func (r labelReader) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := append([]string{name}, args...)
	if !readsLabels(cmd) {
		return r.Runner.Run(ctx, name, args...)
	}
	key := strings.Join(cmd, " ")
	now := r.labels.time()
	a, known := r.labels.out[key]
	if known && !a.again(now) {
		return slices.Clone(a.out), a.err
	}
	out, err := r.Runner.Run(ctx, name, args...)
	var exit *sys.ExitError
	whole := err == nil || noPools(err)
	part := !whole && errors.As(err, &exit) && len(out) > 0
	if whole || part {
		n := labelAnswer{out: slices.Clone(out), err: err, at: now}
		if known {
			n.tries = a.tries + 1
		}
		r.labels.out[key] = n
		return out, err
	}
	if !known {
		return out, err // no answer at all: asked again next time
	}
	// part of an answer is better than none
	a.tries, a.at = a.tries+1, now
	r.labels.out[key] = a
	return slices.Clone(a.out), a.err
}

func readsLabels(cmd []string) bool {
	return slices.Equal(cmd, []string{"zpool", "import"}) ||
		len(cmd) > 2 && (cmd[0] == "mdadm" && (cmd[1] == "--examine" || cmd[1] == "--detail") || cmd[0] == "zdb" && cmd[1] == "-l")
}
