# PR193 — Boundary PostgreSQL de la revue financière sandbox

## Pourquoi

L'API et les migrations utilisaient souvent les mêmes credentials PostgreSQL, y compris postgres. Un owner/superuser ne peut pas être traité comme un compte métier restreint. Les privilèges directs de verrouillage UPDATE sur une table de confiance sont également incompatibles avec un véritable registre en lecture seule pour l'API.

## Modèle de privilèges (099)

Quatre groupes cluster-wide NOLOGIN, sans password ni attribution à un login existant:

| Rôle | Accès |
|---|---|
| goshop_refund_runtime | Lecture des documents/états et appels contrôlés de revue, step-up, habilitations et provenance; aucun INSERT/UPDATE/DELETE/TRUNCATE/TRIGGER direct sur les huit tables protégées. Pas de lecture des digests step-up ni compteurs TOTP. |
| goshop_refund_trust_operator | Provisionner/révoquer des clés d'archive par colonnes autorisées; créer/révoquer un grant_manager actif via une routine hors API, avec révision et 2FA. Pas d'écriture brute des grants ou journaux. |
| goshop_refund_auditor | Lecture des documents, décisions, historique des droits, clés, attestations et vue step-up expurgée des digests, compteurs et secrets. Aucun droit de mutation ni d'émission. |
| goshop_refund_executor | Propriétaire NOLOGIN des routines SECURITY DEFINER, jamais membre d'un autre rôle et aucun membre ne peut l'assumer; privilèges précis sur les tables pour lecture, écriture autorisée et verrous. N'est pas owner des tables, n'est pas superuser. |

Les nouveaux appels contrôlés lient la session, le scope, les capacités, le TOTP et les révisions. Les champs de preuve et timestamps sont dérivés dans SQL; l'exécuteur détient UPDATE(id) sur les tables nécessitant FOR SHARE/UPDATE sans exposer ces droits aux logins de revue. L'ancien chemin de collecte unverified interne n'est pas accordé au runtime. Les fonctions historiques 096 mono-facteur restent refusées. Les fonctions SECURITY DEFINER fixent search_path à pg_catalog, public, pg_temp et révoquent EXECUTE à PUBLIC. Aucun rôle non fiable ne doit pouvoir créer d'objet dans public.

Le Go service reste le périmètre cryptographique de confiance: il vérifie le TOTP et Ed25519 avant d'appeler les routines d'enregistrement. SQL contrôle les attributs, verrous, compteur, signature de forme et permissions, mais ne recalcule ni le TOTP secret ni Ed25519. Une compromission du processus Go ou de ses credentials et secrets (ou un DB owner/DBA) n'est pas neutralisée par ces ACL. Ces restrictions ne constituent pas une refonte de toutes les permissions des flux financiers existants.

## Déploiement obligatoire avant le binaire 193

1. Sauvegarder et tester sur un environnement non production. Utiliser un DBA/migrateur autorisé à créer les groupes et à changer le propriétaire des fonctions (notamment CREATEROLE et droits sur le schéma); l'exécuteur n'est jamais un login. Si le service managé ne permet pas ces opérations, demander au DBA de provisionner et appliquer 099; ne pas contourner.
2. Appliquer le manifeste complet avec le runner habituel, puis exécuter comme migrateur : `psql -X -v ON_ERROR_STOP=1 -f scripts/provision_app_runtime.sql` sur la base cible. Le script accorde au groupe runtime un socle opérationnel SELECT/INSERT/UPDATE/DELETE sur les tables ordinaires existantes, SELECT sur vues, USAGE/SELECT sur séquences; il exclut les huit tables protégées, l'historique des migrations et la vue d'audit sensible. Aucun CREATE/TRUNCATE/DDL accordé. Examiner les privilèges opérationnels et refaire le script après toute nouvelle migration. Ne jamais faire GRANT ALL ON ALL TABLES ni demander à l'API d'être owner.
3. Créer trois logins neufs et séparés, avec mots de passe distincts choisis par l'opérateur (via psql `\\password`, secret manager ou mécanisme approuvé), sans superuser/CREATEDB/CREATEROLE/REPLICATION/BYPASSRLS. Attribuer exclusivement le groupe correspondant. Exemple de noms à adapter (exécuter comme DBA):
   ```sql
   CREATE ROLE goshop_api_login LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
   CREATE ROLE goshop_trust_login LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
   CREATE ROLE goshop_audit_login LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
   GRANT goshop_refund_runtime TO goshop_api_login;
   GRANT goshop_refund_trust_operator TO goshop_trust_login;
   GRANT goshop_refund_auditor TO goshop_audit_login;
   ```
   Ne jamais donner l'exécuteur à un login. Les roles prédéfinis pg_write_all_data, pg_read_all_data, les propriétaires d'objets ou du schéma, les droits colonne cachés, les memberships indirects et droit CREATE sur public sont incompatibles avec l'API. Si la base a des ACL historiques, révoquer les droits excédentaires avant le déploiement.
4. Se connecter **réellement** en tant que login API (pas SET ROLE depuis postgres) et exécuter `SELECT public.refund_runtime_privileges_safe();`. Résultat attendu : true. Le binaire refuse de démarrer pour APP_ENV=production/prod si absent, inaccessible ou faux. Le contrôle porte sur les privilèges du login au démarrage; contrôler les changements ACL ultérieurs et redémarrer/retester après changement.
5. Fournir DB_USER et DB_PASSWORD du login API via un secret distinct. Kubernetes : exécuter le Job goshop-migrate séparément, puis le script de provisioning, puis créer goshop-db-runtime (DB_USER, DB_PASSWORD); le pod API ne contient plus l'initContainer migrateur ni le secret owner. Docker Compose : `.env` reste exclusivement la configuration API; fournir DB_MIGRATION_USER/DB_MIGRATION_PASSWORD par variable de shell ou fichier d'interpolation séparé, jamais dans `.env` injecté à l'API. Le mode développement conserve les anciens defaults. Pour une base existante ne pas changer la valeur POSTGRES_USER en supposant qu'elle crée automatiquement un nouveau login. Provisionner via connexion DBA après les migrations et avant l'API.

En exploitation, un opérateur authentifié auprès de PostgreSQL exécute `SELECT public.provision_refund_grant_manager(shop_uuid,user_id,true,0)` pour un nouveau grant_manager. L'audit stocke session_user. La rotation/révocation des clés est réservée au login confiance, et le GET de provenance revalide toujours la signature et la confiance.

## Validation

Tests avec de vrais logins PostgreSQL distincts, sans SET ROLE depuis le compte de migration pour les appels métier. Le login de test runtime ne doit pas écrire directement, lire les digests ni assumer l'exécuteur. Le contrôle détecte notamment une dérive de droits sur une colonne ou une appartenance au rôle confiance. Même les transactions normales (step-up concurrent, collecte, double décision, grant_manager, attestation, correction tardive) passent via le runtime. Un objet temporaire homonyme ne détourne pas la fonction SECURITY DEFINER. Le login confiance peut provisionner/révoquer une clé et un manager, l'auditeur ne peut pas muter les tables.

## Limites

Aucun paiement réel ni progrès de la finalité PSP. Le contrôle ne remplace pas le cloisonnement de tous les services, la restriction de toutes les permissions opérationnelles legacy, l'authentification indépendante du prestataire ni les contrôles de trésorerie. Le déploiement production doit provisionner des comptes/ACL avant de démarrer; aucun secret ni changement d'infrastructure réelle n'est effectué par cette PR.
