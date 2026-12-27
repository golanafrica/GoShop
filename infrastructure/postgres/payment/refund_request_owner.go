package payment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"Goshop/domain/repository"
	"Goshop/infrastructure/postgres"

	"github.com/google/uuid"
)

var _ repository.RefundRequestOwnerAuthorizer = (*PaymentRepositoryPostgres)(nil)

// LockRefundRequestOwner serializes public creation and cancellation with
// changes to shop ownership or activation. Use the shop -> payment -> order
// -> refund lock order. Never infer ownership from the tenant context alone.
func (r *PaymentRepositoryPostgres) LockRefundRequestOwner(ctx context.Context, ownerID uuid.UUID) error {
	if r.tx == nil && postgres.TxFromContext(ctx) == nil {
		return fmt.Errorf("refund owner authorization requires a transaction")
	}
	if ownerID == uuid.Nil {
		return repository.ErrRefundOwnerRequired
	}
	shopID, err := r.getShopID(ctx)
	if err != nil {
		return err
	}
	var currentOwner uuid.UUID
	err = r.queryRowContext(ctx, `
		SELECT owner_id FROM shops WHERE id = $1 AND is_active = TRUE FOR SHARE
	`, shopID).Scan(&currentOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return repository.ErrRefundOwnerRequired
	}
	if err != nil {
		return fmt.Errorf("verify refund request owner: %w", err)
	}
	if currentOwner != ownerID {
		return repository.ErrRefundOwnerRequired
	}
	return nil
}
