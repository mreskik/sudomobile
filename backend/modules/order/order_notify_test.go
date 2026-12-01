package order

import (
	"context"
	"errors"
	"testing"

	"sudomobile/backend/tenant"
)

// Payload pg_notify HARUS memuat tenant ("{tenant}:{branch_id}:{order_number}"): channel LISTEN berlaku se-database dan branch_id adalah id PER TENANT.
// Format ini yang diparse sudobridge (mobilenotify.parsePayload); format lama ditolak di sana.
func TestPaidNotifyPayload(t *testing.T) {
	got, err := paidNotifyPayload(tenant.WithContext(context.Background(), "sudo"), 5, "NOABC123")
	if err != nil || got != "sudo:5:NOABC123" {
		t.Fatalf("payload = %q, %v; harapan sudo:5:NOABC123", got, err)
	}
	got, err = paidNotifyPayload(tenant.WithContext(context.Background(), "tst1"), 14, "NO1")
	if err != nil || got != "tst1:14:NO1" {
		t.Fatalf("payload = %q, %v; harapan tst1:14:NO1", got, err)
	}
}

// Tanpa tenant di ctx: error, JANGAN menulis payload tanpa tenant (gagal tertutup).
func TestPaidNotifyPayloadRequiresTenant(t *testing.T) {
	got, err := paidNotifyPayload(context.Background(), 5, "NOABC123")
	if !errors.Is(err, tenant.ErrNoTenant) || got != "" {
		t.Fatalf("tanpa tenant harus ErrNoTenant dan payload kosong, dapat %q, %v", got, err)
	}
}
