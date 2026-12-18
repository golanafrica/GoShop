-- Internal principal hold; never an authorization to submit or settle a payout.
BEGIN;

ALTER TABLE merchant_wallets
  ADD COLUMN IF NOT EXISTS refund_reserved_cents BIGINT NOT NULL DEFAULT 0;
ALTER TABLE merchant_wallets
  DROP CONSTRAINT IF EXISTS merchant_wallets_refund_reserved_check,
  ADD CONSTRAINT merchant_wallets_refund_reserved_check CHECK (
    refund_reserved_cents >= 0 AND
    (refund_reserved_cents = 0 OR
     (held_cents >= 0 AND balance_cents::numeric >= held_cents::numeric + refund_reserved_cents::numeric))
  );

COMMENT ON COLUMN merchant_wallets.refund_reserved_cents IS
  'Dedicated refund principal hold, separate from held_cents; not a debit or external cash proof.';

CREATE TABLE IF NOT EXISTS refund_principal_reservations (
  refund_id UUID PRIMARY KEY REFERENCES payment_refunds(id),
  payment_id UUID NOT NULL REFERENCES payments(id),
  order_id UUID NOT NULL REFERENCES orders(id),
  escrow_id UUID NOT NULL REFERENCES escrow_accounts(id),
  shop_id UUID NOT NULL REFERENCES shops(id),
  principal_cents BIGINT NOT NULL CHECK (principal_cents > 0),
  escrow_contribution_cents BIGINT NOT NULL CHECK (escrow_contribution_cents >= 0),
  merchant_hold_cents BIGINT NOT NULL CHECK (merchant_hold_cents >= 0),
  gross_cents BIGINT NOT NULL CHECK (gross_cents > 0),
  original_fees_cents BIGINT NOT NULL CHECK (original_fees_cents >= 0),
  original_commission_cents BIGINT NOT NULL CHECK (original_commission_cents >= 0),
  commission_reversal_cents BIGINT NOT NULL CHECK (commission_reversal_cents >= 0),
  status VARCHAR(16) NOT NULL CHECK (status IN ('reserved', 'released')),
  reserved_by UUID NOT NULL,
  reserved_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  released_by UUID,
  released_at TIMESTAMPTZ,
  CHECK (principal_cents <= gross_cents AND merchant_hold_cents <= principal_cents
         AND escrow_contribution_cents = principal_cents - merchant_hold_cents),
  CHECK (original_fees_cents <= gross_cents
         AND original_commission_cents <= gross_cents - original_fees_cents
         AND commission_reversal_cents <= original_commission_cents),
  CHECK ((status = 'reserved' AND released_at IS NULL AND released_by IS NULL)
         OR (status = 'released' AND released_at IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_refund_principal_reservations_active
  ON refund_principal_reservations (shop_id) WHERE status = 'reserved';

-- The reservation row and wallet counter move together in the same statement.
-- No balance/ledger or ordinary held_cents mutation occurs. The wallet CHECK
-- prevents any ordinary debit from consuming either pool while a refund hold exists.
CREATE OR REPLACE FUNCTION apply_refund_principal_wallet_hold()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'INSERT' THEN
    IF NEW.status <> 'reserved' OR NOT EXISTS (
      SELECT 1 FROM payment_refunds rf JOIN payments p ON p.id = rf.payment_id
      JOIN orders o ON o.id = p.order_id AND o.shop_id = p.shop_id
      JOIN escrow_accounts e ON e.order_id = o.id AND e.source_type = 'order'
      WHERE rf.id = NEW.refund_id AND rf.payment_id = NEW.payment_id
        AND rf.shop_id = NEW.shop_id AND p.shop_id = NEW.shop_id
        AND rf.status = 'requested' AND rf.amount_cents = NEW.principal_cents
        AND rf.funding_status = 'escrow_protected' AND o.id = NEW.order_id
        AND o.refund_hold_id = rf.id AND e.id = NEW.escrow_id AND e.status = 'funds_held'
    ) THEN
      RAISE EXCEPTION 'invalid refund principal reservation identity' USING ERRCODE = '23514';
    END IF;
    IF NEW.merchant_hold_cents > 0 THEN
      UPDATE merchant_wallets
        SET refund_reserved_cents = refund_reserved_cents + NEW.merchant_hold_cents,
            updated_at = NOW()
      WHERE shop_id = NEW.shop_id AND NOT is_frozen
        AND held_cents >= 0 AND debt_cents >= 0
        AND balance_cents::numeric - held_cents::numeric - debt_cents::numeric - refund_reserved_cents::numeric >= NEW.merchant_hold_cents;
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
  IF OLD.merchant_hold_cents > 0 THEN
    UPDATE merchant_wallets
      SET refund_reserved_cents = refund_reserved_cents - OLD.merchant_hold_cents,
          updated_at = NOW()
    WHERE shop_id = OLD.shop_id AND refund_reserved_cents >= OLD.merchant_hold_cents;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'refund principal hold is inconsistent' USING ERRCODE = '23514';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_refund_principal_wallet_hold ON refund_principal_reservations;
CREATE TRIGGER trg_refund_principal_wallet_hold
  AFTER INSERT OR UPDATE OR DELETE ON refund_principal_reservations
  FOR EACH ROW EXECUTE FUNCTION apply_refund_principal_wallet_hold();

-- While the hold exists, even a stale or unrelated refund status writer
-- cannot claim execution or cancellation. Cancellation releases it first
-- inside the same transaction. A later settlement PR must add a new path.
CREATE OR REPLACE FUNCTION protect_reserved_refund_principal()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF (NEW.status, NEW.amount_cents, NEW.payment_id, NEW.shop_id, NEW.funding_status, NEW.protected_escrow_cents)
       IS DISTINCT FROM
       (OLD.status, OLD.amount_cents, OLD.payment_id, OLD.shop_id, OLD.funding_status, OLD.protected_escrow_cents)
     AND EXISTS (
    SELECT 1 FROM refund_principal_reservations r
    WHERE r.refund_id = OLD.id AND r.status = 'reserved'
  ) THEN
    RAISE EXCEPTION 'refund principal is still reserved' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_reserved_refund_principal_status ON payment_refunds;
CREATE TRIGGER trg_reserved_refund_principal_status
  BEFORE UPDATE OF status, amount_cents, payment_id, shop_id, funding_status, protected_escrow_cents ON payment_refunds
  FOR EACH ROW EXECUTE FUNCTION protect_reserved_refund_principal();

-- Wallet counters cannot be reset by a stale or unrelated writer. Each
-- actual reservation INSERT/UPDATE has already occurred when its AFTER
-- trigger updates the counter; no effect from ON CONFLICT DO NOTHING.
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
    SELECT COALESCE(SUM(merchant_hold_cents), 0) INTO expected
    FROM refund_principal_reservations
    WHERE shop_id = NEW.shop_id AND status = 'reserved';
    IF NEW.refund_reserved_cents <> expected THEN
      RAISE EXCEPTION 'refund principal counter mismatch' USING ERRCODE = '23514';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_principal_counter ON merchant_wallets;
CREATE TRIGGER trg_refund_principal_counter BEFORE INSERT OR UPDATE OF refund_reserved_cents OR DELETE ON merchant_wallets
  FOR EACH ROW EXECUTE FUNCTION ensure_refund_principal_counter();

-- A hold may only be released in a transaction that cancels the unsent
-- refund. A naked release cannot commit. Future settlement requires a
-- dedicated, independently reviewed transition.
CREATE OR REPLACE FUNCTION check_refund_principal_release()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM payment_refunds WHERE id = NEW.refund_id AND status = 'cancelled'
  ) THEN
    RAISE EXCEPTION 'refund principal release requires cancellation' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_refund_principal_release ON refund_principal_reservations;
CREATE CONSTRAINT TRIGGER trg_refund_principal_release
  AFTER UPDATE ON refund_principal_reservations
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
  WHEN (NEW.status = 'released')
  EXECUTE FUNCTION check_refund_principal_release();

COMMIT;
