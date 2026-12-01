package config

import "os"

// PaymentGatewayEndpoint: base URL service `sudopayment` (dev/sudopayment/, Go standalone, port default
// 98, provider Midtrans) -- sudomobile manggil service ini LANGSUNG (bukan integrasi Midtrans
// sendiri dari nol), sama pola kayak POS Laravel (PAYMENT_GATEWAY_ENDPOINT di
// App\Services\PaymentGatewayServices). Env var sama namanya biar konsisten lintas repo.
var PaymentGatewayEndpoint = "http://localhost:98"

// InternalAPISecret: kredensial layanan-ke-layanan untuk memanggil sudopayment (header X-Internal-Secret; harus sama dengan INTERNAL_API_SECRET di
// sudopayment). Sejak 2026-11-30 sudopayment mewajibkan autentikasi; sudomobile tidak punya token cabang POS, jadi memakai mode layanan
// (X-Internal-Secret + X-Tenant). Secret ini SATU untuk semua tenant (kredensial, bukan pemilih tenant): tenant dikirim per request dari ctx
// (lihat gatewayclient). JANGAN masuk git dan JANGAN dikirim ke aplikasi klien. Kosong = panggilan ke sudopayment ditolak sebelum dikirim.
var InternalAPISecret string

func InitPaymentGatewayEndpoint() {
	if v := os.Getenv("PAYMENT_GATEWAY_ENDPOINT"); v != "" {
		PaymentGatewayEndpoint = v
	}
	InternalAPISecret = os.Getenv("INTERNAL_API_SECRET")
}
