-- Migration: 073_webhook_dead_letter
-- Ajoute les colonnes de Dead Letter Queue pour gérer les webhooks définitivement échoués.

ALTER TABLE payment_webhooks
  ADD COLUMN IF NOT EXISTS dead_lettered BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN IF NOT EXISTS dead_lettered_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS last_error TEXT;

CREATE INDEX IF NOT EXISTS idx_payment_webhooks_dlq
  ON payment_webhooks (dead_lettered, processed, retry_count)
  WHERE processed = false;