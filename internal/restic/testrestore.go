package restic

import (
	"bufio"
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"packrat/internal/config"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Test restores (owner, 2026-12-29, Phase 24 part 1; design
// canvas/more-backups): a part of a plan's newest snapshot, another one each
// time, is restored to a scratch folder and checked, and the folder is
// removed. Only a restore shows that a backup can be restored.

const (
	// TestBytes is how much one restores at most (Q80), and TestFiles how
	// many files: restic compares every name in the snapshot with each.
	TestBytes = 1000 * 1000 * 1000
	TestFiles = 250
	// TestAt is when: on the 1st of the month.
	TestAt = "04:10"
)

// TestRun is a test restore that ran.
type TestRun struct {
	ID       int64     `json:"id"`
	Finished time.Time `json:"finished"`
	State    string    `json:"state"` // done, failed, canceled
	Outcome  string    `json:"outcome,omitempty"`
	Result   string    `json:"result,omitempty"`
	Snapshot string    `json:"snapshot,omitempty"`
	Files    int       `json:"files"`
	Bytes    int64     `json:"bytes"`
	// Failed are the files that didn't restore (the first 100), and
	// FailedCount how many there were.
	Failed      []string `json:"failed,omitempty"`
	FailedCount int      `json:"failed_count,omitempty"`
}

// nextTest is a plan's first test restore after t.
func nextTest(p config.ResticPlan, t time.Time) (time.Time, bool) {
	if p.Test != "monthly" || !p.Enabled {
		return time.Time{}, false
	}
	next := config.NextDaily(t, 4, 10)
	for next.Day() != 1 {
		next = config.NextDaily(next, 4, 10)
	}
	return next, true
}

// DueTests lists each plan's latest test restore slot in (from, to].
func (m *Manager) DueTests(from, to time.Time) ([]Slot, error) {
	cfg, err := m.Store.Backups()
	if err != nil {
		return nil, err
	}
	var out []Slot
	for _, p := range cfg.Restic {
		var hit time.Time
		for t, ok := nextTest(p, from); ok && !t.After(to); t, ok = nextTest(p, t) {
			hit = t
		}
		if !hit.IsZero() {
			out = append(out, Slot{Name: p.Name, At: hit})
		}
	}
	return out, nil
}

// PrepareTest is a test restore's title and what it does.
func (m *Manager) PrepareTest(name string) (string, []string, error) {
	p, err := m.plan(name)
	if err != nil {
		return "", nil, err
	}
	if isSettings(p) {
		return "", nil, inputErr("there is no restic plan %s", name)
	}
	return "Test restore · " + name, []string{
		fmt.Sprintf("pick up to %d files (1 GB at most) from the newest %s of %s", TestFiles, pointWord(p.Repo), name),
		map[bool]string{false: "restic " + strings.Join(common(p), " ") + " restore <snapshot> --target <a scratch folder, root only> --include-file <those files> --verify",
			true: "in a scratch folder, root only: borg " + strings.Join(borgRun("extract", RepoArg(p.Repo)+"::<archive>"), " ") + " <those files>"}[p.Repo.Program == "borg"],
		"remove the scratch folder",
	}, nil
}

// TestPlaces are the filesystems a test's scratch folder may go on, the
// best first: the ones the plan's folders are on, then the system disk.
func (m *Manager) TestPlaces(name string) []string {
	var out []string
	if p, err := m.plan(name); err == nil {
		for _, dir := range p.Reads() {
			if d := m.fsMount(dir); (sys.ShareDir(d) || sys.MountDir(d)) && !slices.Contains(out, d) {
				if n, err := m.free(d); err == nil && n > TestBytes*2 {
					out = append(out, d)
				}
			}
		}
	}
	return append(out, sys.TestScratch)
}

// picked is a file of the snapshot, with a random rank.
type picked struct {
	path string
	size int64
	rank uint64
}

// sample keeps the files with the lowest ranks that fit: a random part of
// any number of files, in little memory.
type sample struct {
	files []picked // a heap, the highest rank first
	bytes int64
}

func (s sample) Len() int           { return len(s.files) }
func (s sample) Less(i, j int) bool { return s.files[i].rank > s.files[j].rank }
func (s sample) Swap(i, j int)      { s.files[i], s.files[j] = s.files[j], s.files[i] }
func (s *sample) Push(x any)        { s.files = append(s.files, x.(picked)) }
func (s *sample) Pop() any {
	x := s.files[len(s.files)-1]
	s.files = s.files[:len(s.files)-1]
	return x
}

func (s *sample) add(f picked, most int64) {
	heap.Push(s, f)
	for s.bytes += f.size; s.bytes > most || len(s.files) > TestFiles; {
		s.bytes -= heap.Pop(s).(picked).size
	}
}

// nameable: the file's name can be given to restic in a list of patterns
// (one a line, trimmed), and came through its JSON whole.
func nameable(p string) bool {
	return p == strings.TrimSpace(p) && sys.ResticPath(p) && !strings.ContainsRune(p, utf8.RuneError)
}

// literal is a path as restic's --include and find take it: its characters
// for matching are plain ones. (Without this, album[1].jpg is album1.jpg.)
var literal = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace

// pattern is literal for a line of an --include-file, where $ would start a
// variable.
func pattern(p string) string { return strings.ReplaceAll(literal(p), "$", "$$") }

// pick reads a restore point's files and picks a random part of the files. big
// counts the files left out because one alone is over most.
func pick(r io.Reader, item func([]byte) (string, int64, bool), most int64, rank func() uint64) (s sample, all, big int, err error) {
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		line, e := br.ReadBytes('\n')
		if p, size, ok := item(line); ok {
			all++
			switch {
			case size > most:
				big++
			case nameable(p):
				s.add(picked{p, size, rank()}, most)
			}
		}
		if errors.Is(e, io.EOF) {
			return s, all, big, nil
		}
		if e != nil {
			return s, all, big, e
		}
	}
}

// ScratchWriter writes the list of files into a scratch folder (sys.Host).
type ScratchWriter interface {
	WriteTestInclude(stage string, data []byte) error
}

func (m *Manager) sizeOf(p string) (int64, error) {
	if m.SizeOf != nil {
		return m.SizeOf(p)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return 0, err
	}
	if !fi.Mode().IsRegular() {
		return 0, fmt.Errorf("%s isn't a file", p)
	}
	return fi.Size(), nil
}

// RunTest is one test restore (packratd -test-restore, in the job's unit)
// into stage, which the job made and removes.
func (m *Manager) RunTest(ctx context.Context, name, rev, stage string, say func(string)) error {
	if !sys.IsRestoreStage(stage) {
		return fmt.Errorf("%s isn't a scratch folder", stage)
	}
	p, err := m.plan(name)
	if err != nil {
		return err
	}
	if planRevision(p) != rev {
		return errors.New("the plan changed after this test was queued: run it again to use the new settings")
	}
	r := config.ResticRepo{Name: p.Repository, Repo: p.Repo}
	prog := of(p.Repo)
	snaps, err := m.plansPoints(ctx, r, name)
	if err != nil {
		return err
	}
	if len(snaps) == 0 {
		say(runWarning + "nothing was tested")
		say(runResult + "No snapshots yet")
		return nil
	}
	newest := slices.MaxFunc(snaps, func(a, b RepoSnapshot) int { return a.Time.Compare(b.Time) })
	id := newest.Full[:min(8, len(newest.Full))]
	room, err := m.free(path.Dir(path.Dir(stage)))
	if err != nil {
		return fmt.Errorf("reading the free space for the scratch folder: %w", err)
	}
	most := min(int64(TestBytes), room/4)
	if most < 1000*1000 {
		return fmt.Errorf("there is no room for the scratch folder: %s has %s free", path.Dir(path.Dir(stage)), human(room))
	}
	say(fmt.Sprintf("Picking files from %s %s of %s", pointWord(p.Repo), id, newest.Time.In(tz.Local()).Format("2 Jan 2006 15:04")))
	pr, pw := io.Pipe()
	lsErr := make(chan error, 1)
	go func() {
		err := prog.walk(ctx, m.Host, r, newest, pw)
		pw.Close()
		lsErr <- err
	}()
	s, all, big, perr := pick(pr, prog.item, most, rand.Uint64)
	pr.Close()
	if err := errors.Join(<-lsErr, perr); err != nil {
		return fmt.Errorf("%s %s can’t be read: %s", pointWord(p.Repo), id, m.testWhy(err, r))
	}
	if s.Len() == 0 {
		why := "the newest " + pointWord(p.Repo) + " has no files"
		if big > 0 {
			why = "every file in the newest " + pointWord(p.Repo) + " is over " + human(most) + ", more than a test restores"
		}
		say(runWarning + "nothing was tested: " + why)
		say(runResult + "Snapshot " + id + " was read")
		return nil
	}
	files := s.files
	slices.SortFunc(files, func(a, b picked) int { return strings.Compare(a.path, b.path) })
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.path)
	}
	say(fmt.Sprintf("Restoring %s of %d, %s", filesText(len(files)), all, human(s.bytes)))
	bad, other, rerr := prog.tryRestore(ctx, m.Host, r, newest, stage, names, say)
	if ctx.Err() != nil {
		return errors.New("stopped")
	}
	failed := []string{}
	for _, f := range files {
		// the program checked the contents; this is that nothing it
		// was asked for is missing without a word
		n, err := m.sizeOf(path.Join(stage, f.path))
		if err != nil || n != f.size || slices.Contains(bad, f.path) {
			failed = append(failed, f.path)
		}
	}
	say(fmt.Sprintf("%s%s %d %d %d", runTested, id, len(files), s.bytes, len(failed)))
	for _, o := range other[:min(len(other), 40)] {
		say(o)
	}
	if len(failed) > 0 {
		for _, f := range failed[:min(len(failed), 100)] {
			say(runFailed + f)
		}
		return fmt.Errorf("%d of %s couldn’t be restored from %s", len(failed), filesText(len(files)), p.Repository)
	}
	if rerr != nil {
		return fmt.Errorf("the files came back, but the restore ended with an error: %s", m.testWhy(rerr, r))
	}
	say(fmt.Sprintf("%sRestored %s, %s, from %s %s: every one is as it was backed up", runResult, filesText(len(files)), human(s.bytes), pointWord(p.Repo), id))
	return nil
}

func filesText(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// plansPoints are a plan's restore points, made on this NAS.
func (m *Manager) plansPoints(ctx context.Context, r config.ResticRepo, plan string) ([]RepoSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	c := m.readRepoSnapshots(ctx, r)
	if c.err != nil {
		return nil, fmt.Errorf("%s: %w", r.Name, c.err)
	}
	host := m.host()
	return slices.DeleteFunc(c.snaps, func(s RepoSnapshot) bool { return s.Plan != plan || s.Host != host }), nil
}

// testWhy is what restic said, in a line.
func (m *Manager) testWhy(err error, r config.ResticRepo) string {
	if r.Repo.Program != "" {
		return words(r.Repo, err)
	}
	var ee *sys.ExitError
	if errors.As(err, &ee) && ee.Code == 1 && serverWords(ee.Stderr) == "" {
		for _, l := range strings.Split(ee.Stderr, "\n") {
			if s, ok := strings.CutPrefix(l, "Fatal: "); ok {
				return strings.TrimSuffix(s, ".")
			}
		}
	}
	return explain(err)
}

// restoreErrors reads restic restore --json: the files it says went wrong,
// and what it said. restic 0.18 and 0.19 print these on stderr.
func restoreErrors(stdout string, err error) (files, said []string) {
	text := stdout
	var ee *sys.ExitError
	if errors.As(err, &ee) {
		text += "\n" + ee.Stderr
	}
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		var x struct {
			Type  string `json:"message_type"`
			Item  string `json:"item"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		switch {
		case l == "":
		case strings.HasPrefix(l, "{") && json.Unmarshal([]byte(l), &x) == nil:
			if x.Type == "error" {
				if x.Item != "" && !slices.Contains(files, x.Item) {
					files = append(files, x.Item)
				}
				said = append(said, x.Item+": "+x.Error.Message)
			}
		default:
			said = append(said, l)
		}
	}
	return files, said
}
