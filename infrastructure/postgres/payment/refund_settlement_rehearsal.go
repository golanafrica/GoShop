package payment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/infrastructure/postgres"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

func (r *PaymentRepositoryPostgres) RecordRefundSettlementRehearsal(ctx context.Context, paymentID, refundID, batchID uuid.UUID) (*entity.RefundSettlementRehearsal, error) {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return nil, fmt.Errorf("refund settlement rehearsal requires transaction")
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}
	if err := r.lockRefundForDispatchClaim(ctx, paymentID, refundID, shopID); err != nil {
		return nil, errors.Join(repository.ErrRefundSettlementRehearsalReview, err)
	}
	load := func() (*entity.RefundSettlementRehearsal, error) {
		var out entity.RefundSettlementRehearsal
		err := r.queryRowContext(ctx, `
			SELECT batch_id,refund_id,payment_id,shop_id,kind,projected_refund_state,
			       wallet_balance_delta_cents,wallet_ledger_delta_cents,wallet_reserved_delta_cents,
			       escrow_liability_delta_cents,refunded_principal_delta_cents,provider_cash_delta_cents,
			       commission_delta_cents,retained_commission_cents,unused_fee_ceiling_cents,
			       wallet_ledger_matched_at_recording,wallet_frozen_before,wallet_debt_before,
			       sandbox_only,settlement_allowed,retry_allowed,recorded_at
			FROM refund_settlement_rehearsal_effects
			WHERE batch_id=$1 AND refund_id=$2 AND payment_id=$3 AND shop_id=$4
		`, batchID, refundID, paymentID, shopID).Scan(
			&out.BatchID, &out.RefundID, &out.PaymentID, &out.ShopID, &out.Kind, &out.ProjectedRefundState,
			&out.WalletBalanceDeltaCents, &out.WalletLedgerDeltaCents, &out.WalletReservedDeltaCents,
			&out.EscrowLiabilityDeltaCents, &out.RefundedPrincipalDeltaCents, &out.ProviderCashDeltaCents,
			&out.CommissionDeltaCents, &out.RetainedCommissionCents, &out.UnusedFeeCeilingCents,
			&out.WalletLedgerMatchedAtRecording, &out.WalletFrozenBefore, &out.WalletDebtBefore,
			&out.SandboxOnly, &out.SettlementAllowed, &out.RetryAllowed, &out.RecordedAt)
		if err != nil {
			return nil, err
		}
		return &out, nil
	}
	// A replay returns the original immutable diagnostic, never a fresh
	// eligibility decision. The same refund lock serializes concurrent calls.
	out, err := load()
	if err == nil {
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	_, err = r.execContext(ctx, `
		INSERT INTO refund_settlement_rehearsals(batch_id,refund_id,payment_id,shop_id)
		VALUES ($1,$2,$3,$4)
	`, batchID, refundID, paymentID, shopID)
	if err != nil {
		var pg *pq.Error
		if errors.As(err, &pg) {
			switch pg.Code {
			case "23505", "23514", "23503", "55P03", "40001", "40P01":
				return nil, repository.ErrRefundSettlementRehearsalReview
			}
		}
		return nil, fmt.Errorf("record refund settlement rehearsal: %w", err)
	}
	return load()
}
