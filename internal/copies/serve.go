package copies

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"

	"packrat/internal/sys"
)

// Serve is packratd -receive-copies: what sshd runs for a sender's
// account, as that account (not root), whatever its key asked for. It runs
// the asked zfs command when it's one a sender needs, on its own dataset
// (sys.CopiesServed), or rclone on its own settings repository, and refuses
// the rest. ZFS checks again: the account has rights on that dataset only.
func Serve(stdin io.Reader, stdout, stderr io.Writer) int {
	u, err := user.Current()
	if err != nil {
		fmt.Fprintln(stderr, "packrat: "+err.Error())
		return 1
	}
	tool, args, err := served(GateDir, u.Username, os.Getenv("SSH_ORIGINAL_COMMAND"))
	if err != nil {
		fmt.Fprintln(stderr, "packrat: "+err.Error())
		return 1
	}
	bin := ""
	for _, d := range []string{"/usr/sbin", "/sbin", "/usr/local/sbin", "/usr/bin"} {
		if st, err := os.Stat(d + "/" + tool); err == nil && st.Mode()&0o111 != 0 {
			bin = d + "/" + tool
			break
		}
	}
	if bin == "" {
		fmt.Fprintln(stderr, "packrat: "+map[string]string{"zfs": "ZFS", "rclone": "rclone"}[tool]+" isn't installed here")
		return 1
	}
	// a dropped connection ends zfs by closing its input; what arrived is
	// kept (receive -s)
	signal.Ignore(syscall.SIGHUP, syscall.SIGPIPE)
	cmd := exec.Command(bin, args...)
	cmd.Dir = "/"
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	err = cmd.Run()
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee) && ee.ExitCode() > 0:
		return ee.ExitCode()
	case err != nil:
		fmt.Fprintln(stderr, "packrat: "+err.Error())
		return 1
	}
	return 0
}

// served checks what a sender's account asked for, and returns the tool to
// run and its arguments.
func served(gate, account, asked string) (string, []string, error) {
	if !sys.CopiesAccount(account) {
		return "", nil, errors.New("this command is only for linked systems' copies")
	}
	b, err := os.ReadFile(filepath.Join(gate, account))
	if err != nil {
		return "", nil, errors.New("this NAS doesn't store copies for that system now")
	}
	// the gate: its dataset, then its settings repository's folder, if it
	// may keep one
	ds, settings, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	w := strings.Fields(asked)
	switch {
	case sys.CopiesServedRestic(w):
		if settings == "" {
			return "", nil, errors.New("this NAS doesn't store that system's settings backup: its admin has to save the permission again, in System > Systems")
		}
		// append-only: what's there can't be changed or removed over this.
		// No config or cache: the account has no home.
		return "rclone", []string{"serve", "restic", "--stdio", "--append-only", "--config", "", "--cache-dir", "/nonexistent", settings}, nil
	case len(w) > 1 && w[0] == "zfs" && sys.CopiesServed(ds, w[1:]):
		return "zfs", w[1:], nil
	}
	return "", nil, errors.New("this key only stores this system's copies and sends them back")
}
