package paymenthandler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type legacyRefundCreationHTTP struct {
	calls int
}

func (m *legacyRefundCreationHTTP) Execute(context.Context, *paymentdto.RefundPaymentRequest) (*paymentdto.PaymentResponse, error) {
	m.calls++
	return nil, nil
}

type ownerRefundCreationHTTP struct {
	legacyRefundCreationHTTP
	ownerCalls int
	ownerID uuid.UUID
	paymentID string
	err error
}

func (m *ownerRefundCreationHTTP) ExecuteByOwner(_ context.Context, req *paymentdto.RefundPaymentRequest, ownerID uuid.UUID) (*paymentdto.PaymentResponse, error) {
	m.ownerCalls++
	m.ownerID = ownerID
	m.paymentID = req.PaymentID
	if m.err != nil {
		return nil, m.err
	}
	return &paymentdto.PaymentResponse{RefundRequestStatus: entity.PaymentRefundRequested}, nil
}

func TestRefundCreationHTTPRequiresAuthenticatedOwnerCapability(t *testing.T) {
	owner := uuid.New()
	paymentID := uuid.NewString()
	legacy := &legacyRefundCreationHTTP{}
	secured := &ownerRefundCreationHTTP{}
	for _, tc := range []struct {
		name string
		actor string
		uc RefundPaymentUseCaseInterface
		ownerErr error
		status int
	}{
		{"no actor", "", secured, nil, http.StatusUnauthorized},
		{"invalid actor", "invalid", secured, nil, http.StatusUnauthorized},
		{"legacy capability", owner.String(), legacy, nil, http.StatusServiceUnavailable},
		{"not current owner", owner.String(), secured, repository.ErrRefundOwnerRequired, http.StatusForbidden},
		{"authenticated owner", owner.String(), secured, nil, http.StatusAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secured.err = tc.ownerErr
			h := NewPaymentHandler(nil, nil, nil, tc.uc, nil)
			route := chi.NewRouteContext()
			route.URLParams.Add("id", paymentID)
			req := httptest.NewRequest(http.MethodPost, "/payments/"+paymentID+"/refund",
				strings.NewReader(`{"idempotency_key":"`+uuid.NewString()+`","owner_id":"`+uuid.NewString()+`"}`))
			ctx := context.WithValue(req.Context(), chi.RouteCtxKey, route)
			if tc.actor != "" {
				ctx = utils.WithUserID(ctx, tc.actor)
			}
			w := httptest.NewRecorder()
			err := h.RefundPayment(w, req.WithContext(ctx))
			if tc.status == http.StatusAccepted {
				require.NoError(t, err)
				require.Equal(t, tc.status, w.Code)
			} else {
				var appErr *utils.AppError
				require.ErrorAs(t, err, &appErr)
				require.Equal(t, tc.status, appErr.Status)
			}
		})
	}
	require.Zero(t, legacy.calls)
	require.Zero(t, secured.calls)
	require.Equal(t, 2, secured.ownerCalls)
	require.Equal(t, owner, secured.ownerID)
	require.Equal(t, paymentID, secured.paymentID)
}
