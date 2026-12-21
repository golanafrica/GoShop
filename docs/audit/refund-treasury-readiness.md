# PR #188 — Rapprochement de trésorerie et conditions de règlement (094)

## But et limites

090 conserve des preuves hypothétiques de mouvements sandbox, 091/092
définissent les effets projetés et 093 rapproche les écritures locales et
la commission. 094 ajoute deux vues de lecture seule :
refund_treasury_batch_reconciliation et refund_settlement_readiness.
Aucune table de mouvement réelle, mutation de wallet/escrow/commission,
dispatch, worker, endpoint ou règlement. La CI teste uniquement des faits
simulés. Les 98 SQL antérieurs restent identiques ; manifeste : 99 SQL.

## Contrôle de chaque mouvement

Pour chaque claim incertain commité, vérifier le scope sandbox, le binding
payout, l'observation associée, la référence, le principal, le coût et
le plafond réservé. Vérifier séparément chaque ligne cash/escrow/wallet
et l'équilibre des débits/crédits du journal 090 ; comparer les effets signés
091 (cash, principal, wallet, réserve, commission) et 092 (consommation,
part wallet et frais). La correction doit pointer exactement vers le
débit d'origine, avec les mêmes montants et allocations. Une répétition
manquante est un blocage, même lorsque son zéro implicite correspond au net.
Les contrôles locaux de 093 (identité de financement, wallet/ledger,
réservations, compte/ledger plateforme, reconnaissance de la commission)
sont indépendants du rapprochement de flux. Détecter gel et dette ; ne
jamais modifier un wallet pour faire concorder une projection.

## Relevé indépendant

Le usecase interne InspectRefundTreasuryStatement attend une future
capacité authentifiée RefundTreasuryStatementReader en lecture seule. Il
n'existe **aucune implémentation YengaPay réelle de cette interface** : le
contrat est un modèle interne hypothétique et non un schéma d'API.
Le reader reçoit seulement le scope, la référence, le payout et la
période minimale à couvrir, pas les montants/mouvements attendus.
Le relevé doit déclarer une couverture complète pour **ce payout**
depuis avant soumission jusqu'au dernier fait local et une lecture récente.
La liste des mouvements est vérifiée exactement (identité, devise, type,
référence, horodatage UTC à la précision PostgreSQL et montant). Pas de
tolérance monétaire, mouvement manquant, doublon ou netting. Un relevé
incomplet, ambigu, ancien, étranger ou présentant une différence impose
une revue. Le read ne tient pas de verrou DB ; les faits locaux sont
relus après la réponse, toute différence rend le diagnostic caduc. Il
reste un constat ponctuel non durable et non une permission TOCTOU.

Le relevé associé au payout ne constitue pas un rapprochement du solde
global du compte YengaPay, ni une attestation de liquidité exclusive.

## Finalité et décision

SUCCESS et FAILED peuvent coexister durablement. Un recrédit total et un
net zéro ne suppriment jamais la contradiction. Les anomalies de frais
ou recrédit bloquent la lecture de confirmation tant que le contexte
n'est pas cohérent. Les blockers Go sont cumulatifs, y compris source
locale non concordante, réserve/ledger/commission, gel/dette,
statement/finalité externe et production désactivée. Même si un fake
relevé sandbox concorde exactement, provider_treasury_verified,
provider_finality_verified, dispatch_allowed, settlement_allowed,
retry_allowed, release_allowed et commission_credit_allowed sont faux.
La vraie preuve exige un contrat authentifié de mouvements/solde,
une finalité et une politique de correction confirmées, puis un protocole
transactionnel de règlement distinct et audité.

Exemple de test illustratif (en FCFA) : principal 500, frais sortants 1,
débit projeté trésorerie 501 ; un recrédit de 501 donne net 0 mais reste
en revue de conflit. Deux mouvements de 502 chacun donnent également
net 0, pourtant le rapprochement doit échouer sur chaque montant.
