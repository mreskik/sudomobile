package auth

import (
	"regexp"
	"strings"
	"testing"
)

func TestGenerateSessionTokenFormat(t *testing.T) {
	t.Setenv("TENANT_CODE", "")
	re := regexp.MustCompile(`^sudo-[0-9a-f]{64}$`)
	a, err := generateSessionToken()
	b, _ := generateSessionToken()
	if err != nil || !re.MatchString(a) || a == b {
		t.Fatalf("format/keunikan salah: %q %q %v", a, b, err)
	}
	t.Setenv("TENANT_CODE", "x-y")
	if _, err := generateSessionToken(); err == nil || !strings.Contains(err.Error(), "tidak valid") {
		t.Fatal("kode berisi '-' harus ditolak")
	}
}

func TestSessionTokenKodeHarus4Karakter(t *testing.T) {
	for _, code := range []string{"sud", "sudoo", "su", "terlalupanjang"} {
		t.Setenv("TENANT_CODE", code)
		if _, err := generateSessionToken(); err == nil {
			t.Errorf("kode %q (bukan 4 karakter) harus ditolak", code)
		}
	}
	t.Setenv("TENANT_CODE", "ab12")
	if tok, err := generateSessionToken(); err != nil || tok[:5] != "ab12-" {
		t.Errorf("kode 4 karakter harus diterima: %v", err)
	}
}
