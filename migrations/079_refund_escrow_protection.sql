-- Protect only ordinary order escrows. This is not authority to submit or settle a refund.
BEGIN;

ALTER TABLE payment_refunds
  DROP CONSTRAINT IF EXISTS payment_refunds_status_check,
  ADD CONSTRAINT payment_refunds_status_check CHECK (
    status IN ('requested', 'pending', 'completed', 'failed', 'reconciliation_required', 'cancelled')
  ),
  ADD COLUMN IF NOT EXISTS funding_status VARCHAR(32) NOT NULL DEFAULT 'unassessed',
  ADD COLUMN IF NOT EXISTS protected_escrow_cents BIGINT NOT NULL DEFAULT 0;

ALTER TABLE payment_refunds
  DROP CONSTRAINT IF EXISTS payment_refunds_funding_check,
  ADD CONSTRAINT payment_refunds_funding_check CHECK (
    (funding_status = 'escrow_protected' AND protected_escrow_cents > 0)
    OR (funding_status IN ('unassessed', 'review_required') AND protected_escrow_cents = 0)
  );

ALTER TABLE orders ADD COLUMN IF NOT EXISTS refund_hold_id UUID REFERENCES payment_refunds(id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_orders_refund_hold
  ON orders (refund_hold_id) WHERE refund_hold_id IS NOT NULL;

COMMENT ON COLUMN orders.refund_hold_id IS
  'Exclusive unsubmitted refund intent protecting the order from escrow settlement.';
COMMENT ON COLUMN payment_refunds.protected_escrow_cents IS
  'Snapshot of escrow protected from release, NOT the amount refunded or proof of provider cash availability.';

-- The order is the common lock for refund-intent creation and ordinary escrow
-- settlement, even if escrow was created late or duplicate escrow rows exist.
-- The explicit marker is a locked row value, not a stale pre-lock count.
CREATE OR REPLACE FUNCTION protect_order_escrow_for_refund()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  target_order UUID;
  hold_id UUID;
  owner_shop UUID;
  changes_money BOOLEAN;
BEGIN
  IF TG_OP = 'INSERT' THEN
    IF NEW.source_type <> 'order' THEN RETURN NEW; END IF;
    target_order := NEW.order_id;
    -- A late held escrow may be created, but not a pre-settled one.
    changes_money := NEW.status IN ('released', 'partial_release', 'refunded')
      OR NEW.released_amount_cents <> 0;
  ELSIF TG_OP = 'DELETE' THEN
    IF OLD.source_type <> 'order' THEN RETURN OLD; END IF;
    target_order := OLD.order_id;
    changes_money := TRUE;
  ELSE
    IF OLD.source_type <> 'order' THEN
      IF NEW.source_type = 'order' THEN
        RAISE EXCEPTION 'escrow source cannot be changed to order' USING ERRCODE = '23514';
      END IF;
      RETURN NEW;
    ELSE
      target_order := OLD.order_id;
      IF NEW.source_type IS DISTINCT FROM OLD.source_type OR NEW.order_id IS DISTINCT FROM OLD.order_id THEN
        RAISE EXCEPTION 'order escrow reference is immutable' USING ERRCODE = '23514';
      END IF;
      changes_money := NEW.released_amount_cents IS DISTINCT FROM OLD.released_amount_cents
        OR NEW.total_amount_cents IS DISTINCT FROM OLD.total_amount_cents
        OR NEW.commission_cents IS DISTINCT FROM OLD.commission_cents
        OR (NEW.status IS DISTINCT FROM OLD.status AND NEW.status IN ('released', 'partial_release', 'refunded'));
    END IF;
  END IF;

  IF changes_money OR TG_OP = 'INSERT' THEN
    SELECT o.refund_hold_id, o.shop_id INTO hold_id, owner_shop
      FROM orders o WHERE o.id = target_order FOR UPDATE;
  END IF;
  IF changes_money THEN
    IF hold_id IS NOT NULL OR EXISTS (
      SELECT 1 FROM payment_refunds rf JOIN payments p ON p.id = rf.payment_id
      WHERE p.order_id = target_order AND p.shop_id = owner_shop AND rf.shop_id = owner_shop
        AND (p.reference_type IS NULL OR p.reference_type = 'order')
        AND rf.status IN ('requested', 'pending', 'reconciliation_required')
    ) THEN
      RAISE EXCEPTION 'order escrow is protected by an unresolved refund'
        USING ERRCODE = '23514';
    END IF;
  END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
  RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_escrow_refund_protection ON escrow_accounts;
CREATE TRIGGER trg_escrow_refund_protection
  BEFORE INSERT OR UPDATE OR DELETE ON escrow_accounts
  FOR EACH ROW EXECUTE FUNCTION protect_order_escrow_for_refund();

-- Prevent unrelated/stale order updates from clearing or replacing a marker.
CREATE OR REPLACE FUNCTION protect_order_refund_marker()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.refund_hold_id IS NOT DISTINCT FROM OLD.refund_hold_id THEN RETURN NEW; END IF;
  IF OLD.refund_hold_id IS NOT NULL THEN
    IF NEW.refund_hold_id IS NOT NULL OR NOT EXISTS (
      SELECT 1 FROM payment_refunds rf
      WHERE rf.id = OLD.refund_hold_id AND rf.shop_id = OLD.shop_id AND rf.status = 'cancelled'
    ) THEN
      RAISE EXCEPTION 'active refund hold cannot be cleared or replaced' USING ERRCODE = '23514';
    END IF;
  ELSIF NEW.refund_hold_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM payment_refunds rf JOIN payments p ON p.id = rf.payment_id
    WHERE rf.id = NEW.refund_hold_id AND rf.status = 'requested'
      AND rf.shop_id = NEW.shop_id AND p.shop_id = NEW.shop_id AND p.order_id = NEW.id
      AND (p.reference_type IS NULL OR p.reference_type = 'order')
      AND (p.reference_id IS NULL OR p.reference_id = NEW.id)
  ) THEN
    RAISE EXCEPTION 'invalid order refund hold' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_order_refund_marker ON orders;
CREATE TRIGGER trg_order_refund_marker BEFORE UPDATE OF refund_hold_id ON orders
  FOR EACH ROW EXECUTE FUNCTION protect_order_refund_marker();

-- No existing financial row is rewritten; legacy open refunds are fenced
-- through the explicit lookup above, without inventing funding evidence.
COMMIT;
