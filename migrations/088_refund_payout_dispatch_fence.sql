-- Sandbox-only durable dispatch fence. No provider call, accounting
-- settlement, provider payout ID, or production permission is introduced.
BEGIN;
CREATE TABLE IF NOT EXISTS refund_payout_dispatch_claims (
  refund_id UUID PRIMARY KEY REFERENCES refund_payout_identities(refund_id),
  claim_id UUID NOT NULL UNIQUE,
  payment_id UUID NOT NULL REFERENCES payments(id),
  shop_id UUID NOT NULL REFERENCES shops(id),
  claimed_by UUID NOT NULL,
  local_reference VARCHAR(64) NOT NULL UNIQUE CHECK (local_reference = 'goshop-refund-' || refund_id::text),
  environment VARCHAR(16) NOT NULL CHECK (environment = 'sandbox'),
  organization_id VARCHAR(128) NOT NULL CHECK (organization_id ~ '^[A-Za-z0-9_-]{1,128}$'),
  project_id VARCHAR(128) NOT NULL CHECK (project_id ~ '^[A-Za-z0-9_-]{1,128}$'),
  payment_method VARCHAR(64) NOT NULL CHECK (payment_method ~ '^[A-Z][A-Z0-9_]{0,63}$'),
  currency VARCHAR(3) NOT NULL CHECK (currency = 'XOF'),
  principal_cents BIGINT NOT NULL CHECK (principal_cents > 0 AND principal_cents % 100 = 0),
  approved_fee_cap_cents BIGINT NOT NULL CHECK (approved_fee_cap_cents >= 0 AND approved_fee_cap_cents % 100 = 0),
  guaranteed_fee_ceiling_cents BIGINT NOT NULL CHECK (guaranteed_fee_ceiling_cents >= 0 AND guaranteed_fee_ceiling_cents % 100 = 0),
  exclusively_reserved_debit_cents BIGINT NOT NULL CHECK (exclusively_reserved_debit_cents > 0 AND exclusively_reserved_debit_cents % 100 = 0),
  fee_guarantee_id VARCHAR(255) NOT NULL CHECK (fee_guarantee_id ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$'),
  liquidity_guarantee_id VARCHAR(255) NOT NULL CHECK (liquidity_guarantee_id ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$'),
  guarantee_observed_at TIMESTAMPTZ NOT NULL,
  guarantee_valid_until TIMESTAMPTZ NOT NULL,
  payin_observed_at TIMESTAMPTZ NOT NULL,
  payin_recorded_at TIMESTAMPTZ NOT NULL,
  identity_prepared_at TIMESTAMPTZ NOT NULL,
  principal_reserved_at TIMESTAMPTZ NOT NULL,
  status VARCHAR(32) NOT NULL CHECK (status IN ('prepared','submission_uncertain','cancelled_unsubmitted')),
  claimed_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  submission_started_at TIMESTAMPTZ,
  cancelled_at TIMESTAMPTZ,
  FOREIGN KEY (refund_id, payin_observed_at) REFERENCES refund_payin_observations(refund_id, observed_at),
  UNIQUE (environment, organization_id, project_id, fee_guarantee_id),
  UNIQUE (environment, organization_id, project_id, liquidity_guarantee_id),
  CHECK (guaranteed_fee_ceiling_cents <= approved_fee_cap_cents),
  CHECK (principal_cents::numeric + approved_fee_cap_cents::numeric <= 9223372036854775807),
  CHECK (exclusively_reserved_debit_cents::numeric >= principal_cents::numeric + guaranteed_fee_ceiling_cents::numeric),
  CHECK (guarantee_valid_until > guarantee_observed_at),
  CHECK ((status = 'prepared' AND submission_started_at IS NULL AND cancelled_at IS NULL)
    OR (status = 'submission_uncertain' AND submission_started_at IS NOT NULL AND cancelled_at IS NULL)
    OR (status = 'cancelled_unsubmitted' AND submission_started_at IS NULL AND cancelled_at IS NOT NULL))
);

-- Reuse the prior pay-in capture guard to lock the current refund, wallet,
-- escrow, payment, payout identity, reservation and adjudication. This
-- checks the live local facts without holding locks over provider reads.
CREATE OR REPLACE FUNCTION validate_refund_dispatch_claim(c refund_payout_dispatch_claims)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE ev refund_payin_evidence%ROWTYPE;
BEGIN
  IF c.environment <> 'sandbox' OR c.guarantee_observed_at > clock_timestamp()
    OR c.guarantee_observed_at < clock_timestamp() - interval '2 minutes'
    OR c.guarantee_valid_until <= clock_timestamp()
    OR c.payin_observed_at > clock_timestamp()
    OR c.payin_observed_at < clock_timestamp() - interval '2 minutes'
    OR c.payin_recorded_at > clock_timestamp()
    OR c.payin_recorded_at < clock_timestamp() - interval '2 minutes' THEN
    RAISE EXCEPTION 'refund payout claim guarantee or evidence expired or unavailable' USING ERRCODE = '23514';
  END IF;
  PERFORM 1 FROM payment_refunds rf WHERE rf.id = c.refund_id AND rf.payment_id = c.payment_id
    AND rf.shop_id = c.shop_id AND rf.status = 'requested' FOR UPDATE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'refund payout claim requires an unsubmitted refund' USING ERRCODE = '23514';
  END IF;
  SELECT * INTO ev FROM refund_payin_evidence e WHERE e.refund_id = c.refund_id FOR SHARE NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'refund payout claim requires durable pay-in evidence' USING ERRCODE = '23514';
  END IF;
  PERFORM validate_refund_payin_capture(ev, c.payin_observed_at);
  PERFORM 1 FROM refund_payout_preflight_context v WHERE v.refund_id = c.refund_id
    AND v.payment_id = c.payment_id AND v.shop_id = c.shop_id AND v.current_owner = c.claimed_by::text
    AND v.local_reference = c.local_reference AND v.environment = c.environment
    AND v.organization_id = c.organization_id AND v.project_id = c.project_id
    AND v.payment_method = c.payment_method AND v.currency = c.currency
    AND v.amount_cents = c.principal_cents AND v.fee_cap_cents = c.approved_fee_cap_cents
    AND v.prepared_at = c.identity_prepared_at AND v.reserved_at = c.principal_reserved_at
    AND v.payin_status = 'fresh' AND v.observed_at = c.payin_observed_at AND v.recorded_at = c.payin_recorded_at;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'refund payout claim no longer matches current funding' USING ERRCODE = '23514';
  END IF;
END;
$$;

CREATE OR REPLACE FUNCTION protect_refund_payout_dispatch_claim()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'INSERT' THEN
    IF NEW.status <> 'prepared' OR NEW.submission_started_at IS NOT NULL OR NEW.cancelled_at IS NOT NULL THEN
      RAISE EXCEPTION 'new payout claim must be prepared and unsent' USING ERRCODE = '23514';
    END IF;
    PERFORM validate_refund_dispatch_claim(NEW);
    NEW.claimed_at := clock_timestamp();
    RETURN NEW;
  ELSIF TG_OP = 'DELETE' THEN
    -- No runtime delete operation. Retention/test cleanup is only possible
    -- after atomic cancellation of a claim that never entered uncertainty.
    IF OLD.status <> 'cancelled_unsubmitted' OR NOT EXISTS (
      SELECT 1 FROM payment_refunds rf WHERE rf.id = OLD.refund_id AND rf.status = 'cancelled'
    ) THEN
      RAISE EXCEPTION 'active or uncertain refund payout claim cannot be deleted' USING ERRCODE = '23514';
    END IF;
    RETURN OLD;
  END IF;

  IF (to_jsonb(NEW) - ARRAY['status','submission_started_at','cancelled_at']) IS DISTINCT FROM
     (to_jsonb(OLD) - ARRAY['status','submission_started_at','cancelled_at'])
    OR OLD.status <> 'prepared' OR NEW.status NOT IN ('submission_uncertain','cancelled_unsubmitted') THEN
    RAISE EXCEPTION 'refund payout claim is immutable or already fenced' USING ERRCODE = '23514';
  END IF;
  IF NEW.status = 'submission_uncertain' THEN
    PERFORM validate_refund_dispatch_claim(OLD);
    NEW.submission_started_at := clock_timestamp();
    NEW.cancelled_at := NULL;
  ELSE
    PERFORM 1 FROM payment_refunds rf WHERE rf.id = OLD.refund_id AND rf.status = 'requested' FOR UPDATE NOWAIT;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'only a prepared unsent refund may be cancelled' USING ERRCODE = '23514';
    END IF;
    NEW.submission_started_at := NULL;
    NEW.cancelled_at := clock_timestamp();
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_payout_dispatch_claim ON refund_payout_dispatch_claims;
CREATE TRIGGER trg_refund_payout_dispatch_claim BEFORE INSERT OR UPDATE OR DELETE ON refund_payout_dispatch_claims
FOR EACH ROW EXECUTE FUNCTION protect_refund_payout_dispatch_claim();

-- A prepared claim may be cancelled only together with its refund and hold.
CREATE OR REPLACE FUNCTION check_cancelled_refund_dispatch_claim()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM payment_refunds rf WHERE rf.id = NEW.refund_id AND rf.status = 'cancelled')
     OR EXISTS (SELECT 1 FROM refund_principal_reservations r WHERE r.refund_id = NEW.refund_id AND r.status = 'reserved') THEN
    RAISE EXCEPTION 'payout claim cancellation requires atomic unsent refund cancellation' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_cancelled_refund_dispatch_claim ON refund_payout_dispatch_claims;
CREATE CONSTRAINT TRIGGER trg_cancelled_refund_dispatch_claim AFTER UPDATE ON refund_payout_dispatch_claims
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.status = 'cancelled_unsubmitted')
  EXECUTE FUNCTION check_cancelled_refund_dispatch_claim();

-- Prevent direct release/cancellation writes while a prepared or uncertain
-- claim still exists. Lock the common refund row even for direct reservation
-- updates so a concurrent claim cannot pass and then lose its funding.
CREATE OR REPLACE FUNCTION protect_dispatch_claim_reservation()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM 1 FROM payment_refunds rf WHERE rf.id = OLD.refund_id FOR UPDATE NOWAIT;
  IF EXISTS (SELECT 1 FROM refund_payout_dispatch_claims c WHERE c.refund_id = OLD.refund_id
    AND c.status IN ('prepared','submission_uncertain')) THEN
    RAISE EXCEPTION 'active refund payout claim protects principal and fees' USING ERRCODE = '23514';
  END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_dispatch_claim_reservation ON refund_principal_reservations;
CREATE TRIGGER trg_dispatch_claim_reservation BEFORE UPDATE OR DELETE ON refund_principal_reservations
FOR EACH ROW EXECUTE FUNCTION protect_dispatch_claim_reservation();

CREATE OR REPLACE FUNCTION protect_claimed_refund_intent()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM refund_payout_dispatch_claims c WHERE c.refund_id = OLD.id
    AND c.status IN ('prepared','submission_uncertain')) THEN
    RAISE EXCEPTION 'active refund payout claim requires explicit reconciliation' USING ERRCODE = '23514';
  END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_claimed_refund_intent ON payment_refunds;
CREATE TRIGGER trg_claimed_refund_intent BEFORE UPDATE OR DELETE ON payment_refunds
FOR EACH ROW EXECUTE FUNCTION protect_claimed_refund_intent();

COMMENT ON TABLE refund_payout_dispatch_claims IS
 'Sandbox-only one-shot pre-submission fence. Uncertainty never expires into retry or compensation. No provider payout identity, dispatch permission, or settlement.';
COMMIT;
