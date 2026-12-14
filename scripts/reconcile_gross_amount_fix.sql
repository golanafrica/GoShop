-- ⚠️ SCRIPT DE RÉCONCILIATION SÉCURISÉ — PR-A
-- Ne corrige QUE les cas où on a une preuve positive que amount_cents = gross.
-- Les cas ambigus restent à NULL pour revue manuelle.

BEGIN;

-- ============================================================
-- 1. Rapport des cas AMBIGUS (à ne PAS toucher automatiquement)
-- ============================================================
SELECT
    'AMBIGUOUS — DO NOT AUTO-FIX' AS category,
    COUNT(*) AS count
FROM wallet_transactions
WHERE gross_amount_cents IS NULL
  AND status = 'completed'
  AND (
        description IS NULL
     OR description ILIKE '%debt_sweep%'
     OR description ILIKE '%gross=%'
     OR description ILIKE '%fee%'
     OR description ILIKE '%commission%'
     OR description ILIKE '%refund%'
  );

-- ============================================================
-- 2. Correction UNIQUEMENT des cas sûrs
-- ============================================================
-- Critères stricts :
--   - description est présente
--   - ne contient aucun marqueur de transformation
--   - transaction de type credit simple
--   - créée avant l’introduction de la colonne

UPDATE wallet_transactions
SET gross_amount_cents = amount_cents
WHERE gross_amount_cents IS NULL
  AND status = 'completed'
  AND transaction_type IN ('credit', 'deposit', 'topup', 'payout_reverse')
  AND description IS NOT NULL
  AND description NOT ILIKE '%debt_sweep%'
  AND description NOT ILIKE '%gross=%'
  AND description NOT ILIKE '%fee%'
  AND description NOT ILIKE '%commission%'
  AND description NOT ILIKE '%refund%'
  AND description NOT ILIKE '%hold%'
  AND created_at < '2026-12-01';

-- ============================================================
-- 3. Vérification post-correction
-- ============================================================
SELECT
    COUNT(*) FILTER (WHERE gross_amount_cents IS NULL) AS remaining_null,
    COUNT(*) FILTER (WHERE gross_amount_cents IS NOT NULL) AS fixed,
    COUNT(*) AS total_completed
FROM wallet_transactions
WHERE status = 'completed'
  AND created_at < '2026-12-01';

COMMIT;