-- Refund commission reconciliation: live local evidence is a diagnostic
-- against immutable sandbox rehearsals, not a production settlement.
--
-- Existing auto-release revenue credits are fenced by proof reference so
-- that a replay cannot insert a second commission or increment the account.
-- Do not rewrite/backfill legacy revenue rows (including duplicates).
CREATE TABLE platform_escrow_commission_posting_fences (
  reference_id UUID PRIMARY KEY,
  created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX idx_platform_revenue_reference_id ON platform_revenue_transactions(reference_id);

CREATE FUNCTION guard_platform_escrow_commission_posting() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP='DELETE' THEN
    IF OLD.reference_type IN ('escrow_auto_release_commission','escrow_auto_release') THEN
      RAISE EXCEPTION 'escrow commission posting is immutable; review compensating evidence' USING ERRCODE='23514';
    END IF;
    RETURN OLD;
  ELSIF TG_OP='UPDATE' THEN
    IF OLD.reference_type IN ('escrow_auto_release_commission','escrow_auto_release')
       OR NEW.reference_type IN ('escrow_auto_release_commission','escrow_auto_release') THEN
      RAISE EXCEPTION 'escrow commission posting is immutable; review compensating evidence' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
  END IF;
  IF NEW.reference_type IN ('escrow_auto_release_commission','escrow_auto_release') THEN
    IF NEW.reference_id IS NULL OR NEW.transaction_type<>'commission_collected' OR NEW.amount_cents<=0 THEN
      RAISE EXCEPTION 'invalid escrow commission posting' USING ERRCODE='23514';
    END IF;
    -- A PK serializes even concurrent/repeatable-read attempts. The fence
    -- and credit roll back together. Historical evidence is never silently
    -- interpreted as a successful replay or reconstructed into a balance.
    INSERT INTO platform_escrow_commission_posting_fences(reference_id) VALUES (NEW.reference_id);
    IF EXISTS (SELECT 1 FROM platform_revenue_transactions t WHERE t.reference_id=NEW.reference_id AND t.id<>NEW.id) THEN
      RAISE EXCEPTION 'escrow commission reference already posted or requires review' USING ERRCODE='23505';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;
CREATE TRIGGER trg_platform_escrow_commission_insert
AFTER INSERT ON platform_revenue_transactions
FOR EACH ROW EXECUTE FUNCTION guard_platform_escrow_commission_posting();
CREATE TRIGGER trg_platform_escrow_commission_posting
BEFORE UPDATE OR DELETE ON platform_revenue_transactions
FOR EACH ROW EXECUTE FUNCTION guard_platform_escrow_commission_posting();

CREATE FUNCTION guard_platform_escrow_commission_fence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'escrow commission posting fence is immutable' USING ERRCODE='23514';
END;
$$;
CREATE TRIGGER trg_platform_escrow_commission_fence
BEFORE UPDATE OR DELETE ON platform_escrow_commission_posting_fences
FOR EACH ROW EXECUTE FUNCTION guard_platform_escrow_commission_fence();

-- At read time independently inspect the local accounting ledgers. A
-- payment commission field/status, released escrow, or same amount alone
-- never constitutes evidence of a platform credit. No global balances
-- are returned to the scoped reader. All arithmetic totals are NUMERIC.
CREATE VIEW refund_commission_reconciliation AS
WITH source AS (
  SELECT v.*,r.order_id,
         COALESCE(d.recorded_at,v.recorded_at) AS original_debit_recorded_at,
         COALESCE(p.commission_status,'') AS payment_commission_status,
         (COALESCE(p.commission_status='collected',FALSE) OR p.commission_collected_at IS NOT NULL) AS payment_claims_collected,
         o.delivery_proof_id AS order_proof_id,
         (p.status='success' AND p.refunded_amount_cents=0 AND p.amount_cents=v.principal_cents
          AND p.provider_fees_cents=v.original_fees_cents AND p.commission_cents=v.retained_commission_cents
          AND e.total_amount_cents=v.original_escrow_total_cents AND e.commission_cents=v.retained_commission_cents
          AND e.released_amount_cents=v.released_principal_before_cents
          AND ((v.original_escrow_status='released' AND e.status='released')
           OR (v.original_escrow_status IN ('funds_held','disputed') AND e.status IN ('funds_held','disputed')))
          AND r.status='reserved' AND rf.status='requested'
          AND o.refund_hold_id=v.refund_id
          AND (o.escrow_account_id IS NULL OR o.escrow_account_id=v.escrow_id)
          AND (SELECT count(*) FROM escrow_accounts ee WHERE ee.order_id=o.id AND ee.source_type='order')=1
          AND (SELECT count(*) FROM payments pp WHERE pp.order_id=o.id AND pp.status='success')=1
         ) IS TRUE AS funding_identity_matches
  FROM refund_escrow_consumption_rehearsal v
  JOIN refund_principal_reservations r ON r.refund_id=v.refund_id AND r.shop_id=v.shop_id
    AND r.payment_id=v.payment_id AND r.escrow_id=v.escrow_id
  JOIN payment_refunds rf ON rf.id=v.refund_id AND rf.payment_id=v.payment_id AND rf.shop_id=v.shop_id
  JOIN payments p ON p.id=v.payment_id AND p.shop_id=v.shop_id AND p.order_id=r.order_id
  JOIN orders o ON o.id=r.order_id AND o.shop_id=v.shop_id
  JOIN escrow_accounts e ON e.id=v.escrow_id AND e.source_type='order' AND e.order_id=o.id
  LEFT JOIN refund_settlement_rehearsals d ON d.batch_id=v.reverses_batch_id AND d.kind='debit'
), refs AS (
  SELECT s.*,pr.proof_count,pr.proof_ids,pr.valid_released_proof_count,
         ARRAY[s.refund_id,s.payment_id,s.escrow_id,s.order_id] || pr.proof_ids ||
           ARRAY(SELECT d.id FROM disputes d WHERE d.order_id=s.order_id
                 AND d.payment_id=s.payment_id AND d.shop_id=s.shop_id) AS candidate_refs
  FROM source s
  CROSS JOIN LATERAL (
    SELECT count(*) AS proof_count,COALESCE(array_agg(dp.id ORDER BY dp.id),ARRAY[]::uuid[]) AS proof_ids,
           count(*) FILTER (WHERE dp.escrow_status='released' AND dp.credit_contract_id IS NULL
             AND dp.tontine_voucher_id IS NULL AND dp.created_at<=s.original_debit_recorded_at) AS valid_released_proof_count
    FROM delivery_proofs dp WHERE dp.order_id=s.order_id
  ) pr
), evidence AS (
  SELECT x.*,rev.revenue_count,rev.exact_revenue_count,
         wm.wallet_marker_count,wm.exact_wallet_marker_count,
         (x.funding_identity_matches AND x.proof_count<=1
           AND (x.order_proof_id IS NULL OR x.order_proof_id=ANY(x.proof_ids))) AS source_identity_matches,
         (w.shop_id IS NOT NULL AND w.balance_cents::numeric=wl.ledger_net) AS wallet_ledger_matches,
         (w.shop_id IS NOT NULL AND w.refund_reserved_cents::numeric=wr.reserve_total) AS wallet_reserve_matches
  FROM refs x
  LEFT JOIN merchant_wallets w ON w.shop_id=x.shop_id
  CROSS JOIN LATERAL (
    SELECT count(*) AS revenue_count,
           count(*) FILTER (WHERE x.proof_count=1 AND x.valid_released_proof_count=1
             AND t.reference_id=x.proof_ids[1] AND t.reference_type='escrow_auto_release_commission'
             AND t.transaction_type='commission_collected' AND t.amount_cents=x.retained_commission_cents
             AND t.amount_cents>0 AND t.created_at<=x.original_debit_recorded_at) AS exact_revenue_count
    FROM platform_revenue_transactions t WHERE t.reference_id=ANY(x.candidate_refs)
  ) rev
  CROSS JOIN LATERAL (
    SELECT count(*) AS wallet_marker_count,
           count(*) FILTER (WHERE x.proof_count=1 AND x.valid_released_proof_count=1
             AND t.reference_id=x.proof_ids[1]::text AND t.reference_type='escrow_auto_release'
             AND t.shop_id=x.shop_id AND t.transaction_type='sale_credit' AND t.status='completed'
             AND t.gross_amount_cents=x.original_merchant_entitlement_cents
             AND t.amount_cents>=0 AND t.amount_cents<=t.gross_amount_cents
             AND t.created_at<=x.original_debit_recorded_at) AS exact_wallet_marker_count
    FROM wallet_transactions t
    WHERE t.reference_id=ANY(ARRAY(SELECT u.id::text FROM unnest(x.candidate_refs) AS u(id)))
  ) wm
  CROSS JOIN LATERAL (
    SELECT COALESCE(sum(t.amount_cents::numeric),0) AS ledger_net
    FROM wallet_transactions t WHERE t.shop_id=x.shop_id AND t.status='completed'
  ) wl
  CROSS JOIN LATERAL (
    SELECT COALESCE(sum(r.merchant_hold_cents::numeric+r.merchant_fee_hold_cents::numeric),0) AS reserve_total
    FROM refund_principal_reservations r WHERE r.shop_id=x.shop_id AND r.status='reserved'
  ) wr
), platform_accounts AS (
  SELECT count(*) AS account_count,COALESCE(sum(balance_cents::numeric),0) AS balance,
         COALESCE(sum(total_collected_cents::numeric),0) AS collected
  FROM platform_revenue_accounts
), platform_ledger AS (
  SELECT COALESCE(sum(amount_cents::numeric),0) AS ledger_net,
         COALESCE(sum(amount_cents::numeric) FILTER (WHERE transaction_type='commission_collected'),0) AS collected,
         count(*) FILTER (WHERE transaction_type<>'commission_collected' OR amount_cents<=0) AS unclassified_count
  FROM platform_revenue_transactions
), diagnostic AS (
  SELECT a.*,
    (pa.account_count=1 AND pa.balance=pl.ledger_net AND pa.collected=pl.collected
      AND pl.unclassified_count=0) AS platform_ledger_matches,
    CASE
      WHEN NOT a.source_identity_matches THEN 'source_identity_review_required'
      WHEN a.revenue_count>1 OR a.wallet_marker_count>1 THEN 'duplicate_or_ambiguous_postings_review_required'
      WHEN a.revenue_count<>a.exact_revenue_count OR a.wallet_marker_count<>a.exact_wallet_marker_count
        THEN 'conflicting_local_posting_review_required'
      WHEN a.original_escrow_status<>'released' AND (a.revenue_count<>0 OR a.wallet_marker_count<>0 OR a.payment_claims_collected OR a.valid_released_proof_count>0)
        THEN 'held_commission_conflict_review_required'
      WHEN a.retained_commission_cents=0 AND a.revenue_count=0 THEN 'zero_commission_no_posting_observed'
      WHEN a.original_escrow_status<>'released' THEN 'held_no_local_posting_observed'
      WHEN a.revenue_count=1 AND a.wallet_marker_count=1 THEN 'released_local_commission_posting_matched'
      WHEN a.payment_claims_collected THEN 'claimed_collected_without_match_review_required'
      ELSE 'released_commission_evidence_missing_review_required'
    END AS recognition_status
  FROM evidence a CROSS JOIN platform_accounts pa CROSS JOIN platform_ledger pl
)
SELECT batch_id,refund_id,payment_id,shop_id,escrow_id,kind,reverses_batch_id,
       original_escrow_status,recorded_at,original_debit_recorded_at,statement_timestamp() AS reviewed_at,
       retained_commission_cents,commission_delta_cents,payment_commission_status,payment_claims_collected,
       proof_count,revenue_count,exact_revenue_count,wallet_marker_count,exact_wallet_marker_count,
       source_identity_matches,wallet_ledger_matches,wallet_reserve_matches,platform_ledger_matches,
       recognition_status,
       CASE WHEN recognition_status='released_local_commission_posting_matched'
         THEN retained_commission_cents ELSE 0::bigint END AS matched_local_commission_cents,
       TRUE AS sandbox_only,TRUE AS manual_review_required,
       FALSE AS treasury_verified,FALSE AS commission_credit_allowed,FALSE AS settlement_allowed,
       FALSE AS retry_allowed,FALSE AS release_allowed
FROM diagnostic;

COMMENT ON VIEW refund_commission_reconciliation IS
 'Current local evidence against immutable sandbox facts, not an audit attestation or provider treasury proof. Missing/corrected/legacy history never authorizes a credit. No actual refund/commission settlement.';
COMMENT ON TABLE platform_escrow_commission_posting_fences IS
 'Atomic uniqueness fence for new canonical/legacy auto-release commission credits. Existing historical rows are not rewritten or backfilled.';
