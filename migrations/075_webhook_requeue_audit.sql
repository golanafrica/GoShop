-- Migration: 075_webhook_requeue_audit
-- Audit trail des réinjections manuelles de webhooks DLQ

CREATE TABLE IF NOT EXISTS webhook_requeue_audit (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    provider        TEXT NOT NULL,
    external_id     TEXT NOT NULL,
    admin_user_id   TEXT NOT NULL,
    reason          TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_webhook_requeue_audit_external
    ON webhook_requeue_audit (provider, external_id);

CREATE INDEX IF NOT EXISTS idx_webhook_requeue_audit_admin
    ON webhook_requeue_audit (admin_user_id, created_at DESC);