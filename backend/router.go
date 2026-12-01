package backend

import (
	"sudomobile/backend/config"
	"sudomobile/backend/middleware"
	"sudomobile/backend/modules/account"
	"sudomobile/backend/modules/auth"
	"sudomobile/backend/modules/banner"
	"sudomobile/backend/modules/bestseller"
	"sudomobile/backend/modules/branch"
	"sudomobile/backend/modules/brand"
	"sudomobile/backend/modules/order"
	"sudomobile/backend/modules/paymentmethod"
	"sudomobile/backend/modules/promo"
	"sudomobile/backend/modules/topup"
	"sudomobile/backend/modules/visitpurpose"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/static"
)

// RegisterRoutes: semua endpoint customer mobile app nempel di sini. Beda dari sudobridge
// (/pos/*, BranchTokenAuth per-device), semua route di sini scoped ke 1 customer
// (master_member), auth-nya middleware.Auth (session token hasil Register/LoginOTP/LoginPin).
func RegisterRoutes(app *fiber.App) {
	// CORS dipasang GLOBAL di app (bukan di-scope ke grup /api doang) -- nyakup SEMUA route
	// termasuk /storage/* (static file foto profil) juga, gak cuma /api/*. Dipasang paling
	// awal sebelum apapun -- preflight request (OPTIONS) dari browser gak bakal nyertain header
	// custom (X-App-Setting/Authorization), jadi CORS-nya harus udah jawab duluan sebelum
	// request itu sempat ditolak middleware lain manapun. Config disamain sama konvensi
	// sudocore2 (backend/routes/backend_routes.go): buka semua origin, gak pakai credentials
	// (cookie/session browser) -- auth-nya lewat Bearer token di header, bukan cookie, jadi
	// AllowCredentials gak relevan di sini.
	//
	// AllowOrigins di Fiber v3 formatnya []string (beda dari v2 yang string tunggal
	// "*" dipisah koma) -- "*" di elemen manapun berarti semua origin diizinkan.
	app.Use(cors.New(cors.Config{
		AllowOrigins:     []string{"*"},
		AllowCredentials: false,
	}))

	// AppSetting wajib di semua route termasuk /api/auth/* (belum login pun app-nya tetep
	// harus ngirim header X-App-Setting, itu app config bukan identitas customer). Lihat
	// middleware/app_setting.go.
	root := app.Group("/api", middleware.AppSetting(config.DB, config.AppSettingKey))

	authHandler := auth.NewHandler(config.DB)
	authRouter := root.Group("/auth")
	authRouter.Post("/check_number", authHandler.CheckNumber)
	authRouter.Post("/request_otp", authHandler.RequestOTP)
	authRouter.Post("/register", authHandler.Register)
	// BARU (2026-09-23) -- versi Register TANPA OTP, lihat documentation/sudomobile/DOKUMENTASI API/MOBILE/AUTH/REGISTER
	// NO OTP.md. Publik, TANPA guard tambahan (Turnstile/captcha direncanain, belum dipasang).
	authRouter.Post("/register-no-otp", authHandler.RegisterNoOTP)
	authRouter.Post("/login_otp", authHandler.LoginOTP)
	authRouter.Post("/login_pin", authHandler.LoginPin)
	authRouter.Post("/pin/reset", authHandler.ResetPin)

	// PUBLIK -- splash/login-sheet ditampilin sebelum member login, jadi endpoint ini gak
	// boleh Protected. Scoping brand dari X-App-Setting (middleware.BrandID), bukan
	// Authorization.
	bannerHandler := banner.NewHandler(config.DB)
	root.Get("/banner", bannerHandler.GetBanners)

	// PUBLIK -- daftar branch yang nerima online order lewat mobile, dipakai buat misal milih
	// lokasi pickup sebelum login. Gak di-scope brand_id (2026-08-24, konfirmasi eksplisit).
	branchHandler := branch.NewHandler(config.DB)
	root.Get("/branch", branchHandler.GetList)

	// PUBLIK -- id+name brand aktif langsung dari X-App-Setting (middleware.BrandID), gak perlu
	// mobile app hardcode nama brand sendiri (mis. buat header/splash screen).
	brandHandler := brand.NewHandler(config.DB)
	root.Get("/brand/default", brandHandler.GetDefault)

	// PUBLIK -- daftar visit purpose yang dibolehin muncul di mobile customer app buat 1
	// branch (branch_id eksplisit di URL, konfirmasi 2026-08-24) -- filter
	// flag_mobile_customer, mirror Kiosk POS tapi flag beda & branch_id gak implisit.
	visitPurposeHandler := visitpurpose.NewHandler(config.DB)
	root.Get("/branch/:branch_id/visit-purpose", visitPurposeHandler.GetList)
	root.Get("/branch/:branch_id/visit-purpose/:visit_purpose_id", visitPurposeHandler.GetDetail)

	// PUBLIK, Authorization OPSIONAL (middleware.OptionalAuth, 2026-10-01) -- daftar payment
	// method yang bisa dipakai buat 1 branch+visit_purpose (gateway-only, konfirmasi 2026-08-24).
	// Nested di bawah visit-purpose karena scoping-nya sama. OptionalAuth dipasang KHUSUS buat
	// WALLET_PAYMENT (type_id=5) -- kalau token dikirim & valid, item itu dapat member_name+saldo
	// (wallet_information), kalau enggak (gak ada token / invalid / expired) dapat "need login".
	// Payment method lain gak kepengaruh middleware ini sama sekali. Lihat enrichWalletInfo()
	// (paymentmethod_handler.go).
	paymentMethodHandler := paymentmethod.NewHandler(config.DB)
	root.Get("/branch/:branch_id/visit-purpose/:visit_purpose_id/payment-method", middleware.OptionalAuth(config.DB), paymentMethodHandler.GetList)

	// PUBLIK -- best seller, sumber data mb_order/mb_order_detail DOANG (bukan gabung POS,
	// 2026-08-25 konfirmasi eksplisit), 30 hari terakhir, cuma order status='paid'. 3 endpoint
	// beda scope -- makin sempit scope-nya, makin lengkap datanya (harga cuma ada di scope
	// branch+visit_purpose, karena menu_template_id baru deterministik di situ). Lihat
	// documentation/sudomobile/DOKUMENTASI API/MOBILE/MENU/GET BEST SELLER.md.
	bestSellerHandler := bestseller.NewHandler(config.DB)
	root.Get("/menu/best-seller", bestSellerHandler.GetGlobal)
	root.Get("/branch/:branch_id/best-seller", bestSellerHandler.GetByBranch)
	root.Get("/branch/:branch_id/visit-purpose/:visit_purpose_id/best-seller", bestSellerHandler.GetByVisitPurpose)

	// PROTECTED -- daftar promo yang eligible buat 1 branch+visit_purpose+member yang login
	// (filter member_type butuh identitas member). Nested di bawah visit-purpose, sama alasan
	// scoping kayak payment-method. Lihat documentation/sudomobile/DOKUMENTASI API/MOBILE/ORDER/KETENTUAN PROMO.md.
	promoHandler := promo.NewHandler(config.DB)
	promoRouter := root.Group("/branch/:branch_id/visit-purpose/:visit_purpose_id/promo", middleware.Auth(config.DB))
	promoRouter.Get("", promoHandler.GetList)

	// PROTECTED -- wajib session token (middleware.Auth), member_id diambil dari situ.
	protectedAuthRouter := root.Group("/auth", middleware.Auth(config.DB))
	protectedAuthRouter.Post("/pin/create", authHandler.CreatePin)
	protectedAuthRouter.Post("/pin/change", authHandler.ChangePin)
	protectedAuthRouter.Post("/logout", authHandler.Logout)

	// PUBLIK (2026-09-22, digeser dari protected -- konfirmasi eksplisit) -- Authorization
	// TIDAK WAJIB lagi di 5 endpoint order (Calculate/Create/GetDetail/CancelOrder/
	// CheckPaymentStatus), X-App-Setting TETAP wajib (itu identitas tenant/database, bukan
	// identitas customer). order_number ITU SENDIRI jadi "kunci akses" buat GetDetail/Cancel/
	// CheckPaymentStatus -- siapa pun yang tau/pegang nomornya berhak akses, TIDAK ada validasi
	// kepemilikan member tambahan (lihat isMemberOwner() yang DIHAPUS pemakaiannya di 3 handler
	// itu). Kalau member TETAP login (token dikirim), middleware.MemberID(c) tetap keisi normal
	// dan mb_order.member_id ikut kesimpen -- publik di sini artinya "boleh tanpa login", BUKAN
	// "gak pernah pakai login". use_promo_ids DITOLAK kalau member_id kosong (gak login) --
	// promo butuh identitas member buat validasi tipe/poin, sama pola QR Order.
	//
	// Cuma GetHistory yang TETAP wajib login (grup terpisah di bawah) -- basis datanya
	// member_id, gak ada cara nampilin "riwayat" tanpa identitas.
	// middleware.OptionalAuth (BARU 2026-09-23, fix gap) -- Auth biasa GAK dipasang di sini
	// (dia hard-reject kalau token kosong/invalid, gak cocok buat grup publik ini), tapi kalau
	// TANPA middleware sama sekali, locals member_id gak PERNAH keisi walau token valid
	// dikirim -- MemberID(c) selalu balik 0, mb_order.member_id gak pernah kesimpen, DAN guard
	// promo di atas selalu nolak walau beneran login. OptionalAuth nyoba resolve token KALAU
	// ADA, tapi gak nolak request kalau kosong/invalid (beda dari Auth).
	orderHandler := order.NewHandler(config.DB)
	orderPublicRouter := root.Group("/order", middleware.OptionalAuth(config.DB))
	orderPublicRouter.Post("/calculate", orderHandler.Calculate)
	// PUBLIK -- save order beneran (insert mb_order*) + trigger payment gateway (service
	// `sudopayment`, dev/sudopayment/) dalam 1 call. Lihat documentation/sudomobile/DOKUMENTASI API/MOBILE/ORDER/CREATE ORDER.md.
	orderPublicRouter.Post("/create-order", orderHandler.Create)
	// PUBLIK -- polling status pembayaran (live-check ke service `sudopayment`), finalisasi
	// mb_order_payment pas settlement, sinkronin mb_order.status pas expired. Lihat
	// documentation/sudomobile/DOKUMENTASI API/MOBILE/ORDER/PAYMENT STATUS.md.
	orderPublicRouter.Get("/:order_number/payment-status", orderHandler.CheckPaymentStatus)
	// PUBLIK -- batalin order SEBELUM bayar (race-guard aware, lihat DOKUMENTASI
	// API/MOBILE/ORDER/CANCEL ORDER.md).
	orderPublicRouter.Post("/:order_number/cancel", orderHandler.CancelOrder)

	// PROTECTED -- riwayat order milik member yang login, satu-satunya endpoint /order yang
	// TETAP wajib Authorization. Grup TERPISAH dari orderPublicRouter di atas (bukan sub-route
	// grup yang sama) -- middleware.Auth scoped ke grup Go ini doang, gak bocor ke prefix /order
	// lain (beda dari middleware.AppSetting yang dipasang di app.Group("/api") level root app).
	// Lihat documentation/sudomobile/DOKUMENTASI API/MOBILE/ORDER/ORDER HISTORY.md.
	//
	// BUG FIX (2026-09-23): route ini WAJIB didaftarkan SEBELUM "/:order_number" (GetDetail) di
	// bawah -- keduanya sama-sama match GET /api/order/history (order_number="history" jadi
	// kandidat valid buat pola dinamis itu). Fiber v3 mencocokkan berdasarkan URUTAN PENDAFTARAN
	// GLOBAL di app (BUKAN per-grup Go) -- kalau kebalik (GetDetail lebih dulu), semua request ke
	// /order/history KETANGKEP GetDetail duluan (query WHERE order_number='history', gak pernah
	// ketemu) -- GetHistory gak PERNAH kepanggil sama sekali, ketauan dari response asli
	// {"code":100,"message":"order tidak ditemukan"} (pesan itu cuma ada di GetDetail, GetHistory
	// gak pernah punya pesan itu). Sama pola kayak yang udah diwaspadai di komentar
	// "/balance/topup/history" vs "/:reference_number/status" di bawah -- di sini kelewat karena
	// 2 route-nya didaftarkan di 2 grup Go terpisah (orderPublicRouter vs orderProtectedRouter),
	// bukan di 1 blok kode yang sama, jadi gak kena ke pola yang udah diwaspadai itu.
	orderProtectedRouter := root.Group("/order", middleware.Auth(config.DB))
	orderProtectedRouter.Get("/history", orderHandler.GetHistory)

	// PUBLIK -- detail lengkap 1 order (breakdown item + QR ulang kalau masih pending). Lihat
	// documentation/sudomobile/DOKUMENTASI API/MOBILE/ORDER/ORDER DETAIL.md. SENGAJA didaftarkan PALING TERAKHIR di antara
	// route /order (setelah /history di atas) -- ini route paling generik ("/:order_number" match
	// APA PUN 1 segment, termasuk "history"), jadi harus kalah prioritas dari semua route statis
	// /order lain.
	orderPublicRouter.Get("/:order_number", orderHandler.GetDetail)

	// PROTECTED -- profil akun customer yang lagi login.
	accountHandler := account.NewHandler(config.DB)
	accountRouter := root.Group("/account", middleware.Auth(config.DB))
	accountRouter.Get("/me", accountHandler.Me)
	accountRouter.Put("/me", accountHandler.UpdateMe)
	accountRouter.Get("/balance", accountHandler.Balance)
	accountRouter.Get("/balance/history", accountHandler.BalanceHistory)
	accountRouter.Get("/point", accountHandler.Point)
	accountRouter.Get("/point/history", accountHandler.PointHistory)
	accountRouter.Get("/tier-list", accountHandler.TierList)
	accountRouter.Post("/photo", accountHandler.UpdatePhoto)
	accountRouter.Get("/tier-spending", accountHandler.TierSpending)

	// TOPUP -- top-up saldo dompet member, SELALU wajib login (beda dari /order yang sekarang
	// publik) -- gak ada skenario "top-up tanpa identitas". SELALU lewat payment gateway (gak
	// ada jalur tunai kayak Kiosk/POS, customer app gak pernah pegang uang fisik). Reuse
	// GET PAYMENT METHOD LIST.md yang sudah ada buat resolve payment_gateway_code (gak ada
	// endpoint list terpisah, disepakati eksplisit). Lihat documentation/sudomobile/DOKUMENTASI API/MOBILE/ACCOUNT/TOP UP/
	// (CREATE.md, CHECK STATUS.md, HISTORY.md).
	topupHandler := topup.NewHandler(config.DB)
	accountRouter.Post("/balance/topup", topupHandler.Create)
	// history didaftarkan SEBELUM /:reference_number/status -- kalau kebalik, path ini bakal
	// ketangkep sama route dinamis itu duluan (reference_number="history"), sama pola kayak
	// brand dropdown (lihat catatan di blok company/brand routes sudocore2).
	accountRouter.Get("/balance/topup/history", topupHandler.History)
	accountRouter.Get("/balance/topup/:reference_number/status", topupHandler.CheckStatus)

	// QR ORDER -- SENGAJA di luar group `root` (gak lewat middleware.AppSetting sama sekali,
	// keputusan sesi 2026-09-17). Identitas tenant/branch/visit-purpose gantiin X-App-Setting
	// lewat 4 query param (db_code/company_code/branch_code/visit_purpose_code, WAJIB di semua
	// endpoint QR Order, lihat modules/qrorder/context.go), bukan header terenkripsi. Publik
	// total -- gak ada Authorization juga, customer-nya TAMU (bukan member). Lihat DOKUMENTASI
	// API/QR ORDER/KETENTUAN QR ORDER.md.
	// PENTING: prefix-nya SENGAJA "/qr-order" (BUKAN "/api/qr-order") -- middleware.AppSetting
	// di atas didaftarin via app.Group("/api", ...), yang di Fiber v3 nge-Use() SEMUA path yang
	// DIAWALI "/api" (prefix match di level app, bukan di-scope ke grup Go-nya doang) -- kepentok
	// beneran pas testing live (2026-09-17): "/api/qr-order/create-order" tetep ketangkep
	// AppSetting walau didaftarin lewat group terpisah, balikin "X-App-Setting wajib diisi" ke
	// SEMUA request QR Order. Pindah prefix ke "/qr-order" (di luar "/api" sama sekali) itu yang
	// beneran lepas dari middleware itu, dites & kebukti jalan.
	qrOrderHandler := order.NewQRHandler(config.DB)
	// db_code (kode tenant) WAJIB dan divalidasi di middleware.QRTenant sebelum handler; salah/kosong = error
	qrOrderRouter := app.Group("/qr-order", middleware.QRTenant())
	qrOrderRouter.Post("/create-order", qrOrderHandler.Create)
	// Polling status pembayaran (sambil QR ditampilin) -- REUSE SyncPaymentStatus() yang sama
	// dipakai member app, "kepemilikan"-nya dicek dari branch (4 kode), bukan member/token. Lihat
	// documentation/sudomobile/DOKUMENTASI API/MOBILE/ORDER/PAYMENT STATUS.md.
	qrOrderRouter.Get("/order/:order_number/payment-status", qrOrderHandler.PaymentStatus)
	// Preview harga/pajak sebelum submit -- REUSE calculateOrder() yang sama dipakai Create().
	// Lihat documentation/sudomobile/DOKUMENTASI API/MOBILE/ORDER/CALCULATE.md.
	qrOrderRouter.Post("/calculate", qrOrderHandler.Calculate)
	// Struk lengkap (breakdown item + status bayar live-synced + QR ulang kalau masih pending) --
	// REUSE resolveOrderDetailCore() yang sama dipakai GetDetail() member app. Lihat DOKUMENTASI
	// API/QR ORDER/ORDER DETAIL.md.
	qrOrderRouter.Get("/order/:order_number", qrOrderHandler.GetDetail)
	// List promo publik (flag_required_member=false doang) -- lihat documentation/sudomobile/DOKUMENTASI API/QR ORDER/
	// GET LIST PROMO.md.
	qrOrderRouter.Get("/promo", qrOrderHandler.GetListPromo)

	// Pohon menu + harga + pajak + package -- REUSE resolveVisitPurposeDetail() yang sama dipakai
	// member app (branch_id/visit_purpose_id dari 4 kode, bukan path). Lihat documentation/sudomobile/DOKUMENTASI API/QR
	// ORDER/GET VISIT PURPOSE DETAIL.md.
	qrVisitPurposeHandler := visitpurpose.NewQRHandler(config.DB)
	qrOrderRouter.Get("/visit-purpose/detail", qrVisitPurposeHandler.GetDetail)
	// Daftar visit purpose 1 branch (2026-09-18) -- LEBIH DIKIT dari 4 kode (cuma db_code+
	// company_code+branch_code, lewat qrorder.ResolveBranch()), dipakai customer NEMUIN
	// visit_purpose_code SEBELUM lanjut ke endpoint lain manapun. Lihat documentation/sudomobile/DOKUMENTASI API/QR
	// ORDER/GET VISIT PURPOSE LIST.md.
	qrOrderRouter.Get("/visit-purpose/list", qrVisitPurposeHandler.GetList)

	// Daftar payment method (gateway-only, scope branch+visit_purpose) -- REUSE
	// resolvePaymentMethodList() yang sama dipakai member app. Lihat documentation/sudomobile/DOKUMENTASI API/QR ORDER/GET
	// PAYMENT METHOD LIST.md.
	qrPaymentMethodHandler := paymentmethod.NewQRHandler(config.DB)
	qrOrderRouter.Get("/payment-method", qrPaymentMethodHandler.GetList)

	// Daftar branch 1 company (2026-09-18) -- CUMA db_code+company_code (qrorder.ResolveCompany()),
	// dipakai customer NEMUIN branch_code SEBELUM Get Visit Purpose List di atas -- 2 endpoint ini
	// bareng-bareng bikin alur "scan QR company -> pilih branch -> pilih visit purpose" buat QR
	// yang gak encode branch/visit purpose spesifik. Lihat documentation/sudomobile/DOKUMENTASI API/QR ORDER/GET BRANCH
	// LIST.md.
	qrBranchHandler := branch.NewQRHandler(config.DB)
	qrOrderRouter.Get("/branch-list", qrBranchHandler.GetList)

	// Static file serving -- root-nya config.StoragePath (default "./storage" folder sendiri,
	// atau di-mount ke storage sudocore2 langsung lewat env STORAGE_PATH, lihat
	// backend/config/storage.go). Path-nya harus tetep match savePhoto() di
	// modules/account/photo_handler.go.
	app.Get("/storage/*", static.New(config.StoragePath))
}
