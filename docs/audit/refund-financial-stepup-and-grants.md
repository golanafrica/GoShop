# PR191 — Sécurité renforcée de la revue documentaire des remboursements

Migration additive 097. Aucun changement au ledger, à l'escrow, aux commissions, aux remboursements réels ou au prestataire. Les décisions documentaires restent sandbox et ne constituent pas une preuve authentifiée par le prestataire.

## Protocole

- POST /api/admin/refund-review-step-up/{shop_id}, JWT existant, X-2FA-Token (six chiffres), corps {"purpose":"review"} ou {"purpose":"manage_grants"}.
- Authentification strictement requise : utilisateur admin actif, session bearer exacte, habilitation explicite, TOTP activé, secret chiffré existant. Aucun code de récupération, cookie ou bypass.
- Le verrou PostgreSQL et l'horloge de la base protègent le compteur TOTP courant / précédent contre les doubles usages. Cinq codes invalides déclenchent un verrou de 15 minutes, durable et partagé par toutes les sessions financières. Échec DB = pas de preuve.
- La réponse contient un token opaque aléatoire de 256 bits et son expiration deux minutes après émission. Ne jamais journaliser le code ou le token, ni le conserver dans un stockage persistant côté client.
- Présenter ce token dans X-Financial-Step-Up et le même bearer pour toutes les routes documentaires. La preuve est liée à la boutique, au but, à la session, au facteur 2FA, à la révision du droit et au dernier compteur accepté. Toute révocation, désactivation du facteur, modification du secret, changement de droit ou nouveau step-up l'invalide.
- Les événements documentaires référencent l'identifiant de la preuve, jamais son token en clair. Les preuves et changements sont immuables. Les événements historiques sont conservés ; aucune validation rétroactive 2FA.

## Administration

Un super_admin actif avec une habilitation explicite grant_manager et une preuve manage_grants peut consulter et attribuer/révoquer collector ou reviewer, dans sa boutique uniquement. Il ne peut ni s'auto-attribuer des droits, ni créer/modifier un autre grant_manager, ni collecter ou valider. Le gestionnaire initial doit être provisionné hors API par un opérateur DB autorisé ; aucune attribution automatique.

GET /api/admin/refund-review-grants/{shop_id}/{user_id} retourne la révision (0 si inexistante).
PUT sur la même route attend {"capability":"reviewer","enabled":true,"expected_revision":0}. Sur révocation, conserver la capacité et fournir la révision actuelle. Les conflits sont rejetés, les droits ne sont jamais supprimés. L'historique distingue migration, modification directe par opérateur DB et gestionnaire attesté. Un accès DB privilégié reste hors du périmètre d'authentification HTTP.

## Limites et déploiement

Déployer migration 097 et nouvelle API ensemble : l'ancien binaire ne peut plus autoriser les routes documentaires. Le compteur strict est spécifique à ces routes ; la 2FA historique générale reste séparée et doit être harmonisée dans un chantier ultérieur. Il ne s'agit pas d'une attestation des pièces YengaPay. Aucune autorisation de dispatch, retry, règlement, release ou crédit de commission n'est créée. Ne pas lancer de paiement réel.

Les clients doivent utiliser HTTPS, respecter la durée de vie courte et gérer les réponses 403/409 sans rejouer automatiquement une décision. Une preuve peut expirer avant la fin d'une revue ; une nouvelle authentification sera alors nécessaire. Les références et décisions précédentes demeurent dans l'audit.
