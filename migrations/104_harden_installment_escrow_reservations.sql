-- 104_harden_installment_escrow_reservations.sql
-- C03-R3 / M103-R1 / M102-R1: Enforce financial consistency invariants on
-- installment_escrow_reservations and positive OCC version on payments.

ALTER TABLE installment_escrow_reservations
    ADD CONSTRAINT chk_installment_escrow_released_le_held
        CHECK (released_cents <= held_cents),
    ADD CONSTRAINT chk_installment_escrow_status_consistency
        CHECK (
            (status = 'held' AND released_cents = 0 AND released_at IS NULL)
            OR
            (status = 'released' AND released_cents > 0 AND released_cents = held_cents AND released_at IS NOT NULL)
        );

ALTER TABLE payments
    ADD CONSTRAINT chk_payments_version_positive
        CHECK (version > 0);
