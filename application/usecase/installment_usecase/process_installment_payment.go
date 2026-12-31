package installmentusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/service"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
)

type ProcessInstallmentPaymentUsecase struct {
	txManager             repository.TxManager
	uow                   repository.UnitOfWork
	installmentRepo       repository.OrderInstallmentRepository
	walletRepo            repository.MerchantWalletRepository
	orderRepo             repository.OrderRepository
	escrowReservationRepo repository.InstallmentEscrowReservationRepository
	paymentRepo           repository.PaymentRepository
	allocationRepo        repository.InstallmentPaymentAllocationRepository
	requirePaymentProof   bool
	txnRepo               repository.WalletTransactionRepository
	requireLedger         bool
	notifService          service.NotificationService
}

func NewProcessInstallmentPaymentUsecase(
	txManager repository.TxManager,
	installmentRepo repository.OrderInstallmentRepository,
	walletRepo repository.MerchantWalletRepository,
	orderRepo repository.OrderRepository,
	notifService service.NotificationService,
) *ProcessInstallmentPaymentUsecase {
	return &ProcessInstallmentPaymentUsecase{
		txManager:       txManager,
		installmentRepo: installmentRepo,
		walletRepo:      walletRepo,
		orderRepo:       orderRepo,
		notifService:    notifService,
	}
}

// WithUnitOfWork configure l'exécution transactionnelle via UnitOfWork.WithinTx.
func (uc *ProcessInstallmentPaymentUsecase) WithUnitOfWork(uow repository.UnitOfWork) *ProcessInstallmentPaymentUsecase {
	uc.uow = uow
	return uc
}

// WithEscrowReservationRepo injecte le repo de réservation escrow par commande.
func (uc *ProcessInstallmentPaymentUsecase) WithEscrowReservationRepo(r repository.InstallmentEscrowReservationRepository) *ProcessInstallmentPaymentUsecase {
	uc.escrowReservationRepo = r
	return uc
}

// WithPaymentRepo injecte le repo des paiements pour la vérification de preuve.
func (uc *ProcessInstallmentPaymentUsecase) WithPaymentRepo(r repository.PaymentRepository) *ProcessInstallmentPaymentUsecase {
	uc.paymentRepo = r
	return uc
}

// WithAllocationRepo injecte le repo d'allocation des paiements de tranches.
func (uc *ProcessInstallmentPaymentUsecase) WithAllocationRepo(r repository.InstallmentPaymentAllocationRepository) *ProcessInstallmentPaymentUsecase {
	uc.allocationRepo = r
	return uc
}

// WithRequirePaymentProof active ou désactive l'exigence d'une preuve de paiement vérifiée.
func (uc *ProcessInstallmentPaymentUsecase) WithRequirePaymentProof(required bool) *ProcessInstallmentPaymentUsecase {
	uc.requirePaymentProof = required
	return uc
}

func (uc *ProcessInstallmentPaymentUsecase) WithTxnRepo(r repository.WalletTransactionRepository) *ProcessInstallmentPaymentUsecase {
	uc.txnRepo = r
	return uc
}

func (uc *ProcessInstallmentPaymentUsecase) WithRequireLedger(required bool) *ProcessInstallmentPaymentUsecase {
	uc.requireLedger = required
	return uc
}

type ProcessPaymentRequest struct {
	OrderID     string
	TrancheNum  int
	PaymentRef  string
	AmountCents int64
	ShopID      string
	PaymentID   string
	Provider    string
	Currency    string
}

func (uc *ProcessInstallmentPaymentUsecase) Execute(ctx context.Context, req ProcessPaymentRequest) error {
	shopUUID, err := uuid.Parse(req.ShopID)
	if err != nil {
		return fmt.Errorf("identifiant boutique invalide: %w", err)
	}

	if uc.uow != nil {
		allPaid := false
		alreadyPaid := false
		err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			if uc.orderRepo != nil {
				order, err := uc.orderRepo.FindByID(txCtx, req.OrderID)
				if err != nil {
					return fmt.Errorf("commande introuvable: %w", err)
				}
				if order.ShopID != req.ShopID {
					return fmt.Errorf("shop_id mismatch pour la commande %s", req.OrderID)
				}
				switch entity.OrderStatus(order.Status) {
				case entity.OrderStatusCancelled, entity.OrderStatusRejected, entity.OrderStatusExpired:
					return fmt.Errorf("impossible de payer une tranche pour une commande en statut %s", order.Status)
				}
			}

			installments, err := uc.installmentRepo.GetByOrderID(txCtx, req.OrderID)
			if err != nil {
				return fmt.Errorf("échec de la récupération des tranches: %w", err)
			}

			var targetInst *entity.OrderInstallment
			for _, inst := range installments {
				if inst.TrancheNumber == req.TrancheNum {
					targetInst = inst
					break
				}
			}

			if targetInst == nil {
				return fmt.Errorf("tranche %d introuvable pour la commande %s", req.TrancheNum, req.OrderID)
			}

			if targetInst.IsPaid() {
				if err := uc.verifyPaidTrancheIdempotency(txCtx, uc.allocationRepo, targetInst, req); err != nil {
					return err
				}
				log.Warn().Str("order_id", req.OrderID).Msg("Installment already paid (idempotent)")
				alreadyPaid = true
				return nil
			}

			if targetInst.AmountCents != req.AmountCents {
				return fmt.Errorf("montant invalide: attendu %d, reçu %d", targetInst.AmountCents, req.AmountCents)
			}

			orderUUID, err := uuid.Parse(req.OrderID)
			if err != nil {
				return fmt.Errorf("order_id invalide: %w", err)
			}

			if err := uc.verifyAndAllocatePayment(txCtx, uc.paymentRepo, uc.allocationRepo, req, orderUUID, shopUUID, targetInst.ID); err != nil {
				return err
			}

			if err := uc.installmentRepo.MarkAsPaid(txCtx, targetInst.ID, req.PaymentRef); err != nil {
				return fmt.Errorf("échec de la mise à jour de la tranche: %w", err)
			}

			wallet, err := uc.walletRepo.FindByShopIDForUpdate(txCtx, shopUUID)
			if err != nil {
				return fmt.Errorf("portefeuille marchand introuvable: %w", err)
			}

			if err := wallet.CreditAndHold(req.AmountCents); err != nil {
				return fmt.Errorf("échec du blocage des fonds en séquestre: %w", err)
			}

			if err := uc.walletRepo.Update(txCtx, wallet); err != nil {
				return fmt.Errorf("échec de la mise à jour du portefeuille: %w", err)
			}

			if uc.requireLedger && uc.txnRepo == nil {
				return errors.New("wallet transaction repository is required to credit installment")
			}
			if uc.txnRepo != nil {
				if err := recordInstallmentPrincipalTx(txCtx, uc.txnRepo, shopUUID, req.OrderID, targetInst.ID, req.TrancheNum, req.PaymentRef, req.AmountCents, wallet.BalanceCents); err != nil {
					return err
				}
			}

			if uc.escrowReservationRepo != nil {
				if err := uc.escrowReservationRepo.RecordHold(txCtx, orderUUID, shopUUID, req.AmountCents); err != nil {
					return fmt.Errorf("échec de l'enregistrement de la réservation escrow: %w", err)
				}
			}

			allPaid = true
			for _, inst := range installments {
				if inst.ID == targetInst.ID {
					continue
				}
				if !inst.IsPaid() {
					allPaid = false
					break
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if alreadyPaid {
			return nil
		}

		log.Info().Str("order_id", req.OrderID).Int("tranche", req.TrancheNum).Int64("amount", req.AmountCents).Msg("Installment paid and funds held in escrow")

		if allPaid {
			go uc.notifyMerchantAllPaid(context.Background(), req.OrderID, req.ShopID)
		}
		return nil
	}

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}

	// 🛡 ROLLBACK ROBUSTE : Ignore l'erreur normale sql.ErrTxDone si le Commit a déjà réussi
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			log.Error().Err(err).Msg("unexpected error during transaction rollback")
		}
	}()

	installmentRepoTx := uc.installmentRepo
	if withTX, ok := interface{}(uc.installmentRepo).(interface {
		WithTX(tx repository.Tx) repository.OrderInstallmentRepository
	}); ok {
		installmentRepoTx = withTX.WithTX(tx)
	}

	walletRepoTx := uc.walletRepo
	if withTX, ok := interface{}(uc.walletRepo).(interface {
		WithTX(tx repository.Tx) repository.MerchantWalletRepository
	}); ok {
		walletRepoTx = withTX.WithTX(tx)
	}

	escrowReservationRepoTx := uc.escrowReservationRepo
	if uc.escrowReservationRepo != nil {
		if withTX, ok := interface{}(uc.escrowReservationRepo).(interface {
			WithTX(tx repository.Tx) repository.InstallmentEscrowReservationRepository
		}); ok {
			escrowReservationRepoTx = withTX.WithTX(tx)
		}
	}

	allocRepoTx := uc.allocationRepo
	if txAlloc, ok := uc.allocationRepo.(interface {
		WithTX(repository.Tx) repository.InstallmentPaymentAllocationRepository
	}); ok {
		allocRepoTx = txAlloc.WithTX(tx)
	}

	if uc.orderRepo != nil {
		order, err := uc.orderRepo.FindByID(ctx, req.OrderID)
		if err != nil {
			return fmt.Errorf("commande introuvable: %w", err)
		}
		if order.ShopID != req.ShopID {
			return fmt.Errorf("shop_id mismatch pour la commande %s", req.OrderID)
		}
		switch entity.OrderStatus(order.Status) {
		case entity.OrderStatusCancelled, entity.OrderStatusRejected, entity.OrderStatusExpired:
			return fmt.Errorf("impossible de payer une tranche pour une commande en statut %s", order.Status)
		}
	}

	installments, err := installmentRepoTx.GetByOrderID(ctx, req.OrderID)
	if err != nil {
		return fmt.Errorf("échec de la récupération des tranches: %w", err)
	}

	var targetInst *entity.OrderInstallment
	for _, inst := range installments {
		if inst.TrancheNumber == req.TrancheNum {
			targetInst = inst
			break
		}
	}

	if targetInst == nil {
		return fmt.Errorf("tranche %d introuvable pour la commande %s", req.TrancheNum, req.OrderID)
	}

	if targetInst.IsPaid() {
		if err := uc.verifyPaidTrancheIdempotency(ctx, allocRepoTx, targetInst, req); err != nil {
			return err
		}
		log.Warn().Str("order_id", req.OrderID).Msg("Installment already paid (idempotent)")
		return nil
	}

	if targetInst.AmountCents != req.AmountCents {
		return fmt.Errorf("montant invalide: attendu %d, reçu %d", targetInst.AmountCents, req.AmountCents)
	}

	orderUUID, err := uuid.Parse(req.OrderID)
	if err != nil {
		return fmt.Errorf("order_id invalide: %w", err)
	}

	var paymentRepoTx repository.PaymentRepository
	if uc.paymentRepo != nil {
		paymentRepoTx = uc.paymentRepo.WithTX(tx)
	}

	if err := uc.verifyAndAllocatePayment(ctx, paymentRepoTx, allocRepoTx, req, orderUUID, shopUUID, targetInst.ID); err != nil {
		return err
	}

	if err := installmentRepoTx.MarkAsPaid(ctx, targetInst.ID, req.PaymentRef); err != nil {
		return fmt.Errorf("échec de la mise à jour de la tranche: %w", err)
	}

	wallet, err := walletRepoTx.FindByShopIDForUpdate(ctx, shopUUID)
	if err != nil {
		return fmt.Errorf("portefeuille marchand introuvable: %w", err)
	}

	if err := wallet.CreditAndHold(req.AmountCents); err != nil {
		return fmt.Errorf("échec du blocage des fonds en séquestre: %w", err)
	}

	if err := walletRepoTx.Update(ctx, wallet); err != nil {
		return fmt.Errorf("échec de la mise à jour du portefeuille: %w", err)
	}

	if uc.requireLedger && uc.txnRepo == nil {
		return errors.New("wallet transaction repository is required to credit installment")
	}
	if uc.txnRepo != nil {
		if err := recordInstallmentPrincipalTx(ctx, uc.txnRepo.WithTX(tx), shopUUID, req.OrderID, targetInst.ID, req.TrancheNum, req.PaymentRef, req.AmountCents, wallet.BalanceCents); err != nil {
			return err
		}
	}

	if escrowReservationRepoTx != nil {
		if err := escrowReservationRepoTx.RecordHold(ctx, orderUUID, shopUUID, req.AmountCents); err != nil {
			return fmt.Errorf("échec de l'enregistrement de la réservation escrow: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("échec du commit de la transaction de paiement: %w", err)
	}

	log.Info().Str("order_id", req.OrderID).Int("tranche", req.TrancheNum).Int64("amount", req.AmountCents).Msg("Installment paid and funds held in escrow")

	// 4. 🆕 Vérifier si TOUTES les tranches sont maintenant payées
	allPaid := true
	for _, inst := range installments {
		if inst.ID == targetInst.ID {
			continue
		}
		if !inst.IsPaid() {
			allPaid = false
			break
		}
	}

	if allPaid {
		go uc.notifyMerchantAllPaid(context.Background(), req.OrderID, req.ShopID)
	}

	return nil
}

func (uc *ProcessInstallmentPaymentUsecase) verifyPaidTrancheIdempotency(ctx context.Context, allocationRepo repository.InstallmentPaymentAllocationRepository, targetInst *entity.OrderInstallment, req ProcessPaymentRequest) error {
	if targetInst.AmountCents != req.AmountCents || targetInst.PaymentRef == nil || strings.TrimSpace(*targetInst.PaymentRef) != strings.TrimSpace(req.PaymentRef) {
		return fmt.Errorf("%w: tranche %d already paid with different reference or amount", repository.ErrInstallmentPaymentConflict, req.TrancheNum)
	}
	if reader, ok := allocationRepo.(repository.InstallmentPaymentAllocationReader); ok {
		instUUID, err := uuid.Parse(targetInst.ID)
		if err != nil {
			return fmt.Errorf("installment_id invalide: %w", err)
		}
		alloc, err := reader.GetByInstallmentID(ctx, instUUID)
		if err != nil {
			return fmt.Errorf("échec de la vérification de l'allocation existante: %w", err)
		}
		if alloc == nil {
			if uc.requirePaymentProof && allocationRepo != nil {
				return fmt.Errorf("%w: historical paid tranche %d has no verified payment allocation", repository.ErrInstallmentPaymentProofRequired, req.TrancheNum)
			}
			return nil
		}
		if alloc.AmountCents != req.AmountCents {
			return fmt.Errorf("%w: tranche %d allocation amount mismatch", repository.ErrInstallmentPaymentConflict, req.TrancheNum)
		}
		if paymentIDStr := strings.TrimSpace(req.PaymentID); paymentIDStr != "" && alloc.PaymentID.String() != paymentIDStr {
			return fmt.Errorf("%w: tranche %d allocation payment_id mismatch", repository.ErrInstallmentPaymentConflict, req.TrancheNum)
		}
		if providerStr := strings.TrimSpace(req.Provider); providerStr != "" && !strings.EqualFold(strings.TrimSpace(alloc.Provider), providerStr) {
			return fmt.Errorf("%w: tranche %d allocation provider mismatch", repository.ErrInstallmentPaymentConflict, req.TrancheNum)
		}
		if paymentRefStr := strings.TrimSpace(req.PaymentRef); paymentRefStr != "" && strings.TrimSpace(alloc.ProviderRef) != paymentRefStr {
			return fmt.Errorf("%w: tranche %d allocation provider_ref mismatch", repository.ErrInstallmentPaymentConflict, req.TrancheNum)
		}
	}
	return nil
}

func (uc *ProcessInstallmentPaymentUsecase) verifyAndAllocatePayment(txCtx context.Context, paymentRepo repository.PaymentRepository, allocationRepo repository.InstallmentPaymentAllocationRepository, req ProcessPaymentRequest, orderUUID, shopUUID uuid.UUID, installmentID string) error {
	if !uc.requirePaymentProof && paymentRepo == nil {
		return nil
	}
	if uc.requirePaymentProof && (paymentRepo == nil || allocationRepo == nil) {
		return repository.ErrInstallmentPaymentProofRequired
	}

	installmentUUID, err := uuid.Parse(installmentID)
	if err != nil {
		return fmt.Errorf("installment_id invalide: %w", err)
	}

	var payment *entity.Payment
	paymentIDStr := strings.TrimSpace(req.PaymentID)
	providerStr := strings.TrimSpace(req.Provider)
	paymentRefStr := strings.TrimSpace(req.PaymentRef)

	if paymentIDStr != "" {
		paymentID, err := uuid.Parse(paymentIDStr)
		if err != nil {
			return fmt.Errorf("%w: invalid payment_id", repository.ErrInstallmentPaymentProofRequired)
		}
		if lockingReader, ok := paymentRepo.(repository.PaymentLockingReader); ok {
			payment, err = lockingReader.FindByIDForUpdate(txCtx, paymentID)
		} else {
			payment, err = paymentRepo.FindByID(txCtx, paymentID)
		}
		if err != nil || payment == nil {
			return fmt.Errorf("%w: payment lookup failed", repository.ErrInstallmentPaymentProofRequired)
		}
	} else if providerStr != "" && paymentRefStr != "" {
		payment, err = paymentRepo.FindByProviderRefForUpdate(txCtx, entity.PaymentProvider(providerStr), paymentRefStr)
		if err != nil || payment == nil {
			return fmt.Errorf("%w: payment lookup failed", repository.ErrInstallmentPaymentProofRequired)
		}
	} else {
		return repository.ErrInstallmentPaymentProofRequired
	}

	switch strings.ToLower(strings.TrimSpace(string(payment.Provider))) {
	case "", "cash", "cod", "manual":
		return fmt.Errorf("%w: non-platform payment provider %q is not accepted", repository.ErrInstallmentPaymentProofRequired, payment.Provider)
	}
	if payment.ReferenceType == nil || strings.TrimSpace(*payment.ReferenceType) != "installment" {
		return fmt.Errorf("%w: payment reference_type must be installment", repository.ErrInstallmentPaymentProofRequired)
	}
	if payment.ReferenceID == nil || strings.TrimSpace(*payment.ReferenceID) != installmentID {
		return fmt.Errorf("%w: payment reference_id mismatch", repository.ErrInstallmentPaymentConflict)
	}
	if payment.Status != entity.PaymentStatusSuccess {
		return fmt.Errorf("%w: payment status is %s", repository.ErrInstallmentPaymentProofRequired, payment.Status)
	}
	if payment.ShopID != shopUUID {
		return fmt.Errorf("%w: payment shop_id mismatch", repository.ErrInstallmentPaymentProofRequired)
	}
	if payment.OrderID != orderUUID {
		return fmt.Errorf("%w: payment order_id mismatch", repository.ErrInstallmentPaymentProofRequired)
	}
	if payment.AmountCents != req.AmountCents {
		return fmt.Errorf("%w: payment amount mismatch", repository.ErrInstallmentPaymentConflict)
	}
	if strings.TrimSpace(req.Currency) != "" && !strings.EqualFold(strings.TrimSpace(string(payment.Currency)), strings.TrimSpace(req.Currency)) {
		return fmt.Errorf("%w: payment currency mismatch", repository.ErrInstallmentPaymentConflict)
	}
	if payment.ProviderRef != nil && strings.TrimSpace(*payment.ProviderRef) != "" && paymentRefStr != "" {
		if strings.TrimSpace(*payment.ProviderRef) != paymentRefStr {
			return fmt.Errorf("%w: payment provider_ref mismatch", repository.ErrInstallmentPaymentConflict)
		}
	}

	if allocationRepo != nil {
		ref := paymentRefStr
		if payment.ProviderRef != nil && strings.TrimSpace(*payment.ProviderRef) != "" {
			ref = strings.TrimSpace(*payment.ProviderRef)
		}
		err = allocationRepo.RecordAllocation(txCtx, repository.InstallmentPaymentAllocation{
			InstallmentID: installmentUUID,
			OrderID:       orderUUID,
			ShopID:        shopUUID,
			PaymentID:     payment.ID,
			Provider:      string(payment.Provider),
			ProviderRef:   ref,
			AmountCents:   payment.AmountCents,
			Currency:      string(payment.Currency),
		})
		if err != nil {
			return fmt.Errorf("échec de l'enregistrement de l'allocation de paiement: %w", err)
		}
	}

	return nil
}

// 🆕 notifyMerchantAllPaid envoie une notification au marchand
func recordInstallmentPrincipalTx(ctx context.Context, txnRepo repository.WalletTransactionRepository, shopUUID uuid.UUID, orderID, installmentID string, trancheNum int, paymentRef string, amountCents, balanceAfterCents int64) error {
	refType := "installment_payment"
	refID := installmentID
	desc := fmt.Sprintf("Installment payment tranche %d order=%s ref=%s", trancheNum, orderID, strings.TrimSpace(paymentRef))
	txn := &entity.WalletTransaction{
		ID:                uuid.New().String(),
		ShopID:            shopUUID,
		TransactionType:   entity.WalletTxSaleCredit,
		AmountCents:       amountCents,
		BalanceAfterCents: balanceAfterCents,
		ReferenceType:     &refType,
		ReferenceID:       &refID,
		Description:       &desc,
		Status:            entity.WalletTxCompleted,
	}
	if err := txnRepo.Create(ctx, txn); err != nil {
		return fmt.Errorf("échec de l'enregistrement de la transaction wallet pour la tranche %d: %w", trancheNum, err)
	}
	return nil
}

func (uc *ProcessInstallmentPaymentUsecase) notifyMerchantAllPaid(ctx context.Context, orderID, shopID string) {
	if uc.notifService == nil {
		return
	}

	order, err := uc.orderRepo.FindByID(ctx, orderID)
	if err != nil {
		log.Error().Err(err).Str("order_id", orderID).Msg("Failed to fetch order for notification")
		return
	}

	delayDays := 7
	if order.InstallmentReleaseDelayDays > 0 {
		delayDays = order.InstallmentReleaseDelayDays
	}

	// 🛡 Correction ineffassign : déclaration simple, assignation conditionnelle
	var releaseDate string
	if order.DeliveredAt != nil {
		releaseDate = order.DeliveredAt.AddDate(0, 0, delayDays).Format("02/01/2006")
	} else {
		releaseDate = order.CreatedAt.AddDate(0, 0, 30).Format("02/01/2006")
	}

	shortOrderID := orderID
	if len(shortOrderID) > 8 {
		shortOrderID = shortOrderID[:8]
	}

	subject := fmt.Sprintf("🎉 Toutes les tranches payées - Commande #%s", shortOrderID)
	message := fmt.Sprintf(
		"Toutes les tranches de la commande #%s sont payées. Montant total : %d FCFA. Libération prévue le %s (dans %d jours).",
		shortOrderID, order.TotalCents, releaseDate, delayDays,
	)

	// ✅ Utilisation réelle du NotificationService via la méthode générique SendNotification
	req := &service.NotificationRequest{
		Type:    "installment_all_paid",
		ShopID:  shopID,
		OrderID: orderID,
		Data: map[string]interface{}{
			"subject": subject,
			"message": message,
		},
	}

	if err := uc.notifService.SendNotification(ctx, req); err != nil {
		log.Warn().Err(err).Str("order_id", orderID).Msg("Failed to send merchant installment notification")
	} else {
		log.Info().
			Str("order_id", orderID).
			Str("shop_id", shopID).
			Msg("📧 Merchant notification sent successfully: all installments paid")
	}
}

// ProcessConfirmedInstallmentPayment adapte Execute à l'interface paymentusecase.InstallmentPaymentProcessor.
func (uc *ProcessInstallmentPaymentUsecase) ProcessConfirmedInstallmentPayment(ctx context.Context, shopID, orderID string, trancheNum int, paymentID, paymentRef string, amountCents int64) error {
	return uc.Execute(ctx, ProcessPaymentRequest{
		ShopID:      shopID,
		OrderID:     orderID,
		TrancheNum:  trancheNum,
		PaymentID:   paymentID,
		PaymentRef:  paymentRef,
		AmountCents: amountCents,
	})
}
