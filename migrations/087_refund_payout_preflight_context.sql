-- Read-only preflight context. No payout authorization, dispatch claim,
-- provider submission, accounting mutation, or historical backfill.
BEGIN;
CREATE OR REPLACE VIEW refund_payout_preflight_context AS
SELECT v.refund_id, v.payment_id, v.shop_id, v.local_reference,
       v.environment, v.organization_id, v.project_id, v.payment_method,
       v.amount_cents, v.currency, v.original_payin_ref, v.payin_source, v.dest_number,
       v.prepared_by, v.prepared_at, v.current_owner, v.reserved_at,
       rsv.merchant_fee_hold_cents AS fee_cap_cents,
       (v.amount_cents::numeric + rsv.merchant_fee_hold_cents::numeric)::bigint AS max_debit_cents,
       e.transaction_id, e.payment_intent_id, e.payin_project_id,
       ob.observed_at, ob.recorded_at,
       CASE
         WHEN ob.observed_at IS NULL THEN 'missing_or_invalid'
         WHEN ob.observed_at > statement_timestamp()
           OR ob.recorded_at > statement_timestamp()
           OR ob.observed_at < statement_timestamp() - interval '2 minutes'
           OR ob.recorded_at < statement_timestamp() - interval '2 minutes'
           OR ob.recorded_at < ob.observed_at - interval '5 seconds'
           THEN 'stale'
         ELSE 'fresh'
       END AS payin_status
FROM refund_payin_eligible_context v
JOIN refund_principal_reservations rsv ON rsv.refund_id = v.refund_id
  AND rsv.payment_id = v.payment_id AND rsv.shop_id = v.shop_id AND rsv.status = 'reserved'
LEFT JOIN refund_payin_evidence e ON e.refund_id = v.refund_id
  AND e.payment_id = v.payment_id AND e.shop_id = v.shop_id
  AND e.verified_by::text = v.current_owner
  AND e.prepared_at = v.prepared_at AND e.reserved_at = v.reserved_at
  AND e.environment = v.environment AND e.organization_id = v.organization_id
  AND e.payin_project_id <> v.project_id
  AND e.gross_cents = v.gross_cents AND e.fees_cents = v.original_fees_cents
  AND v.original_payin_ref IN (e.transaction_id, e.payment_intent_id)
LEFT JOIN LATERAL (
  SELECT o.observed_at, o.recorded_at
  FROM refund_payin_observations o
  WHERE o.refund_id = e.refund_id AND o.observed_at >= e.first_observed_at
  ORDER BY o.observed_at DESC LIMIT 1
) ob ON TRUE
WHERE v.amount_cents = v.gross_cents AND v.amount_cents > 0 AND v.amount_cents % 100 = 0
  AND rsv.merchant_fee_hold_cents >= 0 AND rsv.merchant_fee_hold_cents % 100 = 0
  AND v.amount_cents::numeric + rsv.merchant_fee_hold_cents::numeric <= 9223372036854775807;
COMMENT ON VIEW refund_payout_preflight_context IS
 'Read-only current protected funding and original pay-in freshness; not a dispatch permission.';
COMMIT;
