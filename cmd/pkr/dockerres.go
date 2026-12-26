package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"packrat/internal/docker"
)

// pkr docker images|volumes|networks and removals (Phase 10).

func uses(us []docker.Use) string {
	if len(us) == 0 {
		return "unused"
	}
	var parts []string
	for _, u := range us {
		p := u.Container
		if u.Stack != "" {
			p = u.Stack
			if u.Service != "" { // else its compose file names it, with no container
				p += " · " + u.Service
			}
		}
		if u.State != "running" {
			p += " (" + u.State + ")"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, ", ")
}

func cmdDockerList(c *client, out *printer, what string) error {
	var r docker.Resources
	body, err := c.get("/api/v1/docker/resources", &r)
	if err != nil || out.raw(body) {
		return err
	}
	if !r.Running {
		return fmt.Errorf("Docker isn't running")
	}
	switch what {
	case "images":
		rows := [][]string{{"IMAGE", "ID", "SIZE", "CREATED", "USED BY"}}
		for _, im := range r.Images {
			name := strings.Join(im.Tags, ", ")
			if name == "" {
				name = "<untagged>"
			}
			rows = append(rows, []string{name, strings.TrimPrefix(im.ID, "sha256:")[:12], bytes(im.Size), ago(im.Created), uses(im.Used)})
		}
		out.table(rows)
		fmt.Printf("\n%s in images, %s unused · build cache %s\n", bytes(r.Space.Images), bytes(r.Space.ImagesUnused), bytes(r.Space.BuildCache))
	case "volumes":
		rows := [][]string{{"VOLUME", "SIZE", "WHERE", "USED BY"}}
		for _, v := range r.Volumes {
			rows = append(rows, []string{v.Name, bytes(v.Size), v.Where, uses(v.Used)})
		}
		out.table(rows)
		fmt.Printf("\n%s in volumes, %s unused\n", bytes(r.Space.Volumes), bytes(r.Space.VolumesUnused))
	case "networks":
		rows := [][]string{{"NETWORK", "DRIVER", "SUBNET", "USED BY"}}
		var clash []string
		for _, n := range r.Networks {
			u := uses(n.Used)
			if n.Builtin {
				u = "Docker's own"
			}
			rows = append(rows, []string{n.Name, n.Driver, n.Subnet, u})
			if n.Clash != "" {
				clash = append(clash, n.Name+": "+n.Clash)
			}
		}
		out.table(rows)
		for _, s := range clash {
			fmt.Println("\nWarning: " + s)
		}
	}
	return nil
}

// cmdDockerRemove: image rm|prune, volume rm, network rm|prune, builder prune.
func cmdDockerRemove(c *client, out *printer, args []string, f poolFlags, all bool) error {
	kind, op, arg := at(args, 1), at(args, 2), at(args, 3)
	var q docker.ResourceRequest
	switch kind + " " + op {
	case "image rm":
		q = docker.ResourceRequest{Action: "image-rm", ID: arg}
	case "image prune":
		q = docker.ResourceRequest{Action: map[bool]string{true: "images-unused", false: "images-untagged"}[all]}
	case "volume rm":
		q = docker.ResourceRequest{Action: "volume-rm", Name: arg, Confirm: *f.confirm}
	case "network rm":
		q = docker.ResourceRequest{Action: "network-rm", ID: arg}
	case "network prune":
		q = docker.ResourceRequest{Action: "networks-unused"}
	case "builder prune":
		q = docker.ResourceRequest{Action: "build-cache"}
	default:
		return fmt.Errorf("usage: pkr docker image rm ID | image prune [--all] | volume rm NAME | network rm NAME | network prune | builder prune")
	}
	if (op == "rm") && arg == "" {
		return fmt.Errorf("usage: pkr docker %s rm <%s>", kind, map[string]string{"image": "id", "volume": "name", "network": "name"}[kind])
	}
	var pl docker.ResourcePlan
	if err := c.post("/api/v1/docker/resources/plan", q, &pl); err != nil {
		return err
	}
	if out.json && *f.dryRun {
		b, _ := json.MarshalIndent(pl, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.json && !*f.yes {
		return fmt.Errorf("with --json, add --dry-run to see the plan or --yes to apply it")
	}
	if !out.json {
		fmt.Println("What Packrat will run:")
		for _, cmd := range pl.Commands {
			fmt.Println("  " + cmd)
		}
		fmt.Println("\nGoes: " + pl.Lost)
		for _, n := range pl.Notes {
			fmt.Println("Note: " + n)
		}
		if *f.dryRun {
			fmt.Println("\n(dry run: nothing was changed)")
			return nil
		}
		switch {
		case q.Action == "volume-rm" && q.Confirm == "":
			fmt.Printf("\nType %s to remove it: ", q.Name)
			q.Confirm = strings.TrimSpace(readLine())
		case !*f.yes:
			fmt.Print("\nRemove it? [y/N] ")
			if a := strings.ToLower(strings.TrimSpace(readLine())); a != "y" && a != "yes" {
				return errNotConfirmed
			}
		}
	}
	q.Revision = pl.Revision
	var res struct{ Log []string }
	if err := c.post("/api/v1/docker/resources/apply", q, &res); err != nil {
		return err
	}
	if !out.json {
		fmt.Println("\nDone.")
	} else {
		json.NewEncoder(os.Stdout).Encode(res) //nolint:errcheck
	}
	return nil
}
