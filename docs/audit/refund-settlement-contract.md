# Refund accounting policy and operational guard

## Current confirmed rules (supersedes the former proportional commission policy)

For a merchant-at-fault finding:
- Pay the complete adjudicated customer principal, i.e. verified gross charge for a full refund.
- The merchant bears original YengaPay fees not returned and outgoing refund fees.
- Preserve the full original GoShop commission. No platform contribution or advance.
- Without an explicit matching admin finding, stop for manual review.
- Reserve the approved outgoing fee ceiling explicitly; it is not an actual provider quote.

## Funding estimates vs reservations (no money moved)

Original gross G, original PSP fee F, original commission C, agreed refund R, approved outgoing fee ceiling K.

Before release, merchant-funded escrow contributes min(R, G-F-C); the merchant wallet reserves R minus that escrow contribution plus K. After a matched full release, escrow contributes zero and the merchant wallet reserves the entire R+K. Never charge the already reflected initial fee a second time. No commission reversal. Available wallet excludes held funds, debt and existing refund reservations. Missing/insufficient wallet coverage blocks preparation. Prior partial refunds and ambiguous escrow histories remain review-only.

Merchant owners can inspect an intent or cancel an unadjudicated unsent request; an adjudicated intent cannot be cancelled by the owner. Internal cancellation of never-submitted requests releases the corresponding local holds and clears the marker atomically. No provider submission is enabled.

## External evidence

The read-only merchant-payment lookup must correlate the original YengaPay pay-in to the local payment, approved refund, tenant, environment, project, currency, original payer, method, net amount and fees. If the provider's verified charge differs from stored gross, stop; never silently overwrite a historical ledger. Missing or conflicting response fields also require review.

See refund-merchant-fault-funding.md for PR174, refund-post-release-and-payin-verification.md for PR175. No actual refund can be dispatched until authoritative outgoing-fee and liquidity safeguards, a durable dispatch claim and verified binding/settlement are implemented.

PR178 adds a read-only preflight diagnostic and a strict future-provider guarantee contract (see refund-payout-preflight.md). It does not grant dispatch permission; no verified YengaPay fee/liquidity guarantee API has been integrated.

## PR185 — observation du coût et de la liquidité

Le [diagnostic YengaPay](refund-yengapay-indicative-funding-2026-12-18.md) utilise uniquement le contrat public en lecture seule. Une configuration ou un solde ne constitue pas une garantie. Un SUCCESS observé peut être corrigé ; aucune écriture réelle n’est autorisée.

## PR188 — préparation du contrôle de règlement

Le [rapprochement 094](refund-treasury-readiness.md) compare chaque mouvement sandbox aux projections et à un éventuel relevé payout indépendant hypothétique, centralise les blocages et ne déduit aucune finalité ou autorisation de production.

## PR189 — dossier documentaire de revue externe

Le [protocole 095](refund-external-review.md) conserve uniquement les références et empreintes de pièces archivées, au périmètre d'un claim sandbox incertain. Les corrections rendent les anciens snapshots historiques. Ni la présence de toutes les catégories, ni les empreintes ne constituent une preuve authentifiée, une approbation ou une permission financière.

## PR190 — Gouvernance documentaire

La [revue administrative 096](refund-financial-review-governance.md) exige une session active liée au bearer et une habilitation explicite par boutique, authentifie la collecte, impose deux avis indépendants par pièce et conserve les décisions historiques. La revue documentaire ne vérifie pas les faits du prestataire et ne donne aucun droit de règlement.

### PR191 — Step-up et gouvernance des habilitations

Migration 097 : la session JWT et le rôle ne suffisent plus aux opérations documentaires. Une preuve TOTP transactionnelle est exigée, limitée à deux minutes, à la boutique, à la session, à la configuration 2FA et à la révision courante du droit. Les anciens appels SQL mono-facteur sont refusés. Les habilitations sont révocables et historisées ; aucune habilitation de gestionnaire n'est créée automatiquement. Voir [le protocole PR191](refund-financial-stepup-and-grants.md). Ces modifications ne permettent aucun règlement ni mouvement réel.

### PR192 — Provenance cryptographique des archives

Migration 098 : vérification Ed25519 d'un manifeste interne signé par un dépositaire de confiance provisionné hors API, comparaison SHA-256 des octets effectivement présentés, liaison au dossier et au snapshot, révocation des clés et reçus immuables. Le [protocole](refund-archive-provenance.md) ne constitue pas une signature YengaPay, une vérification de la sémantique des pièces, une preuve de liquidité, ni une permission de règlement. Les blockers 094 demeurent inchangés.

### PR193 — Privilèges de base de données

Migration 099 : les tables documentaires protégées ne sont plus modifiables directement par le login API restreint; le runtime utilise des routines contrôlées, un opérateur de confiance différent provisionne les clés/managers et un auditeur en lecture seule consulte les traces. Voir [procédure de déploiement](refund-db-privileges.md). Le service Go reste l'autorité cryptographique; aucune mutation ni autorisation réelle de règlement.

### PR194 — Qualification en lecture seule

Le [protocole sandbox](refund-yengapay-sandbox-qualification.md) permet à un opérateur de qualifier des transactions préexistantes avec les lecteurs stricts et des clés dédiées de lecture. Le lecteur pay-in respecte l'hôte de l'environnement explicite; les observations de détail/coût partagent une seule réponse GET. Les diagnostics ne démontrent ni binding GoShop, ni garanties, ni mouvement indépendant, ni finalité. Toutes les permissions financières restent fausses. Aucun accès réel, aucun paiement ni migration ajouté.
