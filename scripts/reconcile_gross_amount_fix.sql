-- ⚠️ À exécuter UNIQUEMENT après revue manuelle du rapport
-- Corrige uniquement les cas où amount_cents est clairement le gross

BEGIN;

UPDATE wallet_transactions
SET gross_amount_cents = amount_cents
WHERE gross_amount_cents IS NULL
  AND status = 'completed'
  AND (
        description IS NULL
     OR (description NOT ILIKE '%debt_sweep%' AND description NOT ILIKE '%gross=%')
  )
  AND created_at < '2026-12-01';

-- Vérification post-correction
SELECT COUNT(*) AS remaining_null_gross
FROM wallet_transactions
WHERE gross_amount_cents IS NULL
  AND status = 'completed';

COMMIT;