// Package pricing: logic resolve harga/pajak menu yang dipakai BARENG oleh lebih dari 1 endpoint
// (visit-purpose detail, order/calculate, order/create nanti) -- diekstrak dari
// modules/visitpurpose/visitpurpose_handler.go (2026-08-24) SUPAYA cuma ada 1 sumber kebenaran
// buat perhitungan harga/pajak DI DALAM REPO INI. JANGAN duplikat logic ini di package lain
// DI SUDOMOBILE -- kalau ada endpoint baru di sini yang butuh hitung harga/pajak item, import
// package ini.
//
// TRIPLIKASI LINTAS REPO (2026-09-11): formula pajak/package/harga di package ini adalah port
// dari POS/MenuServices.php (app/Services/MenuServices.php::GetMasterMenuList(), method PHP,
// repo terpisah) -- DAN sudah di-port ULANG SEKALI LAGI (independen, gak share code) ke
// sudobarber/backend/modules/admin/barberservice/. Ketiga repo baca DB yang sama (db_sudocore_dev)
// tapi gak ada shared library. Kalau ubah rule di sini (atau di POS), cek juga apa perubahannya
// perlu ditiru manual ke 2 tempat lain itu -- gak ada mekanisme sync otomatis.
package pricing

import (
	"context"
	"fmt"
	"math"
	"strconv"

	"github.com/uptrace/bun"
)

// VisitPurposeConfig: hasil ResolveVisitPurposeConfig() -- config level VISIT PURPOSE (bukan
// per item): menu_template_id + 3 tax_id (service_charge/vat/pb1, FK ke master_tax) +
// order_fee. service_charge/vat/pb1 nilainya bisa NULL atau 0 -- dua-duanya berarti "gak ada
// pajak jenis itu", sama persis interpretasi POS (MenuServices.php baris 220-241).
type VisitPurposeConfig struct {
	MenuTemplateID int64   `bun:"menu_template_id"`
	ServiceCharge  *int64  `bun:"service_charge"`
	Vat            *int64  `bun:"vat"`
	Pb1            *int64  `bun:"pb1"`
	OrderFee       *string `bun:"order_fee"`
	InclusivePrice bool    `bun:"inclusive_price"`
}

// ResolveVisitPurposeConfig: nil (bukan error) kalau visit purpose-nya gak ketemu/gak cocok
// scope -- pemanggil yang mutusin itu "tidak ditemukan", biar bedain dari error DB beneran.
// Gabung 2 lookup (master_branch_visit_purpose + master_pricelist.inclusive_price) jadi 1
// query lewat JOIN, biar gak nambah round-trip.
func ResolveVisitPurposeConfig(ctx context.Context, db *bun.DB, branchID, visitPurposeID int) (*VisitPurposeConfig, error) {
	var cfg VisitPurposeConfig
	err := db.NewRaw(`
		SELECT bvp.menu_template_id, bvp.service_charge, bvp.vat, bvp.pb1, bvp.order_fee,
			COALESCE(mp.inclusive_price, false) AS inclusive_price
		FROM master_branch_visit_purpose bvp
		LEFT JOIN master_pricelist mp ON mp.id = bvp.menu_template_id
		WHERE bvp.branch_id = ? AND bvp.visit_purpose_id = ? AND bvp.flag_mobile_customer = true AND bvp.is_active = true
	`, branchID, visitPurposeID).Scan(ctx, &cfg)
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return nil, nil
		}
		return nil, err
	}
	return &cfg, nil
}

// TaxRateMap: tax_id -> rate (string, numeric(10,2) apa adanya dari DB). taxIDOrNil == nil
// ATAU nilainya 0 -> dianggap "gak ada pajak", Rate() balikin nil TANPA nyari ke map (0 emang
// gak pernah di-query ke FetchTaxRates, lihat di bawah).
type TaxRateMap map[int64]string

func (m TaxRateMap) Rate(taxID *int64) *string {
	if taxID == nil || *taxID == 0 {
		return nil
	}
	if rate, ok := m[*taxID]; ok {
		return &rate
	}
	return nil
}

// FetchTaxRates: query master_tax SEKALI buat semua tax_id yang relevan (service_charge/vat/pb1
// visit purpose ini), bukan 3x query terpisah. tax_id yang nil/0 disaring duluan, gak ikut
// di-query (0/nil emang bukan id beneran).
func FetchTaxRates(ctx context.Context, db *bun.DB, ids ...*int64) (TaxRateMap, error) {
	uniqueIDs := []int64{}
	seen := map[int64]bool{}
	for _, id := range ids {
		if id == nil || *id == 0 || seen[*id] {
			continue
		}
		seen[*id] = true
		uniqueIDs = append(uniqueIDs, *id)
	}

	result := TaxRateMap{}
	if len(uniqueIDs) == 0 {
		return result, nil
	}

	rows := []struct {
		ID   int64  `bun:"id"`
		Rate string `bun:"rate"`
	}{}
	if err := db.NewRaw(`SELECT id, rate FROM master_tax WHERE id IN (?)`, bun.In(uniqueIDs)).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		result[row.ID] = row.Rate
	}
	return result, nil
}

// ResolveItemTax: replika PERSIS logic MenuServices.php baris 220-241 -- use_tax item WAJIB
// "vat" atau "pb1" persis (case-sensitive), selain itu (kosong, typo, dst) dianggap gak kena
// pajak. tax_id dari visit purpose yang 0/nil juga dianggap gak ada pajak walau use_tax-nya
// cocok.
func ResolveItemTax(useTax string, cfg *VisitPurposeConfig, rates TaxRateMap) (*int64, *string) {
	var taxID *int64
	switch useTax {
	case "vat":
		taxID = cfg.Vat
	case "pb1":
		taxID = cfg.Pb1
	}
	if taxID == nil || *taxID == 0 {
		return nil, nil
	}
	return taxID, rates.Rate(taxID)
}

// PackageSubItem/PackageGroup: TAHAP 3 visit-purpose-detail (2026-08-24) -- sebagian item punya
// "package" (customer wajib/boleh milih sub-item dari 1+ grup, misal grup "VARIAN" pilih 1 dari
// 2 varian rasa). Struktur & nama field SENGAJA niru pola POS (MenuServices.php
// packageList/menuPackageList), snake_case-in doang.
type PackageSubItem struct {
	MenuPackageID   int64    `json:"menu_package_id"`
	ItemID          int64    `json:"item_id"`
	ItemName        string   `json:"item_name"`
	ItemDescription *string  `json:"item_description"`
	Price           string   `json:"price"`
	IconSrc         *string  `json:"icon_src"`
	TaxType         string   `json:"tax_type"`
	TaxID           *int64   `json:"tax_id"`
	TaxRate         *string  `json:"tax_rate"`
	DefaultItem     bool     `json:"default_item"`
	NotesMenu       []string `json:"notes_menu"`
}

type PackageGroup struct {
	PackageID       int64            `json:"package_id"`
	PackageName     string           `json:"package_name"`
	MinQty          int64            `json:"min_qty"`
	MaxQty          int64            `json:"max_qty"`
	MenuPackageList []PackageSubItem `json:"menu_package_list"`
}

// packageRow: hasil mentah query FetchPackages() -- 1 baris = 1 sub-item package, kebawa
// info parent item + group-nya.
type packageRow struct {
	ParentItemID       int64   `bun:"parent_item_id"`
	PackageID          int64   `bun:"package_id"`
	PackageName        string  `bun:"package_name"`
	MinQty             int64   `bun:"min_qty"`
	MaxQty             int64   `bun:"max_qty"`
	MenuPackageID      int64   `bun:"menu_package_id"`
	Price              string  `bun:"price"`
	DefaultItem        bool    `bun:"default_item"`
	SubItemID          int64   `bun:"sub_item_id"`
	SubItemName        string  `bun:"sub_item_name"`
	SubItemDescription *string `bun:"sub_item_description"`
	SubIconSrc         *string `bun:"sub_item_icon_src"`
	SubUseTax          string  `bun:"sub_item_use_tax"`
	// SubCategoryID/SubSubcategoryID (2026-09-25): category_id/subcategory_id MILIK SUB-ITEM
	// ITU SENDIRI (submi.item_category/item_subcategory), dipakai buat matching notes_menu --
	// BUKAN diwarisin dari item induk, karena 1 package bisa berisi sub-item lintas kategori
	// (mis. minuman di dalam package makanan). Sama pola kayak resolusi tax sub-item (SubUseTax
	// di atas) yang juga dari data sub-item sendiri, bukan warisan.
	SubCategoryID    int64  `bun:"sub_item_category_id"`
	SubSubcategoryID *int64 `bun:"sub_item_subcategory_id"`
}

// FetchPackages: batch 1 query buat SEMUA item_id sekaligus (bukan per-item, biar gak N+1) --
// balikin map item_id (item UTAMA, bukan sub-item) -> daftar package group-nya. Item yang gak
// punya package sama sekali gak punya entri di map ini (bukan array kosong).
//
// Sub-item package itu SENDIRINYA baris master_item beneran (lewat item_conversion_detail_id),
// jadi pajaknya diresolve PERSIS sama function (ResolveItemTax) yang dipake item utama -- bukan
// diwarisin dari item utama, bukan logic baru. price di sini dari master_item_package_detail.price
// (konvensi ERP: 0 = "termasuk gratis", bukan 0 = ada tambahan biaya) -- KECUALI kalau
// flag_all_menu_template = false DAN ada override buat menu_template (cfg.MenuTemplateID) ini
// di master_item_package_detail_menu_template, baru dipakai harga override-nya (2026-08-26,
// niru PERSIS logic yang udah dipasang di MenuServices::GetMasterMenuList() POS -- CASE di SQL
// di bawah = versi Go dari resolusi yang sama, fallback ke mipd.price kalau flag true ATAU
// gak ketemu override-nya, BUKAN logic baru).
func FetchPackages(ctx context.Context, db *bun.DB, itemIDs []int64, cfg *VisitPurposeConfig, rates TaxRateMap, notesMenu []NotesMenuRow) (map[int64][]PackageGroup, error) {
	result := map[int64][]PackageGroup{}
	if len(itemIDs) == 0 {
		return result, nil
	}

	// sub_item_id (2026-09-21, dibenerin): mipd.item_conversion_detail_id, BUKAN submi.id
	// (master_item.id) -- sama alasan kayak visitpurpose_handler.go ItemID, identitas item yang
	// dipertukarkan ke client/order harus item_conv id. mip.item_id (parent_item_id, filter
	// input) TETAP master_item.id -- master_item_package.item_id FK ke situ, level package
	// memang per-item bukan per-conversion, JANGAN diubah.
	rows := []packageRow{}
	err := db.NewRaw(`
		SELECT
			mip.item_id AS parent_item_id,
			mipg.id AS package_id, mipg.name AS package_name, mipg.min_qty, mipg.max_qty,
			mipd.id AS menu_package_id,
			CASE WHEN mipd.flag_all_menu_template THEN mipd.price
				ELSE COALESCE(mt.price, mipd.price)
			END AS price,
			mipd.default_item,
			mipd.item_conversion_detail_id AS sub_item_id, submi.item_name AS sub_item_name, submi.item_description AS sub_item_description,
			submi.icon_src AS sub_item_icon_src, submi.use_tax AS sub_item_use_tax,
			submi.item_category AS sub_item_category_id, submi.item_subcategory AS sub_item_subcategory_id
		FROM master_item_package mip
		JOIN master_item_package_group mipg ON mipg.item_package_id = mip.id
		JOIN master_item_package_detail mipd ON mipd.package_group_id = mipg.id
		LEFT JOIN master_item_package_detail_menu_template mt
			ON mt.master_item_package_detail_id = mipd.id AND mt.menu_template_id = ?
		JOIN master_item_conversion_detail submicd ON submicd.id = mipd.item_conversion_detail_id
		JOIN master_item submi ON submi.id = submicd.item_id
		WHERE mip.item_id IN (?)
		ORDER BY mip.item_id ASC, mipg.sequence ASC, mipg.id ASC, mipd.id ASC
	`, cfg.MenuTemplateID, bun.In(itemIDs)).Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}

	for _, row := range rows {
		taxID, taxRate := ResolveItemTax(row.SubUseTax, cfg, rates)
		subItem := PackageSubItem{
			MenuPackageID:   row.MenuPackageID,
			ItemID:          row.SubItemID,
			ItemName:        row.SubItemName,
			ItemDescription: row.SubItemDescription,
			Price:           row.Price,
			IconSrc:         row.SubIconSrc,
			TaxType:         row.SubUseTax,
			TaxID:           taxID,
			TaxRate:         taxRate,
			DefaultItem:     row.DefaultItem,
			NotesMenu:       ResolveNotesMenu(notesMenu, row.SubCategoryID, row.SubSubcategoryID),
		}

		groups := result[row.ParentItemID]
		groupIdx := len(groups) - 1
		if groupIdx < 0 || groups[groupIdx].PackageID != row.PackageID {
			groups = append(groups, PackageGroup{
				PackageID:       row.PackageID,
				PackageName:     row.PackageName,
				MinQty:          row.MinQty,
				MaxQty:          row.MaxQty,
				MenuPackageList: []PackageSubItem{},
			})
			groupIdx = len(groups) - 1
		}
		groups[groupIdx].MenuPackageList = append(groups[groupIdx].MenuPackageList, subItem)
		result[row.ParentItemID] = groups
	}

	return result, nil
}

// NotesMenuRow: hasil mentah query FetchNotesMenu() -- 1 baris = 1 kombinasi
// master_notes_menu x kategori/subkategori yang di-attach x baris detail (all_category cuma
// 1 baris flat per notes menu x detail, gak ada join ke categories/subcategories). full_notes
// NULLABLE (kolom TEXT, boleh kosong) -- baris yang null di-skip di ResolveNotesMenu(), BUKAN
// diubah jadi string kosong.
type NotesMenuRow struct {
	AppliesTo     string  `bun:"applies_to"`
	CategoryID    *int64  `bun:"category_id"`
	SubcategoryID *int64  `bun:"sub_category_id"`
	FullNotes     *string `bun:"full_notes"`
}

// FetchNotesMenu: TAHAP notes_menu (2026-09-25, port dari POS MenuServices::GetAllNotesMenuForMatching()
// -- lihat sudopos/posv1-laravel/DOKUMENTASI API/KIOSK/KIOSK BRANCH VISIT PURPOSE DETAIL.md "Update
// 2026-09-24"). Ditarik SEKALI per request (bukan per item) -- dicocokkan in-memory ke tiap item
// lewat ResolveNotesMenu() di bawah, biar gak N+1 query pas loop pohon menu.
//
// BEDA DARI VERSI POS: master_notes_menu itu BRANCH-SCOPED (flag_all_branch + JOIN
// master_notes_menu_branches), sementara mr_notes_menu di POS TIDAK -- karena POS sync-nya udah
// pre-filter per branch di server (sudobridge), 1 install POS = 1 branch, filter branch gak
// perlu diulang lagi di query lokal. sudomobile baca LANGSUNG ke ERP dan ngelayanin BANYAK
// branch dalam 1 proses, jadi filter branch WAJIB ada di sini -- kalau di-skip, notes menu
// branch lain bakal ikut bocor ke response branch yang salah. flag_active = true juga difilter
// eksplisit (POS gak perlu, sync-nya cuma narik notes menu aktif).
func FetchNotesMenu(ctx context.Context, db *bun.DB, branchID int64) ([]NotesMenuRow, error) {
	rows := []NotesMenuRow{}
	err := db.NewRaw(`
		SELECT
			mnm.applies_to,
			mnc.category_id,
			mns.sub_category_id,
			mnd.full_notes
		FROM master_notes_menu mnm
		LEFT JOIN master_notes_menu_branches mnb ON mnb.master_notes_menu_id = mnm.id
		LEFT JOIN master_notes_menu_categories mnc ON mnc.master_notes_menu_id = mnm.id
		LEFT JOIN master_notes_menu_subcategories mns ON mns.master_notes_menu_id = mnm.id
		LEFT JOIN master_notes_menu_detail mnd ON mnd.master_notes_menu_id = mnm.id
		WHERE mnm.flag_active = true AND (mnm.flag_all_branch = true OR mnb.branch_id = ?)
	`, branchID).Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// ResolveNotesMenu: cocokkan 1 item (category_id wajib ada, subCategoryID BOLEH nil -- item
// tanpa subcategory) ke kumpulan baris dari FetchNotesMenu(), balikin full_notes UNIK yang
// match -- rule: applies_to = all_category selalu ikut, category/sub_category match id-nya.
// Sama rule persis POS (MenuServices::ResolveNotesMenu()), notes-nya di sini SELALU full_notes
// (sudomobile/QR Order gak punya konsep short_notes quick-pick kayak POS -- notes di sini murni
// informasi tambahan ditampilin ke customer, bukan textarea yang di-append).
func ResolveNotesMenu(rows []NotesMenuRow, categoryID int64, subCategoryID *int64) []string {
	seen := map[string]bool{}
	notes := []string{}
	for _, row := range rows {
		match := row.AppliesTo == "all_category" ||
			(row.AppliesTo == "category" && row.CategoryID != nil && *row.CategoryID == categoryID) ||
			(row.AppliesTo == "sub_category" && row.SubcategoryID != nil && subCategoryID != nil && *row.SubcategoryID == *subCategoryID)

		if match && row.FullNotes != nil && *row.FullNotes != "" && !seen[*row.FullNotes] {
			seen[*row.FullNotes] = true
			notes = append(notes, *row.FullNotes)
		}
	}
	return notes
}

// LineCalculation: hasil CalculateLine() -- angka per 1 UNIT (belum dikali qty), string
// 2 desimal (format numeric(20,2) yang dipakai di seluruh DB ini). Pemanggil yang ngali qty
// buat dapetin subtotal baris.
//
// ⚠️ RENAME (2026-11-19, BREAKING CHANGE API PUBLIK) -- field ini SEBELUMNYA DPP/NetDPP
// (json "dpp"/"net_dpp"), makna LAMA: dpp=sebelum diskon, net_dpp=setelah diskon. SWAP
// mengikuti rename yang sudah terjadi di POS/sudocore2 (2026-11-18) -- istilah "DPP"
// (Dasar Pengenaan Pajak) semestinya merujuk ke nilai SETELAH diskon (basis pajak yang
// benar), bukan sebelum. NetPrice (json "net_price") = SEBELUM diskon (field BARU, dulu
// namanya DPP/"dpp"), DPP (json "dpp") = SETELAH diskon (field ini TETAP namanya DPP di
// struct Go, tapi NILAI/perannya sekarang yang dulu dipegang NetDPP). App mobile WAJIB
// update ke nama field baru -- lihat documentation/sudomobile/DOKUMENTASI API/MOBILE/ORDER/CALCULATE.md.
type LineCalculation struct {
	NetPrice            string `json:"net_price"`
	DPP                 string `json:"dpp"`
	TaxAmount           string `json:"tax_amount"`
	ServiceChargeAmount string `json:"service_charge_amount"` // BARU (2026-11-19)
	Total               string `json:"total"`                 // dpp + tax_amount + service_charge_amount, PER UNIT
}

// CalculateLine: replika PERSIS OrderServices.php::CalculateLineItem() (POS, 2026-11-18) --
// urutan standar PPN: pajak+service charge dilepas dulu dari harga kalau inclusive (netPrice,
// GABUNGAN taxRate+serviceChargeRate, bukan tax doang) -> diskon dipotong dari netPrice (dpp)
// -> pajak & service charge final dihitung ULANG dari dpp (taxAmount/serviceChargeAmount),
// BUKAN dari harga awal. discountAmount PER UNIT (bukan dikali qty), sama persis semantik
// row.discount_amount di POS.
//
// serviceChargeRate (2026-11-19, BARU): rate level VISIT PURPOSE (sama utk semua item di 1
// order, BEDA dari POS yang bisa custom per-item/per-baris) -- lihat
// VisitPurposeConfig.ServiceCharge (pricing.go). nil = gak ada service charge, sama perlakuan
// kayak taxRate nil.
//
// Sengaja pakai float64 (BUKAN decimal library) -- niru PERSIS cara POS (PHP float biasa)
// ngitung, termasuk potensi floating-point imprecision-nya -- prinsip yang sama kayak
// ResolveItemTax() yang niru PERSIS behavior POS apa adanya, bukan "dibenerin" jadi lebih
// presisi dari aslinya.
func CalculateLine(price string, taxRate *string, serviceChargeRate *string, flagInclusiveTax bool, discountAmount float64) (LineCalculation, error) {
	priceF, err := strconv.ParseFloat(price, 64)
	if err != nil {
		return LineCalculation{}, fmt.Errorf("invalid price: %w", err)
	}

	rateF := 0.0
	if taxRate != nil {
		rateF, err = strconv.ParseFloat(*taxRate, 64)
		if err != nil {
			return LineCalculation{}, fmt.Errorf("invalid tax_rate: %w", err)
		}
	}

	scRateF := 0.0
	if serviceChargeRate != nil {
		scRateF, err = strconv.ParseFloat(*serviceChargeRate, 64)
		if err != nil {
			return LineCalculation{}, fmt.Errorf("invalid service_charge_rate: %w", err)
		}
	}

	netPrice := priceF
	if flagInclusiveTax {
		netPrice = priceF / (1 + (rateF+scRateF)/100)
	}
	dpp := netPrice - discountAmount
	taxAmount := dpp * (rateF / 100)
	serviceChargeAmount := dpp * (scRateF / 100)

	return LineCalculation{
		NetPrice:            strconv.FormatFloat(netPrice, 'f', 2, 64),
		DPP:                 strconv.FormatFloat(dpp, 'f', 2, 64),
		TaxAmount:           strconv.FormatFloat(taxAmount, 'f', 2, 64),
		ServiceChargeAmount: strconv.FormatFloat(serviceChargeAmount, 'f', 2, 64),
		Total:               strconv.FormatFloat(dpp+taxAmount+serviceChargeAmount, 'f', 2, 64),
	}, nil
}

// RoundingConfig: hasil ResolveRoundingConfig() -- setting pembulatan nominal order milik 1
// branch (master_branch_setting.flag_rounding/rounding_nearst_value, migration 030, sudah lama
// ada sebagai SETTING tapi baru dipakai transaksi sejak 2026-11-20). Kolom rounding_mode ('up'/'down') TIDAK PERNAH dipakai dan sudah DIHAPUS (migration 354
// sudocore2, 2026-11-24) -- logic SELALU "bulatkan ke atas" (keputusan user, 2026-11-20), sama pola POS lokal
// (OrderServices.php::RecalculateOrderTotals()).
type RoundingConfig struct {
	FlagRounding        bool    `bun:"flag_rounding"`
	RoundingNearstValue *string `bun:"rounding_nearst_value"`
}

// ResolveRoundingConfig: baca master_branch_setting milik 1 branch. nil (BUKAN error) kalau
// branch-nya gak punya baris setting sama sekali -- pemanggil (CalculateRoundingAmount())
// nil-safe, dianggap gak ada rounding.
func ResolveRoundingConfig(ctx context.Context, db *bun.DB, branchID int) (*RoundingConfig, error) {
	var cfg RoundingConfig
	err := db.NewRaw(`
		SELECT flag_rounding, rounding_nearst_value
		FROM master_branch_setting
		WHERE branch_id = ?
	`, branchID).Scan(ctx, &cfg)
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return nil, nil
		}
		return nil, err
	}
	return &cfg, nil
}

// CalculateRoundingAmount: replika PERSIS OrderServices.php::RecalculateOrderTotals() (POS,
// 2026-11-20) -- selisih pembulatan (grandTotal dibulatkan ke KELIPATAN TERDEKAT DI ATAS dari
// rounding_nearst_value). 0 kalau flag_rounding false, rounding_nearst_value nil/<=0, ATAU
// grandTotal sudah pas kelipatan (sisa bagi == 0 -- gak boleh ikut nambah 1 kelipatan penuh
// kalau emang udah pas).
func CalculateRoundingAmount(cfg *RoundingConfig, grandTotal float64) (float64, error) {
	if cfg == nil || !cfg.FlagRounding || cfg.RoundingNearstValue == nil {
		return 0, nil
	}
	nearst, err := strconv.ParseFloat(*cfg.RoundingNearstValue, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid rounding_nearst_value: %w", err)
	}
	if nearst <= 0 {
		return 0, nil
	}
	sisa := math.Mod(grandTotal, nearst)
	if sisa == 0 {
		return 0, nil
	}
	return nearst - sisa, nil
}
