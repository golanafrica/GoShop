package paymentusecase

import (
	"context"
	"fmt"
	"strings"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
)

func validateProviderAmountAndCurrency(paymentEntity *entity.Payment, receivedAmountCents int64, metadata map[string]interface{}) error {
	if paymentEntity.AmountCents > 0 && (receivedAmountCents <= 0 || receivedAmountCents != paymentEntity.AmountCents) {
		return fmt.Errorf("amount mismatch (expected %d, got %d)", paymentEntity.AmountCents, receivedAmountCents)
	}
	curr := strings.TrimSpace(metaString(metadata, "currency"))
	if curr != "" && !strings.EqualFold(curr, string(paymentEntity.Currency)) {
		return fmt.Errorf("currency mismatch (expected %s, got %s)", paymentEntity.Currency, curr)
	}
	return nil
}

func confirmOrderConditionally(ctx context.Context, orderRepo repository.OrderRepository, order *entity.Order) error {
	if updater, ok := orderRepo.(repository.ConditionalOrderStatusUpdater); ok {
		return updater.UpdateOrderIfStatus(ctx, order, string(entity.OrderStatusPending), string(entity.OrderStatusPendingConfirmation))
	}
	return orderRepo.UpdateOrder(ctx, order)
}
