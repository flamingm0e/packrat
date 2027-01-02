package main

// pkr files: the file browser (#114) from a terminal. pkr on the NAS acts
// as an admin, so every share is open to it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"packrat/internal/api"
	"packrat/internal/files"
	"packrat/internal/restic"
)

type fileFlags struct {
	snapshot *string
	replace  *replaceFlag
	all      *bool // files ls: hidden files too
	backups  *bool // files versions: look in the share's restic backups (Phase 13)
}

// splitPlace turns "share:path" into its parts ("share" alone is its top).
// "remote:NAME:path" is the rclone remote NAME (the API's id for it, #122),
// which a share with the same name can't hide (#153); "remote:NAME:" is the
// remote's top. "pool/NAME:path" and "disk/NAME:path" are a pool or a disk
// (admins, 2026-12-20). Anything else is a share, or a remote no share is
// named after, as before.
func splitPlace(s string) (string, string, error) {
	if rest, ok := strings.CutPrefix(s, "remote:"); ok {
		if name, p, ok := strings.Cut(rest, ":"); ok && name != "" {
			return "remote:" + name, strings.Trim(p, "/"), nil
		}
	}
	place, p, _ := strings.Cut(s, ":")
	if place == "" {
		return "", "", fmt.Errorf("give SHARE:PATH, like family:Finance/budget.ods (a pool: pool/NAME:PATH; a disk: disk/NAME:PATH)")
	}
	return place, strings.Trim(p, "/"), nil
}

func q(kv ...string) string {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			v.Add(kv[i], kv[i+1])
		}
	}
	return v.Encode()
}

func cmdFiles(c *client, out *printer, sub string, args []string, ff fileFlags, to string, po poolFlags, mf maintFlags) error {
	switch sub {
	case "", "places":
		var v api.FilesPlaces
		body, err := c.get("/api/v1/files/places", &v)
		if err != nil || out.raw(body) {
			return err
		}
		yes := map[bool]string{true: "yes", false: "-"}
		rows := [][]string{{"PLACE", "KIND", "ON", "FOLDER", "SNAPSHOTS"}}
		for _, p := range v.Shares {
			rows = append(rows, []string{p.Name, "share", dash(p.Pool), p.Root, yes[p.Snapshots]})
		}
		// admins: the mounted pools and disks, opened as root (2026-12-20)
		for _, p := range append(v.Pools, v.Disks...) {
			on := p.Engine
			if p.Kind == files.KindDisk {
				on = p.Pool + " · " + p.Engine
			}
			if p.MountReadOnly {
				on += " · read-only"
			}
			rows = append(rows, []string{p.ID, p.Kind, on, p.Root, yes[p.Snapshots]})
		}
		out.table(rows)
		return nil
	case "ls":
		place, p, err := splitPlace(at(args, 0))
		if err != nil {
			return err
		}
		hidden := ""
		if *ff.all {
			hidden = "1"
		}
		var v api.FilesList
		body, err := c.get("/api/v1/files/list?"+q("place", place, "path", p, "snapshot", *ff.snapshot, "hidden", hidden), &v)
		if err != nil || out.raw(body) {
			return err
		}
		rows := [][]string{{"MODE", "OWNER", "SIZE", "MODIFIED", "NAME"}}
		for _, e := range v.Entries {
			size, name := bytes(e.Size), e.Name
			if e.Dir {
				size, name = count(e.Items, "item"), name+"/"
			}
			rows = append(rows, []string{e.Mode, e.Owner, size, e.MTime.Local().Format("2 Jan 2006 15:04"), name})
		}
		out.table(rows)
		if v.Hidden > 0 {
			fmt.Printf("\n%s hidden: --all shows them\n", count(v.Hidden, "item"))
		}
		return nil
	case "snapshots":
		place, p, err := splitPlace(at(args, 0))
		if err != nil {
			return err
		}
		var v struct {
			Snapshots []files.Snapshot  `json:"snapshots"`
			Backups   []api.FilesBackup `json:"backups"`
		}
		body, err := c.get("/api/v1/files/snapshots?"+q("place", place, "path", p), &v)
		if err != nil || out.raw(body) {
			return err
		}
		rows := [][]string{{"SNAPSHOT", "TAKEN", "FROM"}}
		for _, s := range v.Snapshots {
			rows = append(rows, []string{s.ID, s.Taken.Local().Format("2 Jan 2006 15:04"), "snapshot"})
		}
		// admins: the restic backups of the share (Phase 13)
		for _, b := range v.Backups {
			rows = append(rows, []string{b.ID, b.Taken.Local().Format("2 Jan 2006 15:04"), "backup · " + b.Plan + " in " + b.Repository})
		}
		out.table(rows)
		return nil
	case "versions":
		place, p, err := splitPlace(at(args, 0))
		if err != nil {
			return err
		}
		var v struct {
			Versions []files.Version `json:"versions"`
		}
		backups := ""
		if *ff.backups {
			backups = "1"
		}
		body, err := c.get("/api/v1/files/versions?"+q("place", place, "path", p, "backups", backups), &v)
		if err != nil || out.raw(body) {
			return err
		}
		rows := [][]string{{"SNAPSHOT", "TAKEN", "THIS FILE THEN"}}
		for _, s := range v.Versions {
			st := map[string]string{"same": "same as now", "changed": "different (" + bytes(s.Size) + ")", "missing": "not there yet"}[s.State]
			rows = append(rows, []string{s.Snapshot, s.Taken.Local().Format("2 Jan 2006 15:04"), st})
		}
		out.table(rows)
		return nil
	case "get":
		place, p, err := splitPlace(at(args, 0))
		if err != nil {
			return err
		}
		dst := at(args, 1)
		if dst == "" {
			dst = path.Base(p)
		}
		resp, err := c.http.Get(c.url("/api/v1/files/download?" + q("place", place, "path", p, "snapshot", *ff.snapshot)))
		if err != nil {
			return fmt.Errorf("cannot reach packratd (is it running?): %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return apiErr(resp)
		}
		if dst == "-" {
			_, err := io.Copy(os.Stdout, resp.Body)
			return err
		}
		if strings.HasSuffix(resp.Header.Get("Content-Type"), "zip") && !strings.HasSuffix(dst, ".zip") {
			dst += ".zip" // a folder comes as a zip
		}
		if _, err := os.Lstat(dst); err == nil {
			return fmt.Errorf("%s exists: give another name", dst)
		}
		// into a temporary file, named dst only once the whole download
		// arrived and was written (#268): a cut-off one leaves nothing
		tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".part-*")
		if err != nil {
			return err
		}
		n, err := io.Copy(tmp, resp.Body)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil && resp.ContentLength >= 0 && n != resp.ContentLength {
			err = fmt.Errorf("the download stopped after %s of %s", bytes(n), bytes(resp.ContentLength))
		}
		if err == nil {
			err = os.Chmod(tmp.Name(), 0o644)
		}
		if err == nil {
			// a link fails if dst appeared meanwhile; where links don't
			// work (FAT), a rename (dst was checked above)
			if lerr := os.Link(tmp.Name(), dst); lerr != nil {
				if errors.Is(lerr, fs.ErrExist) {
					err = fmt.Errorf("%s exists: give another name", dst)
				} else {
					err = os.Rename(tmp.Name(), dst)
				}
			}
		}
		os.Remove(tmp.Name()) //nolint:errcheck
		if err != nil {
			return fmt.Errorf("nothing saved: %w", err)
		}
		fmt.Printf("Saved %s (%s)\n", dst, bytes(n))
		return nil
	case "put":
		src := at(args, 0)
		place, p, err := splitPlace(at(args, 1))
		if err != nil || src == "" {
			return fmt.Errorf("usage: pkr files put LOCAL-FILE SHARE:PATH [--replace]")
		}
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		if p == "" || strings.HasSuffix(at(args, 1), "/") {
			p = strings.Trim(p+"/"+path.Base(src), "/")
		}
		rep := ""
		if ff.replace.on() {
			rep = "1"
		}
		req, _ := http.NewRequest("POST", c.url("/api/v1/files/upload?")+q("place", place, "path", p, "replace", rep), f)
		req.Header.Set("X-Packrat", "1")
		resp, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("cannot reach packratd (is it running?): %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return apiErr(resp)
		}
		fmt.Printf("Uploaded %s to %s:%s\n", src, place, p)
		return nil
	case "edit":
		return cmdFilesEdit(c, args)
	case "cp":
		return cmdFilesCopy(c, out, args, string(*ff.replace), po, mf)
	case "mkdir", "mv", "rm", "restore":
		if sub == "mv" {
			if q, other, err := moveRequest(args, func(p string) bool { return isPlace(c, p) }, func(place, p string) bool {
				var l api.FilesList
				_, err := c.get("/api/v1/files/list?"+q("place", place, "path", p), &l)
				return err == nil
			}); err != nil {
				return err
			} else if other {
				return runCopy(c, out, q, string(*ff.replace), po, mf)
			} else if *po.dryRun {
				return errors.New("files mv in the same place has no --dry-run: it renames at once")
			}
		}
		place, p, err := splitPlace(at(args, 0))
		if err != nil {
			return err
		}
		var res files.Resp
		switch sub {
		case "mkdir":
			err = c.post("/api/v1/files/mkdir", api.FilesChange{Place: place, Path: p}, &res)
		case "mv":
			err = c.post("/api/v1/files/rename", api.FilesChange{Place: place, Path: p, To: newPath(place, at(args, 1))}, &res)
		case "rm":
			paths := []string{p}
			for _, a := range args[1:] {
				if _, ap, e := splitPlace(place + ":" + strings.TrimPrefix(a, place+":")); e == nil {
					paths = append(paths, ap)
				}
			}
			err = c.post("/api/v1/files/trash", api.FilesChange{Place: place, Paths: paths}, &res)
		case "restore":
			if *ff.snapshot == "" {
				return fmt.Errorf("which snapshot? --snapshot ID (see pkr files snapshots %s)", place)
			}
			dir := strings.Trim(to, "/")
			if to == "" {
				dir = path.Dir(p)
				if dir == "." {
					dir = ""
				}
			}
			if strings.HasPrefix(*ff.snapshot, "restic:") {
				// from a backup: a review, then a job (Phase 13)
				fc := api.FilesChange{Place: place, Snapshot: *ff.snapshot, Paths: []string{p}, To: dir, Replace: ff.replace.on()}
				return reviewRestore(out, po, mf, c,
					func(pl *restic.RestorePlan) error {
						var v struct {
							Plan *restic.RestorePlan `json:"plan"`
						}
						v.Plan = pl
						fc.Plan = true
						return c.post("/api/v1/files/restore", fc, &v)
					},
					func(rev string, res any) error {
						fc.Plan, fc.Revision = false, rev
						return c.post("/api/v1/files/restore", fc, res)
					})
			}
			err = c.post("/api/v1/files/restore", api.FilesChange{Place: place, Snapshot: *ff.snapshot, Paths: []string{p}, To: dir, Replace: ff.replace.on()}, &res)
		}
		if err != nil {
			return err
		}
		if out.json {
			b, _ := json.MarshalIndent(res, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		// a remote place has no recycle bin: packratd says where files went,
		// and an empty answer means they're deleted for good (#257)
		rm := fmt.Sprintf("Moved %s to %s's recycle bin (kept %d days)", count(res.Done, "item"), place, files.RecycleDays)
		if res.Recycle == "" {
			rm = fmt.Sprintf("Deleted %s from %s for good (a remote has no recycle bin)", count(res.Done, "item"), place)
		}
		fmt.Println(map[string]string{
			"mkdir":   "Created " + place + ":" + p,
			"mv":      "Moved " + place + ":" + p + " to " + newPath(place, at(args, 1)),
			"rm":      rm,
			"restore": fmt.Sprintf("Restored %s from %s", count(res.Done, "file"), *ff.snapshot),
		}[sub])
		return nil
	}
	return fmt.Errorf("usage: pkr files [ls|snapshots|versions|get|put|edit|cp|mkdir|mv|rm|restore] … (pkr help)")
}

// isPlace reports whether Files has a place of this name: what's before a
// colon may also be part of a file's name.
func isPlace(c *client, name string) bool {
	var v api.FilesPlaces
	if _, err := c.get("/api/v1/files/places", &v); err != nil {
		return true // the move itself says what's wrong
	}
	for _, p := range slices.Concat(v.Shares, v.Pools, v.Disks) {
		if name == p.Name && p.Kind == "share" || name == p.ID {
			return true
		}
	}
	return false
}

// newPath is the new path of a rename in place, with or without the
// place's name in front.
func newPath(place, s string) string {
	return strings.Trim(strings.TrimPrefix(s, place+":"), "/")
}

func apiErr(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var e api.Error
	if json.Unmarshal(data, &e) == nil && e.Message != "" {
		return fmt.Errorf("%s", e.Message)
	}
	return fmt.Errorf("packratd: %s", resp.Status)
}
