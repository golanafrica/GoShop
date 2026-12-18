-- Sandbox reconciliation evidence only. A terminal observation is not a
-- settlement or permission to retry. The 088 uncertainty fence stays intact.
BEGIN;
CREATE TABLE IF NOT EXISTS refund_payout_outcome_bindings (
  refund_id UUID PRIMARY KEY REFERENCES refund_payout_dispatch_claims(refund_id),
  claim_id UUID NOT NULL UNIQUE REFERENCES refund_payout_dispatch_claims(claim_id),
  payment_id UUID NOT NULL REFERENCES payments(id),
  shop_id UUID NOT NULL REFERENCES shops(id),
  local_reference VARCHAR(64) NOT NULL,
  environment VARCHAR(16) NOT NULL CHECK (environment = 'sandbox'),
  organization_id VARCHAR(128) NOT NULL,
  project_id VARCHAR(128) NOT NULL,
  payment_method VARCHAR(64) NOT NULL,
  currency VARCHAR(3) NOT NULL CHECK (currency = 'XOF'),
  principal_cents BIGINT NOT NULL CHECK (principal_cents > 0 AND principal_cents % 100 = 0),
  provider_payout_id VARCHAR(204) NOT NULL CHECK (provider_payout_id ~ '^YPPO[A-Za-z0-9._-]{1,200}$'),
  bound_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  UNIQUE (environment, organization_id, project_id, provider_payout_id)
);
CREATE TABLE IF NOT EXISTS refund_payout_outcome_observations (
  id UUID PRIMARY KEY,
  refund_id UUID NOT NULL REFERENCES refund_payout_outcome_bindings(refund_id),
  provider_status VARCHAR(7) NOT NULL CHECK (provider_status IN ('SUCCESS','FAILED')),
  outgoing_fee_cents BIGINT NOT NULL CHECK (outgoing_fee_cents >= 0 AND outgoing_fee_cents % 100 = 0),
  -- NULL means no independent proof of project recredit. FAILED alone
  -- never proves the size or even receipt of a treasury recredit.
  recredited_cents BIGINT CHECK (recredited_cents >= 0 AND recredited_cents % 100 = 0),
  observed_at TIMESTAMPTZ NOT NULL,
  recorded_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_refund_payout_outcome_fact
  ON refund_payout_outcome_observations (refund_id, provider_status, outgoing_fee_cents, (COALESCE(recredited_cents, -1)));

CREATE OR REPLACE FUNCTION protect_refund_payout_outcome_binding()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP <> 'INSERT' THEN
    RAISE EXCEPTION 'refund payout outcome binding is immutable' USING ERRCODE = '23514';
  END IF;
  -- Canonical refund lock serializes all claim, cancellation and
  -- reconciliation operations. No dependency on expired preflight proof.
  PERFORM 1 FROM payment_refunds rf WHERE rf.id = NEW.refund_id
    AND rf.payment_id = NEW.payment_id AND rf.shop_id = NEW.shop_id
    AND rf.status = 'requested' FOR UPDATE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'outcome binding requires an unresolved refund' USING ERRCODE = '23514';
  END IF;
  PERFORM 1 FROM refund_payout_dispatch_claims c
  WHERE c.refund_id = NEW.refund_id AND c.claim_id = NEW.claim_id
    AND c.payment_id = NEW.payment_id AND c.shop_id = NEW.shop_id
    AND c.status = 'submission_uncertain' AND c.submission_started_at IS NOT NULL
    AND c.local_reference = NEW.local_reference AND c.environment = NEW.environment
    AND c.organization_id = NEW.organization_id AND c.project_id = NEW.project_id
    AND c.payment_method = NEW.payment_method AND c.currency = NEW.currency
    AND c.principal_cents = NEW.principal_cents
  FOR SHARE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'outcome binding does not match uncertain claim' USING ERRCODE = '23514';
  END IF;
  NEW.bound_at := clock_timestamp();
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_payout_outcome_binding ON refund_payout_outcome_bindings;
CREATE TRIGGER trg_refund_payout_outcome_binding BEFORE INSERT OR UPDATE OR DELETE ON refund_payout_outcome_bindings
FOR EACH ROW EXECUTE FUNCTION protect_refund_payout_outcome_binding();

CREATE OR REPLACE FUNCTION protect_refund_payout_outcome_observation()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE started TIMESTAMPTZ;
DECLARE principal BIGINT;
BEGIN
  IF TG_OP <> 'INSERT' THEN
    RAISE EXCEPTION 'refund payout outcome observations are immutable' USING ERRCODE = '23514';
  END IF;
  PERFORM 1 FROM payment_refunds rf WHERE rf.id = NEW.refund_id AND rf.status = 'requested' FOR UPDATE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'outcome observation requires an unresolved refund' USING ERRCODE = '23514';
  END IF;
  SELECT c.submission_started_at, c.principal_cents INTO started, principal
  FROM refund_payout_dispatch_claims c JOIN refund_payout_outcome_bindings b
    ON b.refund_id = c.refund_id AND b.claim_id = c.claim_id
  WHERE c.refund_id = NEW.refund_id AND c.status = 'submission_uncertain'
  FOR SHARE OF c, b NOWAIT;
  IF NOT FOUND OR started IS NULL OR NEW.observed_at < started
     OR NEW.observed_at > clock_timestamp()
     OR NEW.observed_at < clock_timestamp() - INTERVAL '2 minutes'
     OR principal::numeric + NEW.outgoing_fee_cents::numeric > 9223372036854775807 THEN
    RAISE EXCEPTION 'outcome observation is stale or does not match uncertain claim' USING ERRCODE = '23514';
  END IF;
  NEW.recorded_at := clock_timestamp();
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_payout_outcome_observation ON refund_payout_outcome_observations;
CREATE TRIGGER trg_refund_payout_outcome_observation BEFORE INSERT OR UPDATE OR DELETE ON refund_payout_outcome_observations
FOR EACH ROW EXECUTE FUNCTION protect_refund_payout_outcome_observation();

-- An initial provider ID may never be committed without a corresponding
-- validated terminal observation in the same transaction.
CREATE OR REPLACE FUNCTION check_refund_payout_outcome_binding_observed()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM refund_payout_outcome_observations o WHERE o.refund_id = NEW.refund_id) THEN
    RAISE EXCEPTION 'outcome binding requires an atomic observation' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_payout_outcome_binding_observed ON refund_payout_outcome_bindings;
CREATE CONSTRAINT TRIGGER trg_refund_payout_outcome_binding_observed
AFTER INSERT ON refund_payout_outcome_bindings DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW EXECUTE FUNCTION check_refund_payout_outcome_binding_observed();

-- Monotonic aggregate. Never use "last webhook wins": opposite statuses
-- remain visible permanently regardless of delivery order or duplicates.
CREATE OR REPLACE VIEW refund_payout_outcome_review AS
SELECT c.refund_id, c.payment_id, c.shop_id,
  CASE WHEN COALESCE(x.success_seen,FALSE) AND COALESCE(x.failure_seen,FALSE)
       THEN 'conflicting_terminal_outcomes'
       WHEN COALESCE(x.success_seen,FALSE) THEN 'success_observed'
       WHEN COALESCE(x.failure_seen,FALSE) THEN 'failure_observed'
       ELSE 'awaiting_verified_outcome' END AS outcome_status,
  COALESCE(x.fee_anomaly,FALSE) AS fee_anomaly,
  COALESCE(x.recredit_anomaly,FALSE) AS recredit_anomaly,
  COALESCE(x.full_recredit_observed,FALSE) AS full_recredit_observed,
  COALESCE(x.fact_count,0) AS fact_count
FROM refund_payout_dispatch_claims c
LEFT JOIN LATERAL (
  SELECT bool_or(o.provider_status = 'SUCCESS') AS success_seen,
         bool_or(o.provider_status = 'FAILED') AS failure_seen,
         (bool_or(o.outgoing_fee_cents > c.guaranteed_fee_ceiling_cents)
           OR COUNT(DISTINCT o.outgoing_fee_cents) > 1) AS fee_anomaly,
         (bool_or((o.provider_status = 'SUCCESS' AND o.recredited_cents > 0)
             OR (o.provider_status = 'FAILED' AND o.recredited_cents IS NOT NULL
               AND o.recredited_cents::numeric <> c.principal_cents::numeric + o.outgoing_fee_cents::numeric))
           OR COUNT(DISTINCT o.recredited_cents) FILTER (WHERE o.provider_status = 'FAILED') > 1) AS recredit_anomaly,
         bool_or(o.provider_status = 'FAILED' AND o.recredited_cents::numeric =
             c.principal_cents::numeric + o.outgoing_fee_cents::numeric) AS full_recredit_observed,
         COUNT(*) AS fact_count
  FROM refund_payout_outcome_observations o WHERE o.refund_id = c.refund_id
) x ON TRUE
WHERE c.status = 'submission_uncertain';
COMMENT ON VIEW refund_payout_outcome_review IS
 'Sandbox terminal evidence only; all results require reconciliation, no settlement, retry or release authorization.';
COMMIT;
