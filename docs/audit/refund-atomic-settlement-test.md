# PR #196 — Exécution comptable atomique isolée

Cette étape prolonge la projection 091/092 déjà vérifiée : elle prend les
deux projections canoniques (débit et recrédit lié) des fixtures de
`TestRefundPayoutOutcome_CommittedFenceAndLateCorrection` et exécute
les écritures sur des comptes synthétiques dans PostgreSQL. Ce n'est pas
un règlement de ces remboursements : leurs vrais wallets ne sont ni
rapprochés ni débités et leurs claims restent en quarantaine.

## Périmètre de sécurité

- Le code d'exécution est dans un fichier Go `_test.go`, non compilé dans
  l'API. Schéma `refund_atomic_test` créé uniquement par ces tests et détruit
  à leur fin. Si le schéma existe déjà, le test échoue sans le supprimer.
  Tous les noms de tables modifiées sont explicitement qualifiés.
- Aucun changement de migration, de garde SQL réelle, de registre de
  providers, d'endpoint, de scheduler, ni d'autorisation de soumettre,
  solder, libérer ou réessayer un remboursement.
- Les soldes d'ouverture sont synthétiques et équilibrés ; la trésorerie
  est un compte local fictif, pas le solde YengaPay. Les statuts
  `settled_test` et `review_required_test` n'existent qu'ici.
- Le compte marchand source est intentionnellement gelé et son ledger
  incohérent dans les fixtures existantes. On ne contourne pas ces barrières :
  on construit d'autres comptes et on teste précisément ces refus.

## Opération testée

Le verrou du remboursement sérialise les deux soumissions. Scope
boutique/paiement/escrow, unicité batch/genre, replay exact (même plan),
journal signé et lien inverse sont contrôlés. Dans une seule transaction,
le wallet, sa réserve dédiée et son ledger, le principal escrow (consommé
distinct de libéré historiquement), le paiement, le compte de trésorerie
fictif, le garde de commande et le statut de remboursement changent.
Le reliquat du plafond redevient disponible, sans crédit fictif. Les
autres réserves et fonds held restent intacts. La commission d'origine
reste inchangée ; ceci ne vaut pas reconnaissance de revenu réelle.
La correction tardive restaure exactement les soldes et la réserve,
en revue manuelle, sans nouvelle tentative.

| Cas (centimes stockés, fixture 091/092) | Détenu / contesté | Libéré |
|---|---:|---:|
| Principal client | 50 000 | 50 000 |
| Principal escrow consommé | 48 000 | 0 |
| Débit wallet avec frais sortants | 2 100 | 50 100 |
| Réserve dédiée consommée | 2 200 | 50 200 |
| Frais sortants observés | 100 | 100 |
| Reliquat de plafond disponible | 100 | 100 |
| Commission conservée | 1 000 | 1 000 |
| Trésorerie fictive débitée | 50 100 | 50 100 |

Ces montants sont stockés en centimes selon `interfaces/utils/money.go` :
50 000 centimes = 500 FCFA, 2 100 = 21 FCFA et 50 100 = 501 FCFA.
Les frais sortants simulés de 100 centimes correspondent à 1 FCFA,
pas à un tarif PSP vérifié. Le modèle ne
prend pas en charge les remboursements partiels ni la responsabilité
non établie. Ils demeurent en revue.

## Validation exigée

Pour les trois états escrow, vérifier : refus scope/permis, gel, dette,
divergence ledger, fonds insuffisants, trésorerie fictive insuffisante,
échec après écritures partielles et avant commit, concurrence, conflit
de rejeu et de batch, correction sans débit ou non exacte, inverse
atomique et interdiction d'un nouveau débit après correction. Les tests
existants vérifient ensuite que les vraies données (wallet, transactions,
paiement, escrow, marker de commande) sont inchangées.

Cette preuve d'atomicité des écritures sur comptes isolés n'est ni une
implémentation de production, ni une qualification PSP. Il restera à
définir le modèle/migration de consommation réelle, le protocole de
preuve indépendante et la reprise durable, puis à intégrer et qualifier
chaque fournisseur avant d'autoriser un règlement réel.
