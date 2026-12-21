-- Rapport classifie des transactions legacy (LECTURE SEULE).
-- Ce CSV est un echantillon de 2000 lignes; consulter le rapport d'audit
-- sans limite pour une revue exhaustive. Il ne constitue jamais un backfill.
-- L'absence de mots comme "debt_sweep" ou "gross=" ne prouve PAS brut = net.
-- Un gross NULL reste inconnu; un gross a zero exige une revue distincte.
-- Les descriptions et references sont des pistes, jamais des preuves.

COPY (
    SELECT
        wt.id,
        wt.shop_id,
        wt.transaction_type,
        wt.amount_cents,
        wt.gross_amount_cents,
        wt.balance_after_cents,
        wt.reference_type,
        wt.reference_id,
        wt.description,
        wt.created_at,
        wt.status,
        CASE
            WHEN wt.gross_amount_cents IS NULL THEN 'gross_unknown'
            ELSE 'gross_zero_review'
        END AS gross_status,
        CASE
            WHEN wt.description ILIKE '%debt_sweep%' THEN 'review_possible_debt_sweep'
            WHEN wt.description ILIKE '%gross=%' THEN 'review_possible_gross_marker'
            WHEN wt.description ILIKE '%fee%' OR wt.description ILIKE '%commission%' THEN 'review_possible_fee'
            WHEN wt.description ILIKE '%refund%' THEN 'review_possible_refund'
            WHEN NULLIF(TRIM(wt.reference_type::text), '') IS NOT NULL
             AND NULLIF(TRIM(wt.reference_id::text), '') IS NOT NULL THEN 'review_source_reference'
            ELSE 'ambiguous_manual_review'
        END AS classification,
        'manual_review_only' AS recommended_action
    FROM wallet_transactions wt
    WHERE (wt.gross_amount_cents IS NULL OR wt.gross_amount_cents = 0)
      AND wt.status = 'completed'
    ORDER BY classification, wt.created_at DESC, wt.id
    LIMIT 2000
) TO STDOUT WITH CSV HEADER;
