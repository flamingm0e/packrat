package copies

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/sys"
	"packrat/internal/tz"
)

// Bringing copies back (Phase 20, part 3): what a sender is told of its
// own copies here, and the question a system raises that links under the
// name of one whose copies are here: is it the same NAS, reinstalled? A
// name proves nothing, so an admin here answers it, seeing what this NAS
// knows of both.

// Held are a sender's copies here, as it's told of them.
type Held struct {
	Datasets []HeldDataset `json:"datasets"`
}

// HeldDataset is one dataset's copies.
type HeldDataset struct {
	Name      string     `json:"name"`             // under the sender's own: photos, photos/raw
	Dataset   string     `json:"dataset"`          // here
	Source    string     `json:"source,omitempty"` // there, when a plan of its sends it
	Encrypted bool       `json:"encrypted"`
	Copies    []HeldCopy `json:"copies"` // newest first
}

// HeldCopy is one of them.
type HeldCopy struct {
	Name    string    `json:"name"` // the snapshot (after @)
	Created time.Time `json:"created"`
	Size    int64     `json:"size_bytes"` // what sending it back takes, about
}

// Held lists a sender's copies here.
func (m *Manager) Held(ctx context.Context, name string) (Held, error) {
	h := Held{Datasets: []HeldDataset{}}
	s, err := m.open(name)
	if err != nil {
		return h, err
	}
	if !m.managing() {
		return h, inputErr("%s is in read-only mode, so it can't send copies back now", m.Self())
	}
	if !s.ReadBack {
		return h, inputErr("%s stores this NAS's copies, but was allowed to before it could send them back. On %s, open System › Systems, choose Change… for %s and save", m.Self(), m.Self(), name)
	}
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-r", "-t", "filesystem,volume,snapshot", "-o", "name,creation,referenced,encryption", "-s", "createtxg", s.Dataset)
	if err != nil {
		return h, err
	}
	at := map[string]int{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 4 {
			continue
		}
		ds, snap, _ := strings.Cut(f[0], "@")
		rel, ok := strings.CutPrefix(ds, s.Dataset+"/")
		if !ok || !sys.ReplSnapshot(snap) {
			continue
		}
		i, ok := at[ds]
		if !ok {
			i = len(h.Datasets)
			at[ds] = i
			h.Datasets = append(h.Datasets, HeldDataset{Name: rel, Dataset: ds, Source: sourceOf(s, rel), Encrypted: f[3] != "off" && f[3] != "-"})
		}
		sec, _ := strconv.ParseInt(f[1], 10, 64)
		size, _ := strconv.ParseInt(f[2], 10, 64)
		h.Datasets[i].Copies = append(h.Datasets[i].Copies, HeldCopy{Name: snap, Created: time.Unix(sec, 0).In(tz.Local()), Size: size})
	}
	for i := range h.Datasets {
		slices.Reverse(h.Datasets[i].Copies)
	}
	slices.SortFunc(h.Datasets, func(a, b HeldDataset) int { return strings.Compare(a.Name, b.Name) })
	return h, nil
}

// sourceOf is what a sender's plans call the dataset rel ("": none does).
func sourceOf(s config.CopySender, rel string) string {
	top, inside, _ := strings.Cut(rel, "/")
	for _, p := range s.Plans {
		for _, d := range p.Datasets {
			if d[strings.LastIndexByte(d, '/')+1:] == top {
				if inside != "" {
					return d + "/" + inside
				}
				return d
			}
		}
	}
	return ""
}

// ---- a system that links again under a sender's name --------------------------

// Takeover is what an admin compares before handing copies over.
type Takeover struct {
	From string `json:"from"` // NAME@DATE, the earlier system
	// Refused: an admin already said no to this one.
	Refused bool      `json:"refused"`
	Old     LinkFacts `json:"old"`
	Now     LinkFacts `json:"now"`
	// Readable and Encrypted: the datasets whoever gets them can read, and
	// the ones that need a key too.
	Readable  []string `json:"readable"`
	Encrypted []string `json:"encrypted"`
	// Settings: its settings backup is here, which needs the password on
	// its recovery sheet.
	Settings bool `json:"settings"`
}

// LinkFacts is what this NAS knows of a link.
type LinkFacts struct {
	LinkedAt *time.Time `json:"linked_at,omitempty"`
	LastSeen *time.Time `json:"last_seen,omitempty"`
	Addr     string     `json:"addr,omitempty"`
	// Certificate: the fingerprint of the Packrat that answers there.
	Certificate string `json:"certificate,omitempty"`
}

func factsOf(l config.CopyLink) LinkFacts {
	at := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		t = t.In(tz.Local())
		return &t
	}
	return LinkFacts{LinkedAt: at(l.LinkedAt), LastSeen: at(l.LastSeen), Addr: l.Addr, Certificate: l.Certificate}
}

func linkOf(p config.SystemPeer) config.CopyLink {
	return config.CopyLink{LinkedAt: p.LinkedAt, LastSeen: p.LastUsed, Addr: p.LastAddr}
}

// fromOf names the system that sent the copies, apart from the one that
// has its name now. Without the day (it was linked before Packrat 1.12.1
// noted it), its name and "earlier".
func fromOf(s config.CopySender) string {
	if s.Link.LinkedAt.IsZero() {
		return s.Name + "@earlier"
	}
	return s.Name + "@" + s.Link.LinkedAt.In(tz.Local()).Format("2006-01-02")
}

func base(ds string) string { return ds[strings.LastIndexByte(ds, '/')+1:] }

// asks fills in the question, in a sender's view.
func (m *Manager) asks(ctx context.Context, v *Sender, s config.CopySender, peer config.SystemPeer) {
	now := linkOf(peer)
	now.Certificate = m.cert(ctx, peer.TokenHash, peer.LastAddr)
	t := &Takeover{From: fromOf(s), Refused: s.Refused == peer.TokenHash, Old: factsOf(s.Link), Now: factsOf(now), Readable: []string{}, Encrypted: []string{}}
	t.Settings = v.Settings != nil && v.Settings.Copies > 0
	for _, d := range v.Datasets {
		if d.Encrypted {
			t.Encrypted = append(t.Encrypted, base(d.Name))
		} else {
			t.Readable = append(t.Readable, base(d.Name))
		}
	}
	v.Asks = t
	if v.State = "asks"; t.Refused {
		v.State = "off"
		v.Why = fmt.Sprintf("You refused these copies to the system linked as %s now: it can't read them or add to them. They stay here.", s.Name)
		return
	}
	v.Why = fmt.Sprintf("A system has linked as %s since, and asks for the copies the earlier one left here. It can't read them or add to them until you say it's the same NAS.", s.Name)
}

// children names the datasets in ds.
func (m *Manager) children(ctx context.Context, ds string) ([]string, error) {
	out, err := m.Host.Run(ctx, "zfs", "list", "-Hp", "-r", "-d", "1", "-o", "name,used,encryption", ds)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range strings.Split(string(out), "\n") {
		if n, _, _ := strings.Cut(l, "\t"); strings.HasPrefix(n, ds+"/") && n != sys.CopiesSettings(ds) {
			names = append(names, n)
		}
	}
	return names, nil
}

// planTakeover answers the question: hand_over, or refuse.
func (m *Manager) planTakeover(ctx context.Context, q Request, c config.Copies, old config.CopySender, known bool, peer config.SystemPeer, linked bool, pl *Plan) error {
	switch {
	case !known:
		return inputErr("%s has no copies here", q.Name)
	case !linked:
		return inputErr("no system named %s is linked to this NAS now: link the reinstalled one first", q.Name)
	case peer.TokenHash == old.Peer:
		return inputErr("the %s linked now is the one that sent these copies: there is nothing to hand over", q.Name)
	}
	pl.From = fromOf(old)
	if q.From != "" && q.From != pl.From {
		return inputErr("the copies here are from %s, not %s", pl.From, q.From)
	}
	if q.Action == "refuse" {
		pl.sender, pl.Dataset = old, old.Dataset
		pl.sender.Allowed, pl.sender.Refused = false, peer.TokenHash
		pl.Pkr = "pkr systems refuse-copies " + q.Name
		pl.Notes = append(pl.Notes, fmt.Sprintf("The copies in %s stay here. The system linked as %s now can't read them or add to them. To end its link as well, revoke it in System › Systems.", old.Dataset, q.Name))
		return nil
	}
	q.Pool, q.Limit, q.AlwaysKeep = old.Pool, old.Limit, &old.AlwaysKeep
	if err := m.planAllow(ctx, q, c, old, known, peer, pl); err != nil {
		return err
	}
	pl.Pkr = "pkr systems hand-over " + q.Name + " --from " + pl.From
	v := m.view(ctx, old, config.Systems{Peers: []config.SystemPeer{peer}})
	pl.Notes = []string{fmt.Sprintf("The new %s can read these copies and bring them back, and its plans continue them. The old %s's key stops working for good.", q.Name, q.Name)}
	if v.Asks != nil {
		if s := whoReads(q.Name, v.Asks); s != "" {
			pl.Notes = append(pl.Notes, s)
		}
	}
	return nil
}

func whoReads(name string, t *Takeover) string {
	var s []string
	if len(t.Readable) > 0 {
		s = append(s, fmt.Sprintf("Whoever runs the new %s can then read %s.", name, and(t.Readable)))
	}
	switch n := len(t.Encrypted); {
	case n == 1:
		s = append(s, t.Encrypted[0]+" is encrypted: it also needs that dataset's key, which was never here.")
	case n > 1:
		s = append(s, and(t.Encrypted)+" are encrypted: they also need those datasets' keys, which were never here.")
	}
	if t.Settings {
		s = append(s, "Its settings backup is encrypted: it also needs the password on its recovery sheet, which was never here.")
	}
	return strings.Join(s, " ")
}

func and(l []string) string {
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// ---- what this NAS sees of a link -------------------------------------------

// noteLinks keeps when each allowed sender's link was made, and when and
// where from it was last used (at most hourly).
func (m *Manager) noteLinks(c config.Copies, sy config.Systems) error {
	next := func(s config.CopySender) (config.CopyLink, bool) {
		p, ok := peerOf(sy, s.Name)
		if !ok || !linkOpen(s, sy) {
			return s.Link, false
		}
		l := linkOf(p)
		if l.LinkedAt.Equal(s.Link.LinkedAt) {
			l.Certificate = s.Link.Certificate
		}
		return l, !l.LinkedAt.Equal(s.Link.LinkedAt) || l.Addr != s.Link.Addr || l.LastSeen.Sub(s.Link.LastSeen) > time.Hour
	}
	if !slices.ContainsFunc(c.Senders, func(s config.CopySender) bool { _, ch := next(s); return ch }) {
		return nil
	}
	return m.Store.UpdateCopies(func(c *config.Copies) error {
		for i := range c.Senders {
			c.Senders[i].Link, _ = next(c.Senders[i])
		}
		return nil
	})
}

// cert is the certificate that answers at a linked system's address. Kept
// for that link only: a reinstalled NAS has the same address and another
// certificate, which is what an admin compares.
func (m *Manager) cert(ctx context.Context, peer, addr string) string {
	if m.Cert == nil || addr == "" {
		return ""
	}
	ctx = context.WithoutCancel(ctx)
	return m.certs.Get(peer+" "+addr, m.now(), 5*time.Minute, false, func() string { return m.Cert(ctx, addr) })
}

// noteCert keeps a sender's certificate while its link lasts.
func (m *Manager) noteCert(ctx context.Context, s config.CopySender) {
	f := m.cert(ctx, s.Peer, s.Link.Addr)
	if f == "" || f == s.Link.Certificate {
		return
	}
	m.Store.UpdateCopies(func(c *config.Copies) error { //nolint:errcheck // noted again within the hour
		for i := range c.Senders {
			if x := &c.Senders[i]; x.Name == s.Name && x.Peer == s.Peer {
				x.Link.Certificate = f
			}
		}
		return nil
	})
}
