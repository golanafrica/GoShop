-- 102_add_payments_version.sql
-- H-02: Add optimistic concurrency control (version) column to payments table.

ALTER TABLE payments
    ADD COLUMN IF NOT EXISTS version BIGINT NOT NULL DEFAULT 1;
