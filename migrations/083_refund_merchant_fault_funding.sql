-- The merchant bears non-returned original fees, retained commission and the outgoing fee ceiling.
-- No ledger debit, provider submission or automatic rewrite of historic rows.
BEGIN;
CREATE TABLE IF NOT EXISTS refund_merchant_fault_decisions (
  refund_id UUID PRIMARY KEY REFERENCES payment_refunds(id),
  payment_id UUID NOT NULL REFERENCES payments(id),
  shop_id UUID NOT NULL REFERENCES shops(id),
  dispute_id UUID NOT NULL REFERENCES disputes(id),
  decided_by VARCHAR(36) NOT NULL REFERENCES users(id),
  reason TEXT NOT NULL CHECK (length(btrim(reason)) BETWEEN 1 AND 1000),
  fee_basis TEXT NOT NULL CHECK (length(btrim(fee_basis)) BETWEEN 1 AND 1000),
  amount_cents BIGINT NOT NULL CHECK (amount_cents > 0),
  outgoing_fee_cap_cents BIGINT NOT NULL CHECK (outgoing_fee_cap_cents >= 0),
  decided_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
ALTER TABLE refund_principal_reservations
  ADD COLUMN IF NOT EXISTS merchant_fee_hold_cents BIGINT NOT NULL DEFAULT 0 CHECK (merchant_fee_hold_cents >= 0),
  ADD COLUMN IF NOT EXISTS fault_decision_id UUID REFERENCES refund_merchant_fault_decisions(refund_id);
ALTER TABLE refund_principal_reservations
  DROP CONSTRAINT IF EXISTS refund_fault_hold_check,
  ADD CONSTRAINT refund_fault_hold_check CHECK (
    (fault_decision_id IS NULL AND merchant_fee_hold_cents = 0) OR
    (fault_decision_id IS NOT NULL AND fault_decision_id = refund_id AND commission_reversal_cents = 0
      AND merchant_hold_cents::numeric + merchant_fee_hold_cents::numeric <= 9223372036854775807)
  );

CREATE OR REPLACE FUNCTION protect_refund_merchant_fault_decision()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    IF NEW IS DISTINCT FROM OLD THEN
      RAISE EXCEPTION 'refund fault decision is immutable' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
  END IF;
  IF TG_OP = 'DELETE' THEN
    IF NOT EXISTS (SELECT 1 FROM payment_refunds WHERE id = OLD.refund_id AND status = 'cancelled') THEN
      RAISE EXCEPTION 'active refund fault decision cannot be deleted' USING ERRCODE = '23514';
    END IF;
    RETURN OLD;
  END IF;
  PERFORM 1 FROM payment_refunds rf
    JOIN payments p ON p.id = rf.payment_id AND p.shop_id = rf.shop_id
    JOIN orders o ON o.id = p.order_id AND o.shop_id = p.shop_id
    JOIN disputes d ON d.id = NEW.dispute_id AND d.order_id = o.id AND d.payment_id = p.id AND d.shop_id = p.shop_id
    JOIN shops sh ON sh.id = p.shop_id
    JOIN users u ON u.id = NEW.decided_by
  WHERE rf.id = NEW.refund_id AND rf.payment_id = NEW.payment_id AND rf.shop_id = NEW.shop_id
    AND rf.status = 'requested' AND rf.amount_cents = NEW.amount_cents AND o.refund_hold_id = rf.id
    AND p.status = 'success' AND p.refunded_amount_cents = 0
    AND (p.reference_type IS NULL OR p.reference_type = 'order')
    AND (p.reference_id IS NULL OR p.reference_id = o.id)
    AND d.status IN ('pending','under_review')
    AND u.role IN ('admin','super_admin') AND u.is_active AND u.status = 'active'
    AND sh.is_active AND sh.owner_id <> u.id
    AND NOT EXISTS (SELECT 1 FROM refund_principal_reservations WHERE refund_id = rf.id)
  FOR SHARE OF p,o,rf,d,sh,u NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'refund fault requires authenticated admin evidence and open matching dispute' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_merchant_fault_decision ON refund_merchant_fault_decisions;
CREATE TRIGGER trg_refund_merchant_fault_decision BEFORE INSERT OR UPDATE OR DELETE ON refund_merchant_fault_decisions
  FOR EACH ROW EXECUTE FUNCTION protect_refund_merchant_fault_decision();

CREATE OR REPLACE FUNCTION apply_refund_principal_wallet_hold()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  hold_total NUMERIC;
BEGIN
  IF TG_OP = 'INSERT' THEN
    IF NEW.status <> 'reserved' OR NEW.fault_decision_id IS DISTINCT FROM NEW.refund_id OR NOT EXISTS (
      SELECT 1 FROM payment_refunds rf JOIN payments p ON p.id = rf.payment_id
      JOIN orders o ON o.id = p.order_id AND o.shop_id = p.shop_id
      JOIN escrow_accounts e ON e.order_id = o.id AND e.source_type = 'order'
      JOIN refund_merchant_fault_decisions fd ON fd.refund_id = rf.id AND fd.payment_id = p.id AND fd.shop_id = p.shop_id
      JOIN disputes d ON d.id = fd.dispute_id AND d.order_id = o.id AND d.payment_id = p.id AND d.shop_id = p.shop_id
      WHERE rf.id = NEW.refund_id AND rf.payment_id = NEW.payment_id
        AND rf.shop_id = NEW.shop_id AND p.shop_id = NEW.shop_id
        AND rf.status = 'requested' AND rf.amount_cents = NEW.principal_cents
        AND rf.funding_status = 'escrow_protected' AND o.id = NEW.order_id
        AND o.refund_hold_id = rf.id AND e.id = NEW.escrow_id AND e.status IN ('funds_held','disputed')
        AND d.status IN ('pending','under_review') AND fd.amount_cents = NEW.principal_cents
        AND fd.outgoing_fee_cap_cents = NEW.merchant_fee_hold_cents
        AND p.status = 'success' AND p.refunded_amount_cents = 0
        AND p.amount_cents = NEW.gross_cents AND p.provider_fees_cents = NEW.original_fees_cents
        AND p.commission_cents = NEW.original_commission_cents AND e.commission_cents = NEW.original_commission_cents
        AND e.total_amount_cents = NEW.gross_cents - NEW.original_fees_cents AND e.released_amount_cents = 0
        AND NEW.escrow_contribution_cents = LEAST(NEW.principal_cents, NEW.gross_cents - NEW.original_fees_cents - NEW.original_commission_cents)
      FOR SHARE OF p, o, rf, e, fd, d NOWAIT
    ) THEN
      RAISE EXCEPTION 'invalid refund principal reservation identity' USING ERRCODE = '23514';
    END IF;
    hold_total := NEW.merchant_hold_cents::numeric + NEW.merchant_fee_hold_cents::numeric;
    IF hold_total > 0 THEN
      UPDATE merchant_wallets
        SET refund_reserved_cents = refund_reserved_cents + hold_total::bigint,
            updated_at = NOW()
      WHERE shop_id = NEW.shop_id AND NOT is_frozen
        AND held_cents >= 0 AND debt_cents >= 0
        AND balance_cents::numeric - held_cents::numeric - debt_cents::numeric - refund_reserved_cents::numeric >= hold_total;
      IF NOT FOUND THEN
        RAISE EXCEPTION 'insufficient merchant funds for refund principal' USING ERRCODE = '23514';
      END IF;
    END IF;
    RETURN NEW;
  END IF;

  IF TG_OP = 'DELETE' THEN
    IF OLD.status = 'reserved' THEN
      RAISE EXCEPTION 'active refund principal reservation cannot be deleted' USING ERRCODE = '23514';
    END IF;
    RETURN OLD;
  END IF;

  IF (to_jsonb(NEW) - ARRAY['status','released_at','released_by']) IS DISTINCT FROM
     (to_jsonb(OLD) - ARRAY['status','released_at','released_by']) OR
     OLD.status <> 'reserved' OR NEW.status <> 'released' OR NEW.released_at IS NULL THEN
    RAISE EXCEPTION 'invalid refund principal reservation transition' USING ERRCODE = '23514';
  END IF;
  hold_total := OLD.merchant_hold_cents::numeric + OLD.merchant_fee_hold_cents::numeric;
  IF hold_total > 0 THEN
    UPDATE merchant_wallets
      SET refund_reserved_cents = refund_reserved_cents - hold_total::bigint,
          updated_at = NOW()
    WHERE shop_id = OLD.shop_id AND refund_reserved_cents >= hold_total;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'refund principal hold is inconsistent' USING ERRCODE = '23514';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;


CREATE OR REPLACE FUNCTION ensure_refund_principal_counter()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  expected NUMERIC;
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF OLD.refund_reserved_cents <> 0 THEN
      RAISE EXCEPTION 'wallet with reserved refund principal cannot be deleted' USING ERRCODE = '23514';
    END IF;
    RETURN OLD;
  END IF;
  IF TG_OP = 'INSERT' THEN
    IF NEW.refund_reserved_cents <> 0 THEN
      RAISE EXCEPTION 'new wallet cannot contain reserved refund principal' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
  END IF;
  IF NEW.refund_reserved_cents IS DISTINCT FROM OLD.refund_reserved_cents THEN
    SELECT COALESCE(SUM(merchant_hold_cents::numeric + merchant_fee_hold_cents::numeric), 0) INTO expected
    FROM refund_principal_reservations
    WHERE shop_id = NEW.shop_id AND status = 'reserved';
    IF NEW.refund_reserved_cents <> expected THEN
      RAISE EXCEPTION 'refund principal counter mismatch' USING ERRCODE = '23514';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION protect_refund_payout_identity()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'UPDATE' THEN
    IF NEW IS DISTINCT FROM OLD THEN
      RAISE EXCEPTION 'refund payout identity is immutable' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
  END IF;
  IF TG_OP = 'DELETE' THEN
    -- No production deletion path. Test/retention cleanup can only remove
    -- cancelled, never-submitted records, not an active identity.
    IF OLD.provider_payout_id IS NOT NULL OR NOT EXISTS (
      SELECT 1 FROM payment_refunds rf WHERE rf.id = OLD.refund_id AND rf.status = 'cancelled'
    ) THEN
      RAISE EXCEPTION 'active refund payout identity cannot be deleted' USING ERRCODE = '23514';
    END IF;
    RETURN OLD;
  END IF;

  -- The caller holds the canonical refund locks. A direct SQL writer must
  -- also correlate with the active reservation and current owner; NOWAIT
  -- avoids a reverse-lock-order wait with cancellation or escrow settlement.
  PERFORM 1 FROM refund_principal_reservations rsv
  JOIN payment_refunds rf ON rf.id = rsv.refund_id
  JOIN refund_merchant_fault_decisions fd ON fd.refund_id = rsv.fault_decision_id AND fd.refund_id = rf.id
  JOIN disputes d ON d.id = fd.dispute_id AND d.payment_id = rf.payment_id AND d.shop_id = rf.shop_id
  JOIN payments p ON p.id = rsv.payment_id AND p.shop_id = rsv.shop_id
  JOIN shops sh ON sh.id = p.shop_id
  JOIN orders o ON o.id = rsv.order_id AND o.shop_id = p.shop_id
  JOIN escrow_accounts esc ON esc.id = rsv.escrow_id AND esc.order_id = o.id
  WHERE rsv.refund_id = NEW.refund_id AND rsv.status = 'reserved'
    AND rsv.payment_id = NEW.payment_id AND rsv.shop_id = NEW.shop_id
    AND d.order_id = o.id AND d.status IN ('pending','under_review')
    AND fd.outgoing_fee_cap_cents = rsv.merchant_fee_hold_cents
    AND rf.payment_id = NEW.payment_id AND rf.shop_id = NEW.shop_id
    AND rf.status = 'requested' AND rf.funding_status = 'escrow_protected'
    AND rf.amount_cents = NEW.amount_cents AND rsv.principal_cents = NEW.amount_cents
    AND p.status = 'success' AND p.refunded_amount_cents = 0
    AND p.provider = 'yenga_pay' AND p.currency = NEW.currency
    AND p.provider_ref = NEW.original_payin_ref
    AND (rf.provider_ref IS NULL OR rf.provider_ref = '' OR rf.provider_ref = p.provider_ref)
    AND p.order_id = o.id AND o.refund_hold_id = rf.id
    AND esc.source_type = 'order' AND esc.status IN ('funds_held','disputed') AND esc.released_amount_cents = 0
    AND sh.is_active AND sh.owner_id = NEW.prepared_by::text
    AND COALESCE(p.metadata->>'seed_fallback', 'false') = 'false'
    AND p.metadata->>'payment_source' = NEW.payin_source
    AND p.customer_phone = NEW.dest_number
    AND CASE
      WHEN p.metadata->>'customer_number' ~ '^[0-9]{8}$'
        THEN '+226' || (p.metadata->>'customer_number')
      WHEN p.metadata->>'customer_number' ~ '^226[0-9]{8}$'
        THEN '+' || (p.metadata->>'customer_number')
      WHEN p.metadata->>'customer_number' ~ '^00226[0-9]{8}$'
        THEN '+' || substring(p.metadata->>'customer_number' FROM 3)
      ELSE p.metadata->>'customer_number'
    END = NEW.dest_number
  FOR SHARE OF p, o, rf, rsv, esc, sh, fd, d NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'invalid refund payout identity' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;


-- Bind the adjudicated amount/identity before reservation as well.
CREATE OR REPLACE FUNCTION protect_adjudicated_refund()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM refund_merchant_fault_decisions WHERE refund_id = OLD.id) THEN
    IF (NEW.id, NEW.payment_id, NEW.shop_id, NEW.amount_cents, NEW.funding_status, NEW.protected_escrow_cents)
       IS DISTINCT FROM (OLD.id, OLD.payment_id, OLD.shop_id, OLD.amount_cents, OLD.funding_status, OLD.protected_escrow_cents)
       OR (NEW.status IS DISTINCT FROM OLD.status AND (NEW.status <> 'cancelled' OR NEW.cancelled_by IS NOT NULL)) THEN
      RAISE EXCEPTION 'adjudicated refund requires internal review' USING ERRCODE = '23514';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_z_adjudicated_refund ON payment_refunds;
CREATE TRIGGER trg_z_adjudicated_refund BEFORE UPDATE ON payment_refunds
  FOR EACH ROW EXECUTE FUNCTION protect_adjudicated_refund();

COMMENT ON COLUMN merchant_wallets.refund_reserved_cents IS
  'Dedicated refund wallet principal plus approved outgoing fee ceiling; neither debit nor external liquidity proof.';
COMMENT ON TABLE refund_merchant_fault_decisions IS
  'Explicit internal administrative finding; never a provider outcome or authorization to pay.';
COMMIT;
