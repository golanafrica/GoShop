-- Durable, unsubmitted PAYOUT identity. No provider ID may be assigned yet.
BEGIN;

CREATE TABLE IF NOT EXISTS refund_payout_identities (
  refund_id UUID PRIMARY KEY REFERENCES refund_principal_reservations(refund_id),
  payment_id UUID NOT NULL REFERENCES payments(id),
  shop_id UUID NOT NULL REFERENCES shops(id),
  local_reference VARCHAR(64) NOT NULL UNIQUE
    CHECK (local_reference = 'goshop-refund-' || refund_id::text),
  environment VARCHAR(16) NOT NULL CHECK (environment IN ('sandbox', 'production')),
  organization_id VARCHAR(128) NOT NULL CHECK (organization_id ~ '^[A-Za-z0-9_-]{1,128}$'),
  project_id VARCHAR(128) NOT NULL CHECK (project_id ~ '^[A-Za-z0-9_-]{1,128}$'),
  payment_method VARCHAR(64) NOT NULL CHECK (payment_method ~ '^[A-Z][A-Z0-9_]{0,63}$'),
  amount_cents BIGINT NOT NULL CHECK (amount_cents > 0),
  currency VARCHAR(3) NOT NULL CHECK (currency = 'XOF'),
  original_payin_ref VARCHAR(255) NOT NULL CHECK (
    btrim(original_payin_ref) = original_payin_ref AND original_payin_ref <> ''
    AND upper(original_payin_ref) NOT LIKE 'YPPO%' AND upper(original_payin_ref) NOT LIKE 'YPCO%'
  ),
  payin_source VARCHAR(64) NOT NULL CHECK (payin_source ~ '^[A-Za-z0-9_-]{1,64}$'),
  dest_number VARCHAR(12) NOT NULL CHECK (
    dest_number ~ '^[+]226[0-9]{8}$'
    AND right(dest_number, 8) NOT IN ('70000000','70123456','70707070','78787878','76658060')
  ),
  provider_payout_id VARCHAR(204),
  prepared_by UUID NOT NULL,
  prepared_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT refund_payout_id_format CHECK (
    provider_payout_id IS NULL OR provider_payout_id ~ '^YPPO[A-Za-z0-9._-]{1,200}$'
  ),
  -- Deliberately fail closed until durable dispatch and verified binding exist.
  CONSTRAINT refund_payout_unsubmitted CHECK (provider_payout_id IS NULL)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_refund_payout_provider_identity
  ON refund_payout_identities (environment, organization_id, project_id, provider_payout_id)
  WHERE provider_payout_id IS NOT NULL;

COMMENT ON TABLE refund_payout_identities IS
  'Immutable local payout preparation; joined refund status determines cancellation. No submission or beneficiary verification.';
COMMENT ON COLUMN refund_payout_identities.local_reference IS
  'GoShop correlation identity only; not a provider idempotency guarantee.';
COMMENT ON COLUMN refund_payout_identities.provider_payout_id IS
  'Reserved for a verified future PAYOUT identifier; NULL enforced until dispatch is implemented.';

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
  JOIN payments p ON p.id = rsv.payment_id AND p.shop_id = rsv.shop_id
  JOIN shops sh ON sh.id = p.shop_id
  JOIN orders o ON o.id = rsv.order_id AND o.shop_id = p.shop_id
  JOIN escrow_accounts esc ON esc.id = rsv.escrow_id AND esc.order_id = o.id
  WHERE rsv.refund_id = NEW.refund_id AND rsv.status = 'reserved'
    AND rsv.payment_id = NEW.payment_id AND rsv.shop_id = NEW.shop_id
    AND rf.payment_id = NEW.payment_id AND rf.shop_id = NEW.shop_id
    AND rf.status = 'requested' AND rf.funding_status = 'escrow_protected'
    AND rf.amount_cents = NEW.amount_cents AND rsv.principal_cents = NEW.amount_cents
    AND p.status = 'success' AND p.refunded_amount_cents = 0
    AND p.provider = 'yenga_pay' AND p.currency = NEW.currency
    AND p.provider_ref = NEW.original_payin_ref
    AND (rf.provider_ref IS NULL OR rf.provider_ref = '' OR rf.provider_ref = p.provider_ref)
    AND p.order_id = o.id AND o.refund_hold_id = rf.id
    AND esc.source_type = 'order' AND esc.status = 'funds_held' AND esc.released_amount_cents = 0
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
  FOR SHARE OF p, o, rf, rsv, esc, sh NOWAIT;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'invalid refund payout identity' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_refund_payout_identity ON refund_payout_identities;
CREATE TRIGGER trg_refund_payout_identity BEFORE INSERT OR UPDATE OR DELETE ON refund_payout_identities
  FOR EACH ROW EXECUTE FUNCTION protect_refund_payout_identity();

COMMIT;
