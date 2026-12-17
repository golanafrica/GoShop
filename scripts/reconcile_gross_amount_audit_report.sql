-- ============================================================
-- RAPPORT D'AUDIT : Réconciliation des gross_amount_cents
-- ============================================================
-- ⚠️ IMPORTANT : Ce script est STRICTEMENT EN LECTURE SEULE (SELECT).
-- Il ne modifie AUCUNE donnée. Il sert uniquement à identifier 
-- les transactions nécessitant une attention manuelle.
--
-- Règle d'or : Ne jamais mettre à jour gross_amount_cents automatiquement 
-- sans une preuve comptable vérifiable (ex: lien avec un paiement ou un retrait).
-- En cas de doute, laisser la valeur à NULL et escalader pour revue manuelle.
-- ============================================================

SELECT 
    id AS transaction_id,
    shop_id,
    transaction_type,
    amount_cents AS net_amount_cents,
    gross_amount_cents,
    reference_type,
    reference_id,
    description,
    created_at,
    
    -- 🔍 Diagnostic 1 : État actuel
    CASE 
        WHEN gross_amount_cents IS NOT NULL THEN '✅ OK (Déjà renseigné)'
        ELSE '⚠️ MISSING'
    END AS current_status,

    -- 🔍 Diagnostic 2 : Action recommandée
    CASE 
        WHEN gross_amount_cents IS NOT NULL THEN 'Aucune action requise'
        
        -- Cas vérifiable : On peut potentiellement retrouver le montant brut via la référence externe
        WHEN reference_type IN ('payment', 'withdrawal', 'escrow_auto_release', 'tontine_redeem') THEN 
            '🔍 VÉRIFIABLE : Consulter la table source (payments/withdrawals) via reference_id pour obtenir le montant brut.'
            
        -- Cas connu : Certains types de transactions n'ont pas de montant brut distinct du net
        WHEN transaction_type IN ('fee_collection', 'platform_commission', 'internal_adjustment') THEN 
            'ℹ️ INFO : Montant net = Montant brut par nature pour ce type de transaction.'
            
        -- Cas dangereux : Impossible de deviner sans risque d'erreur comptable
        ELSE 
            '🛑 AMBIGU : Nécessite une REVUE MANUELLE. Ne pas modifier automatiquement.'
    END AS recommended_action

FROM wallet_transactions
WHERE status = 'completed'
  AND (gross_amount_cents IS NULL OR gross_amount_cents = 0)
ORDER BY created_at DESC;

-- ============================================================
-- NOTES POUR L'ADMINISTRATEUR / COMPTABLE :
-- ============================================================
-- 1. Exécuter ce rapport périodiquement (ex: mensuel).
-- 2. Pour les lignes marquées "🔍 VÉRIFIABLE", faire une jointure manuelle 
--    avec la table source pour confirmer le montant brut, puis effectuer 
--    un UPDATE ciblé et tracé (avec un commentaire dans la description).
-- 3. Pour les lignes marquées "🛑 AMBIGU", laisser à NULL. 
--    La logique de réconciliation (GetReconciliationSnapshot) est désormais 
--    conçue pour utiliser amount_cents en fallback, garantissant l'intégrité du solde.
-- ============================================================