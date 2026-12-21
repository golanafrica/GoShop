# PR #186 — Consommation du principal escrow (092)

Cette migration complète 090 (journal sandbox immuable) et 091 (préparation
atomique) par une vue historique en lecture seule. Pas de journal writable
redondant, pas de nouvelle colonne live, pas de backfill monétaire. Elle
reconstitue exclusivement les faits déjà validés, jamais un état courant
ou disponible. Aucun endpoint, scheduler, dispatch ou règlement réel.

## Modèle de consommation

Pour un remboursement intégral avec faute marchand dûment établie :

- G = principal brut client ; F = frais initiaux non restitués ; C = commission
  GoShop originale ; K = frais sortants effectivement observés dans le sandbox.
- Total escrow historique = G - F ; droit marchand initial = G - F - C.
- Droit marchand initial = libéré historiquement + consommé par le
  remboursement projeté + principal marchand restant (pour chaque côté
  avant/après). Aucun de ces termes ne constitue un solde disponible.
- Escrow détenu ou contesté : D = G - F - C est consommé au débit simulé ;
  la part wallet marchand couvre G - D (F + C), plus K. Aucun frais initial
  n'est ajouté une seconde fois.
- Escrow déjà entièrement libéré : D = 0, historique libéré inchangé ;
  wallet marchand couvre G + K. Les fonds ne proviennent pas d'un escrow
  déjà vidé.
- La commission C est économiquement préservée ; son delta est zéro.
  Cela ne signifie pas qu'elle a été reconnue au ledger GoShop. Pour
  l'escrow détenu, vérifier la reconnaissance ; pour l'escrow libéré,
  rapprocher la commission historique. Pas de double crédit.

| Exemple en FCFA | Détenu / contesté | Déjà libéré |
|---|---:|---:|
| Principal client | 500 | 500 |
| Frais initiaux | 10 | 10 |
| Commission conservée | 10 | 10 |
| Droit marchand initial | 480 | 480 |
| Libéré avant / après | 0 / 0 | 480 / 480 |
| Consommé avant / après | 0 / 480 | 0 / 0 |
| Restant avant / après | 480 / 0 | 0 / 0 |
| Débit wallet principal | 20 | 500 |
| Débit wallet frais sortants | 1 | 1 |
| Trésorerie sortante | 501 | 501 |

## Recrédit tardif

Seul un batch de recrédit 090 et sa répétition 091 liés au débit d'origine
produisent une projection inverse. Identités, scope, références et montants
doivent correspondre. Le recrédit inverse consommation, dette escrow,
principal wallet, frais sortants, réserve, principal client et trésorerie ;
l'historique de libération et la commission restent inchangés. Le statut
escrow historique provient du débit d'origine ; le statut observé à
l'enregistrement du recrédit est distinct. La répétition d'origine reste
immuable. Réserve et clôture réelle ne changent pas, même si le net simulé
est nul. Aucun retry, libération ou paiement réel ne peut s'ensuivre.

## Accès et compatibilité

`refund_escrow_consumption_rehearsal` est une vue non modifiable ;
`LoadRefundEscrowConsumptionRehearsal` filtre boutique, paiement,
remboursement, batch et requiert une répétition 091 existante. Les anciennes
migrations restent inchangées, 092 ajoutée au manifeste (97 SQL).
Les cas de remboursement partiel, escrow partiellement libéré et faute
non établie ne sont pas élargis : revue manuelle.

La qualification contractuelle des frais, la liquidité garantie, la finalité,
le rapprochement du ledger et de la trésorerie réels et la reconnaissance de
la commission constituent toujours des barrières avant tout règlement
production. La projection sandbox ne pourra jamais être convertie en un
règlement réel sans un nouveau protocole indépendant de preuve et de contrôle.

## PR #187 — Commission

La [migration 093](refund-commission-reconciliation.md) distingue le maintien économique de la commission d'une écriture locale effectivement concordante ; la preuve de trésorerie et les autorisations restent absentes.
