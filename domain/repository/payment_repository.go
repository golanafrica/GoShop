package repository

//go:generate mockgen -destination=../../mocks/repository/mock_payment_repository.go -package=repository . PaymentRepository

import (
	"context"
	"errors"
	"time"

	"Goshop/domain/entity"

	"github.com/google/uuid"
)

// ============================================================
// ERREURS SENTINELLES (Typées pour errors.Is)
// ============================================================

// ErrPaymentNotFound signale une absence confirmée de paiement.
var ErrPaymentNotFound = errors.New("payment not found")

// ErrPaymentConcurrentModification signale un conflit de version (verrouillage optimiste) lors de la mise à jour d'un paiement.
var ErrPaymentConcurrentModification = errors.New("payment was concurrently modified")

// ErrRefundRequestConflict indicates an open refund, a changed balance or an idempotency conflict.
var ErrRefundRequestConflict = errors.New("refund request conflicts with an existing or non-refundable payment")

// StuckWebhook représente un webhook non finalisé nécessitant un rejeu
type StuckWebhook struct {
	Provider        entity.PaymentProvider
	ExternalID      string
	EventType       string
	Payload         string
	Signature       string //  PR-3 FIX : Ajouté pour permettre la re-validation du webhook
	ProcessingError string
	ClaimedAt       *time.Time
	RetryCount      int
}

// PaymentRepository définit les opérations sur les paiements
type PaymentRepository interface {
	Create(ctx context.Context, payment *entity.Payment) error
	FindByID(ctx context.Context, id uuid.UUID) (*entity.Payment, error)
	FindByOrderID(ctx context.Context, orderID uuid.UUID) ([]*entity.Payment, error)

	// 🆕 PR-2 FIX : Sélection déterministe du dernier paiement pour une commande
	// 🆕 PR-4 FIX : Sélection par priorité métier (Success > Pending/Processing > Failed)
	// Empêche qu'un paiement échoué récent ne masque un paiement déjà réussi.
	FindBestPaymentForOrder(ctx context.Context, orderID uuid.UUID) (*entity.Payment, error)

	FindByProviderRef(ctx context.Context, provider entity.PaymentProvider, providerRef string) (*entity.Payment, error)
	FindByShop(ctx context.Context, shopID uuid.UUID, filters PaymentFilters) ([]*entity.Payment, error)
	Update(ctx context.Context, payment *entity.Payment) error
	FindCompletedWithoutCommission(ctx context.Context, limit int) ([]*entity.Payment, error)
	UpdateCommissionStatus(ctx context.Context, paymentID string, status string, commissionCents int64) error
	FindByProviderRefForUpdate(ctx context.Context, provider entity.PaymentProvider, providerRef string) (*entity.Payment, error)
	FindByOrderIDUnscoped(ctx context.Context, orderID uuid.UUID) ([]*entity.Payment, error)
	WithTX(tx Tx) PaymentRepository

	AddRefundAmount(ctx context.Context, paymentID uuid.UUID, refundAmountCents int64, newStatus entity.PaymentStatus) (bool, error)
	ReverseRefundAmount(ctx context.Context, paymentID uuid.UUID, refundAmountCents int64, newStatus entity.PaymentStatus) (bool, error)
	ReverseRefundAmountAndRecompute(ctx context.Context, paymentID uuid.UUID, refundAmountCents int64) (bool, error)
	FindStuckNonTerminalPayments(ctx context.Context, minAgeMinutes int, limit int) ([]*entity.Payment, error)

	// 🆕 C3 AUDIT : Gestion des paiements bloqués sans provider_ref
	FindStuckPaymentsMissingProviderRef(ctx context.Context, minAgeMinutes int, limit int) ([]*entity.Payment, error)

	// 🆕 B3 AUDIT : Gestion durable des demandes de remboursement
	CreatePaymentRefund(ctx context.Context, refund *entity.PaymentRefund) error
	UpdatePaymentRefundStatus(ctx context.Context, id, shopID, paymentID uuid.UUID, status entity.PaymentRefundStatus, providerErr string) error
	FindPaymentRefundByIdempotency(ctx context.Context, shopID uuid.UUID, key string) (*entity.PaymentRefund, error)
	// 🆕 PR-7 FIX : Retrouver les remboursements coincés pour réconciliation manuelle ou automatique
	FindStuckPendingRefunds(ctx context.Context, minAgeMinutes int, limit int) ([]*entity.PaymentRefund, error)

	// 🆕 PR-8 FIX : Webhooks coincés (claim expiré ou jamais finalisés)
	FindStuckWebhooks(ctx context.Context, minAgeMinutes int, limit int) ([]*StuckWebhook, error)

	// 🆕 PR-4 FIX : Incrémenter le compteur de tentative pour éviter les boucles infinies
	IncrementWebhookRetryCount(ctx context.Context, provider entity.PaymentProvider, externalID string) error

	// 🆕 PR-129 : Dead Letter Queue pour les webhooks
	MarkWebhookDeadLetter(ctx context.Context, provider entity.PaymentProvider, externalID string, lastError string) error
	RequeueDeadLetterWebhook(ctx context.Context, provider entity.PaymentProvider, externalID string) error

	GetWebhookRetryCount(ctx context.Context, provider entity.PaymentProvider, externalID string) (int, error)

	// 🆕 P0-05 FIX : Met à jour uniquement les métadonnées sans écraser les montants financiers
	UpdatePaymentMetadata(ctx context.Context, paymentID uuid.UUID, metadata map[string]interface{}) error
}

// PaymentFilters représente les filtres pour la recherche de paiements
type PaymentFilters struct {
	Status   *entity.PaymentStatus
	Provider *entity.PaymentProvider
	Limit    int
	Offset   int
}

// PaymentLockingReader définit une interface optionnelle pour verrouiller un paiement par son ID.
type PaymentLockingReader interface {
	FindByIDForUpdate(ctx context.Context, id uuid.UUID) (*entity.Payment, error)
}
