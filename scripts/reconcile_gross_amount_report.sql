-- Rapport des transactions legacy sans gross_amount_cents
-- À exécuter en lecture seule avant toute correction

COPY (
    SELECT
        wt.id,
        wt.shop_id,
        wt.transaction_type,
        wt.amount_cents,
        wt.balance_after_cents,
        wt.reference_type,
        wt.reference_id,
        wt.description,
        wt.created_at,
        wt.status,
        CASE
            WHEN wt.description ILIKE '%debt_sweep%' THEN 'possible_debt_sweep'
            ELSE 'unknown'
        END AS hint
    FROM wallet_transactions wt
    WHERE wt.gross_amount_cents IS NULL
      AND wt.status = 'completed'
    ORDER BY wt.created_at DESC
    LIMIT 1000
) TO STDOUT WITH CSV HEADER;