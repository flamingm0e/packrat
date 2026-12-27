package replication

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/copies"
	"packrat/internal/sys"
	"packrat/internal/systems"
)

// Replicating to a linked system (Phase 20): zfs send over SSH, as to any
// other host, but the link sets it up. The other system says where copies
// go and which account and host keys to use, takes this NAS's public key
// and its plans, and removes old copies itself.

// Linked is what the links do for replication (package systems).
type Linked interface {
	Links() ([]systems.Link, error)
	CopyInfo(ctx context.Context, name string) (in copies.Info, host string, err error)
	CopyKey(ctx context.Context, name, key string) error
	CopyPlans(ctx context.Context, name string, ps []config.CopyPlan) error
	CopiesRan(ctx context.Context, name, plan string) (copies.Pruned, error)
	CopyDrop(ctx context.Context, name, ds string) error
	CopySettings(ctx context.Context, name string, on bool, at string) error
	CopiesHeld(ctx context.Context, name string) (copies.Held, error)
}

// linkedInfo is a linked system's answer, kept a short while.
type linkedInfo struct {
	in   copies.Info
	host string
	err  error
}

const linkedFor = time.Minute

func (m *Manager) info(ctx context.Context, system string, fresh bool) linkedInfo {
	if m.Linked == nil {
		return linkedInfo{err: inputErr("linked systems aren't available")}
	}
	ctx = context.WithoutCancel(ctx)
	return m.infos.Get(system, m.now(), linkedFor, fresh, func() linkedInfo {
		var i linkedInfo
		i.in, i.host, i.err = m.Linked.CopyInfo(ctx, system)
		return i
	})
}

// reach fills in how to reach a linked target: only for commands, never
// saved.
func reach(t config.ReplTarget, i linkedInfo) config.ReplTarget {
	t.User, t.Host, t.Port = i.in.Account, i.host, i.in.Port
	return t
}

// notStored is why a linked system can't take copies now.
func notStored(system string, in copies.Info) error {
	r := in.Reason
	if r == "" {
		r = "It doesn't store copies for this NAS."
	}
	return inputErr("%s: %s", system, strings.ToLower(r[:1])+r[1:])
}

// message is an error without the "invalid request" of its package.
func message(err error) string {
	return strings.TrimPrefix(systems.Message(err), ErrInput.Error()+": ")
}

func knownHosts(system string, in copies.Info) string {
	var b strings.Builder
	b.WriteString("# Written by Packrat: " + system + "'s SSH host keys, as it gave them over the link.\n")
	for _, k := range in.HostKeys {
		b.WriteString(strings.ToLower(system) + " " + k + "\n")
	}
	return b.String()
}

func publicKey(h sys.Runner, system string) string {
	b, err := h.ReadFile(sys.CopiesKey(system) + ".pub")
	if f := strings.Fields(string(b)); err == nil && len(f) >= 2 {
		return f[0] + " " + f[1]
	}
	return ""
}

// scan reads the host keys that answer at a linked system's SSH port and
// checks that they are the ones it gave over the link.
func scan(ctx context.Context, h sys.Runner, system string, i linkedInfo) error {
	port := strconv.Itoa(i.in.Port)
	if !sys.SyncHost(i.host) {
		return inputErr("%s is linked at %s, which SSH can't use here: link it again by its name or IPv4 address", system, i.host)
	}
	out, _ := h.Run(ctx, "ssh-keyscan", "-p", port, "-t", "ed25519,ecdsa,rsa", i.host)
	answered := false
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) != 3 || strings.HasPrefix(l, "#") {
			continue
		}
		answered = true
		if slices.Contains(i.in.HostKeys, f[1]+" "+f[2]) {
			return nil
		}
	}
	if !answered {
		return inputErr("%s's SSH doesn't answer at %s, port %s, and copies travel over it. On %s, turn SSH on in System › Services, and open it to this NAS in Network › Firewall", system, i.host, port, system)
	}
	return inputErr("the machine that answers SSH at %s, port %s isn't %s: its host key isn't the one %s gave over the link. Nothing is sent there", i.host, port, system, system)
}

// planLinked checks a linked target and works out what setting it up
// takes. old is the plan as it is (nil: a new one): when the linked system
// can't be asked, a plan that already sends there can still be changed or
// turned off.
func (m *Manager) planLinked(ctx context.Context, p *config.ReplicationPlan, old *config.ReplicationPlan, pl *Plan) error {
	t := &p.Target
	i := m.info(ctx, t.System, true)
	err := i.err
	if err == nil && !i.in.Allowed {
		err = notStored(t.System, i.in)
	}
	if err == nil {
		if err = scan(ctx, m.Host, t.System, i); err == nil && !sys.CopiesAccount(i.in.Account) {
			err = inputErr("%s gave an account this NAS can't use", t.System)
		}
	}
	if err != nil {
		if old == nil || old.Target.Kind != "linked" || old.Target.System != t.System {
			return err
		}
		t.Dataset = old.Target.Dataset
		pl.Warnings = append(pl.Warnings, "Its runs fail for now. "+message(err)+".")
		return nil
	}
	t.Dataset = i.in.Dataset
	pl.linked = &i
	pl.target = reach(*t, i)
	pl.Commands = append(pl.Commands, m.setUpCommands(t.System, i)...)
	pl.Commands = append(pl.Commands, "tell "+t.System+" the plan's schedule and what to keep, over the link")
	pl.Notes = append(pl.Notes,
		fmt.Sprintf("Set up over the link, nothing to compare or paste: an SSH key used only for %s, which there may only add copies to %s and bring them back.", t.System, t.Dataset),
		fmt.Sprintf("%s removes the older copies itself, and always keeps at least %s. This NAS can't delete copies there.", t.System, i.in.AlwaysKeep))
	for _, l := range m.links() {
		if l.Name == t.System && l.Access == systems.Full {
			pl.Warnings = append(pl.Warnings, "This NAS has full control of "+t.System+", so someone who takes over this NAS could still delete the copies there. A watch-only link is enough for copies: change it in System › Systems.")
		}
	}
	return nil
}

func (m *Manager) links() []systems.Link {
	if m.Linked == nil {
		return nil
	}
	l, _ := m.Linked.Links()
	return l
}

func showCmd(c []string) string {
	c = slices.Clone(c)
	for i := range c {
		if c[i] == "" {
			c[i] = `""`
		}
	}
	return strings.Join(c, " ")
}

// makeKey: the folder first, which a NAS that never had a key doesn't have.
func makeKey(system string) [][]string {
	return [][]string{{"mkdir", "-p", "-m", "700", sys.KeysDir}, sys.CopiesKeygen(system)}
}

// setUpCommands is what setUp will do.
func (m *Manager) setUpCommands(system string, i linkedInfo) (out []string) {
	pub := publicKey(m.Host, system)
	if pub == "" {
		for _, c := range makeKey(system) {
			out = append(out, showCmd(c))
		}
	}
	if pub == "" || pub != i.in.Key {
		out = append(out, "give "+system+" the key's public half, over the link")
	}
	if b, err := m.Host.ReadFile(sys.CopiesKnownHosts(system)); err != nil || string(b) != knownHosts(system, i.in) {
		out = append(out, "write "+sys.CopiesKnownHosts(system)+" ("+system+"'s host keys, from the link)")
	}
	return out
}

// setUp gives the linked system this NAS's key and keeps its host keys,
// then tries the connection. log gets what it did.
func setUp(ctx context.Context, h Host, l Linked, system string, i linkedInfo, log func(string)) error {
	pub := publicKey(h, system)
	if pub == "" {
		for _, c := range makeKey(system) {
			log("$ " + showCmd(c))
			if _, err := h.Run(ctx, c[0], c[1:]...); err != nil {
				return fmt.Errorf("making the key: %w", err)
			}
		}
		if pub = publicKey(h, system); pub == "" {
			return errors.New("the key that was made can't be read")
		}
	}
	if pub != i.in.Key {
		if err := l.CopyKey(ctx, system, pub); err != nil {
			return fmt.Errorf("giving %s the key: %s", system, systems.Message(err))
		}
		log("Gave " + system + " this NAS's public key, over the link")
	}
	want := knownHosts(system, i.in)
	if b, err := h.ReadFile(sys.CopiesKnownHosts(system)); err != nil || string(b) != want {
		if err := h.WriteFile(sys.CopiesKnownHosts(system), []byte(want)); err != nil {
			return err
		}
		log("~ " + sys.CopiesKnownHosts(system))
	}
	t := reach(config.ReplTarget{Kind: "linked", System: system}, i)
	c := Zfs(t, "list", "-H", "-o", "name", i.in.Dataset)
	log("$ " + strings.Join(c, " "))
	if _, err := h.Run(ctx, c[0], c[1:]...); err != nil {
		return explain(t, err)
	}
	return nil
}

// copyPlans are the plans that send to a linked system, as it's told them.
func copyPlans(all []config.ReplicationPlan, system string) []config.CopyPlan {
	out := []config.CopyPlan{}
	for _, p := range all {
		if p.Target.Kind == "linked" && p.Target.System == system {
			out = append(out, config.CopyPlan{Name: p.Name, Datasets: p.Datasets, Recursive: p.Recursive, Every: p.Every, Time: p.Time, Enabled: p.Enabled, Keep: p.Keep})
		}
	}
	return out
}

// TellPlans tells every linked system that stores copies for this NAS its
// plans, when it doesn't know them as they are (it was off, or a plan was
// changed by a storage change).
func (m *Manager) TellPlans(ctx context.Context) {
	b, err := m.Store.Backups()
	if err != nil {
		return
	}
	var wg sync.WaitGroup
	for _, l := range m.links() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			i := m.info(ctx, l.Name, true)
			ps := copyPlans(b.Replication, l.Name)
			if i.err != nil || !i.in.Allowed || i.in.Plans == copies.PlansDigest(ps) {
				return
			}
			if err := m.Linked.CopyPlans(ctx, l.Name, ps); err != nil {
				slog.Warn("telling a linked system the replication plans", "system", l.Name, "err", err)
			}
		}()
	}
	wg.Wait()
}

// RunLinked keeps the linked systems told, every few minutes.
func (m *Manager) RunLinked(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		m.TellPlans(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// PlansTo names the plans that send to a linked system.
func (m *Manager) PlansTo(system string) []string {
	b, _ := m.Store.Backups()
	var out []string
	for _, p := range copyPlans(b.Replication, system) {
		out = append(out, p.Name)
	}
	return out
}

// LinkRemoved turns off the plans that sent to a linked system, and names
// them.
func (m *Manager) LinkRemoved(system string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var off []string
	err := m.Store.UpdateBackups(func(b *config.Backups) (bool, error) {
		for i := range b.Replication {
			if p := &b.Replication[i]; p.Target.Kind == "linked" && p.Target.System == system && p.Enabled {
				p.Enabled = false
				off = append(off, p.Name)
			}
		}
		return len(off) > 0, nil
	})
	m.infos.Forget(system)
	return off, err
}

// SystemTarget is a linked system as a target to pick.
type SystemTarget struct {
	Name   string `json:"name"`
	Color  int    `json:"color"`
	Access string `json:"access"`
	How    string `json:"how"`
	// OK: it can be picked; Reason says why not.
	OK         bool   `json:"ok"`
	Reason     string `json:"reason,omitempty"`
	Pool       string `json:"pool,omitempty"`
	Dataset    string `json:"dataset,omitempty"`
	Free       int64  `json:"free_bytes"`
	Limit      string `json:"limit,omitempty"`
	AlwaysKeep string `json:"always_keep,omitempty"`
}

// Systems asks every linked system whether it stores this NAS's copies.
func (m *Manager) Systems(ctx context.Context) []SystemTarget {
	ls := m.links()
	out := make([]SystemTarget, len(ls))
	var wg sync.WaitGroup
	for k, l := range ls {
		out[k] = SystemTarget{Name: l.Name, Color: l.Color, Access: l.Access, How: l.How}
		wg.Add(1)
		go func() {
			defer wg.Done()
			i, v := m.info(ctx, l.Name, true), &out[k]
			if i.err != nil {
				v.Reason = message(i.err)
				return
			}
			v.OK, v.Reason, v.Pool, v.Dataset, v.Free, v.Limit, v.AlwaysKeep = i.in.Allowed, i.in.Reason, i.in.Pool, i.in.Dataset, i.in.Free, i.in.Limit, i.in.AlwaysKeep
		}()
	}
	wg.Wait()
	return out
}

// begin gets a run to a linked system ready: it still stores this NAS's
// copies, where the plan says, and knows its key.
func (r *run) begin(l Linked) error {
	t := r.p.Target
	if l == nil {
		return errors.New("linked systems aren't available")
	}
	var i linkedInfo
	i.in, i.host, i.err = l.CopyInfo(r.ctx, t.System)
	if i.err != nil {
		return errors.New(message(i.err))
	}
	if !i.in.Allowed {
		return errors.New(message(notStored(t.System, i.in)))
	}
	if i.in.Dataset != t.Dataset {
		return fmt.Errorf("%s keeps this NAS's copies in %s now, not %s: open the plan and save it to send them there", t.System, i.in.Dataset, t.Dataset)
	}
	if err := setUp(r.ctx, r.h, l, t.System, i, r.out); err != nil {
		return err
	}
	r.linked = l
	r.p.Target = reach(t, i)
	return nil
}

// end tells the linked system the run is done: it removes old copies.
func (r *run) end() {
	res, err := r.linked.CopiesRan(r.ctx, r.p.Target.System, r.p.Name)
	switch {
	case err != nil:
		r.out(WarningLine + "old copies weren't removed yet: " + systems.Message(err))
	case res.Problem != "":
		r.out(WarningLine + r.p.Target.System + " couldn't remove old copies: " + res.Problem)
	case res.Removed > 0:
		r.out(fmt.Sprintf("%s removed %d old snapshots of the copies", r.p.Target.System, res.Removed))
	}
}

// linkedClash: two plans to one linked system can't bring datasets of the
// same name.
func linkedClash(p, o config.ReplicationPlan) (string, bool) {
	if p.Target.Kind != "linked" || o.Target.Kind != "linked" || p.Target.System != o.Target.System {
		return "", false
	}
	for _, a := range p.Datasets {
		for _, b := range o.Datasets {
			if path.Base(a) == path.Base(b) {
				return path.Base(a), true
			}
		}
	}
	return "", false
}
