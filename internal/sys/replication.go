package sys

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ZFS replication (owner, 2026-12-07): a plan sends its datasets with zfs
// send/receive to a dataset on another pool here, or on another host over
// SSH (Packrat's sync key and trusted host keys). Packrat snapshots with
// names of its own, @packrat-repl-<plan>-<YYYYMMDD-HHMMSS>, and destroys
// only those. Every command is one of:
//
//	zfs snapshot [-r] <ds>@packrat-repl-…  …
//	zfs destroy [-r] <ds>@packrat-repl-…[,packrat-repl-…]
//	zfs send -w -P -v [-R] [-i @packrat-repl-…] <ds>@packrat-repl-…
//	zfs send -P -v -t <resume token>
//	zfs receive -s -u -x mountpoint -x sharenfs -x sharesmb -o readonly=on <ds>
//	zfs receive -A <ds>          (drop a resume state that can't be used)
//
// locally, or on the other host as
//
//	ssh -i <sync key> -p <port> -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=<known_hosts> <user>@<host> zfs …
//
// (zfs list and zfs get there too, to read). A run is a job whose unit runs
// packratd -replicate <plan> -rev <revision>, which pipes send into receive.

var (
	replSnap  = regexp.MustCompile(`^packrat-repl-[a-z0-9][a-z0-9-]{0,30}-[0-9]{8}-[0-9]{6}b?$`) // b: the hour the clocks repeat (tz.StampSeconds)
	replToken = regexp.MustCompile(`^[0-9a-f]{1,8}-[0-9a-f]{1,16}-[0-9a-f]{1,16}-[0-9a-f]+$`)
	replRev   = regexp.MustCompile(`^[0-9a-f]{16}$`)
	// a word a remote shell passes through as it is
	plainArg = regexp.MustCompile(`^[A-Za-z0-9_.,@:/=%+-]{1,300}$`)
)

// replRecv: resumable (-s), not mounted now (-u), under the target's own
// mountpoint and without the source's NFS and SMB shares, read-only.
var replRecv = []string{"-s", "-u", "-x", "mountpoint", "-x", "sharenfs", "-x", "sharesmb", "-o", "readonly=on"}

// ReplReceiveArgs is zfs receive's arguments for a copy arriving as ds.
func ReplReceiveArgs(ds string) []string {
	return append(append([]string{"receive"}, replRecv...), ds)
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ReplSnapshotName is a plan's snapshot taken at stamp (YYYYMMDD-HHMMSS,
// tz.StampSeconds).
func ReplSnapshotName(plan, stamp string) string { return "packrat-repl-" + plan + "-" + stamp }

// ReplSnapshot reports whether s (after @) is a snapshot a replication plan made.
func ReplSnapshot(s string) bool { return replSnap.MatchString(s) }

// ReplSnapshotOf reports whether s (after @) is plan's own snapshot.
func ReplSnapshotOf(plan, s string) bool {
	rest, ok := strings.CutPrefix(s, "packrat-repl-"+plan+"-")
	return ok && ReplSnapshot(s) && len(strings.TrimSuffix(rest, "b")) == len("20060102-150405")
}

func replSnapArg(a string, list bool) bool {
	ds, snaps, ok := strings.Cut(a, "@")
	if !ok || !DatasetName(ds) {
		return false
	}
	names := []string{snaps}
	if list {
		names = strings.Split(snaps, ",")
	}
	for _, n := range names {
		if !ReplSnapshot(n) {
			return false
		}
	}
	return true
}

// replZfsWrite: the zfs commands a replication run changes things with.
func replZfsWrite(args []string) bool {
	n := len(args)
	if n < 2 {
		return false
	}
	switch args[0] {
	case "snapshot", "destroy":
		rest := args[1:]
		if rest[0] == "-r" {
			rest = rest[1:]
		}
		if len(rest) == 0 || (args[0] == "destroy" && len(rest) != 1) {
			return false
		}
		for _, a := range rest {
			if !replSnapArg(a, args[0] == "destroy") {
				return false
			}
		}
		return true
	case "send":
		if n == 5 && args[1] == "-P" && args[2] == "-v" && args[3] == "-t" && len(args[4]) <= 8192 && replToken.MatchString(args[4]) {
			return true
		}
		if n < 5 || args[1] != "-w" || args[2] != "-P" || args[3] != "-v" {
			return false
		}
		rest := args[4:]
		if rest[0] == "-R" {
			rest = rest[1:]
		}
		if len(rest) == 3 && rest[0] == "-i" {
			base, ok := strings.CutPrefix(rest[1], "@")
			if !ok || !ReplSnapshot(base) {
				return false
			}
			rest = rest[2:]
		}
		return len(rest) == 1 && replSnapArg(rest[0], false)
	case "receive":
		if n == 3 && args[1] == "-A" && ChildDataset(args[2]) {
			return true
		}
		return n == len(replRecv)+2 && slicesEqual(args[1:n-1], replRecv) && ChildDataset(args[n-1])
	}
	return false
}

// replZfsRead: what a run reads on the other host (here, zfs list and get
// are always allowed).
func replZfsRead(args []string) bool {
	return len(args) > 0 && (args[0] == "list" || args[0] == "get") && !anyArg(args, func(a string) bool { return !plainArg.MatchString(a) })
}

func anyArg(a []string, f func(string) bool) bool {
	for _, x := range a {
		if f(x) {
			return true
		}
	}
	return false
}

// ReplSSH is the ssh command a run reaches the other host with, followed
// by the zfs command to run there.
func ReplSSH(user, host string, port int, zfs ...string) []string {
	return append([]string{"ssh", "-i", SyncKey, "-p", strconv.Itoa(port), "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + SyncKnownHosts, user + "@" + host, "zfs"}, zfs...)
}

// replSSHInner checks ssh's arguments and returns the zfs arguments.
func replSSHInner(args []string) ([]string, bool) {
	if len(args) < 12 || args[0] != "-i" || args[1] != SyncKey || args[2] != "-p" || args[4] != "-o" || args[5] != "BatchMode=yes" ||
		args[6] != "-o" || args[7] != "StrictHostKeyChecking=yes" || args[8] != "-o" || args[9] != "UserKnownHostsFile="+SyncKnownHosts || args[11] != "zfs" {
		return nil, false
	}
	if p, err := strconv.Atoi(args[3]); err != nil || p < 1 || p > 65535 {
		return nil, false
	}
	user, host, ok := strings.Cut(args[10], "@")
	if !ok || !SyncUser(user) || !SyncHost(host) {
		return nil, false
	}
	inner := args[12:]
	for _, a := range inner {
		if !plainArg.MatchString(a) {
			return nil, false
		}
	}
	return inner, true
}

func replSSHRead(args []string) bool {
	inner, ok := replSSHInner(args)
	return ok && replZfsRead(inner)
}

func replSSHWrite(args []string) bool {
	inner, ok := replSSHInner(args)
	return ok && replZfsWrite(inner)
}

// ReplRunCmd is what a replication job's unit runs.
func ReplRunCmd(plan, rev string) []string {
	return []string{path.Join(SelfDir(), "packratd"), "-replicate", plan, "-rev", rev}
}

func replJobCommand(inner []string) bool {
	return len(inner) == 5 && SelfDir() != "" && inner[0] == path.Join(SelfDir(), "packratd") && inner[1] == "-replicate" && SyncName(inner[2]) &&
		inner[3] == "-rev" && replRev.MatchString(inner[4])
}

// replWrite is AllowedWrite's part for replication.
func replWrite(name string, args []string) bool {
	if btrfsReplAllowed(name, args, true) {
		return true
	}
	switch name {
	case "zfs":
		return replZfsWrite(args)
	case "ssh":
		return replSSHWrite(args)
	case "systemd-run":
		inner, ok := jobUnit(args)
		return ok && (replJobCommand(inner) || backJobCommand(inner) || reachJobCommand(inner) || resticRunCommand(inner))
	}
	return false
}

// replRead is Allowed's part for replication: reading the other host.
func replRead(name string, args []string) bool {
	return name == "ssh" && replSSHRead(args) || btrfsReplAllowed(name, args, false)
}

// Pipe runs from with its output piped into to: zfs send into zfs receive
// (here or over ssh), or btrfs's. Both must be allowed. Each line from
// writes to its stderr (zfs send -P -v's size and progress) goes to
// progress; btrfs send says nothing of the kind, so its bytes are counted
// on their way, as lines "sent <bytes>". Only ctx
// limits how long it runs.
func (h Host) Pipe(ctx context.Context, from, to []string, progress func(string)) error {
	for _, c := range [][]string{from, to} {
		if err := Allowed(c[0], c[1:]); err != nil {
			if h.ReadOnly == nil || h.ReadOnly() || AllowedWrite(c[0], c[1:]) != nil {
				return err
			}
		}
	}
	look := func(name string) (string, error) {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
		for _, dir := range []string{"/usr/sbin", "/sbin", "/usr/local/sbin", "/usr/local/bin"} {
			if p := dir + "/" + name; isExec(p) {
				return p, nil
			}
		}
		return "", fmt.Errorf("%s: %w", name, ErrNotInstalled)
	}
	fp, err := look(from[0])
	if err != nil {
		return err
	}
	tp, err := look(to[0])
	if err != nil {
		return err
	}
	env := []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	send := exec.CommandContext(ctx, fp, from[1:]...)
	recv := exec.CommandContext(ctx, tp, to[1:]...)
	send.Env, recv.Env = env, env
	return pipe(ctx, send, recv, from, to, progress)
}

// pipe runs send into recv. They share an operating system pipe: when recv
// ends early (no space, a lost connection), send's next write fails and it
// ends too, instead of waiting for a reader that's gone.
func pipe(ctx context.Context, send, recv *exec.Cmd, from, to []string, progress func(string)) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	send.Stdout, recv.Stdin = w, r
	var counted chan struct{}
	if from[0] == "btrfs" {
		cr, cw, err := os.Pipe()
		if err != nil {
			r.Close()
			w.Close()
			return err
		}
		counted = make(chan struct{})
		through := r // what send writes, passed on to recv
		r = cr
		recv.Stdin = cr
		go func() {
			defer close(counted)
			count(cw, through, progress)
		}()
	}
	sendErr, recvErr := &tailBuffer{}, &tailBuffer{}
	pr, pw := io.Pipe()
	send.Stderr = io.MultiWriter(pw, sendErr)
	recv.Stderr = recvErr
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			if progress != nil {
				progress(sc.Text())
			}
		}
		io.Copy(io.Discard, pr) //nolint:errcheck
	}()
	if err := recv.Start(); err != nil {
		r.Close()
		w.Close()
		pw.Close()
		wg.Wait()
		return err
	}
	r.Close() // recv's copy is the only reader
	if err := send.Start(); err != nil {
		w.Close()
		recv.Wait() //nolint:errcheck
		pw.Close()
		wg.Wait()
		return err
	}
	w.Close() // and send's the only writer: its end is recv's end of input
	se := send.Wait()
	re := recv.Wait()
	if counted != nil {
		<-counted
	}
	pw.Close()
	wg.Wait()
	exitErr := func(name string, err error, b *tailBuffer) error {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return &ExitError{Cmd: name, Code: ee.ExitCode(), Stderr: b.String()}
		}
		return err
	}
	// receive's error says why (no space, the dataset changed, …); send's
	// is often only the broken pipe that follows. Unless the stream only
	// stopped coming, from another host: then that side says why.
	if ctx.Err() != nil {
		return ctx.Err() // stopped (Cancel): the exit codes say nothing more
	}
	tool := "zfs"
	if from[0] == "btrfs" {
		tool = "btrfs"
	}
	if on := zfsHost(from); on != "" && se != nil && (re == nil || cutRE.MatchString(recvErr.String())) {
		return exitErr("zfs send on "+on, se, sendErr)
	}
	if tool == "btrfs" && se != nil && re != nil && shortRE.MatchString(recvErr.String()) && !strings.Contains(sendErr.String(), "Broken pipe") {
		return exitErr("btrfs send", se, sendErr) // it stopped first
	}
	if re != nil {
		name := tool + " receive"
		if on := zfsHost(to); on != "" {
			name += " on " + on
		}
		return exitErr(name, re, recvErr)
	}
	if se != nil {
		return exitErr(tool+" send", se, sendErr)
	}
	return nil
}

// count passes from's bytes on to to and reports how many, every few
// seconds and at the end. When either side ends, so does the other: their
// ends of the pipes are closed.
func count(to, from *os.File, progress func(string)) {
	defer to.Close()
	defer from.Close()
	say := func(n int64) {
		if progress != nil {
			progress("sent " + strconv.FormatInt(n, 10))
		}
	}
	buf := make([]byte, 1<<20)
	var n int64
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		k, err := from.Read(buf)
		if k > 0 {
			if _, werr := to.Write(buf[:k]); werr != nil {
				break
			}
			n += int64(k)
		}
		if err != nil {
			break
		}
		select {
		case <-tick.C:
			say(n)
		default:
		}
	}
	say(n)
}

// cutRE: what zfs receive says of a stream that stopped before its end.
var cutRE = regexp.MustCompile(`incomplete stream|failed to read from stream`)

// shortRE: what btrfs receive says of one.
var shortRE = regexp.MustCompile(`short read from stream|empty stream`)

// zfsHost is the host a command runs zfs or btrfs on over ssh ("": here).
func zfsHost(c []string) string {
	if c[0] == "ssh" {
		for i, a := range c {
			if u, h, ok := strings.Cut(a, "@"); ok && u != "" && i+1 < len(c) && (c[i+1] == "zfs" || c[i+1] == "btrfs") {
				return h
			}
		}
	}
	return ""
}

// tailBuffer keeps the last 4 KiB written to it.
type tailBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b.Write(p)
	if t.b.Len() > 8192 {
		keep := t.b.Bytes()[t.b.Len()-4096:]
		t.b.Reset()
		t.b.Write(keep)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	// progress lines from send -v are noise in an error
	var keep []string
	for _, l := range strings.Split(t.b.String(), "\n") {
		if f := strings.Fields(l); len(f) == 3 && strings.Count(f[0], ":") == 2 {
			continue
		}
		if l = strings.TrimSpace(l); l != "" {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "; ")
}
