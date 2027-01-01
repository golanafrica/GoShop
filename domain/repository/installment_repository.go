package repository

import (
	"context"
	"errors"
	"time"

	"Goshop/domain/entity"
	"github.com/google/uuid"
)

// ============================================================
// INSTALLMENT PLAN REPOSITORY
// ============================================================

// InstallmentPlanRepository définit les opérations de persistance pour les plans de paiement en tranches.
type InstallmentPlanRepository interface {
	// Create sauvegarde un nouveau plan de paiement en tranches.
	Create(ctx context.Context, plan *entity.InstallmentPlan) error

	// Update met à jour un plan existant (ex: désactivation).
	Update(ctx context.Context, plan *entity.InstallmentPlan) error

	// GetByProductID récupère le plan de paiement pour un produit spécifique.
	// Retourne nil, nil si aucun plan n'existe pour ce produit.
	GetByProductID(ctx context.Context, productID string) (*entity.InstallmentPlan, error)

	// ListByShopID récupère tous les plans configurés par une boutique.
	ListByShopID(ctx context.Context, shopID string) ([]*entity.InstallmentPlan, error)

	// Delete supprime définitivement un plan (généralement utilisé si le produit est supprimé).
	Delete(ctx context.Context, id string) error
}

// ============================================================
// ORDER INSTALLMENT REPOSITORY
// ============================================================

// OrderInstallmentRepository définit les opérations de persistance pour les tranches d'une commande.
type OrderInstallmentRepository interface {
	// CreateBatch crée plusieurs tranches en une seule transaction (lors de la création de la commande).
	CreateBatch(ctx context.Context, installments []*entity.OrderInstallment) error

	// GetByOrderID récupère toutes les tranches d'une commande, triées par numéro de tranche.
	GetByOrderID(ctx context.Context, orderID string) ([]*entity.OrderInstallment, error)

	// MarkAsPaid met à jour le statut d'une tranche spécifique vers 'paid' et enregistre la référence de paiement.
	MarkAsPaid(ctx context.Context, id string, paymentRef string) error

	// GetOverdueInstallments récupère toutes les tranches en retard (status = 'pending' et due_date < now).
	// Utilisé par le scheduler pour envoyer des notifications de relance.
	GetOverdueInstallments(ctx context.Context) ([]*entity.OrderInstallment, error)

	// MarkAsOverdue met à jour le statut d'une tranche vers 'overdue'.
	MarkAsOverdue(ctx context.Context, id string) error
}
// ============================================================
// INSTALLMENT ESCROW RESERVATION REPOSITORY
// ============================================================

var (
	// ErrInstallmentEscrowAlreadyReleased est retourné lorsqu'une réservation d'escrow a déjà été libérée.
	ErrInstallmentEscrowAlreadyReleased = errors.New("installment escrow reservation already released")
	// ErrInstallmentEscrowInsufficientHeld est retourné lorsque le montant détenu est insuffisant ou que le shop_id ne correspond pas.
	ErrInstallmentEscrowInsufficientHeld = errors.New("installment escrow insufficient held amount")
	ErrInstallmentEscrowNotFound = errors.New("installment escrow reservation not found for this order")
)

// InstallmentEscrowReservationRepository définit les opérations de persistance pour les réservations d'escrow liées aux paiements en tranches.
type InstallmentEscrowReservationRepository interface {
	RecordHold(ctx context.Context, orderID, shopID uuid.UUID, amountCents int64) error
	ClaimRelease(ctx context.Context, orderID, shopID uuid.UUID, amountCents int64) error
}
// ============================================================
// INSTALLMENT PAYMENT ALLOCATION REPOSITORY
// ============================================================

var (
	ErrInstallmentPaymentConflict      = errors.New("installment payment conflict: reference or amount mismatch")
	ErrInstallmentPaymentProofRequired = errors.New("verified payment proof is required to credit installment")
)

type InstallmentPaymentAllocation struct {
	InstallmentID uuid.UUID
	OrderID       uuid.UUID
	ShopID        uuid.UUID
	PaymentID     uuid.UUID
	Provider      string
	ProviderRef   string
	AmountCents   int64
	Currency      string
}

type InstallmentPaymentAllocationRepository interface {
	RecordAllocation(ctx context.Context, alloc InstallmentPaymentAllocation) error
}
var (
	ErrInstallmentReleaseBlockedByDispute = errors.New("escrow release blocked: active dispute exists for order")
	ErrInstallmentReleaseBlockedByRefund  = errors.New("escrow release blocked: active or completed refund exists for order")
)

type InstallmentRefundGuard interface {
	HasBlockingRefundForOrder(ctx context.Context, orderID uuid.UUID) (bool, error)
}

// InstallmentPaymentAllocationReader définit une interface optionnelle pour lire l'allocation de paiement d'une tranche.
type InstallmentPaymentAllocationReader interface {
	GetByInstallmentID(ctx context.Context, installmentID uuid.UUID) (*InstallmentPaymentAllocation, error)
}
// InstallmentPaymentReconciliationReader définit une interface optionnelle pour lister les paiements réussis non alloués.
type InstallmentPaymentReconciliationReader interface {
	FindUnallocatedSucceededPayments(ctx context.Context, limit int) ([]*entity.Payment, error)
}

// InstallmentPaymentReconciliationPaginatedReader étend la réconciliation avec une pagination par curseur (created_at, id).
type InstallmentPaymentReconciliationPaginatedReader interface {
	FindUnallocatedSucceededPaymentsAfter(ctx context.Context, afterCreatedAt time.Time, afterID string, limit int) ([]*entity.Payment, error)
}

// InstallmentEscrowReservationReader définit une interface optionnelle pour vérifier l'existence d'une réservation d'escrow échelonné.
type InstallmentEscrowReservationReader interface {
	HasReservationForOrder(ctx context.Context, orderID uuid.UUID) (bool, error)
}
