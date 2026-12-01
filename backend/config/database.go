package config

import (
	"context"
	"database/sql"
	"log"
	"os"
	"time"

	"sudomobile/backend/tenant"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/extra/bundebug"
)

var DB *bun.DB

// InitDB: konek langsung ke Postgres ERP (db_sudocore_dev) yang sama dipakai sudocore2 --
// sudomobile query langsung ke situ (master_member/master_promo/dst), sama pola kayak
// sudobridge, bukan proxy HTTP ke sudocore2.
//
// Multi-tenant (2026-11-30): ini satu-satunya jalur koneksi query. Wrapper tenant memasang search_path per koneksi dari context (tenant_connector.go);
// ctx tanpa tenant = error, tidak ada tenant cadangan. Daftar tenant (public.tenant) dimuat di sini: gagal = aplikasi tidak boleh jalan.
func InitDB() {
	dsn := "postgres://" + os.Getenv("DB_USER") + ":" + os.Getenv("DB_PASS") + "@" + os.Getenv("DB_HOST") + ":" + os.Getenv("DB_PORT") + "/" + os.Getenv("DB_NAME") + "?sslmode=disable"

	pgxCfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		log.Fatal("Error parse konfigurasi koneksi : ", err)
	}
	sqlDB := sql.OpenDB(&tenantConnector{inner: stdlib.GetConnector(*pgxCfg)})

	if os.Getenv("APP_ENV") == "development" {
		sqlDB.SetMaxOpenConns(10)
		sqlDB.SetMaxIdleConns(5)
	} else {
		sqlDB.SetMaxOpenConns(20)
		sqlDB.SetMaxIdleConns(10)
	}
	sqlDB.SetConnMaxLifetime(time.Hour)

	DB = bun.NewDB(sqlDB, pgdialect.New())

	if os.Getenv("APP_ENV") == "development" {
		DB.AddQueryHook(bundebug.NewQueryHook(bundebug.WithVerbose(true)))
	}

	if err := tenant.InitRegistry(context.Background(), DB); err != nil {
		log.Fatal("Gagal memuat daftar tenant : ", err)
	}

	log.Println("Database Connected !")
}
