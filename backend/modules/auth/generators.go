package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/uptrace/bun"
	"golang.org/x/crypto/bcrypt"
)

// generateOTPCode: 4 digit angka ("0000"-"9999", padded) -- disepakati 4 digit + expired 5
// menit buat sekarang (belum ada provider WA/SMS, OTP dicek langsung dari database pas dev).
func generateOTPCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%04d", n.Int64()), nil
}

// defaultTenantCode: kode tenant sementara (2026-11-29, tahap awal rencana multi-tenant per schema
// db_<kode>) -- env TENANT_CODE kalau diisi, kalau kosong "sudo". Harus SAMA dengan sudocore2/sudobarber/
// sudobridge. Nanti diganti kode tenant dari db_code di header X-App-Setting.
const defaultTenantCode = "sudo"

// tenantCodePattern: huruf kecil + angka, mulai huruf, TEPAT 4 karakter, tanpa "-" (pemisah kode dan acak).
var tenantCodePattern = regexp.MustCompile(`^[a-z][a-z0-9]{3}$`)

func tenantCode() string {
	if c := strings.ToLower(strings.TrimSpace(os.Getenv("TENANT_CODE"))); c != "" {
		return c
	}
	return defaultTenantCode
}

// generateSessionToken: "<kode tenant>-<64 hex acak>" (32 byte random di-hex-in diawali kode tenant,
// 2026-11-29) -- token session, disimpen mobile_member_session.token (varchar 255). Token lama 64
// karakter tanpa awalan tetap valid (dicocokkan apa adanya).
func generateSessionToken() (string, error) {
	code := tenantCode()
	if !tenantCodePattern.MatchString(code) {
		return "", fmt.Errorf("kode tenant %q tidak valid (huruf kecil/angka, mulai huruf, TEPAT 4 karakter, tanpa '-')", code)
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return code + "-" + hex.EncodeToString(b), nil
}

// generateMemberCode: prefix "MOB" + sequence 4 digit (MOB0001, MOB0002, ...) -- KHUSUS buat
// member yang daftar sendiri lewat mobile app (beda dari generateMemberCode() di sudocore2
// yang prefix-nya dari nama member_type / "GEN" -- di sini gak collect member_type pas daftar,
// dan sengaja dikasih prefix beda biar ketauan dari code-nya asal member ini dari mobile).
func generateMemberCode(ctx context.Context, db *bun.DB) (string, error) {
	var existingCodes []string
	if err := db.NewRaw(`SELECT code FROM master_member WHERE code LIKE 'MOB%'`).Scan(ctx, &existingCodes); err != nil {
		return "", err
	}

	maxSeq := 0
	for _, code := range existingCodes {
		suffix := strings.TrimPrefix(code, "MOB")
		if len(suffix) != 4 {
			continue
		}
		seq, err := strconv.Atoi(suffix)
		if err != nil {
			continue
		}
		if seq > maxSeq {
			maxSeq = seq
		}
	}

	return fmt.Sprintf("MOB%04d", maxSeq+1), nil
}

var validPin = regexp.MustCompile(`^[0-9]{6}$`)

// validPhoneNumber: semua digit, minimal 10 karakter -- dipakai RegisterNoOTP (2026-09-23), yang
// TANPA OTP gak punya cara lain buat "membuktikan" nomor itu asli/bisa dihubungi, jadi minimal
// format-nya divalidasi dulu (angka semua, gak asal string apapun). Register (pakai OTP) SENGAJA
// TIDAK dikasih validasi ini -- endpoint itu udah punya bukti kepemilikan nomor lewat OTP-nya
// sendiri, gak butuh validasi format tambahan (konsisten sama endpoint lain yang "percaya" format
// dari FE, lihat catatan di masing-masing dokumen).
var validPhoneNumber = regexp.MustCompile(`^[0-9]{10,}$`)

// hashPin: bcrypt, cost default -- PIN gak pernah disimpen plaintext. Divalidasi dulu 6 digit
// angka SEBELUM di-hash (disepakati 6 digit, sama pola app finansial kayak OVO/GoPay).
func hashPin(pin string) (string, error) {
	if !validPin.MatchString(pin) {
		return "", fmt.Errorf("pin must be 6 digit numbers")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pin), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// comparePin: cocokin PIN plaintext ke hash yang kesimpen -- balikin false kalau gak cocok,
// TANPA ngebedain error teknis vs salah PIN (bcrypt.CompareHashAndPassword balikin error buat
// keduanya, disamain jadi bool doang di sini biar pemanggil gak perlu bedain).
func comparePin(pin, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pin)) == nil
}

// VerifyMemberPin (2026-10-02): dipakai LINTAS PACKAGE (mis. order, buat barrier WALLET_PAYMENT)
// yang butuh validasi PIN tanpa expose primitif hashPin/comparePin (keduanya sengaja gak exported).
// Balikin (false, nil) kalau member belum pernah bikin PIN -- pemanggil yang nentuin pesan error-nya.
func VerifyMemberPin(ctx context.Context, db bun.IDB, memberID int64, pin string) (bool, error) {
	var rec MobileMemberPin
	err := db.NewSelect().Model(&rec).Where("member_id = ?", memberID).Scan(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return comparePin(pin, rec.PinHash), nil
}
