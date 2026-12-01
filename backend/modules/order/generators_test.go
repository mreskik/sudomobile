package order

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"sudomobile/backend/tenant"
)

// Nomor order dikirim sebagai order_id ke sudopayment, yang menentukan tenant dari 4 karakter pertamanya (huruf kecil). Tes ini mengunci bentuknya.
func TestGenerateOrderNumberTenantPrefix(t *testing.T) {
	re := regexp.MustCompile(`^TST9NOSBE[0-9]{14}[0-9]{2}$`)
	for i := 0; i < 50; i++ {
		got, err := generateOrderNumber(tenant.WithContext(context.Background(), "tst9"), "SBE")
		if err != nil {
			t.Fatal(err)
		}
		if !re.MatchString(got) {
			t.Fatalf("bentuk nomor salah: %q", got)
		}
		// sudopayment membaca 4 karakter pertama dalam huruf kecil dan harus mendapat kode tenant yang sama
		if strings.ToLower(got[:4]) != "tst9" {
			t.Fatalf("awalan %q tidak kembali ke kode tenant", got[:4])
		}
	}
	// tenant berbeda -> awalan berbeda
	a, _ := generateOrderNumber(tenant.WithContext(context.Background(), "sudo"), "SBE")
	if !strings.HasPrefix(a, "SUDONOSBE") {
		t.Fatalf("awalan tenant sudo salah: %q", a)
	}
}

// Gagal tertutup: tanpa tenant di context, nomor tidak boleh dibuat (bukan jatuh ke tenant cadangan atau tanpa awalan).
func TestGenerateOrderNumberRequiresTenant(t *testing.T) {
	if got, err := generateOrderNumber(context.Background(), "SBE"); err == nil || got != "" {
		t.Fatalf("tanpa tenant harus galat dan kosong, dapat %q %v", got, err)
	}
}

// payment_number tidak dikirim ke sudopayment: bentuknya tidak berubah (tanpa awalan tenant).
func TestGeneratePaymentNumberUnchanged(t *testing.T) {
	if got := generatePaymentNumber("SBE"); !regexp.MustCompile(`^QRSBE[0-9]{16}$`).MatchString(got) {
		t.Fatalf("payment_number berubah bentuk: %q", got)
	}
}
