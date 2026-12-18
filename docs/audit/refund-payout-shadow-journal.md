# Remboursements : journal miroir de trésorerie sandbox (090)

Ce journal est un exercice comptable isolé. Il n'autorise aucun payout, aucun
règlement définitif, aucune libération de réservation, aucun crédit réel,
aucune modification de commission et aucune relance automatique.

Le lecteur de mouvement de trésorerie est un port interne hypothétique.
Il ne représente pas un endpoint ou une garantie documentés par YengaPay.
La preuve doit être authentifiée par une future intégration indépendante,
correspondre exactement au projet, à l'organisation, à la référence locale,
au payout, à la devise, au sens, au montant et à un identifiant unique du
mouvement. Un webhook SUCCESS ou un simple solde ne suffit pas.

## Règle du marchand fautif

Pour 500 FCFA de remboursement intégral, frais entrants 10 FCFA, commission
GoShop 10 FCFA, plafond sortant 2 FCFA et frais sortants réels 1 FCFA :

| Écriture simulée | Escrow détenu | Escrow déjà libéré |
|---|---:|---:|
| Débit dette escrow | 480 | 0 |
| Débit dette wallet pour principal | 20 | 500 |
| Débit dette wallet pour frais sortants | 1 | 1 |
| Crédit trésorerie prestataire | 501 | 501 |

Le client doit recevoir 500 FCFA, GoShop conserve 10 FCFA de commission.
Les frais entrants ne sont pas facturés deux fois : ils sont déjà intégrés
au complément de principal lorsque l'escrow est détenu. Après libération,
le principal entier et les frais sortants sont financés par le marchand.
Le reliquat du plafond réservé n'est pas libéré par cette PR.

Chaque batch définit toutes les lignes et garantit l'équilibre débit/crédit
sans insertion de lignes partielle. Le verrou du remboursement permet de
revérifier les faits 081 à 089 après la lecture externe. Un batch par type et
un mouvement par périmètre ; toute collision bloque. Ni UPDATE ni DELETE
n'est autorisé. Une correction SUCCESS vers FAILED ne crée un batch inverse
que si le recrédit exactement égal au débit réel est observé séparément et
relié au mouvement d'origine. Un conflit ou remboursement partiel demeure en
revue. Les cas sans responsabilité établie restent hors de ce flux.

Les vues de suivi exposent uniquement des écritures simulées ; la quarantaine
et les réservations réelles persistent. Avant toute activation production,
valider le contrat fournisseur, le rapprochement de trésorerie et les
écritures réelles atomiques, avec reprise après crash et tests E2E sandbox.

Migration 090 ajoutée au manifeste complet ; aucun SQL historique réécrit.
