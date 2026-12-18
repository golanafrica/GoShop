# Plan de migration PostgreSQL — GoShop

État contrôlé : branche de la PR #180 (`f4fa276`), 92 fichiers SQL,
001 à 089 (variantes historiques comprises). Le manifeste
`migrations/manifest.txt` énumère tous les fichiers attendus.
Les numéros historiques ne sont pas renumérotés et les SQL appliqués ne sont
pas modifiés. Les PR de remboursements restent empilées et non fusionnées.

## Runner unique

- `tests/loadtest/scripts/migrate.sh` est utilisé par Docker Compose,
  Docker Compose test, la CI et Kubernetes (Job et initContainer).
- La CI vérifie l'installation fraîche complète et une seconde exécution.
  Le serveur Go de test vérifie l'historique et les empreintes en lecture
  seule ; il n'exécute plus de migration.
- Ordre lexicographique strict du manifeste complet ; les fichiers absents
  ou supplémentaires sont bloquants. Ne pas filtrer à partir d'un numéro.
- Un seul verrou de session PostgreSQL (987654321) pour empêcher les
  déploiements concurrents. Aucun identifiant alternatif autorisé.
- SHA-256 des octets originaux de chaque fichier ; une migration et la
  ligne correspondante dans `public.schema_migrations` sont enregistrées
  dans la même transaction.
- Les 26 enveloppes historiques autonomes `BEGIN;` / `COMMIT;` sont retirées
  uniquement dans une copie temporaire d'exécution. Les fichiers Git
  restent identiques. Écrire les futurs SQL sans contrôle transactionnel
  explicite ni méta-commandes psql. Les commandes incompatibles avec une
  transaction (p. ex. CREATE INDEX CONCURRENTLY) nécessiteront un design
  spécifique avant adoption.
- `ON_ERROR_STOP` met fin à la session à la première erreur ; le fichier
  échoué et sa ligne d'historique sont annulés ensemble. Les migrations
  antérieures déjà commit sont conservées.
- Un schéma existant non suivi, une version inconnue, un trou, un checksum
  absent ou différent provoquent un refus. Aucune reconstruction implicite.

## Installation neuve (Docker Compose)

```sh
docker compose up -d
docker compose logs migrate
```

L'API Compose dépend de la réussite du service one-shot `migrate`.
Pour relancer uniquement le runner sur la base configurée :

```sh
docker compose run --rm migrate
```

Les versions déjà vérifiées sont réellement ignorées. Pour le stack test :

```sh
docker compose -f docker-compose.test.yml up -d
docker compose -f docker-compose.test.yml logs migrate-test
```

Ne jamais supprimer un volume de production pour résoudre une erreur.

## Kubernetes

Avant le Job ou le Deployment, construire le ConfigMap à partir de
**la même version Git que l'image** et du dossier complet, manifeste inclus.
Exemple pour un environnement approuvé (ne pas exécuter sans backup et
validation de l'historique) :

```sh
kubectl create configmap goshop-migrations -n goshop \
  --from-file=migrations/ \
  --from-file=migrate.sh=tests/loadtest/scripts/migrate.sh \
  --dry-run=client -o yaml | kubectl apply -f -
```

Le Job et l'initContainer utilisent l'image client PostgreSQL et le même
script sous le même verrou, pas `001_init.sql` seul ni le faux argument
`--migrate` du binaire API. Créer le ConfigMap avant les workloads.
Ne pas modifier le ConfigMap d'une release en cours ; coordonner les
rollouts avec l'image correspondante. Un démarrage manuel du binaire hors
des chemins orchestrés n'applique aucune migration.

## Bases existantes : transition de l'ancien runner

**ATTENTION :** l'ancien script pouvait rejouer les fichiers même quand il
affichait SKIP. La migration 056 créait alors de nouveaux comptes de trésorerie
et de fonds de garantie (UUID aléatoires), même si des comptes existaient.
Le nouveau runner refuse les doublons ou l'absence de compte après 056 ;
il ne sélectionne, fusionne ni supprime automatiquement aucun compte.
Le solde initial historique d'un fonds n'est pas une preuve de trésorerie
externe.

1. Faire et vérifier un backup restaurable, puis arrêter les écritures de
   l'application pendant le contrôle.
2. Identifier la release effectivement déployée, les fichiers SQL originaux
   et la liste `schema_migrations.version`. Exécuter
   `scripts/audit_migration_state.sql` sur la copie de contrôle.
3. Contrôler le schéma et les contraintes ainsi que toutes les écritures,
   notamment les comptes plateforme, wallet, escrow, commandes, paiements,
   litiges et remboursements. Réconcilier toute anomalie manuellement avec
   des preuves comptables ; ne pas déduire le solde à partir du nombre de
   comptes. Les fonds de garantie ne peuvent pas financer automatiquement
   le remboursement d'un marchand fautif.
4. Les historiques hérités ne contiennent pas SHA-256. Le runner les
   bloque par défaut. Après validation documentée de **chaque** version
   réellement appliquée, l'opérateur habilité peut préparer une adoption
   contrôlée : ajouter la colonne nullable
   `checksum_sha256 text` si nécessaire, et attester individuellement
   l'empreinte des octets de la version vérifiée. Ne jamais remplir en masse
   à partir des fichiers du HEAD ni fabriquer les lignes absentes. Une
   base non suivie ou un historique partiel exige une procédure de
   récupération spécifique, pas une relance forcée.
5. Rejouer d'abord le runner sur la copie restaurée et contrôler les
   invariants, puis planifier le déploiement réel après revue humaine.

Cette PR n'a pas interrogé les données d'une base de production et
n'entreprend aucune adoption de l'historique existant.

## Ajouter une migration

- Ajouter le prochain fichier (090 après 089 dans cette branche) ET sa
  ligne dans `migrations/manifest.txt`, dans l'ordre lexicographique.
- Ne pas changer les bytes des fichiers déjà appliqués (y compris les fins
  de ligne). Utiliser une migration corrective additive.
- Tester la chaîne complète sur base vide, le second passage sans effet,
  une montée de version depuis un dump représentatif et le rollback du
  fichier en échec. Les tests CI contrôlent les scénarios synthétiques
  et la chaîne complète ; ils ne remplacent pas la restauration de
  véritables données historiques.

## Rollback

Pas de down automatisé. Si une migration appliquée est incorrecte, créer
une migration corrective revue ou restaurer la sauvegarde coordonnée avec
l'application. Ne pas effacer une ligne de suivi pour forcer une réexécution.

Voir [l'inventaire et les risques constatés](audit/migration-integrity-2026-12-18.md).
