-- Rapport classifié des transactions legacy
-- À exécuter en lecture seule avant toute correction manuelle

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
            WHEN wt.description IS NULL THEN 'ambiguous_null_description'
            WHEN wt.description ILIKE '%debt_sweep%' THEN 'possible_debt_sweep'
            WHEN wt.description ILIKE '%gross=%' THEN 'possible_gross_marker'
            WHEN wt.description ILIKE '%fee%' OR wt.description ILIKE '%commission%' THEN 'possible_fee'
            WHEN wt.description ILIKE '%refund%' THEN 'possible_refund'
            WHEN wt.transaction_type NOT IN ('credit', 'deposit', 'topup', 'payout_reverse') THEN 'non_credit_type'
            ELSE 'candidate_for_auto_fix'
        END AS classification
    FROM wallet_transactions wt
    WHERE wt.gross_amount_cents IS NULL
      AND wt.status = 'completed'
    ORDER BY classification, wt.created_at DESC
    LIMIT 2000
) TO STDOUT WITH CSV HEADER;