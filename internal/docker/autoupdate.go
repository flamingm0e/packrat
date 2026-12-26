package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"packrat/internal/jobs"
)

// Automatic updates (Phase 17 part 3, owner 2026-12-25, Q48 and Q49): in
// the maintenance window, after the system's own updates, the stacks that
// ask for it are updated one after the other, each by the same job a
// person would start. One that doesn't come up goes back once, unless it
// has a database.

const (
	autoKey = "docker.auto"
	// autoWait leaves the window's start to the system's updates, which
	// the job runner queues within a minute.
	autoWait = 2 * time.Minute
	// autoRetry: how soon the registries are asked again when none answered.
	autoRetry = 10 * time.Minute
	autoBy    = "schedule"
)

// autoRun is a window's automatic updates, in KV: they go on after a
// restart of packratd or of the NAS.
type autoRun struct {
	End  time.Time `json:"end"` // the window's, which tells windows apart
	Todo []string  `json:"todo,omitempty"`
	// Stack is under way, by Job; Back: that job takes it back.
	Stack  string   `json:"stack,omitempty"`
	Job    int64    `json:"job,omitempty"`
	Back   bool     `json:"back,omitempty"`
	Images []string `json:"images,omitempty"`
	// Leave: why it isn't taken back when it doesn't come up.
	Leave string `json:"leave,omitempty"`
	// What the update left, for the message about going back.
	Trouble string   `json:"trouble,omitempty"`
	Updated []string `json:"updated,omitempty"` // said in one message at the end
}

func (m *Manager) autoState() *autoRun {
	a := &autoRun{}
	if s, err := m.KV.Value(autoKey); err == nil && s != "" {
		if json.Unmarshal([]byte(s), a) != nil {
			a = &autoRun{}
		}
	}
	return a
}

func (m *Manager) keepAuto(a *autoRun) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return m.KV.SetValue(autoKey, string(b))
}

// SetAutoUpdate turns a managed stack's automatic updates on or off.
func (m *Manager) SetAutoUpdate(name string, on bool) error {
	rec, err := m.Store.Stacks()
	if err != nil {
		return err
	}
	if _, err := m.stackRecord(rec, name); err != nil {
		return err
	}
	return m.Store.SetAutoUpdate(name, on)
}

// AutoStacks names the stacks that update by themselves.
func (m *Manager) AutoStacks() []string {
	rec, err := m.Store.Stacks()
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range rec.Stacks {
		if s.AutoUpdate {
			out = append(out, s.Name)
		}
	}
	slices.Sort(out)
	return out
}

// RunAutoUpdates follows the maintenance window.
func (m *Manager) RunAutoUpdates(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := m.autoStep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("docker: automatic updates", "err", err)
		}
	}
}

// autoStep does what can be done now, and returns while a job runs.
func (m *Manager) autoStep(ctx context.Context) error {
	if m.KV == nil || m.Jobs == nil || m.Window == nil {
		return nil
	}
	a := m.autoState()
	if a.Stack != "" {
		if busy, err := m.autoEnded(ctx, a); busy || err != nil {
			return err
		}
	}
	now := m.now()
	end, open := m.Window(now)
	if !open || !a.End.Equal(end) {
		if len(a.Todo) > 0 || len(a.Updated) > 0 { // that window is over
			a.Todo = nil
			m.autoReport(ctx, a)
			if err := m.keepAuto(a); err != nil {
				return err
			}
		}
	}
	if !open {
		m.autoSeen = time.Time{}
		return nil
	}
	if m.ReadOnly != nil && m.ReadOnly() {
		return nil
	}
	if m.autoSeen.IsZero() {
		m.autoSeen = now
	}
	if now.Sub(m.autoSeen) < autoWait || m.SystemUpdate != nil && m.SystemUpdate() {
		return nil
	}
	if !a.End.Equal(end) {
		names := m.AutoStacks()
		if len(names) == 0 || now.Before(m.autoNext) {
			return nil
		}
		if err := m.checkAuto(ctx, names); err != nil {
			m.autoNext = now.Add(autoRetry)
			return err
		}
		*a = autoRun{End: end, Todo: names}
		if err := m.keepAuto(a); err != nil {
			return err
		}
	}
	for len(a.Todo) > 0 {
		name := a.Todo[0]
		a.Todo = a.Todo[1:]
		if err := m.autoStart(ctx, a, name); err != nil {
			m.report(ctx, true, name+" wasn't updated", "Its automatic update couldn't start: "+plain(err)+". Its containers weren't touched.", name)
		}
		if err := m.keepAuto(a); err != nil {
			return err
		}
		if a.Stack != "" {
			return nil
		}
	}
	if len(a.Updated) > 0 {
		m.autoReport(ctx, a)
		return m.keepAuto(a)
	}
	return nil
}

func plain(err error) string {
	return strings.TrimSuffix(strings.TrimPrefix(err.Error(), ErrInput.Error()+": "), ".")
}

// autoStart updates one stack if it runs and has a newer image that didn't
// fail here before.
func (m *Manager) autoStart(ctx context.Context, a *autoRun, name string) error {
	rec, err := m.Store.Stacks()
	if err != nil {
		return err
	}
	r, err := m.stackRecord(rec, name)
	if err != nil || !r.AutoUpdate {
		return nil // turned off, or no longer managed, since
	}
	q := Request{Action: "redeploy", Name: name}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return err
	}
	up := pl.Update
	if len(up.Changes) == 0 || up.Stopped {
		return nil
	}
	if p := m.pasts()[name]; p != nil && p.failedOnce(m.kept(), up.Images) {
		return nil
	}
	q.Revision, q.auto, q.until = pl.Revision, true, a.End
	res, err := m.Apply(ctx, q, autoBy)
	if err != nil {
		return err
	}
	a.Stack, a.Job, a.Back, a.Images, a.Leave, a.Trouble = name, res.Job.ID, false, up.Images, "", ""
	switch {
	case up.Database:
		a.Leave = "this stack has a database"
	case up.NoBack != "":
		a.Leave = up.NoBack
	}
	return nil
}

// failedOnce: one of these newer images was already tried, and didn't come
// up or was taken back. It isn't tried again by itself until the registry
// has another.
func (p *past) failedOnce(k *kept, images []string) bool {
	if p.State == "ok" {
		return false
	}
	return slices.ContainsFunc(images, func(name string) bool {
		x := k.Images[name]
		return x != nil && slices.Contains(p.New[name], x.Digest)
	})
}

// autoEnded looks at the job under way. busy: it hasn't ended, or going
// back has just started.
func (m *Manager) autoEnded(ctx context.Context, a *autoRun) (busy bool, err error) {
	j, err := m.Jobs.Get(a.Job)
	if err != nil {
		slog.Warn("docker: an automatic update's job is gone", "job", a.Job, "err", err)
		a.Stack = ""
		return false, m.keepAuto(a)
	}
	if j.Active() {
		return true, nil
	}
	m.unfinished(j) // JobDone runs beside this, and may not have yet
	name, link := a.Stack, a.Stack
	p := m.pasts()[name]
	switch {
	case a.Back && j.State == jobs.Done:
		m.report(ctx, true, name+": the automatic update didn't come up, so Packrat went back",
			a.Trouble+" It runs on its previous images again. Packrat won't try this image by itself again; it waits for a newer one.", link)
	case a.Back:
		m.leave(name, "going back didn't bring it up either")
		m.report(ctx, true, name+" doesn't run after its automatic update", a.Trouble+" Packrat went back to the previous images, but that didn't bring it up either: "+strings.TrimSuffix(j.Result, ".")+".", link)
	case j.State == jobs.Done:
		if p != nil && p.Job == j.ID { // an image did change
			a.Updated = append(a.Updated, name+": "+strings.Join(a.Images, ", "))
		}
	case j.State != jobs.Failed: // canceled, or the window closed first
	case p == nil || p.Job != j.ID || p.State != "failed":
		m.report(ctx, true, name+" wasn't updated", strings.TrimSuffix(j.Result, ".")+". Its containers weren't touched.", link)
	default:
		a.Trouble = sentence(p)
		why := a.Leave
		if why == "" {
			if err := m.autoBack(ctx, a); err == nil {
				return true, nil
			} else {
				why = "going back isn't possible (" + plain(err) + ")"
			}
		}
		m.leave(name, why)
		m.report(ctx, true, name+": the automatic update didn't come up", a.Trouble+" Because "+why+", Packrat left it as it is.", link)
	}
	a.Stack = ""
	return false, m.keepAuto(a)
}

func sentence(p *past) string {
	s := p.Trouble
	if x, ok := strings.CutPrefix(s, "it "); ok { // not a container's name
		s = "It " + x
	}
	return strings.TrimSpace(s + ". " + p.Rest)
}

// autoBack takes the stack back, once.
func (m *Manager) autoBack(ctx context.Context, a *autoRun) error {
	q := Request{Action: "rollback", Name: a.Stack}
	pl, err := m.Plan(ctx, q)
	if err != nil {
		return err
	}
	q.Revision, q.auto = pl.Revision, true
	res, err := m.Apply(ctx, q, autoBy)
	if err != nil {
		return err
	}
	a.Job, a.Back = res.Job.ID, true
	return m.keepAuto(a)
}

// leave notes on the stack why Packrat didn't take it back.
func (m *Manager) leave(name, why string) {
	if err := m.setPast(name, func(p *past) *past { p.Left = why; return p }); err != nil {
		slog.Warn("docker: keeping an update's result", "err", err)
	}
}

func (m *Manager) autoReport(ctx context.Context, a *autoRun) {
	if len(a.Updated) == 0 {
		return
	}
	title, link := fmt.Sprintf("%d stacks were updated", len(a.Updated)), ""
	if len(a.Updated) == 1 {
		link, _, _ = strings.Cut(a.Updated[0], ":")
		title = link + " was updated"
	}
	m.report(ctx, false, title, strings.Join(a.Updated, " · "), link)
	a.Updated = nil
}

func (m *Manager) report(ctx context.Context, problem bool, title, detail, stack string) {
	if m.Report == nil {
		return
	}
	if err := m.Report(ctx, problem, title, detail, stack); err != nil {
		slog.Warn("docker: the message about an automatic update", "err", err)
	}
}
