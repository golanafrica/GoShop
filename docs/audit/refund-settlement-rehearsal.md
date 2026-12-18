# PR #183 — Préparation atomique du règlement (091)

La migration 091 prépare des effets comptables atomiques à partir d'un mouvement
de trésorerie sandbox enregistré en 090 et des faits 081–089 encore protégés.
Il ne s'agit **pas** d'une activation du règlement réel. Le snapshot est un
diagnostic historique, jamais une autorisation. Aucun endpoint, worker ou
adaptateur provider n'est câblé. Toutes les réservations réelles restent actives.

## Invariants

- Un seul enregistrement immuable par batch et type ; le verrou canonique du
  remboursement est acquis avant toute relecture ou insertion. Les autres
  verrous sont NOWAIT ; contention ou incohérence = arrêt/revue.
- Identité boutique/paiement/remboursement/escrow/claim, décision marchand fautif,
  état actuel du paiement, escrow et réserve, preuve de mouvement sandbox et
  absence d'anomalies revalidés. Les effets sont dérivés par le serveur, pas par
  le demandeur ; rollback = aucun enregistrement, replay = diagnostic historique.
- Le solde du wallet et le ledger varieraient du même montant signé ; les
  réserves seraient consommées intégralement et le reliquat du plafond serait
  disponible (pas un crédit). Les autres réserves, held et dette ne sont pas
  touchés. Commission GoShop inchangée et frais initiaux non facturés deux fois.
- Le recrédit exact lié au débit nécessite une répétition préalable du débit ;
  il inverse strictement toutes les variations et restaure la réserve dans la
  simulation. Il n'autorise ni deuxième payout ni libération automatique.
- Le journal brut du wallet est rapproché du solde au moment du diagnostic ;
  une différence est un blocage à examiner, pas une correction automatique.
  Une boutique gelée, endettée ou un ledger incohérent peut être diagnostiqué
  sans que cela constitue une autorisation de débiter réellement. Si le wallet
  est absent ou le compteur de réserves incohérent, aucune répétition.
- Les mutations réelles de 081–090 ne sont pas assouplies. La méthode historique
  EscrowAccount.Refund() met la commission à zéro ; elle est exclue. Le statut
  projeté `would_settle` n'est pas un statut réel. Le modèle escrow devra
  distinguer la consommation du principal marchand d'une libération et d'une
  annulation de commission : aucune réutilisation de released_amount_cents.

## Exemple (FCFA)
| Effet projeté au débit | Escrow détenu | Escrow libéré |
|---|---:|---:|
| Principal client | 500 | 500 |
| Variation dette escrow | -480 | 0 |
| Variation solde et ledger wallet | -21 | -501 |
| Variation réserve wallet (plafond de 2) | -22 | -502 |
| Reliquat du plafond | 1 | 1 |
| Variation trésorerie PSP | -501 | -501 |
| Commission conservée | 10 | 10 |

Les effets du recrédit lié sont exactement inverses. Une contradiction reçue
avant la répétition du débit exige une revue manuelle ; ne pas reconstruire un
succès a posteriori. Les diagnostics ne modifient ni wallet_transactions,
merchant_wallets, escrow_accounts, paiements, remboursements ni commandes.

## Prochaines barrières avant production
Contrat YengaPay vérifié par preuves authentifiées (garantie de frais,
liquidité, idempotence, confirmation de mouvement réel, finalité et corrections),
réconciliation réel wallet et trésorerie, reconnaissance/maintien de la
commission selon l'historique de chaque escrow, nouveau statut et ledger de
règlement réel approuvés, tests transactionnels/reprise après crash et audit
de migration sur copie représentative. Ne pas permettre de convertir un
batch sandbox en règlement production. Pas de compensation, retry, paiement réel
ou libération avant validation indépendante.

Migration 091 ajoutée au manifeste, 94 migrations au total ; aucun des 93 SQL
précédents modifié. La CI doit appliquer toute la chaîne et tester son rejeu.

## PR #186 — Modèle de consommation du principal

La [migration 092](refund-escrow-consumption-rehearsal.md) complète ce diagnostic :
consommation du principal distincte du montant libéré, inverse lié et
commission à rapprocher. Aucune mutation du modèle escrow réel.
