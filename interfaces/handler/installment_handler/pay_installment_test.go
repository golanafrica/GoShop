package installmenthandler_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	installmentusecase "Goshop/application/usecase/installment_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	installmenthandler "Goshop/interfaces/handler/installment_handler"
	"Goshop/interfaces/middl"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type payInstProcessPaymentUC struct {
	calls   int
	lastReq installmentusecase.ProcessPaymentRequest
	err     error
}

func (m *payInstProcessPaymentUC) Execute(_ context.Context, req installmentusecase.ProcessPaymentRequest) error {
	m.calls++
	m.lastReq = req
	return m.err
}

func newPayInstRequest(orderID string, shopID uuid.UUID, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/orders/"+orderID+"/installments/pay", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("order_id", orderID)

	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	ctx = tenant.WithTenant(ctx, &entity.Shop{ID: shopID})
	return req.WithContext(ctx)
}

func TestInstallmentHandler_PayInstallment_SuccessAndValidation(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New().String()

	t.Run("success", func(t *testing.T) {
		uc := &payInstProcessPaymentUC{}
		h := installmenthandler.NewInstallmentHandler(nil, nil, nil, nil, nil).
			WithProcessInstallmentPaymentUC(uc)

		body := `{"tranche_num": 1, "payment_ref": "PAY-REF-001", "amount_cents": 5000}`
		req := newPayInstRequest(orderID, shopID, body)
		rec := httptest.NewRecorder()

		middl.ErrorHandler(h.PayInstallment)(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, 1, uc.calls)
		require.Equal(t, orderID, uc.lastReq.OrderID)
		require.Equal(t, shopID.String(), uc.lastReq.ShopID)
		require.Equal(t, 1, uc.lastReq.TrancheNum)
		require.Equal(t, "PAY-REF-001", uc.lastReq.PaymentRef)
		require.Equal(t, int64(5000), uc.lastReq.AmountCents)
	})

	t.Run("unavailable when usecase is nil", func(t *testing.T) {
		h := installmenthandler.NewInstallmentHandler(nil, nil, nil, nil, nil)

		body := `{"tranche_num": 1, "payment_ref": "PAY-REF-001", "amount_cents": 5000}`
		req := newPayInstRequest(orderID, shopID, body)
		rec := httptest.NewRecorder()

		middl.ErrorHandler(h.PayInstallment)(rec, req)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})

	invalidCases := []struct {
		name string
		body string
	}{
		{
			name: "amount_cents <= 0",
			body: `{"tranche_num": 1, "payment_ref": "PAY-REF-001", "amount_cents": 0}`,
		},
		{
			name: "tranche_num <= 0",
			body: `{"tranche_num": 0, "payment_ref": "PAY-REF-001", "amount_cents": 5000}`,
		},
		{
			name: "empty payment_ref",
			body: `{"tranche_num": 1, "payment_ref": "", "amount_cents": 5000}`,
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			uc := &payInstProcessPaymentUC{}
			h := installmenthandler.NewInstallmentHandler(nil, nil, nil, nil, nil).
				WithProcessInstallmentPaymentUC(uc)

			req := newPayInstRequest(orderID, shopID, tc.body)
			rec := httptest.NewRecorder()

			middl.ErrorHandler(h.PayInstallment)(rec, req)

			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Equal(t, 0, uc.calls)
		})
	}
}
