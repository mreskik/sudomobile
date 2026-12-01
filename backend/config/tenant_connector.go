package config

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"

	"sudomobile/backend/tenant"

	"github.com/jackc/pgx/v5/stdlib"
)

// Wrapper koneksi untuk multi-tenant per schema (search_path 1:1). Salinan dari sudocore2/backend/config/tenant_connector.go (terbukti lewat uji
// dua tenant dengan permintaan beruntun, termasuk bug string zero-copy yang ditemukan di sana).
//
// Aturan yang TIDAK BOLEH dilonggarkan:
//   - ctx tanpa tenant -> error, TIDAK ada tenant cadangan.
//   - ResetSession WAJIB mengembalikan driver.ErrBadConn saat gagal. database/sql hanya menganggap ErrBadConn sebagai koneksi rusak; error lain dari
//     ResetSession DIABAIKAN dan koneksi tetap dipakai dengan search_path tenant sebelumnya (kebocoran data). Dengan ErrBadConn koneksi dibuang,
//     lalu koneksi baru dibuat lewat Connect(ctx), yang gagal tertutup dengan pesan error aslinya.
//   - Kode tenant yang disimpan di koneksi HARUS salinan (strings.Clone): kode bisa berasal dari string yang menunjuk ke buffer yang dipakai ulang.

type tenantConnector struct{ inner driver.Connector }

func (c *tenantConnector) Driver() driver.Driver { return c.inner.Driver() }

func (c *tenantConnector) Connect(ctx context.Context) (driver.Conn, error) {
	schema, err := tenant.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	dc, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	sc, ok := dc.(*stdlib.Conn)
	if !ok {
		dc.Close()
		return nil, errors.New("koneksi pgx bukan *stdlib.Conn")
	}
	tc := &tenantConn{Conn: sc}
	if err := tc.apply(ctx, schema); err != nil {
		dc.Close()
		return nil, err
	}
	return tc, nil
}

// tenantConn: embed *stdlib.Conn supaya semua kemampuan pgx tetap diteruskan; hanya ResetSession yang ditimpa.
type tenantConn struct {
	*stdlib.Conn
	current string // search_path yang sedang terpasang di koneksi ini
}

// apply: SET search_path hanya bila berbeda dari yang terpasang (hemat satu round trip). schema sudah lolos tenant.Resolve (pola
// ^[a-z][a-z0-9]{3}$ atau "public"), jadi aman disambung ke SQL.
func (c *tenantConn) apply(ctx context.Context, schema string) error {
	if c.current == schema {
		return nil
	}
	if _, err := c.Conn.ExecContext(ctx, "SET search_path = "+schema, nil); err != nil {
		return err
	}
	c.current = strings.Clone(schema)
	return nil
}

func (c *tenantConn) ResetSession(ctx context.Context) error {
	if err := c.Conn.ResetSession(ctx); err != nil {
		return err
	}
	schema, err := tenant.Resolve(ctx)
	if err != nil {
		return driver.ErrBadConn
	}
	if err := c.apply(ctx, schema); err != nil {
		return driver.ErrBadConn
	}
	return nil
}
