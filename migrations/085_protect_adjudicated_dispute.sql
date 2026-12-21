-- A finding is not a provider settlement. Until an explicit settlement
-- protocol exists, keep its dispute open and prevent contradictory closure.
BEGIN;
CREATE UNIQUE INDEX IF NOT EXISTS uq_refund_merchant_fault_dispute
  ON refund_merchant_fault_decisions(dispute_id);

CREATE OR REPLACE FUNCTION protect_adjudicated_dispute()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  -- The decision insert also locks this dispute. A concurrent decision and
  -- resolution cannot both commit with contradictory states.
  IF EXISTS (
    SELECT 1 FROM refund_merchant_fault_decisions fd
    JOIN payment_refunds rf ON rf.id = fd.refund_id
    WHERE fd.dispute_id = OLD.id AND rf.status <> 'cancelled'
  ) AND (
    (NEW.id, NEW.shop_id, NEW.order_id, NEW.payment_id, NEW.initiator_id, NEW.initiator_role, NEW.reason, NEW.resolution_notes)
      IS DISTINCT FROM
    (OLD.id, OLD.shop_id, OLD.order_id, OLD.payment_id, OLD.initiator_id, OLD.initiator_role, OLD.reason, OLD.resolution_notes)
    OR (NEW.status IS DISTINCT FROM OLD.status AND NOT (OLD.status = 'pending' AND NEW.status = 'under_review'))
  ) THEN
    RAISE EXCEPTION 'adjudicated dispute requires confirmed refund settlement' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_protect_adjudicated_dispute ON disputes;
CREATE TRIGGER trg_protect_adjudicated_dispute BEFORE UPDATE ON disputes
  FOR EACH ROW EXECUTE FUNCTION protect_adjudicated_dispute();
COMMIT;
