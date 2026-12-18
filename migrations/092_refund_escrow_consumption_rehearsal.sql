-- Separate merchant principal consumption from historical escrow release.
-- Read-only projection of immutable sandbox records 090/091. No live state,
-- new spendable balance, commission posting, or settlement authorization.
CREATE VIEW refund_escrow_consumption_rehearsal AS
WITH facts AS (
  SELECT s.batch_id,s.refund_id,s.payment_id,s.shop_id,s.escrow_id,s.kind,
         s.reverses_batch_id,s.recorded_at,b.currency,b.principal_cents,
         b.original_fees_cents,b.retained_commission_cents,
         b.principal_cents-b.original_fees_cents AS original_escrow_total_cents,
         b.principal_cents-b.original_fees_cents-b.retained_commission_cents AS original_merchant_entitlement_cents,
         b.merchant_principal_cents,b.outgoing_fee_cents,b.escrow_already_released,
         s.escrow_debit_cents,s.escrow_status_before AS observed_escrow_status,
         COALESCE(prior.escrow_status_before,s.escrow_status_before) AS original_escrow_status,
         CASE WHEN s.kind='debit' THEN -1::bigint ELSE 1::bigint END AS sign,
         s.wallet_hold_cents
  FROM refund_settlement_rehearsals s
  JOIN refund_payout_shadow_batches b ON b.batch_id=s.batch_id
    AND b.refund_id=s.refund_id AND b.payment_id=s.payment_id AND b.shop_id=s.shop_id
    AND b.kind=s.kind AND b.reverses_batch_id IS NOT DISTINCT FROM s.reverses_batch_id
    AND b.environment='sandbox'
    AND b.principal_cents=s.principal_cents AND b.escrow_contribution_cents=s.escrow_debit_cents
    AND b.retained_commission_cents=s.retained_commission_cents AND b.outgoing_fee_cents=s.outgoing_fee_cents
    AND b.merchant_principal_cents::numeric+b.outgoing_fee_cents=s.wallet_debit_cents
  LEFT JOIN refund_settlement_rehearsals prior ON prior.batch_id=s.reverses_batch_id
    AND prior.kind='debit' AND prior.refund_id=s.refund_id AND prior.payment_id=s.payment_id
    AND prior.shop_id=s.shop_id AND prior.escrow_id=s.escrow_id
    AND prior.principal_cents=s.principal_cents AND prior.escrow_debit_cents=s.escrow_debit_cents
    AND prior.wallet_debit_cents=s.wallet_debit_cents AND prior.wallet_hold_cents=s.wallet_hold_cents
    AND prior.retained_commission_cents=s.retained_commission_cents AND prior.outgoing_fee_cents=s.outgoing_fee_cents
  LEFT JOIN refund_payout_shadow_batches pb ON pb.batch_id=prior.batch_id
    AND pb.kind='debit' AND pb.refund_id=b.refund_id AND pb.payment_id=b.payment_id AND pb.shop_id=b.shop_id
    AND pb.environment=b.environment AND pb.currency=b.currency
    AND pb.claim_id=b.claim_id AND pb.organization_id=b.organization_id AND pb.project_id=b.project_id
    AND pb.provider_payout_id=b.provider_payout_id AND pb.local_reference=b.local_reference
    AND pb.principal_cents=b.principal_cents AND pb.escrow_contribution_cents=b.escrow_contribution_cents
    AND pb.merchant_principal_cents=b.merchant_principal_cents AND pb.retained_commission_cents=b.retained_commission_cents
    AND pb.outgoing_fee_cents=b.outgoing_fee_cents AND pb.treasury_amount_cents=b.treasury_amount_cents
    AND pb.original_fees_cents=b.original_fees_cents AND pb.escrow_already_released=b.escrow_already_released
    AND pb.provider_movement_ref=b.original_movement_ref
  WHERE ((b.escrow_already_released AND s.escrow_status_before='released')
         OR (NOT b.escrow_already_released AND s.escrow_status_before IN ('funds_held','disputed')))
    AND (s.kind='debit' OR (prior.batch_id IS NOT NULL AND pb.batch_id IS NOT NULL
         AND ((b.escrow_already_released AND prior.escrow_status_before='released')
              OR (NOT b.escrow_already_released AND prior.escrow_status_before IN ('funds_held','disputed')))))
), balances AS (
  SELECT f.*,
         CASE WHEN escrow_already_released THEN original_merchant_entitlement_cents ELSE 0::bigint END AS released_principal_cents,
         CASE WHEN kind='recredit' THEN escrow_debit_cents ELSE 0::bigint END AS consumed_before,
         CASE WHEN kind='debit' THEN escrow_debit_cents ELSE 0::bigint END AS consumed_after
  FROM facts f
)
SELECT batch_id,refund_id,payment_id,shop_id,escrow_id,kind,reverses_batch_id,currency,recorded_at,
       original_escrow_status,observed_escrow_status,
       principal_cents,original_fees_cents,original_escrow_total_cents,original_merchant_entitlement_cents,
       released_principal_cents AS released_principal_before_cents,
       released_principal_cents AS released_principal_after_cents,
       consumed_before AS refund_consumed_before_cents,
       consumed_after AS refund_consumed_after_cents,
       consumed_after-consumed_before AS refund_consumed_delta_cents,
       original_merchant_entitlement_cents-released_principal_cents-consumed_before AS merchant_principal_remaining_before_cents,
       original_merchant_entitlement_cents-released_principal_cents-consumed_after AS merchant_principal_remaining_after_cents,
       sign*escrow_debit_cents AS escrow_liability_delta_cents,
       sign*merchant_principal_cents AS wallet_principal_delta_cents,
       sign*outgoing_fee_cents AS wallet_outgoing_fee_delta_cents,
       sign*(merchant_principal_cents+outgoing_fee_cents) AS wallet_balance_delta_cents,
       sign*wallet_hold_cents AS wallet_reserved_delta_cents,
       -sign*principal_cents AS customer_refunded_principal_delta_cents,
       sign*(principal_cents+outgoing_fee_cents) AS provider_cash_delta_cents,
       retained_commission_cents,0::bigint AS commission_delta_cents,
       CASE WHEN escrow_already_released THEN 'historical_commission_reconciliation_required'
            ELSE 'held_commission_recognition_review_required' END AS commission_review,
       CASE WHEN escrow_already_released THEN 'already_released_wallet_funded'
            WHEN kind='debit' THEN 'merchant_principal_consumed'
            ELSE 'merchant_principal_restored_review' END AS projected_escrow_state,
       TRUE AS sandbox_only,FALSE AS settlement_allowed,FALSE AS retry_allowed,FALSE AS release_allowed
FROM balances;

COMMENT ON VIEW refund_escrow_consumption_rehearsal IS
 'Read-only sandbox history, not current availability. Recredit restores the original projected principal and leaves actual escrow/release/commission/hold untouched. Commission recognition requires separate evidence.';
