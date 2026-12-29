package restic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"packrat/internal/tz"
)

// Phase 14 (owner, 2026-12-17, Q31–Q34): a repository's locks, Unlock
// (restic unlock: stale locks only), and a full check.

// StaleAfter is how long restic waits before it calls a lock that isn't
// refreshed stale (a running restic refreshes its lock every 5 minutes).
const StaleAfter = 30 * time.Minute

// maxLocks is the most locks read one by one; more are only counted.
const maxLocks = 20

// Lock is one of a repository's locks, as restic cat lock shows it.
type Lock struct {
	ID        string    `json:"id"`
	Time      time.Time `json:"time"` // when it was made or last refreshed
	Exclusive bool      `json:"exclusive"`
	Hostname  string    `json:"hostname"`
	Username  string    `json:"username"`
	PID       int       `json:"pid"`
	// Here: made on this NAS. Stale: its process is gone from this NAS, or
	// it wasn't refreshed for 30 minutes; restic unlock removes it.
	Here  bool `json:"here"`
	Stale bool `json:"stale"`
}

// Locks is what a repository's locks are now.
type Locks struct {
	Repository string `json:"repository"`
	Locks      []Lock `json:"locks"`
	// More counts locks beyond the first 20, which weren't read.
	More int `json:"more,omitempty"`
	// Unread counts locks that are there but couldn't be read (the
	// repository didn't answer, say), and UnreadWhy is the last reason:
	// nothing is known about them, so the repository counts as locked (#374).
	Unread    int    `json:"unread,omitempty"`
	UnreadWhy string `json:"unread_why,omitempty"`
	// Unlockable: Unlock is offered (not on an append-only server, which
	// refuses the delete).
	Unlockable bool      `json:"unlockable"`
	Read       time.Time `json:"read"`
}

func (m *Manager) hostname() string {
	if m.Hostname != nil {
		return m.Hostname()
	}
	h, _ := os.Hostname()
	return h
}

func (m *Manager) alive(pid int) bool {
	if m.Alive != nil {
		return m.Alive(pid)
	}
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// RepoLocks reads a repository's locks without taking one (restic list
// locks and cat lock, --no-lock). Allowed in read-only mode.
func (m *Manager) RepoLocks(ctx context.Context, name string) (*Locks, error) {
	r, _, err := m.repoNamed(name)
	if err != nil {
		return nil, err
	}
	if r.Repo.Program != "" { // Borg doesn't say who holds them, and removes its own
		return &Locks{Repository: name, Locks: []Lock{}, Read: m.now()}, nil
	}
	out, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "list", "locks", "--no-lock")...)
	if err != nil {
		return nil, errors.New(explain(err))
	}
	res := &Locks{Repository: name, Locks: []Lock{}, Unlockable: !r.Repo.AppendOnly, Read: m.now()}
	host := m.hostname()
	// A lock that can't be read was removed meanwhile (its restic
	// finished) only when a second listing no longer has it: any other
	// failure leaves a lock nothing is known about (#374).
	var still map[string]bool
	for _, id := range strings.Fields(string(out)) {
		if len(res.Locks)+res.Unread >= maxLocks {
			res.More++
			continue
		}
		raw, err := m.Host.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "cat", "lock", id, "--no-lock")...)
		if err != nil {
			if still == nil {
				again, lerr := m.Host.RunEnv(ctx, repoEnv(r), "restic", append(repoCommon(r), "list", "locks", "--no-lock")...)
				if lerr != nil {
					return nil, errors.New(explain(lerr))
				}
				still = map[string]bool{}
				for _, s := range strings.Fields(string(again)) {
					still[s] = true
				}
			}
			if still[id] {
				res.Unread++
				res.UnreadWhy = explain(err)
			}
			continue
		}
		var l Lock
		if err := json.Unmarshal(raw, &l); err != nil {
			return nil, fmt.Errorf("restic cat lock: %w", err)
		}
		l.ID = id
		l.Here = host != "" && l.Hostname == host
		l.Stale = m.now().Sub(l.Time) > StaleAfter || (l.Here && !m.alive(l.PID))
		res.Locks = append(res.Locks, l)
	}
	return res, nil
}

// Describe says who holds a lock: "restic on laptop (robin, PID 4182,
// exclusive, refreshed 17 Dec 09:14)".
func (l Lock) Describe() string {
	kind := "shared"
	if l.Exclusive {
		kind = "exclusive"
	}
	who := "restic on " + l.Hostname
	if l.Here {
		who = "restic on this NAS"
	}
	s := fmt.Sprintf("%s (%s, PID %d, %s, refreshed %s)", who, l.Username, l.PID, kind, l.Time.In(tz.Local()).Format("2 Jan 15:04"))
	if l.Stale {
		s += ", stale"
	}
	return s
}

// LockHolders describes who holds a repository's locks, for a job that
// failed on one (exit 11). Empty when they can't be read.
func (m *Manager) LockHolders(ctx context.Context, name string) []string {
	ls, err := m.RepoLocks(ctx, name)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range ls.Locks {
		out = append(out, l.Describe())
	}
	if ls.Unread == 1 {
		out = append(out, "a lock that couldn't be read")
	} else if ls.Unread > 1 {
		out = append(out, fmt.Sprintf("%d locks that couldn't be read", ls.Unread))
	}
	return out
}

// RepoAppendOnly reports whether a repository's server refuses deletes,
// so it can't be unlocked from here.
func (m *Manager) RepoAppendOnly(name string) bool {
	r, _, err := m.repoNamed(name)
	return err == nil && r.Repo.AppendOnly
}
