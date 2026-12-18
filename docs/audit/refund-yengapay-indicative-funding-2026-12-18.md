# PR #185 — YengaPay : diagnostic réel du contrat en lecture seule

Base : consolidation #184 (`bffdd480`). Les 96 migrations et toutes les
réservations existantes restent inchangées. Aucun accès réseau n'est câblé
au serveur, aucun worker, endpoint public, payout, retry ni règlement.

## Contrat public revu le 18 décembre 2026

Sources officielles :
- https://docs.yengapay.com/docs/guides/payouts/
- https://docs.yengapay.com/docs/api-reference/
- https://docs.yengapay.com/docs/api-reference/get-payout-by-id/

Le projet PAYOUT est distinct du projet d'encaissement. Le guide décrit deux
lectures utiles : `GET /groups/{groupId}/project/{projectId}/payout/configs`
(tarifs et limites) et `GET /groups/{groupId}/project/{projectId}/payout/stats`
(`currentBalance`). Elles ne constituent pas une garantie individuelle du
prix ou une réservation de trésorerie. Le GET par identifiant confirme un
état observé. Le guide signale que SUCCESS peut ultérieurement devenir
FAILED ; aucune durée de finalité irrévocable n'est démontrée.

La réponse de création documente le montant envoyé, `fees`,
`operatorWithdrawalFees` et `totalDebited`. Le GET par ID ne détaille
pas publiquement chaque champ de réponse : il faut vérifier sa forme sur
des fixtures sandbox authentifiées. Il n'est pas permis d'inférer un
mouvement de trésorerie à partir de ces chiffres.

Le guide distingue les frais de transfert du retrait ultérieur par le
bénéficiaire. Il indique que le réglage `includeOperatorWithdrawalFees`
peut augmenter le montant envoyé pour couvrir ces frais. Pour le
remboursement GoShop, le principal approuvé doit parvenir intégralement au
client sans en déduire les frais sortants. Les coûts additionnels et le
traitement d'un retrait ultérieur sont à expliciter avec le fournisseur ;
aucun choix d'activation ni calcul de majoration n'est fait dans cette PR.

## Comportement implémenté

- Diagnostic interne sandbox (identité durable, pay-in fraîche et couverture
  locale avant/après la lecture). Deux GET authentifiés au périmètre exact du
  projet PAYOUT. Le tarif est lu en points de base, les limites et le solde en
  centièmes de FCFA, sans arrondi flottant. Le taux est une indication :
  aucune estimation n'est convertie en frais réels ou plafond garanti.
- Configuration avec opérateur inactif, principal hors limites ou solde
  inférieur à principal + plafond approuvé : indicateurs et bloqueurs
  distincts. Une donnée absente, ambiguë, contradictoire, hors périmètre,
  vieille de plus de deux minutes ou malformée nécessite une revue.
  Le code accepte l'alias ORANGE du guide pour ORANGE_MONEY et les codes
  exacts ; pas d'alias conjecturaux pour les autres opérateurs.
- Le solde brut d'un projet potentiellement commun à plusieurs shops n'est
  pas retourné dans le diagnostic et n'est pas exposé via le GET marchand.
  L'interface indicative est distincte de l'interface de garantie de la
  PR178. `ProviderGuaranteesVerified`, `DispatchAllowed` et
  `SettlementAllowed` restent faux.
- Lecture du coût rapporté par ID déjà lié indépendamment : exact principal,
  statut SUCCESS constaté, frais en FCFA entiers sous plafond, composante
  opérateur explicitement nulle et total = principal + frais. Une composante
  absente/positive ou un débit inexpliqué part en revue ; FAILED ou PENDING
  n'est pas une preuve de recredit. Le diagnostic n'établit ni lien initial
  du payout, ni mouvement indépendant, ni finalité, ni autorisation.
  Il ne remplace pas les observations 089 ou le journal 090.
- Les politiques métier restent identiques : remboursement intégral du
  client gagnant, frais supportés par le marchand fautif, commission
  GoShop intacte, responsabilité ambiguë en revue manuelle.

## Preuves supplémentaires indispensables (NO-GO réel)

Demander au prestataire, et éprouver en sandbox avec identifiants anonymisés :
1. Une référence marchande immuable/recherche exacte, et le mécanisme
   d'idempotence pour une soumission dont la réponse est perdue. Une recherche
   par montant, téléphone ou date ne suffit pas ; un 404 n'autorise pas un retry.
2. Une garantie de coût complet (dont la sémantique de frais opérateur,
   le montant effectivement crédité au client et les règles d'arrondi),
   ainsi qu'une réservation exclusive distante liée à cette référence.
3. Des événements de mouvement/débit/recredit identifiables indépendamment
   d'un snapshot de solde, avec identifiants et montant de chaque mouvement.
4. La règle de finalité/délai de relecture et les corrections tardives ; aucune
   présomption de finalité après un simple délai local.
5. Des réponses GET authentifiées (PENDING, SUCCESS, FAILED tardif, champ
   opérateur et total) ; une clé de lecture dédiée n'est pas une clé de payout.

Les tests de cette PR utilisent des fixtures synthétiques et PostgreSQL de CI.
Ils ne certifient pas la forme réelle ou le contrat privé du prestataire.
Ne jamais promouvoir un batch 090/091 sandbox en écriture financière réelle.
Le règlement atomique réel, son modèle d'escrow et son inverse restent
bloqués jusqu'à l'obtention des preuves et à une validation séparée.
