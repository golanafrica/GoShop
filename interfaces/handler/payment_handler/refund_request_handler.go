package paymenthandler

import (
	"context"
	"errors"
	"net/http"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/repository"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

type RefundRequestManagementUseCase interface {
	GetRefundRequest(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*paymentdto.RefundRequestResponse, error)
	CancelRefundRequestByOwner(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) error
}

func refundRequestIDs(r *http.Request) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	paymentID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil || paymentID == uuid.Nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, utils.ErrInvalidPayload
	}
	refundID, err := uuid.Parse(chi.URLParam(r, "refund_id"))
	if err != nil || refundID == uuid.Nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, utils.ErrInvalidPayload
	}
	userID, ok := utils.GetUserID(r.Context())
	if !ok {
		return uuid.Nil, uuid.Nil, uuid.Nil, utils.NewAppError("UNAUTHENTICATED", "Authentication required", http.StatusUnauthorized)
	}
	ownerID, err := uuid.Parse(userID)
	if err != nil || ownerID == uuid.Nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, utils.NewAppError("UNAUTHENTICATED", "Authentication required", http.StatusUnauthorized)
	}
	return paymentID, refundID, ownerID, nil
}

func refundManagementError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, repository.ErrRefundOwnerRequired):
		return utils.NewAppError("SHOP_OWNER_REQUIRED", "Shop owner permission required", http.StatusForbidden)
	case errors.Is(err, repository.ErrPaymentNotFound), errors.Is(err, repository.ErrRefundRequestNotFound):
		return utils.NewAppError("REFUND_REQUEST_NOT_FOUND", "Refund request not found", http.StatusNotFound)
	case errors.Is(err, repository.ErrRefundResponsibilityReview):
		return utils.NewAppError("REFUND_RESPONSIBILITY_REVIEW", "Refund requires administrative review", http.StatusConflict)
	case errors.Is(err, repository.ErrRefundDispatchUncertain), errors.Is(err, repository.ErrRefundDispatchClaimReview):
		return utils.NewAppError("REFUND_DISPATCH_REVIEW", "Refund dispatch requires reconciliation", http.StatusConflict)
	case errors.Is(err, repository.ErrRefundRequestConflict):
		return utils.NewAppError("REFUND_REQUEST_CONFLICT", "Only an unsubmitted refund request may be cancelled", http.StatusConflict)
	default:
		zerolog.Ctx(ctx).Error().Err(err).Msg("Refund management operation failed")
		return utils.NewAppError("REFUND_REQUEST_UNAVAILABLE", "Refund management temporarily unavailable", http.StatusInternalServerError)
	}
}

// GetRefundRequest returns the local intent and a provisional accounting quote.
// The route requires shop ownership, and the read repository independently
// checks the persisted active owner. No external call is made.
func (h *PaymentHandler) GetRefundRequest(w http.ResponseWriter, r *http.Request) error {
	paymentID, refundID, ownerID, err := refundRequestIDs(r)
	if err != nil {
		return err
	}
	uc, ok := h.refundUC.(RefundRequestManagementUseCase)
	if !ok {
		return utils.NewAppError("REFUND_MANAGEMENT_UNAVAILABLE", "Refund management unavailable", http.StatusServiceUnavailable)
	}
	resp, err := uc.GetRefundRequest(r.Context(), paymentID, refundID, ownerID)
	if err != nil {
		return refundManagementError(r.Context(), err)
	}
	utils.WriteJSON(w, http.StatusOK, resp)
	return nil
}

// CancelRefundRequest releases only an intact unsent intent. Retrying the
// same cancellation is safe; an uncertain provider outcome cannot be cancelled.
func (h *PaymentHandler) CancelRefundRequest(w http.ResponseWriter, r *http.Request) error {
	paymentID, refundID, ownerID, err := refundRequestIDs(r)
	if err != nil {
		return err
	}
	uc, ok := h.refundUC.(RefundRequestManagementUseCase)
	if !ok {
		return utils.NewAppError("REFUND_MANAGEMENT_UNAVAILABLE", "Refund management unavailable", http.StatusServiceUnavailable)
	}
	if err := uc.CancelRefundRequestByOwner(r.Context(), paymentID, refundID, ownerID); err != nil {
		return refundManagementError(r.Context(), err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
