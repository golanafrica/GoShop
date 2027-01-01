package installmentusecase

import (
	"context"
	"fmt"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
)

// ReleaseResponse est défini ici pour que le handler puisse l'utiliser
type ReleaseResponse struct {
	NetMerchantCents int64 `json:"net_merchant_cents"`
	CommissionCents  int64 `json:"commission_cents"`
	SweptCents       int64 `json:"swept_cents,omitempty"`
	DebtCentsAfter   int64 `json:"debt_cents_after,omitempty"`
	BalanceCents     int64 `json:"balance_cents,omitempty"`
	AvailableCents   int64 `json:"available_cents,omitempty"`
}

type ReleaseEscrowFundsUsecase struct {
	txManager             repository.TxManager
	uow                   repository.UnitOfWork
	orderRepo             repository.OrderRepository
	walletRepo            repository.MerchantWalletRepository
	txnRepo               repository.WalletTransactionRepository // commission_debit + debt_sweep
	commissionRateRepo    repository.CommissionRateRepository
	installmentRepo       repository.OrderInstallmentRepository
	escrowReservationRepo repository.InstallmentEscrowReservationRepository
	disputeRepo           repository.DisputeRepository
	refundGuard           repository.InstallmentRefundGuard
}

func NewReleaseEscrowFundsUsecase(
	txManager repository.TxManager,
	orderRepo repository.OrderRepository,
	walletRepo repository.MerchantWalletRepository,
	commissionRateRepo repository.CommissionRateRepository,
) *ReleaseEscrowFundsUsecase {
	return &ReleaseEscrowFundsUsecase{
		txManager:          txManager,
		orderRepo:          orderRepo,
		walletRepo:         walletRepo,
		commissionRateRepo: commissionRateRepo,
	}
}

// WithUnitOfWork configure l'exécution transactionnelle via UnitOfWork.WithinTx.
func (uc *ReleaseEscrowFundsUsecase) WithUnitOfWork(uow repository.UnitOfWork) *ReleaseEscrowFundsUsecase {
	uc.uow = uow
	return uc
}

// WithTxnRepo injecte le repo ledger (optionnel).
func (uc *ReleaseEscrowFundsUsecase) WithTxnRepo(r repository.WalletTransactionRepository) *ReleaseEscrowFundsUsecase {
	uc.txnRepo = r
	return uc
}

// WithInstallmentRepo injecte le repo des tranches de paiement.
func (uc *ReleaseEscrowFundsUsecase) WithInstallmentRepo(r repository.OrderInstallmentRepository) *ReleaseEscrowFundsUsecase {
	uc.installmentRepo = r
	return uc
}

// WithEscrowReservationRepo injecte le repo de réservation escrow par commande.
func (uc *ReleaseEscrowFundsUsecase) WithEscrowReservationRepo(r repository.InstallmentEscrowReservationRepository) *ReleaseEscrowFundsUsecase {
	uc.escrowReservationRepo = r
	return uc
}

// WithDisputeRepo injecte le repo des litiges.
func (uc *ReleaseEscrowFundsUsecase) WithDisputeRepo(r repository.DisputeRepository) *ReleaseEscrowFundsUsecase {
	uc.disputeRepo = r
	return uc
}

// WithRefundGuard injecte le guard de remboursement pour les libérations installment.
func (uc *ReleaseEscrowFundsUsecase) WithRefundGuard(g repository.InstallmentRefundGuard) *ReleaseEscrowFundsUsecase {
	uc.refundGuard = g
	return uc
}
func lockOrderForUpdate(ctx context.Context, orderRepo repository.OrderRepository, orderID string) (*entity.Order, error) {
	if locker, ok := interface{}(orderRepo).(repository.OrderLockingReader); ok {
		return locker.FindByIDForUpdate(ctx, orderID)
	}
	return orderRepo.FindByID(ctx, orderID)
}


func (uc *ReleaseEscrowFundsUsecase) validateAndClaimOrderEscrow(ctx context.Context, installmentRepo repository.OrderInstallmentRepository, escrowReservationRepo repository.InstallmentEscrowReservationRepository, disputeRepo repository.DisputeRepository, refundGuard repository.InstallmentRefundGuard, order *entity.Order, orderID string, shopUUID uuid.UUID, totalCents int64) error {
	if installmentRepo != nil {
		installments, err := installmentRepo.GetByOrderID(ctx, orderID)
		if err != nil {
			return fmt.Errorf("échec de la récupération des tranches pour la commande %s: %w", orderID, err)
		}
		if len(installments) == 0 {
			return fmt.Errorf("aucune tranche trouvée pour la commande %s", orderID)
		}
		var paidSum int64
		for _, inst := range installments {
			if inst.Status != entity.InstallmentPaid {
				return fmt.Errorf("la tranche %d de la commande %s n'est pas payée (statut: %s)", inst.TrancheNumber, orderID, inst.Status)
			}
			paidSum += inst.AmountCents
		}
		if paidSum < totalCents {
			return fmt.Errorf("montant payé des tranches insuffisant pour la commande %s: payé %d, attendu %d", orderID, paidSum, totalCents)
		}
	}

	var orderUUID uuid.UUID
	if disputeRepo != nil || refundGuard != nil || escrowReservationRepo != nil {
		var err error
		orderUUID, err = uuid.Parse(orderID)
		if err != nil {
			return fmt.Errorf("order_id invalide: %w", err)
		}
	}

	if disputeRepo != nil {
		hasDispute, err := disputeRepo.ExistsByOrderID(ctx, orderUUID)
		if err != nil {
			return fmt.Errorf("échec de la vérification de litige pour la commande %s: %w", orderID, err)
		}
		if hasDispute {
			return fmt.Errorf("%w: order=%s", repository.ErrInstallmentReleaseBlockedByDispute, orderID)
		}
	}

	if refundGuard != nil {
		hasRefund, err := refundGuard.HasBlockingRefundForOrder(ctx, orderUUID)
		if err != nil {
			return fmt.Errorf("échec de la vérification de remboursement pour la commande %s: %w", orderID, err)
		}
		if hasRefund {
			return fmt.Errorf("%w: order=%s", repository.ErrInstallmentReleaseBlockedByRefund, orderID)
		}
	}

	if escrowReservationRepo != nil {
		if err := escrowReservationRepo.ClaimRelease(ctx, orderUUID, shopUUID, totalCents); err != nil {
			return fmt.Errorf("échec du claim escrow pour la commande %s: %w", orderID, err)
		}
	}

	return nil
}

// Execute libère le held installment, prélève la commission plateforme,
// puis applique un debt sweep sur le disponible (balance - held).
//
// Modèle :
//  1. ReleaseHeld(total)     → held ↓, disponible ↑ (balance inchangée)
//  2. Balance -= commission  → part plateforme + ledger commission_debit
//  3. Sweep dette            → min(debt, available) + ledger debt_sweep si swept > 0
//
// Pas de CreditWithDebtSweep ici : les fonds sont déjà dans balance (held).
func (uc *ReleaseEscrowFundsUsecase) Execute(ctx context.Context, orderID string) (*ReleaseResponse, error) {
	if uc.uow != nil {
		var resp *ReleaseResponse
		err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			order, err := lockOrderForUpdate(txCtx, uc.orderRepo, orderID)
			if err != nil {
				return fmt.Errorf("commande introuvable: %w", err)
			}
			if shop, err := tenant.FromContext(txCtx); err == nil && shop != nil && shop.ID.String() != order.ShopID {
				return fmt.Errorf("accès refusé: la commande %s n'appartient pas au marchand courant", orderID)
			}
			if entity.OrderStatus(order.Status) != entity.OrderStatusDelivered {
				return fmt.Errorf("impossible de libérer les fonds pour une commande en statut %s (statut requis: %s)", order.Status, entity.OrderStatusDelivered)
			}
			shopID := order.ShopID
			shopUUID, err := uuid.Parse(shopID)
			if err != nil {
				return fmt.Errorf("shop_id invalide sur la commande %s: %w", orderID, err)
			}

			commissionRateBps := 500
			if uc.commissionRateRepo != nil {
				rate, err := uc.commissionRateRepo.FindByShopAndType(txCtx, shopID, "installment")
				if err == nil && rate != nil && rate.IsActive {
					commissionRateBps = rate.RateBps
					log.Info().Str("shop_id", shopID).Int("rate_bps", commissionRateBps).Msg("Using dynamic commission rate for installment release")
				} else {
					log.Warn().Err(err).Str("shop_id", shopID).Int("fallback_bps", commissionRateBps).Msg("No active commission rate found, using audited fallback (5%)")
				}
			}

			totalCents := order.TotalCents
			if totalCents <= 0 {
				return fmt.Errorf("montant commande invalide: %d", totalCents)
			}
			if err := uc.validateAndClaimOrderEscrow(txCtx, uc.installmentRepo, uc.escrowReservationRepo, uc.disputeRepo, uc.refundGuard, order, orderID, shopUUID, totalCents); err != nil {
				return err
			}
			commissionCents := (totalCents * int64(commissionRateBps)) / 10000
			if commissionCents < 0 {
				commissionCents = 0
			}
			if commissionCents > totalCents {
				commissionCents = totalCents
			}
			netMerchantCents := totalCents - commissionCents

			wallet, err := uc.walletRepo.FindByShopIDForUpdate(txCtx, shopUUID)
			if err != nil {
				return fmt.Errorf("portefeuille marchand introuvable: %w", err)
			}

			if wallet.HeldCents < totalCents {
				return fmt.Errorf(
					"fonds séquestrés insuffisants: attendu %d, disponible %d",
					totalCents, wallet.HeldCents,
				)
			}

			if err := wallet.ReleaseHeld(totalCents); err != nil {
				return fmt.Errorf("échec de la libération du séquestre: %w", err)
			}

			if commissionCents > 0 {
				if wallet.BalanceCents < commissionCents {
					return fmt.Errorf(
						"solde insuffisant pour commission: balance=%d commission=%d",
						wallet.BalanceCents, commissionCents,
					)
				}
				covered, err := wallet.DebitCommission(commissionCents)
				if err != nil {
					return fmt.Errorf("commission: %w", err)
				}
				if !covered {
					return fmt.Errorf("solde non réservé insuffisant pour commission")
				}
			}

			var swept int64
			if wallet.DebtCents > 0 {
				available := wallet.AvailableCents()
				if available < 0 {
					available = 0
				}
				swept = wallet.DebtCents
				if available < swept {
					swept = available
				}
				if swept > 0 {
					wallet.DebtCents -= swept
					wallet.BalanceCents -= swept
					if wallet.DebtCents < 0 {
						wallet.DebtCents = 0
					}
				}
			}

			wallet.UpdatedAt = time.Now().UTC()

			if err := uc.walletRepo.Update(txCtx, wallet); err != nil {
				return fmt.Errorf("échec de la mise à jour du portefeuille après libération: %w", err)
			}

			if uc.txnRepo != nil {
				if commissionCents > 0 {
					refType := "installment_release"
					refID := orderID
					desc := fmt.Sprintf(
						"Platform commission on installment release order=%s total=%d rate_bps=%d",
						orderID, totalCents, commissionRateBps,
					)
					balanceAfterCommission := wallet.BalanceCents + swept
					commTxn := &entity.WalletTransaction{
						ID:                uuid.New().String(),
						ShopID:            shopUUID,
						TransactionType:   entity.WalletTxCommissionDebit,
						AmountCents:       -commissionCents,
						BalanceAfterCents: balanceAfterCommission,
						ReferenceType:     &refType,
						ReferenceID:       &refID,
						Description:       &desc,
						Status:            entity.WalletTxCompleted,
					}
					if err := uc.txnRepo.Create(txCtx, commTxn); err != nil {
						return fmt.Errorf("failed to create commission_debit transaction: %w", err)
					}
				}

				if swept > 0 {
					sweepRefType := "debt_sweep"
					sweepRefID := orderID
					sweepDesc := fmt.Sprintf(
						"Debt sweep on installment release order=%s total=%d commission=%d swept=%d",
						orderID, totalCents, commissionCents, swept,
					)
					sweepTxn := &entity.WalletTransaction{
						ID:                uuid.New().String(),
						ShopID:            shopUUID,
						TransactionType:   entity.WalletTxDebtSweep,
						AmountCents:       -swept,
						BalanceAfterCents: wallet.BalanceCents,
						ReferenceType:     &sweepRefType,
						ReferenceID:       &sweepRefID,
						Description:       &sweepDesc,
						Status:            entity.WalletTxCompleted,
					}
					if err := uc.txnRepo.Create(txCtx, sweepTxn); err != nil {
						return fmt.Errorf("failed to create debt_sweep transaction: %w", err)
					}
				}
			}

			log.Info().
				Str("order_id", orderID).
				Str("shop_id", shopID).
				Int64("total_cents", totalCents).
				Int64("commission_cents", commissionCents).
				Int64("net_cents", netMerchantCents).
				Int64("swept_cents", swept).
				Int64("balance_cents", wallet.BalanceCents).
				Int64("held_cents", wallet.HeldCents).
				Int64("debt_cents", wallet.DebtCents).
				Int64("available_cents", wallet.AvailableCents()).
				Msg("Installment escrow released (commission_debit + debt sweep if any)")

			resp = &ReleaseResponse{
				NetMerchantCents: netMerchantCents,
				CommissionCents:  commissionCents,
				SweptCents:       swept,
				DebtCentsAfter:   wallet.DebtCents,
				BalanceCents:     wallet.BalanceCents,
				AvailableCents:   wallet.AvailableCents(),
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return resp, nil
	}

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 1. Commande → shopID + montant
	orderRepoTx := uc.orderRepo.WithTX(tx)
		order, err := lockOrderForUpdate(ctx, orderRepoTx, orderID)
	if err != nil {
		return nil, fmt.Errorf("commande introuvable: %w", err)
	}
	if shop, err := tenant.FromContext(ctx); err == nil && shop != nil && shop.ID.String() != order.ShopID {
		return nil, fmt.Errorf("accès refusé: la commande %s n'appartient pas au marchand courant", orderID)
	}
	if entity.OrderStatus(order.Status) != entity.OrderStatusDelivered {
		return nil, fmt.Errorf("impossible de libérer les fonds pour une commande en statut %s (statut requis: %s)", order.Status, entity.OrderStatusDelivered)
	}
	shopID := order.ShopID
	shopUUID, err := uuid.Parse(shopID)
	if err != nil {
		return nil, fmt.Errorf("shop_id invalide sur la commande %s: %w", orderID, err)
	}

	// 2. 🛡 P1 FIX : Taux commission dynamique via commissionRateRepo
	// Fallback audité à 5% (500 bps) si le repo est indisponible ou aucun taux actif n'est trouvé.
	commissionRateBps := 500
	if uc.commissionRateRepo != nil {
		// Remplacez "installment" par la constante exacte de votre entité (ex: entity.TransactionTypeInstallment)
		commissionRateRepoTx := uc.commissionRateRepo
		if withTX, ok := interface{}(uc.commissionRateRepo).(interface {
			WithTX(tx repository.Tx) repository.CommissionRateRepository
		}); ok {
			commissionRateRepoTx = withTX.WithTX(tx)
		}
			rate, err := commissionRateRepoTx.FindByShopAndType(ctx, shopID, "installment")
		if err == nil && rate != nil && rate.IsActive {
			commissionRateBps = rate.RateBps
			log.Info().Str("shop_id", shopID).Int("rate_bps", commissionRateBps).Msg("Using dynamic commission rate for installment release")
		} else {
			log.Warn().Err(err).Str("shop_id", shopID).Int("fallback_bps", commissionRateBps).Msg("No active commission rate found, using audited fallback (5%)")
		}
	}

	// 3. Calculs
	totalCents := order.TotalCents
	if totalCents <= 0 {
		return nil, fmt.Errorf("montant commande invalide: %d", totalCents)
	}
	escrowReservationRepoTx := uc.escrowReservationRepo
	if uc.escrowReservationRepo != nil {
		if withTX, ok := interface{}(uc.escrowReservationRepo).(interface {
			WithTX(tx repository.Tx) repository.InstallmentEscrowReservationRepository
		}); ok {
			escrowReservationRepoTx = withTX.WithTX(tx)
		}
	}
	disputeRepoTx := uc.disputeRepo
	if disputeRepoTx != nil {
		disputeRepoTx = disputeRepoTx.WithTX(tx)
	}
	installmentRepoTx := uc.installmentRepo
	if uc.installmentRepo != nil {
		if withTX, ok := interface{}(uc.installmentRepo).(interface {
			WithTX(tx repository.Tx) repository.OrderInstallmentRepository
		}); ok {
			installmentRepoTx = withTX.WithTX(tx)
		}
	}
	refundGuardTx := uc.refundGuard
	if uc.refundGuard != nil {
		if withTX, ok := interface{}(uc.refundGuard).(interface {
			WithTX(repository.Tx) repository.InstallmentRefundGuard
		}); ok {
			refundGuardTx = withTX.WithTX(tx)
		} else if payRepo, ok := interface{}(uc.refundGuard).(repository.PaymentRepository); ok {
			if rg, ok := interface{}(payRepo.WithTX(tx)).(repository.InstallmentRefundGuard); ok {
				refundGuardTx = rg
			}
		}
	}
	
	if err := uc.validateAndClaimOrderEscrow(ctx, installmentRepoTx, escrowReservationRepoTx, disputeRepoTx, refundGuardTx, order, orderID, shopUUID, totalCents); err != nil {
		return nil, err
	}
	commissionCents := (totalCents * int64(commissionRateBps)) / 10000
	if commissionCents < 0 {
		commissionCents = 0
	}
	if commissionCents > totalCents {
		commissionCents = totalCents
	}
	netMerchantCents := totalCents - commissionCents

	// 4. Wallet FOR UPDATE (même TX)
	walletRepoTx := uc.walletRepo
	if withTX, ok := interface{}(uc.walletRepo).(interface {
		WithTX(tx repository.Tx) repository.MerchantWalletRepository
	}); ok {
		walletRepoTx = withTX.WithTX(tx)
	}

	wallet, err := walletRepoTx.FindByShopIDForUpdate(ctx, shopUUID)
	if err != nil {
		return nil, fmt.Errorf("portefeuille marchand introuvable: %w", err)
	}

	if wallet.HeldCents < totalCents {
		return nil, fmt.Errorf(
			"fonds séquestrés insuffisants: attendu %d, disponible %d",
			totalCents, wallet.HeldCents,
		)
	}

	// 5. Libérer le held (disponible augmente de totalCents)
	if err := wallet.ReleaseHeld(totalCents); err != nil {
		return nil, fmt.Errorf("échec de la libération du séquestre: %w", err)
	}

	// 6. Commission plateforme sur le balance
	if commissionCents > 0 {
		if wallet.BalanceCents < commissionCents {
			return nil, fmt.Errorf(
				"solde insuffisant pour commission: balance=%d commission=%d",
				wallet.BalanceCents, commissionCents,
			)
		}
		covered, err := wallet.DebitCommission(commissionCents)
		if err != nil {
			return nil, fmt.Errorf("commission: %w", err)
		}
		if !covered {
			return nil, fmt.Errorf("solde non réservé insuffisant pour commission")
		}
	}

	// 7. Debt sweep sur le disponible (après commission)
	var swept int64
	if wallet.DebtCents > 0 {
		available := wallet.AvailableCents()
		if available < 0 {
			available = 0
		}
		swept = wallet.DebtCents
		if available < swept {
			swept = available
		}
		if swept > 0 {
			wallet.DebtCents -= swept
			wallet.BalanceCents -= swept
			if wallet.DebtCents < 0 {
				wallet.DebtCents = 0
			}
		}
	}

	wallet.UpdatedAt = time.Now().UTC()

	if err := walletRepoTx.Update(ctx, wallet); err != nil {
		return nil, fmt.Errorf("échec de la mise à jour du portefeuille après libération: %w", err)
	}

	// 8. Audit ledger : commission_debit puis debt_sweep
	if uc.txnRepo != nil {
		txnRepoTx := uc.txnRepo
		if withTX, ok := interface{}(uc.txnRepo).(interface {
			WithTX(tx repository.Tx) repository.WalletTransactionRepository
		}); ok {
			txnRepoTx = withTX.WithTX(tx)
		}

		if commissionCents > 0 {
			refType := "installment_release"
			refID := orderID
			desc := fmt.Sprintf(
				"Platform commission on installment release order=%s total=%d rate_bps=%d",
				orderID, totalCents, commissionRateBps,
			)
			// Solde juste après commission (avant sweep)
			balanceAfterCommission := wallet.BalanceCents + swept
			commTxn := &entity.WalletTransaction{
				ID:                uuid.New().String(),
				ShopID:            shopUUID,
				TransactionType:   entity.WalletTxCommissionDebit,
				AmountCents:       -commissionCents,
				BalanceAfterCents: balanceAfterCommission,
				ReferenceType:     &refType,
				ReferenceID:       &refID,
				Description:       &desc,
				Status:            entity.WalletTxCompleted,
			}
			if err := txnRepoTx.Create(ctx, commTxn); err != nil {
				return nil, fmt.Errorf("failed to create commission_debit transaction: %w", err)
			}
		}

		if swept > 0 {
			sweepRefType := "debt_sweep"
			sweepRefID := orderID
			sweepDesc := fmt.Sprintf(
				"Debt sweep on installment release order=%s total=%d commission=%d swept=%d",
				orderID, totalCents, commissionCents, swept,
			)
			sweepTxn := &entity.WalletTransaction{
				ID:                uuid.New().String(),
				ShopID:            shopUUID,
				TransactionType:   entity.WalletTxDebtSweep,
				AmountCents:       -swept,
				BalanceAfterCents: wallet.BalanceCents,
				ReferenceType:     &sweepRefType,
				ReferenceID:       &sweepRefID,
				Description:       &sweepDesc,
				Status:            entity.WalletTxCompleted,
			}
			if err := txnRepoTx.Create(ctx, sweepTxn); err != nil {
				return nil, fmt.Errorf("failed to create debt_sweep transaction: %w", err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("échec du commit de la libération des fonds: %w", err)
	}

	log.Info().
		Str("order_id", orderID).
		Str("shop_id", shopID).
		Int64("total_cents", totalCents).
		Int64("commission_cents", commissionCents).
		Int64("net_cents", netMerchantCents).
		Int64("swept_cents", swept).
		Int64("balance_cents", wallet.BalanceCents).
		Int64("held_cents", wallet.HeldCents).
		Int64("debt_cents", wallet.DebtCents).
		Int64("available_cents", wallet.AvailableCents()).
		Msg("Installment escrow released (commission_debit + debt sweep if any)")

	return &ReleaseResponse{
		NetMerchantCents: netMerchantCents,
		CommissionCents:  commissionCents,
		SweptCents:       swept,
		DebtCentsAfter:   wallet.DebtCents,
		BalanceCents:     wallet.BalanceCents,
		AvailableCents:   wallet.AvailableCents(),
	}, nil
}
// ReleaseInstallmentEscrow libère les fonds séquestrés d'une commande échelonnée (utilisé lors de la résolution d'un litige merchant_wins).
func (uc *ReleaseEscrowFundsUsecase) ReleaseInstallmentEscrow(ctx context.Context, orderID string) error {
	_, err := uc.Execute(ctx, orderID)
	return err
}
