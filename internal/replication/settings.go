package replication

import (
	"cmp"
	"context"
	"net/url"
	"strings"
	"sync"

	"packrat/internal/config"
	"packrat/internal/copies"
	"packrat/internal/restic"
	"packrat/internal/sys"
	"packrat/internal/systems"
)

// SettingsLinks does for the settings backup (package restic, Phase 21)
// what replication does for its own plans: it asks the linked systems, and
// uses the same SSH key, account and host keys.
type SettingsLinks struct {
	*Manager
	// Self is this NAS's name, for links made before they kept it.
	Self func() string
}

var _ restic.Linked = SettingsLinks{}

func (s SettingsLinks) of(l systems.Link) restic.SettingsLink {
	v := restic.SettingsLink{Name: l.Name, Color: l.Color, Access: l.Access, How: l.How, Fingerprint: l.Fingerprint, As: l.As}
	if u, err := url.Parse(l.URL); err == nil {
		v.Address = u.Host
	}
	if v.As == "" && s.Self != nil {
		v.As = s.Self()
	}
	return v
}

// answer adds what the linked system said.
func (s SettingsLinks) answer(v *restic.SettingsLink, i linkedInfo) {
	in := i.in
	v.Free, v.Limit = in.Free, in.Limit
	v.Reached = config.SettingsSystem{Name: v.Name, User: in.Account, Host: i.host, Port: in.Port}
	if in.Settings != nil {
		v.On, v.Time = in.Settings.On, in.Settings.Time
	}
	switch {
	case i.err != nil:
		v.Reason = message(i.err)
	case !in.Allowed:
		v.Reason = cmp.Or(in.Reason, "It doesn't store copies for this NAS.")
	case in.Settings == nil:
		v.Reason = v.Name + " needs Packrat " + copies.SettingsVersion + " or newer to store settings backups: update it first."
	case !in.Settings.Allowed:
		v.Reason = in.Settings.Reason
	case !sys.CopiesAccount(in.Account) || !sys.SyncHost(i.host):
		v.Reason = v.Name + " can't be reached by SSH at " + i.host + ": link it again by its name or IPv4 address."
	default:
		v.OK = true
	}
}

// SettingsLinks: see restic.Linked.
func (s SettingsLinks) SettingsLinks(ctx context.Context, ask bool) []restic.SettingsLink {
	ls := s.links()
	out := make([]restic.SettingsLink, len(ls))
	var wg sync.WaitGroup
	for k, l := range ls {
		if out[k] = s.of(l); !ask {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.answer(&out[k], s.info(ctx, l.Name, true))
		}()
	}
	wg.Wait()
	return out
}

// SettingsLink: see restic.Linked.
func (s SettingsLinks) SettingsLink(ctx context.Context, system string) (restic.SettingsLink, error) {
	for _, l := range s.links() {
		if l.Name == system {
			v := s.of(l)
			i := s.info(ctx, system, true)
			s.answer(&v, i)
			if v.OK {
				if err := scan(ctx, s.Host, system, i); err != nil {
					v.OK, v.Reason = false, message(err)
				}
			}
			return v, nil
		}
	}
	return restic.SettingsLink{}, inputErr("%s isn't linked: link it in System › Systems first", system)
}

// SetUpCommands: see restic.Linked. Asked just now, by SettingsLink.
func (s SettingsLinks) SetUpCommands(ctx context.Context, system string) []string {
	return s.setUpCommands(system, s.info(ctx, system, false))
}

// SetUp: see restic.Linked.
func (s SettingsLinks) SetUp(ctx context.Context, system string, log func(string)) error {
	i := s.info(ctx, system, false)
	if i.err != nil {
		return inputErr("%s", strings.TrimSuffix(message(i.err), "."))
	}
	defer s.infos.Forget(system) // it may have the key now
	return setUp(ctx, s.Host, s.Linked, system, i, log)
}

// TellSettings: see restic.Linked.
func (s SettingsLinks) TellSettings(ctx context.Context, system string, on bool, at string) error {
	return s.Linked.CopySettings(ctx, system, on, at)
}
