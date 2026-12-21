# Consolidation financière — candidat du 18 décembre 2026

Base de travail : PR #183 (891a2fa) et six branches d'audit indépendantes #162 (f39198f), #163 (fa20151), #164 (5fd06c1), #165 (1aaee28), #169 (fc76d6f), #170 (16dc53b). Le commit de consolidation conserve leurs parents Git. Il ne fusionne pas main et ne déclenche aucun règlement fournisseur.

## Arbitrages de consolidation

- Les routes wallet héritées de dépôt, retrait direct et dégel restent désactivées ; consultation avec permission financière et visibilité des réservations.
- Les routes sensibles appliquent les permissions du tenant avant l'idempotence durable HTTP ; refus du cache sur opérations non configurées et contrôle propriétaire pour remboursements.
- Un seul litige actif par commande ; résolution client directe interdite quel que soit le fournisseur. Résolution marchand avec crédit canonique atomique et vérification de l'absence d'adjudication active, avant et durant la transaction.
- Préserver les corrections de payout tardif et le lecteur de preuves de payout en lecture seule.
- Les parcours de la chaîne #166–#183 restent présents, notamment les protections des réservations, la preuve pay-in, le fence dispatch et le journal de règlement sandbox. Aucun nouveau dispatch ou règlement financier réel des remboursements.

## Migrations

Le manifeste doit contenir exactement les 96 fichiers SQL déployables dans l'ordre canonique : les 94 de #183 et les migrations 076 (idempotence durable) et 077 (litige actif unique). Ne pas modifier les migrations historiques. Une base qui aurait appliqué 078–091 sans 076/077 ne doit pas être traitée comme une installation complète : vérifier l'historique et les checksums, appliquer la procédure de reprise approuvée sur environnement de test ou recréer une base de test. Ne jamais contourner les contrôles du migrateur ni réécrire une preuve historique.

## Validation requise

- CI complète du commit consolidé (unitaires, intégration PostgreSQL, E2E et contrôles de sécurité).
- Tests des trois routes wallet héritées (403 et aucune écriture ledger) via le vrai routeur.
- Tests unitaires et intégration de litiges, idempotence, paiement, retrait et réservations.
- Comparaison du manifeste à l'arbre Git, des checksums des migrations historiques, et des parents Git.
- Vérification séparée sur environnement de préproduction, sauvegarde/restauration et données historiques.

Le règlement définitif des remboursements reste hors périmètre. Toute responsabilité contestée reste en revue manuelle. Le client doit recevoir le principal intégral approuvé ; le marchand fautif supporte les frais et préserve la commission GoShop. Ne pas activer les sorties de fonds de remboursement avant validation explicite des contrats du prestataire, rapprochement et décision de mise en service.
