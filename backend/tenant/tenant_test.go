package tenant

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"testing"
	"unsafe"

	"github.com/gofiber/fiber/v3"
)

func TestValidCode(t *testing.T) {
	ok := []string{"sudo", "tst1", "a123", "zzzz"}
	bad := []string{"", "sud", "sudoo", "SUDO", "1udo", "su-o", "su_o", "su o", "su'o", "public", "sudo;"}
	for _, c := range ok {
		if !ValidCode(c) {
			t.Errorf("ValidCode(%q) seharusnya true", c)
		}
	}
	for _, c := range bad {
		if ValidCode(c) {
			t.Errorf("ValidCode(%q) seharusnya false", c)
		}
	}
}

func TestFromDBCode(t *testing.T) {
	cases := []struct {
		in   string
		code string
		ok   bool
	}{
		{"sudo", "sudo", true},
		{"SUDO", "sudo", true}, // huruf besar sama saja (kode di /me dan QR berhuruf besar)
		{"  Sudo  ", "sudo", true},
		{"", "", false},
		{"   ", "", false},
		{"sud", "", false},
		{"sudoo", "", false},
		{"1udo", "", false},
		{"su'do", "", false},
		{"sudo; drop", "", false},
		{"public", "", false},
	}
	for _, c := range cases {
		code, ok := FromDBCode(c.in)
		if ok != c.ok || code != c.code {
			t.Errorf("FromDBCode(%q) = %q, %v; harapan %q, %v", c.in, code, ok, c.code, c.ok)
		}
	}
}

func TestResolvePlainContext(t *testing.T) {
	if _, err := Resolve(context.Background()); !errors.Is(err, ErrNoTenant) {
		t.Fatalf("tanpa tenant harus ErrNoTenant, dapat %v", err)
	}
	if got, err := Resolve(WithContext(context.Background(), "sudo")); err != nil || got != "sudo" {
		t.Fatalf("Resolve tenant sah = %q, %v", got, err)
	}
	// kode tidak valid tidak boleh lolos (pagar injeksi: kode disambung langsung ke SET search_path)
	for _, bad := range []string{"", "SUDO", "sudo; drop table x", "public", "su'do"} {
		if got, err := Resolve(WithContext(context.Background(), bad)); err == nil {
			t.Errorf("Resolve(%q) seharusnya error, dapat %q", bad, got)
		}
	}
	if got, err := Resolve(WithSystem(context.Background())); err != nil || got != SystemSchema {
		t.Fatalf("mode system harus public, dapat %q, %v", got, err)
	}
}

// Di Fiber v3, c.Context() adalah user context (default Background). Set memasang tenant di sana. Tenant HARUS terpasang hanya untuk request yang
// memasangnya: request berikutnya yang tidak memasang tenant tidak boleh "mewarisi" tenant request sebelumnya (kebocoran lintas request).
func TestSetCarriesTenantPerRequestOnly(t *testing.T) {
	app := fiber.New(fiber.Config{Immutable: true})
	app.Get("/set", func(c fiber.Ctx) error {
		if _, ok := FromContext(c.Context()); ok {
			return c.SendString("BOCOR-SEBELUM-SET")
		}
		Set(c, c.Query("t"))
		code, err := Resolve(c.Context())
		if err != nil {
			return c.SendString("ERR:" + err.Error())
		}
		return c.SendString(code)
	})
	app.Get("/none", func(c fiber.Ctx) error {
		if code, ok := FromContext(c.Context()); ok {
			return c.SendString("BOCOR:" + code)
		}
		return c.SendString("kosong")
	})

	get := func(path string) string {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}

	for i := 0; i < 20; i++ {
		if got := get("/set?t=sudo"); got != "sudo" {
			t.Fatalf("putaran %d: /set?t=sudo = %q", i, got)
		}
		if got := get("/none"); got != "kosong" {
			t.Fatalf("putaran %d: request tanpa Set mewarisi tenant: %q", i, got)
		}
		if got := get("/set?t=tst1"); got != "tst1" {
			t.Fatalf("putaran %d: /set?t=tst1 = %q", i, got)
		}
	}
	// kode tidak valid ditolak Resolve walau sudah di-Set
	if got := get("/set?t=su'do"); got == "su'do" {
		t.Fatalf("kode tidak valid lolos Resolve: %q", got)
	}
}

// Regresi (bug Fiber di sudocore2, 2026-11-30): string yang menunjuk ke buffer yang dipakai ulang tidak boleh disimpan apa adanya.
func TestStoredCodesAreCopies(t *testing.T) {
	buf := []byte("sudo")
	aliased := unsafe.String(&buf[0], len(buf))
	ctx := WithContext(context.Background(), aliased)
	copy(buf, "tst1")
	if got, err := Resolve(ctx); err != nil || got != "sudo" {
		t.Fatalf("WithContext tidak menyalin: Resolve = %q, %v", got, err)
	}

	buf2 := []byte("SUDO")
	code, ok := FromDBCode(unsafe.String(&buf2[0], len(buf2)))
	if !ok {
		t.Fatal("FromDBCode gagal")
	}
	copy(buf2, "TST1")
	if code != "sudo" {
		t.Fatalf("hasil FromDBCode ikut berubah menjadi %q", code)
	}
}
