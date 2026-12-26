package sys

import "testing"

func TestBtrfsDiskShapes(t *testing.T) {
	p := "/dev/disk/by-id/wwn-0x5000dec0de000051-part1"
	for _, c := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"device", "add", p, "/mnt/vault"}, true},
		{[]string{"device", "add", "-f", p, "/mnt/vault"}, false},
		{[]string{"device", "add", p, "/"}, false},
		{[]string{"device", "add", p, "/home"}, false},
		{[]string{"filesystem", "resize", "2:max", "/mnt/vault"}, true},
		{[]string{"filesystem", "resize", "-10g", "/mnt/vault"}, false},
	} {
		if got := btrfsWrite(c.args); got != c.ok {
			t.Errorf("btrfs %v: %v, want %v", c.args, got, c.ok)
		}
	}
	for _, c := range []struct {
		cmd []string
		ok  bool
	}{
		{[]string{"btrfs", "balance", "start", "--full-balance", "/mnt/vault"}, true},
		{[]string{"btrfs", "balance", "start", "-dconvert=raid1", "-mconvert=raid1", "/mnt/vault"}, true},
		{[]string{"btrfs", "balance", "start", "-dconvert=raid5", "-mconvert=raid1", "/mnt/vault"}, false},
		{[]string{"btrfs", "replace", "start", "-B", "2", p, "/mnt/vault"}, true},
		{[]string{"btrfs", "replace", "start", "-B", "-r", "2", p, "/mnt/vault"}, true},
		{[]string{"btrfs", "replace", "start", "-B", "/dev/sdc1", p, "/mnt/vault"}, false},
		{[]string{"btrfs", "device", "remove", "2", "/mnt/vault"}, true},
		{[]string{"btrfs", "device", "remove", "missing", "/mnt/vault"}, true},
		{[]string{"btrfs", "device", "remove", "2", "/"}, false},
	} {
		if got := BtrfsJobCommand(c.cmd); got != c.ok {
			t.Errorf("%v: %v, want %v", c.cmd, got, c.ok)
		}
	}
}

func TestBtrfsImportMount(t *testing.T) {
	u := "/dev/disk/by-uuid/0b41b9f9-cd2e-4236-afa6-9d90b88f24b4"
	for _, c := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"-t", "btrfs", u, "/mnt/fast"}, true},
		{[]string{"-o", "ro,rescue=nologreplay", "-t", "btrfs", u, "/mnt/fast"}, true},
		{[]string{"-o", "ro", "-t", "btrfs", u, "/mnt/fast"}, false}, // replays the log (#120)
		{[]string{"-t", "ext4", u, "/mnt/fast"}, true},
		{[]string{"-t", "xfs", u, "/mnt/fast"}, true},
		{[]string{"-o", "ro,noload", "-t", "ext4", u, "/mnt/fast"}, true},
		{[]string{"-o", "ro,norecovery", "-t", "xfs", u, "/mnt/fast"}, true},
		{[]string{"-o", "ro", "-t", "ext4", u, "/mnt/fast"}, false},
		{[]string{"-o", "ro,noload", "-t", "xfs", u, "/mnt/fast"}, false},
		{[]string{"-t", "vfat", u, "/mnt/fast"}, false},
		{[]string{"-t", "ext4", u, "/etc"}, false},
		{[]string{"-t", "ext4", "/dev/md127", "/mnt/fast"}, false},
	} {
		if got := AllowedWrite("mount", c.args) == nil; got != c.ok {
			t.Errorf("mount %v: %v, want %v", c.args, got, c.ok)
		}
	}
}
