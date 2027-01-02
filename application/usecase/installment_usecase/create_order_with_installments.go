package installmentusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
)

type CreateInstallmentOrderUsecase struct {
	txManager             repository.TxManager
	uow                   repository.UnitOfWork
	orderRepo             repository.OrderRepository
	planRepo              repository.InstallmentPlanRepository
	customerRepo          repository.CustomerRepositoryInterface
	scoreRepo             repository.CustomerReliabilityScoreRepository
	installmentRepo       repository.OrderInstallmentRepository
	minTrancheAmountCents int64
}

func NewCreateInstallmentOrderUsecase(
	txManager repository.TxManager,
	orderRepo repository.OrderRepository,
	planRepo repository.InstallmentPlanRepository,
	customerRepo repository.CustomerRepositoryInterface,
	scoreRepo repository.CustomerReliabilityScoreRepository,
	installmentRepo repository.OrderInstallmentRepository,
) *CreateInstallmentOrderUsecase {
	return &CreateInstallmentOrderUsecase{
		txManager:       txManager,
		orderRepo:       orderRepo,
		planRepo:        planRepo,
		customerRepo:    customerRepo,
		scoreRepo:       scoreRepo,
		installmentRepo: installmentRepo,
	}
}

// WithUnitOfWork configure l'exécution transactionnelle via UnitOfWork.WithinTx.
func (uc *CreateInstallmentOrderUsecase) WithUnitOfWork(uow repository.UnitOfWork) *CreateInstallmentOrderUsecase {
	uc.uow = uow
	return uc
}

// WithMinTrancheAmountCents configure le montant minimum encaissable (en centimes FCFA) par tranche.
func (uc *CreateInstallmentOrderUsecase) WithMinTrancheAmountCents(minCents int64) *CreateInstallmentOrderUsecase {
	uc.minTrancheAmountCents = minCents
	return uc
}

func resolveInstallmentReleaseDelayDays(planDelay int) (int, error) {
	if planDelay == 0 {
		return entity.DefaultInstallmentReleaseDelayDays, nil
	}
	if planDelay < entity.MinInstallmentReleaseDelayDays || planDelay > entity.MaxInstallmentReleaseDelayDays {
		return 0, fmt.Errorf("délai de libération échelonnée invalide: %d jours (autorisé: %d-%d)", planDelay, entity.MinInstallmentReleaseDelayDays, entity.MaxInstallmentReleaseDelayDays)
	}
	return planDelay, nil
}

func (uc *CreateInstallmentOrderUsecase) validateInstallmentAmounts(amounts []int64) error {
	if len(amounts) == 0 {
		return fmt.Errorf("aucune tranche calculée pour le plan")
	}
	for i, amt := range amounts {
		if err := entity.ValidateFCFAEncashableAmount(amt, uc.minTrancheAmountCents); err != nil {
			return fmt.Errorf("tranche %d invalide: %w", i+1, err)
		}
	}
	return nil
}

// Execute crée la commande ET les tranches de manière atomique.
func (uc *CreateInstallmentOrderUsecase) Execute(ctx context.Context, shopID, customerID string, totalCents int64, items []*entity.OrderItem) (*entity.Order, error) {
	if _, err := uuid.Parse(shopID); err != nil {
		return nil, fmt.Errorf("identifiant boutique invalide: %w", err)
	}
	if totalCents <= 0 {
		return nil, fmt.Errorf("montant commande invalide: %d", totalCents)
	}
	if len(items) == 0 {
		return nil, errors.New("au moins un article est requis")
	}

	if uc.uow != nil {
		var createdOrder *entity.Order
		err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			order := &entity.Order{
				ID:            uuid.New().String(),
				ShopID:        shopID,
				CustomerID:    customerID,
				TotalCents:    totalCents,
				Status:        string(entity.OrderStatusPending),
				PaymentMethod: "mobile_money",
				CreatedAt:     time.Now().UTC(),
				UpdatedAt:     time.Now().UTC(),
				Items:         items,
			}

			productID := items[0].ProductID
			plan, err := uc.planRepo.GetByProductID(txCtx, productID)
			if err != nil {
				return fmt.Errorf("erreur lors de la vérification du plan: %w", err)
			}

			if plan == nil || !plan.IsActive {
				res, err := uc.orderRepo.Create(txCtx, order)
				if err != nil {
					return fmt.Errorf("failed to create order: %w", err)
				}
				createdOrder = res
				return nil
			}

			score, err := uc.scoreRepo.FindByCustomerID(txCtx, customerID)
			if err != nil {
				return fmt.Errorf("failed to check customer reliability score: %w", err)
			}
			if score == nil {
				score = entity.NewCustomerReliabilityScore(customerID)
			}

			maxInstallments := score.GetMaxInstallments()
			if maxInstallments > 0 && plan.NbTranches > maxInstallments {
				return fmt.Errorf("accès refusé : votre niveau de fiabilité (%s) est limité à %d tranches maximum. Vous avez demandé %d tranches",
					score.Tier, maxInstallments, plan.NbTranches)
			}

			amounts := entity.CalculateInstallmentAmount(totalCents, plan.NbTranches)
			if err := uc.validateInstallmentAmounts(amounts); err != nil {
				return err
			}

			delayDays, err := resolveInstallmentReleaseDelayDays(plan.InstallmentReleaseDelayDays)
			if err != nil {
				return err
			}
			order.DeliveryZoneID = plan.DeliveryZoneID
			order.InstallmentReleaseDelayDays = delayDays

			res, err := uc.orderRepo.Create(txCtx, order)
			if err != nil {
				return fmt.Errorf("failed to create order: %w", err)
			}
			createdOrder = res
			orderID := createdOrder.ID

			dueDates := entity.CalculateDueDates(time.Now().UTC(), plan.NbTranches, plan.DelaiJours)

			var installments []*entity.OrderInstallment
			for i := 0; i < plan.NbTranches; i++ {
				inst := entity.NewOrderInstallment(orderID, i+1, amounts[i], dueDates[i])
				installments = append(installments, inst)
			}

			if err := uc.installmentRepo.CreateBatch(txCtx, installments); err != nil {
				return fmt.Errorf("échec de la création des tranches: %w", err)
			}

			log.Info().Str("order_id", orderID).Int("tranches", plan.NbTranches).Msg("Installment order created successfully")
			return nil
		})
		if err != nil {
			return nil, err
		}
		return createdOrder, nil
	}

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}

	// 🛡 ROLLBACK ROBUSTE : Ignore l'erreur normale sql.ErrTxDone si le Commit a déjà réussi
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			log.Error().Err(err).Msg("unexpected error during transaction rollback")
		}
	}()

	orderRepoTx := uc.orderRepo
	if withTX, ok := interface{}(uc.orderRepo).(interface {
		WithTX(tx repository.Tx) repository.OrderRepository
	}); ok {
		orderRepoTx = withTX.WithTX(tx)
	}

	installmentRepoTx := uc.installmentRepo
	if withTX, ok := interface{}(uc.installmentRepo).(interface {
		WithTX(tx repository.Tx) repository.OrderInstallmentRepository
	}); ok {
		installmentRepoTx = withTX.WithTX(tx)
	}

	// 1. Initialiser la commande
	order := &entity.Order{
		ID:            uuid.New().String(),
		ShopID:        shopID,
		CustomerID:    customerID,
		TotalCents:    totalCents,
		Status:        string(entity.OrderStatusPending),
		PaymentMethod: "mobile_money",
		CreatedAt:     time.Now().UTC(),
		UpdatedAt:     time.Now().UTC(),
		Items:         items,
	}

	// 2. Vérifier si un plan en tranches est actif pour le premier produit
	productID := items[0].ProductID
	plan, err := uc.planRepo.GetByProductID(ctx, productID)
	if err != nil {
		return nil, fmt.Errorf("erreur lors de la vérification du plan: %w", err)
	}

	if plan == nil || !plan.IsActive {
		// Pas de plan en tranches, on crée et commit juste la commande classique
		createdOrder, err := orderRepoTx.Create(ctx, order)
		if err != nil {
			return nil, fmt.Errorf("failed to create order: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("failed to commit transaction: %w", err)
		}
		return createdOrder, nil
	}

	// 🆕 VÉRIFICATION DU SCORE DE FIABILITÉ
	score, err := uc.scoreRepo.FindByCustomerID(ctx, customerID)
	if err != nil {
		return nil, fmt.Errorf("failed to check customer reliability score: %w", err)
	}

	// Si le client n'a pas encore de score, on en crée un par défaut (Bronze)
	if score == nil {
		score = entity.NewCustomerReliabilityScore(customerID)
	}

	// Vérifier la limite de tranches
	maxInstallments := score.GetMaxInstallments()
	if maxInstallments > 0 && plan.NbTranches > maxInstallments {
		return nil, fmt.Errorf("accès refusé : votre niveau de fiabilité (%s) est limité à %d tranches maximum. Vous avez demandé %d tranches",
			score.Tier, maxInstallments, plan.NbTranches)
	}

	// 3. Calculer les montants et dates des tranches
	amounts := entity.CalculateInstallmentAmount(totalCents, plan.NbTranches)
	if err := uc.validateInstallmentAmounts(amounts); err != nil {
		return nil, err
	}

	delayDays, err := resolveInstallmentReleaseDelayDays(plan.InstallmentReleaseDelayDays)
	if err != nil {
		return nil, err
	}
	// 🆕 v5.1.0 : Copier les informations de délai dynamique du plan vers la commande
	order.DeliveryZoneID = plan.DeliveryZoneID
	order.InstallmentReleaseDelayDays = delayDays

	// ✅ CORRECTION : Capturer les deux valeurs de retour (*entity.Order, error)
	createdOrder, err := orderRepoTx.Create(ctx, order)
	if err != nil {
		return nil, fmt.Errorf("failed to create order: %w", err)
	}
	orderID := createdOrder.ID

	dueDates := entity.CalculateDueDates(time.Now().UTC(), plan.NbTranches, plan.DelaiJours)

	// 4. Générer les entités OrderInstallment
	var installments []*entity.OrderInstallment
	for i := 0; i < plan.NbTranches; i++ {
		inst := entity.NewOrderInstallment(orderID, i+1, amounts[i], dueDates[i])
		installments = append(installments, inst)
	}

	// 5. Sauvegarder les tranches en batch via le repository
	if err := installmentRepoTx.CreateBatch(ctx, installments); err != nil {
		return nil, fmt.Errorf("échec de la création des tranches: %w", err)
	}

	if err := tx.Commit(); err != nil {
		log.Error().Err(err).Msg("Failed to commit installment order transaction")
		return nil, fmt.Errorf("échec du commit de la transaction: %w", err)
	}

	log.Info().Str("order_id", orderID).Int("tranches", plan.NbTranches).Msg("Installment order created successfully")
	return createdOrder, nil
}
