package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"packrat/internal/sys"
)

// Enrolling DKMS's signing key under Secure Boot (#136). Packrat queues
// the key with a one-time password; the owner restarts and confirms it at
// the console in MOK Manager (Secure Boot's own screen: no software can
// do that part). After that the kernel loads the ZFS module.

// KeyPlan is what enrolling the key will do.
type KeyPlan struct {
	State    string   `json:"state"`    // unenrolled, pending
	Commands []string `json:"commands"` // what Packrat runs
	Console  []string `json:"console"`  // what to do at the next boot
	Notes    []string `json:"notes"`
	Pkr      string   `json:"pkr"`
	Revision string   `json:"revision"`
}

// KeyRequest enrolls the key: the one-time password (typed again at the
// console), never stored or logged.
type KeyRequest struct {
	Password string `json:"password"`
	Revision string `json:"revision"`
}

// KeyResult is what Apply did.
type KeyResult struct {
	OK      bool     `json:"ok"`
	Log     []string `json:"log"`
	Console []string `json:"console"`
}

var consoleSteps = []string{
	"Restart the NAS, with a keyboard and screen attached (or its remote console).",
	"A blue MOK Manager screen appears before the system starts: press a key within 10 seconds.",
	"Choose Enroll MOK, then Continue, then Yes.",
	"Type the one-time password you set here (the keyboard is US layout), then choose Reboot.",
	"After that boot the kernel loads ZFS, and Packrat shows the pools again.",
}

// PlanZFSKey works out enrolling the key. Allowed in read-only mode.
func (m *Manager) PlanZFSKey(ctx context.Context) (*KeyPlan, error) {
	state := sys.ZFSSecureBoot(m.Host)
	switch state {
	case sys.ZFSKeyOK:
		return nil, inputErr("nothing to enroll: Secure Boot doesn't keep ZFS from loading here")
	case sys.ZFSKeyPending:
		return nil, inputErr("the key is already queued: restart and confirm it at the console (Enroll MOK)")
	}
	pl := &KeyPlan{State: state, Console: consoleSteps,
		Commands: []string{
			"mokutil --generate-hash   (the one-time password on its input, never on a command line)",
			"~ " + sys.MOKHashFile + "   (its hash, root only; emptied right after)",
			"mokutil --import " + sys.ZFSKey + " --hash-file " + sys.MOKHashFile,
		},
		Notes: []string{"This queues DKMS's signing key (" + sys.ZFSKey + "): the key the ZFS module was signed with when DKMS built it. Secure Boot only lets it in once someone confirms it at the console at the next boot, with the one-time password."},
		Pkr:   "pkr system tools enroll-key",
	}
	h := sha256.Sum256([]byte(state + "\n" + strings.Join(pl.Commands, "\n")))
	pl.Revision = hex.EncodeToString(h[:8])
	return pl, nil
}

// ApplyZFSKey queues the key. Managing mode is checked by the caller and
// again by the host.
func (m *Manager) ApplyZFSKey(ctx context.Context, q KeyRequest) (*KeyResult, error) {
	// one enrollment at a time, from the state check to emptying the hash
	// file: a second request waits, then finds the key already queued (#141)
	m.keyMu.Lock()
	defer m.keyMu.Unlock()
	pl, err := m.PlanZFSKey(ctx)
	if err != nil {
		return nil, err
	}
	if q.Revision == "" || q.Revision != pl.Revision {
		return nil, ErrStale
	}
	if err := keyPassword(q.Password); err != nil {
		return nil, err
	}
	in, ok1 := m.Host.(sys.InputRunner)
	w, ok2 := m.Host.(sys.Writer)
	if !ok1 || !ok2 {
		return nil, errors.New("this host can't enroll keys")
	}
	res := &KeyResult{Log: []string{}, Console: consoleSteps}
	out, err := in.RunInput(ctx, []byte(q.Password+"\n"+q.Password+"\n"), "mokutil", "--generate-hash")
	res.Log = append(res.Log, "$ mokutil --generate-hash")
	if err != nil {
		return res, fmt.Errorf("mokutil --generate-hash: %w", err)
	}
	hash := ""
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "$6$") {
			hash = strings.TrimSpace(l)
		}
	}
	if hash == "" {
		return res, errors.New("mokutil --generate-hash printed no password hash")
	}
	defer w.WriteFile(sys.MOKHashFile, nil) // the hash doesn't stay behind
	if err := w.WriteFile(sys.MOKHashFile, []byte(hash+"\n")); err != nil {
		return res, err
	}
	res.Log = append(res.Log, "~ "+sys.MOKHashFile, "$ mokutil --import "+sys.ZFSKey+" --hash-file "+sys.MOKHashFile)
	if _, err := m.Host.Run(ctx, "mokutil", "--import", sys.ZFSKey, "--hash-file", sys.MOKHashFile); err != nil {
		var ee *sys.ExitError
		if errors.As(err, &ee) && ee.Stderr != "" {
			return res, fmt.Errorf("mokutil --import: %s", strings.TrimSpace(ee.Stderr))
		}
		return res, fmt.Errorf("mokutil --import: %w", err)
	}
	res.OK = true
	return res, nil
}

// keyPassword: MOK Manager reads it with a US keyboard, before any
// keyboard layout is loaded: plain ASCII, 8 to 64 characters.
func keyPassword(p string) error {
	if len(p) < 8 || len(p) > 64 {
		return inputErr("the one-time password needs 8 to 64 characters")
	}
	for _, c := range p {
		if c < 0x21 || c > 0x7e {
			return inputErr("use letters, digits and plain punctuation only (no spaces or accents): MOK Manager reads a US keyboard")
		}
	}
	return nil
}
