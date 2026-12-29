package orderusecase

import (
	"context"
	"fmt"
	"sort"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/service"
	"Goshop/domain/tenant"

	"github.com/rs/zerolog"
)

// CancelOrderUsecase gère l'annulation d'une commande
func updateOrderWithStatusGuard(ctx context.Context, repo repository.OrderRepository, order *entity.Order, expectedStatuses ...entity.OrderStatus) error {
	if updater, ok := repo.(repository.ConditionalOrderStatusUpdater); ok && len(expectedStatuses) > 0 {
		return updater.UpdateOrderIfStatus(ctx, order, expectedStatuses...)
	}
	return repo.UpdateOrder(ctx, order)
}

type CancelOrderUsecase struct {
	orderRepo    repository.OrderRepository
	productRepo  repository.ProductRepository
	notifService service.NotificationService
	txManager    repository.TxManager
	uow          repository.UnitOfWork
}

// NewCancelOrderUsecase crée une nouvelle instance
func NewCancelOrderUsecase(
	orderRepo repository.OrderRepository,
	productRepo repository.ProductRepository,
	notifService service.NotificationService,
	txManager repository.TxManager,
) *CancelOrderUsecase {
	return &CancelOrderUsecase{
		orderRepo:    orderRepo,
		productRepo:  productRepo,
		notifService: notifService,
		txManager:    txManager,
	}
}

// WithUnitOfWork configure l'UnitOfWork optionnelle pour les transactions contextuelles.
func (uc *CancelOrderUsecase) WithUnitOfWork(uow repository.UnitOfWork) *CancelOrderUsecase {
	uc.uow = uow
	return uc
}

// Execute annule une commande
func (uc *CancelOrderUsecase) Execute(ctx context.Context, orderID string) (*entity.Order, error) {
	logger := zerolog.Ctx(ctx)

	// 1. Récupérer le shop du contexte
	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}

	logger.Info().
		Str("order_id", orderID).
		Str("shop_id", shop.ID.String()).
		Msg("Cancelling order")

	var order *entity.Order
	if uc.uow != nil {
		err = uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			var err error
			order, err = uc.orderRepo.FindByID(txCtx, orderID)
			if err != nil {
				return fmt.Errorf("failed to find order: %w", err)
			}

			if !order.CanTransitionTo(entity.OrderStatusCancelled) {
				return fmt.Errorf("invalid status transition from %s", order.Status)
			}

			originalStatus := order.Status
			isCashOnDelivery := order.IsCashOnDelivery()
			wasPendingConfirmation := originalStatus == string(entity.OrderStatusPendingConfirmation)

			if err = order.MarkCancelled(); err != nil {
				return fmt.Errorf("failed to mark cancelled: %w", err)
			}

			if err = updateOrderWithStatusGuard(txCtx, uc.orderRepo, order, entity.OrderStatus(originalStatus)); err != nil {
				return fmt.Errorf("failed to update order: %w", err)
			}

			if isCashOnDelivery && wasPendingConfirmation {
				logger.Info().
					Str("order_id", order.ID).
					Str("original_status", originalStatus).
					Msg("Restoring stock for cancelled cash order")

				if err := restoreCancelledOrderStock(txCtx, uc.productRepo, order.Items, logger); err != nil {
					return err
				}
			} else {
				logger.Debug().
					Str("order_id", order.ID).
					Bool("is_cash", isCashOnDelivery).
					Bool("was_pending", wasPendingConfirmation).
					Str("original_status", originalStatus).
					Msg("No stock restoration needed")
			}

			return nil
		})
		if err != nil {
			return nil, err
		}
	} else {
		// 2. Démarrer une transaction
		tx, err := uc.txManager.BeginTx(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to start transaction: %w", err)
		}
		defer func() {
			if err != nil {
				_ = tx.Rollback()
			}
		}()

		// 3. Attacher les repositories à la transaction
		orderRepoTx := uc.orderRepo.WithTX(tx)
		productRepoTx := uc.productRepo.WithTX(tx)

		// 4. Récupérer la commande
		order, err = orderRepoTx.FindByID(ctx, orderID)
		if err != nil {
			return nil, fmt.Errorf("failed to find order: %w", err)
		}

		// 5. Vérifier la transition autorisée
		if !order.CanTransitionTo(entity.OrderStatusCancelled) {
			return nil, fmt.Errorf("invalid status transition from %s", order.Status)
		}

		// 🆕 6. SAUVEGARDER l'état AVANT modification pour savoir si réincrémentation est nécessaire
		originalStatus := order.Status
		isCashOnDelivery := order.IsCashOnDelivery()
		wasPendingConfirmation := originalStatus == string(entity.OrderStatusPendingConfirmation)

		// 7. Marquer comme annulée
		if err = order.MarkCancelled(); err != nil {
			return nil, fmt.Errorf("failed to mark cancelled: %w", err)
		}

		// 8. Mettre à jour en base
		if err = updateOrderWithStatusGuard(ctx, orderRepoTx, order, entity.OrderStatus(originalStatus)); err != nil {
			return nil, fmt.Errorf("failed to update order: %w", err)
		}

		// 🆕 9. Réincrémentation du stock si commande cash en pending_confirmation
		// (utilisation des variables sauvegardées, pas de l'état modifié)
		if isCashOnDelivery && wasPendingConfirmation {
			logger.Info().
				Str("order_id", order.ID).
				Str("original_status", originalStatus).
				Msg("Restoring stock for cancelled cash order")

			if err = restoreCancelledOrderStock(ctx, productRepoTx, order.Items, logger); err != nil {
				return nil, err
			}
		} else {
			logger.Debug().
				Str("order_id", order.ID).
				Bool("is_cash", isCashOnDelivery).
				Bool("was_pending", wasPendingConfirmation).
				Str("original_status", originalStatus).
				Msg("No stock restoration needed")
		}

		// 10. Commit
		if err = tx.Commit(); err != nil {
			return nil, fmt.Errorf("failed to commit transaction: %w", err)
		}
	}

	logger.Info().
		Str("order_id", order.ID).
		Str("status", order.Status).
		Msg("Order cancelled successfully")

	return order, nil
}

// restoreCancelledOrderStock restaure le stock des produits dans un ordre déterministe
// (trié par ProductID croissant) afin d'éviter les deadlocks, en utilisant IncrementStockAtomic
// lorsque le repository implémente repository.AtomicStockRestorerRepository.
func restoreCancelledOrderStock(
	ctx context.Context,
	productRepo repository.ProductRepository,
	items []*entity.OrderItem,
	logger *zerolog.Logger,
) error {
	sortedItems := make([]*entity.OrderItem, len(items))
	copy(sortedItems, items)
	sort.Slice(sortedItems, func(i, j int) bool {
		return sortedItems[i].ProductID < sortedItems[j].ProductID
	})

	restorer, hasAtomic := productRepo.(repository.AtomicStockRestorerRepository)
	for _, item := range sortedItems {
		var newStock int
		var err error
		if hasAtomic {
			newStock, err = restorer.IncrementStockAtomic(ctx, item.ProductID, item.Quantity)
			if err != nil {
				return fmt.Errorf("failed to restore stock for product %s: %w", item.ProductID, err)
			}
		} else {
			product, err := productRepo.FindByID(ctx, item.ProductID)
			if err != nil {
				return fmt.Errorf("failed to find product %s: %w", item.ProductID, err)
			}
			product.Stock += item.Quantity
			if _, err = productRepo.Update(ctx, product); err != nil {
				return fmt.Errorf("failed to update product %s: %w", item.ProductID, err)
			}
			newStock = product.Stock
		}
		logger.Info().
			Str("product_id", item.ProductID).
			Int("quantity_restored", item.Quantity).
			Int("new_stock", newStock).
			Msg("✅ Stock restored on cancellation")
	}

	return nil
}
