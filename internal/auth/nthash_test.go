package auth

import (
	"encoding/hex"
	"testing"
)

func TestMD4Vectors(t *testing.T) { // RFC 1320, appendix A.5
	for in, want := range map[string]string{
		"":                           "31d6cfe0d16ae931b73c59d7e0c089c0",
		"a":                          "bde52cb31de33e46245e05fbdbd6fb24",
		"abc":                        "a448017aaf21d8525fc10ae87aa6729d",
		"message digest":             "d9130a8164549fe818874806e1c7014b",
		"abcdefghijklmnopqrstuvwxyz": "d79e1c308aa5bbcdeea8ed63df412da9",
		"12345678901234567890123456789012345678901234567890123456789012345678901234567890": "e33b4ddc9c38f2199c3e7b164fcc0536",
	} {
		sum := md4([]byte(in))
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("md4(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestNTHash(t *testing.T) {
	// well-known: NT hash of "password"
	if got := NTHash("password"); got != "8846F7EAEE8FB117AD06BDD830B7586C" {
		t.Errorf("NTHash = %s", got)
	}
	if !CheckNTHash("8846f7eaee8fb117ad06bdd830b7586c", "password") || CheckNTHash("8846F7EAEE8FB117AD06BDD830B7586C", "Password") || CheckNTHash("", "") || CheckNTHash("XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX", "") {
		t.Error("CheckNTHash")
	}
	out := []byte("robin:1001:XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX:8846F7EAEE8FB117AD06BDD830B7586C:[U          ]:LCT-6752A1B0:\nalex:1002:XXXX:1234:[DU         ]:LCT-0:\n")
	if ParsePdbeditW(out, "robin") != "8846F7EAEE8FB117AD06BDD830B7586C" || ParsePdbeditW(out, "alex") != "" || ParsePdbeditW(out, "nobody") != "" {
		t.Error("ParsePdbeditW")
	}
}
