# PR194 — qualification du contrat YengaPay en sandbox

Base : main après fusion de #193. Les 104 migrations sont inchangées.

## Contrat vérifié dans la documentation publique le 19 décembre 2026

- [API Reference](https://docs.yengapay.com/docs/api-reference/) : hôte sandbox distinct https://api.sandbox.yengapay.com/api/v1 ; clé dans le header x-api-key.
- [Guide Payouts](https://docs.yengapay.com/docs/guides/payouts/) : permissions de lecture spécifiques au groupe, projet PAYOUT séparé, configurations/tarifs et solde indicatif. Le montant de transfert, les frais du transfert et les frais de retrait opérateur sont distincts. Un SUCCESS peut devenir FAILED et le guide ne fixe pas de délai irrévocable de finalité.
- [GET payout par ID](https://docs.yengapay.com/docs/api-reference/get-payout-by-id/) : chemin confirmé, mais pas le schéma complet de la réponse 200. L'exemple de création ne prouve pas le contenu exact du GET.
- Le chemin merchant-payment historique de #175 n'est pas décrit dans l'actuel index public API Reference. Le qualifier avec YengaPay; ne pas lui substituer automatiquement une réponse PaymentIntent, un webhook, un autre projet ou l'hôte de production. Le lecteur #175 utilisait par erreur l'hôte production même avec Environment=sandbox. #194 le corrige et maintient séparément le choix explicite production pour les appels internes existants.

Aucun accès réel ni aucun test authentifié au prestataire durant cette PR. Aucun contrat privé, garantie d'idempotence, réservation de liquidité, finalité ou authentification cryptographique native n'est supposé.

## Outil autonome opérateur (hors API / worker / CI réelle)

`go run ./cmd/yengapay-refund-qualification < qualification-local.json`

Sous PowerShell : `Get-Content -Raw qualification-local.json | go run ./cmd/yengapay-refund-qualification`. Configurer la clé de lecture dédiée dans l’environnement local avant de lancer; ne pas saisir ni transmettre la clé dans le chat, le JSON, les logs ou le dépôt.

- Une opération par lancement, environnement sandbox obligatoire, hôte fixé dans le code, aucun argument ni URL arbitraire, aucun secret dans l'entrée JSON.
- Alimenter exclusivement l'opération choisie avec la clé dédiée de lecture sandbox dans la variable `GOSHOP_YENGA_SANDBOX_PAYIN_READ_KEY` ou `GOSHOP_YENGA_SANDBOX_PAYOUT_READ_KEY`. Ne pas réutiliser les clés de création, cash-out ou production, ni les secrets CI génériques. Vérifier le périmètre de la clé dans la Console. Le programme ne peut pas prouver les permissions réellement attribuées par le fournisseur.
- Utiliser uniquement des enregistrements sandbox préexistants et autorisés. Copier les valeurs attendues de sources GoShop/registre de test indépendantes de la réponse GET à qualifier; ne jamais créer de fausse identité ou réservation dans la base. Un payout de test externe ne constitue pas le binding d'un remboursement GoShop.
- Les montants d'entrée sont en centièmes de XOF internes (500 FCFA = 50000); les valeurs de frais/plafonds doivent être explicites même à zéro. Les tests utilisent des valeurs synthétiques, pas des identifiants valides.
- Aucun appel POST, PATCH, DELETE, retry, paiement ou écriture GoShop; pas de fallback de domaine, pas de redirection, timeout par appel. Rapport JSON limité à la compatibilité ponctuelle et aux raisons de revue, sans identifiants, numéro, clé, corps brut ni montant de solde.

### Cas pay-in

Le cas exige les deux projets distincts et les IDs de l'intention de remboursement et du paiement effectivement connus de l'opérateur. Renseigner les valeurs depuis un snapshot autorisé, pas depuis la réponse fournisseur. Exemple de structure (valeurs de démonstration à remplacer ; ne pas lancer tel quel) :

```json
{
  "environment": "sandbox",
  "payin": {
    "organization_id": "test-org",
    "payin_project_id": "test-payin",
    "payout_project_id": "test-payout",
    "shop_id": "00000000-0000-4000-8000-000000000001",
    "payment_id": "00000000-0000-4000-8000-000000000002",
    "refund_id": "00000000-0000-4000-8000-000000000003",
    "original_payin_ref": "intent-test-1",
    "payin_source": "OrangeMoneyAPI",
    "dest_number": "+22671234567",
    "gross_cents": 50000,
    "original_fees_cents": 1000
  }
}
```

Vérifie via le lecteur strict #175 la réponse GET du paiement d'origine (environnement, projet, références, statut, payeur, opérateur, devise, net, frais, brut). Le résultat ne crée pas une observation 086 ni une réserve.

### Cas payout

```json
{
  "environment": "sandbox",
  "payout": {
    "organization_id": "test-org",
    "project_id": "test-payout",
    "payout_id": "YPPO-synthetic",
    "payment_method": "ORANGE_MONEY",
    "dest_number": "+22671234567",
    "principal_cents": 50000,
    "fee_cap_cents": 300
  }
}
```

Trois lectures distinctes du même projet : détail par ID connu, configs, stats. Comparer ID/projet/méthode/devise/destinataire/principal/statut au registre indépendant; coût évalué sur **la même réponse** (pas une seconde lecture pouvant franchir une correction tardive). SUCCESS, frais réels déclarés dans le plafond, composante opérateur explicitement nulle et total exact constituent seulement une concordance du coût déclaré. PENDING, FAILED, composante opérateur manquante ou positive, réponse inattendue : revue. Un solde suffisant et une configuration active montrent une indication à l'heure de lecture, pas une disponibilité réservée ni un prix garanti. Ces lectures ne sont pas un snapshot atomique fournisseur. Un SUCCESS puis FAILED nécessite deux observations distinctes, conservées hors de ce programme.

Le guide sépare les frais du transfert et ceux d'un retrait ultérieur du bénéficiaire. Un test dont la composante opérateur vaut zéro ne démontre pas que le client ne paiera jamais de frais de retrait ultérieurs. La politique GoShop (principal intégral, commission préservée, marchand fautif supporte les frais) reste intangible; faire confirmer la sémantique avant toute activation.

### Codes de sortie et archivage

Le binaire compilé sort 0 si tous les contrôles ponctuels ont concordé, 1 si au moins un point exige revue ou est indisponible, 2 si lancement/entrée/configuration invalide. `go run` peut envelopper le code de sortie du binaire : utiliser un binaire compilé si l'on doit distinguer automatiquement 1 et 2.
Les flags de preuve native, de garanties, finalité, dispatch, règlement, retry et libération restent toujours faux. Même un rapport entièrement concordant ne constitue jamais une approbation. Ne pas intégrer ce rapport à un déclencheur de règlement.

Ne jamais committer qualification-local.json, les clés ou les réponses brutes. Conserver les octets originaux d'éventuels exports autorisés dans une archive privée chiffrée avec accès restreint; la procédure #189–193 peut établir leur provenance interne mais ne démontre pas l'authenticité native ni les droits du bénéficiaire. Le rapport non signé et décontextualisé est un diagnostic de compatibilité; il n'est pas une pièce probante financière. Pour faire analyser un changement de schéma, transmettre uniquement une fixture anonymisée avec mêmes types, présence/absence de champs et relation arithmétique.

## Matrice de qualification à compléter hors CI

| Pièce | Critère | Statut initial |
|---|---|---|
| GET original payé | Identité et brut/frais exacts, environnement et champs documentés | À capturer |
| GET payout PENDING | Identité exacte, pas de déduction de coût final | À capturer |
| GET payout SUCCESS | Décomposition explicite, références exactes et coût réel | À capturer |
| GET payout FAILED après SUCCESS | Conserver les deux états, sans supposer le recrédit | À capturer |
| configs/stats | Types, scope, opérateur, solde indicatif | À capturer |
| Garantie fournisseur | Débit maximum, idempotence et réservation exclusive par référence | Non démontré |
| Relevé de mouvements indépendant | Débit/recrédit par identifiant, rapprochement exact | Non démontré |
| Confirmation du crédit client | Principal intégral et politique de frais opérateur | Non démontré |
| Finalité/corrections | Contrat explicite, politique de correction et replay | Non démontré |

Ne pas présenter des réponses synthétiques CI comme des données YengaPay. En cas de 404, 401, 403, redirection ou absence d'un champ : revue, jamais de fallback ou retry financier. Si la forme réelle contredit le modèle actuel, faire une PR de contrat dédiée et conserver les barrières de règlement.
