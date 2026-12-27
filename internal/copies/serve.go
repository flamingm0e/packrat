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
// (sys.CopiesServed), and refuses the rest. ZFS checks again: the account
// has rights on that dataset only.
func Serve(stdin io.Reader, stdout, stderr io.Writer) int {
	u, err := user.Current()
	if err != nil {
		fmt.Fprintln(stderr, "packrat: "+err.Error())
		return 1
	}
	args, err := served(GateDir, u.Username, os.Getenv("SSH_ORIGINAL_COMMAND"))
	if err != nil {
		fmt.Fprintln(stderr, "packrat: "+err.Error())
		return 1
	}
	zfs := ""
	for _, d := range []string{"/usr/sbin", "/sbin", "/usr/local/sbin", "/usr/bin"} {
		if st, err := os.Stat(d + "/zfs"); err == nil && st.Mode()&0o111 != 0 {
			zfs = d + "/zfs"
			break
		}
	}
	if zfs == "" {
		fmt.Fprintln(stderr, "packrat: ZFS isn't installed here")
		return 1
	}
	// a dropped connection ends zfs by closing its input; what arrived is
	// kept (receive -s)
	signal.Ignore(syscall.SIGHUP, syscall.SIGPIPE)
	cmd := exec.Command(zfs, args...)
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

// served checks what a sender's account asked for, and returns zfs's
// arguments.
func served(gate, account, asked string) ([]string, error) {
	if !sys.CopiesAccount(account) {
		return nil, errors.New("this command is only for linked systems' copies")
	}
	b, err := os.ReadFile(filepath.Join(gate, account))
	if err != nil {
		return nil, errors.New("this NAS doesn't store copies for that system now")
	}
	w := strings.Fields(asked)
	if len(w) < 2 || w[0] != "zfs" || !sys.CopiesServed(strings.TrimSpace(string(b)), w[1:]) {
		return nil, errors.New("this key only stores this system's copies and sends them back")
	}
	return w[1:], nil
}
