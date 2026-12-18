package disputehandler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"Goshop/domain/repository"
	"Goshop/interfaces/utils"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

func refundAdjudicationIDs(r *http.Request) (uuid.UUID, uuid.UUID, error) {
	disputeID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil || disputeID == uuid.Nil {
		return uuid.Nil, uuid.Nil, utils.NewAppError("INVALID_DISPUTE_ID", "invalid dispute ID", http.StatusBadRequest)
	}
	raw, ok := utils.UserIDFromContext(r.Context())
	actor, err := uuid.Parse(raw)
	if !ok || err != nil || actor == uuid.Nil {
		return uuid.Nil, uuid.Nil, utils.NewAppError("UNAUTHORIZED", "authenticated administrator required", http.StatusUnauthorized)
	}
	return disputeID, actor, nil
}

func mapRefundAdjudicationError(r *http.Request, err error) error {
	switch {
	case errors.Is(err, repository.ErrRefundAdminRequired):
		return utils.NewAppError("REFUND_ADMIN_REQUIRED", "independent active administrator required", http.StatusForbidden)
	case errors.Is(err, repository.ErrRefundAdjudicationNotFound):
		return utils.NewAppError("REFUND_ADJUDICATION_NOT_FOUND", "refund adjudication not found", http.StatusNotFound)
	case errors.Is(err, repository.ErrRefundResponsibilityReview),
		errors.Is(err, repository.ErrRefundRequestConflict),
		errors.Is(err, repository.ErrRefundFaultDecisionConflict):
		return utils.NewAppError("REFUND_ADJUDICATION_CONFLICT", "refund requires manual review or conflicts with an existing finding; no transfer submitted", http.StatusConflict)
	default:
		zerolog.Ctx(r.Context()).Error().Err(err).Msg("refund adjudication failed")
		return utils.NewAppError("REFUND_ADJUDICATION_ERROR", "unable to process refund adjudication", http.StatusInternalServerError)
	}
}

// AdjudicateMerchantFaultRefund explicitly records customer_wins on the
// merchant-fault policy. It neither charges the merchant nor sends cash out.
func (h *DisputeHandler) AdjudicateMerchantFaultRefund(w http.ResponseWriter, r *http.Request) error {
	disputeID, actor, err := refundAdjudicationIDs(r)
	if err != nil {
		return err
	}
	var req struct {
		AmountCents    *int64 `json:"amount_cents"`
		OutgoingFeeCap *int64 `json:"outgoing_fee_cap_cents"`
		Reason         string `json:"reason"`
		FeeBasis       string `json:"fee_basis"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return utils.NewAppError("INVALID_PAYLOAD", "invalid refund adjudication body", http.StatusBadRequest)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return utils.NewAppError("INVALID_PAYLOAD", "expected only one JSON object", http.StatusBadRequest)
	}
	if req.AmountCents == nil || *req.AmountCents <= 0 || *req.AmountCents%100 != 0 ||
		req.OutgoingFeeCap == nil || *req.OutgoingFeeCap < 0 || *req.OutgoingFeeCap%100 != 0 ||
		strings.TrimSpace(req.Reason) == "" || len(req.Reason) > 1000 ||
		strings.TrimSpace(req.FeeBasis) == "" || len(req.FeeBasis) > 1000 {
		return utils.NewAppError("INVALID_ADJUDICATION_EVIDENCE", "full XOF amount, explicit fee ceiling, reason and fee basis required", http.StatusBadRequest)
	}
	out, err := h.resolveDisputeUC.AdjudicateMerchantFaultRefund(r.Context(), repository.RefundDisputeAdjudicationInput{
		DisputeID: disputeID, ActorID: actor, AmountCents: *req.AmountCents,
		OutgoingFeeCap: *req.OutgoingFeeCap, Reason: req.Reason, FeeBasis: req.FeeBasis,
	})
	if err != nil {
		return mapRefundAdjudicationError(r, err)
	}
	utils.WriteJSON(w, http.StatusAccepted, out)
	return nil
}

func (h *DisputeHandler) GetMerchantFaultRefundAdjudication(w http.ResponseWriter, r *http.Request) error {
	disputeID, actor, err := refundAdjudicationIDs(r)
	if err != nil {
		return err
	}
	out, err := h.resolveDisputeUC.GetMerchantFaultRefundAdjudication(r.Context(), disputeID, actor)
	if err != nil {
		return mapRefundAdjudicationError(r, err)
	}
	utils.WriteJSON(w, http.StatusOK, out)
	return nil
}
