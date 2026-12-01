package middleware

import (
	"sudomobile/backend/helpers"
	"sudomobile/backend/tenant"

	"github.com/gofiber/fiber/v3"
)

// QRTenant memasang tenant untuk grup /qr-order/* (QR Order PUBLIK: tanpa Authorization dan tanpa X-App-Setting, identitas request = query
// db_code/company_code/branch_code/visit_purpose_code). db_code = KODE TENANT: WAJIB, divalidasi ke public.tenant SEBELUM handler berjalan
// (company_code dst. dicari di schema tenant itu). Kosong, bentuknya salah, atau tidak dikenal/nonaktif = error; tidak ada tenant cadangan.
//
// Kode tenant bukan rahasia (tertempel di QR code); yang membatasi akses tetap company_code/branch_code/visit_purpose_code yang divalidasi
// qrorder.Resolve*, plus flag branch aktif untuk mobile. Huruf besar/kecil sama saja.
func QRTenant() fiber.Handler {
	return func(c fiber.Ctx) error {
		res := helpers.NewResponse()

		raw := c.Query("db_code")
		if raw == "" {
			return c.JSON(res.SetCode(100).SetMessage("db_code is required"))
		}
		code, ok := tenant.FromDBCode(raw)
		if ok {
			_, ok = tenant.Lookup(c.Context(), code)
		}
		if !ok {
			return c.JSON(res.SetCode(100).SetMessage("db_code is invalid"))
		}
		tenant.Set(c, code)
		return c.Next()
	}
}
