package main

import (
	stdbytes "bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"

	"packrat/internal/files"
)

// cmdFilesEdit is pkr files edit (owner, 2027-01-02): the file in the
// person's own editor, saved like the editor in Files saves.
func cmdFilesEdit(c *client, args []string) error {
	place, p, err := splitPlace(at(args, 0))
	if err != nil || p == "" || len(args) != 1 {
		return fmt.Errorf("usage: pkr files edit SHARE:PATH")
	}
	resp, err := c.http.Get(c.url("/api/v1/files/view?") + q("place", place, "path", p, "text", "1"))
	if err != nil {
		return fmt.Errorf("cannot reach packratd (is it running?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return apiErr(resp)
	}
	old, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "pkr-edit-")
	if err != nil {
		return err
	}
	// the name is kept, so the editor knows what kind of file it is
	tmp := path.Join(dir, path.Base(p))
	if err := os.WriteFile(tmp, old, 0o600); err != nil {
		os.RemoveAll(dir) //nolint:errcheck
		return err
	}
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	// through the shell, as git does: EDITOR may have options ("code --wait")
	cmd := exec.Command("sh", "-c", editor+` "$1"`, editor, tmp)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	now, rerr := os.ReadFile(tmp)
	if rerr == nil && stdbytes.Equal(old, now) {
		os.RemoveAll(dir) //nolint:errcheck
		if err != nil {
			return fmt.Errorf("%s: %w", editor, err)
		}
		fmt.Println("No changes")
		return nil
	}
	kept := ". Your version is in " + tmp
	switch {
	case err != nil:
		return fmt.Errorf("%s: %w: nothing was saved%s", editor, err, kept)
	case rerr != nil:
		return rerr
	case len(now) > files.ViewTextMax:
		return fmt.Errorf("it's over 2 MiB now, the most that can be edited here: nothing was saved%s", kept)
	}
	req, err := http.NewRequest("POST", c.url("/api/v1/files/upload?")+q("place", place, "path", p, "replace", "1", "keep", "1"), stdbytes.NewReader(now))
	if err != nil {
		return err
	}
	req.Header.Set("X-Packrat", "1")
	req.Header.Set("If-Match", resp.Header.Get("ETag"))
	up, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach packratd: %w%s", err, kept)
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return fmt.Errorf("%w%s", apiErr(up), kept)
	}
	var res files.Resp
	json.NewDecoder(up.Body).Decode(&res) //nolint:errcheck // it's saved
	os.RemoveAll(dir)                     //nolint:errcheck
	fmt.Printf("Saved %s:%s. The version before is in the recycle bin for %d days (%s)\n", place, p, files.RecycleDays, res.Recycle)
	return nil
}
