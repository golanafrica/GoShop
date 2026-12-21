# PR #197 — Reprise sûre et rapprochement

## Risques corrigés sur main après #196

1. Le job historique prenait un verrou advisory de session puis tentait de
   le libérer avec le contexte du job, potentiellement déjà annulé. Une
   connexion remise au pool pouvait conserver le verrou ; le redémarrage
   du job restait bloqué. Un verrou de transaction (même identifiant 99996)
   est désormais libéré par PostgreSQL au rollback, y compris après
   annulation. Le rollback explicite est vérifié ; le contexte annulé
   arrête la boucle.
2. Le job relisait des anciens refunds pending, puis utilisait la mutation
   générique de statut, qui accepte aussi reconciliation_required. Un
   candidat devenu récent, modifié ou déjà rapproché pouvait être réécrit.
   La nouvelle capacité interne effectue un compare-and-set sur l'identité
   boutique/paiement/refund, statut pending, montant, clé d'idempotence,
   updated_at, référence et erreur provider, et revalide le seuil d'âge.
   Toute mutation concurrente ou claim d'envoi existant empêche la mise
   à jour ; aucune écriture/relecture terminale forcée. Le diagnostic
   provider préexistant n'est pas écrasé. Un résultat false signifie
   candidat devenu inéligible, non un résultat provider.

Le lot reste borné à 50, avec seuil de 30 minutes et tri stable
(updated_at,id). Une mutation par refund est indépendante du verrou du
lot : si le processus s'arrête, les modifications déjà commitées restent
durables ; le prochain passage les ignore. Le pool normal (50 connexions)
permet la connexion de verrou dédiée et les commits par refund.

## Remboursements à claim incertain (088/089)

Le nouveau chemin n'est **pas** un scheduler de dispatch. Les claims
submission_uncertain et demandes requested restent exclus du job
historique. Un redémarrage du usecase charge les identités et preuves
durables. Le lecteur de résultat reste distinct de toute soumission :
erreur de transport, contexte annulé, preuve absente, invalide ou
contradictoire n'entraînent jamais d'annulation du hold/de la réserve,
recrédit automatique ou nouvel envoi. Un résultat observé après annulation
n'est pas enregistré. Un nouveau lecteur peut reprendre le même claim
sans le recréer, et les observations de fait restent idempotentes.

Les tests couvrent une connexion de pool maintenue ouverte à travers
l'annulation, une seconde instance qui saute un verrou actif puis reprend,
un snapshot actualisé/terminal/étranger, deux mises à jour concurrentes,
le replay sans réécriture, et l'interruption de lecture du résultat suivie
d'une reprise sur les trois cas escrow (held, disputed, released). Les
données financières et le garde d'incertitude restent intacts.

Aucune migration et aucune activation de PSP : les preuves pour un
règlement réel, la reconnaissance comptable réelle et les capacités des
prestataires restent à qualifier. La reprise d'une lecture de preuve ne
constitue ni un retry du payout, ni une autorisation de règlement.
