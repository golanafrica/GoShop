-- Fully released ordinary-order refunds reserve principal + outgoing fee ceiling
-- exclusively from the merchant wallet. No debit, settlement or provider call.
BEGIN;
ALTER TABLE refund_principal_reservations
  ADD COLUMN IF NOT EXISTS escrow_already_released BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE refund_principal_reservations
  DROP CONSTRAINT IF EXISTS refund_post_release_wallet_only,
  ADD CONSTRAINT refund_post_release_wallet_only CHECK (
    NOT escrow_already_released OR
    (fault_decision_id IS NOT NULL AND escrow_contribution_cents = 0 AND merchant_hold_cents = principal_cents)
  );
COMMENT ON COLUMN refund_principal_reservations.escrow_already_released IS
  'Funding source snapshot: true means the merchant wallet exclusively covers the approved principal and outgoing fee ceiling.';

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
        AND o.id = NEW.order_id
        AND o.refund_hold_id = rf.id AND e.id = NEW.escrow_id
        AND d.status IN ('pending','under_review') AND fd.amount_cents = NEW.principal_cents
        AND fd.outgoing_fee_cap_cents = NEW.merchant_fee_hold_cents
        AND p.status = 'success' AND p.refunded_amount_cents = 0
        AND p.amount_cents = NEW.gross_cents AND p.provider_fees_cents = NEW.original_fees_cents
        AND p.commission_cents = NEW.original_commission_cents AND e.commission_cents = NEW.original_commission_cents
        AND e.total_amount_cents = NEW.gross_cents - NEW.original_fees_cents
        AND (
          (NEW.escrow_already_released AND e.status = 'released'
           AND e.released_amount_cents = e.total_amount_cents - e.commission_cents
           AND rf.funding_status = 'review_required' AND rf.protected_escrow_cents = 0
           AND NEW.escrow_contribution_cents = 0 AND NEW.merchant_hold_cents = NEW.principal_cents)
          OR
          (NOT NEW.escrow_already_released AND e.status IN ('funds_held','disputed')
           AND e.released_amount_cents = 0 AND rf.funding_status = 'escrow_protected'
           AND rf.protected_escrow_cents = e.total_amount_cents
           AND NEW.escrow_contribution_cents = LEAST(NEW.principal_cents, NEW.gross_cents - NEW.original_fees_cents - NEW.original_commission_cents))
        )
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
    AND rf.status = 'requested'
    AND rf.amount_cents = NEW.amount_cents AND rsv.principal_cents = NEW.amount_cents
    AND p.status = 'success' AND p.refunded_amount_cents = 0
    AND p.provider = 'yenga_pay' AND p.currency = NEW.currency
    AND p.provider_ref = NEW.original_payin_ref
    AND (rf.provider_ref IS NULL OR rf.provider_ref = '' OR rf.provider_ref = p.provider_ref)
    AND p.order_id = o.id AND o.refund_hold_id = rf.id
    AND esc.source_type = 'order'
    AND esc.total_amount_cents = rsv.gross_cents - rsv.original_fees_cents
    AND esc.commission_cents = rsv.original_commission_cents
    AND (
      (rsv.escrow_already_released AND esc.status = 'released'
       AND esc.released_amount_cents = esc.total_amount_cents - esc.commission_cents
       AND rsv.escrow_contribution_cents = 0 AND rsv.merchant_hold_cents = rsv.principal_cents
       AND rf.funding_status = 'review_required' AND rf.protected_escrow_cents = 0)
      OR
      (NOT rsv.escrow_already_released AND esc.status IN ('funds_held','disputed') AND esc.released_amount_cents = 0
       AND rf.funding_status = 'escrow_protected' AND rf.protected_escrow_cents = esc.total_amount_cents)
    )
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



COMMIT;
