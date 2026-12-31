package installment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/repository"
	"Goshop/infrastructure/postgres"
	"github.com/lib/pq"
	"github.com/google/uuid"
)

// InstallmentPaymentAllocationRepository implémente repository.InstallmentPaymentAllocationRepository avec PostgreSQL.
type InstallmentPaymentAllocationRepository struct {
	db *sql.DB
	tx repository.Tx
}

var _ repository.InstallmentPaymentAllocationRepository = (*InstallmentPaymentAllocationRepository)(nil)

// NewInstallmentPaymentAllocationRepository crée une nouvelle instance du repository.
func NewInstallmentPaymentAllocationRepository(db *sql.DB) *InstallmentPaymentAllocationRepository {
	return &InstallmentPaymentAllocationRepository{db: db}
}

// WithTX retourne une copie du repository liée à la transaction fournie.
func (r *InstallmentPaymentAllocationRepository) WithTX(tx repository.Tx) repository.InstallmentPaymentAllocationRepository {
	return &InstallmentPaymentAllocationRepository{db: r.db, tx: tx}
}

func (r *InstallmentPaymentAllocationRepository) execContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if r.tx != nil {
		return r.tx.ExecContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.ExecContext(ctx, query, args...)
	}
	return r.db.ExecContext(ctx, query, args...)
}

// RecordAllocation enregistre l'allocation de preuve de paiement vérifiée pour une tranche.
func (r *InstallmentPaymentAllocationRepository) RecordAllocation(ctx context.Context, alloc repository.InstallmentPaymentAllocation) error {
	if alloc.AmountCents <= 0 {
		return fmt.Errorf("record installment payment allocation: amount must be positive, got %d", alloc.AmountCents)
	}
	currency := alloc.Currency
	if currency == "" {
		currency = "XOF"
	}
	const query = `
		INSERT INTO installment_payment_allocations (
			installment_id, order_id, shop_id, payment_id, provider, provider_ref, amount_cents, currency, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
	`
	_, err := r.execContext(ctx, query,
		alloc.InstallmentID,
		alloc.OrderID,
		alloc.ShopID,
		alloc.PaymentID,
		alloc.Provider,
		alloc.ProviderRef,
		alloc.AmountCents,
		currency,
	)
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" {
			return fmt.Errorf("%w: %s", repository.ErrInstallmentPaymentConflict, pqErr.Constraint)
		}
		return fmt.Errorf("record installment payment allocation: %w", err)
	}
	return nil
}
var _ repository.InstallmentPaymentAllocationReader = (*InstallmentPaymentAllocationRepository)(nil)

func (r *InstallmentPaymentAllocationRepository) queryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if r.tx != nil {
		return r.tx.QueryRowContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.QueryRowContext(ctx, query, args...)
	}
	return r.db.QueryRowContext(ctx, query, args...)
}

// GetByInstallmentID récupère l'allocation de preuve de paiement d'une tranche.
// Retourne nil, nil si aucune ligne n'est trouvée.
func (r *InstallmentPaymentAllocationRepository) GetByInstallmentID(ctx context.Context, installmentID uuid.UUID) (*repository.InstallmentPaymentAllocation, error) {
	const query = `
		SELECT installment_id, order_id, shop_id, payment_id, provider, provider_ref, amount_cents, currency
		FROM installment_payment_allocations
		WHERE installment_id = $1
	`
	var alloc repository.InstallmentPaymentAllocation
	err := r.queryRowContext(ctx, query, installmentID).Scan(
		&alloc.InstallmentID,
		&alloc.OrderID,
		&alloc.ShopID,
		&alloc.PaymentID,
		&alloc.Provider,
		&alloc.ProviderRef,
		&alloc.AmountCents,
		&alloc.Currency,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get installment payment allocation: %w", err)
	}
	return &alloc, nil
}
