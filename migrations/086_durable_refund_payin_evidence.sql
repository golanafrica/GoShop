-- Durable original-pay-in facts and append-only successful observations.
-- No payout submission, debit or refund state transition.
BEGIN;

CREATE OR REPLACE VIEW refund_payin_eligible_context AS
SELECT pi.refund_id, pi.payment_id, pi.shop_id, pi.local_reference,
         pi.environment, pi.organization_id, pi.project_id, pi.payment_method, pi.amount_cents,
         pi.currency, pi.original_payin_ref, pi.payin_source, pi.dest_number,
         pi.prepared_by, pi.prepared_at, rsv.gross_cents, rsv.original_fees_cents,
               sh.owner_id AS current_owner, rsv.reserved_at
  FROM refund_payout_identities pi
  JOIN refund_principal_reservations rsv ON rsv.refund_id = pi.refund_id AND rsv.payment_id = pi.payment_id AND rsv.shop_id = pi.shop_id
  JOIN payment_refunds rf ON rf.id = pi.refund_id AND rf.payment_id = pi.payment_id AND rf.shop_id = pi.shop_id
  JOIN payments p ON p.id = rf.payment_id AND p.shop_id = rf.shop_id
  JOIN shops sh ON sh.id = p.shop_id AND sh.is_active AND sh.owner_id = pi.prepared_by::text AND sh.owner_id = rsv.reserved_by::text
  JOIN orders o ON o.id = p.order_id AND o.id = rsv.order_id AND o.shop_id = p.shop_id AND o.refund_hold_id = rf.id
  JOIN escrow_accounts esc ON esc.id = rsv.escrow_id AND esc.order_id = o.id AND esc.source_type = 'order'
  JOIN refund_merchant_fault_decisions fd ON fd.refund_id = rsv.fault_decision_id AND fd.refund_id = rf.id
    AND fd.payment_id = p.id AND fd.shop_id = p.shop_id
  JOIN disputes d ON d.id = fd.dispute_id AND d.payment_id = p.id AND d.shop_id = p.shop_id AND d.order_id = o.id
  WHERE pi.provider_payout_id IS NULL AND rsv.status = 'reserved' AND rf.status = 'requested'
    AND p.status = 'success' AND p.refunded_amount_cents = 0 AND p.provider = 'yenga_pay' AND p.currency = 'XOF'
    AND p.currency = pi.currency AND p.provider_ref = pi.original_payin_ref
    AND (rf.provider_ref IS NULL OR rf.provider_ref = '' OR rf.provider_ref = p.provider_ref)
    AND (p.reference_type IS NULL OR p.reference_type = 'order')
    AND (p.reference_id IS NULL OR p.reference_id = o.id)
    AND rf.amount_cents = rsv.principal_cents AND pi.amount_cents = rf.amount_cents
    AND rf.amount_cents = p.amount_cents
    AND p.amount_cents = rsv.gross_cents AND p.provider_fees_cents = rsv.original_fees_cents
    AND p.commission_cents = rsv.original_commission_cents AND rsv.commission_reversal_cents = 0
    AND fd.amount_cents = rf.amount_cents AND fd.outgoing_fee_cap_cents = rsv.merchant_fee_hold_cents
    AND d.status IN ('pending','under_review')
    AND esc.total_amount_cents = rsv.gross_cents - rsv.original_fees_cents
    AND esc.commission_cents = rsv.original_commission_cents
    AND (
      (rsv.escrow_already_released AND esc.status = 'released'
       AND esc.released_amount_cents = esc.total_amount_cents - esc.commission_cents
       AND rsv.escrow_contribution_cents = 0 AND rsv.merchant_hold_cents = rsv.principal_cents
       AND rf.funding_status = 'review_required' AND rf.protected_escrow_cents = 0)
      OR
      (NOT rsv.escrow_already_released AND esc.status IN ('funds_held','disputed')
       AND esc.released_amount_cents = 0 AND rf.funding_status = 'escrow_protected'
       AND rf.protected_escrow_cents = esc.total_amount_cents
       AND rsv.escrow_contribution_cents = LEAST(rsv.principal_cents, rsv.gross_cents - rsv.original_fees_cents - rsv.original_commission_cents))
    )
    AND NOT EXISTS (SELECT 1 FROM payments pp WHERE pp.order_id = o.id AND pp.shop_id = p.shop_id AND pp.id <> p.id
      AND (pp.reference_type IS NULL OR pp.reference_type = 'order') AND pp.status IN ('success','partially_refunded','refunded'))
    AND NOT EXISTS (SELECT 1 FROM escrow_accounts ee WHERE ee.order_id = o.id AND ee.source_type = 'order' AND ee.id <> esc.id)
    AND COALESCE(p.metadata->>'seed_fallback', 'false') = 'false'
    AND p.metadata->>'payment_source' = pi.payin_source AND p.customer_phone = pi.dest_number
          AND CASE pi.payin_source
            WHEN 'OrangeMoneyAPI' THEN 'ORANGE_MONEY' WHEN 'ORANGE_MONEY' THEN 'ORANGE_MONEY'
            WHEN 'MoovMoneyAPI' THEN 'MOOV_MONEY' WHEN 'MOOV_MONEY' THEN 'MOOV_MONEY'
            WHEN 'SankMoneyAPI' THEN 'SANK_MONEY' WHEN 'SANK_MONEY' THEN 'SANK_MONEY'
            WHEN 'TelecelMoneyAPI' THEN 'TELECEL_MONEY' WHEN 'TELECEL_MONEY' THEN 'TELECEL_MONEY'
          END = pi.payment_method
          AND (
            EXISTS (
              SELECT 1 FROM merchant_wallets w WHERE w.shop_id = p.shop_id AND NOT w.is_frozen
                AND w.held_cents >= 0 AND w.debt_cents >= 0
                AND w.refund_reserved_cents::numeric >= rsv.merchant_hold_cents::numeric + rsv.merchant_fee_hold_cents::numeric
                AND w.balance_cents::numeric >= w.held_cents::numeric + w.debt_cents::numeric + w.refund_reserved_cents::numeric
                AND w.refund_reserved_cents::numeric = (
                  SELECT COALESCE(SUM(rr.merchant_hold_cents::numeric + rr.merchant_fee_hold_cents::numeric),0)
                  FROM refund_principal_reservations rr WHERE rr.shop_id = p.shop_id AND rr.status = 'reserved'
                )
            ) OR (
              rsv.merchant_hold_cents = 0 AND rsv.merchant_fee_hold_cents = 0
              AND NOT EXISTS (SELECT 1 FROM merchant_wallets w WHERE w.shop_id = p.shop_id)
              AND NOT EXISTS (SELECT 1 FROM refund_principal_reservations rr WHERE rr.shop_id = p.shop_id
                AND rr.status = 'reserved' AND (rr.merchant_hold_cents > 0 OR rr.merchant_fee_hold_cents > 0))
            )
          )
    AND CASE
      WHEN p.metadata->>'customer_number' ~ '^[0-9]{8}$' THEN '+226' || (p.metadata->>'customer_number')
      WHEN p.metadata->>'customer_number' ~ '^226[0-9]{8}$' THEN '+' || (p.metadata->>'customer_number')
      WHEN p.metadata->>'customer_number' ~ '^00226[0-9]{8}$' THEN '+' || substring(p.metadata->>'customer_number' FROM 3)
      ELSE p.metadata->>'customer_number'
    END = pi.dest_number;

CREATE TABLE IF NOT EXISTS refund_payin_evidence (
  refund_id UUID PRIMARY KEY REFERENCES refund_payout_identities(refund_id)
    REFERENCES refund_principal_reservations(refund_id),
  payment_id UUID NOT NULL REFERENCES payments(id),
  shop_id UUID NOT NULL REFERENCES shops(id),
  verified_by UUID NOT NULL,
  transaction_id VARCHAR(255) NOT NULL CHECK (transaction_id ~ '^YP[A-Za-z0-9._-]*$' AND upper(transaction_id) NOT LIKE 'YPPO%' AND upper(transaction_id) NOT LIKE 'YPCO%'),
  payment_intent_id VARCHAR(255) NOT NULL CHECK (payment_intent_id ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$' AND upper(payment_intent_id) NOT LIKE 'YPPO%' AND upper(payment_intent_id) NOT LIKE 'YPCO%'),
  environment VARCHAR(16) NOT NULL CHECK (environment IN ('sandbox','production')),
  organization_id VARCHAR(128) NOT NULL CHECK (organization_id ~ '^[A-Za-z0-9_-]{1,128}$'),
  payin_project_id VARCHAR(128) NOT NULL CHECK (payin_project_id ~ '^[A-Za-z0-9_-]{1,128}$'),
  net_cents BIGINT NOT NULL CHECK (net_cents > 0 AND net_cents % 100 = 0),
  fees_cents BIGINT NOT NULL CHECK (fees_cents >= 0 AND fees_cents % 100 = 0),
  gross_cents BIGINT NOT NULL CHECK (gross_cents > 0 AND gross_cents % 100 = 0),
  prepared_at TIMESTAMPTZ NOT NULL,
  reserved_at TIMESTAMPTZ NOT NULL,
  first_observed_at TIMESTAMPTZ NOT NULL,
  first_recorded_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  CHECK (net_cents::numeric + fees_cents::numeric = gross_cents::numeric),
  CHECK (transaction_id <> payment_intent_id),
  UNIQUE (environment, organization_id, payin_project_id, transaction_id),
  UNIQUE (environment, organization_id, payin_project_id, payment_intent_id)
);

CREATE TABLE IF NOT EXISTS refund_payin_observations (
  refund_id UUID NOT NULL REFERENCES refund_payin_evidence(refund_id),
  observed_at TIMESTAMPTZ NOT NULL,
  recorded_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (refund_id, observed_at)
);

-- Called only before inserting proof/observation. NOWAIT makes a conflicting
-- cancellation/settlement fail closed rather than waiting in reverse order.
CREATE OR REPLACE FUNCTION validate_refund_payin_capture(e refund_payin_evidence, observed TIMESTAMPTZ)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  IF observed IS NULL OR observed < clock_timestamp() - INTERVAL '2 minutes'
     OR observed > clock_timestamp() + INTERVAL '5 seconds'
     OR observed < e.prepared_at OR observed < e.reserved_at THEN
    RAISE EXCEPTION 'refund pay-in observation is stale or future dated' USING ERRCODE = '23514';
  END IF;

  PERFORM 1 FROM payment_refunds rf WHERE rf.id = e.refund_id AND rf.status = 'requested' FOR UPDATE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'refund pay-in evidence requires an unsubmitted refund' USING ERRCODE = '23514';
  END IF;
  -- Lock the actual wallet before checking its counter and coverage.
  PERFORM 1 FROM merchant_wallets w WHERE w.shop_id = e.shop_id FOR SHARE NOWAIT;
  PERFORM 1 FROM refund_payin_eligible_context v
  WHERE v.refund_id = e.refund_id AND v.payment_id = e.payment_id AND v.shop_id = e.shop_id
    AND v.current_owner = e.verified_by::text
    AND v.environment = e.environment AND v.organization_id = e.organization_id
    AND v.project_id <> e.payin_project_id
    AND v.prepared_at = e.prepared_at AND v.reserved_at = e.reserved_at
    AND v.gross_cents = e.gross_cents AND v.original_fees_cents = e.fees_cents
    AND v.original_payin_ref IN (e.transaction_id, e.payment_intent_id)
  FOR SHARE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'refund pay-in evidence does not match current protected funding' USING ERRCODE = '23514';
  END IF;
END;
$$;

CREATE OR REPLACE FUNCTION protect_refund_payin_evidence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    RAISE EXCEPTION 'refund pay-in evidence is immutable' USING ERRCODE = '23514';
  ELSIF TG_OP = 'DELETE' THEN
    IF NOT EXISTS (SELECT 1 FROM payment_refunds rf WHERE rf.id = OLD.refund_id AND rf.status = 'cancelled')
      OR EXISTS (SELECT 1 FROM refund_payout_identities pi WHERE pi.refund_id = OLD.refund_id AND pi.provider_payout_id IS NOT NULL) THEN
      RAISE EXCEPTION 'active refund pay-in evidence cannot be deleted' USING ERRCODE = '23514';
    END IF;
    RETURN OLD;
  END IF;
  PERFORM validate_refund_payin_capture(NEW, NEW.first_observed_at);
  NEW.first_recorded_at := clock_timestamp();
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_payin_evidence ON refund_payin_evidence;
CREATE TRIGGER trg_refund_payin_evidence BEFORE INSERT OR UPDATE OR DELETE ON refund_payin_evidence
FOR EACH ROW EXECUTE FUNCTION protect_refund_payin_evidence();

CREATE OR REPLACE FUNCTION protect_refund_payin_observation() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE e refund_payin_evidence%ROWTYPE;
BEGIN
  IF TG_OP = 'UPDATE' THEN
    RAISE EXCEPTION 'refund pay-in observations are immutable' USING ERRCODE = '23514';
  ELSIF TG_OP = 'DELETE' THEN
    IF NOT EXISTS (SELECT 1 FROM payment_refunds rf WHERE rf.id = OLD.refund_id AND rf.status = 'cancelled')
      OR EXISTS (SELECT 1 FROM refund_payout_identities pi WHERE pi.refund_id = OLD.refund_id AND pi.provider_payout_id IS NOT NULL) THEN
      RAISE EXCEPTION 'active refund pay-in observation cannot be deleted' USING ERRCODE = '23514';
    END IF;
    RETURN OLD;
  END IF;
  SELECT * INTO e FROM refund_payin_evidence WHERE refund_id = NEW.refund_id FOR SHARE NOWAIT;
  IF NOT FOUND OR NEW.observed_at < e.first_observed_at THEN
    RAISE EXCEPTION 'refund pay-in observation requires an existing matching proof' USING ERRCODE = '23514';
  END IF;
  PERFORM validate_refund_payin_capture(e, NEW.observed_at);
  NEW.recorded_at := clock_timestamp();
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_payin_observation ON refund_payin_observations;
CREATE TRIGGER trg_refund_payin_observation BEFORE INSERT OR UPDATE OR DELETE ON refund_payin_observations
FOR EACH ROW EXECUTE FUNCTION protect_refund_payin_observation();

COMMENT ON TABLE refund_payin_evidence IS 'Immutable normalized original payment facts from the trusted read-only provider adapter; not dispatch authorization.';
COMMENT ON TABLE refund_payin_observations IS 'Append-only timestamped successful reads. A future dispatch claim must perform its own fresh revalidation.';
COMMIT;
