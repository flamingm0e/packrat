package auth

// Share users sign in to the web UI with their SMB password (owner,
// 2026-12-06: Files). Their Linux password is locked; Samba keeps the NT
// hash, MD4 of the password in UTF-16LE. The standard library has no MD4,
// so it is written out here (RFC 1320); it is used for nothing else.

import (
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"math/bits"
	"strings"
	"unicode/utf16"
)

// md4 returns the MD4 digest of b (RFC 1320).
func md4(b []byte) [16]byte {
	a0, b0, c0, d0 := uint32(0x67452301), uint32(0xefcdab89), uint32(0x98badcfe), uint32(0x10325476)
	n := len(b)
	msg := append(append([]byte{}, b...), 0x80)
	for len(msg)%64 != 56 {
		msg = append(msg, 0)
	}
	msg = binary.LittleEndian.AppendUint64(msg, uint64(n)*8)
	var x [16]uint32
	for off := 0; off < len(msg); off += 64 {
		for i := range x {
			x[i] = binary.LittleEndian.Uint32(msg[off+4*i:])
		}
		a, bb, c, d := a0, b0, c0, d0
		f := func(x, y, z uint32) uint32 { return x&y | ^x&z }
		g := func(x, y, z uint32) uint32 { return x&y | x&z | y&z }
		h := func(x, y, z uint32) uint32 { return x ^ y ^ z }
		for _, i := range []int{0, 4, 8, 12} {
			a = bits.RotateLeft32(a+f(bb, c, d)+x[i], 3)
			d = bits.RotateLeft32(d+f(a, bb, c)+x[i+1], 7)
			c = bits.RotateLeft32(c+f(d, a, bb)+x[i+2], 11)
			bb = bits.RotateLeft32(bb+f(c, d, a)+x[i+3], 19)
		}
		for _, i := range []int{0, 1, 2, 3} {
			a = bits.RotateLeft32(a+g(bb, c, d)+x[i]+0x5a827999, 3)
			d = bits.RotateLeft32(d+g(a, bb, c)+x[i+4]+0x5a827999, 5)
			c = bits.RotateLeft32(c+g(d, a, bb)+x[i+8]+0x5a827999, 9)
			bb = bits.RotateLeft32(bb+g(c, d, a)+x[i+12]+0x5a827999, 13)
		}
		for _, i := range []int{0, 2, 1, 3} {
			a = bits.RotateLeft32(a+h(bb, c, d)+x[i]+0x6ed9eba1, 3)
			d = bits.RotateLeft32(d+h(a, bb, c)+x[i+8]+0x6ed9eba1, 9)
			c = bits.RotateLeft32(c+h(d, a, bb)+x[i+4]+0x6ed9eba1, 11)
			bb = bits.RotateLeft32(bb+h(c, d, a)+x[i+12]+0x6ed9eba1, 15)
		}
		a0, b0, c0, d0 = a0+a, b0+bb, c0+c, d0+d
	}
	var out [16]byte
	binary.LittleEndian.PutUint32(out[0:], a0)
	binary.LittleEndian.PutUint32(out[4:], b0)
	binary.LittleEndian.PutUint32(out[8:], c0)
	binary.LittleEndian.PutUint32(out[12:], d0)
	return out
}

// NTHash is Samba's hash of a password (hex, uppercase as pdbedit prints).
func NTHash(password string) string {
	u := utf16.Encode([]rune(password))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	sum := md4(b)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// CheckNTHash compares a password with a stored NT hash in constant time.
// An empty or malformed hash (no Samba password) never matches.
func CheckNTHash(stored, password string) bool {
	if len(stored) != 32 || strings.Trim(stored, "X") == "" {
		NTHash(password) // the same work either way
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.ToUpper(stored)), []byte(NTHash(password))) == 1
}

// ParsePdbeditW reads the NT hash from `pdbedit -L -w USER`
// (name:uid:LMHASH:NTHASH:[flags]:LCT-…:). Disabled accounts ([D…])
// give "".
func ParsePdbeditW(out []byte, user string) string {
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(strings.TrimSpace(l), ":")
		if len(f) >= 5 && f[0] == user {
			if strings.Contains(strings.Trim(f[4], "[]"), "D") {
				return ""
			}
			return f[3]
		}
	}
	return ""
}
