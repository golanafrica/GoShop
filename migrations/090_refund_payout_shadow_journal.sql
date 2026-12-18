-- Sandbox-only accounting rehearsal. No production ledger, cash balance,
-- payment/refund status, commission, escrow or merchant hold is modified.
CREATE TABLE IF NOT EXISTS refund_payout_shadow_batches (
  batch_id UUID PRIMARY KEY,
  refund_id UUID NOT NULL REFERENCES refund_payout_outcome_bindings(refund_id),
  payment_id UUID NOT NULL REFERENCES payments(id),
  shop_id UUID NOT NULL REFERENCES shops(id),
  claim_id UUID NOT NULL REFERENCES refund_payout_dispatch_claims(claim_id),
  observation_id UUID NOT NULL REFERENCES refund_payout_outcome_observations(id),
  kind VARCHAR(8) NOT NULL CHECK (kind IN ('debit','recredit')),
  environment VARCHAR(16) NOT NULL CHECK (environment = 'sandbox'),
  organization_id VARCHAR(128) NOT NULL,
  project_id VARCHAR(128) NOT NULL,
  provider_payout_id VARCHAR(204) NOT NULL,
  local_reference VARCHAR(64) NOT NULL,
  currency VARCHAR(3) NOT NULL CHECK (currency = 'XOF'),
  provider_movement_ref VARCHAR(255) NOT NULL CHECK (provider_movement_ref ~ '^[A-Za-z0-9][A-Za-z0-9._:-]{0,254}$'),
  reverses_batch_id UUID UNIQUE REFERENCES refund_payout_shadow_batches(batch_id),
  original_movement_ref VARCHAR(255) NOT NULL DEFAULT '',
  principal_cents BIGINT NOT NULL CHECK (principal_cents > 0 AND principal_cents % 100 = 0),
  escrow_contribution_cents BIGINT NOT NULL CHECK (escrow_contribution_cents >= 0),
  merchant_principal_cents BIGINT NOT NULL CHECK (merchant_principal_cents >= 0),
  original_fees_cents BIGINT NOT NULL CHECK (original_fees_cents >= 0),
  retained_commission_cents BIGINT NOT NULL CHECK (retained_commission_cents >= 0),
  outgoing_fee_cents BIGINT NOT NULL CHECK (outgoing_fee_cents >= 0 AND outgoing_fee_cents % 100 = 0),
  treasury_amount_cents BIGINT NOT NULL CHECK (treasury_amount_cents > 0 AND treasury_amount_cents % 100 = 0),
  escrow_already_released BOOLEAN NOT NULL,
  movement_at TIMESTAMPTZ NOT NULL,
  observed_at TIMESTAMPTZ NOT NULL,
  recorded_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  UNIQUE (refund_id, kind),
  UNIQUE (environment, organization_id, project_id, provider_movement_ref),
  CHECK (escrow_contribution_cents::numeric + merchant_principal_cents::numeric = principal_cents::numeric),
  CHECK (treasury_amount_cents::numeric = principal_cents::numeric + outgoing_fee_cents::numeric),
  CHECK (original_fees_cents::numeric + retained_commission_cents::numeric <= principal_cents::numeric),
  CHECK ((escrow_already_released AND escrow_contribution_cents = 0 AND merchant_principal_cents = principal_cents)
    OR (NOT escrow_already_released AND escrow_contribution_cents::numeric =
      principal_cents::numeric - original_fees_cents::numeric - retained_commission_cents::numeric)),
  CHECK ((kind = 'debit' AND reverses_batch_id IS NULL AND original_movement_ref = '')
    OR (kind = 'recredit' AND reverses_batch_id IS NOT NULL AND original_movement_ref <> ''
      AND provider_movement_ref <> original_movement_ref)),
  CHECK (movement_at <= observed_at)
);

-- Derive the eligible immutable allocation from the 081-089 protected
-- reservation, claim, binding and terminal facts. A provider cash read is
-- still required; this view alone is not permission to book anything.
CREATE OR REPLACE VIEW refund_payout_shadow_context AS
SELECT c.refund_id, c.payment_id, c.shop_id, c.claim_id, o.id AS observation_id,
       k.kind, c.environment, c.organization_id, c.project_id, c.payment_method,
       b.provider_payout_id, c.local_reference, c.currency, c.principal_cents,
       r.escrow_contribution_cents, r.merchant_hold_cents AS merchant_principal_cents,
       r.original_fees_cents, r.original_commission_cents AS retained_commission_cents,
       o.outgoing_fee_cents, c.approved_fee_cap_cents, c.guaranteed_fee_ceiling_cents,
       c.principal_cents + o.outgoing_fee_cents AS treasury_amount_cents,
       r.escrow_already_released, c.submission_started_at,
       d.batch_id AS reverses_batch_id, COALESCE(d.provider_movement_ref,'') AS original_movement_ref,
       COALESCE(d.movement_at,c.submission_started_at) AS earliest_movement_at
FROM refund_payout_dispatch_claims c
JOIN payment_refunds rf ON rf.id=c.refund_id AND rf.payment_id=c.payment_id AND rf.shop_id=c.shop_id
   AND rf.status='requested'
JOIN refund_payout_outcome_bindings b ON b.refund_id=c.refund_id AND b.claim_id=c.claim_id
   AND b.payment_id=c.payment_id AND b.shop_id=c.shop_id
JOIN refund_principal_reservations r ON r.refund_id=c.refund_id AND r.payment_id=c.payment_id AND r.shop_id=c.shop_id
   AND r.status='reserved' AND r.fault_decision_id=c.refund_id AND r.commission_reversal_cents=0
   AND r.principal_cents=c.principal_cents AND r.gross_cents=c.principal_cents
   AND r.merchant_fee_hold_cents=c.approved_fee_cap_cents AND r.reserved_at=c.principal_reserved_at
JOIN refund_payout_outcome_review v ON v.refund_id=c.refund_id AND v.payment_id=c.payment_id AND v.shop_id=c.shop_id
CROSS JOIN (VALUES ('debit'::text),('recredit'::text)) k(kind)
LEFT JOIN refund_payout_shadow_batches d ON d.refund_id=c.refund_id AND d.kind='debit'
JOIN LATERAL (
  SELECT x.id, x.outgoing_fee_cents
  FROM refund_payout_outcome_observations x
  WHERE x.refund_id=c.refund_id AND x.outgoing_fee_cents<=c.guaranteed_fee_ceiling_cents
    AND ((k.kind='debit' AND x.provider_status='SUCCESS' AND COALESCE(x.recredited_cents,0)=0)
      OR (k.kind='recredit' AND x.provider_status='FAILED'
        AND x.recredited_cents::numeric=c.principal_cents::numeric+x.outgoing_fee_cents::numeric))
  ORDER BY x.recorded_at,x.id LIMIT 1
) o ON TRUE
WHERE c.status='submission_uncertain' AND c.environment='sandbox'
  AND NOT v.fee_anomaly AND NOT v.recredit_anomaly
  AND ((k.kind='debit' AND v.outcome_status='success_observed' AND NOT v.full_recredit_observed AND d.batch_id IS NULL)
    OR (k.kind='recredit' AND v.outcome_status='conflicting_terminal_outcomes' AND v.full_recredit_observed
      AND d.batch_id IS NOT NULL AND d.outgoing_fee_cents=o.outgoing_fee_cents
      AND d.principal_cents=c.principal_cents AND d.escrow_contribution_cents=r.escrow_contribution_cents
      AND d.merchant_principal_cents=r.merchant_hold_cents
      AND d.original_fees_cents=r.original_fees_cents AND d.retained_commission_cents=r.original_commission_cents
      AND d.escrow_already_released=r.escrow_already_released))
  AND NOT EXISTS (SELECT 1 FROM refund_payout_shadow_batches z WHERE z.refund_id=c.refund_id AND z.kind=k.kind);

-- The same canonical refund lock as 088/089 ensures that a new contradictory
-- outcome cannot race the eligibility check. No financial write occurs.
CREATE OR REPLACE FUNCTION protect_refund_payout_shadow_batch()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP <> 'INSERT' THEN
    RAISE EXCEPTION 'shadow journal batches are immutable' USING ERRCODE='23514';
  END IF;
  PERFORM 1 FROM payment_refunds rf WHERE rf.id=NEW.refund_id AND rf.payment_id=NEW.payment_id
    AND rf.shop_id=NEW.shop_id AND rf.status='requested' FOR UPDATE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'shadow journal requires unresolved refund' USING ERRCODE='23514';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM refund_payout_shadow_context v
    WHERE v.refund_id=NEW.refund_id AND v.payment_id=NEW.payment_id AND v.shop_id=NEW.shop_id
      AND v.claim_id=NEW.claim_id AND v.observation_id=NEW.observation_id AND v.kind=NEW.kind
      AND v.environment=NEW.environment AND v.organization_id=NEW.organization_id AND v.project_id=NEW.project_id
      AND v.provider_payout_id=NEW.provider_payout_id AND v.local_reference=NEW.local_reference AND v.currency=NEW.currency
      AND v.principal_cents=NEW.principal_cents AND v.escrow_contribution_cents=NEW.escrow_contribution_cents
      AND v.merchant_principal_cents=NEW.merchant_principal_cents AND v.original_fees_cents=NEW.original_fees_cents
      AND v.retained_commission_cents=NEW.retained_commission_cents AND v.outgoing_fee_cents=NEW.outgoing_fee_cents
      AND v.treasury_amount_cents=NEW.treasury_amount_cents AND v.escrow_already_released=NEW.escrow_already_released
      AND v.reverses_batch_id IS NOT DISTINCT FROM NEW.reverses_batch_id AND v.original_movement_ref=NEW.original_movement_ref
      AND NEW.movement_at>=v.earliest_movement_at AND NEW.observed_at>=NEW.movement_at
      AND NEW.observed_at<=clock_timestamp() AND NEW.observed_at>=clock_timestamp()-interval '2 minutes'
  ) THEN
    RAISE EXCEPTION 'shadow journal evidence or allocation mismatch; review required' USING ERRCODE='23514';
  END IF;
  NEW.recorded_at := clock_timestamp();
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_payout_shadow_batch ON refund_payout_shadow_batches;
CREATE TRIGGER trg_refund_payout_shadow_batch BEFORE INSERT OR UPDATE OR DELETE ON refund_payout_shadow_batches
FOR EACH ROW EXECUTE FUNCTION protect_refund_payout_shadow_batch();

-- Each indivisible batch defines all its lines. No partially written
-- journal entry, arbitrary account, or unbalanced posting can exist.
-- CREDIT here is the accounting side of a cash movement, not a wallet credit.
CREATE OR REPLACE VIEW refund_payout_shadow_journal_lines AS
SELECT b.batch_id,b.refund_id,b.payment_id,b.shop_id,b.kind,b.currency,
       l.line_no,l.account_code,l.component,
       CASE WHEN (b.kind='debit')=l.debit_on_payout THEN l.amount_cents ELSE 0::bigint END AS debit_cents,
       CASE WHEN (b.kind='debit')=l.debit_on_payout THEN 0::bigint ELSE l.amount_cents END AS credit_cents
FROM refund_payout_shadow_batches b
CROSS JOIN LATERAL (VALUES
  (1,'merchant_escrow_liability','customer_principal_escrow',b.escrow_contribution_cents,TRUE),
  (2,'merchant_wallet_liability','customer_principal_wallet',b.merchant_principal_cents,TRUE),
  (3,'merchant_wallet_liability','outgoing_provider_fee',b.outgoing_fee_cents,TRUE),
  (4,'provider_cash','payout_principal_and_fee',b.treasury_amount_cents,FALSE)
) l(line_no,account_code,component,amount_cents,debit_on_payout)
WHERE l.amount_cents>0;

CREATE OR REPLACE VIEW refund_payout_shadow_journal_review AS
SELECT v.refund_id,v.payment_id,v.shop_id,v.outcome_status,v.fee_anomaly,v.recredit_anomaly,
       CASE WHEN r.batch_id IS NOT NULL THEN 'shadow_recredited_review_required'
            WHEN d.batch_id IS NOT NULL THEN 'shadow_debited_review_required'
            ELSE 'shadow_not_recorded' END AS shadow_status,
       (COALESCE(d.treasury_amount_cents,0)-COALESCE(r.treasury_amount_cents,0)) AS shadow_net_debit_cents,
       FALSE AS settlement_allowed,FALSE AS retry_allowed
FROM refund_payout_outcome_review v
LEFT JOIN refund_payout_shadow_batches d ON d.refund_id=v.refund_id AND d.kind='debit'
LEFT JOIN refund_payout_shadow_batches r ON r.refund_id=v.refund_id AND r.kind='recredit';
COMMENT ON TABLE refund_payout_shadow_batches IS
 'Immutable sandbox accounting rehearsal with hypothetical independent cash movement evidence. Not the production ledger.';
COMMENT ON VIEW refund_payout_shadow_journal_lines IS
 'Balanced simulated postings derived atomically from each batch; never used in real balance statements.';
