package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"packrat/internal/config"
	"packrat/internal/registry"
)

// Checks for newer images (Phase 17 part 1, owner 2026-12-25; design
// canvas/docker-updates): each managed stack's containers' tags are looked
// up in their registries once a day, without downloading anything. It finds
// a newer build of the same tag, never another tag.

// KV keeps the last check (the job database's key-value table).
type KV interface {
	Value(k string) (string, error)
	SetValue(k, v string) error
}

const updatesKey = "docker.updates"

// Updates is the check for newer images, on the Docker page.
type Updates struct {
	Daily   bool       `json:"daily"`
	Window  string     `json:"window,omitempty"`  // when automatic updates run
	Checked *time.Time `json:"checked,omitempty"` // the last check of every stack
	// Stacks have a newer image; Unchecked have one that can't be told.
	Stacks    int `json:"stacks"`
	Unchecked int `json:"unchecked"`
}

// kept is what's remembered between checks.
type kept struct {
	Checked time.Time            `json:"checked"`
	Tried   time.Time            `json:"tried"` // also when no registry answered
	Images  map[string]*answer   `json:"images"`
	Wait    map[string]time.Time `json:"wait,omitempty"` // registries that asked for fewer requests
	Told    map[string]string    `json:"told,omitempty"` // stack and image: the digest a message was sent about
}

// answer is what a registry said about one image name.
type answer struct {
	Digest string `json:"digest,omitempty"`
	Error  string `json:"error,omitempty"`
	// Here: the image IDs in use at the time. Only those are known to be
	// older when the digest differs: one pulled since may be newer.
	Here []string `json:"here,omitempty"`
}

// used is the image a managed stack's container runs.
type used struct {
	stack, container string // the container's 12-character ID
	name             string // as the compose file has it
	id               string
	digests          []string
	built            bool
}

func (m *Manager) kept() *kept {
	k := &kept{}
	if m.KV != nil {
		if s, err := m.KV.Value(updatesKey); err == nil && s != "" {
			if json.Unmarshal([]byte(s), k) != nil {
				k = &kept{}
			}
		}
	}
	if k.Images == nil {
		k.Images = map[string]*answer{}
	}
	if k.Wait == nil {
		k.Wait = map[string]time.Time{}
	}
	if k.Told == nil {
		k.Told = map[string]string{}
	}
	return k
}

func (m *Manager) keep(k *kept) error {
	b, err := json.Marshal(k)
	if err != nil {
		return err
	}
	return m.KV.SetValue(updatesKey, string(b))
}

// inUse reads which image each managed stack's container was made from.
func (m *Manager) inUse(ctx context.Context) ([]used, error) {
	rec, err := m.Store.Stacks()
	if err != nil || len(rec.Stacks) == 0 {
		return nil, err
	}
	out, err := m.Host.Run(ctx, "docker", "ps", "-a", "--no-trunc", "--format", "json")
	if err != nil {
		return nil, err
	}
	stackOf := map[string]string{}
	ids := []string{"container", "inspect"}
	for _, l := range strings.Split(string(out), "\n") {
		var c struct{ ID, Labels string }
		if json.Unmarshal([]byte(l), &c) != nil || c.ID == "" {
			continue
		}
		p := labels(c.Labels)["com.docker.compose.project"]
		for _, r := range rec.Stacks {
			if r.Name == p {
				stackOf[c.ID] = p
				ids = append(ids, c.ID)
			}
		}
	}
	if len(stackOf) == 0 {
		return nil, nil
	}
	// one that's gone since makes inspect fail, and it still prints the rest
	out, err = m.Host.Run(ctx, "docker", ids...)
	var cs []struct {
		ID     string `json:"Id"`
		Image  string `json:"Image"`
		Config struct {
			Image string `json:"Image"`
		} `json:"Config"`
	}
	if json.Unmarshal(out, &cs) != nil {
		return nil, cmp.Or(err, errors.New("reading the containers"))
	}
	imgs := []string{"image", "inspect"}
	var us []used
	for _, c := range cs {
		if stackOf[c.ID] == "" {
			continue
		}
		us = append(us, used{stack: stackOf[c.ID], container: c.ID[:min(12, len(c.ID))], name: c.Config.Image, id: c.Image})
		if !slices.Contains(imgs, c.Image) {
			imgs = append(imgs, c.Image)
		}
	}
	if len(us) == 0 {
		return nil, nil
	}
	out, err = m.Host.Run(ctx, "docker", imgs...)
	var is []struct {
		ID          string   `json:"Id"`
		RepoDigests []string `json:"RepoDigests"`
		RepoTags    []string `json:"RepoTags"`
		// where Docker got it (newer engines; Pull also after a push)
		Identity struct {
			Pull, Build []json.RawMessage
		} `json:"Identity"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if json.Unmarshal(out, &is) != nil {
		return nil, cmp.Or(err, errors.New("reading the images"))
	}
	for i := range us {
		u := &us[i]
		// with Docker's containerd store the ID is the digest itself, and
		// an image whose tag moved on may be gone from the list
		u.digests = []string{u.id}
		for _, im := range is {
			if im.ID != u.id {
				continue
			}
			for _, d := range im.RepoDigests {
				if _, d, ok := strings.Cut(d, "@"); ok {
					u.digests = append(u.digests, d)
				}
			}
			// Docker's own word for it first. An engine that doesn't say:
			// Compose labels what it builds, and an image never pulled or
			// pushed has no digest. One that lost its tag too may have been
			// pulled: the containerd store forgets the digest with the tag.
			switch {
			case len(im.Identity.Pull) > 0:
			case len(im.Identity.Build) > 0:
				u.built = true
			default:
				u.built = im.Config.Labels["com.docker.compose.project"] == u.stack || len(im.RepoDigests) == 0 && len(im.RepoTags) > 0
			}
		}
	}
	return us, nil
}

// state says how u compares with what its registry answered.
func (k *kept) state(u used) (state, note string) {
	switch {
	case registry.Pinned(u.name):
		return "pinned", ""
	case u.built:
		return "built", ""
	}
	a := k.Images[u.name]
	switch {
	case a == nil:
		return "", ""
	case a.Digest != "" && slices.Contains(u.digests, a.Digest):
		if a.Error != "" {
			return "unchecked", a.Error
		}
		return "current", ""
	case a.Digest != "" && slices.Contains(a.Here, u.id):
		return "newer", ""
	case a.Error != "":
		return "unchecked", a.Error
	}
	return "", "" // changed here since the check
}

// markUpdates adds what the last check found to the managed stacks.
func (m *Manager) markUpdates(ctx context.Context, ov *Overview) {
	if m.KV == nil {
		return
	}
	rec, err := m.Store.Stacks()
	if err != nil {
		return
	}
	k := m.kept()
	ov.Updates = &Updates{Daily: !rec.NoUpdateCheck}
	if m.WindowText != nil {
		ov.Updates.Window = m.WindowText()
	}
	if !k.Checked.IsZero() {
		ov.Updates.Checked = &k.Checked
	}
	by, err := m.imagesBy(ctx)
	if err != nil {
		slog.Warn("docker: which images the stacks run", "err", err)
		return
	}
	pasts := m.pasts()
	for i := range ov.Stacks {
		s := &ov.Stacks[i]
		if !s.Managed {
			continue
		}
		s.Updated = m.lastUpdate(s, pasts[s.Name])
		s.AutoUpdate = slices.ContainsFunc(rec.Stacks, func(r config.Stack) bool { return r.Name == s.Name && r.AutoUpdate })
		k.mark(s, by)
		switch s.Update {
		case "newer":
			ov.Updates.Stacks++
		case "unchecked":
			ov.Updates.Unchecked++
		}
	}
}

// markStack does the same for one managed stack.
func (m *Manager) markStack(ctx context.Context, s *Stack) {
	if m.KV == nil {
		return
	}
	if by, err := m.imagesBy(ctx); err == nil {
		m.kept().mark(s, by)
	}
}

// imagesBy is inUse by container ID.
func (m *Manager) imagesBy(ctx context.Context) (map[string]used, error) {
	us, err := m.inUse(ctx)
	by := map[string]used{}
	for _, u := range us {
		by[u.container] = u
	}
	return by, err
}

func (k *kept) mark(s *Stack, by map[string]used) {
	n := map[string]int{}
	for j := range s.Containers {
		c := &s.Containers[j]
		u, ok := by[c.ID]
		if !ok {
			continue
		}
		c.Update, c.UpdateNote = k.state(u)
		c.Image = cmp.Or(u.name, c.Image) // docker ps gives an ID once the tag has moved on
		n[c.Update]++
	}
	switch all := len(s.Containers); {
	case all == 0:
	case n["newer"] > 0:
		s.Update = "newer"
	case n["unchecked"] > 0:
		s.Update = "unchecked"
	case n["built"] == all:
		s.Update = "built"
	case n["pinned"] == all:
		s.Update = "pinned"
	case n["current"] > 0 && n[""] == 0:
		s.Update = "current"
	}
}

// CheckUpdates asks the registries about every managed stack's images now.
// Allowed in read-only mode: it changes nothing but what Packrat remembers.
func (m *Manager) CheckUpdates(ctx context.Context) error {
	return m.check(context.WithoutCancel(ctx), checkFor{})
}

// checkNew looks up only what isn't known yet, after a stack was started,
// updated or adopted. Not when the daily check is off: then the registries
// are asked only by hand.
func (m *Manager) checkNew(ctx context.Context) {
	if m.KV == nil {
		return
	}
	if rec, err := m.Store.Stacks(); err != nil || rec.NoUpdateCheck {
		return
	}
	if err := m.check(ctx, checkFor{onlyNew: true}); err != nil {
		slog.Warn("docker: checking for newer images", "err", err)
	}
}

// checkAuto checks at the start of the maintenance window: every stack, or
// with the daily check off only those that update by themselves. The message
// about newer images leaves those out: they get one of their own.
func (m *Manager) checkAuto(ctx context.Context, names []string) error {
	rec, err := m.Store.Stacks()
	if err != nil {
		return err
	}
	c := checkFor{tell: true, quiet: names}
	if rec.NoUpdateCheck {
		c = checkFor{only: names}
	}
	at := m.now()
	if err := m.check(ctx, c); err != nil {
		return err
	}
	k := m.kept()
	for _, a := range k.Images {
		if a.Error == "" {
			return nil
		}
	}
	if len(k.Images) > 0 && k.Checked.Before(at) {
		return errors.New("no registry answered")
	}
	return nil
}

// checkFor says what a check looks up, and whom it tells.
type checkFor struct {
	onlyNew bool     // images not known yet
	only    []string // these stacks' images (nil: all)
	tell    bool     // one message about what's new since the last
	quiet   []string // stacks it doesn't mention
}

// check looks up the images in use, each name once.
func (m *Manager) check(ctx context.Context, c checkFor) error {
	onlyNew := c.onlyNew
	if m.KV == nil {
		return errors.New("checks for newer images aren't set up")
	}
	m.checkMu.Lock()
	defer m.checkMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	us, err := m.inUse(ctx)
	if err != nil {
		return fmt.Errorf("reading the stacks' images: %w", err)
	}
	k := m.kept()
	now := m.now()
	here := map[string][]string{} // image name: the IDs in use
	for _, u := range us {
		st, _ := k.state(u)
		if u.name == "" || st == "pinned" || st == "built" || onlyNew && st != "" || c.only != nil && !slices.Contains(c.only, u.stack) {
			continue
		}
		if !slices.Contains(here[u.name], u.id) {
			here[u.name] = append(here[u.name], u.id)
		}
	}
	found := m.lookUp(ctx, k, here, now)
	answered := len(found) == 0
	for name, a := range found {
		if a.Error == "" {
			answered = true
		} else if old := k.Images[name]; old != nil && old.Digest != "" {
			// a newer image found before is still newer
			a.Digest, a.Here = old.Digest, old.Here
		}
		if onlyNew && a.Error == "" {
			// other stacks' containers may use the name too
			for _, u := range us {
				if u.name == name && !slices.Contains(a.Here, u.id) {
					a.Here = append(a.Here, u.id)
				}
			}
		}
		k.Images[name] = a
	}
	if !onlyNew && c.only == nil {
		k.Tried = now
		if answered {
			k.Checked = now
		}
		for name := range k.Images { // forget what no stack runs any more
			if !slices.ContainsFunc(us, func(u used) bool { return u.name == name }) {
				delete(k.Images, name)
			}
		}
		m.tell(ctx, k, us, c)
		m.forgetGone()
	}
	return m.keep(k)
}

// lookUp asks the registries, a few at a time. One that says it had too
// many requests is left alone until the next day.
func (m *Manager) lookUp(ctx context.Context, k *kept, here map[string][]string, now time.Time) map[string]*answer {
	ask := m.lookup
	if ask == nil {
		ask = m.registries(ctx).Digest
	}
	out := map[string]*answer{}
	var wg sync.WaitGroup
	var mu sync.Mutex
	sem := make(chan struct{}, 3)
	for name, ids := range here {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			a := &answer{Here: ids}
			ref, err := registry.Parse(name)
			if err == nil {
				mu.Lock()
				wait := k.Wait[ref.Host]
				mu.Unlock()
				if now.Before(wait) {
					err = registry.ErrLimited
				} else if a.Digest, err = ask(ctx, ref); errors.Is(err, registry.ErrLimited) {
					mu.Lock()
					k.Wait[ref.Host] = now.Add(23 * time.Hour)
					mu.Unlock()
				}
				if errors.Is(err, registry.ErrLimited) {
					err = fmt.Errorf("%s asked for fewer requests: Packrat tries again tomorrow", ref.Host)
				}
			}
			if err != nil {
				a.Digest, a.Error = "", err.Error()
			}
			mu.Lock()
			out[name] = a
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// tell sends one message about the newer images no message was sent about.
// A check by hand (no c.tell) counts as told: whoever ran it sees them.
func (m *Manager) tell(ctx context.Context, k *kept, us []used, c checkFor) {
	told, fresh := map[string]string{}, map[string][]string{}
	for _, u := range us {
		key, d := u.stack+"\n"+u.name, ""
		if a := k.Images[u.name]; a != nil {
			d = a.Digest
		}
		if st, _ := k.state(u); st != "newer" {
			if d != "" && k.Told[key] == d {
				told[key] = d // updated to it: going back is no news either
			}
			continue
		}
		told[key] = d
		if k.Told[key] != d && !slices.Contains(c.quiet, u.stack) && !slices.Contains(fresh[u.stack], u.name) {
			fresh[u.stack] = append(fresh[u.stack], u.name)
		}
	}
	if c.tell && len(fresh) > 0 && m.Notify != nil {
		title := fmt.Sprintf("%d stacks have newer images", len(fresh))
		var lines []string
		for _, s := range slices.Sorted(maps.Keys(fresh)) {
			n := fresh[s]
			sort.Strings(n)
			lines = append(lines, s+": "+strings.Join(n, ", "))
			if len(fresh) == 1 {
				title = s + " has newer images"
				if len(n) == 1 {
					title = s + " has a newer image"
				}
			}
		}
		if err := m.Notify(ctx, title, strings.Join(lines, " · ")); err != nil {
			slog.Warn("docker: the message about newer images", "err", err)
			return // said next time
		}
	}
	k.Told = told
}

// registries is a client with the logins and exceptions Docker has.
func (m *Manager) registries(ctx context.Context) *registry.Client {
	c := &registry.Client{}
	if b, err := m.Host.ReadFile("/root/.docker/config.json"); err == nil {
		c.Logins = registry.ParseLogins(b)
	}
	if out, err := m.Host.Run(ctx, "docker", "info", "--format", "{{json .}}"); err == nil {
		var info struct {
			RegistryConfig struct {
				IndexConfigs map[string]struct{ Secure bool }
			}
		}
		if json.Unmarshal(out, &info) == nil {
			c.Insecure = func(host string) bool {
				x, ok := info.RegistryConfig.IndexConfigs[host]
				return ok && !x.Secure
			}
		}
	}
	return c
}

// SetDaily turns the daily check on or off. It's Packrat's own setting,
// allowed in read-only mode.
func (m *Manager) SetDaily(on bool) error { return m.Store.SetUpdateCheck(on) }

// due: a day after the last check, an hour after one no registry answered.
func (m *Manager) due() bool {
	rec, err := m.Store.Stacks()
	if err != nil || rec.NoUpdateCheck || len(rec.Stacks) == 0 {
		return false
	}
	k := m.kept()
	now := m.now()
	return !now.Before(k.Checked.Add(24*time.Hour)) && !now.Before(k.Tried.Add(time.Hour))
}

// RunUpdateChecks checks once a day, from a few minutes after the start.
func (m *Manager) RunUpdateChecks(ctx context.Context) {
	wait := 2*time.Minute + time.Duration(rand.Int64N(int64(8*time.Minute)))
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if m.due() {
			if err := m.check(ctx, checkFor{tell: true}); err != nil && ctx.Err() == nil {
				slog.Warn("docker: checking for newer images", "err", err)
			}
		}
		wait = 10 * time.Minute
	}
}
