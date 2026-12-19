# PR #195 — Consolidation interne sans accès PAYOUT

Base revue : main après #194. Le projet SANDBOX de type MERCHANT permet de
rejouer les encaissements historiques, mais les mouvements de retrait fournis
ne constituent pas une preuve de qualification du contrat PAYOUT. Le KYC et
la qualification réelle sont différés. Aucun appel PSP n'est activé.

| Composant existant | Constat / action |
|---|---|
| Demande et idempotence (078–080) | Intention non soumise ; verrou paiement et commande ; montant total revalidé ; annulation transactionnelle. Création HTTP désormais autorisée sur le propriétaire courant verrouillé, avant lookup ou replay. |
| Financement marchand et décision de responsabilité | Protection escrow, réserve dédiée, décisions de faute et revue manuelle ; conservation de la commission en cas de faute établie. |
| Preuve pay-in, préflight, identité, claim et résultat payout | Contrôles et traces locaux ; aucune qualification d'un nouveau PSP. |
| Journal 090, simulations 091–093, rapprochement 094 et revue administrative ultérieure | Effets projetés et preuves diagnostiques uniquement ; ne pas confondre avec écritures comptables réelles. |
| Recovery | Les ambiguïtés restent à rapprocher ; une absence de confirmation n'autorise pas un second envoi. |

## Suite et limites
- Tester le règlement atomique dans un environnement isolé : consommation
  escrow distincte de la libération, débit du wallet et ledger équilibré,
  commission maintenue, réserve consommée, montants/statuts réels cohérents ;
  couvrir aussi défaut de fonds, crash, concurrence et rejeu. Aucun de ces
  tests ne doit activer un envoi externe.
- Revoir reprise et rapprochement sans dispatch automatique incertain.
- Préparer une abstraction de capacité PSP ; ne pas assimiler un retrait
  marchand à un remboursement client et ne jamais inventer les capacités
  Orange Money. L'adaptateur réel nécessite documentation, contrat et tests
  de qualification propres au fournisseur.
- Le client reçoit l'intégralité du principal. Le marchand fautif supporte
  les frais initiaux non restitués, la commission et les frais sortants ;
  responsabilité non établie = revue manuelle ; fonds insuffisants = blocage.

Cette PR ne modifie aucune migration, ne déplace aucun fonds, ne crée aucun
payout et ne rend pas le règlement réel disponible. La qualification externe
et la validation du règlement définitif restent des conditions de production.
