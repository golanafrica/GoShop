package paymentusecase

import (
	"context"
	"fmt"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

// InspectRefundPayoutIndicativeFundingByOwner is an internal sandbox-only
// diagnostic. Never wire it to the owner GET: project liquidity may be shared
// across merchants. No transaction, provider write, guarantee or hold release.
func (uc *RefundPaymentUsecase) InspectRefundPayoutIndicativeFundingByOwner(ctx context.Context, paymentID, refundID, ownerID uuid.UUID, reader repository.RefundPayoutIndicativeFundingReader) (*entity.RefundPayoutIndicativeDiagnostic, error) {
	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	if paymentID == uuid.Nil || refundID == uuid.Nil || reader == nil {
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
	started := time.Now().UTC()
	if before == nil || !before.Valid(started) || before.Identity.Scope.Environment != "sandbox" ||
		before.Identity.ShopID != shop.ID || before.Identity.PaymentID != paymentID || before.Identity.RefundID != refundID {
		return nil, repository.ErrRefundPayoutPreflightReview
	}

	got, providerErr := reader.ReadRefundPayoutIndicativeFunding(ctx, *before)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// Recheck owner, funding, identity and freshness after both provider reads.
	// The observation is not a lock or a financial authorization.
	after, err := repo.LoadRefundPayoutPreflightSnapshot(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if after == nil || *after != *before || providerErr != nil || got == nil ||
		got.ObservedAt.Before(started.Add(-5*time.Second)) {
		return nil, repository.ErrRefundPayoutPreflightReview
	}
	result, ok := after.InspectIndicativeFunding(got, now)
	if !ok {
		return nil, repository.ErrRefundPayoutPreflightReview
	}
	return result, nil
}
