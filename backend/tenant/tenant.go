// Package tenant: identitas tenant untuk multi-tenant per schema Postgres (search_path 1:1). Disesuaikan untuk Fiber v3 dari sudocore2/backend/tenant dan
// sudobridge/backend/tenant (modul Go terpisah, belum ada kode bersama): aturan dan istilah di
// documentation/sudocore2/STANDAR/STANDAR_MULTI_TENANT_2026-11-30.md, audit sudomobile di
// documentation/sudomobile/PLANNING/PLANNING_AUDIT_MULTI_TENANT_SUDOMOBILE.md.
//
// Tenant = kode 4 karakter (^[a-z][a-z0-9]{3}$) = nama schema = baris di public.tenant. Kode dibawa lewat context.Context; wrapper koneksi
// (config/tenant_connector.go) membacanya dan menjalankan SET search_path = <kode> saat koneksi diambil dari pool. TANPA tenant di context ->
// error eksplisit (gagal tertutup), TIDAK ada tenant cadangan.
//
// Perbedaan dengan sudocore2 (Fiber v2): di Fiber v3, c.Context() mengembalikan context.Context BIASA (user context, default context.Background()), bukan
// konteks request. Karena itu tenant dipasang dengan c.SetContext(WithContext(c.Context(), kode)) (fungsi Set), dan setiap c.Context() sesudahnya
// membawa tenant. Kode di sudomobile selalu memakai ctx atau c.Context(), tidak pernah meneruskan c langsung sebagai context.
//
// Sumber tenant di sudomobile adalah db_code: di dalam header terenkripsi X-App-Setting (aplikasi member) dan query db_code (QR Order publik).
package tenant

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// SystemSchema: schema bersama (daftar tenant). Hanya dipakai lewat WithSystem.
const SystemSchema = "public"

var codePattern = regexp.MustCompile(`^[a-z][a-z0-9]{3}$`)

// ErrNoTenant: context tidak membawa tenant.
var ErrNoTenant = errors.New("tenant tidak ada di context (request/proses ini belum membawa kode tenant)")

type ctxKey struct{}
type systemKey struct{}

// ValidCode: bentuk kode tenant yang sah. Ini juga pagar injeksi SQL: kode disambung langsung ke "SET search_path = <kode>" (SET tidak menerima
// parameter), jadi HANYA kode lolos pola ini yang boleh sampai sana.
func ValidCode(code string) bool { return codePattern.MatchString(code) }

// WithContext membawa kode tenant di context biasa (goroutine, loop latar, tes). Kode tidak valid tidak ditolak di sini; ditolak oleh Resolve.
func WithContext(ctx context.Context, code string) context.Context {
	// Salin: jangan menyimpan string yang mungkin menunjuk ke buffer permintaan yang dipakai ulang.
	return context.WithValue(ctx, ctxKey{}, strings.Clone(code))
}

// WithSystem menandai context untuk akses schema bersama (public): membaca public.tenant. Jangan dipakai untuk data tenant.
func WithSystem(ctx context.Context) context.Context {
	return context.WithValue(ctx, systemKey{}, true)
}

// FromContext: kode tenant (bukan mode system) kalau ada.
func FromContext(ctx context.Context) (string, bool) {
	code, ok := ctx.Value(ctxKey{}).(string)
	return code, ok && code != ""
}

// Resolve: schema yang harus dipasang di koneksi untuk ctx ini. WithSystem -> "public"; selain itu kode tenant yang valid; selain itu error.
func Resolve(ctx context.Context) (string, error) {
	if sys, _ := ctx.Value(systemKey{}).(bool); sys {
		return SystemSchema, nil
	}
	code, ok := FromContext(ctx)
	if !ok {
		return "", ErrNoTenant
	}
	if !ValidCode(code) {
		return "", fmt.Errorf("kode tenant %q tidak valid", code)
	}
	return code, nil
}

// Set memasang tenant di request Fiber v3: c.Context() sesudahnya membawa tenant (dipakai seluruh pemanggilan DB di handler dan service).
func Set(c fiber.Ctx, code string) {
	c.SetContext(WithContext(c.Context(), code))
}

// FromDBCode: kode tenant dari nilai db_code yang dikirim klien (header X-App-Setting atau query QR Order). Huruf besar/kecil sama saja
// (dinormalisasi ke huruf kecil). false bila kosong atau bentuknya bukan kode tenant yang sah. Hanya memeriksa BENTUK; keberadaan dan status aktif
// diperiksa ke public.tenant lewat Lookup.
func FromDBCode(raw string) (string, bool) {
	code := strings.ToLower(strings.TrimSpace(raw))
	if !ValidCode(code) {
		return "", false
	}
	return strings.Clone(code), true
}
