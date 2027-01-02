package replication

import (
	"context"
	"strings"
	"testing"
	"time"
)

type tokenHost struct{ *zfsModel }

func (r tokenHost) Pipe(c context.Context, from, to []string, p func(string)) error {
	for _, a := range from {
		if a == "-t" { // the token's snapshot isn't on this system
			r.calls = append(r.calls, "RESUME "+to[len(to)-1])
			return context.DeadlineExceeded
		}
	}
	return r.zfsModel.Pipe(c, from, to, p)
}

// A receive another tool left halfway (tank/mail@syncoid_daily) is neither
// resumed nor dropped.
func TestResumeOnlyOurs(t *testing.T) {
	p := photos("ssh")
	st := storeWith(t, p)
	tgt := TargetOf(p, "tank/photos")
	// tgt is someone else's dataset with their own half-finished receive
	z := &zfsModel{here: map[string][]snapAt{"tank/photos": nil}, there: map[string][]snapAt{"rpool/vault01": nil, tgt: {{"theirs", time.Now()}}}, token: "1-e604ea4bf-e0-789c6360808092fcbcc4dc54209d9897ad9f9b9899e3505c99979c9f99129f02e454320000c01c0bb0", clock: time.Now()}
	err := Run(context.Background(), tokenHost{z}, st, nil, nil, "offsite", revision(p), z.clock, func(s string) { t.Log(s) })
	if err == nil {
		t.Error("it went on with a receive that may be another tool's")
	}
	for _, c := range z.calls {
		if strings.HasPrefix(c, "RESUME") || strings.Contains(c, "destroy") || strings.Contains(c, "receive -A") {
			t.Error(c)
		}
	}
}
