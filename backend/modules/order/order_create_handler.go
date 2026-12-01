package order

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"sudomobile/backend/heartbeat"
	"sudomobile/backend/helpers"
	"sudomobile/backend/middleware"
	"sudomobile/backend/modules/auth"
	"sudomobile/backend/modules/branch"
	"sudomobile/backend/pricing"

	"github.com/gofiber/fiber/v3"
	"github.com/shopspring/decimal"
	"github.com/uptrace/bun"
)

// createOrderRequest: EMBED calculateRequest apa adanya (branch_id/visit_purpose_id/items/
// use_promo_ids) + field tambahan yang cuma relevan pas beneran submit (bukan preview). Body
// Calculate() jadi SUBSET valid dari body Create() -- konsisten sama prinsip "1 payload buat 2
// endpoint" yang udah dipegang dari awal.
type createOrderRequest struct {
	calculateRequest
	PaymentMethodID     int64  `json:"payment_method_id"`
	CustomerPhoneNumber string `json:"customer_phone_number"`
	// CustomerName: OPSIONAL (2026-09-23) -- BEDA dari QR Order yang order_name-nya WAJIB
	// (satu-satunya identitas tamu di situ, gak ada member_id). Di sini identitas utama
	// tetap member_id (kalau login), customer_name cuma pelengkap nama yang keisi ke
	// mb_order.order_name yang sama (kolom bareng sama QR Order, lihat insertQROrder()).
	CustomerName string `json:"customer_name"`
	// Pin (2026-10-02): OPSIONAL buat payment method lain, tapi WAJIB & divalidasi kalau
	// payment_method_id adalah WALLET_PAYMENT (motong saldo member, lihat barrier di Create()).
	Pin string `json:"pin"`
}

type paymentInfo struct {
	Status         string  `json:"status"`
	VendorQRString *string `json:"vendor_qr_string"`
	VendorQRURL    *string `json:"vendor_qr_url"`
	ExpiredAt      *string `json:"expired_at"`
	FailureReason  *string `json:"failure_reason"`
}

type createOrderResult struct {
	OrderNumber    string           `json:"order_number"`
	Status         string           `json:"status"`
	SubTotal       string           `json:"sub_total"`
	TotalTax       string           `json:"total_tax"`
	TotalDiscount  string           `json:"total_discount"`
	GrandTotal     string           `json:"grand_total"`
	RoundingAmount string           `json:"rounding_amount"`
	TotalBilling   string           `json:"total_billing"`
	Items          []calculatedItem `json:"items"`
	Payment        paymentInfo      `json:"payment"`
}

// Create: SAVE ORDER beneran -- 1 call dari sisi client, tapi internal-nya 2 langkah backend
// (konfirmasi 2026-08-24): (1) insert mb_order+mb_order_detail(+_package) dalam 1 transaksi,
// pakai ULANG calculateOrder() yang SAMA PERSIS dipakai Calculate() (harga/pajak/promo di
// preview keranjang GAK PERNAH beda sama yang beneran ke-charge, karena literally fungsi yang
// sama); (2) minta QR ke service `sudopayment` (dev/sudopayment/), insert mb_order_payment_request
// (attempt tracking, mirror tr_kiosk_payment_request POS -- lihat migration
// cmd/migration/119_create_table_mb_order.sql buat catatan desainnya).
//
// order_type di-hardcode "takeaway", pax dibiarin NULL -- keputusan 2026-08-24 (mobile gak ada
// dine-in).
//
// ⚠️ order_fee/total_service_charge (2026-11-19, GAP DITUTUP) -- SEBELUMNYA selalu disimpen 0
// (gap yang didokumentasikan di Tahap 2 visit-purpose-detail), SEKARANG beneran dihitung dari
// result.OrderFee/result.TotalServiceCharge (calculateOrder(), lihat CalculateLine() di
// pricing.go -- serviceChargeRate di-resolve dari VisitPurposeConfig.ServiceCharge, 1 rate
// level visit purpose buat semua item, BEDA dari tax yang per-item). delivery_cost TETAP 0 --
// gak ada sumber data sama sekali di sisi sudomobile (field ini di luar scope perbaikan ini).
// ⚠️ mb_order.service_charge DI-RENAME jadi total_service_charge (migration 346, 2026-11-19) --
// konsisten sama pos_order.total_service_charge, biar gak perlu manual-translate nama kolom
// pas nanti mb_order di-pull jadi order POS.
// ⚠️ platform_fee (2026-11-19) -- kolom ini SUDAH DIHAPUS TOTAL dari
// mb_order (migration 345, konsisten sama pos_order/tr_order yang juga udah didrop
// 2026-11-18) -- gak lagi disebut di INSERT manapun.
//
// Kalau step (2) gagal (service payment down/error), order TETAP kebuat (transaksi step 1 udah
// commit, order itu valid) -- cuma payment.status di response bakal "failed" dan
// vendor_qr_string/url kosong. Retry payment request buat order yang udah ada BELUM ada
// endpoint terpisahnya (di luar scope saat ini) -- dicatat sebagai next step, bukan silently
// unhandled.
func (h *handler) Create(c fiber.Ctx) error {
	res := helpers.NewResponse()
	memberID := middleware.MemberID(c)

	var body createOrderRequest
	if err := c.Bind().Body(&body); err != nil {
		return c.JSON(res.SetCode(100).SetMessage("invalid body"))
	}
	if body.BranchID == 0 || body.VisitPurposeID == 0 {
		return c.JSON(res.SetCode(100).SetMessage("branch_id and visit_purpose_id are required"))
	}
	if len(body.Items) == 0 {
		return c.JSON(res.SetCode(100).SetMessage("items cannot be empty"))
	}
	if body.PaymentMethodID == 0 {
		return c.JSON(res.SetCode(100).SetMessage("payment_method_id is required"))
	}

	ctx := c.Context()

	// Barrier heartbeat + jam operasional (2026-08-27) -- SENGAJA cuma di Create() (beneran
	// nyimpen order), BUKAN di Calculate() (preview keranjang, gak nyimpen apa-apa, gak ada
	// ruginya biar tetep bisa dilihat walau branch-nya offline/tutup). DUA-DUANYA harus true:
	//   - heartbeat.IsOnline() -- kalau POS branch ini offline (gak pernah/berhenti ngirim
	//     heartbeat, lihat SEND HEARTBEAT.md di posv1-laravel), gak ada worker yang bakal narik
	//     order ini (lihat PULL MOBILE ORDER.md) -- order bakal nyangkut selamanya kalau
	//     dibiarin kebuat.
	//   - branch.IsOpenNow() -- di luar jam operasional, sebelumnya cuma info di List
	//     (flag_status_store_open), sekarang JUGA jadi gerbang keras di sini -- gak masuk akal
	//     nerima order pas jam tutup walau kebetulan POS-nya masih hidup (mis. lupa dimatiin).
	// Dicek eksplisit terpisah (bukan 1 pesan gabungan) biar customer tau persis alasannya --
	// gak berguna dikasih pesan generic pas 2 kemungkinan beda ini butuh tindak lanjut beda
	// (nunggu buka vs coba lagi bentar lagi).
	if !branch.IsOpenNow(ctx, h.db, body.BranchID) {
		return c.JSON(res.SetCode(100).SetMessage("branch is closed (outside operational hours)"))
	}
	if !heartbeat.IsOnline(ctx, h.db, body.BranchID) {
		return c.JSON(res.SetCode(100).SetMessage("branch is offline, try again later"))
	}

	// Barrier sold out (2026-10-09) -- CUMA di Create(), BUKAN di Calculate() (lihat komentar
	// checkSoldOutItems()). item_ids yang dicek = SEMUA item_conv id yang diminta client
	// (body.Items[].MenuID), termasuk yang dari package/sub-item -- TAPI sold out cuma berlaku
	// level item UTAMA (bukan sub-item package, lihat migration 264/keputusan sesi).
	menuIDsForSoldOutCheck := make([]int64, 0, len(body.Items))
	for _, item := range body.Items {
		menuIDsForSoldOutCheck = append(menuIDsForSoldOutCheck, item.MenuID)
	}
	soldOutNames, err := checkSoldOutItems(ctx, h.db, int64(body.BranchID), menuIDsForSoldOutCheck)
	if err != nil {
		return c.JSON(res.SetCode(100).SetMessage("failed to check sold out status"))
	}
	if len(soldOutNames) > 0 {
		return c.JSON(res.SetCode(100).SetMessage("the following items are sold out: " + strings.Join(soldOutNames, ", ")))
	}

	calcResult, errMsg, err := calculateOrder(ctx, h.db, body.calculateRequest, memberID)
	if err != nil {
		return c.JSON(res.SetCode(100).SetMessage("failed to calculate order"))
	}
	if errMsg != "" {
		return c.JSON(res.SetCode(100).SetMessage(errMsg))
	}

	paymentMethod, err := pricing.ResolvePaymentMethod(ctx, h.db, body.PaymentMethodID, body.BranchID, body.VisitPurposeID)
	if err != nil {
		return c.JSON(res.SetCode(100).SetMessage("failed to fetch payment method data"))
	}
	if paymentMethod == nil {
		return c.JSON(res.SetCode(100).SetMessage("payment method not found / not applicable"))
	}

	var companyID *int
	var branchCode string
	if err := h.db.NewRaw(`SELECT company_id, COALESCE(code, '') FROM master_branch WHERE id = ?`, body.BranchID).Scan(ctx, &companyID, &branchCode); err != nil {
		return c.JSON(res.SetCode(100).SetMessage("branch not found"))
	}

	orderNumber, err := generateOrderNumber(ctx, branchCode)
	if err != nil {
		return c.JSON(res.SetCode(100).SetMessage("failed to generate order number"))
	}

	// WALLET_PAYMENT (type_id=5, paymentmethod.WalletPaymentMethodTypeID) -- jalur TERPISAH
	// TOTAL dari gateway (2026-10-01): settle INSTAN saat create (gak ada QR/polling), saldo
	// kepotong LANGSUNG, order langsung 'paid'. Barrier wajib login + saldo cukup dicek di SINI
	// (early-reject, di luar tx) -- re-check saldo final tetap dilakuin DI DALAM tx
	// (insertWalletPaidOrder()) buat nutup celah race 2 request bersamaan.
	if paymentMethod.IsWalletPayment() {
		if memberID == 0 {
			return c.JSON(res.SetCode(100).SetMessage("please login to use wallet payment"))
		}

		// Barrier PIN (2026-10-02): wajib & harus bener kalau WALLET_PAYMENT, karena motong saldo
		// langsung. Dicek SEBELUM saldo (gagal di hal yang lebih murah dulu).
		if body.Pin == "" {
			return c.JSON(res.SetCode(100).SetMessage("pin is required for wallet payment"))
		}
		pinValid, err := auth.VerifyMemberPin(ctx, h.db, memberID, body.Pin)
		if err != nil {
			return c.JSON(res.SetCode(100).SetMessage("failed to verify pin"))
		}
		if !pinValid {
			return c.JSON(res.SetCode(100).SetMessage("invalid pin"))
		}

		balance, err := getMemberBalance(ctx, h.db, memberID)
		if err != nil {
			return c.JSON(res.SetCode(100).SetMessage("failed to check wallet balance"))
		}
		totalBilling, err := decimal.NewFromString(calcResult.TotalBilling)
		if err != nil {
			return c.JSON(res.SetCode(100).SetMessage("failed to check wallet balance"))
		}
		if balance.LessThan(totalBilling) {
			return c.JSON(res.SetCode(100).SetMessage("insufficient balance"))
		}

		paymentNumber := generatePaymentNumber(branchCode)
		if err := insertWalletPaidOrder(ctx, h.db, orderNumber, paymentNumber, memberID, companyID, body, calcResult); err != nil {
			if errors.Is(err, errInsufficientBalance) {
				return c.JSON(res.SetCode(100).SetMessage("insufficient balance"))
			}
			return c.JSON(res.SetCode(100).SetMessage("failed to save order"))
		}

		return c.JSON(res.Success().SetData(createOrderResult{
			OrderNumber:    orderNumber,
			Status:         "paid",
			SubTotal:       calcResult.SubTotal,
			TotalTax:       calcResult.TotalTax,
			TotalDiscount:  calcResult.TotalDiscount,
			GrandTotal:     calcResult.GrandTotal,
			RoundingAmount: calcResult.RoundingAmount,
			TotalBilling:   calcResult.TotalBilling,
			Items:          calcResult.Items,
			Payment:        paymentInfo{Status: "paid"},
		}))
	}

	if err := insertOrder(ctx, h.db, orderNumber, memberID, companyID, body, calcResult); err != nil {
		return c.JSON(res.SetCode(100).SetMessage("failed to save order"))
	}

	payment := requestPaymentForOrder(ctx, h.db, orderNumber, body.BranchID, body.PaymentMethodID, paymentMethod.PaymentGatewayCode, calcResult.TotalBilling)

	return c.JSON(res.Success().SetData(createOrderResult{
		OrderNumber:    orderNumber,
		Status:         "pending",
		SubTotal:       calcResult.SubTotal,
		TotalTax:       calcResult.TotalTax,
		TotalDiscount:  calcResult.TotalDiscount,
		GrandTotal:     calcResult.GrandTotal,
		RoundingAmount: calcResult.RoundingAmount,
		TotalBilling:   calcResult.TotalBilling,
		Items:          calcResult.Items,
		Payment:        payment,
	}))
}

// insertOrder: 1 transaksi -- mb_order + mb_order_detail + mb_order_detail_package + (kalau ada
// promo bersyarat poin) baris redeem member_point_ledger. Kalau ada yang gagal di tengah, semua
// di-rollback (order gak boleh nyangkut separuh jadi, poin gak boleh kepotong kalau order-nya
// gagal ke-insert).
//
// memberID 0 (2026-09-22, PUBLIK -- gak login) DISIMPEN SEBAGAI NULL, BUKAN literal 0 -- 0 bukan
// id member yang valid, dan mb_order.member_id emang udah NULLABLE dari migration 208 (awalnya
// buat QR Order/tamu, sekarang juga kepake buat member app yang gak login). Konversi ke pointer
// di sini, boundary antara "gak ada member" (app-level) vs constraint DB.
func insertOrder(ctx context.Context, db *bun.DB, orderNumber string, memberID int64, companyID *int, body createOrderRequest, result *calculateResult) error {
	var memberIDParam *int64
	if memberID != 0 {
		memberIDParam = &memberID
	}
	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.NewRaw(`
			INSERT INTO mb_order (
				order_number, branch_id, member_id, visit_purpose_id, order_type, pax, status,
				order_fee, total_service_charge, delivery_cost,
				sub_total, total_discount, total_tax, grand_total, rounding_amount, total_billing, point_redeem_amount,
				flag_inclusive_tax, customer_phone_number, order_source, order_name
			) VALUES (?, ?, ?, ?, 'takeaway', NULL, 'pending', ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'mobile', ?)
		`, orderNumber, body.BranchID, memberIDParam, body.VisitPurposeID,
			result.OrderFee, result.TotalServiceCharge,
			result.SubTotal, result.TotalDiscount, result.TotalTax, result.GrandTotal, result.RoundingAmount, result.TotalBilling, result.PointRedeemAmount,
			result.FlagInclusiveTax, nullIfEmpty(body.CustomerPhoneNumber), nullIfEmpty(body.CustomerName),
		).Exec(ctx)
		if err != nil {
			return err
		}

		if err := insertOrderItems(ctx, tx, orderNumber, result); err != nil {
			return err
		}

		if result.PointRedeemAmount > 0 {
			if memberIDParam == nil {
				return fmt.Errorf("point-conditional promo requires member login")
			}
			if err := redeemMemberPoint(ctx, tx, *memberIDParam, body.BranchID, companyID, orderNumber, result.PointRedeemAmount); err != nil {
				return err
			}
		}

		return nil
	})
}

// redeemMemberPoint: potong poin member LANGSUNG pas order dibuat (bukan nunggu payment
// settlement -- lihat catatan migration 231/232 kenapa). Insert baris baru ke
// member_point_ledger, TIDAK ada validasi "saldo cukup/enggak" di sini -- itu udah dicek di
// calculateOrder() (min_point_amount vs memberPoint). Saldo BOLEH jadi negatif kalau ada race
// (2 order dibuat nyaris bersamaan, keduanya lolos validasi baca saldo yang sama) -- sengaja
// dibiarkan (bukan digagalkan) demi konsistensi: reservasi poin ini sendiri yang jadi
// pencegahnya buat order BERIKUTNYA (bakal baca saldo yang udah berkurang), bukan barrier
// tambahan yang bisa nge-block order yang SAAT INI lagi diproses.
func redeemMemberPoint(ctx context.Context, tx bun.Tx, memberID int64, branchID int, companyID *int, orderNumber string, amount float64) error {
	var currentBalance float64
	err := tx.NewRaw(`
		SELECT balance_after FROM member_point_ledger
		WHERE member_id = ? AND is_deleted = false
		ORDER BY created_at DESC, id DESC LIMIT 1
	`, memberID).Scan(ctx, &currentBalance)
	if err != nil && err != sql.ErrNoRows {
		return err
	}

	newBalance := currentBalance - amount
	_, err = tx.NewRaw(`
		INSERT INTO member_point_ledger
			(member_id, branch_id, transaction_type, reference_number, point_in, point_out, balance_after, company_id)
		VALUES (?, ?, 'redeem', ?, 0, ?, ?, ?)
	`, memberID, branchID, orderNumber, amount, newBalance, companyID).Exec(ctx)
	return err
}

// insertOrderItems: insert mb_order_detail + mb_order_detail_package buat semua item hasil
// calculateOrder() -- DIPISAH dari insertOrder() (2026-09-17) biar dipakai BARENG QR Order
// (insertQROrder(), order_qr_create_handler.go) tanpa duplikasi ~30 baris logic snapshot
// harga/pajak yang sama persis. Header mb_order-nya beda (member vs tamu), tapi detail item-nya
// SELALU sama bentuknya -- satu tempat nulis, siapa pun pemanggilnya.
func insertOrderItems(ctx context.Context, tx bun.Tx, orderNumber string, result *calculateResult) error {
	for _, item := range result.Items {
		detailULID := generateULID()
		_, err := tx.NewRaw(`
			INSERT INTO mb_order_detail (
				ulid, order_number, pricelist_detail_id, menu_id, category_id, subcategory_id,
				qty, flag_inclusive_tax, price, tax_id, tax_type, tax_rate, tax_amount,
				net_price, dpp, promo_id, discount_percent, discount_amount, total, notes,
				service_charge_id, service_charge_rate, service_charge_amount
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, detailULID, orderNumber, item.PricelistDetailID, item.MenuID, item.CategoryID, item.SubcategoryID,
			item.Qty, result.FlagInclusiveTax, item.Price, item.TaxID, nullIfEmpty(item.TaxType), taxRateOrZero(item.TaxRate), item.TaxAmount,
			item.NetPrice, item.DPP, item.PromoID, item.DiscountPercent, item.DiscountAmount, item.Total, nullIfEmpty(item.Notes),
			item.ServiceChargeID, taxRateOrZero(item.ServiceChargeRate), item.ServiceChargeAmount,
		).Exec(ctx)
		if err != nil {
			return err
		}

		for _, pkg := range item.Packages {
			_, err := tx.NewRaw(`
				INSERT INTO mb_order_detail_package (
					ulid, mb_order_detail_ulid, menu_package_id, menu_id, category_id, subcategory_id,
					qty, flag_inclusive_tax, price, tax_id, tax_type, tax_rate, tax_amount,
					net_price, dpp, total, notes,
					service_charge_id, service_charge_rate, service_charge_amount
				) VALUES (?, ?, ?, ?, NULL, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)
			`, generateULID(), detailULID, pkg.MenuPackageID, pkg.ItemID,
				pkg.Qty, result.FlagInclusiveTax, pkg.Price, pkg.TaxID, nullIfEmpty(pkg.TaxType), taxRateOrZero(pkg.TaxRate), pkg.TaxAmount,
				pkg.NetPrice, pkg.DPP, pkg.Total,
				pkg.ServiceChargeID, taxRateOrZero(pkg.ServiceChargeRate), pkg.ServiceChargeAmount,
			).Exec(ctx)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// requestPaymentForOrder: insert mb_order_payment_request SEBELUM manggil service payment
// (status 'pending' dulu), baru manggil -- mirror PERSIS pola Kiosk POS
// (App\Services\PaymentGatewayServices::RequestPayment(), lihat
// sudopos/posv1-laravel/DOKUMENTASI API/KIOSK/KIOSK PAYMENT REQUEST.md): kalau ternyata gagal,
// baris di-update jadi 'failed', BUKAN dibiarin nyangkut 'pending' palsu. Gagal request payment
// TIDAK membatalkan order yang udah ke-insert -- order tetap valid, cuma responsenya kasih tau
// payment-nya gagal (client bisa coba lagi lewat mekanisme retry yang belum dibangun).
func requestPaymentForOrder(ctx context.Context, db *bun.DB, orderNumber string, branchID int, paymentMethodID int64, gatewayCode string, totalBillingStr string) paymentInfo {
	amountFloat, _ := strconv.ParseFloat(totalBillingStr, 64)
	amountInt := int64(math.Round(amountFloat))

	_, err := db.NewRaw(`
		INSERT INTO mb_order_payment_request (order_id, order_number, payment_method_id, amount, status)
		VALUES (?, ?, ?, ?, 'pending')
	`, orderNumber, orderNumber, paymentMethodID, totalBillingStr).Exec(ctx)
	if err != nil {
		reason := "failed to save payment attempt"
		return paymentInfo{Status: "failed", FailureReason: &reason}
	}

	gatewayResp, err := requestQrisPayment(ctx, orderNumber, gatewayCode, amountInt, branchID)
	if err != nil {
		reason := err.Error()
		_, _ = db.NewRaw(`UPDATE mb_order_payment_request SET status = 'failed', updated_at = now() WHERE order_id = ?`, orderNumber).Exec(ctx)
		return paymentInfo{Status: "failed", FailureReason: &reason}
	}

	_, _ = db.NewRaw(`
		UPDATE mb_order_payment_request SET expired_at = ?, updated_at = now() WHERE order_id = ?
	`, gatewayResp.ExpiredAt, orderNumber).Exec(ctx)

	return paymentInfo{
		Status:         "pending",
		VendorQRString: gatewayResp.VendorQRString,
		VendorQRURL:    gatewayResp.VendorQRURL,
		ExpiredAt:      gatewayResp.ExpiredAt,
	}
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// taxRateOrZero: mb_order_detail(_package).tax_rate itu NOT NULL DEFAULT 0 di DB, TAPI
// pricing.ResolveItemTax() sengaja balikin nil buat item/sub-item yang gak kena pajak (nil di
// situ punya makna sendiri di level API -- "emang gak ada pajak", beda dari "0.00" yang bisa
// disalahartikan "kena pajak tapi rate-nya 0%"). JANGAN "benerin" ResolveItemTax()/CalculateLine()
// biar balikin "0.00" -- itu bakal ngerusak makna nil yang emang sengaja di response
// Calculate()/menu-tree. Konversi nil->0.00 cukup di titik INSERT ini doang, boundary antara
// makna app-level (nullable) dan constraint DB-level (NOT NULL).
func taxRateOrZero(rate *string) string {
	if rate == nil {
		return "0.00"
	}
	return *rate
}
