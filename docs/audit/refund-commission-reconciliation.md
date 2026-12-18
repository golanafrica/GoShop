# PR #187 — Rapprochement local de la commission (093)

La commission calculée et préservée (090–092) est distincte d'une écriture
de revenu effectivement constatée. Le champ payments.commission_status,
la commission dans escrow_accounts et un solde de trésorerie sont des
indices, jamais une preuve suffisante. Cette étape reste sandbox.

## Diagnostic interne

La vue refund_commission_reconciliation compare les répétitions immuables
092 aux **faits locaux courants**. Le lecteur Go filtre boutique, paiement,
remboursement, batch. Il ne publie pas de soldes globaux, ne commande aucun
mouvement et ne constitue pas une attestation. Le diagnostic peut changer
lorsqu'une preuve locale apparaît : il est distinct du journal historique.
Il requiert l'identité de l'ordre, de l'escrow, de la réserve et de l'unique
paiement réussi. Plusieurs escrows, paiements ou preuves rendent l'attribution
ambiguë. Les lignes sur les autres références relatives à l'ordre, paiement,
escrow, remboursement ou litiges sont des alertes, pas des preuves positives.

- Détenu/contesté, sans écriture locale : commission conservée dans
  l'économie du remboursement, reconnaissance non démontrée. Si le paiement
  prétend déjà collectée ou une écriture apparaît, revoir.
- Libéré : une seule preuve de livraison libérée reliée à l'ordre, une ligne
  commission_collected de référence escrow_auto_release_commission exactement
  du montant d'origine, et un marqueur sale_credit completed de référence
  escrow_auto_release de la même preuve et boutique, gross explicite égal
  au droit marchand et net entre zéro et gross. Même un sweep total (net 0)
  peut correspondre. Les timestamps doivent être antérieurs ou égaux au
  **débit original**, même pour le recrédit. Ils ne constituent pas une
  attestation indépendante de l'historique.
- Aucun montant approché, fallback legacy net=gross, somme qui masque un
  doublon, faux tenant ou alias historique ne devient une preuve.
  matched_local_commission_cents est zéro si aucune concordance stricte ;
  ce zéro n'est pas le montant réel de commission encaissée.
- Rapprochement séparé de wallet.balance_cents et de son ledger completed
  signé, de son compteur de réserves et des réservations actives, et du
  compte global unique de revenus plateforme face à son ledger local.
  Les agrégats sont NUMERIC pour éviter les débordements. Les mouvements
  plateforme autres que commissions positives imposent une revue (historique
  à qualifier). Aucune preuve de trésorerie externe n'est déduite.

## Prévention d'un second crédit historique

Le scheduler auto-release utilise platform_revenue_transactions avec
reference_type escrow_auto_release_commission (alias historique
escrow_auto_release) et l'ID de preuve. La nouvelle fence à PK unique
protège ces écritures **existantes**, pas une nouvelle capacité de paiement.
Le trigger AFTER INSERT acquiert la fence dans la même transaction et
refuse une référence déjà présente, même si la ligne historique porte
un autre type. L'UPDATE/DELETE des lignes auto-release est bloqué ; les
corrections comptables devront être des écritures compensatoires séparées,
validées indépendamment. Aucune déduplication, réécriture ni backfill des
anciennes lignes : une tentative de crédit sur preuve ambiguë échoue, la
transaction doit rollback. Les références d'autres types et différents
proof IDs ne sont pas assimilés arbitrairement ; le scheduler garde son
claim atomique sur l'escrow et le rapprochement signale les autres alias.
Les fences ajoutées sont elles-mêmes immuables.

## Remboursement et recrédit tardif

La commission originale reste économiquement préservée, son delta projeté
est zéro dans le débit ET dans son inverse. Le recrédit restaure uniquement
les effets sandbox du principal et des frais sortants déjà modélisés ;
aucun crédit ou annulation de commission n'en découle. Une commission
sans preuve locale n'autorise pas à en créer une. Toutes les permissions
de crédit, règlement, retry et libération sont fausses. Le rapprochement
wallet/ledger/trésorerie réelle et les garanties authentifiées YengaPay
restent indispensables. Ne jamais transformer ces répétitions en un
règlement production.

Migration 093 ajoutée au manifeste (98 SQL). Les 97 migrations historiques
restent inchangées. Le reader est interne, non câblé à un endpoint ou job.
