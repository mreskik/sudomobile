package topup

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"sudomobile/backend/gatewayclient"
)

// createQrisRequest/paymentGatewayResponse/paymentGatewayEnvelope -- mirror PERSIS DTO service
// `sudopayment`, SAMA seperti order/payment_gateway_client.go. Duplikasi sengaja (bukan diekstrak jadi
// shared package) -- konsisten sama pola project ini sejauh ini, tiap module order/topup megang
// client-nya sendiri-sendiri.
type createQrisRequest struct {
	OrderID            string `json:"order_id"`
	PaymentGatewayCode string `json:"payment_gateway_code"`
	Amount             int64  `json:"amount"`
	BranchID           *int64 `json:"branch_id"`
}

type paymentGatewayResponse struct {
	OrderID            string  `json:"order_id"`
	PaymentGatewayCode string  `json:"payment_gateway_code"`
	Provider           string  `json:"provider"`
	Channel            string  `json:"channel"`
	Amount             string  `json:"amount"`
	Status             string  `json:"status"`
	VendorQRString     *string `json:"vendor_qr_string"`
	VendorQRURL        *string `json:"vendor_qr_url"`
	VendorVA           *string `json:"vendor_va"`
	ExpiredAt          *string `json:"expired_at"`
	SettlementAt       *string `json:"settlement_at"`
}

type paymentGatewayEnvelope struct {
	Code    int                    `json:"code"`
	Message string                 `json:"message"`
	Data    paymentGatewayResponse `json:"data"`
}

// requestQrisPayment: proxy ke POST {PAYMENT_GATEWAY_ENDPOINT}/payment-gateway/qris -- order_id
// di sini diisi reference_number top-up (bukan order_number), service `sudopayment` gak beda-bedain,
// cuma butuh id unik buat identifikasi transaksi.
func requestQrisPayment(ctx context.Context, referenceNumber, paymentGatewayCode string, amount int64, branchID int64) (*paymentGatewayResponse, error) {
	body, err := json.Marshal(createQrisRequest{
		OrderID:            referenceNumber,
		PaymentGatewayCode: paymentGatewayCode,
		Amount:             amount,
		BranchID:           &branchID,
	})
	if err != nil {
		return nil, err
	}

	respBody, err := gatewayclient.Call(ctx, http.MethodPost, "/payment-gateway/qris", body)
	if err != nil {
		return nil, err
	}

	var envelope paymentGatewayEnvelope
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return nil, fmt.Errorf("invalid response from payment service: %w", err)
	}
	if envelope.Code != 0 {
		return nil, fmt.Errorf("service payment: %s", envelope.Message)
	}

	return &envelope.Data, nil
}

// getPaymentGatewayStatus: proxy ke GET {PAYMENT_GATEWAY_ENDPOINT}/payment-gateway/{order_id} --
// live-check status transaksi, dipoll sambil QR ditampilin ke customer.
func getPaymentGatewayStatus(ctx context.Context, referenceNumber string) (*paymentGatewayResponse, error) {
	respBody, err := gatewayclient.Call(ctx, http.MethodGet, "/payment-gateway/"+referenceNumber, nil)
	if err != nil {
		return nil, err
	}

	var envelope paymentGatewayEnvelope
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return nil, fmt.Errorf("invalid response from payment service: %w", err)
	}
	if envelope.Code != 0 {
		return nil, fmt.Errorf("service payment: %s", envelope.Message)
	}

	return &envelope.Data, nil
}

// cancelPaymentGateway: proxy ke POST {PAYMENT_GATEWAY_ENDPOINT}/payment-gateway/{order_id}/cancel
// -- dipakai fallback expired (mirror pola CheckStatus() sudobridge: expired_at lokal lewat tapi
// gateway masih 'pending' -- webhook mungkin gak akan pernah nyampe, cancel eksplisit ke gateway).
func cancelPaymentGateway(ctx context.Context, referenceNumber string) error {
	respBody, err := gatewayclient.Call(ctx, http.MethodPost, "/payment-gateway/"+referenceNumber+"/cancel", nil)
	if err != nil {
		return err
	}

	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(respBody, &envelope); err != nil {
		return fmt.Errorf("invalid response from payment service: %w", err)
	}
	if envelope.Code != 0 {
		return fmt.Errorf("service payment: %s", envelope.Message)
	}
	return nil
}
