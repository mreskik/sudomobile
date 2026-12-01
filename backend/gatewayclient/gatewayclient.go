// Package gatewayclient: satu-satunya jalur sudomobile memanggil sudopayment (QRIS: minta QR, cek status, batalkan). Dipakai bersama modul order dan topup.
//
// Sejak 2026-11-30 sudopayment mewajibkan autentikasi. sudomobile memakai MODE LAYANAN: header X-Internal-Secret (kredensial bersama, dari env
// INTERNAL_API_SECRET, satu untuk semua tenant) ditambah X-Tenant (kode tenant request ini, diambil dari ctx; berbeda tiap request dan tiap putaran
// loop latar). Tenant TIDAK pernah dibaca dari env.
//
// Gagal tertutup: ctx tanpa tenant, atau secret kosong, menghasilkan error SEBELUM ada permintaan HTTP yang dikirim.
package gatewayclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"sudomobile/backend/config"
	"sudomobile/backend/tenant"
)

// ErrNoSecret: INTERNAL_API_SECRET belum di-set.
var ErrNoSecret = errors.New("INTERNAL_API_SECRET belum di-set, tidak bisa memanggil service payment")

// Timeout pendek sengaja dipasang: dipanggil SINKRON di tengah alur order/top-up, tidak boleh menggantung lama menunggu service lain.
const timeout = 10 * time.Second

// Call mengirim permintaan ke sudopayment dan mengembalikan body respons apa adanya. body nil = tanpa body.
func Call(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	code, ok := tenant.FromContext(ctx)
	if !ok {
		return nil, tenant.ErrNoTenant
	}
	if config.InternalAPISecret == "" {
		return nil, ErrNoSecret
	}

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, config.PaymentGatewayEndpoint+path, reader)
	if err != nil {
		return nil, err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Internal-Secret", config.InternalAPISecret)
	req.Header.Set("X-Tenant", code)

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca respons service payment: %w", err)
	}
	return respBody, nil
}
