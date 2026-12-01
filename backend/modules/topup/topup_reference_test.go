package topup

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"sudomobile/backend/tenant"
)

// Referensi top-up dikirim sebagai order_id ke sudopayment: 4 karakter pertama (huruf kecil) harus kode tenant.
func TestGenerateTopupReferenceTenantPrefix(t *testing.T) {
	re := regexp.MustCompile(`^TST9TUSBE[0-9]{14}[0-9]{2}$`)
	for i := 0; i < 50; i++ {
		got, err := generateTopupReference(tenant.WithContext(context.Background(), "tst9"), "SBE")
		if err != nil {
			t.Fatal(err)
		}
		if !re.MatchString(got) || strings.ToLower(got[:4]) != "tst9" {
			t.Fatalf("bentuk referensi salah: %q", got)
		}
	}
}

func TestGenerateTopupReferenceRequiresTenant(t *testing.T) {
	if got, err := generateTopupReference(context.Background(), "SBE"); err == nil || got != "" {
		t.Fatalf("tanpa tenant harus galat dan kosong, dapat %q %v", got, err)
	}
}
