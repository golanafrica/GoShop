# PR #189 — Dossier de preuves externes (095)

## Cadre
Le contrat confirmé reste intact : principal intégral au client gagnant,
frais d'origine non restitués et frais sortants supportés par le marchand
fautif, commission GoShop non annulée. Responsabilité non établie : revue
manuelle ; aucune avance implicite de la plateforme.

La documentation publique YengaPay décrit les coûts rapportés d'un payout,
les tarifs/limites et le solde du projet, ainsi que les corrections tardives
de SUCCESS vers FAILED :
- https://docs.yengapay.com/docs/guides/payouts/
- https://docs.yengapay.com/docs/api-reference/get-payout-by-id/

Ces lectures ne démontrent pas une réservation exclusive de liquidité,
un relevé des mouvements indépendant, l'idempotence après timeout ou une
finalité irrévocable. Le GET par ID ne documente pas le corps détaillé de
la réponse. Aucune API de garantie inventée, aucun appel réel ajouté.

## Inventaire des pièces à obtenir

| Catégorie | Vérifications à effectuer avant qualification externe |
|---|---|
| submission_identity | Liaison exacte et unique de la référence GoShop, du payout et du périmètre ; contrat de déduplication et recherche après timeout. |
| movement_statement | Débits et recrédits associés, indépendants, horodatés, complets, non dupliqués ; rapprochement individuel 094. |
| actual_fees | Frais réellement facturés, composante opérateur explicite, total débité, devise/arrondi et respect du plafond ; absence de double facturation des frais d'origine. |
| customer_credit | Principal intégral réellement crédité au bénéficiaire prévu, traitement des frais opérateur sans réduction du remboursement. |
| exclusive_liquidity | Garantie/réservation distante dédiée et corrélée au payout ; un solde agrégé ou un tarif indicatif ne suffit pas. |
| finality_policy | Contrat documenté de finalité et correction, lecture tardive authentifiée ; SUCCESS seul ne suffit pas. |

Le modèle ne stocke pas les réponses HTTP, pièces brutes, clés, numéros
de téléphone ou données personnelles du bénéficiaire. L'archive de pièces
doit être sécurisée hors de la base d'inventaire. La pièce est référencée
par UUID opaque et SHA-256 de ses octets. Le collecteur et la date de
collecte sont déclaratifs ; ils ne représentent ni authentification de
l'opérateur ni garantie d'heure fournisseur. Le code ne télécharge pas
l'archive et ne vérifie pas que le hash correspond à la pièce réelle.

## Protocole interne sans règlement

1. InspectRefundExternalReview charge la vue tenant-scoped 095, seulement
   pour un claim commité incertain en sandbox. Son hash correspond au
   snapshot JSONB complet et canonique de 094 (timestamps UTC).
2. Collecter les références des pièces dans l'archive contrôlée, calculer
   les empreintes en dehors de l'application, conserver la référence à
   l'identité du collecteur déclaré. Ne jamais y inscrire les secrets.
3. RecordUnverifiedRefundEvidence exige le snapshot attendu et le couple
   tenant/paiement/refund/claim. Le trigger PostgreSQL verrouille le refund
   sans attente, compare l'état courant, impose une collecte entre le
   dernier fait local et l'heure DB et enregistre lui-même le snapshot et
   l'heure d'écriture. Le verrou ne couvre aucun accès externe.
4. Aucun UPDATE, DELETE ou TRUNCATE des pièces. Les doublons de hash ou
   UUID d'archive par claim sont rejetés, même si le type change. Une
   nouvelle pièce n'écrase pas une ancienne. Le même hash sur deux dossiers
   distincts peut être un document de politique partagé : sa portée doit
   encore être authentifiée.
5. Une correction, un changement des faits locaux ou une perte de
   concordance rend les snapshots différents historiques. Les pièces
   historiques restent disponibles ; l'inventaire indique les catégories
   manquantes pour le snapshot courant. Un snapshot égal n'est PAS une
   preuve de fraîcheur des pièces, ni une version monotone des wallets,
   ni une garantie d'absence de changement après lecture. La collecte
   de toutes les catégories n'est en aucun cas une validation.
6. Les flags evidence_authenticated, provider_treasury_verified,
   provider_finality_verified, actual_fees_verified, customer_credit_verified,
   exclusive_liquidity_verified, dispatch/settlement/retry/release/
   commission_credit_allowed restent toujours FALSE.

Il n'existe pas de flux d'authentification/autorisation d'un opérateur
financier ni d'interface d'administration dans cette PR : les méthodes
sont internes, non câblées. La future revue doit authentifier la provenance
et la portée de chaque pièce, contrôler les montants, imposer un RBAC
administratif et une validation distincte de la collecte (séparation des
rôles). Aucun approbateur ne peut lever le blocage par un simple marqueur.
Les blockers 094 restent la référence ; aucune décision de règlement n'est
calculée depuis l'inventaire 095. Aucune écriture financière ni appel
payout, retry, reverse, release ou crédit réel.

## Validation
- Une migration additive, manifeste exhaustif de 100 SQL, 99 antérieurs inchangés.
- Tests de type/digest, dates, portée et claim non commité, duplication,
  snapshot canonique quels que soient les fuseaux des sessions PostgreSQL,
  interdiction de modifier l'inventaire et immutabilité du dossier.
- Les six catégories collectées ne rendent jamais le remboursement
  autorisé ; correction tardive dans les trois états escrow : pièces
  historiques et rejet du digest périmé en Go ET SQL.
- Tests synthétiques ; aucun document authentifié YengaPay, aucune liquidité
  ou finalité réelle démontrée, aucun accès production.
