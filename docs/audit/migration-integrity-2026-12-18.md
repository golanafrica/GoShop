# Audit de la chaîne de migrations — 18 décembre 2026

Source : `f4fa276560081dbe43593163d79e6d8ba349514d`, tête PR #180.
Les 92 fichiers SQL ont été inventoriés via l'arbre Git et récupérés ;
les 92 figurent dans l'application des migrations du journal CI #180.
26 fichiers ont une enveloppe transactionnelle explicite. Ce contrôle
porte sur la chaîne, les interactions financières prioritaires et les
runners ; il ne constitue pas une certification ligne par ligne de chaque
fonction SQL historique sur des données réelles.

## Constats

| Priorité | Fichier | Constat et action |
|---|---|---|
| P0 | tests/loadtest/scripts/migrate.sh | Ancien DO affiche SKIP mais le \\i s'exécute dans tous les cas. Nouveau conditionnel psql réel et atomicité fichier + historique. |
| P0 | migrations/056_create_platform_finance_tables.sql | Les UUID aléatoires contournent ON CONFLICT(id) lors d'une répétition. Détection des comptes multiples/absents, aucune correction automatique des données. |
| P1 | tests/testutils/test_server.go | Les serveurs de test rejouaient tous les SQL après la CI. Vérification seule du manifeste et des empreintes. |
| P1 | tests/testutils/migrate.go | Ancien helper limité à 001. Vérification de la chaîne entière. |
| P1 | k8s/goshop.yaml, k8s/migrate-job.yaml | InitContainer limité à 001, Job appelant un argument API non implémenté et un chemin de binaire incorrect. Même runner complet que Compose. |
| P1 | .github/workflows/ci-cd.yml | Ancien test sur base vide via boucle psql, différent du déploiement. Même runner, deuxième exécution et test de rollback/concurrence. |
| P1 | 081 à 089 | Réservations et incertitude imposent des protections immuables. Ne pas contourner par un nouveau statut ni libérer un hold pour comptabiliser un succès observé. |

## Inventaire exact — ordre d'application

- `001_init.sql`
- `002_multi_tenant.sql`
- `003_payments.sql`
- `004_add_indexes.sql`
- `005_add_yenga_pay_provider.sql`
- `006_add_yenga_pay_shop_settings.sql`
- `007_fix_shop_payment_settings.sql`
- `008_add_withdrawals.sql`
- `009_add_cash_on_delivery.sql`
- `010_add_tontine.sql`
- `011_add_kyc.sql`
- `012_add_paid_status.sql`
- `013_add_credit_wallet_cod.sql`
- `014_add_commission_batches.sql`
- `015_add_payment_commissions.sql`
- `016_add_tontine_commissions.sql`
- `017_add_credit_commissions.sql`
- `018_add_rbac.sql`
- `019_add_merchant_kyc.sql`
- `019_fix_kyc_pending_view.sql`
- `020_admin_shop_management.sql`
- `021_collaborators.sql`
- `021b_fix_collaborator_views.sql`
- `022_fix_unique_constraint.sql`
- `023_add_2fa.sql`
- `024_add_replay_protection.sql`
- `025_add_sessions.sql`
- `025b_fix_sessions_table.sql`
- `026_add_api_keys.sql`
- `026b_fix_api_key_statistics.sql`
- `026c_fix_api_key_prefix_length.sql`
- `027_add_payment_references.sql`
- `028_add_phone_number_to_customers.sql`
- `029_drop_payments_order_id_fkey.sql`
- `030_add_penalty_tracking.sql`
- `031_add_indexes_for_public_catalog.sql`
- `032_add_product_full_text_search.sql`
- `033_add_user_id_to_customers.sql`
- `034_fix_users_role_check.sql`
- `035_add_missing_performance_indexes.sql`
- `036_add_webhook_idempotence.sql`
- `037_fix_webhook_unique_index.sql`
- `038_add_provider_fees.sql`
- `039_add_disputes.sql`
- `040_add_shop_id_to_disputes.sql`
- `041_fix_customer_email_unique_constraint.sql`
- `042_add_tontine_provider_intent_id.sql`
- `043_fix_tontine_min_participants_default.sql`
- `044_add_tontine_commission_rates.sql`
- `045_add_wallet_held_balance.sql`
- `046_add_voucher_held_amount.sql`
- `047_add_released_status_to_escrow.sql`
- `048_wallet_credit_idempotency.sql`
- `049_idempotency_keys.sql`
- `050_installment_escrow_refactor.sql`
- `051_create_delivery_zones.sql`
- `052_add_delivery_zone_to_orders.sql`
- `053_create_customer_reliability_scores.sql`
- `054_add_name_to_tontine_groups.sql`
- `055_create_notifications.sql`
- `056_create_platform_finance_tables.sql`
- `057_wallet_tx_clawback.sql`
- `058_merchant_wallet_debt_cents.sql`
- `059_add_wallet_grace_expiry_job_tables.sql`
- `060_add_withdrawal_compensation_fields.sql`
- `061_add_withdrawal_compensation_pending_index.sql`
- `062_add_failed_notifications_table.sql`
- `063_add_withdrawal_reconciliation_status.sql`
- `064_widen_withdrawal_failure_reason.sql`
- `065_payment_partial_refund.sql`
- `066_payment_refunds.sql`
- `067_webhook_claim_lease.sql`
- `068_webhook_claim_id.sql`
- `069_unique_tontine_voucher_group_cycle.sql`
- `070_add_triggered_by_to_freeze_job_runs.sql`
- `071_add_gross_amount_to_wallet_transactions.sql`
- `072_add_retry_count_to_webhooks.sql`
- `073_webhook_dead_letter.sql`
- `074_wallet_freeze_job_failed.sql`
- `075_webhook_requeue_audit.sql`
- `078_payment_refund_requests.sql`
- `079_refund_escrow_protection.sql`
- `080_refund_cancellation_audit.sql`
- `081_refund_principal_reservations.sql`
- `082_refund_payout_identity.sql`
- `083_refund_merchant_fault_funding.sql`
- `084_refund_post_release_funding.sql`
- `085_protect_adjudicated_dispute.sql`
- `086_durable_refund_payin_evidence.sql`
- `087_refund_payout_preflight_context.sql`
- `088_refund_payout_dispatch_fence.sql`
- `089_refund_payout_outcome_evidence.sql`

Les variantes 019, 021b, 025b, 026b/026c sont présentes et les numéros
076/077 sont absents sur ce HEAD ; aucun fichier n'est inventé ou renuméroté.
Le manifeste est la référence opérationnelle et doit accompagner chaque
release. La PR ne modifie aucun des 92 SQL historiques.

## Limites et suite

L'historique réel de production et les valeurs de comptes n'ont pas été
inspectés. Le CI prouve le comportement sur bases de test et ne garantit pas
la migration sur un volume historique. Avant la prochaine étape comptable,
réconcilier les comptes plateforme ambigus s'ils existent et conserver les
garanties de blocage des migrations 081–089. L'intégration réelle des payouts
reste désactivée.
