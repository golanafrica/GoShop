-- ============================================================
-- RAPPORT D'AUDIT : Réconciliation des gross_amount_cents
-- ============================================================
-- STRICTEMENT EN LECTURE SEULE (SELECT). Aucune modification.
-- NULL signifie que le brut historique est inconnu. Zéro est
-- signalé séparément et n'est ni validé ni remplacé automatiquement.
-- Une description, un type et une référence ne démontrent pas à eux
-- seuls le montant brut; l'absence de marqueur de sweep/frais non plus.
-- ============================================================

SELECT
    id AS transaction_id,
    shop_id,
    transaction_type,
    amount_cents AS net_amount_cents,
    gross_amount_cents,
    balance_after_cents,
    reference_type,
    reference_id,
    description,
    created_at,
    CASE
        WHEN gross_amount_cents IS NULL THEN 'MISSING_GROSS'
        ELSE 'ZERO_GROSS_REVIEW'
    END AS current_status,
    CASE
        WHEN description ILIKE '%debt_sweep%' THEN 'POSSIBLE_DEBT_SWEEP'
        WHEN description ILIKE '%gross=%' THEN 'POSSIBLE_GROSS_MARKER'
        WHEN description ILIKE '%fee%' OR description ILIKE '%commission%' THEN 'POSSIBLE_FEE'
        WHEN description ILIKE '%refund%' THEN 'POSSIBLE_REFUND'
        WHEN NULLIF(TRIM(reference_type::text), '') IS NOT NULL
         AND NULLIF(TRIM(reference_id::text), '') IS NOT NULL THEN 'SOURCE_REFERENCE_TO_VERIFY'
        ELSE 'AMBIGUOUS'
    END AS evidence_hint,
    'MANUAL_REVIEW_ONLY — no automatic reconstruction' AS recommended_action
FROM wallet_transactions
WHERE status = 'completed'
  AND (gross_amount_cents IS NULL OR gross_amount_cents = 0)
ORDER BY created_at DESC, id;

-- ============================================================
-- PROCÉDURE DE REVUE MANUELLE (hors de ce script)
-- 1. Identifier la source exacte de chaque transaction, en fonction du
--    type de référence. Un escrow_auto_release référence une preuve de
--    livraison et non nécessairement un paiement; une référence seule
--    ne suffit pas à identifier le brut.
-- 2. Vérifier la boutique, la transaction, le type, le statut, le montant,
--    les frais et l'affectation de toute dette, avec les pièces comptables.
--    En particulier, vérifier si un debt_sweep a déjà été représenté
--    dans le net, pour éviter de comptabiliser le même débit deux fois.
-- 3. Documenter les preuves et faire valider la correction ciblée par
--    une seconde personne avant tout changement sur une base réelle.
-- 4. En cas d'ambiguïté, conserver la valeur existante (NULL ou zéro)
--    et escalader. Ne jamais substituer amount_cents au brut par défaut.
-- 5. Le solde du wallet se compare à la somme des mouvements nets;
--    gross_amount_cents sert à la traçabilité et à l'idempotence.
-- ============================================================
