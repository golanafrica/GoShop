-- Migration 100: Harden payments and payment_refunds constraints
BEGIN;

DO $$
BEGIN
IF NOT EXISTS (
SELECT 1
FROM pg_constraint
WHERE conname = 'payments_refunded_amount_lte_amount_check'
AND conrelid = 'payments'::regclass
) THEN
ALTER TABLE payments
ADD CONSTRAINT payments_refunded_amount_lte_amount_check
CHECK (refunded_amount_cents <= amount_cents) NOT VALID;
ALTER TABLE payments
VALIDATE CONSTRAINT payments_refunded_amount_lte_amount_check;
END IF;
END $$;

DO $$
BEGIN
IF NOT EXISTS (
SELECT 1
FROM pg_constraint
WHERE conname = 'payment_refunds_shop_id_fkey'
AND conrelid = 'payment_refunds'::regclass
) THEN
ALTER TABLE payment_refunds
ADD CONSTRAINT payment_refunds_shop_id_fkey
FOREIGN KEY (shop_id) REFERENCES shops(id) ON DELETE RESTRICT NOT VALID;
ALTER TABLE payment_refunds
VALIDATE CONSTRAINT payment_refunds_shop_id_fkey;
END IF;
END $$;

DO $$
BEGIN
UPDATE payment_refunds
SET reason = ''
WHERE reason IS NULL;

ALTER TABLE payment_refunds
ALTER COLUMN reason SET DEFAULT '',
ALTER COLUMN reason SET NOT NULL;
END $$;

COMMIT;
