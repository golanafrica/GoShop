-- 105_installment_payment_allocations.sql
-- V622-01 / V622-07: Enforce verified payment proof allocation uniqueness
-- per installment, per provider payment, and per (provider, provider_ref).

CREATE TABLE IF NOT EXISTS installment_payment_allocations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    installment_id UUID NOT NULL UNIQUE REFERENCES order_installments(id) ON DELETE RESTRICT,
    order_id UUID NOT NULL REFERENCES orders(id) ON DELETE RESTRICT,
    shop_id UUID NOT NULL REFERENCES shops(id) ON DELETE RESTRICT,
    payment_id UUID NOT NULL UNIQUE REFERENCES payments(id) ON DELETE RESTRICT,
    provider VARCHAR(50) NOT NULL,
    provider_ref VARCHAR(255) NOT NULL,
    amount_cents BIGINT NOT NULL CHECK (amount_cents > 0),
    currency VARCHAR(10) NOT NULL DEFAULT 'XOF',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (provider, provider_ref)
);

CREATE INDEX IF NOT EXISTS idx_installment_payment_allocations_order_id
    ON installment_payment_allocations(order_id);

CREATE INDEX IF NOT EXISTS idx_installment_payment_allocations_shop_id
    ON installment_payment_allocations(shop_id);

CREATE UNIQUE INDEX IF NOT EXISTS uq_order_installments_payment_ref
    ON order_installments(payment_ref)
    WHERE payment_ref IS NOT NULL AND payment_ref <> '';
