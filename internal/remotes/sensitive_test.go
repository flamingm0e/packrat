package remotes

import (
	"fmt"
	"strings"
	"testing"

	"packrat/internal/sys"
)

// What rclone calls sensitive gives access: masked, unless it only names an
// account.
func TestSensitiveOptionsMasked(t *testing.T) {
	m := &Manager{Host: &sys.Fake{Dir: "testdata", Commands: map[string]string{"rclone config providers": "providers-sensitive.json"},
		Written: map[string]string{sys.RcloneConfig: "[st]\ntype = storj\naccess_grant = SECRET1\n\n[s3c]\ntype = s3\naccess_key_id = AKNAME\nsecret_access_key = SECRET2\nsse_customer_key = SECRET3\n\n[bx]\ntype = box\naccess_token = SECRET4\n"}}}
	rs, err := m.List(t.Context())
	if err != nil || len(rs) != 3 {
		t.Fatal(rs, err)
	}
	if s := fmt.Sprintf("%+v", rs); strings.Contains(s, "SECRET") || !strings.Contains(s, "AKNAME") {
		t.Error(s)
	}
}
