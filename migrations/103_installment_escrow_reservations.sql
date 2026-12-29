-- 103_installment_escrow_reservations.sql
-- C-03: Per-order installment escrow reservation and single-release tracking.

CREATE TABLE IF NOT EXISTS installment_escrow_reservations (
    order_id UUID PRIMARY KEY REFERENCES orders(id) ON DELETE RESTRICT,
    shop_id UUID NOT NULL REFERENCES shops(id) ON DELETE RESTRICT,
    held_cents BIGINT NOT NULL DEFAULT 0 CHECK (held_cents >= 0),
    released_cents BIGINT NOT NULL DEFAULT 0 CHECK (released_cents >= 0),
    status VARCHAR(20) NOT NULL DEFAULT 'held' CHECK (status IN ('held', 'released')),
    released_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_installment_escrow_reservations_shop_status
    ON installment_escrow_reservations(shop_id, status);
