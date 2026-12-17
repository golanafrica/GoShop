package repository

import (
	"context"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

//go:generate mockgen -destination=../../mocks/repository/mock_withdrawal_repository.go -package=repository . WithdrawalRepository

// WithdrawalRepository definit le contrat pour la persistance des retraits
type WithdrawalRepository interface {
	Create(ctx context.Context, withdrawal *entity.Withdrawal) error
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error)
	FindByIDForUpdate(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) // 🆕 PR-1 FIX
	FindByShopID(ctx context.Context, shopID uuid.UUID, limit, offset int) ([]*entity.Withdrawal, error)
	FindByProviderRef(ctx context.Context, providerRef string) (*entity.Withdrawal, error)
	Update(ctx context.Context, withdrawal *entity.Withdrawal) error
	CountByShopID(ctx context.Context, shopID uuid.UUID) (int, error)

	// FindCompensationPending retourne les retraits a retenter (FIFO).
	// maxAttempts > 0 exclut les rows deja au plafond ; 0 = pas de filtre attempts.
	FindCompensationPending(ctx context.Context, limit int, maxAttempts int) ([]*entity.Withdrawal, error)

	FindStuckPendingWithdrawals(ctx context.Context, limit, minAgeMinutes int) ([]*entity.Withdrawal, error)

	// TransitionToReconciliationRequired passe atomiquement pending|processing → reconciliation_required.
	// Retourne true si 1 ligne a été mise à jour (transition réussie).
	// Retourne false si le statut a déjà changé (webhook concurrent, autre job, etc.).
	TransitionToReconciliationRequired(ctx context.Context, id uuid.UUID, reason string) (bool, error)

	// MarkFailedIfCompensationPending met à jour le statut en 'failed' uniquement s'il est
	// actuellement 'compensation_pending'. Retourne true si la mise à jour a réussi,
	// false si le statut avait déjà changé (ex: webhook success entre-temps).
	MarkFailedIfCompensationPending(ctx context.Context, id uuid.UUID, errorMsg string) (bool, error)

	// RecordCompensationAttemptIfPending incrémente le compteur de compensation
	// uniquement si le retrait est encore en compensation_pending.
	// Retourne (true, nil) si la mise à jour a eu lieu, (false, nil) si le statut a changé.
	RecordCompensationAttemptIfPending(ctx context.Context, withdrawalID uuid.UUID, reason string) (bool, error)

	// FindByProviderRefForUpdate verrouille le retrait par provider_ref (FOR UPDATE).
	// À utiliser uniquement à l'intérieur d'une transaction pour éviter les races conditions entre webhooks.
	FindByProviderRefForUpdate(ctx context.Context, providerRef string) (*entity.Withdrawal, error)

	// WithTX retourne le repository attache a une transaction
	WithTX(tx Tx) WithdrawalRepository
}
