-- Atomic rehearsal of the proposed accounting transition. Never a production
-- settlement: the actual wallet, escrow, commission, refund and hold stay intact.
CREATE TABLE refund_settlement_rehearsals (
  batch_id UUID PRIMARY KEY REFERENCES refund_payout_shadow_batches(batch_id),
  refund_id UUID NOT NULL REFERENCES payment_refunds(id),
  payment_id UUID NOT NULL REFERENCES payments(id),
  shop_id UUID NOT NULL REFERENCES shops(id),
  escrow_id UUID NOT NULL REFERENCES escrow_accounts(id),
  kind VARCHAR(8) NOT NULL CHECK (kind IN ('debit','recredit')),
  reverses_batch_id UUID UNIQUE REFERENCES refund_settlement_rehearsals(batch_id),
  principal_cents BIGINT NOT NULL CHECK (principal_cents > 0),
  wallet_debit_cents BIGINT NOT NULL CHECK (wallet_debit_cents >= 0),
  wallet_hold_cents BIGINT NOT NULL CHECK (wallet_hold_cents >= wallet_debit_cents),
  escrow_debit_cents BIGINT NOT NULL CHECK (escrow_debit_cents >= 0),
  outgoing_fee_cents BIGINT NOT NULL CHECK (outgoing_fee_cents >= 0),
  retained_commission_cents BIGINT NOT NULL CHECK (retained_commission_cents >= 0),
  wallet_balance_before BIGINT NOT NULL,
  wallet_held_before BIGINT NOT NULL CHECK (wallet_held_before >= 0),
  wallet_reserved_before BIGINT NOT NULL CHECK (wallet_reserved_before >= wallet_hold_cents),
  wallet_debt_before BIGINT NOT NULL CHECK (wallet_debt_before >= 0),
  wallet_frozen_before BOOLEAN NOT NULL,
  wallet_ledger_net_before NUMERIC NOT NULL,
  escrow_status_before TEXT NOT NULL,
  recorded_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  UNIQUE (refund_id, kind),
  CHECK (wallet_debit_cents::numeric + escrow_debit_cents::numeric = principal_cents::numeric + outgoing_fee_cents::numeric),
  CHECK (wallet_balance_before::numeric >= wallet_held_before::numeric + wallet_reserved_before::numeric),
  CHECK ((kind='debit' AND reverses_batch_id IS NULL) OR (kind='recredit' AND reverses_batch_id IS NOT NULL))
);

CREATE FUNCTION guard_refund_settlement_rehearsal() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  b refund_payout_shadow_batches%ROWTYPE;
  r refund_principal_reservations%ROWTYPE;
  w merchant_wallets%ROWTYPE;
  prior refund_settlement_rehearsals%ROWTYPE;
  esc_status TEXT;
  reserve_total NUMERIC;
BEGIN
  IF TG_OP <> 'INSERT' THEN
    RAISE EXCEPTION 'refund settlement rehearsals are immutable' USING ERRCODE='23514';
  END IF;

  -- Same lock as outcome recording; no provider read or write occurs here.
  PERFORM 1 FROM payment_refunds rf WHERE rf.id=NEW.refund_id
    AND rf.payment_id=NEW.payment_id AND rf.shop_id=NEW.shop_id
    AND rf.status='requested' FOR UPDATE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'settlement rehearsal requires unresolved matching refund' USING ERRCODE='23514';
  END IF;
  SELECT * INTO b FROM refund_payout_shadow_batches s WHERE s.batch_id=NEW.batch_id
    AND s.refund_id=NEW.refund_id AND s.payment_id=NEW.payment_id AND s.shop_id=NEW.shop_id
    AND s.environment='sandbox';
  IF NOT FOUND THEN
    RAISE EXCEPTION 'settlement rehearsal requires matching sandbox journal' USING ERRCODE='23514';
  END IF;

  -- Revalidate the protected funding facts and current escrow under locks.
  -- NOWAIT fails closed rather than reversing the lock order with a release.
  SELECT rv.* INTO r FROM refund_principal_reservations rv
  JOIN payment_refunds rf ON rf.id=rv.refund_id AND rf.shop_id=rv.shop_id AND rf.payment_id=rv.payment_id
  JOIN payments p ON p.id=rv.payment_id AND p.shop_id=rv.shop_id
  JOIN orders o ON o.id=rv.order_id AND o.shop_id=rv.shop_id AND p.order_id=o.id
  JOIN escrow_accounts e ON e.id=rv.escrow_id AND e.order_id=o.id AND e.source_type='order'
  JOIN refund_payout_dispatch_claims c ON c.claim_id=b.claim_id AND c.refund_id=rv.refund_id
    AND c.payment_id=rv.payment_id AND c.shop_id=rv.shop_id
  JOIN refund_merchant_fault_decisions fd ON fd.refund_id=rv.fault_decision_id
    AND fd.payment_id=rv.payment_id AND fd.shop_id=rv.shop_id
  JOIN disputes d ON d.id=fd.dispute_id AND d.order_id=o.id AND d.payment_id=p.id AND d.shop_id=p.shop_id
  WHERE rv.refund_id=b.refund_id AND rv.payment_id=b.payment_id AND rv.shop_id=b.shop_id
    AND rv.status='reserved' AND rv.fault_decision_id=b.refund_id AND rv.commission_reversal_cents=0
    AND rv.principal_cents=b.principal_cents AND rv.gross_cents=b.principal_cents
    AND rf.amount_cents=b.principal_cents AND p.status='success' AND p.refunded_amount_cents=0
    AND p.amount_cents=b.principal_cents AND p.provider_fees_cents=b.original_fees_cents
    AND p.commission_cents=b.retained_commission_cents
    AND o.refund_hold_id=b.refund_id AND e.total_amount_cents=b.principal_cents-b.original_fees_cents
    AND e.commission_cents=b.retained_commission_cents AND rv.escrow_already_released=b.escrow_already_released
    AND rv.escrow_contribution_cents=b.escrow_contribution_cents AND rv.merchant_hold_cents=b.merchant_principal_cents
    AND rv.original_fees_cents=b.original_fees_cents AND rv.original_commission_cents=b.retained_commission_cents
    AND rv.merchant_fee_hold_cents=c.approved_fee_cap_cents AND rv.reserved_at=c.principal_reserved_at
    AND fd.amount_cents=b.principal_cents AND fd.outgoing_fee_cap_cents=rv.merchant_fee_hold_cents
    AND d.status IN ('pending','under_review')
    AND c.status='submission_uncertain' AND c.environment='sandbox'
    AND b.outgoing_fee_cents<=c.guaranteed_fee_ceiling_cents
    AND ((rv.escrow_already_released AND e.status='released' AND e.released_amount_cents=e.total_amount_cents-e.commission_cents)
      OR (NOT rv.escrow_already_released AND e.status IN ('funds_held','disputed') AND e.released_amount_cents=0))
  FOR SHARE OF rv,p,o,e,c,fd,d NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'settlement rehearsal funding changed' USING ERRCODE='23514';
  END IF;

  IF NOT EXISTS (SELECT 1 FROM refund_payout_outcome_review v WHERE v.refund_id=b.refund_id
      AND v.payment_id=b.payment_id AND v.shop_id=b.shop_id AND NOT v.fee_anomaly AND NOT v.recredit_anomaly
      AND ((b.kind='debit' AND v.outcome_status='success_observed' AND NOT v.full_recredit_observed)
        OR (b.kind='recredit' AND v.outcome_status='conflicting_terminal_outcomes' AND v.full_recredit_observed))) THEN
    RAISE EXCEPTION 'settlement rehearsal outcome requires review' USING ERRCODE='23514';
  END IF;
  IF b.kind='recredit' THEN
    SELECT * INTO prior FROM refund_settlement_rehearsals s WHERE s.batch_id=b.reverses_batch_id
      AND s.kind='debit' AND s.refund_id=b.refund_id AND s.shop_id=b.shop_id AND s.payment_id=b.payment_id
      AND s.principal_cents=b.principal_cents AND s.wallet_debit_cents=b.merchant_principal_cents+b.outgoing_fee_cents
      AND s.escrow_debit_cents=b.escrow_contribution_cents AND s.outgoing_fee_cents=b.outgoing_fee_cents
      AND s.wallet_hold_cents=r.merchant_hold_cents+r.merchant_fee_hold_cents
      AND s.retained_commission_cents=b.retained_commission_cents AND s.escrow_id=r.escrow_id;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'recredit rehearsal requires exact prior debit rehearsal' USING ERRCODE='23514';
    END IF;
  END IF;
  SELECT * INTO w FROM merchant_wallets WHERE shop_id=b.shop_id FOR UPDATE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'rehearsal wallet missing' USING ERRCODE='23514';
  END IF;
  SELECT COALESCE(sum(merchant_hold_cents::numeric+merchant_fee_hold_cents::numeric),0)
  INTO reserve_total FROM refund_principal_reservations WHERE shop_id=b.shop_id AND status='reserved';
  IF w.refund_reserved_cents::numeric<>reserve_total THEN
    RAISE EXCEPTION 'settlement rehearsal reserve counter mismatch' USING ERRCODE='23514';
  END IF;
  SELECT status INTO esc_status FROM escrow_accounts WHERE id=r.escrow_id;

  -- Derive every value server-side. The caller supplies only identity.
  NEW.escrow_id:=r.escrow_id;
  NEW.kind:=b.kind;
  NEW.reverses_batch_id:=b.reverses_batch_id;
  NEW.principal_cents:=b.principal_cents;
  NEW.wallet_debit_cents:=b.merchant_principal_cents+b.outgoing_fee_cents;
  NEW.wallet_hold_cents:=r.merchant_hold_cents+r.merchant_fee_hold_cents;
  NEW.escrow_debit_cents:=b.escrow_contribution_cents;
  NEW.outgoing_fee_cents:=b.outgoing_fee_cents;
  NEW.retained_commission_cents:=b.retained_commission_cents;
  NEW.wallet_balance_before:=w.balance_cents;
  NEW.wallet_held_before:=w.held_cents;
  NEW.wallet_reserved_before:=w.refund_reserved_cents;
  NEW.wallet_debt_before:=w.debt_cents;
  NEW.wallet_frozen_before:=w.is_frozen;
  SELECT COALESCE(sum(amount_cents::numeric),0) INTO NEW.wallet_ledger_net_before
    FROM wallet_transactions WHERE shop_id=b.shop_id AND status='completed';
  NEW.escrow_status_before:=esc_status;
  NEW.recorded_at:=clock_timestamp();
  RETURN NEW;
END;
$$;

CREATE TRIGGER trg_refund_settlement_rehearsal BEFORE INSERT OR UPDATE OR DELETE ON refund_settlement_rehearsals
FOR EACH ROW EXECUTE FUNCTION guard_refund_settlement_rehearsal();

-- Signed deltas (recredit is the exact inverse of the debit). These are
-- proposed changes in an isolated rehearsal, not available funds. The
-- real reservation and uncertainty fence must remain active.
CREATE VIEW refund_settlement_rehearsal_effects AS
SELECT s.batch_id,s.refund_id,s.payment_id,s.shop_id,s.kind,s.reverses_batch_id,
       s.escrow_id,s.principal_cents,s.outgoing_fee_cents,s.retained_commission_cents,
       k.sign*s.wallet_debit_cents AS wallet_balance_delta_cents,
       k.sign*s.wallet_debit_cents AS wallet_ledger_delta_cents,
       k.sign*s.wallet_hold_cents AS wallet_reserved_delta_cents,
       k.sign*s.escrow_debit_cents AS escrow_liability_delta_cents,
       -k.sign*s.principal_cents AS refunded_principal_delta_cents,
       k.sign*(s.principal_cents+s.outgoing_fee_cents) AS provider_cash_delta_cents,
       0::bigint AS commission_delta_cents,
       s.wallet_hold_cents-s.wallet_debit_cents AS unused_fee_ceiling_cents,
       s.wallet_balance_before::numeric=s.wallet_ledger_net_before AS wallet_ledger_matched_at_recording,
       s.wallet_frozen_before,s.wallet_debt_before,s.escrow_status_before,s.recorded_at,
       CASE WHEN s.kind='debit' THEN 'would_settle' ELSE 'would_restore_hold_review' END AS projected_refund_state,
       TRUE AS sandbox_only,FALSE AS settlement_allowed,FALSE AS retry_allowed
FROM refund_settlement_rehearsals s
CROSS JOIN LATERAL (SELECT CASE WHEN s.kind='debit' THEN -1::bigint ELSE 1::bigint END AS sign) k;

COMMENT ON TABLE refund_settlement_rehearsals IS
 'Immutable atomic preparation using sandbox treasury evidence only. No actual wallet ledger, escrow, commission, status or hold mutation.';
COMMENT ON VIEW refund_settlement_rehearsal_effects IS
 'Hypothetical signed deltas, never authorization or spendable balance; recredit restores the simulated hold, not a retry.';
