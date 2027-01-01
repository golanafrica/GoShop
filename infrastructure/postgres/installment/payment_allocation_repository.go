package installment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"Goshop/domain/entity"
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
var _ repository.InstallmentPaymentReconciliationReader = (*InstallmentPaymentAllocationRepository)(nil)

func (r *InstallmentPaymentAllocationRepository) queryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if r.tx != nil {
		return r.tx.QueryContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.QueryContext(ctx, query, args...)
	}
	return r.db.QueryContext(ctx, query, args...)
}

// FindUnallocatedSucceededPayments retourne les paiements de tranches réussis sans allocation enregistrée.
func (r *InstallmentPaymentAllocationRepository) FindUnallocatedSucceededPayments(ctx context.Context, limit int) ([]*entity.Payment, error) {
	return r.FindUnallocatedSucceededPaymentsAfter(ctx, time.Time{}, "", limit)
}

// FindUnallocatedSucceededPaymentsAfter retourne les paiements de tranches réussis sans allocation enregistrée, paginés par curseur (created_at, id).
func (r *InstallmentPaymentAllocationRepository) FindUnallocatedSucceededPaymentsAfter(ctx context.Context, afterCreatedAt time.Time, afterID string, limit int) ([]*entity.Payment, error) {
	if limit <= 0 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if !afterCreatedAt.IsZero() && afterID != "" {
		const query = `
			SELECT p.id, p.shop_id, p.order_id, p.reference_type, p.reference_id,
			       p.provider, p.provider_ref, p.amount_cents, p.currency,
			       p.customer_phone, p.customer_email, p.description, p.status,
			       p.metadata, p.initiated_at, p.completed_at, p.expires_at,
			       p.created_at, p.updated_at, p.webhook_external_id,
			       p.provider_fees_cents, p.refunded_amount_cents,
			       p.commission_rate_bps, p.commission_cents, p.commission_status,
			       p.commission_collected_at, p.version
			FROM payments p
			LEFT JOIN installment_payment_allocations a ON a.payment_id = p.id
			WHERE p.reference_type = 'installment'
			  AND p.status = 'success'
			  AND a.payment_id IS NULL
			  AND (p.created_at > $1 OR (p.created_at = $1 AND p.id > $2::uuid))
			ORDER BY p.created_at ASC, p.id ASC
			LIMIT $3
		`
		rows, err = r.queryContext(ctx, query, afterCreatedAt, afterID, limit)
	} else {
		const query = `
			SELECT p.id, p.shop_id, p.order_id, p.reference_type, p.reference_id,
			       p.provider, p.provider_ref, p.amount_cents, p.currency,
			       p.customer_phone, p.customer_email, p.description, p.status,
			       p.metadata, p.initiated_at, p.completed_at, p.expires_at,
			       p.created_at, p.updated_at, p.webhook_external_id,
			       p.provider_fees_cents, p.refunded_amount_cents,
			       p.commission_rate_bps, p.commission_cents, p.commission_status,
			       p.commission_collected_at, p.version
			FROM payments p
			LEFT JOIN installment_payment_allocations a ON a.payment_id = p.id
			WHERE p.reference_type = 'installment'
			  AND p.status = 'success'
			  AND a.payment_id IS NULL
			ORDER BY p.created_at ASC, p.id ASC
			LIMIT $1
		`
		rows, err = r.queryContext(ctx, query, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("find unallocated succeeded installment payments: %w", err)
	}
	defer rows.Close()

	var payments []*entity.Payment
	for rows.Next() {
		var p entity.Payment
		var metadataBytes []byte
		if err := rows.Scan(
			&p.ID, &p.ShopID, &p.OrderID, &p.ReferenceType, &p.ReferenceID,
			&p.Provider, &p.ProviderRef, &p.AmountCents, &p.Currency,
			&p.CustomerPhone, &p.CustomerEmail, &p.Description, &p.Status,
			&metadataBytes, &p.InitiatedAt, &p.CompletedAt, &p.ExpiresAt,
			&p.CreatedAt, &p.UpdatedAt, &p.WebhookExternalID,
			&p.ProviderFeesCents, &p.RefundedAmountCents,
			&p.CommissionRateBps, &p.CommissionCents, &p.CommissionStatus,
			&p.CommissionCollectedAt, &p.Version,
		); err != nil {
			return nil, fmt.Errorf("scan unallocated succeeded installment payment: %w", err)
		}
		if len(metadataBytes) > 0 {
			if err := json.Unmarshal(metadataBytes, &p.Metadata); err != nil {
				return nil, fmt.Errorf("unmarshal payment metadata: %w", err)
			}
		}
		payments = append(payments, &p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate unallocated succeeded installment payments: %w", err)
	}
	return payments, nil
}
