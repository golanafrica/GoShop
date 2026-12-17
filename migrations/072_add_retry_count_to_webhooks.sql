-- ============================================================
-- Migration 072: Add retry_count to payment_webhooks
-- Objectif: Empêcher les webhooks invalides de boucler indéfiniment
-- ============================================================

BEGIN;

ALTER TABLE payment_webhooks
ADD COLUMN IF NOT EXISTS retry_count INT NOT NULL DEFAULT 0;

COMMENT ON COLUMN payment_webhooks.retry_count IS
    'Nombre de tentatives de récupération. Au-delà de 5, le webhook est ignoré par le recovery scheduler.';

CREATE INDEX IF NOT EXISTS idx_payment_webhooks_stuck
ON payment_webhooks (processed, claimed_at, retry_count)
WHERE processed = false;

COMMENT ON INDEX idx_payment_webhooks_stuck IS
    'Index partiel pour FindStuckWebhooks (processed = false, limite de retry, backoff).';

COMMIT;