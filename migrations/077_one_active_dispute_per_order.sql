-- Refuse duplicate active disputes; historical duplicates must be reviewed
-- explicitly before applying this index. No automatic deletion or resolution.
CREATE UNIQUE INDEX IF NOT EXISTS uq_disputes_one_active_order
    ON disputes (order_id)
    WHERE status IN ('pending', 'under_review');
