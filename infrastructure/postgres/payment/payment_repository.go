package payment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/postgres"

	"github.com/google/uuid"
)

type PaymentRepositoryPostgres struct {
	db *sql.DB
	tx repository.Tx
}

func NewPaymentRepositoryPostgres(db *sql.DB) repository.PaymentRepository {
	return &PaymentRepositoryPostgres{db: db}
}

func (r *PaymentRepositoryPostgres) WithTX(tx repository.Tx) repository.PaymentRepository {
	return &PaymentRepositoryPostgres{db: r.db, tx: tx}
}
func (r *PaymentRepositoryPostgres) HasBlockingRefundForOrder(ctx context.Context, orderID uuid.UUID) (bool, error) {
    query := `
        SELECT EXISTS (
            SELECT 1
            FROM payments p
            LEFT JOIN payment_refunds pr ON pr.payment_id = p.id
            WHERE p.order_id = $1
              AND (
                  COALESCE(p.refunded_amount_cents, 0) > 0
                  OR (pr.id IS NOT NULL AND pr.status NOT IN ('failed', 'cancelled', 'rejected'))
              )
        )
    `
    var exists bool
    if err := r.queryRowContext(ctx, query, orderID).Scan(&exists); err != nil {
        return false, fmt.Errorf("failed to check blocking refunds for order %s: %w", orderID, err)
    }
    return exists, nil
}

func (r *PaymentRepositoryPostgres) queryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	if r.tx != nil {
		return r.tx.QueryRowContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.QueryRowContext(ctx, query, args...)
	}
	return r.db.QueryRowContext(ctx, query, args...)
}

func (r *PaymentRepositoryPostgres) queryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error) {
	if r.tx != nil {
		return r.tx.QueryContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.QueryContext(ctx, query, args...)
	}
	return r.db.QueryContext(ctx, query, args...)
}

func (r *PaymentRepositoryPostgres) execContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	if r.tx != nil {
		return r.tx.ExecContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.ExecContext(ctx, query, args...)
	}
	return r.db.ExecContext(ctx, query, args...)
}

func (r *PaymentRepositoryPostgres) getShopID(ctx context.Context) (string, error) {
	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return "", fmt.Errorf("multi-tenant: %w", err)
	}
	return shop.ID.String(), nil
}

func (r *PaymentRepositoryPostgres) Create(ctx context.Context, payment *entity.Payment) error {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return err
	}

	metadataJSON, err := json.Marshal(payment.Metadata)
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}
	if strings.TrimSpace(payment.CommissionStatus) == "" {
		payment.CommissionStatus = entity.CommissionStatusPending
	}

	query := `
		INSERT INTO payments (
			id, shop_id, order_id, provider, provider_ref,
			amount_cents, currency, customer_phone, customer_email,
			description, status, metadata, initiated_at, completed_at, expires_at,
			reference_type, reference_id, webhook_external_id, provider_fees_cents,
			refunded_amount_cents, commission_cents, commission_rate_bps, commission_status
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23)
	`

	_, err = r.execContext(ctx, query,
		payment.ID,
		shopID,
		payment.OrderID,
		payment.Provider,
		payment.ProviderRef,
		payment.AmountCents,
		payment.Currency,
		payment.CustomerPhone,
		payment.CustomerEmail,
		payment.Description,
		payment.Status,
		metadataJSON,
		payment.InitiatedAt,
		payment.CompletedAt,
		payment.ExpiresAt,
		payment.ReferenceType,
		payment.ReferenceID,
		payment.WebhookExternalID,
		payment.ProviderFeesCents,
		payment.RefundedAmountCents,
		payment.CommissionCents,
		payment.CommissionRateBps,
		payment.CommissionStatus,
	)

	if err != nil {
		return fmt.Errorf("create payment: %w", err)
	}

	if payment.Version == 0 {
		payment.Version = 1
	}

	return nil
}

func (r *PaymentRepositoryPostgres) FindByID(ctx context.Context, id uuid.UUID) (*entity.Payment, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}

	query := `
		SELECT id, shop_id, order_id, provider, provider_ref,
		       amount_cents, currency, customer_phone, customer_email,
		       description, status, metadata, initiated_at, completed_at,
		       expires_at, reference_type, reference_id, webhook_external_id, provider_fees_cents,
		       refunded_amount_cents, commission_cents, commission_rate_bps, commission_status, commission_collected_at,
		       created_at, updated_at, version
		FROM payments
		WHERE id = $1 AND shop_id = $2
	`

	return r.scanPayment(r.queryRowContext(ctx, query, id, shopID))
}

func (r *PaymentRepositoryPostgres) FindByOrderID(ctx context.Context, orderID uuid.UUID) ([]*entity.Payment, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}

	query := `
		SELECT id, shop_id, order_id, provider, provider_ref,
		       amount_cents, currency, customer_phone, customer_email,
		       description, status, metadata, initiated_at, completed_at,
		       expires_at, reference_type, reference_id, webhook_external_id, provider_fees_cents,
		       refunded_amount_cents, commission_cents, commission_rate_bps, commission_status, commission_collected_at,
		       created_at, updated_at, version
		FROM payments
		WHERE order_id = $1 AND shop_id = $2
		ORDER BY created_at DESC
	`

	rows, err := r.queryContext(ctx, query, orderID, shopID)
	if err != nil {
		return nil, fmt.Errorf("query payments: %w", err)
	}
	defer rows.Close()

	return r.scanPayments(rows)
}

func (r *PaymentRepositoryPostgres) FindByProviderRef(ctx context.Context, provider entity.PaymentProvider, providerRef string) (*entity.Payment, error) {
	query := `
		SELECT id, shop_id, order_id, provider, provider_ref,
		       amount_cents, currency, customer_phone, customer_email,
		       description, status, metadata, initiated_at, completed_at,
		       expires_at, reference_type, reference_id, webhook_external_id, provider_fees_cents,
		       refunded_amount_cents, commission_cents, commission_rate_bps, commission_status, commission_collected_at,
		       created_at, updated_at, version
		FROM payments
		WHERE provider = $1 AND provider_ref = $2
	`

	return r.scanPayment(r.queryRowContext(ctx, query, provider, providerRef))
}

func (r *PaymentRepositoryPostgres) FindByProviderRefForUpdate(ctx context.Context, provider entity.PaymentProvider, providerRef string) (*entity.Payment, error) {
	query := `
		SELECT id, shop_id, order_id, provider, provider_ref,
		       amount_cents, currency, customer_phone, customer_email,
		       description, status, metadata, initiated_at, completed_at,
		       expires_at, reference_type, reference_id, webhook_external_id, provider_fees_cents,
		       refunded_amount_cents, commission_cents, commission_rate_bps, commission_status, commission_collected_at,
		       created_at, updated_at, version
		FROM payments
		WHERE provider = $1 AND provider_ref = $2
		FOR UPDATE
	`

	return r.scanPayment(r.queryRowContext(ctx, query, provider, providerRef))
}

func (r *PaymentRepositoryPostgres) FindByShop(ctx context.Context, shopID uuid.UUID, filters repository.PaymentFilters) ([]*entity.Payment, error) {
	query := `
		SELECT id, shop_id, order_id, provider, provider_ref,
		       amount_cents, currency, customer_phone, customer_email,
		       description, status, metadata, initiated_at, completed_at,
		       expires_at, reference_type, reference_id, webhook_external_id, provider_fees_cents,
		       refunded_amount_cents, commission_cents, commission_rate_bps, commission_status, commission_collected_at,
		       created_at, updated_at, version
		FROM payments
		WHERE shop_id = $1
	`
	args := []interface{}{shopID}
	argPos := 2

	if filters.Status != nil {
		query += fmt.Sprintf(" AND status = $%d", argPos)
		args = append(args, *filters.Status)
		argPos++
	}

	if filters.Provider != nil {
		query += fmt.Sprintf(" AND provider = $%d", argPos)
		args = append(args, *filters.Provider)
		argPos++
	}

	query += " ORDER BY created_at DESC"

	limit := 50
	if filters.Limit > 0 && filters.Limit <= 100 {
		limit = filters.Limit
	}
	offset := filters.Offset
	if offset < 0 {
		offset = 0
	}

	query += fmt.Sprintf(" LIMIT $%d OFFSET $%d", argPos, argPos+1)
	args = append(args, limit, offset)

	rows, err := r.queryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query payments: %w", err)
	}
	defer rows.Close()

	return r.scanPayments(rows)
}

func (r *PaymentRepositoryPostgres) Update(ctx context.Context, payment *entity.Payment) error {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return err
	}

if payment.Version <= 0 {
return fmt.Errorf("%w: payment version must be > 0", repository.ErrPaymentConcurrentModification)
}

	metadataJSON, err := json.Marshal(payment.Metadata)
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}

	query := `
		UPDATE payments SET
			provider_ref = $1,
			status = $2,
			metadata = $3,
			initiated_at = $4,
			completed_at = $5,
			reference_type = $6,
			reference_id = $7,
			webhook_external_id = $8,
			provider_fees_cents = $9,
			commission_cents = CASE WHEN commission_status = 'collected' THEN commission_cents ELSE $10 END,
			commission_rate_bps = CASE WHEN commission_status = 'collected' THEN commission_rate_bps ELSE $11 END,
			commission_status = CASE WHEN commission_status = 'collected' THEN commission_status ELSE $12 END,
			version = version + 1,
			updated_at = NOW()
		WHERE id = $13
		  AND shop_id = $14
		  AND (provider_ref IS NULL OR provider_ref = '' OR provider_ref = $1)
		  AND status NOT IN ('refunded', 'partially_refunded')
		  AND version = $15::bigint
	`

	result, err := r.execContext(ctx, query,
		payment.ProviderRef,
		payment.Status,
		metadataJSON,
		payment.InitiatedAt,
		payment.CompletedAt,
		payment.ReferenceType,
		payment.ReferenceID,
		payment.WebhookExternalID,
		payment.ProviderFeesCents,
		payment.CommissionCents,
		payment.CommissionRateBps,
		payment.CommissionStatus,
		payment.ID,
		shopID,
		payment.Version,
	)
	if err != nil {
		return fmt.Errorf("update payment: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update payment rows affected: %w", err)
	}
	if rows == 0 {
		if payment.Version > 0 {
			return fmt.Errorf("%w (id=%s, expected_version=%d)", repository.ErrPaymentConcurrentModification, payment.ID, payment.Version)
		}
		return fmt.Errorf("%w or access denied", repository.ErrPaymentNotFound)
	}

	payment.Version++
	return nil
}

// 🆕 P0-05 FIX : UpdatePaymentMetadata met à jour uniquement les métadonnées.
// Cela évite d'écraser refunded_amount_cents ou status avec des valeurs obsolètes
// lues lors d'un FindByID précédent en cas de concurrence.
func (r *PaymentRepositoryPostgres) UpdatePaymentMetadata(ctx context.Context, paymentID uuid.UUID, metadata map[string]interface{}) error {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return err
	}

	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}

	query := `
		UPDATE payments
		SET metadata = $1,
		    version = version + 1,
		    updated_at = NOW()
		WHERE id = $2 AND shop_id = $3
	`
	result, err := r.execContext(ctx, query, metadataJSON, paymentID, shopID)
	if err != nil {
		return fmt.Errorf("update payment metadata: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("update payment metadata rows affected: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w or access denied", repository.ErrPaymentNotFound)
	}
	if rows != 1 {
		return fmt.Errorf("unexpected payment metadata rows affected: %d", rows)
	}
	return nil
}

// ============ Helpers de scan ============

func (r *PaymentRepositoryPostgres) scanPayment(row *sql.Row) (*entity.Payment, error) {
	var p entity.Payment
	var metadataBytes []byte
	var providerRef, customerPhone, customerEmail, description, referenceType, referenceID, webhookExternalID sql.NullString
	var commissionStatus sql.NullString
	var commissionCollectedAt sql.NullTime

	err := row.Scan(
		&p.ID,
		&p.ShopID,
		&p.OrderID,
		&p.Provider,
		&providerRef,
		&p.AmountCents,
		&p.Currency,
		&customerPhone,
		&customerEmail,
		&description,
		&p.Status,
		&metadataBytes,
		&p.InitiatedAt,
		&p.CompletedAt,
		&p.ExpiresAt,
		&referenceType,
		&referenceID,
		&webhookExternalID,
		&p.ProviderFeesCents,
		&p.RefundedAmountCents,
		&p.CommissionCents,
		&p.CommissionRateBps,
		&commissionStatus,
		&commissionCollectedAt,
		&p.CreatedAt,
		&p.UpdatedAt,
		&p.Version,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, repository.ErrPaymentNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan payment: %w", err)
	}

	if providerRef.Valid {
		p.ProviderRef = &providerRef.String
	}
	if customerPhone.Valid {
		p.CustomerPhone = &customerPhone.String
	}
	if customerEmail.Valid {
		p.CustomerEmail = &customerEmail.String
	}
	if description.Valid {
		p.Description = &description.String
	}
	if referenceType.Valid {
		p.ReferenceType = &referenceType.String
	}
	if referenceID.Valid {
		p.ReferenceID = &referenceID.String
	}
	if webhookExternalID.Valid {
		p.WebhookExternalID = &webhookExternalID.String
	}
	if commissionStatus.Valid {
		p.CommissionStatus = commissionStatus.String
	}
	if commissionCollectedAt.Valid {
		p.CommissionCollectedAt = &commissionCollectedAt.Time
	}

	if len(metadataBytes) > 0 {
		if err := json.Unmarshal(metadataBytes, &p.Metadata); err != nil {
			return nil, fmt.Errorf("unmarshal metadata: %w", err)
		}
	} else {
		p.Metadata = make(map[string]interface{})
	}

	return &p, nil
}

func (r *PaymentRepositoryPostgres) scanPayments(rows *sql.Rows) ([]*entity.Payment, error) {
	var payments []*entity.Payment

	for rows.Next() {
		var p entity.Payment
		var metadataBytes []byte
		var providerRef, customerPhone, customerEmail, description, referenceType, referenceID, webhookExternalID sql.NullString
		var commissionStatus sql.NullString
		var commissionCollectedAt sql.NullTime

		err := rows.Scan(
			&p.ID,
			&p.ShopID,
			&p.OrderID,
			&p.Provider,
			&providerRef,
			&p.AmountCents,
			&p.Currency,
			&customerPhone,
			&customerEmail,
			&description,
			&p.Status,
			&metadataBytes,
			&p.InitiatedAt,
			&p.CompletedAt,
			&p.ExpiresAt,
			&referenceType,
			&referenceID,
			&webhookExternalID,
			&p.ProviderFeesCents,
			&p.RefundedAmountCents,
			&p.CommissionCents,
			&p.CommissionRateBps,
			&commissionStatus,
			&commissionCollectedAt,
			&p.CreatedAt,
			&p.UpdatedAt,
			&p.Version,
		)
		if err != nil {
			return nil, fmt.Errorf("scan payment row: %w", err)
		}

		if providerRef.Valid {
			p.ProviderRef = &providerRef.String
		}
		if customerPhone.Valid {
			p.CustomerPhone = &customerPhone.String
		}
		if customerEmail.Valid {
			p.CustomerEmail = &customerEmail.String
		}
		if description.Valid {
			p.Description = &description.String
		}
		if referenceType.Valid {
			p.ReferenceType = &referenceType.String
		}
		if referenceID.Valid {
			p.ReferenceID = &referenceID.String
		}
		if webhookExternalID.Valid {
			p.WebhookExternalID = &webhookExternalID.String
		}
		if commissionStatus.Valid {
			p.CommissionStatus = commissionStatus.String
		}
		if commissionCollectedAt.Valid {
			p.CommissionCollectedAt = &commissionCollectedAt.Time
		}

		if len(metadataBytes) > 0 {
			if err := json.Unmarshal(metadataBytes, &p.Metadata); err != nil {
				return nil, fmt.Errorf("unmarshal metadata: %w", err)
			}
		} else {
			p.Metadata = make(map[string]interface{})
		}

		payments = append(payments, &p)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate payments: %w", err)
	}

	return payments, nil
}

func (r *PaymentRepositoryPostgres) FindCompletedWithoutCommission(
	ctx context.Context,
	limit int,
) ([]*entity.Payment, error) {
	query := `
        SELECT 
            id, shop_id, order_id, provider, provider_ref,
            amount_cents, currency, customer_phone, customer_email,
            description, status, metadata, 
            initiated_at, completed_at, expires_at,
            created_at, updated_at,
            COALESCE(commission_rate_bps, 0) as commission_rate_bps,
            COALESCE(commission_cents, 0) as commission_cents,
            COALESCE(commission_status, 'pending') as commission_status,
            commission_collected_at,
            COALESCE(provider_fees_cents, 0) as provider_fees_cents,
            COALESCE(refunded_amount_cents, 0) as refunded_amount_cents
        FROM payments
        WHERE status = 'success'
          AND (commission_status IS NULL OR commission_status = 'pending')
          AND (reference_type IS NULL OR reference_type = 'order')
		AND COALESCE(metadata->>'escrow_created', 'false') <> 'true'
		AND COALESCE(metadata->>'escrow_pending', 'false') <> 'true'
        ORDER BY completed_at ASC
        LIMIT $1
    `
	rows, err := r.queryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query payments: %w", err)
	}
	defer rows.Close()

	var payments []*entity.Payment
	for rows.Next() {
		var p entity.Payment
		var metadataBytes []byte
		var providerRef, customerPhone, customerEmail, description sql.NullString

		err := rows.Scan(
			&p.ID,
			&p.ShopID,
			&p.OrderID,
			&p.Provider,
			&providerRef,
			&p.AmountCents,
			&p.Currency,
			&customerPhone,
			&customerEmail,
			&description,
			&p.Status,
			&metadataBytes,
			&p.InitiatedAt,
			&p.CompletedAt,
			&p.ExpiresAt,
			&p.CreatedAt,
			&p.UpdatedAt,
			&p.CommissionRateBps,
			&p.CommissionCents,
			&p.CommissionStatus,
			&p.CommissionCollectedAt,
			&p.ProviderFeesCents,
			&p.RefundedAmountCents,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan payment: %w", err)
		}

		if providerRef.Valid {
			p.ProviderRef = &providerRef.String
		}
		if customerPhone.Valid {
			p.CustomerPhone = &customerPhone.String
		}
		if customerEmail.Valid {
			p.CustomerEmail = &customerEmail.String
		}
		if description.Valid {
			p.Description = &description.String
		}

		if len(metadataBytes) > 0 {
			if err := json.Unmarshal(metadataBytes, &p.Metadata); err != nil {
				return nil, fmt.Errorf("unmarshal metadata: %w", err)
			}
		} else {
			p.Metadata = make(map[string]interface{})
		}

		payments = append(payments, &p)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate payments: %w", err)
	}

	return payments, nil
}

func (r *PaymentRepositoryPostgres) UpdateCommissionStatus(
	ctx context.Context,
	paymentID string,
	status string,
	commissionCents int64,
) error {
	query := `
        UPDATE payments SET
            commission_status = $1,
            commission_cents = $2,
            commission_collected_at = CASE WHEN $1 = 'collected' THEN NOW() ELSE commission_collected_at END,
            version = version + 1,
            updated_at = NOW()
        WHERE id = $3 AND status = 'success' AND (commission_status IS NULL OR commission_status = 'pending')
		AND COALESCE(metadata->>'escrow_created', 'false') <> 'true'
		AND COALESCE(metadata->>'escrow_pending', 'false') <> 'true'
    `
	res, err := r.execContext(ctx, query, status, commissionCents, paymentID)
	if err != nil {
		return fmt.Errorf("failed to update commission status: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil { return fmt.Errorf("failed to get rows affected: %w", err) }
	if rowsAffected == 0 { return fmt.Errorf("commission already processed or payment not found: %s", paymentID) }
	return nil
}

func (r *PaymentRepositoryPostgres) FindByOrderIDUnscoped(ctx context.Context, orderID uuid.UUID) ([]*entity.Payment, error) {
	query := `
		SELECT id, shop_id, order_id, provider, provider_ref,
		       amount_cents, currency, customer_phone, customer_email,
		       description, status, metadata, initiated_at, completed_at,
		       expires_at, reference_type, reference_id, webhook_external_id, provider_fees_cents,
		       refunded_amount_cents, commission_cents, commission_rate_bps, commission_status, commission_collected_at,
		       created_at, updated_at, version
		FROM payments
		WHERE order_id = $1
		ORDER BY created_at DESC
	`

	rows, err := r.queryContext(ctx, query, orderID)
	if err != nil {
		return nil, fmt.Errorf("query payments unscoped: %w", err)
	}
	defer rows.Close()

	return r.scanPayments(rows)
}

func (r *PaymentRepositoryPostgres) AddRefundAmount(
	ctx context.Context,
	paymentID uuid.UUID,
	refundAmountCents int64,
	_ entity.PaymentStatus,
) (bool, error) {
	query := `
		UPDATE payments
		SET 
			refunded_amount_cents = refunded_amount_cents + $1,
			status = CASE
				WHEN refunded_amount_cents + $1 >= amount_cents THEN 'refunded'
				ELSE 'partially_refunded'
			END,
			version = version + 1,
			updated_at = NOW()
		WHERE id = $2
		  AND (amount_cents - refunded_amount_cents) >= $1
	`
	res, err := r.execContext(ctx, query, refundAmountCents, paymentID)
	if err != nil {
		return false, fmt.Errorf("add refund amount: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check rows affected: %w", err)
	}
	return rows > 0, nil
}

func (r *PaymentRepositoryPostgres) ReverseRefundAmount(
	ctx context.Context,
	paymentID uuid.UUID,
	refundAmountCents int64,
	newStatus entity.PaymentStatus,
) (bool, error) {
	query := `
		UPDATE payments
		SET
			refunded_amount_cents = refunded_amount_cents - $1,
			status = $2,
			version = version + 1,
			updated_at = NOW()
		WHERE id = $3
		  AND refunded_amount_cents >= $1
	`

	res, err := r.execContext(ctx, query, refundAmountCents, string(newStatus), paymentID)
	if err != nil {
		return false, fmt.Errorf("reverse refund amount: %w", err)
	}

	rows, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check rows affected: %w", err)
	}

	return rows > 0, nil
}

func (r *PaymentRepositoryPostgres) FindStuckNonTerminalPayments(
	ctx context.Context,
	minAgeMinutes int,
	limit int,
) ([]*entity.Payment, error) {
	if limit <= 0 {
		limit = 50
	}
	if minAgeMinutes <= 0 {
		minAgeMinutes = 5
	}

	query := `
		SELECT id, shop_id, order_id, provider, provider_ref, amount_cents, currency,
		       customer_phone, customer_email, description, status, metadata,
		       initiated_at, completed_at, expires_at,
		       reference_type, reference_id, webhook_external_id,
		       COALESCE(provider_fees_cents, 0),
		       COALESCE(refunded_amount_cents, 0),
		       COALESCE(commission_cents, 0),
		       COALESCE(commission_rate_bps, 0),
		       COALESCE(commission_status, 'pending'),
		       commission_collected_at, created_at, updated_at, version
		FROM payments
		WHERE status IN ('pending', 'processing')
		  AND provider_ref IS NOT NULL
		  AND provider_ref <> ''
		  AND updated_at < NOW() - ($1 || ' minutes')::interval
		ORDER BY updated_at ASC
		LIMIT $2
	`

	rows, err := r.queryContext(ctx, query, minAgeMinutes, limit)
	if err != nil {
		return nil, fmt.Errorf("find stuck non-terminal payments: %w", err)
	}
	defer rows.Close()

	return r.scanPayments(rows)
}

func (r *PaymentRepositoryPostgres) ReverseRefundAmountAndRecompute(
	ctx context.Context,
	paymentID uuid.UUID,
	refundAmountCents int64,
) (bool, error) {
	query := `
		UPDATE payments
		SET
			refunded_amount_cents = refunded_amount_cents - $1,
			status = CASE
				WHEN (refunded_amount_cents - $1) <= 0 THEN 'success'
				WHEN (refunded_amount_cents - $1) < amount_cents THEN 'partially_refunded'
				ELSE 'refunded'
			END,
			version = version + 1,
			updated_at = NOW()
		WHERE id = $2
		  AND refunded_amount_cents >= $1
	`

	res, err := r.execContext(ctx, query, refundAmountCents, paymentID)
	if err != nil {
		return false, fmt.Errorf("reverse refund amount and recompute: %w", err)
	}

	rows, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check rows affected: %w", err)
	}

	return rows > 0, nil
}

func (r *PaymentRepositoryPostgres) CreatePaymentRefund(ctx context.Context, refund *entity.PaymentRefund) error {
	if refund.Status == entity.PaymentRefundRequested {
		return r.createRefundRequest(ctx, refund)
	}
if r.tx == nil && postgres.TxFromContext(ctx) == nil {
return fmt.Errorf("create payment refund requires a transaction")
}
shopID, err := r.getShopID(ctx)
if err != nil {
return err
}
if refund.ShopID.String() != shopID || refund.AmountCents <= 0 {
return repository.ErrRefundRequestConflict
}
var lockedID string
err = r.queryRowContext(ctx, `SELECT id::text FROM payments WHERE id = $1 AND shop_id = $2 FOR UPDATE`, refund.PaymentID, shopID).Scan(&lockedID)
if errors.Is(err, sql.ErrNoRows) {
return repository.ErrPaymentNotFound
}
if err != nil {
return fmt.Errorf("lock payment for refund: %w", err)
}
var hasOpenRefund bool
err = r.queryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM payment_refunds WHERE payment_id = $1 AND status IN ('requested', 'pending', 'reconciliation_required'))`, refund.PaymentID).Scan(&hasOpenRefund)
if err != nil {
return fmt.Errorf("check open payment refunds: %w", err)
}
if hasOpenRefund {
return repository.ErrRefundRequestConflict
}
	query := `
		INSERT INTO payment_refunds (
			id, payment_id, shop_id, amount_cents, status, reason,
			idempotency_key, provider_ref, provider_error, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NOW(),NOW())
	`
	_, err = r.execContext(ctx, query,
		refund.ID,
		refund.PaymentID,
		refund.ShopID,
		refund.AmountCents,
		string(refund.Status),
		refund.Reason,
		refund.IdempotencyKey,
		refund.ProviderRef,
		refund.ProviderError,
	)
	if err != nil {
		return fmt.Errorf("create payment refund: %w", err)
	}
	return nil
}

// createRefundRequest serializes new intents on the tenant-scoped payment row.
// No amount, payment status, ledger or provider state is mutated here.
func (r *PaymentRepositoryPostgres) createRefundRequest(ctx context.Context, refund *entity.PaymentRefund) error {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return fmt.Errorf("refund request requires a transaction")
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return err
	}
	if refund.ShopID.String() != shopID || refund.AmountCents <= 0 {
		return repository.ErrRefundRequestConflict
	}

	var amount, refunded int64
	var status entity.PaymentStatus
	var providerRef, orderID, referenceType, referenceID sql.NullString
	var providerFees int64
	err = r.queryRowContext(ctx, `
		SELECT amount_cents, refunded_amount_cents, status, provider_ref,
		       order_id::text, reference_type, reference_id::text, COALESCE(provider_fees_cents, 0)
		FROM payments WHERE id = $1 AND shop_id = $2 FOR UPDATE
	`, refund.PaymentID, shopID).Scan(&amount, &refunded, &status, &providerRef,
		&orderID, &referenceType, &referenceID, &providerFees)
	if errors.Is(err, sql.ErrNoRows) {
		return repository.ErrPaymentNotFound
	}
	if err != nil {
		return fmt.Errorf("lock payment for refund request: %w", err)
	}
	if (status != entity.PaymentStatusSuccess && status != entity.PaymentStatusPartiallyRefunded) ||
		refunded < 0 || refunded > amount || refund.AmountCents > amount-refunded ||
		(refund.RequestedFull && refund.AmountCents != amount-refunded) {
		return repository.ErrRefundRequestConflict
	}

	// Lock the tenant-owned order before reading escrow. All ordinary escrow
	// settlement transitions use the same order lock (migration 079).
	// A marker is not a debit, and no provider request is issued.
	fundingStatus := entity.RefundFundingReviewRequired
	var protectedCents int64
	var lockedOrder string
	if orderID.Valid && (!referenceType.Valid || referenceType.String == "order") &&
		(!referenceID.Valid || referenceID.String == orderID.String) {
		var existingHold sql.NullString
		err = r.queryRowContext(ctx, `
			SELECT id::text, refund_hold_id::text
			FROM orders WHERE id = $1 AND shop_id = $2 FOR UPDATE
		`, orderID.String, shopID).Scan(&lockedOrder, &existingHold)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("lock order for refund protection: %w", err)
		}
		if err == nil {
			if existingHold.Valid {
				return repository.ErrRefundRequestConflict
			}
			var openOrderRefund bool
			err = r.queryRowContext(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM payment_refunds rf JOIN payments p ON p.id = rf.payment_id
					WHERE p.order_id = $1 AND p.shop_id = $2 AND rf.shop_id = $2
					  AND (p.reference_type IS NULL OR p.reference_type = 'order')
					  AND rf.status IN ('requested', 'pending', 'reconciliation_required')
				)
			`, lockedOrder, shopID).Scan(&openOrderRefund)
			if err != nil {
				return fmt.Errorf("check open order refunds: %w", err)
			}
			if openOrderRefund {
				return repository.ErrRefundRequestConflict
			}
			var paidCount int
			err = r.queryRowContext(ctx, `
				SELECT COUNT(*) FROM payments
				WHERE order_id = $1 AND shop_id = $2
				  AND (reference_type IS NULL OR reference_type = 'order')
				  AND status IN ('success', 'partially_refunded', 'refunded')
			`, lockedOrder, shopID).Scan(&paidCount)
			if err != nil {
				return fmt.Errorf("check matching paid order payments: %w", err)
			}
			var escrowCount int
			var total, released, commission int64
			var escrowStatus string
			err = r.queryRowContext(ctx, `
				SELECT COUNT(*), COALESCE(MAX(total_amount_cents), 0),
				       COALESCE(MAX(released_amount_cents), 0), COALESCE(MAX(commission_cents), 0),
				       COALESCE(MAX(status), '')
				FROM escrow_accounts WHERE source_type = 'order' AND order_id = $1
			`, lockedOrder).Scan(&escrowCount, &total, &released, &commission, &escrowStatus)
			if err != nil {
				return fmt.Errorf("assess order escrow protection: %w", err)
			}
			// Preserve the entire verified escrow against release. This is
			// deliberately not a claim that the requested amount is fully
			// financed (provider fees and commission still need settlement).
			if paidCount == 1 && escrowCount == 1 && (escrowStatus == "funds_held" || escrowStatus == "disputed") &&
				released == 0 && refunded == 0 && total > 0 && commission >= 0 && commission <= total &&
				providerFees >= 0 && providerFees <= amount && total == amount-providerFees {
				fundingStatus = entity.RefundFundingEscrowProtected
				protectedCents = total
			}
		}
	}

	// Check legacy ambiguous reservations as well as new intents. The payment
	// lock serializes all requests for this payment; ON CONFLICT handles key
	// races across different payments without aborting the transaction.
	result, err := r.execContext(ctx, `
		INSERT INTO payment_refunds (
			id, payment_id, shop_id, amount_cents, status, reason,
			idempotency_key, provider_ref, requested_full, funding_status, protected_escrow_cents, created_at, updated_at
		)
		SELECT $1, $2, $3, $4, 'requested', $5, $6, $7, $8, $9, $10, NOW(), NOW()
		WHERE NOT EXISTS (
			SELECT 1 FROM payment_refunds
			WHERE payment_id = $2 AND status IN ('requested', 'pending', 'reconciliation_required')
		)
		ON CONFLICT DO NOTHING
	`, refund.ID, refund.PaymentID, shopID, refund.AmountCents, refund.Reason,
		refund.IdempotencyKey, providerRef, refund.RequestedFull, fundingStatus, protectedCents)
	if err != nil {
		return fmt.Errorf("insert refund request: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("refund request rows affected: %w", err)
	}
	if n != 1 {
		return repository.ErrRefundRequestConflict
	}
	if lockedOrder != "" {
		res, err := r.execContext(ctx, `
			UPDATE orders SET refund_hold_id = $1
			WHERE id = $2 AND shop_id = $3 AND refund_hold_id IS NULL
		`, refund.ID, lockedOrder, shopID)
		if err != nil {
			return fmt.Errorf("protect order escrow: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("order protection rows affected: %w", err)
		}
		if affected != 1 {
			return fmt.Errorf("order refund protection affected %d rows after intent insert", affected)
		}
	}
	refund.FundingStatus = fundingStatus
	refund.ProtectedEscrowCents = protectedCents
	return nil
}

func (r *PaymentRepositoryPostgres) UpdatePaymentRefundStatus(
	ctx context.Context,
	id, shopID, paymentID uuid.UUID,
	status entity.PaymentRefundStatus,
	providerErr string,
) error {
	if status == entity.PaymentRefundRequested || status == entity.PaymentRefundCancelled {
		return repository.ErrRefundRequestConflict
	}
	var pe interface{}
	if providerErr != "" {
		pe = providerErr
	}
	query := `
		UPDATE payment_refunds
		SET status = $1, provider_error = $2, updated_at = NOW()
		WHERE id = $3 AND shop_id = $4 AND payment_id = $5
		  AND status IN ('pending', 'reconciliation_required')
	`
	res, err := r.execContext(ctx, query, string(status), pe, id, shopID, paymentID)
	if err != nil {
		return fmt.Errorf("update payment refund status: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update payment refund status rows affected: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("payment refund not found or already terminal: %s (affected=%d)", id, n)
	}
	return nil
}

func (r *PaymentRepositoryPostgres) FindPaymentRefundByIdempotency(
	ctx context.Context,
	shopID uuid.UUID,
	key string,
) (*entity.PaymentRefund, error) {
	query := `
		SELECT id, payment_id, shop_id, amount_cents, status, reason,
		       idempotency_key, provider_ref, provider_error, requested_full, funding_status, protected_escrow_cents, created_at, updated_at
		FROM payment_refunds
		WHERE shop_id = $1 AND idempotency_key = $2
	`
	row := r.queryRowContext(ctx, query, shopID, key)

	var rf entity.PaymentRefund
	var reason, providerRef, providerError sql.NullString
	err := row.Scan(
		&rf.ID, &rf.PaymentID, &rf.ShopID, &rf.AmountCents, &rf.Status, &reason,
		&rf.IdempotencyKey, &providerRef, &providerError, &rf.RequestedFull, &rf.FundingStatus, &rf.ProtectedEscrowCents, &rf.CreatedAt, &rf.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find payment refund by idempotency: %w", err)
	}
	if reason.Valid {
		rf.Reason = reason.String
	}
	if providerRef.Valid {
		rf.ProviderRef = &providerRef.String
	}
	if providerError.Valid {
		rf.ProviderError = &providerError.String
	}
	return &rf, nil
}

func (r *PaymentRepositoryPostgres) FindStuckPaymentsMissingProviderRef(
	ctx context.Context,
	minAgeMinutes int,
	limit int,
) ([]*entity.Payment, error) {
	if limit <= 0 {
		limit = 50
	}
	if minAgeMinutes <= 0 {
		minAgeMinutes = 15
	}

	query := `
		SELECT id, shop_id, order_id, provider, provider_ref, amount_cents, currency,
		       customer_phone, customer_email, description, status, metadata,
		       initiated_at, completed_at, expires_at,
		       reference_type, reference_id, webhook_external_id,
		       COALESCE(provider_fees_cents, 0),
		       COALESCE(refunded_amount_cents, 0),
		       COALESCE(commission_cents, 0),
		       COALESCE(commission_rate_bps, 0),
		       COALESCE(commission_status, 'pending'),
		       commission_collected_at, created_at, updated_at, version
		FROM payments
		WHERE status IN ('pending', 'processing')
		  AND (provider_ref IS NULL OR provider_ref = '')
		  AND updated_at < NOW() - ($1 || ' minutes')::interval
		ORDER BY updated_at ASC
		LIMIT $2
	`

	rows, err := r.queryContext(ctx, query, minAgeMinutes, limit)
	if err != nil {
		return nil, fmt.Errorf("find stuck payments missing provider ref: %w", err)
	}
	defer rows.Close()

	return r.scanPayments(rows)
}

func (r *PaymentRepositoryPostgres) FindBestPaymentForOrder(ctx context.Context, orderID uuid.UUID) (*entity.Payment, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}

	query := `
		SELECT id, shop_id, order_id, provider, provider_ref,
		       amount_cents, currency, customer_phone, customer_email,
		       description, status, metadata, initiated_at, completed_at,
		       expires_at, reference_type, reference_id, webhook_external_id, provider_fees_cents,
		       refunded_amount_cents, commission_cents, commission_rate_bps, commission_status, commission_collected_at,
		       created_at, updated_at, version
		FROM payments
		WHERE order_id = $1 AND shop_id = $2
		ORDER BY
			CASE
				WHEN status = 'success' THEN 1
				WHEN status IN ('pending', 'processing') THEN 2
				ELSE 3
			END ASC,
			created_at DESC
		LIMIT 1
	`

	return r.scanPayment(r.queryRowContext(ctx, query, orderID, shopID))
}

func (r *PaymentRepositoryPostgres) FindStuckPendingRefunds(
	ctx context.Context,
	minAgeMinutes int,
	limit int,
) ([]*entity.PaymentRefund, error) {
	if limit <= 0 {
		limit = 50
	}
	if minAgeMinutes <= 0 {
		minAgeMinutes = 30
	}

	query := `
		SELECT id, payment_id, shop_id, amount_cents, status, reason,
		       idempotency_key, provider_ref, provider_error, created_at, updated_at
		FROM payment_refunds rf
		WHERE status = 'pending'
		  AND updated_at < NOW() - ($1 || ' minutes')::interval
		  AND NOT EXISTS (SELECT 1 FROM refund_payout_dispatch_claims c WHERE c.refund_id = rf.id)
		ORDER BY updated_at ASC, id ASC
		LIMIT $2
	`
	rows, err := r.queryContext(ctx, query, minAgeMinutes, limit)
	if err != nil {
		return nil, fmt.Errorf("find stuck pending refunds: %w", err)
	}
	defer rows.Close()

	var refunds []*entity.PaymentRefund
	for rows.Next() {
		var rf entity.PaymentRefund
		var reason, providerRef, providerError sql.NullString

		err := rows.Scan(
			&rf.ID, &rf.PaymentID, &rf.ShopID, &rf.AmountCents, &rf.Status, &reason,
			&rf.IdempotencyKey, &providerRef, &providerError, &rf.CreatedAt, &rf.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("scan payment refund: %w", err)
		}

		if reason.Valid {
			rf.Reason = reason.String
		}
		if providerRef.Valid {
			rf.ProviderRef = &providerRef.String
		}
		if providerError.Valid {
			rf.ProviderError = &providerError.String
		}
		refunds = append(refunds, &rf)
	}

	return refunds, rows.Err()
}

func (r *PaymentRepositoryPostgres) FindStuckWebhooks(
	ctx context.Context,
	minAgeMinutes int,
	limit int,
) ([]*repository.StuckWebhook, error) {
	if limit <= 0 {
		limit = 50
	}
	if minAgeMinutes <= 0 {
		minAgeMinutes = 15
	}

	query := `
		SELECT provider, external_id, event_type, payload::text,
		       COALESCE(signature, ''),
		       COALESCE(processing_error, ''), claimed_at, retry_count
		FROM payment_webhooks
		WHERE processed = false
		  AND dead_lettered = false
		  AND signature_validated = true
		  AND external_id IS NOT NULL AND external_id <> ''
		  AND COALESCE(claimed_at, received_at) < NOW() - ($1 || ' minutes')::interval
		ORDER BY COALESCE(claimed_at, received_at) ASC
		LIMIT $2
	`

	rows, err := r.queryContext(ctx, query, minAgeMinutes, limit)
	if err != nil {
		return nil, fmt.Errorf("find stuck webhooks: %w", err)
	}
	defer rows.Close()

	var result []*repository.StuckWebhook
	for rows.Next() {
		var wh repository.StuckWebhook
		var claimedAt sql.NullTime

		if err := rows.Scan(
			&wh.Provider, &wh.ExternalID, &wh.EventType,
			&wh.Payload, &wh.Signature, &wh.ProcessingError, &claimedAt, &wh.RetryCount,
		); err != nil {
			return nil, fmt.Errorf("scan stuck webhook: %w", err)
		}

		if claimedAt.Valid {
			wh.ClaimedAt = &claimedAt.Time
		}
		result = append(result, &wh)
	}

	return result, rows.Err()
}

func (r *PaymentRepositoryPostgres) IncrementWebhookRetryCount(
	ctx context.Context,
	provider entity.PaymentProvider,
	externalID string,
) error {
	query := `
		UPDATE payment_webhooks
		SET retry_count = retry_count + 1
		WHERE provider = $1 AND external_id = $2
		  AND processed = false AND dead_lettered = false
		  AND signature_validated = true AND retry_count < 5
	`
	res, err := r.execContext(ctx, query, provider, externalID)
	if err != nil {
		return fmt.Errorf("increment webhook retry count: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("increment webhook retry count rows affected: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("webhook not eligible for retry: %s", externalID)
	}
	return nil
}

func (r *PaymentRepositoryPostgres) MarkWebhookDeadLetter(
	ctx context.Context,
	provider entity.PaymentProvider,
	externalID string,
	lastError string,
) error {
	query := `
		UPDATE payment_webhooks
		SET dead_lettered = true,
		    dead_lettered_at = NOW(),
		    last_error = $3,
		    claim_id = NULL,
		    claimed_at = NULL
		WHERE provider = $1 AND external_id = $2
		  AND processed = false
		  AND dead_lettered = false
		  AND retry_count >= 5
		  AND (claim_id IS NULL OR COALESCE(claimed_at, received_at) < NOW() - INTERVAL '5 minutes')
	`
	res, err := r.execContext(ctx, query, provider, externalID, lastError)
	if err != nil {
		return fmt.Errorf("mark webhook dead letter: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark webhook dead letter rows affected: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("webhook not eligible for dead letter: %s", externalID)
	}
	return nil
}

func (r *PaymentRepositoryPostgres) RequeueDeadLetterWebhook(
	ctx context.Context,
	provider entity.PaymentProvider,
	externalID string,
) error {
	query := `
		UPDATE payment_webhooks
		SET dead_lettered = false,
		    dead_lettered_at = NULL,
		    retry_count = 0,
		    claimed_at = NULL,
		    claim_id = NULL,
		    processing_error = NULL,
		    last_error = NULL
		WHERE provider = $1 AND external_id = $2
		  AND dead_lettered = true AND processed = false
		  AND signature_validated = true
	`
	res, err := r.execContext(ctx, query, provider, externalID)
	if err != nil {
		return fmt.Errorf("requeue dead letter webhook: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("requeue dead letter rows affected: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("webhook not found or not in dead letter")
	}
	return nil
}

func (r *PaymentRepositoryPostgres) GetWebhookRetryCount(
	ctx context.Context,
	provider entity.PaymentProvider,
	externalID string,
) (int, error) {
	query := `
		SELECT retry_count
		FROM payment_webhooks
		WHERE provider = $1 AND external_id = $2
	`
	var count int
	err := r.queryRowContext(ctx, query, provider, externalID).Scan(&count)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("webhook not found")
		}
		return 0, fmt.Errorf("get webhook retry count: %w", err)
	}
	return count, nil
}

func (r *PaymentRepositoryPostgres) FindByIDForUpdate(ctx context.Context, id uuid.UUID) (*entity.Payment, error) {
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return nil, err
	}

	query := `
		SELECT id, shop_id, order_id, provider, provider_ref,
		       amount_cents, currency, customer_phone, customer_email,
		       description, status, metadata, initiated_at, completed_at,
		       expires_at, reference_type, reference_id, webhook_external_id, provider_fees_cents,
		       refunded_amount_cents, commission_cents, commission_rate_bps, commission_status, commission_collected_at,
		       created_at, updated_at, version
		FROM payments
		WHERE id = $1 AND shop_id = $2
		FOR UPDATE
	`

	return r.scanPayment(r.queryRowContext(ctx, query, id, shopID))
}
