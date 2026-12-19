# GoShop — état du dernier cycle d'audit (19 décembre 2026)

Ce bilan d'avancement retrace les PR #162 à #193 vérifiées via GitHub et la consolidation #184. Il ne remplace pas un nouvel audit fichier par fichier.

Après fusion de #193 : main `8d344cd1878c84c50543c7a826dea0d24b0e3b54`, arbre identique au candidat validé `41412e53530502066a27a52c2097d2a2eb4b7677`. 32 PR sur 32 fusionnées. 104 migrations au manifeste. [CI PR193](https://github.com/golanafrica/GoShop/actions/runs/50482323295) : six contrôles applicables réussis, publication Docker ignorée.

| PR | Corrections fusionnées |
|---|---|
| #162–164 | Routes wallet héritées bloquées, permission financière tenant et idempotence durable |
| #165–168 | Litige actif unique, demande sans dispatch, protection escrow et flux de cancellation |
| #169–170 | Quarantaine de corrections tardives retrait et lecture de preuves PAYOUT |
| #171–174 | Réserves atomiques, disponibilité wallet, identité payout, règle définitive marchand fautif |
| #175–180 | Couverture post-release, preuve pay-in, adjudication, préflight, fence et observations sandbox |
| #181 | Chaîne exhaustive vérifiée, atomicité et checksum migrations/rejeu |
| #182–183 | Journal équilibré sandbox, répétition et inverse liés |
| #184 | Consolidation de branches indépendantes |
| #185–188 | Diagnostics YengaPay, principal escrow, commission et rapprochement trésorerie |
| #189–192 | Dossier documentaire, quorum, 2FA, provenance cryptographique |
| #193 | Séparation des rôles PostgreSQL et contrôle startup production |

La politique #174 supersède le modèle de reversal proportionnel antérieur : principal intégral, commission GoShop préservée, marchand fautif supporte frais initiaux non retournés et frais sortants. Sans faute établie : revue manuelle. Aucun règlement de remboursement réel activé.

Priorités restantes :
1. P0 qualification réelle des réponses sandbox (#194), confirmation des frais, références et sémantique fournisseur.
2. P0 preuve indépendante de mouvement et crédit client, engagement de prix/liquidité/idempotence et contrat de finalité/corrections; aucun envoi automatique sans preuves suffisantes.
3. P0 mise en œuvre et tests d'un règlement réel et de son inverse atomique, seulement après validation externe.
4. P1 préproduction : sauvegarde/restauration, historique migrations, provisionnement rôles/identifiants PR193, contrôle des opérateurs/depositaires et test de déploiement.
5. P1 audit transversal complémentaire (wallet/ledger, paiement, retraits, escrow, tontine, jobs, webhooks, permissions et exploitation), qualification des autres flux et vérification du release candidate.

PR194 prépare un outil de diagnostic strict, sans affirmer que l'accès réel au prestataire est disponible ou que son contrat privé est validé. Voir [protocole sandbox](refund-yengapay-sandbox-qualification.md).
