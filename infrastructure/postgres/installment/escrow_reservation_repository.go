package installment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/repository"
	"Goshop/infrastructure/postgres"
	"github.com/google/uuid"
)

// InstallmentEscrowReservationRepository implémente repository.InstallmentEscrowReservationRepository avec PostgreSQL.
type InstallmentEscrowReservationRepository struct {
	db *sql.DB
	tx repository.Tx
}

var _ repository.InstallmentEscrowReservationRepository = (*InstallmentEscrowReservationRepository)(nil)
var _ repository.InstallmentEscrowReservationReader = (*InstallmentEscrowReservationRepository)(nil)

// NewInstallmentEscrowReservationRepository crée une nouvelle instance du repository.
func NewInstallmentEscrowReservationRepository(db *sql.DB) *InstallmentEscrowReservationRepository {
	return &InstallmentEscrowReservationRepository{db: db}
}

// WithTX retourne une copie du repository liée à la transaction fournie.
func (r *InstallmentEscrowReservationRepository) WithTX(tx repository.Tx) repository.InstallmentEscrowReservationRepository {
	return &InstallmentEscrowReservationRepository{db: r.db, tx: tx}
}

func (r *InstallmentEscrowReservationRepository) execContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if r.tx != nil {
		return r.tx.ExecContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.ExecContext(ctx, query, args...)
	}
	return r.db.ExecContext(ctx, query, args...)
}

func (r *InstallmentEscrowReservationRepository) queryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if r.tx != nil {
		return r.tx.QueryRowContext(ctx, query, args...)
	}
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.QueryRowContext(ctx, query, args...)
	}
	return r.db.QueryRowContext(ctx, query, args...)
}

// RecordHold enregistre ou incrémente le montant réservé en escrow pour une commande.
func (r *InstallmentEscrowReservationRepository) RecordHold(ctx context.Context, orderID, shopID uuid.UUID, amountCents int64) error {
	if amountCents <= 0 {
		return fmt.Errorf("record installment escrow hold: amount must be positive, got %d", amountCents)
	}
	const query = `
		INSERT INTO installment_escrow_reservations (order_id, shop_id, held_cents, status, created_at, updated_at)
		VALUES ($1, $2, $3, 'held', NOW(), NOW())
		ON CONFLICT (order_id) DO UPDATE
		SET held_cents = installment_escrow_reservations.held_cents + EXCLUDED.held_cents,
		    updated_at = NOW()
		WHERE installment_escrow_reservations.shop_id = EXCLUDED.shop_id
		  AND installment_escrow_reservations.status = 'held'
	`
	res, err := r.execContext(ctx, query, orderID, shopID, amountCents)
	if err != nil {
		return fmt.Errorf("record installment escrow hold: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("record installment escrow hold rows affected: %w", err)
	}
	if rows == 0 {
		return repository.ErrInstallmentEscrowAlreadyReleased
	}
	return nil
}

// ClaimRelease réclame la libération de l'escrow pour une commande de manière atomique et idempotente.
func (r *InstallmentEscrowReservationRepository) ClaimRelease(ctx context.Context, orderID, shopID uuid.UUID, amountCents int64) error {
	if amountCents <= 0 {
		return fmt.Errorf("claim installment escrow release: amount must be positive, got %d", amountCents)
	}
	const updateQuery = `
		UPDATE installment_escrow_reservations
		SET status = 'released',
		    released_cents = $3,
		    released_at = NOW(),
		    updated_at = NOW()
		WHERE order_id = $1
		  AND shop_id = $2
		  AND status = 'held'
		  AND held_cents = $3
	`
	res, err := r.execContext(ctx, updateQuery, orderID, shopID, amountCents)
	if err != nil {
		return fmt.Errorf("claim installment escrow release: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("claim installment escrow release rows affected: %w", err)
	}
	if rows == 1 {
		return nil
	}

	// Diagnostic si aucune ligne n'a été mise à jour
	const selectQuery = `
		SELECT shop_id, status, held_cents
		FROM installment_escrow_reservations
		WHERE order_id = $1
	`
	var existingShopID uuid.UUID
	var existingStatus string
	var existingHeld int64
	err = r.queryRowContext(ctx, selectQuery, orderID).Scan(&existingShopID, &existingStatus, &existingHeld)
	if err == nil {
		if existingStatus == "released" {
			return repository.ErrInstallmentEscrowAlreadyReleased
		}
		if existingShopID != shopID || existingHeld != amountCents {
			return fmt.Errorf("%w: order=%s held=%d required=%d", repository.ErrInstallmentEscrowInsufficientHeld, orderID, existingHeld, amountCents)
		}
		return repository.ErrInstallmentEscrowAlreadyReleased
	}
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: order=%s", repository.ErrInstallmentEscrowNotFound, orderID)
	}
	return fmt.Errorf("diagnostic installment escrow reservation: %w", err)
}

// HasReservationForOrder vérifie si une réservation d'escrow échelonné existe pour la commande donnée.
func (r *InstallmentEscrowReservationRepository) HasReservationForOrder(ctx context.Context, orderID uuid.UUID) (bool, error) {
	const query = `SELECT EXISTS(SELECT 1 FROM installment_escrow_reservations WHERE order_id = $1)`
	var exists bool
	if err := r.queryRowContext(ctx, query, orderID).Scan(&exists); err != nil {
		return false, fmt.Errorf("check installment escrow reservation existence: %w", err)
	}
	return exists, nil
}
