package paymentusecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// Internal read-only assessment, not a dispatch-authorization usecase.
// No real YengaPay guarantee reader exists: missing guarantees remain
// blockers. The reader interface is for a future verified provider contract.
func (uc *RefundPaymentUsecase) AssessRefundPayoutPreflightByOwner(ctx context.Context, paymentID, refundID, ownerID uuid.UUID, reader repository.RefundPayoutGuaranteeReader) (*entity.RefundPayoutReadiness, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil {
		return nil, repository.ErrRefundPayoutPreflightReview
	}
	repo, ok := uc.paymentRepo.(repository.RefundPayoutPreflightRepository)
	if !ok {
		return nil, repository.ErrRefundPayoutPreflightReview
	}
	before, err := repo.LoadRefundPayoutPreflightSnapshot(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	if before == nil || !before.Valid(time.Now().UTC()) {
		return nil, repository.ErrRefundPayoutPreflightReview
	}
	if reader == nil {
		result := before.AssessProviderGuarantees(nil, time.Now().UTC())
		return &result, nil
	}

	started := time.Now().UTC()
	guarantee, providerErr := reader.ReadRefundPayoutGuarantees(ctx, *before)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// A current observation is not a lock. If the local refund/hold/owner
	// changes while a future trusted reader checks the provider, fail closed.
	after, err := repo.LoadRefundPayoutPreflightSnapshot(ctx, paymentID, refundID, ownerID)
	if errors.Is(err, repository.ErrRefundPayoutPreflightReview) || (err == nil &&
		(after == nil || *after != *before || !after.Valid(time.Now().UTC()))) {
		return nil, repository.ErrRefundPayoutPreflightReview
	}
	if err != nil {
		return nil, err
	}
	if providerErr != nil || guarantee == nil || guarantee.ObservedAt.Before(started.Add(-5*time.Second)) {
		result := after.AssessProviderGuarantees(nil, time.Now().UTC())
		result.Blockers = append(result.Blockers, "provider_guarantees_unavailable")
		return &result, nil
	}
	result := after.AssessProviderGuarantees(guarantee, time.Now().UTC())
	return &result, nil
}
