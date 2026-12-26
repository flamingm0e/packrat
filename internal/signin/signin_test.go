package signin

import (
	"strings"
	"testing"

	"packrat/internal/config"
)

func TestParseKey(t *testing.T) {
	k, err := ParseKey("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIENpGcoFIVHsx7s5Li7jMpH1zDo/k8LSvRfrBTj/0i44 robin@laptop\n")
	if err != nil || k.Type != "ssh-ed25519" || k.Comment != "robin@laptop" || k.Fingerprint != "SHA256:MU+BLC/hgnWL5UBPHy/9QsXgSEGx8tCg3nem3liO6IY" {
		t.Fatalf("%+v %v", k, err)
	}
	for _, bad := range []string{
		"", "AAAA", "-----BEGIN OPENSSH PRIVATE KEY-----",
		`command="sh" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIENpGcoFIVHsx7s5Li7jMpH1zDo/k8LSvRfrBTj/0i44`,
		"ssh-ed25519 not-base64!",
		"ssh-rsa AAAAC3NzaC1lZDI1NTE5AAAAIENpGcoFIVHsx7s5Li7jMpH1zDo/k8LSvRfrBTj/0i44", // type mismatch
		"ssh-dss AAAAB3NzaC1kc3M=",
	} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
	// a 1024-bit RSA key is refused for its size
	small := "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAAAgQDh8tndiZJWKV1hSpTQhxGeBwv319wFJpR0jcVHgIQ5L9FvzxCgDnQhpEuU0M+Xfrtmsj/7Avu84HZSrahccSA4VsHHJhWF7E4PHJE0UaC//TQ7RtbufPPOswR9x6DC2PDQXsIBAyNGp4COxB/1cFHvrK/+r91h/nFT6JbYRLVb7Q=="
	if _, err := ParseKey(small); err == nil || !strings.Contains(err.Error(), "bits") {
		t.Errorf("small RSA: %v", err)
	}
}

func TestLinesAndAccess(t *testing.T) {
	shares := []config.Share{
		{Name: "family", Path: "/tank/family", Rsync: true, Access: map[string]string{"@family": "rw", "kids": "r"}},
		{Name: "media", Path: "/mnt/media", Access: map[string]string{"everyone": "r"}},
		{Name: "old", Path: "/srv/old", Rsync: true}, // adopted as written: folder permissions decide
	}
	a := config.Account{Name: "kids", Groups: []string{"family"}, Rsync: true, Keys: []config.SSHKey{
		{Name: "a", Key: "ssh-ed25519 AAAA", Use: "rsync", Share: "family"},
		{Name: "b", Key: "ssh-ed25519 BBBB", Use: "rsync", Share: "media"},
		{Name: "c", Key: "ssh-ed25519 CCCC", Use: "rsync", Share: "old", ReadOnly: true},
		{Name: "d", Key: "ssh-ed25519 DDDD", Use: "sftp"},
	}}
	l := Lines(a, shares)
	// in family through the group: read-write, though kids alone may only read
	if l[0].Text != `restrict,command="/usr/bin/python3 -I /usr/bin/rrsync /tank/family" ssh-ed25519 AAAA a` {
		t.Errorf("family: %q", l[0].Text)
	}
	if l[1].Text != "" || !strings.Contains(l[1].Why, "rsync is off for the share") {
		t.Errorf("media: %+v", l[1])
	}
	if l[2].Text != `restrict,command="/usr/bin/python3 -I /usr/bin/rrsync -ro /srv/old" ssh-ed25519 CCCC c` {
		t.Errorf("old: %q", l[2].Text)
	}
	if l[3].Text != "" || !strings.Contains(l[3].Why, "SFTP is off") {
		t.Errorf("sftp off: %+v", l[3])
	}
	conf := ConfText([]config.Account{a, {Name: "sam"}, {Name: "robin", SFTP: true}})
	if !strings.Contains(conf, "Match User kids,robin\n") {
		t.Errorf("conf:\n%s", conf)
	}
	if c := ConfText(nil); strings.Contains(c, "Match") {
		t.Errorf("empty conf:\n%s", c)
	}
}

// A share folder with spaces is quoted for the shell sshd runs the key
// command with (#57).
func TestRsyncPathWithSpaces(t *testing.T) {
	a := config.Account{Name: "sam", Rsync: true, Keys: []config.SSHKey{{Use: "rsync", Share: "my", Key: "ssh-ed25519 AAAA", Name: "a"}}}
	sh := []config.Share{{Name: "my", Path: "/srv/my share", Rsync: true, Access: map[string]string{"sam": "rw"}}}
	l := Lines(a, sh)
	if len(l) != 1 || l[0].Text != `restrict,command="/usr/bin/python3 -I /usr/bin/rrsync '/srv/my share'" ssh-ed25519 AAAA a` {
		t.Errorf("lines = %+v", l)
	}
	sh[0].Path = `/srv/my"share`
	if l := Lines(a, sh); l[0].Text != "" || l[0].Why == "" {
		t.Errorf("a quote in the path: %+v", l)
	}
}
