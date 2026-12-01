package gatewayclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"sudomobile/backend/config"
	"sudomobile/backend/tenant"
)

// Klien HARUS mengirim X-Tenant dari ctx (berbeda tiap request) dan X-Internal-Secret dari konfigurasi; tidak mengirim apa pun bila salah satunya tidak ada.
func TestCallSendsTenantFromContextAndSecret(t *testing.T) {
	type seen struct{ method, path, secret, tenantHdr, ctype, body string }
	var got []seen
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		got = append(got, seen{r.Method, r.URL.Path, r.Header.Get("X-Internal-Secret"), r.Header.Get("X-Tenant"), r.Header.Get("Content-Type"), string(b)})
		w.Write([]byte(`{"code":0}`))
	}))
	defer srv.Close()

	oldEP, oldSecret := config.PaymentGatewayEndpoint, config.InternalAPISecret
	defer func() { config.PaymentGatewayEndpoint, config.InternalAPISecret = oldEP, oldSecret }()
	config.PaymentGatewayEndpoint = srv.URL
	config.InternalAPISecret = "rahasia-layanan"

	// tenant mengikuti ctx PER PANGGILAN: bergantian dua tenant
	for _, code := range []string{"sudo", "tst1", "tst1", "sudo", "abcd"} {
		ctx := tenant.WithContext(context.Background(), code)
		if _, err := Call(ctx, http.MethodGet, "/payment-gateway/REF-1", nil); err != nil {
			t.Fatalf("tenant %s: %v", code, err)
		}
	}
	if _, err := Call(tenant.WithContext(context.Background(), "sudo"), http.MethodPost, "/payment-gateway/qris", []byte(`{"order_id":"X"}`)); err != nil {
		t.Fatal(err)
	}

	if len(got) != 6 {
		t.Fatalf("server menerima %d permintaan, harapan 6", len(got))
	}
	want := []string{"sudo", "tst1", "tst1", "sudo", "abcd", "sudo"}
	for i, s := range got {
		if s.tenantHdr != want[i] {
			t.Errorf("#%d: X-Tenant=%q, harapan %q (mengikuti ctx)", i, s.tenantHdr, want[i])
		}
		if s.secret != "rahasia-layanan" {
			t.Errorf("#%d: X-Internal-Secret=%q", i, s.secret)
		}
	}
	if got[5].ctype != "application/json" || got[5].body != `{"order_id":"X"}` {
		t.Errorf("POST harus JSON dengan body diteruskan: %+v", got[5])
	}
}

func TestCallFailsClosedWithoutTenantOrSecret(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"code":0}`))
	}))
	defer srv.Close()

	oldEP, oldSecret := config.PaymentGatewayEndpoint, config.InternalAPISecret
	defer func() { config.PaymentGatewayEndpoint, config.InternalAPISecret = oldEP, oldSecret }()
	config.PaymentGatewayEndpoint = srv.URL

	// tanpa tenant di ctx (secret ada)
	config.InternalAPISecret = "rahasia-layanan"
	if _, err := Call(context.Background(), http.MethodGet, "/payment-gateway/REF-1", nil); !errors.Is(err, tenant.ErrNoTenant) {
		t.Errorf("tanpa tenant harus ErrNoTenant, dapat %v", err)
	}
	// secret kosong (tenant ada)
	config.InternalAPISecret = ""
	if _, err := Call(tenant.WithContext(context.Background(), "sudo"), http.MethodGet, "/payment-gateway/REF-1", nil); !errors.Is(err, ErrNoSecret) {
		t.Errorf("secret kosong harus ErrNoSecret, dapat %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("server TIDAK boleh dipanggil bila tenant/secret tidak ada, tetapi menerima %d permintaan", hits.Load())
	}
}
