-- Read-only settlement readiness, sandbox only. The 090 movement facts,
-- 091/092 signed projections, and 093 local commission evidence must agree
-- individually, not merely produce a balanced aggregate. Nothing here
-- represents a real payout, a provider statement or proof of finality.
CREATE VIEW refund_treasury_batch_reconciliation AS
SELECT b.batch_id,b.refund_id,b.payment_id,b.shop_id,b.claim_id,b.kind,b.environment,
       b.organization_id,b.project_id,b.provider_payout_id,b.local_reference,b.currency,
       b.provider_movement_ref,b.original_movement_ref,b.reverses_batch_id,b.movement_at,b.recorded_at,
       b.principal_cents,b.outgoing_fee_cents,b.treasury_amount_cents,
       b.escrow_contribution_cents,b.merchant_principal_cents,b.retained_commission_cents,
       b.original_fees_cents,b.escrow_already_released,
       (c.claim_id IS NOT NULL AND bo.refund_id IS NOT NULL AND ob.id IS NOT NULL
         AND c.status='submission_uncertain' AND c.environment='sandbox'
         AND c.environment=b.environment AND c.organization_id=b.organization_id AND c.project_id=b.project_id
         AND c.local_reference=b.local_reference AND c.currency=b.currency AND c.principal_cents=b.principal_cents
         AND bo.environment=b.environment AND bo.organization_id=b.organization_id AND bo.project_id=b.project_id
         AND bo.payment_method=c.payment_method AND bo.currency=b.currency AND bo.principal_cents=b.principal_cents
         AND bo.provider_payout_id=b.provider_payout_id AND bo.local_reference=b.local_reference
         AND ob.outgoing_fee_cents=b.outgoing_fee_cents
         AND b.outgoing_fee_cents<=c.guaranteed_fee_ceiling_cents
         AND b.treasury_amount_cents<=c.exclusively_reserved_debit_cents
         AND b.movement_at>=c.submission_started_at AND b.observed_at<=b.recorded_at
         AND ((b.kind='debit' AND ob.provider_status='SUCCESS' AND COALESCE(ob.recredited_cents,0)=0)
           OR (b.kind='recredit' AND ob.provider_status='FAILED' AND ob.recredited_cents=b.treasury_amount_cents))
       ) IS TRUE AS identity_matches,
       j.cash_net_out::bigint AS journal_net_debit_cents,
       (j.total_debits=b.treasury_amount_cents AND j.total_credits=b.treasury_amount_cents
         AND j.cash_lines=1 AND j.cash_net_out=k.sign*b.treasury_amount_cents
         AND j.escrow_net=k.sign*b.escrow_contribution_cents
         AND j.wallet_principal_net=k.sign*b.merchant_principal_cents
         AND j.wallet_fee_net=k.sign*b.outgoing_fee_cents) AS journal_matches,
       (s.batch_id IS NOT NULL) AS rehearsal_present,
       s.recorded_at AS rehearsal_recorded_at,
       COALESCE(-s.provider_cash_delta_cents,0) AS rehearsal_net_debit_cents,
       (s.batch_id IS NOT NULL AND s.principal_cents=b.principal_cents
         AND s.outgoing_fee_cents=b.outgoing_fee_cents AND s.retained_commission_cents=b.retained_commission_cents
         AND s.reverses_batch_id IS NOT DISTINCT FROM b.reverses_batch_id
         AND s.wallet_balance_delta_cents=-k.sign*(b.merchant_principal_cents+b.outgoing_fee_cents)
         AND s.wallet_ledger_delta_cents=s.wallet_balance_delta_cents
         AND s.escrow_liability_delta_cents=-k.sign*b.escrow_contribution_cents
         AND s.refunded_principal_delta_cents=k.sign*b.principal_cents
         AND s.provider_cash_delta_cents=-k.sign*b.treasury_amount_cents
         AND s.wallet_reserved_delta_cents=-k.sign*(b.merchant_principal_cents+c.approved_fee_cap_cents)
         AND s.commission_delta_cents=0 AND s.sandbox_only AND NOT s.settlement_allowed AND NOT s.retry_allowed
       ) IS TRUE AS rehearsal_matches,
       (e.batch_id IS NOT NULL AND e.refund_consumed_delta_cents=k.sign*b.escrow_contribution_cents
         AND e.wallet_principal_delta_cents=-k.sign*b.merchant_principal_cents
         AND e.wallet_outgoing_fee_delta_cents=-k.sign*b.outgoing_fee_cents
         AND e.provider_cash_delta_cents=-k.sign*b.treasury_amount_cents
         AND e.commission_delta_cents=0 AND e.retained_commission_cents=b.retained_commission_cents
         AND e.sandbox_only AND NOT e.settlement_allowed AND NOT e.retry_allowed AND NOT e.release_allowed
       ) IS TRUE AS consumption_matches,
       COALESCE(s.wallet_ledger_matched_at_recording,FALSE) AS wallet_ledger_matches_at_recording,
       COALESCE(cr.source_identity_matches,FALSE) AS current_funding_identity_matches,
       COALESCE(cr.wallet_ledger_matches,FALSE) AS wallet_ledger_matches_now,
       COALESCE(cr.wallet_reserve_matches,FALSE) AS wallet_reserve_matches,
       COALESCE(cr.platform_ledger_matches,FALSE) AS platform_ledger_matches,
       COALESCE(cr.recognition_status,'commission_review_missing') AS commission_status,
       (cr.batch_id IS NOT NULL AND cr.commission_delta_cents=0 AND cr.sandbox_only
         AND NOT cr.commission_credit_allowed AND NOT cr.treasury_verified
         AND ((b.retained_commission_cents=0 AND cr.recognition_status='zero_commission_no_posting_observed')
           OR (cr.recognition_status='released_local_commission_posting_matched'
             AND cr.matched_local_commission_cents=b.retained_commission_cents))
       ) IS TRUE AS commission_evidence_matches
FROM refund_payout_shadow_batches b
CROSS JOIN LATERAL (SELECT CASE WHEN b.kind='debit' THEN 1::bigint ELSE -1::bigint END AS sign) k
LEFT JOIN refund_payout_dispatch_claims c ON c.claim_id=b.claim_id AND c.refund_id=b.refund_id
 AND c.payment_id=b.payment_id AND c.shop_id=b.shop_id
LEFT JOIN refund_payout_outcome_bindings bo ON bo.refund_id=b.refund_id AND bo.claim_id=b.claim_id
 AND bo.payment_id=b.payment_id AND bo.shop_id=b.shop_id
LEFT JOIN refund_payout_outcome_observations ob ON ob.id=b.observation_id AND ob.refund_id=b.refund_id
LEFT JOIN refund_settlement_rehearsal_effects s ON s.batch_id=b.batch_id AND s.refund_id=b.refund_id
 AND s.payment_id=b.payment_id AND s.shop_id=b.shop_id AND s.kind=b.kind
LEFT JOIN refund_escrow_consumption_rehearsal e ON e.batch_id=b.batch_id AND e.refund_id=b.refund_id
 AND e.payment_id=b.payment_id AND e.shop_id=b.shop_id AND e.kind=b.kind
LEFT JOIN refund_commission_reconciliation cr ON cr.batch_id=b.batch_id AND cr.refund_id=b.refund_id
 AND cr.payment_id=b.payment_id AND cr.shop_id=b.shop_id AND cr.kind=b.kind
CROSS JOIN LATERAL (
 SELECT COALESCE(sum(l.debit_cents::numeric),0) AS total_debits,
        COALESCE(sum(l.credit_cents::numeric),0) AS total_credits,
        count(*) FILTER (WHERE l.account_code='provider_cash' AND l.component='payout_principal_and_fee') AS cash_lines,
        COALESCE(sum(l.credit_cents::numeric-l.debit_cents::numeric) FILTER (WHERE l.account_code='provider_cash'),0) AS cash_net_out,
        COALESCE(sum(l.debit_cents::numeric-l.credit_cents::numeric)
          FILTER (WHERE l.account_code='merchant_escrow_liability' AND l.component='customer_principal_escrow'),0) AS escrow_net,
        COALESCE(sum(l.debit_cents::numeric-l.credit_cents::numeric)
          FILTER (WHERE l.account_code='merchant_wallet_liability' AND l.component='customer_principal_wallet'),0) AS wallet_principal_net,
        COALESCE(sum(l.debit_cents::numeric-l.credit_cents::numeric)
          FILTER (WHERE l.account_code='merchant_wallet_liability' AND l.component='outgoing_provider_fee'),0) AS wallet_fee_net
 FROM refund_payout_shadow_journal_lines l WHERE l.batch_id=b.batch_id AND l.refund_id=b.refund_id
   AND l.payment_id=b.payment_id AND l.shop_id=b.shop_id AND l.kind=b.kind AND l.currency=b.currency
) j;

-- Only committed uncertain claims can be inspected. Prepared/cancelled and
-- unrelated scopes have no context. Missing evidence is explicitly distinct
-- from a zero net amount. Recredit never erases the original success fact.
CREATE VIEW refund_settlement_readiness AS
WITH checks AS (
 SELECT c.refund_id,c.payment_id,c.shop_id,c.claim_id,c.environment,c.organization_id,c.project_id,
        c.payment_method,c.local_reference,c.currency,c.principal_cents,c.guaranteed_fee_ceiling_cents,
        c.submission_started_at,COALESCE(bo.provider_payout_id,'') AS provider_payout_id,
        v.outcome_status,v.fee_anomaly,v.recredit_anomaly,v.full_recredit_observed,v.fact_count,
        GREATEST(c.submission_started_at,
          (SELECT max(ob.recorded_at) FROM refund_payout_outcome_observations ob WHERE ob.refund_id=c.refund_id),
          d.recorded_at,r.recorded_at,d.rehearsal_recorded_at,r.rehearsal_recorded_at) AS evidence_cutoff,
        COALESCE(d.batch_id,'00000000-0000-0000-0000-000000000000'::uuid) AS debit_batch_id,
        COALESCE(d.provider_movement_ref,'') AS debit_movement_ref,
        COALESCE(d.treasury_amount_cents,0) AS debit_amount_cents,
        COALESCE(d.movement_at,c.submission_started_at) AS debit_movement_at,
        COALESCE(r.batch_id,'00000000-0000-0000-0000-000000000000'::uuid) AS recredit_batch_id,
        COALESCE(r.provider_movement_ref,'') AS recredit_movement_ref,
        COALESCE(r.original_movement_ref,'') AS recredit_original_movement_ref,
        COALESCE(r.treasury_amount_cents,0) AS recredit_amount_cents,
        COALESCE(r.movement_at,c.submission_started_at) AS recredit_movement_at,
        (CASE WHEN d.batch_id IS NULL THEN 0 ELSE 1 END + CASE WHEN r.batch_id IS NULL THEN 0 ELSE 1 END)::bigint AS shadow_batch_count,
        (CASE WHEN d.rehearsal_present THEN 1 ELSE 0 END + CASE WHEN r.rehearsal_present THEN 1 ELSE 0 END)::bigint AS rehearsal_count,
        COALESCE(d.treasury_amount_cents,0)-COALESCE(r.treasury_amount_cents,0) AS shadow_net_debit_cents,
        COALESCE(d.journal_net_debit_cents,0)+COALESCE(r.journal_net_debit_cents,0) AS journal_net_debit_cents,
        COALESCE(d.rehearsal_net_debit_cents,0)+COALESCE(r.rehearsal_net_debit_cents,0) AS rehearsal_net_debit_cents,
        (d.identity_matches AND (r.batch_id IS NULL OR
          (r.identity_matches AND r.reverses_batch_id=d.batch_id AND r.original_movement_ref=d.provider_movement_ref
           AND r.movement_at>=d.movement_at AND r.treasury_amount_cents=d.treasury_amount_cents
           AND r.principal_cents=d.principal_cents AND r.outgoing_fee_cents=d.outgoing_fee_cents
           AND r.escrow_contribution_cents=d.escrow_contribution_cents AND r.merchant_principal_cents=d.merchant_principal_cents
           AND r.original_fees_cents=d.original_fees_cents AND r.retained_commission_cents=d.retained_commission_cents
           AND r.escrow_already_released=d.escrow_already_released))) IS TRUE AS movement_identity_matches,
        (d.journal_matches AND (r.batch_id IS NULL OR r.journal_matches)) IS TRUE AS journal_matches,
        (d.rehearsal_matches AND (r.batch_id IS NULL OR r.rehearsal_matches)) IS TRUE AS rehearsal_matches,
        (d.consumption_matches AND (r.batch_id IS NULL OR r.consumption_matches)) IS TRUE AS consumption_matches,
        ((v.outcome_status='success_observed' AND NOT v.full_recredit_observed AND d.batch_id IS NOT NULL AND r.batch_id IS NULL)
          OR (v.outcome_status='conflicting_terminal_outcomes' AND v.full_recredit_observed
              AND d.batch_id IS NOT NULL AND r.batch_id IS NOT NULL)) AND NOT v.fee_anomaly AND NOT v.recredit_anomaly AS outcome_movements_complete,
        (rf.status='requested' AND rf.amount_cents=c.principal_cents AND rv.status='reserved'
          AND rv.principal_cents=c.principal_cents AND rv.gross_cents=c.principal_cents
          AND rv.fault_decision_id=c.refund_id AND rv.commission_reversal_cents=0
          AND rv.merchant_fee_hold_cents=c.approved_fee_cap_cents AND rv.reserved_at=c.principal_reserved_at
          AND o.shop_id=c.shop_id AND o.refund_hold_id=c.refund_id AND w.shop_id IS NOT NULL) IS TRUE AS funding_hold_active,
        (d.current_funding_identity_matches AND (r.batch_id IS NULL OR r.current_funding_identity_matches)) IS TRUE AS current_funding_identity_matches,
        (d.wallet_ledger_matches_at_recording AND (r.batch_id IS NULL OR r.wallet_ledger_matches_at_recording)) IS TRUE AS wallet_ledger_matches_at_recording,
        (d.wallet_ledger_matches_now AND (r.batch_id IS NULL OR r.wallet_ledger_matches_now)) IS TRUE AS wallet_ledger_matches_now,
        (d.wallet_reserve_matches AND (r.batch_id IS NULL OR r.wallet_reserve_matches)) IS TRUE AS wallet_reserve_matches,
        (d.platform_ledger_matches AND (r.batch_id IS NULL OR r.platform_ledger_matches)) IS TRUE AS platform_ledger_matches,
        (d.commission_evidence_matches AND (r.batch_id IS NULL OR r.commission_evidence_matches)) IS TRUE AS commission_evidence_matches,
        COALESCE(d.commission_status,'commission_review_missing') AS debit_commission_status,
        COALESCE(w.is_frozen,TRUE) AS wallet_frozen,COALESCE(w.debt_cents,0) AS wallet_debt_cents
 FROM refund_payout_dispatch_claims c
 JOIN refund_payout_outcome_review v ON v.refund_id=c.refund_id AND v.payment_id=c.payment_id AND v.shop_id=c.shop_id
 LEFT JOIN refund_payout_outcome_bindings bo ON bo.refund_id=c.refund_id AND bo.claim_id=c.claim_id
   AND bo.payment_id=c.payment_id AND bo.shop_id=c.shop_id
 LEFT JOIN payment_refunds rf ON rf.id=c.refund_id AND rf.payment_id=c.payment_id AND rf.shop_id=c.shop_id
 LEFT JOIN refund_principal_reservations rv ON rv.refund_id=c.refund_id AND rv.payment_id=c.payment_id AND rv.shop_id=c.shop_id
 LEFT JOIN orders o ON o.id=rv.order_id
 LEFT JOIN merchant_wallets w ON w.shop_id=c.shop_id
 LEFT JOIN refund_treasury_batch_reconciliation d ON d.refund_id=c.refund_id AND d.payment_id=c.payment_id
   AND d.shop_id=c.shop_id AND d.claim_id=c.claim_id AND d.kind='debit'
 LEFT JOIN refund_treasury_batch_reconciliation r ON r.refund_id=c.refund_id AND r.payment_id=c.payment_id
   AND r.shop_id=c.shop_id AND r.claim_id=c.claim_id AND r.kind='recredit'
 WHERE c.status='submission_uncertain' AND c.environment='sandbox' AND c.submission_started_at IS NOT NULL
)
SELECT x.*,
  (movement_identity_matches AND journal_matches AND rehearsal_matches AND consumption_matches
    AND shadow_batch_count>0 AND shadow_batch_count=rehearsal_count
    AND shadow_net_debit_cents=journal_net_debit_cents AND shadow_net_debit_cents=rehearsal_net_debit_cents
  ) AS local_treasury_matches,
  (movement_identity_matches AND journal_matches AND rehearsal_matches AND consumption_matches AND outcome_movements_complete
    AND shadow_batch_count>0 AND shadow_batch_count=rehearsal_count
    AND shadow_net_debit_cents=journal_net_debit_cents AND shadow_net_debit_cents=rehearsal_net_debit_cents
  ) AS statement_context_ready,
  TRUE AS sandbox_only,TRUE AS manual_review_required,
  FALSE AS provider_treasury_verified,FALSE AS provider_finality_verified,
  FALSE AS dispatch_allowed,FALSE AS settlement_allowed,FALSE AS retry_allowed,
  FALSE AS release_allowed,FALSE AS commission_credit_allowed
FROM checks x;

COMMENT ON VIEW refund_settlement_readiness IS
 'Read-only, current sandbox diagnostic. A balanced local rehearsal or net zero is not a complete provider statement or finality. All real operations remain forbidden.';
