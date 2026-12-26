package sys

import (
	"context"
	"strings"
)

// ZFS under Secure Boot (#136). With Secure Boot on, the kernel is in
// lockdown and loads only modules signed by a key it trusts. DKMS signs
// the ZFS module it builds with its own key (ZFSKey), which has to be
// enrolled as a Machine Owner Key once: mokutil queues it, and someone at
// the console confirms it in MOK Manager at the next boot. Until then
// every touch of /dev/zfs makes the kernel try again and log "Loading of
// module with unavailable key is rejected".
const (
	ZFSKey      = "/var/lib/dkms/mok.pub"
	MOKHashFile = "/run/packrat/mok.hash" // the one-time password's hash, root only, emptied after
)

// ZFS key states.
const (
	ZFSKeyOK         = ""           // ZFS is loaded, or nothing here says Secure Boot blocks it
	ZFSKeyUnenrolled = "unenrolled" // lockdown is on and DKMS's key isn't trusted
	ZFSKeyPending    = "pending"    // the key is queued: restart and confirm it at the console
)

// ZFSSecureBoot says whether Secure Boot keeps the ZFS module from loading.
func ZFSSecureBoot(r Runner) string {
	if _, err := r.ModTime("/sys/module/zfs"); err == nil {
		return ZFSKeyOK // loaded
	}
	ld, err := r.ReadFile("/sys/kernel/security/lockdown")
	if err != nil || strings.Contains(string(ld), "[none]") {
		return ZFSKeyOK // no lockdown: the kernel loads the module when asked
	}
	if _, err := r.ModTime(ZFSKey); err != nil {
		return ZFSKeyOK // not DKMS's own key (kmod packages): Packrat can't tell
	}
	out, _ := r.Run(context.Background(), "mokutil", "--test-key", ZFSKey)
	s := string(out)
	switch {
	case strings.Contains(s, "already enrolled"):
		return ZFSKeyOK
	case strings.Contains(s, "enrollment request"):
		return ZFSKeyPending
	case strings.Contains(s, "not enrolled"):
		return ZFSKeyUnenrolled
	}
	return ZFSKeyOK
}

// ZFSBlockedReason is what the inventory and the builder say while the
// module can't load ("" = it can, or Packrat can't tell).
func ZFSBlockedReason(state string) string {
	switch state {
	case ZFSKeyUnenrolled:
		return "Secure Boot keeps the ZFS module from loading: the kernel doesn't trust the key DKMS signed it with. Enroll the key from System › Storage tools (then restart and confirm it at the console), or turn Secure Boot off in the firmware setup."
	case ZFSKeyPending:
		return "Secure Boot keeps the ZFS module from loading until its key is confirmed: restart, and at the console choose Enroll MOK, then type the one-time password."
	}
	return ""
}

// secureBootRead: is DKMS's key enrolled (or queued)?
func secureBootRead(name string, args []string) bool {
	return name == "mokutil" && len(args) == 2 && args[0] == "--test-key" && args[1] == ZFSKey
}

// secureBootWrite: queue DKMS's key for enrollment with a one-time
// password, as its hash (mokutil --generate-hash reads the password on
// stdin, never from the command line).
func secureBootWrite(name string, args []string) bool {
	if name != "mokutil" {
		return false
	}
	return (len(args) == 1 && args[0] == "--generate-hash") ||
		(len(args) == 4 && args[0] == "--import" && args[1] == ZFSKey && args[2] == "--hash-file" && args[3] == MOKHashFile)
}

// SecureBootLockdown: the kernel is in lockdown (Secure Boot), so it loads
// only modules signed by a key it trusts (#138: a freshly built DKMS
// module isn't, until its key is enrolled).
func SecureBootLockdown(r Runner) bool {
	ld, err := r.ReadFile("/sys/kernel/security/lockdown")
	return err == nil && strings.Contains(string(ld), "[") && !strings.Contains(string(ld), "[none]")
}
