package repository

import (
	"context"
	"errors"

	"Goshop/domain/entity"
)

var ErrRefundResponsibilityReview = errors.New("refund responsibility requires administrative review")
var ErrRefundFaultDecisionConflict = errors.New("refund merchant fault decision conflict")
var ErrRefundAdminRequired = errors.New("refund merchant fault decision requires active platform admin")

// Internal capability only. No ordinary merchant request can set liability
// or approve a funding ceiling.
type RefundMerchantFaultRepository interface {
	RecordRefundMerchantFaultDecision(ctx context.Context, decision *entity.RefundMerchantFaultDecision) (*entity.RefundMerchantFaultDecision, error)
}
