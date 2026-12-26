package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a random 160-bit secret in base32.
func NewTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return b32.EncodeToString(b), nil
}

// TOTPURL is the otpauth:// URL authenticator apps import (RFC 6238 defaults).
func TOTPURL(secret, account, host string) string {
	label := url.PathEscape("Packrat (" + host + "):" + account)
	return fmt.Sprintf("otpauth://totp/%s?secret=%s&issuer=Packrat&algorithm=SHA1&digits=6&period=30", label, secret)
}

// TOTPCode computes the 6-digit code for a time (RFC 6238 / RFC 4226).
func TOTPCode(secret string, t time.Time) (string, error) {
	key, err := b32.DecodeString(strings.ToUpper(strings.ReplaceAll(secret, " ", "")))
	if err != nil {
		return "", err
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(t.Unix()/30))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff) % 1_000_000
	return fmt.Sprintf("%06d", code), nil
}

// CheckTOTP accepts the code for now, or one step before/after (clock drift).
func CheckTOTP(secret, code string, now time.Time) bool {
	_, ok := totpStep(secret, code, now)
	return ok
}

// totpStep returns the 30-second step the code belongs to.
func totpStep(secret, code string, now time.Time) (int64, bool) {
	code = strings.TrimSpace(code)
	for _, d := range []time.Duration{0, -30 * time.Second, 30 * time.Second} {
		t := now.Add(d)
		if c, err := TOTPCode(secret, t); err == nil && hmac.Equal([]byte(c), []byte(code)) {
			return t.Unix() / 30, true
		}
	}
	return 0, false
}

// TOTPGuard accepts each user's codes once (RFC 6238 §5.2): a code, or one
// from an earlier step, is refused after a later or equal one was used.
// Kept in memory; the zero value is ready.
type TOTPGuard struct {
	mu   sync.Mutex
	last map[string]int64
}

// Check reports whether code is valid for user now and not used before.
func (g *TOTPGuard) Check(user, secret, code string, now time.Time) bool {
	step, ok := totpStep(secret, code, now)
	if !ok {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.last == nil {
		g.last = map[string]int64{}
	}
	if last, seen := g.last[user]; seen && step <= last {
		return false
	}
	g.last[user] = step
	return true
}
