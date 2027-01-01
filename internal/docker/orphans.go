package docker

// Renaming a service, or taking it out of the compose file, leaves its
// container behind: docker compose up starts the new one beside it and
// removes the old one only with --remove-orphans (#472). That flag takes
// every such container, so a plan uses it only when it can name them, and
// never when one was made from another compose file.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"packrat/internal/config"
)

const removeOrphans = "--remove-orphans"

// services are those a stack's files have, the ones of inactive profiles
// too: Compose keeps their containers.
func (m *Manager) services(ctx context.Context, r config.Stack) ([]string, error) {
	s := Stack{Name: r.Name, Files: r.Files}
	out, err := m.Host.Run(ctx, "docker", s.args("--profile", "*", "config", "--format", "json")...)
	return serviceNames(out, err)
}

func serviceNames(out []byte, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	var cfg composeConfig
	if err := json.Unmarshal(out, &cfg); err != nil {
		return nil, fmt.Errorf("reading the compose config: %w", err)
	}
	names := []string{}
	for n := range cfg.Services {
		names = append(names, n)
	}
	return names, nil
}

// madeFrom: the container was made from one of a stack's files.
func madeFrom(c Container, files []string) bool {
	return slices.ContainsFunc(c.files, func(f string) bool { return slices.Contains(files, f) })
}

// leftovers looks for a stack's containers whose service is gone from its
// compose files, and puts them on the plan: a warning that names them
// (after verb: "Redeploying"), and whether the up of this plan removes
// them. services says what the files have, as they will be.
func (m *Manager) leftovers(ctx context.Context, pl *Plan, r config.Stack, verb string, services func() ([]string, error)) (remove bool) {
	all, err := m.listContainers(ctx, false, false)
	if err != nil || len(all[r.Name]) == 0 {
		return false // without Docker, up says so itself
	}
	have, err := services()
	if err != nil {
		pl.Notes = append(pl.Notes, "Packrat couldn't check for containers of services that are no longer in the compose file: if there are any, they stay.")
		return false
	}
	var gone, runs, foreign []string // as Compose tells them apart
	for _, c := range all[r.Name] {
		switch {
		case c.oneOff && c.State != "exited" && c.State != "dead":
			continue
		case !c.oneOff && (c.Service == "" || slices.Contains(have, c.Service)):
			continue
		case !madeFrom(c, r.Files):
			foreign = append(foreign, c.Name)
		case c.oneOff:
			runs = append(runs, c.Name)
		default:
			gone = append(gone, c.Name)
		}
	}
	slices.Sort(gone)
	switch {
	case len(gone) == 0:
		return false
	case len(foreign) > 0:
		pl.Warnings = append(pl.Warnings, fmt.Sprintf("The compose file no longer has the service of %s, but Packrat leaves it: %s in the same Compose project came from another compose file, and Docker would remove both. Remove what you don't need with docker rm.",
			strings.Join(gone, ", "), strings.Join(foreign, ", ")))
		return false
	}
	w := fmt.Sprintf("%s removes %s: the compose file no longer has %s. Data in volumes and bind mounts stays; what is only inside the container goes.",
		verb, strings.Join(gone, ", "), map[bool]string{true: "its service", false: "their services"}[len(gone) == 1])
	if len(runs) > 0 {
		w += " Ended docker compose run containers go too: " + strings.Join(runs, ", ") + "."
	}
	pl.Warnings = append(pl.Warnings, w)
	pl.leftovers = append(gone, runs...)
	return true
}

// taken is a stack's containers by what docker compose does with them.
type taken struct {
	own     []string // of its services, profiles included
	rest    []string // of a renamed service, or made by docker compose run
	runs    []string // those of rest that Compose leaves while they run
	foreign []string // in its project, from another compose file
}

// takeDown sorts a stack's containers for docker compose down. Plain down
// leaves those of a renamed service, of an inactive profile, and of docker
// compose run (#473).
func (m *Manager) takeDown(ctx context.Context, s *Stack) (*taken, error) {
	t := &taken{own: []string{}}
	if len(s.Containers) == 0 {
		return t, nil
	}
	have, err := m.services(ctx, config.Stack{Name: s.Name, Files: s.Files})
	if err != nil {
		return nil, inputErr("%s's compose file can't be read with all its profiles, so Docker can't take its containers down: fix it first (%s)", s.Name, strings.TrimSpace(err.Error()))
	}
	for _, c := range s.Containers {
		known := c.Service == "" || slices.Contains(have, c.Service)
		switch {
		case !c.oneOff && known:
			t.own = append(t.own, c.Name)
		case len(c.files) > 0 && !madeFrom(c, s.Files):
			t.foreign = append(t.foreign, c.Name)
		default:
			t.rest = append(t.rest, c.Name)
			if c.oneOff && !known && c.State != "exited" && c.State != "dead" {
				t.runs = append(t.runs, c.Name)
			}
		}
	}
	return t, nil
}

// down is the command. --remove-orphans would take the foreign ones too:
// with one of those, rest stays.
func (t *taken) down() []string {
	down := []string{"--profile", "*", "down"}
	if len(t.foreign) == 0 {
		down = append(down, removeOrphans)
	}
	return down
}

// TakeDown is the command that takes a stack down, or with stop only stops
// it, for destroying the pool it uses, and the containers that stops (#474).
// The others keep running: see Mounting.
func (m *Manager) TakeDown(ctx context.Context, s Stack, stop bool) (cmd, stops []string, err error) {
	t, err := m.takeDown(ctx, &s)
	if err != nil {
		return nil, nil, errors.New(strings.TrimPrefix(err.Error(), ErrInput.Error()+": "))
	}
	docker := func(rest []string) []string { return append([]string{"docker"}, s.args(rest...)...) }
	if stop {
		return docker([]string{"--profile", "*", "stop"}), t.own, nil
	}
	stops = t.own
	if len(t.foreign) == 0 {
		for _, n := range t.rest {
			if !slices.Contains(t.runs, n) {
				stops = append(stops, n)
			}
		}
	}
	return docker(t.down()), stops, nil
}

// Mounting names the containers that run with a folder or volume mounted
// that is on, whoever made them.
func (m *Manager) Mounting(ctx context.Context, on func(string) bool) ([]string, error) {
	all, err := m.inspectAll(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, c := range all {
		if slices.Contains([]string{"exited", "dead", "created"}, c.State.Status) {
			continue
		}
		for _, mt := range c.Mounts {
			if on(mt.Source) {
				names = append(names, strings.TrimPrefix(c.Name, "/"))
				break
			}
		}
	}
	slices.Sort(names)
	return names, nil
}
