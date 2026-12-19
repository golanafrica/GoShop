# PR #190 — Gouvernance administrative des dossiers de remboursement

## Autorisation et périmètre

Une seule migration additive 096, 101 SQL au manifeste. Toutes les méthodes
restent réservées aux claims incertains sandbox. Les routes sont sous le
groupe /api/admin authentifié JWT, rôle admin/super_admin. Le rôle JWT ne
suffit pas : PostgreSQL exige le compte actif, non verrouillé, rôle actuel,
session non révoquée, non expirée, appariement user + session + SHA-256 du
bearer exact, autorisation activée pour la boutique et capacité requise.

La table refund_financial_review_grants est vide par défaut ; aucune
attribution automatique même au super_admin. Une habilitation par
(shop_id,user_id), collector OU reviewer. Sa gestion est réservée à une
procédure administrative DB contrôlée hors de ces endpoints (pas de route
d'auto-attribution). La couche DB relit et verrouille les lignes actuelles
afin qu'une révocation concurrente ne soit pas ignorée. Le hash présenté
est un paramètre, jamais une propriété du journal ou de la réponse.

Les sessions qui ne contiennent pas le jti ou dont le token a été renouvelé
sans actualisation du hash de session sont refusées : se reconnecter.
Le 2FA existant n'est pas rendu obligatoire ni refondu par cette PR ; avant
production pour des actions financières réelles, une authentification forte
et anti-rejeu persistée doit être revue séparément.

## API documentaire (aucun décaissement)

Préfixe /api/admin/refund-reviews/{shop_id}/{payment_id}/{refund_id}/{claim_id}

- GET / : snapshot, nombre de pièces présentes / historiques / collectes
  authentifiées / pièces doublement examinées / pièces rejetées.
- GET /evidence?limit=50&offset=0 : métadonnées et statut des pièces (pas la
  pièce brute, pas de token). Les documents historiques sont identifiés.
- POST /evidence : kind, archive_ref, artifact_sha256,
  expected_snapshot_sha256, collected_at. L'identité du collecteur provient
  exclusivement de l'authentification, jamais du JSON.
- POST /evidence/{evidence_id}/decision : expected_snapshot_sha256,
  action (document_accepted ou document_rejected), reason_code.
  Acceptation : document_reviewed. Rejet : scope_mismatch, amount_mismatch,
  insufficient_evidence, policy_conflict, customer_credit_unproven,
  other_conflict. Pas de texte libre ni de preuve brute dans l'audit.

Le JSON est borné et les champs inconnus sont rejetés. Réponses sans cache.
Le processus ne télécharge pas l'archive et ne confirme pas son empreinte
réelle ; le terme « collecte authentifiée » vise l'acteur, pas le document.
Les pièces historiques 095 non authentifiées restent telles quelles et
aucune route ne permet de leur ajouter rétroactivement une collecte.

## Invariants

La collecte et son événement se créent atomiquement. La décision lie
l'identité/session interne et le rôle constaté de l'acteur, le document,
le snapshot exact et l'heure DB. Le guard relit le refund en verrou
NOWAIT, le snapshot local 094 et l'habilitation. L'archive, les événements
et les identifiants sont immuables ; aucun DELETE/UPDATE/TRUNCATE courant.
Un seul avis par identité et par pièce, même avec une nouvelle session.
Le collecteur ne peut jamais examiner sa propre pièce, même après
changement de capacité. Au moins deux reviewers distincts doivent accepter
chaque pièce courante ; tout rejet de cette pièce rend la revue incomplète.
Une correction financière rend les décisions liées à un snapshot différent
historiques sans les effacer. Aucun vote historique n'est transféré.

Un dossier courant contenant six catégories où toutes les pièces sont
collectées par un acteur autorisé et doublement examinées peut être marqué
documentary_review_complete. Cela signifie seulement completion de la
revue déclarative, même si les faits PSP sont contradictoires : ce n'est
pas une approbation de règlement. Les blockers 094 restent inchangés.
Tous les flags de vérification externe et de permissions financières
restent FALSE. Aucune écriture wallet, escrow, réserve, commission, payout,
reverse, retry, release ou règlement réel.

Les comptes DB privilégiés peuvent administrer le schéma et des rôles
DB distincts/restrictions d'accès sont à prévoir dans le déploiement.
Les fonctions sont SECURITY INVOKER, pas une élévation de privilèges.
Les droits sur les grants sont une responsabilité de l'exploitation.

## Tests

Vérifier isolation par shop, sessions absentes/incorrectes/révoquées,
rôle marchand et admin sans habilitation refusés, séparation des rôles
même après changement de grant, double vote impossible, deux approbateurs
distincts, rejet irréversible, correction tardive dans les trois états
escrow, absence de toute mutation financière dans les fixtures complètes.
Aucun accès YengaPay réel ; aucune preuve externe authentifiée.
