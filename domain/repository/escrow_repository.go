package repository

//go:generate mockgen -destination=../../mocks/repository/mock_escrow_account_repository.go -package=repository . EscrowAccountRepository
//go:generate mockgen -destination=../../mocks/repository/mock_delivery_proof_repository.go -package=repository . DeliveryProofRepository

import (
	"context"
	"errors"

	"Goshop/domain/entity"
)

var ErrEscrowNotFound = errors.New("escrow account not found")

// ============================================================
// ESCROW ACCOUNT REPOSITORY
// ============================================================

// EscrowAccountRepository définit les opérations sur les comptes séquestres
type EscrowAccountRepository interface {
	// Create crée un nouveau compte séquestre
	Create(ctx context.Context, account *entity.EscrowAccount) error

	// FindByID trouve un compte séquestre par ID
	FindByID(ctx context.Context, id string) (*entity.EscrowAccount, error)

	// 🆕 P0-04 FIX : FindByIDForUpdate trouve un compte avec un verrou pessimiste (FOR UPDATE)
	FindByIDForUpdate(ctx context.Context, id string) (*entity.EscrowAccount, error)

	// FindByOrderID trouve un compte séquestre par commande
	FindByOrderID(ctx context.Context, orderID string) (*entity.EscrowAccount, error)

	// FindByCreditContractID trouve un compte séquestre par contrat de crédit
	FindByCreditContractID(ctx context.Context, contractID string) (*entity.EscrowAccount, error)

	// FindByTontineGroupID trouve un compte séquestre par groupe tontine
	FindByTontineGroupID(ctx context.Context, groupID string) (*entity.EscrowAccount, error)

	// FindByReferenceID trouve un compte séquestre par référence (polymorphique)
	FindByReferenceID(ctx context.Context, sourceType entity.EscrowSourceType, referenceID string) (*entity.EscrowAccount, error)

	// FindByStatus retourne les comptes séquestres par statut
	FindByStatus(ctx context.Context, status entity.EscrowAccountStatus) ([]*entity.EscrowAccount, error)

	// FindHeldByShopID retourne les comptes séquestres bloqués d'une boutique
	FindHeldByShopID(ctx context.Context, shopID string) ([]*entity.EscrowAccount, error)

	// FindDisputedByShopID retourne les comptes séquestres en litige d'une boutique
	FindDisputedByShopID(ctx context.Context, shopID string) ([]*entity.EscrowAccount, error)

	// SumHeldAmountByShopID somme des montants bloqués par boutique
	SumHeldAmountByShopID(ctx context.Context, shopID string) (int64, error)

	// SumTotalHeldAmount somme totale des montants bloqués (toutes boutiques)
	SumTotalHeldAmount(ctx context.Context) (int64, error)

	// Update met à jour un compte séquestre
	Update(ctx context.Context, account *entity.EscrowAccount) error

	// UpdateStatus met à jour uniquement le statut
	UpdateStatus(ctx context.Context, id string, status entity.EscrowAccountStatus) error

	// ClaimRelease tente de passer l'escrow de fromStatus vers "released" de façon atomique.
	// Retourne (true, nil) si cette instance a gagné le claim (1 row updated).
	// Retourne (false, nil) si une autre instance a déjà libéré / mauvais statut.
	ClaimRelease(ctx context.Context, escrowID string, fromStatus entity.EscrowAccountStatus, releasedAmountCents int64) (bool, error)

	// WithTX retourne le repository attaché à une transaction
	WithTX(tx Tx) EscrowAccountRepository
}

// ============================================================
// DELIVERY PROOF REPOSITORY
// ============================================================

// DeliveryProofRepository définit les opérations sur les preuves de livraison
type DeliveryProofRepository interface {
	Create(ctx context.Context, proof *entity.DeliveryProof) error
	FindByID(ctx context.Context, id string) (*entity.DeliveryProof, error)
	FindByOrderID(ctx context.Context, orderID string) (*entity.DeliveryProof, error)
	FindByCreditContractID(ctx context.Context, contractID string) (*entity.DeliveryProof, error)
	FindByTontineVoucherID(ctx context.Context, voucherID string) (*entity.DeliveryProof, error)
	FindByReferenceID(ctx context.Context, referenceType string, referenceID string) (*entity.DeliveryProof, error)
	FindByStatus(ctx context.Context, status entity.EscrowStatus) ([]*entity.DeliveryProof, error)
	FindPendingShipmentByShopID(ctx context.Context, shopID string) ([]*entity.DeliveryProof, error)
	FindShippedByShopID(ctx context.Context, shopID string) ([]*entity.DeliveryProof, error)
	FindDeliveredByShopID(ctx context.Context, shopID string) ([]*entity.DeliveryProof, error)
	FindDisputedByShopID(ctx context.Context, shopID string) ([]*entity.DeliveryProof, error)
	FindAutoReleaseEligible(ctx context.Context) ([]*entity.DeliveryProof, error)
	ForceDeliveryDate(ctx context.Context, orderID string, daysAgo int) error
	FindDisputeDeadlineExpired(ctx context.Context) ([]*entity.DeliveryProof, error)
	CountByStatusByShopID(ctx context.Context, shopID string, status entity.EscrowStatus) (int, error)
	Update(ctx context.Context, proof *entity.DeliveryProof) error
	FindAutoReleaseEligibleForUpdate(ctx context.Context) ([]*entity.DeliveryProof, error)
	UpdateEscrowStatus(ctx context.Context, id string, status entity.EscrowStatus) error
	BeginTx(ctx context.Context) (Tx, error)
	WithTX(tx Tx) DeliveryProofRepository
}

// ============================================================
// DELIVERY PROOF EVENT REPOSITORY
// ============================================================

type DeliveryProofEventRepository interface {
	Create(ctx context.Context, event *entity.DeliveryProofEvent) error
	FindByProofID(ctx context.Context, proofID string) ([]*entity.DeliveryProofEvent, error)
	FindByProofIDAndType(ctx context.Context, proofID string, eventType entity.ProofEventType) ([]*entity.DeliveryProofEvent, error)
	FindByPerformedBy(ctx context.Context, userID string) ([]*entity.DeliveryProofEvent, error)
	FindRecentByProofID(ctx context.Context, proofID string, limit int) ([]*entity.DeliveryProofEvent, error)
	CountByProofID(ctx context.Context, proofID string) (int, error)
	WithTX(tx Tx) DeliveryProofEventRepository
}
