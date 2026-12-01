package order

import (
	"context"
	"fmt"

	"sudomobile/backend/tenant"
)

// paidNotifyPayload: payload pg_notify('mb_order_paid', ...) = "{tenant}:{branch_id}:{order_number}".
//
// Channel LISTEN berlaku se-DATABASE (bukan per schema), dan sudobridge satu-satunya pendengar (relay ke worker POS lewat WebSocket per branch) menerima
// notifikasi SEMUA tenant. branch_id hanyalah id PER TENANT, jadi tanpa tenant di payload notifikasi branch 5 tenant A bisa sampai ke POS branch 5
// tenant B. Format tiga bagian ini yang diparse sudobridge (mobilenotify.parsePayload); format lama "{branch_id}:{order_number}" ditolak di sana.
//
// Tenant diambil dari ctx (tenant request/putaran loop ini). ctx tanpa tenant = error: JANGAN menulis payload tanpa tenant (gagal tertutup, dan
// error ini membatalkan transaksi yang memanggilnya, sehingga tidak ada order 'paid' tanpa notifikasi yang bisa dialamatkan).
func paidNotifyPayload(ctx context.Context, branchID int, orderNumber string) (string, error) {
	code, ok := tenant.FromContext(ctx)
	if !ok {
		return "", tenant.ErrNoTenant
	}
	return fmt.Sprintf("%s:%d:%s", code, branchID, orderNumber), nil
}
