# PR192 — Provenance cryptographique des archives financières

## Périmètre et limites importantes

Le registre 095 donne des empreintes déclarées. Les revues 096/097 authentifient les personnes, pas le document. 098 vérifie une attestation de **dépositaire d'archive**, non une attestation native du PSP. Le [contrat API YengaPay](https://docs.yengapay.com/docs/api-reference/) documente les lectures de payouts mais ne donne pas de format de signature détachée des relevés ou de garantie de finalité. Aucun format fournisseur n'est inventé, aucun appel PSP réel n'est ajouté. Aucun montant, wallet, escrow, commission, payout ou statut de remboursement n'est modifié.

## Clés de confiance

Le registre est vide par défaut. Un opérateur DB autorisé provisionne, hors API, une clé publique Ed25519 de 32 octets, après vérification indépendante de l'identité et du mandat du dépositaire. Le dépositaire conserve la clé privée exclusivement hors de GoShop. Une clé est liée à une boutique et une catégorie documentaire; même clé publique non réutilisable dans un autre scope. Il faut une nouvelle clé en cas de rotation. Le registre fige les attributs et le rôle DB de création; seule une révocation irréversible est permise, horodatée par PostgreSQL. Les clés, même expirées ou révoquées, et les reçus demeurent auditables. Le compte DB d'application doit être privé de droits INSERT/UPDATE/DELETE/TRUNCATE sur le registre des clés; le déploiement de rôles DB distincts et le contrôle hors API des dépositaires demeurent prérequis. Un DB owner/administrateur privilégié reste hors du périmètre de ces garde-fous. La clé est une confiance accordée au dépositaire, non une certification YengaPay.

## Manifeste signé v1

Le message Ed25519 est la concaténation UTF-8 des lignes suivantes, toutes séparées par LF (y compris un LF final), sans espaces ajoutés. UUID standard en minuscules, SHA-256 hex minuscule, timestamps en secondes Unix décimales (précision entière). Aucune conversion Unicode ou sérialisation JSON dans le message.

1. GoShop/refund-archive-custody/v1/sandbox
2. shop_id
3. payment_id
4. refund_id
5. claim_id
6. evidence_id
7. archive_ref
8. attestation_id (UUID frais)
9. key_id
10. custodian_ref
11. kind
12. SHA-256 des octets originaux
13. snapshot SHA-256 094/095 (lie le contexte PSP exact)
14. issued_at (Unix seconds)
15. expires_at (Unix seconds)

Le dépositaire signe seulement après avoir obtenu/contrôlé les octets et leur périmètre selon une procédure indépendante. La signature ne prouve pas la véracité des montants ni l'origine native fournisseur. N'utiliser aucune clé de démonstration en exploitation.

## API

Préfixe /api/admin/refund-reviews/{shop_id}/{payment_id}/{refund_id}/{claim_id}/evidence/{evidence_id}.

POST /archive-provenance : JWT, X-Financial-Step-Up (PR191), droit reviewer distinct du collecteur. JSON strict avec attestation_id, key_id, expected_snapshot_sha256, issued_at, expires_at (RFC3339, secondes entières), signature (Base64 Ed25519, 64 octets), artifact (Base64 des octets originaux, 1 Mio maximum). Aucun fichier persistant, URL, chemin, décompression ou log de pièce. L'API calcule elle-même SHA-256, compare au dossier et ignore toute clé non enregistrée. L'intake doit avoir une preuve step-up PR191; les pièces historiques ne sont pas requalifiées rétroactivement. Le snapshot doit être courant. Attestation créée après enregistrement de la clé et collecte, âgée de 10 minutes maximum à l'intake, valide au plus 24 h et couverte par la fenêtre de la clé. L'UUID unique empêche le rejeu. PostgreSQL verrouille le refund, les droits et la clé; les contrôles crypto Go et l'insertion sont dans une seule transaction. Les données brutes ne quittent pas le traitement mémoire vers la base.

GET /archive-provenance/{attestation_id} : même authentification, habilitation collector/reviewer de la boutique. Re-vérifie la signature stockée sur les métadonnées immuables et expose indépendamment état du snapshot et confiance courante. Une révocation, expiration ou correction rend archive_provenance_current faux sans effacer l'attestation. La pièce brute n'est pas relue par ce GET : il s'agit de l'historique d'une comparaison des octets au moment de l'intake. L'identifiant de reçu est retourné à la création; le conserver dans le dossier d'archive. Aucune confiance rétroactive après expiration ou correction.

Le service est le périmètre cryptographique : SQL ne vérifie pas Ed25519. Les triggers imposent scope, session, facteur, rôle, données, fraîcheur, verrou et append-only; des droits DB privilégiés capables d'insérer un reçu hors service ne sont pas une source de preuve de lecture des octets. Le GET revérifie la signature mais ne recalcule pas les octets non conservés. L'exploitation doit isoler l'accès en écriture. Les flags provider_evidence_authenticated et settlement_allowed sont toujours faux. Aucun quorum documentaire ni reçu n'autorise de règlement.

## Validation

Tests synthétiques d'Ed25519, mutation d'octets/signature/scope, révocation, rejeu, droits et snapshots périmés. Aucun accès YengaPay réel ni archive de production.
