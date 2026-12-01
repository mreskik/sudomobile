package middleware

import (
	"net/url"
	"strconv"
	"strings"

	"sudomobile/backend/helpers"
	"sudomobile/backend/tenant"

	"github.com/gofiber/fiber/v3"
	"github.com/uptrace/bun"
)

const appSettingHeader = "X-App-Setting"

const (
	dbCodeLocalsKey    = "db_code"
	companyIDLocalsKey = "company_id"
	brandIDLocalsKey   = "brand_id"
)

// AppSetting: wajib di SEMUA route (termasuk /api/auth/*, bukan cuma yang udah login) --
// header X-App-Setting isinya ciphertext AES-256-GCM (lihat helpers.DecryptAppSetting), yang
// setelah didekripsi bentuknya query-string-style
// ("db_code=tesmisal&company_id=15&brand_id=24"). company_id & brand_id (2026-08-24) dipakai
// jadi key (wajib angka & divalidasi eksistensinya ke master_company/master_brand masing-masing)
// -- db_code (2026-11-30) = KODE TENANT: WAJIB dan divalidasi ke public.tenant, dipasang SEBELUM query
// company/brand (tadinya sengaja diabaikan). brand_id dibutuhin buat scoping data yang
// brand-specific (misal master_image_mb_cust, lihat MASTER IMAGE MOBILE CUSTOMER.md di
// sudocore2) -- beda dari company_id yang udah lebih dulu ada buat scoping company.
//
// Response selalu HTTP 200 -- sukses/gagal ditentuin dari `code` di body (0 = sukses, 100 =
// error), sama convention yang dipakai sudocore2/sudobridge, bukan HTTP status code.
func AppSetting(db *bun.DB, key []byte) fiber.Handler {
	return func(c fiber.Ctx) error {
		res := helpers.NewResponse()

		raw := c.Get(appSettingHeader)
		if raw == "" {
			return c.JSON(res.SetCode(100).SetMessage(appSettingHeader + " is required"))
		}

		decrypted, err := helpers.DecryptAppSetting(key, raw)
		if err != nil {
			// pesan error sengaja generic -- gak dibedain "base64 salah" vs "gagal decrypt" vs
			// "auth tag gak cocok", biar gak ngasih informasi ke pihak yang nyoba nebak-nebak
			// format/key-nya.
			return c.JSON(res.SetCode(100).SetMessage(appSettingHeader + " is invalid"))
		}

		values, err := url.ParseQuery(decrypted)
		if err != nil {
			return c.JSON(res.SetCode(100).SetMessage(appSettingHeader + " format is invalid"))
		}

		// db_code = KODE TENANT (2026-11-30): WAJIB dan divalidasi ke public.tenant, dipasang SEBELUM query master_company/master_brand
		// (tabel itu ada di schema tenant). Kosong/salah/tak dikenal = error; tidak ada tenant cadangan. Huruf besar/kecil sama saja.
		dbCodeRaw := values.Get("db_code")
		if strings.TrimSpace(dbCodeRaw) == "" {
			return c.JSON(res.SetCode(100).SetMessage("db_code is required in " + appSettingHeader))
		}
		dbCode, ok := tenant.FromDBCode(dbCodeRaw)
		if ok {
			_, ok = tenant.Lookup(c.Context(), dbCode)
		}
		if !ok {
			return c.JSON(res.SetCode(100).SetMessage("db_code is invalid"))
		}
		tenant.Set(c, dbCode)

		companyIDRaw := values.Get("company_id")
		if companyIDRaw == "" {
			return c.JSON(res.SetCode(100).SetMessage("company_id is required in " + appSettingHeader))
		}
		companyID, err := strconv.Atoi(companyIDRaw)
		if err != nil {
			return c.JSON(res.SetCode(100).SetMessage("company_id must be a number"))
		}

		var count int
		if err := db.NewRaw(`SELECT COUNT(*) FROM master_company WHERE id = ?`, companyID).Scan(c.Context(), &count); err != nil {
			return c.JSON(res.SetCode(100).SetMessage("failed to validate company_id"))
		}
		if count == 0 {
			return c.JSON(res.SetCode(100).SetMessage("company_id not found"))
		}

		brandIDRaw := values.Get("brand_id")
		if brandIDRaw == "" {
			return c.JSON(res.SetCode(100).SetMessage("brand_id is required in " + appSettingHeader))
		}
		brandID, err := strconv.Atoi(brandIDRaw)
		if err != nil {
			return c.JSON(res.SetCode(100).SetMessage("brand_id must be a number"))
		}

		var brandCount int
		if err := db.NewRaw(`SELECT COUNT(*) FROM master_brand WHERE id = ?`, brandID).Scan(c.Context(), &brandCount); err != nil {
			return c.JSON(res.SetCode(100).SetMessage("failed to validate brand_id"))
		}
		if brandCount == 0 {
			return c.JSON(res.SetCode(100).SetMessage("brand_id not found"))
		}

		c.Locals(dbCodeLocalsKey, dbCode)
		c.Locals(companyIDLocalsKey, companyID)
		c.Locals(brandIDLocalsKey, brandID)
		return c.Next()
	}
}

// DBCode/CompanyID: helper baca nilai yang udah divalidasi & disimpen AppSetting ke locals --
// dipakai handler lain biar gak nulis type-assertion c.Locals(...) berulang-ulang.
func DBCode(c fiber.Ctx) string {
	code, _ := c.Locals(dbCodeLocalsKey).(string)
	return code
}

func CompanyID(c fiber.Ctx) int {
	id, _ := c.Locals(companyIDLocalsKey).(int)
	return id
}

func BrandID(c fiber.Ctx) int {
	id, _ := c.Locals(brandIDLocalsKey).(int)
	return id
}
