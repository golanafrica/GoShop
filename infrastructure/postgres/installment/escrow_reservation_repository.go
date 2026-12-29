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
}

var _ repository.InstallmentEscrowReservationRepository = (*InstallmentEscrowReservationRepository)(nil)

// NewInstallmentEscrowReservationRepository crée une nouvelle instance du repository.
func NewInstallmentEscrowReservationRepository(db *sql.DB) *InstallmentEscrowReservationRepository {
	return &InstallmentEscrowReservationRepository{db: db}
}

func (r *InstallmentEscrowReservationRepository) execContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.ExecContext(ctx, query, args...)
	}
	return r.db.ExecContext(ctx, query, args...)
}

func (r *InstallmentEscrowReservationRepository) queryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if tx := postgres.TxFromContext(ctx); tx != nil {
		return tx.QueryRowContext(ctx, query, args...)
	}
	return r.db.QueryRowContext(ctx, query, args...)
}

// RecordHold enregistre ou incrémente le montant réservé en escrow pour une commande.
func (r *InstallmentEscrowReservationRepository) RecordHold(ctx context.Context, orderID, shopID uuid.UUID, amountCents int64) error {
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
	const updateQuery = `
		UPDATE installment_escrow_reservations
		SET status = 'released', updated_at = NOW()
		WHERE order_id = $1
		  AND shop_id = $2
		  AND status = 'held'
		  AND held_cents >= $3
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
		if existingShopID != shopID || existingHeld < amountCents {
			return repository.ErrInstallmentEscrowInsufficientHeld
		}
		return repository.ErrInstallmentEscrowAlreadyReleased
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("diagnostic installment escrow reservation: %w", err)
	}

	// Fallback pour les commandes pré-migration sans ligne de réservation existante
	const fallbackQuery = `
		INSERT INTO installment_escrow_reservations (order_id, shop_id, held_cents, status, created_at, updated_at)
		VALUES ($1, $2, $3, 'released', NOW(), NOW())
		ON CONFLICT (order_id) DO NOTHING
	`
	fallbackRes, err := r.execContext(ctx, fallbackQuery, orderID, shopID, amountCents)
	if err != nil {
		return fmt.Errorf("fallback claim installment escrow release: %w", err)
	}
	fallbackRows, err := fallbackRes.RowsAffected()
	if err != nil {
		return fmt.Errorf("fallback claim installment escrow release rows affected: %w", err)
	}
	if fallbackRows != 1 {
		return repository.ErrInstallmentEscrowAlreadyReleased
	}
	return nil
}
