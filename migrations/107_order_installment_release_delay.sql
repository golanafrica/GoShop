-- V626-02: Persist immutable snapshot of installment release safety delay (days) on orders
ALTER TABLE orders
    ADD COLUMN IF NOT EXISTS installment_release_delay_days INT
    CHECK (installment_release_delay_days IS NULL OR (installment_release_delay_days >= 3 AND installment_release_delay_days <= 30));

COMMENT ON COLUMN orders.installment_release_delay_days IS 'Snapshot du délai de sécurité (3-30 jours) avant auto-libération escrow après livraison';
