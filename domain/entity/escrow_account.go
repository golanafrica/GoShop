package entity

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ============================================================
// ENUMS ESCROW ACCOUNT
// ============================================================

type EscrowAccountStatus string

const (
	EscrowAccountFundsHeld      EscrowAccountStatus = "funds_held"
	EscrowAccountPartialRelease EscrowAccountStatus = "partial_release"
	EscrowAccountFullyReleased  EscrowAccountStatus = "released"
	EscrowAccountRefunded       EscrowAccountStatus = "refunded"
	EscrowAccountDisputed       EscrowAccountStatus = "disputed"
)

func (s EscrowAccountStatus) IsValid() bool {
	switch s {
	case EscrowAccountFundsHeld, EscrowAccountPartialRelease,
		EscrowAccountFullyReleased, EscrowAccountRefunded,
		EscrowAccountDisputed:
		return true
	}
	return false
}

func (s EscrowAccountStatus) IsTerminal() bool {
	return s == EscrowAccountFullyReleased || s == EscrowAccountRefunded
}

type EscrowSourceType string

const (
	EscrowSourceOrder          EscrowSourceType = "order"
	EscrowSourceCreditContract EscrowSourceType = "credit_contract"
	EscrowSourceTontineGroup   EscrowSourceType = "tontine_group"
)

func (t EscrowSourceType) IsValid() bool {
	switch t {
	case EscrowSourceOrder, EscrowSourceCreditContract, EscrowSourceTontineGroup:
		return true
	}
	return false
}

// ============================================================
// ESCROW ACCOUNT
// ============================================================

type EscrowAccount struct {
	// 🆕 ID typé uuid.UUID au lieu de string
	ID uuid.UUID `json:"id" db:"id"`

	// 🆕 ShopID typé uuid.UUID (référence au marchand propriétaire de l'escrow)
	ShopID uuid.UUID `json:"shop_id" db:"shop_id"`

	// Référence polymorphique (une seule doit être non-nulle)
	OrderID          *uuid.UUID `json:"order_id,omitempty" db:"order_id"`
	CreditContractID *uuid.UUID `json:"credit_contract_id,omitempty" db:"credit_contract_id"`
	TontineGroupID   *uuid.UUID `json:"tontine_group_id,omitempty" db:"tontine_group_id"`

	SourceType EscrowSourceType `json:"source_type" db:"source_type"`

	TotalAmountCents    int64 `json:"total_amount_cents" db:"total_amount_cents"`
	ReleasedAmountCents int64 `json:"released_amount_cents" db:"released_amount_cents"`
	CommissionCents     int64 `json:"commission_cents" db:"commission_cents"`

	Status EscrowAccountStatus `json:"status" db:"status"`

	FundsHeldAt     time.Time  `json:"funds_held_at" db:"funds_held_at"`
	FundsReleasedAt *time.Time `json:"funds_released_at,omitempty" db:"funds_released_at"`

	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
}

// ============================================================
// CONSTRUCTEURS
// ============================================================

// 🆕 NewEscrowAccountForOrder prend maintenant des uuid.UUID
func NewEscrowAccountForOrder(shopID, orderID uuid.UUID, totalAmountCents int64, commissionBps int) (*EscrowAccount, error) {
	if shopID == uuid.Nil {
		return nil, errors.New("shop_id is required")
	}
	if orderID == uuid.Nil {
		return nil, errors.New("order_id is required")
	}
	if totalAmountCents <= 0 {
		return nil, errors.New("total_amount_cents must be positive")
	}

	commissionCents := CalculateCommission(totalAmountCents, commissionBps)
	now := time.Now().UTC()

	return &EscrowAccount{
		ShopID:           shopID,
		OrderID:          &orderID,
		SourceType:       EscrowSourceOrder,
		TotalAmountCents: totalAmountCents,
		CommissionCents:  commissionCents,
		Status:           EscrowAccountFundsHeld,
		FundsHeldAt:      now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}, nil
}

// 🆕 NewEscrowAccountForCreditContract prend maintenant des uuid.UUID
func NewEscrowAccountForCreditContract(shopID, contractID uuid.UUID, totalAmountCents int64, commissionBps int) (*EscrowAccount, error) {
	if shopID == uuid.Nil {
		return nil, errors.New("shop_id is required")
	}
	if contractID == uuid.Nil {
		return nil, errors.New("credit_contract_id is required")
	}
	if totalAmountCents <= 0 {
		return nil, errors.New("total_amount_cents must be positive")
	}

	commissionCents := CalculateCommission(totalAmountCents, commissionBps)
	now := time.Now().UTC()

	return &EscrowAccount{
		ShopID:           shopID,
		CreditContractID: &contractID,
		SourceType:       EscrowSourceCreditContract,
		TotalAmountCents: totalAmountCents,
		CommissionCents:  commissionCents,
		Status:           EscrowAccountFundsHeld,
		FundsHeldAt:      now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}, nil
}

// 🆕 NewEscrowAccountForTontineGroup prend maintenant des uuid.UUID
func NewEscrowAccountForTontineGroup(shopID, groupID uuid.UUID, totalAmountCents int64, commissionBps int) (*EscrowAccount, error) {
	if shopID == uuid.Nil {
		return nil, errors.New("shop_id is required")
	}
	if groupID == uuid.Nil {
		return nil, errors.New("tontine_group_id is required")
	}
	if totalAmountCents <= 0 {
		return nil, errors.New("total_amount_cents must be positive")
	}

	commissionCents := CalculateCommission(totalAmountCents, commissionBps)
	now := time.Now().UTC()

	return &EscrowAccount{
		ShopID:           shopID,
		TontineGroupID:   &groupID,
		SourceType:       EscrowSourceTontineGroup,
		TotalAmountCents: totalAmountCents,
		CommissionCents:  commissionCents,
		Status:           EscrowAccountFundsHeld,
		FundsHeldAt:      now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}, nil
}

// ============================================================
// MÉTHODES DE TRANSITION
// ============================================================

func (a *EscrowAccount) ReleaseFunds() error {
	if a.Status == EscrowAccountDisputed {
		return fmt.Errorf("%w: cannot release funds while escrow account is disputed", ErrInvalidStatus)
	}
	if a.Status != EscrowAccountFundsHeld && a.Status != EscrowAccountPartialRelease {
		return fmt.Errorf("%w: cannot release funds from status %s", ErrInvalidStatus, a.Status)
	}

	now := time.Now().UTC()
	a.Status = EscrowAccountFullyReleased
	a.ReleasedAmountCents = a.TotalAmountCents - a.CommissionCents
	a.FundsReleasedAt = &now
	a.UpdatedAt = now
	return nil
}

func (a *EscrowAccount) PartialRelease(amountCents int64) error {
	if a.Status != EscrowAccountFundsHeld && a.Status != EscrowAccountPartialRelease {
		return fmt.Errorf("cannot partial release with status: %s", a.Status)
	}
	if amountCents <= 0 {
		return errors.New("amount must be positive")
	}

	maxReleaseable := a.TotalAmountCents - a.ReleasedAmountCents - a.CommissionCents
	if amountCents > maxReleaseable {
		return fmt.Errorf("amount exceeds available funds: %d > %d", amountCents, maxReleaseable)
	}

	now := time.Now().UTC()
	a.ReleasedAmountCents += amountCents
	a.Status = EscrowAccountPartialRelease
	a.UpdatedAt = now

	if a.ReleasedAmountCents >= (a.TotalAmountCents - a.CommissionCents) {
		a.Status = EscrowAccountFullyReleased
		a.FundsReleasedAt = &now
	}

	return nil
}

func (a *EscrowAccount) Refund() error {
	if a.Status.IsTerminal() {
		return fmt.Errorf("cannot refund with terminal status: %s", a.Status)
	}

	now := time.Now().UTC()
	a.Status = EscrowAccountRefunded
	a.ReleasedAmountCents = 0
	a.CommissionCents = 0
	a.FundsReleasedAt = &now
	a.UpdatedAt = now
	return nil
}

func (a *EscrowAccount) Dispute() error {
	if a.Status.IsTerminal() {
		return fmt.Errorf("cannot dispute with terminal status: %s", a.Status)
	}

	a.Status = EscrowAccountDisputed
	a.UpdatedAt = time.Now().UTC()
	return nil
}

func (a *EscrowAccount) ResolveDispute(releaseToMerchant bool) error {
	if a.Status != EscrowAccountDisputed {
		return fmt.Errorf("cannot resolve dispute with status: %s", a.Status)
	}

	if releaseToMerchant {
		return a.ReleaseFunds()
	}
	return a.Refund()
}

// ============================================================
// MÉTHODES DE REQUÊTE
// ============================================================

func (a *EscrowAccount) IsFundsHeld() bool     { return a.Status == EscrowAccountFundsHeld }
func (a *EscrowAccount) IsFullyReleased() bool { return a.Status == EscrowAccountFullyReleased }
func (a *EscrowAccount) IsRefunded() bool      { return a.Status == EscrowAccountRefunded }
func (a *EscrowAccount) IsDisputed() bool      { return a.Status == EscrowAccountDisputed }

// 🆕 GetReferenceID retourne maintenant uuid.UUID (avec uuid.Nil si aucune)
func (a *EscrowAccount) GetReferenceID() uuid.UUID {
	if a.OrderID != nil {
		return *a.OrderID
	}
	if a.CreditContractID != nil {
		return *a.CreditContractID
	}
	if a.TontineGroupID != nil {
		return *a.TontineGroupID
	}
	return uuid.Nil
}

func (a *EscrowAccount) GetMerchantAmount() int64 {
	return a.TotalAmountCents - a.CommissionCents
}

func (a *EscrowAccount) CanReleaseToMerchant() bool {
	return a.Status == EscrowAccountFullyReleased || a.Status == EscrowAccountPartialRelease
}

func (a *EscrowAccount) IsBlockedFromRelease() bool {
	return a.Status == EscrowAccountFundsHeld || a.Status == EscrowAccountDisputed
}

func (a *EscrowAccount) GetReleasedPercentage() float64 {
	if a.TotalAmountCents == 0 {
		return 0
	}
	merchantAmount := a.GetMerchantAmount()
	if merchantAmount == 0 {
		return 0
	}
	return float64(a.ReleasedAmountCents) / float64(merchantAmount) * 100
}

// ============================================================
// VALIDATION
// ============================================================

func (a *EscrowAccount) Validate() error {
	// 🆕 Validation du ShopID
	if a.ShopID == uuid.Nil {
		return errors.New("shop_id is required")
	}

	refCount := 0
	if a.OrderID != nil {
		refCount++
	}
	if a.CreditContractID != nil {
		refCount++
	}
	if a.TontineGroupID != nil {
		refCount++
	}

	if refCount != 1 {
		return fmt.Errorf("exactly one reference must be set, got %d", refCount)
	}

	switch a.SourceType {
	case EscrowSourceOrder:
		if a.OrderID == nil {
			return errors.New("order_id must be set for order source type")
		}
	case EscrowSourceCreditContract:
		if a.CreditContractID == nil {
			return errors.New("credit_contract_id must be set for credit_contract source type")
		}
	case EscrowSourceTontineGroup:
		if a.TontineGroupID == nil {
			return errors.New("tontine_group_id must be set for tontine_group source type")
		}
	default:
		return fmt.Errorf("invalid source type: %s", a.SourceType)
	}

	if a.TotalAmountCents <= 0 {
		return errors.New("total_amount_cents must be positive")
	}
	if a.CommissionCents < 0 {
		return errors.New("commission_cents cannot be negative")
	}
	if a.ReleasedAmountCents < 0 {
		return errors.New("released_amount_cents cannot be negative")
	}
	if a.ReleasedAmountCents > a.TotalAmountCents {
		return errors.New("released_amount_cents cannot exceed total_amount_cents")
	}

	if !a.Status.IsValid() {
		return fmt.Errorf("invalid status: %s", a.Status)
	}

	return nil
}
