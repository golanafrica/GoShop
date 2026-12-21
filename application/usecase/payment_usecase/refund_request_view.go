package paymentusecase

import (
	"context"
	"fmt"

	paymentdto "Goshop/application/dto/payment_dto"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

func (uc *RefundPaymentUsecase) GetRefundRequest(ctx context.Context, paymentID, refundID, ownerID uuid.UUID) (*paymentdto.RefundRequestResponse, error) {
	if _, err := tenant.FromContext(ctx); err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if ownerID == uuid.Nil {
		return nil, repository.ErrRefundOwnerRequired
	}
	view, ok := uc.paymentRepo.(repository.RefundRequestViewRepository)
	if !ok {
		return nil, fmt.Errorf("refund request view unavailable")
	}
	s, err := view.FindRefundRequestSnapshot(ctx, paymentID, refundID, ownerID)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, repository.ErrRefundRequestNotFound
	}
	r := s.Refund
	resp := &paymentdto.RefundRequestResponse{
		ID: r.ID, PaymentID: r.PaymentID, Status: r.Status, AmountCents: r.AmountCents,
		FundingStatus: r.FundingStatus, ProtectedEscrowCents: r.ProtectedEscrowCents,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		CancelledAt: r.CancelledAt, CancelledBy: r.CancelledBy,
		PayoutLocalReference: s.PayoutLocalReference,
		PayoutDispatchClaimStatus: s.PayoutDispatchClaimStatus,
	}
	if s.PayoutDispatchClaimStatus == entity.RefundPayoutClaimUncertain && s.PayoutOutcomeReview.Status != "" {
		resp.PayoutOutcomeReview = &s.PayoutOutcomeReview
	}
	if r.Status != entity.PaymentRefundRequested {
		return resp, nil
	}
	// Diagnostic only, derived from the same SQL statement. No provider
	// network call or permission to dispatch is exposed by this GET.
	readiness := entity.NewRefundPayoutReadiness(s.PayoutLocalFundingCovered, s.PayoutPayinEvidenceStatus, r.AmountCents, s.PrincipalFeeReserved)
	resp.PayoutReadiness = &readiness
	// The claim state dominates provisional funding diagnostics even if
	// other evidence has subsequently become stale.
	if s.PayoutDispatchClaimStatus == entity.RefundPayoutClaimPrepared || s.PayoutDispatchClaimStatus == entity.RefundPayoutClaimUncertain {
		defer func() {
			if s.PayoutDispatchClaimStatus == entity.RefundPayoutClaimUncertain {
				resp.FundingBlocker = "payout_submission_uncertain_reconciliation_required"
				if s.PayoutOutcomeReview.Status == entity.RefundPayoutOutcomeConflict {
					resp.FundingBlocker = "payout_conflicting_terminal_outcomes_review_required"
				}
			} else {
				resp.FundingBlocker = "payout_dispatch_claim_prepared"
			}
			readiness.Blockers = append(readiness.Blockers, resp.FundingBlocker)
		}()
	}
	if !s.FaultApproved {
		resp.FundingBlocker = "responsibility_review_required"
		resp.PayoutLocalReference = ""
		return resp, nil
	}
	resp.MerchantFaultConfirmed = true
	resp.FundingBlocker = "reconciliation_required"
	// Fail closed for historic partial refunds, missing/duplicate escrow,
	// incorrect commission snapshot, unsupported reference or missing hold.
	if !s.MatchedOrder || !s.OwnHold || s.PaidPaymentCount != 1 || s.EscrowCount != 1 ||
		!s.StoredFeeAndCommission || s.PaymentStatus != entity.PaymentStatusSuccess ||
		s.PreviouslyRefunded != 0 || s.Gross <= 0 || s.ProviderFees < 0 || s.ProviderFees > s.Gross ||
		s.EscrowTotal != s.Gross-s.ProviderFees || s.EscrowCommission != s.PaymentCommission ||
		s.EscrowCommission < 0 || s.EscrowCommission > s.EscrowTotal {
		return resp, nil
	}
	released := s.EscrowStatus == entity.EscrowAccountFullyReleased
	if released {
		if s.EscrowReleased != s.EscrowTotal-s.EscrowCommission ||
			r.FundingStatus != entity.RefundFundingReviewRequired || r.ProtectedEscrowCents != 0 {
			return resp, nil
		}
	} else {
		if (s.EscrowStatus != entity.EscrowAccountFundsHeld && s.EscrowStatus != entity.EscrowAccountDisputed) ||
			s.EscrowReleased != 0 || r.FundingStatus != entity.RefundFundingEscrowProtected ||
			r.ProtectedEscrowCents != s.EscrowTotal {
			return resp, nil
		}
	}
	// An internal reservation is not a quote, and its own hold must
	// not be counted as a new merchant shortfall. No fee/dispatch claim.
	if s.PrincipalReserved > 0 {
		if released != s.PrincipalEscrowAlreadyReleased || !s.PrincipalFaultApproved || s.PrincipalFeeReserved != s.FaultOutgoingFeeCap ||
			s.PrincipalReserved != r.AmountCents || s.PrincipalMerchantReserved < 0 ||
			s.PrincipalMerchantReserved > s.PrincipalReserved ||
			s.PrincipalEscrowReserved != s.PrincipalReserved-s.PrincipalMerchantReserved ||
			(released && (s.PrincipalEscrowReserved != 0 || s.PrincipalMerchantReserved != s.PrincipalReserved)) {
			return resp, nil
		}
		resp.EscrowAlreadyReleased = released
		resp.OutgoingFeeReservedCents = s.PrincipalFeeReserved
		resp.PrincipalReservedCents = s.PrincipalReserved
		resp.PrincipalEscrowReservedCents = s.PrincipalEscrowReserved
		resp.PrincipalMerchantReservedCents = s.PrincipalMerchantReserved
		resp.FundingBlocker = "outgoing_fees_and_provider_verification_required"
		if s.PayoutLocalReference != "" {
			resp.FundingBlocker = "outgoing_fees_and_beneficiary_verification_required"
		}
		return resp, nil
	}
	available := entity.RefundMerchantAvailable(s.MerchantBalance, s.MerchantHeld, s.MerchantDebt, s.MerchantFrozen)
	q, err := entity.QuoteMerchantFaultRefund(s.Gross, s.ProviderFees, s.EscrowCommission, r.AmountCents, available, s.FaultOutgoingFeeCap, released)
	if err != nil {
		return resp, nil
	}
	resp.EscrowAlreadyReleased = released
	resp.FundingQuote = q
	// Even a locally covered quote is never permission to send money.
	resp.FundingBlocker = "provider_and_funding_verification_required"
	if q.MerchantShortfallCents > 0 {
		resp.FundingBlocker = "merchant_funds_required"
	}
	return resp, nil
}
