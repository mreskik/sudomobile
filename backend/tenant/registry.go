package tenant

import (
	"context"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/uptrace/bun"
)

// Info: satu baris public.tenant.
type Info struct {
	Code     string `bun:"code"`
	Name     string `bun:"name"`
	IsActive bool   `bun:"is_active"`
	Timezone string `bun:"timezone"`
}

// minRefreshGap: jeda minimum antar pemuatan ulang yang dipicu "kode tidak dikenal", supaya token berawalan acak tidak bisa dipakai membanjiri database
// dengan query ke public.tenant. Dihitung dari pemuatan ulang yang dipicu kode tak dikenal TERAKHIR (lastMissRefresh): kode tak dikenal pertama
// langsung memicu muat ulang, sehingga tenant yang baru didaftarkan langsung terbaca tanpa restart.
const minRefreshGap = 10 * time.Second

var reg struct {
	mu              sync.RWMutex
	db              *bun.DB
	tenants         map[string]Info
	lastMissRefresh time.Time
}

// InitRegistry memuat daftar tenant dari public.tenant. Dipanggil sekali saat start; error atau daftar kosong = aplikasi tidak boleh jalan.
func InitRegistry(ctx context.Context, db *bun.DB) error {
	reg.mu.Lock()
	reg.db = db
	reg.mu.Unlock()
	if err := Refresh(ctx); err != nil {
		return err
	}
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	for _, info := range reg.tenants {
		if info.IsActive {
			return nil
		}
	}
	return fmt.Errorf("public.tenant tidak punya tenant aktif")
}

// Refresh memuat ulang daftar tenant dari public.tenant.
func Refresh(ctx context.Context) error {
	reg.mu.RLock()
	db := reg.db
	reg.mu.RUnlock()
	if db == nil {
		return fmt.Errorf("registry tenant belum diinisialisasi")
	}

	var rows []Info
	if err := db.NewRaw(`SELECT code, name, is_active, timezone FROM public.tenant`).Scan(WithSystem(ctx), &rows); err != nil {
		return fmt.Errorf("gagal membaca public.tenant: %w", err)
	}

	m := make(map[string]Info, len(rows))
	for _, r := range rows {
		m[r.Code] = r
	}
	reg.mu.Lock()
	reg.tenants = m
	reg.mu.Unlock()
	return nil
}

func lookupCached(code string) (Info, bool) {
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	info, ok := reg.tenants[code]
	return info, ok
}

// Lookup: info tenant AKTIF dengan kode ini. Bila tidak dikenal, daftar dimuat ulang sekali (dibatasi minRefreshGap) sebelum menyerah.
func Lookup(ctx context.Context, code string) (Info, bool) {
	if !ValidCode(code) {
		return Info{}, false
	}
	if info, ok := lookupCached(code); ok {
		return info, info.IsActive
	}

	// Pengecekan dan penandaan dalam satu kunci: permintaan serentak dengan kode tak dikenal hanya memicu SATU muat ulang.
	reg.mu.Lock()
	due := time.Since(reg.lastMissRefresh) >= minRefreshGap
	if due {
		reg.lastMissRefresh = time.Now()
	}
	reg.mu.Unlock()
	if due {
		if err := Refresh(ctx); err == nil {
			if info, ok := lookupCached(code); ok {
				return info, info.IsActive
			}
		}
	}
	return Info{}, false
}

// ActiveCodes: kode semua tenant aktif, urut abjad.
func ActiveCodes() []string {
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	out := make([]string, 0, len(reg.tenants))
	for code, info := range reg.tenants {
		if info.IsActive {
			out = append(out, code)
		}
	}
	sort.Strings(out)
	return out
}

// ForEachActive menjalankan fn sekali untuk SETIAP tenant aktif, dengan context bertenant masing-masing. Dipakai pekerjaan latar (tanpa request).
// Daftar dibaca ulang dari public.tenant di setiap pemanggilan; galat/panic satu tenant dicatat berlabel dan TIDAK menghentikan tenant lain.
func ForEachActive(ctx context.Context, job string, fn func(ctx context.Context) error) {
	if err := Refresh(ctx); err != nil {
		log.Printf("%s: gagal memuat ulang daftar tenant, memakai daftar terakhir: %v", job, err)
	}
	for _, code := range ActiveCodes() {
		runForTenant(ctx, job, code, fn)
	}
}

func runForTenant(ctx context.Context, job, code string, fn func(ctx context.Context) error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("%s: [tenant %s] panic ke-recover: %v", job, code, r)
		}
	}()
	if err := fn(WithContext(ctx, code)); err != nil {
		log.Printf("%s: [tenant %s] error: %v", job, code, err)
	}
}
