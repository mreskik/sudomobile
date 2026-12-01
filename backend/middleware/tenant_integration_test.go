//go:build integration

package middleware

// Tes integrasi multi-tenant sudomobile lewat Fiber v3 asli. Butuh database dev yang hidup (public.tenant harus ada):
//
//	go test -tags integration ./backend/middleware/ -count=1 -v
//
// Membuat dua schema sementara (itn1, itn2) beserta barisnya di public.tenant, lalu menguji AppSetting (db_code di header terenkripsi), Auth (token member
// dicari di schema tenant) dan QRTenant (db_code di query) dengan permintaan BERGANTIAN antar tenant. company_id dan brand_id sengaja SAMA (1) di kedua
// tenant, dan ada company_id 2 yang hanya ada di itn1. Semua data sementara dihapus di akhir.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	"sudomobile/backend/config"
	"sudomobile/backend/helpers"
	"sudomobile/backend/tenant"

	"github.com/gofiber/fiber/v3"
	"github.com/joho/godotenv"
)

func TestTenantThroughFiberV3(t *testing.T) {
	if err := godotenv.Load("../../.env"); err != nil || os.Getenv("DB_HOST") == "" {
		t.Skip("env database tidak tersedia")
	}
	config.InitDB()
	// DB sengaja tidak ditutup: t.Cleanup (DROP SCHEMA) berjalan SETELAH fungsi tes dan butuh koneksi.

	sys := tenant.WithSystem(context.Background())
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := config.DB.NewRaw(q, args...).Exec(sys); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}

	memberToken := map[string]string{"itn1": "tokenitn1aaaaaaaaaaaaaaaaaaaaaaaa", "itn2": "tokenitn2bbbbbbbbbbbbbbbbbbbbbbbb"}
	memberID := map[string]int64{"itn1": 101, "itn2": 202}
	for code := range memberToken {
		exec("DROP SCHEMA IF EXISTS " + code + " CASCADE")
		exec("CREATE SCHEMA " + code)
		exec("CREATE TABLE " + code + ".master_company (id int PRIMARY KEY, name text, code text)")
		exec("CREATE TABLE " + code + ".master_brand (id int PRIMARY KEY, name text)")
		exec("CREATE TABLE " + code + ".mobile_member_session (token text PRIMARY KEY, member_id bigint, expires_at timestamptz)")
		exec("INSERT INTO "+code+".master_company VALUES (1, ?, 'CO1')", "Company "+code)
		exec("INSERT INTO " + code + ".master_brand VALUES (1, 'Brand')")
		exec("INSERT INTO "+code+".mobile_member_session VALUES (?, ?, now() + interval '1 day')", memberToken[code], memberID[code])
		exec("INSERT INTO public.tenant (code, name, is_active) VALUES (?, 'tes integrasi', true) ON CONFLICT (code) DO UPDATE SET is_active = true", code)
		code := code
		t.Cleanup(func() {
			config.DB.NewRaw("DROP SCHEMA IF EXISTS " + code + " CASCADE").Exec(sys)
			config.DB.NewRaw("DELETE FROM public.tenant WHERE code = ?", code).Exec(sys)
		})
	}
	exec("INSERT INTO itn1.master_company VALUES (2, 'Company dua hanya di itn1', 'CO2')")
	if err := tenant.Refresh(context.Background()); err != nil {
		t.Fatalf("refresh registry: %v", err)
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	header := func(raw string) string {
		enc, err := helpers.EncryptAppSetting(key, raw)
		if err != nil {
			t.Fatal(err)
		}
		return enc
	}

	app := fiber.New(fiber.Config{Immutable: true})
	api := app.Group("/api", AppSetting(config.DB, key))
	api.Get("/probe", func(c fiber.Ctx) error {
		var name string
		if err := config.DB.NewRaw("SELECT name FROM master_company WHERE id = ?", CompanyID(c)).Scan(c.Context(), &name); err != nil {
			return c.JSON(fiber.Map{"err": err.Error()})
		}
		code, _ := tenant.FromContext(c.Context())
		return c.JSON(fiber.Map{"tenant": code, "db_code_local": DBCode(c), "company_name": name})
	})
	api.Get("/me", Auth(config.DB), func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"member_id": MemberID(c)})
	})
	api.Get("/maybe", OptionalAuth(config.DB), func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"member_id": MemberID(c)})
	})
	qr := app.Group("/qr-order", QRTenant())
	qr.Get("/probe", func(c fiber.Ctx) error {
		var name string
		if err := config.DB.NewRaw("SELECT name FROM master_company WHERE id = 1").Scan(c.Context(), &name); err != nil {
			return c.JSON(fiber.Map{"err": err.Error()})
		}
		code, _ := tenant.FromContext(c.Context())
		return c.JSON(fiber.Map{"tenant": code, "company_name": name})
	})

	get := func(path string, hdr map[string]string) map[string]any {
		req := httptest.NewRequest("GET", path, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}
	app1 := func(code string, company int) string {
		return header("db_code=" + code + "&company_id=" + itoa(company) + "&brand_id=1")
	}

	// 1. AppSetting bergantian antar tenant: tiap tenant membaca company miliknya (id sama = 1)
	order := []string{"itn1", "itn2", "itn1", "itn1", "itn2", "itn2", "itn1", "itn2"}
	for round := 0; round < 3; round++ {
		for i, code := range order {
			out := get("/api/probe", map[string]string{"X-App-Setting": app1(code, 1)})
			if out["tenant"] != code || out["company_name"] != "Company "+code || out["db_code_local"] != code {
				t.Fatalf("putaran %d #%d tenant %s: %v", round, i, code, out)
			}
		}
	}
	// huruf besar sama saja
	if out := get("/api/probe", map[string]string{"X-App-Setting": app1("ITN2", 1)}); out["tenant"] != "itn2" || out["company_name"] != "Company itn2" {
		t.Errorf("db_code huruf besar: %v", out)
	}

	// 2. validasi company terikat tenant: company 2 hanya ada di itn1
	if out := get("/api/probe", map[string]string{"X-App-Setting": app1("itn1", 2)}); out["company_name"] != "Company dua hanya di itn1" {
		t.Errorf("company 2 di itn1: %v", out)
	}
	if out := get("/api/probe", map[string]string{"X-App-Setting": app1("itn2", 2)}); out["message"] != "company_id not found" {
		t.Errorf("company 2 TIDAK ada di itn2, harus 'company_id not found': %v", out)
	}

	// 3. db_code wajib dan divalidasi (salah = error, tanpa tenant cadangan)
	for name, raw := range map[string]string{
		"db_code kosong":         "db_code=&company_id=1&brand_id=1",
		"db_code tidak ada":      "company_id=1&brand_id=1",
		"db_code tak dikenal":    "db_code=zzzz&company_id=1&brand_id=1",
		"db_code bukan kode":     "db_code=it%27n1&company_id=1&brand_id=1",
		"db_code terlalu pendek": "db_code=itn&company_id=1&brand_id=1",
		"db_code schema public":  "db_code=public&company_id=1&brand_id=1",
	} {
		out := get("/api/probe", map[string]string{"X-App-Setting": header(raw)})
		msg, _ := out["message"].(string)
		if out["code"] == nil || out["code"].(float64) != 100 || (msg != "db_code is required in X-App-Setting" && msg != "db_code is invalid") {
			t.Errorf("%s: %v, harapan error db_code", name, out)
		}
		if out["company_name"] != nil {
			t.Errorf("%s: handler TIDAK boleh tercapai: %v", name, out)
		}
	}
	// header hilang / rusak
	if out := get("/api/probe", nil); out["message"] != "X-App-Setting is required" {
		t.Errorf("tanpa header: %v", out)
	}
	if out := get("/api/probe", map[string]string{"X-App-Setting": "bukan-ciphertext"}); out["message"] != "X-App-Setting is invalid" {
		t.Errorf("header rusak: %v", out)
	}

	// 4. token member terikat tenant: dicari di schema yang ditunjuk db_code
	for _, code := range []string{"itn1", "itn2", "itn1", "itn2"} {
		out := get("/api/me", map[string]string{"X-App-Setting": app1(code, 1), "Authorization": "Bearer " + memberToken[code]})
		if out["member_id"] == nil || int64(out["member_id"].(float64)) != memberID[code] {
			t.Errorf("token %s dengan db_code %s: %v, harapan member %d", code, code, out, memberID[code])
		}
	}
	for _, c := range []struct{ tokenOf, dbCode string }{{"itn1", "itn2"}, {"itn2", "itn1"}} {
		out := get("/api/me", map[string]string{"X-App-Setting": app1(c.dbCode, 1), "Authorization": "Bearer " + memberToken[c.tokenOf]})
		if out["message"] != "invalid token" {
			t.Errorf("token milik %s dipakai dengan db_code %s harus 'invalid token': %v", c.tokenOf, c.dbCode, out)
		}
	}
	// OptionalAuth: token tenant lain = tamu (member 0), bukan member tenant lain
	if out := get("/api/maybe", map[string]string{"X-App-Setting": app1("itn2", 1), "Authorization": "Bearer " + memberToken["itn1"]}); out["member_id"] == nil || out["member_id"].(float64) != 0 {
		t.Errorf("OptionalAuth dengan token tenant lain harus tamu (0): %v", out)
	}

	// 5. QR Order: db_code di query
	for _, code := range []string{"itn1", "itn2", "itn2", "itn1"} {
		out := get("/qr-order/probe?db_code="+code, nil)
		if out["tenant"] != code || out["company_name"] != "Company "+code {
			t.Errorf("QR db_code=%s: %v", code, out)
		}
	}
	if out := get("/qr-order/probe?db_code=ITN2", nil); out["tenant"] != "itn2" {
		t.Errorf("QR db_code huruf besar: %v", out)
	}
	for name, qs := range map[string]string{
		"tanpa db_code":       "",
		"db_code kosong":      "?db_code=",
		"db_code tak dikenal": "?db_code=zzzz",
		"db_code bukan kode":  "?db_code=" + url.QueryEscape("it'n1"),
	} {
		out := get("/qr-order/probe"+qs, nil)
		msg, _ := out["message"].(string)
		if out["code"] == nil || out["code"].(float64) != 100 || (msg != "db_code is required" && msg != "db_code is invalid") || out["company_name"] != nil {
			t.Errorf("QR %s: %v", name, out)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
