// Package quotas is per-user limits on shares (Phase 10, owner 2026-12-12;
// design UsersQuotas.dc.html): on ZFS, a limit per user on a share's
// dataset (userquota@), and what each user's files take there. Other
// filesystems say why they can't have one (ZFS only for now).
package quotas

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"packrat/internal/config"
	"packrat/internal/steps"
	"packrat/internal/sys"
)

// ErrInput is a request that can't be done as asked.
var ErrInput = errors.New("invalid request")

// ErrStale: what's planned changed since the plan was reviewed (409
// plan_changed): plan it again and show the new plan.
var ErrStale = errors.New("review the new plan and apply again")

func inputErr(f string, a ...any) error { return fmt.Errorf("%w: %s", ErrInput, fmt.Sprintf(f, a...)) }

// Host runs commands and writes files.
type Host interface {
	steps.Host
	sys.Runner
}

// Manager reads and sets user quotas.
type Manager struct {
	Host  Host
	Store *config.Store
	// Level is a user's access to a share ("rw", "r", ""), as Samba and
	// Files give it.
	Level func(user string, access map[string]string) string
}

// place is a share and the filesystem it's on.
type place struct {
	share   config.Share
	dataset string // ZFS: the dataset holding the share
	fstype  string
	why     string // why it can't have a limit ("": it can)
}

func whyNot(fstype string) string {
	switch fstype {
	case "zfs":
		return ""
	case "fuse.mergerfs":
		return "mergerfs spreads files over several disks, so one limit can't hold across them."
	case "xfs":
		return "XFS keeps per-user limits only when mounted with quotas on, which Packrat doesn't do yet (it needs a remount)."
	case "ext4":
		return "ext4 keeps per-user limits only when mounted with quotas on, which Packrat doesn't do yet (it needs a remount)."
	case "btrfs":
		return "Btrfs limits space per subvolume, not per user."
	case "fuse.rclone":
		return "An rclone mount: the remote decides how much fits."
	case "":
		return "Packrat can't tell which filesystem the share is on."
	}
	return fstype + " has no per-user limits Packrat can set."
}

func (m *Manager) places(ctx context.Context) ([]place, error) {
	sh, err := m.Store.Shares()
	if err != nil {
		return nil, err
	}
	var out []place
	for _, s := range sh.Shares {
		p := place{share: s}
		if o, err := m.Host.Run(ctx, "findmnt", "-n", "-o", "SOURCE,FSTYPE", "-T", s.Path); err == nil {
			if f := strings.Fields(string(o)); len(f) >= 2 {
				p.fstype = f[1]
				if f[1] == "zfs" && sys.DatasetName(f[0]) {
					p.dataset = f[0]
				}
			}
		}
		p.why = whyNot(p.fstype)
		if p.fstype == "zfs" && p.dataset == "" {
			p.why = "Packrat can't tell which ZFS dataset holds the share."
		}
		out = append(out, p)
	}
	return out, nil
}

// space is a dataset's use and limit per user (bytes; limit 0: none).
type space map[string][2]int64

func (m *Manager) userspace(ctx context.Context, dataset string) (space, error) {
	sp := space{}
	out, err := m.Host.Run(ctx, "zfs", "userspace", "-Hp", "-o", "name,used,quota", dataset)
	if err != nil {
		return nil, fmt.Errorf("reading ZFS usage and quotas on %s: %w", dataset, err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(l, "\t")
		if l == "" {
			continue
		}
		if len(f) != 3 || f[0] == "" {
			return nil, fmt.Errorf("incomplete ZFS usage on %s", dataset)
		}
		used, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil || used < 0 {
			return nil, fmt.Errorf("invalid ZFS usage on %s", dataset)
		}
		var limit int64
		if f[2] != "none" && f[2] != "-" {
			limit, err = strconv.ParseInt(f[2], 10, 64)
			if err != nil || limit < 0 {
				return nil, fmt.Errorf("invalid ZFS quota on %s", dataset)
			}
		}
		sp[f[0]] = [2]int64{used, limit}
	}
	return sp, nil
}

// Use is a user's space in one share.
type Use struct {
	Share   string `json:"share"`
	Dataset string `json:"dataset,omitempty"`
	FSType  string `json:"fstype,omitempty"`
	Used    int64  `json:"used"`
	Limit   int64  `json:"limit"` // 0: no limit
	// Why the share can't have a limit ("": it can).
	Why string `json:"why,omitempty"`
	// Shared: other shares on the same dataset, which the limit covers too.
	Shared []string `json:"shared,omitempty"`
}

// ForUser is user's space in each share they can open.
func (m *Manager) ForUser(ctx context.Context, user string) ([]Use, error) {
	ps, err := m.places(ctx)
	if err != nil {
		return nil, err
	}
	cache := map[string]space{}
	out := []Use{}
	for _, p := range ps {
		if m.Level != nil && m.Level(user, p.share.Access) == "" {
			continue
		}
		u := Use{Share: p.share.Name, Dataset: p.dataset, FSType: p.fstype, Why: p.why}
		if p.why == "" {
			sp, ok := cache[p.dataset]
			if !ok {
				sp, err = m.userspace(ctx, p.dataset)
				if err != nil {
					return nil, err
				}
				cache[p.dataset] = sp
			}
			u.Used, u.Limit = sp[user][0], sp[user][1]
			for _, o := range ps {
				if o.dataset == p.dataset && o.share.Name != p.share.Name {
					u.Shared = append(u.Shared, o.share.Name)
				}
			}
		}
		out = append(out, u)
	}
	return out, nil
}

// UserUse is one user's space in a share.
type UserUse struct {
	User  string `json:"user"`
	Used  int64  `json:"used"`
	Limit int64  `json:"limit"`
}

// Share is a share's space per user ("why": it can't have limits), and
// what files of other accounts (apps, root) take.
type Share struct {
	Dataset string    `json:"dataset,omitempty"`
	Why     string    `json:"why,omitempty"`
	Users   []UserUse `json:"users"`
	Others  int64     `json:"others"`
}

// ForShare is a share's space per Packrat user.
func (m *Manager) ForShare(ctx context.Context, name string) (*Share, error) {
	ps, err := m.places(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(ps, func(p place) bool { return p.share.Name == name })
	if i < 0 {
		return nil, inputErr("there is no share %q", name)
	}
	p := ps[i]
	out := &Share{Dataset: p.dataset, Why: p.why, Users: []UserUse{}}
	if p.why != "" {
		return out, nil
	}
	accs, _, err := m.Store.Accounts()
	if err != nil {
		return nil, err
	}
	sp, err := m.userspace(ctx, p.dataset)
	if err != nil {
		return nil, err
	}
	for _, a := range accs {
		v := sp[a.Name]
		out.Users = append(out.Users, UserUse{User: a.Name, Used: v[0], Limit: v[1]})
		delete(sp, a.Name)
	}
	for _, v := range sp {
		out.Others += v[0]
	}
	return out, nil
}

// Total is a user's space over every dataset with a share.
type Total struct {
	Used   int64 `json:"used"`
	Limits int   `json:"limits"`
}

// Totals is every Packrat user's space, for the users list.
func (m *Manager) Totals(ctx context.Context) (map[string]Total, error) {
	ps, err := m.places(ctx)
	if err != nil {
		return nil, err
	}
	accs, _, err := m.Store.Accounts()
	if err != nil {
		return nil, err
	}
	out := map[string]Total{}
	seen := map[string]bool{}
	for _, p := range ps {
		if p.why != "" || seen[p.dataset] {
			continue
		}
		seen[p.dataset] = true
		sp, err := m.userspace(ctx, p.dataset)
		if err != nil {
			return nil, err
		}
		for _, a := range accs {
			t := out[a.Name]
			t.Used += sp[a.Name][0]
			if sp[a.Name][1] > 0 {
				t.Limits++
			}
			out[a.Name] = t
		}
	}
	return out, nil
}

var sizeRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([KMGTP]?)(?:I?B)?$`)

// ParseSize reads a limit: 200G, 1.5 TB, 500M ("", none: no limit, 0).
func ParseSize(s string) (int64, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s == "" || s == "NONE" || s == "0" {
		return 0, nil
	}
	m := sizeRe.FindStringSubmatch(s)
	if m == nil {
		return 0, inputErr("a limit is a size like 200G, 1.5T or 500M (or none)")
	}
	v, _ := strconv.ParseFloat(m[1], 64)
	exp := strings.Index("KMGTP", m[2]) + 1
	if m[2] == "" {
		exp = 0
	}
	b := v * math.Pow(1024, float64(exp))
	if b < 1<<20 || b > 1<<60 {
		return 0, inputErr("a limit is between 1M and 1E")
	}
	return int64(b), nil
}

// Request sets a user's limits: share → size ("" or none: no limit).
type Request struct {
	User     string            `json:"user"`
	Limits   map[string]string `json:"limits"`
	Revision string            `json:"revision,omitempty"`
}

// Plan is what a change will run.
type Plan struct {
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	Warnings []string `json:"warnings"`
	Pkr      string   `json:"pkr"`
	Revision string   `json:"revision"`
	steps    []steps.Step
}

// PlanChange plans a user's limits. It changes nothing.
func (m *Manager) PlanChange(ctx context.Context, q Request) (*Plan, error) {
	accs, _, err := m.Store.Accounts()
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(accs, func(a config.Account) bool { return a.Name == q.User }) {
		return nil, inputErr("%s isn't a user Packrat manages", q.User)
	}
	if len(q.Limits) == 0 {
		return nil, inputErr("no limits to set")
	}
	ps, err := m.places(ctx)
	if err != nil {
		return nil, err
	}
	pl := &Plan{Commands: []string{}, Notes: []string{}, Warnings: []string{}}
	names := make([]string, 0, len(q.Limits))
	for n := range q.Limits {
		names = append(names, n)
	}
	slices.Sort(names)
	want := map[string]int64{} // dataset → limit
	by := map[string]string{}  // dataset → the share it was asked for
	var pk []string
	for _, n := range names {
		i := slices.IndexFunc(ps, func(p place) bool { return p.share.Name == n })
		if i < 0 {
			return nil, inputErr("there is no share %q", n)
		}
		p := ps[i]
		if p.why != "" {
			return nil, inputErr("%s: %s", n, p.why)
		}
		b, err := ParseSize(q.Limits[n])
		if err != nil {
			return nil, err
		}
		if w, ok := want[p.dataset]; ok && w != b {
			return nil, inputErr("%s and %s are both on %s, which has one limit per user: give them the same", by[p.dataset], n, p.dataset)
		}
		want[p.dataset], by[p.dataset] = b, n
		sp, err := m.userspace(ctx, p.dataset)
		if err != nil {
			return nil, err
		}
		cur := sp[q.User]
		if cur[1] == b {
			continue
		}
		v := "none"
		if b > 0 {
			v = strconv.FormatInt(b, 10)
			if cur[0] > b {
				pl.Warnings = append(pl.Warnings, fmt.Sprintf("%s's files in %s already take more than %s: they stay, but %s can't add more until some are deleted.", q.User, n, q.Limits[n], q.User))
			}
		}
		cmd := []string{"zfs", "set", "userquota@" + q.User + "=" + v, p.dataset}
		pl.steps = append(pl.steps, steps.Step{Cmd: cmd})
		pl.Commands = append(pl.Commands, strings.Join(cmd, " "))
		lim := strings.TrimSpace(q.Limits[n])
		if b == 0 {
			lim = "none"
		}
		pk = append(pk, "pkr user quota "+q.User+" "+n+" "+strings.ReplaceAll(lim, " ", ""))
		for _, o := range ps {
			if o.dataset == p.dataset && o.share.Name != n {
				pl.Notes = append(pl.Notes, fmt.Sprintf("The limit covers all of %s, which also holds the share %s.", p.dataset, o.share.Name))
			}
		}
	}
	if len(pl.Commands) == 0 {
		return nil, inputErr("nothing to change")
	}
	pl.Notes = append(pl.Notes, "A full limit stops "+q.User+"'s new files over SMB, NFS, WebDAV and Files alike; other people's files don't count.")
	pl.Pkr = strings.Join(pk, "; ")
	sum := sha256.Sum256([]byte(q.User + "\n" + strings.Join(pl.Commands, "\n")))
	pl.Revision = hex.EncodeToString(sum[:8])
	return pl, nil
}

// Apply sets the limits after checking the plan is the one reviewed.
func (m *Manager) Apply(ctx context.Context, q Request) ([]string, error) {
	pl, err := m.PlanChange(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != pl.Revision {
		return nil, fmt.Errorf("the limits changed since you reviewed this plan: %w", ErrStale)
	}
	return steps.Run(context.WithoutCancel(ctx), m.Host, pl.steps)
}
