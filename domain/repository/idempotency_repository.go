package repository

//go:generate mockgen -destination=../../mocks/repository/mock_idempotency_repository.go -package=repository . IdempotencyRepository

import (
	"context"
	"errors"

	"Goshop/domain/entity"
)

// ============================================================
// IDEMPOTENCY REPOSITORY
// ============================================================

// ErrIdempotencyKeyExists indicates an atomic reservation conflict, not a storage failure.
var ErrIdempotencyKeyExists = errors.New("idempotency key already reserved")

// IdempotencyRepository définit le contrat pour la gestion des clés d'idempotence
type IdempotencyRepository interface {
	// FindByKey récupère une clé d'idempotence par sa clé unique
	// Retourne nil si non trouvée
	FindByKey(ctx context.Context, key string) (*entity.IdempotencyKey, error)

	// Create crée une nouvelle clé d'idempotence
	// Retourne ErrIdempotencyKeyExists si la clé est déjà réservée.
	Create(ctx context.Context, ik *entity.IdempotencyKey) error

	// UpdateResponse finalise uniquement une réservation encore pending.
	UpdateResponse(ctx context.Context, key string, status int, headers map[string]string, body map[string]interface{}) error

	// PurgeExpiredResponses efface les payloads expirés mais conserve les clés
	// comme tombstones, sans réautoriser une opération déjà exécutée.
	PurgeExpiredResponses(ctx context.Context) (int64, error)

	// CountActive compte les clés d'idempotence actives (non expirées)
	CountActive(ctx context.Context) (int, error)

	// CountByUser compte les clés par utilisateur (pour audit)
	CountByUser(ctx context.Context, userID string) (int, error)

	// FindByUser retourne les clés d'un utilisateur (pour audit/admin)
	FindByUser(ctx context.Context, userID string, limit, offset int) ([]*entity.IdempotencyKey, error)

	// WithTX retourne le repository attaché à une transaction
	WithTX(tx Tx) IdempotencyRepository
}
