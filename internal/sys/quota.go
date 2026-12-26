package sys

import (
	"slices"
	"strconv"
	"strings"
)

// User quotas on ZFS (Phase 10, owner 2026-12-12, UsersQuotas.dc.html):
// a limit per user on a share's dataset, and what each user's files take.

// quotaWrite: zfs set userquota@<account>=<bytes>|none <dataset>.
func quotaWrite(name string, args []string) bool {
	if name != "zfs" || len(args) != 3 || args[0] != "set" || !DatasetName(args[2]) || strings.Contains(args[2], "@") {
		return false
	}
	kv, ok := strings.CutPrefix(args[1], "userquota@")
	if !ok {
		return false
	}
	user, v, ok := strings.Cut(kv, "=")
	if !ok || !AccountName(user) {
		return false
	}
	if v == "none" {
		return true
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == v
}

// quotaRead: zfs userspace -Hp -o name,used,quota <dataset>.
func quotaRead(name string, args []string) bool {
	return name == "zfs" && len(args) == 5 && slices.Equal(args[:4], []string{"userspace", "-Hp", "-o", "name,used,quota"}) &&
		DatasetName(args[4]) && !strings.Contains(args[4], "@")
}
