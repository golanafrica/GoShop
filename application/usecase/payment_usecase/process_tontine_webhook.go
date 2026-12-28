package paymentusecase

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/service"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

// TontineWalletCreditor abstrait le crédit wallet
type TontineWalletCreditor interface {
	CreditFromTontine(ctx context.Context, shopID string, amountCents int64, groupID string, cycleNumber int) (*walletusecase.CreditWalletResponse, error)
}

// ProcessTontineWebhookUsecase traite les webhooks YengaPay pour les paiements de tontine
type ProcessTontineWebhookUsecase struct {
	tontinePaymentRepo     repository.TontinePaymentRepository
	tontineGroupRepo       repository.TontineGroupRepository
	tontineParticipantRepo repository.TontineParticipantRepository
	tontineVoucherRepo     repository.TontineVoucherRepository
	shopRepo               repository.ShopRepository
	txManager              repository.TxManager
	uow                    repository.UnitOfWork

	notificationSvc    service.NotificationService
	customerRepo       repository.CustomerRepositoryInterface
	walletCreditor     TontineWalletCreditor
	commissionRateRepo repository.CommissionRateRepository
}

// NewProcessTontineWebhookUsecase crée une nouvelle instance
func NewProcessTontineWebhookUsecase(
	tontinePaymentRepo repository.TontinePaymentRepository,
	tontineGroupRepo repository.TontineGroupRepository,
	tontineParticipantRepo repository.TontineParticipantRepository,
	tontineVoucherRepo repository.TontineVoucherRepository,
	shopRepo repository.ShopRepository,
	notificationSvc service.NotificationService,
	customerRepo repository.CustomerRepositoryInterface,
	txManager repository.TxManager,
) *ProcessTontineWebhookUsecase {
	return &ProcessTontineWebhookUsecase{
		tontinePaymentRepo:     tontinePaymentRepo,
		tontineGroupRepo:       tontineGroupRepo,
		tontineParticipantRepo: tontineParticipantRepo,
		tontineVoucherRepo:     tontineVoucherRepo,
		shopRepo:               shopRepo,
		txManager:              txManager,
		notificationSvc:        notificationSvc,
		customerRepo:           customerRepo,
	}
}

func (uc *ProcessTontineWebhookUsecase) WithWalletCreditor(c TontineWalletCreditor) *ProcessTontineWebhookUsecase {
	uc.walletCreditor = c
	return uc
}

func (uc *ProcessTontineWebhookUsecase) WithCommissionRateRepo(r repository.CommissionRateRepository) *ProcessTontineWebhookUsecase {
	uc.commissionRateRepo = r
	return uc
}

func (uc *ProcessTontineWebhookUsecase) WithUnitOfWork(uow repository.UnitOfWork) *ProcessTontineWebhookUsecase {
	uc.uow = uow
	return uc
}

func IsTontineReference(reference string) bool {
	return strings.HasPrefix(reference, "TONTINE:")
}

func ParseTontineReference(reference string) (string, int, string, error) {
	if !IsTontineReference(reference) {
		return "", 0, "", fmt.Errorf("not a tontine reference: %s", reference)
	}

	parts := strings.Split(reference, ":")
	if len(parts) != 4 {
		return "", 0, "", fmt.Errorf("invalid tontine reference format: %s", reference)
	}

	groupPrefix := parts[1]
	cycleNumber, err := strconv.Atoi(parts[2])
	if err != nil {
		return "", 0, "", fmt.Errorf("invalid cycle number: %s", parts[2])
	}

	return groupPrefix, cycleNumber, parts[3], nil
}

func tontineCircleToTransactionType(circleType string) string {
	switch circleType {
	case entity.TontineCircleCommercial:
		return entity.TransactionTypeTontineCommercial
	case entity.TontineCircleCorporate:
		return entity.TransactionTypeTontineCorporate
	case entity.TontineCircleFamily:
		return entity.TransactionTypeTontineFamily
	default:
		return entity.TransactionTypeTontineGroup
	}
}

func tontineCycleRateBps(circleType string) int {
	switch circleType {
	case entity.TontineCircleCommercial:
		return entity.DefaultRateTontineCommercial
	case entity.TontineCircleCorporate:
		return entity.DefaultRateTontineCorporate
	case entity.TontineCircleFamily:
		return entity.DefaultRateTontineFamily
	default:
		return entity.DefaultRateTontineGroup
	}
}

// ✅ PR-B FIX : Retourne (int, error) avec détection typée.
// Distingue "absence confirmée" (fallback autorisé) des "vraies erreurs SQL" (propagation).
// Utilise errors.Is pour une détection robuste, avec fallback texte pour compatibilité mocks.
func (uc *ProcessTontineWebhookUsecase) resolveTontineRateBps(
	ctx context.Context,
	shopID string,
	circleType string,
	logger *zerolog.Logger,
) (int, error) {
	fallback := tontineCycleRateBps(circleType)
	if uc.commissionRateRepo == nil {
		return fallback, nil
	}

	txType := tontineCircleToTransactionType(circleType)
	rate, err := uc.commissionRateRepo.FindByShopAndType(ctx, shopID, txType)
	if err != nil {
		// ✅ PR-B FIX : détection typée en priorité
		isNotFound := errors.Is(err, sql.ErrNoRows)

		// Fallback texte pour compatibilité avec mocks et cas legacy
		if !isNotFound {
			errMsg := strings.ToLower(err.Error())
			isNotFound = strings.Contains(errMsg, "not found") || strings.Contains(errMsg, "no rows")
		}

		if isNotFound {
			logger.Debug().
				Str("shop_id", shopID).
				Str("tx_type", txType).
				Int("fallback_bps", fallback).
				Msg("Phase 4: commission rate not found for shop — using platform default")
			return fallback, nil
		}

		// Erreur SQL réelle (ex: perte de connexion, timeout) -> on propage l'erreur
		return 0, fmt.Errorf("failed to fetch commission rate: %w", err)
	}
	if rate == nil {
		logger.Debug().
			Str("shop_id", shopID).
			Str("tx_type", txType).
			Int("fallback_bps", fallback).
			Msg("Phase 4: no active shop commission rate — using platform default")
		return fallback, nil
	}
	if !rate.IsActive {
		logger.Debug().
			Str("shop_id", shopID).
			Str("tx_type", txType).
			Int("fallback_bps", fallback).
			Msg("Phase 4: shop commission rate is inactive — using platform default")
		return fallback, nil
	}

	logger.Info().
		Str("shop_id", shopID).
		Str("tx_type", txType).
		Int("rate_bps", rate.RateBps).
		Msg("Phase 4: using shop-specific commission rate")
	return rate.RateBps, nil
}

// Execute traite un webhook tontine (délègue à ExecuteWithAmount sans validation montant/devise)
func (uc *ProcessTontineWebhookUsecase) Execute(
ctx context.Context,
reference string,
transactionID string,
status entity.PaymentStatus,
) error {
return uc.ExecuteWithAmount(ctx, reference, transactionID, status, 0, "")
}

// Execute traite un webhook tontine avec protection anti-race condition et récupérabilité
func (uc *ProcessTontineWebhookUsecase) ExecuteWithAmount(
	ctx context.Context,
	reference string,
	transactionID string,
	status entity.PaymentStatus,
amountCents int64,
currency string,
) error {
	logger := zerolog.Ctx(ctx)

	_, cycleNumber, _, err := ParseTontineReference(reference)
	if err != nil {
		return fmt.Errorf("parse tontine reference: %w", err)
	}

	logger.Info().
		Str("reference", reference).
		Int("cycle", cycleNumber).
		Str("status", string(status)).
		Msg("Processing tontine webhook")

	var (
		payment     *entity.TontinePayment
		group       *entity.TontineGroup
		shop        *entity.Shop
		alreadyDone bool
		updated     bool
	)

	err = uc.runTontineWebhookTx(ctx, logger, func(txCtx context.Context, tontinePaymentRepoTx repository.TontinePaymentRepository) (bool, error) {
		var txErr error
		payment, txErr = tontinePaymentRepoTx.FindByReferenceUnscopedForUpdate(txCtx, reference)
		if txErr != nil {
			return false, fmt.Errorf("tontine payment not found for reference %s: %w", reference, txErr)
		}

		if payment.CycleNumber > 0 && cycleNumber != payment.CycleNumber {
			return false, fmt.Errorf("%w: tontine reference cycle mismatch (ref=%d, payment=%d)", ErrWebhookValidation, cycleNumber, payment.CycleNumber)
		}
		group, txErr = uc.tontineGroupRepo.FindByIDUnscoped(txCtx, payment.GroupID)
		if txErr != nil {
			return false, fmt.Errorf("tontine group not found: %w", txErr)
		}

		shopUUID, parseErr := uuid.Parse(group.ShopID)
		if parseErr != nil {
			return false, fmt.Errorf("invalid shop ID: %w", parseErr)
		}

		shop, txErr = uc.shopRepo.FindByID(txCtx, shopUUID)
		if txErr != nil {
			return false, fmt.Errorf("shop not found: %w", txErr)
		}

		txCtx = tenant.WithTenant(txCtx, shop)

		if payment.IsDone() {
			alreadyDone = true
			logger.Info().Str("payment_id", payment.ID).Msg("Tontine payment already done, ensuring cycle completion (recovery)")
			return false, nil
		}

		switch status {
		case entity.PaymentStatusSuccess:
			if payment.AmountCents > 0 && (amountCents <= 0 || amountCents != payment.AmountCents) {
				logger.Warn().
					Str("payment_id", payment.ID).
					Int64("expected_amount_cents", payment.AmountCents).
					Int64("got_amount_cents", amountCents).
					Msg("BLOCKED: tontine webhook amount mismatch")
				return false, fmt.Errorf("%w: tontine amount mismatch (expected %d, got %d)", ErrWebhookValidation, payment.AmountCents, amountCents)
			}
			if curr := strings.TrimSpace(currency); curr != "" && !strings.EqualFold(curr, string(entity.CurrencyXOF)) {
				logger.Warn().
					Str("payment_id", payment.ID).
					Str("expected_currency", string(entity.CurrencyXOF)).
					Str("got_currency", curr).
					Msg("BLOCKED: tontine webhook currency mismatch")
				return false, fmt.Errorf("%w: tontine currency mismatch (expected %s, got %s)", ErrWebhookValidation, entity.CurrencyXOF, curr)
			}
			if err := tontinePaymentRepoTx.MarkDone(txCtx, payment.ID, transactionID); err != nil {
				return false, fmt.Errorf("mark tontine payment done: %w", err)
			}
		case entity.PaymentStatusFailed:
			if err := tontinePaymentRepoTx.UpdateStatus(txCtx, payment.ID, entity.TontinePaymentFailed); err != nil {
				return false, fmt.Errorf("mark tontine payment failed: %w", err)
			}
		default:
			logger.Warn().Str("status", string(status)).Msg("Unknown tontine webhook status, ignoring")
			return false, nil
		}

		updated = true
		return true, nil
	})
	if err != nil {
		return err
	}
	if shop != nil {
		ctx = tenant.WithTenant(ctx, shop)
	}

	if updated {
		logger.Info().
			Str("payment_id", payment.ID).
			Str("transaction_id", transactionID).
			Str("new_status", string(status)).
			Msg("Tontine payment status updated and committed")

		if status == entity.PaymentStatusSuccess {
			uc.notifyGroupMembers(ctx, group, cycleNumber, payment.CustomerID, logger)
		}
	}

	if status == entity.PaymentStatusSuccess || (alreadyDone && status != entity.PaymentStatusFailed) {
		if !alreadyDone && !updated {
			return nil
		}
		return uc.ensureCycleSettled(ctx, group, cycleNumber, shop)
	}

	return nil
}

func (uc *ProcessTontineWebhookUsecase) runTontineWebhookTx(
	ctx context.Context,
	logger *zerolog.Logger,
	fn func(txCtx context.Context, tontinePaymentRepoTx repository.TontinePaymentRepository) (bool, error),
) error {
	if uc.uow != nil {
		return uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			_, err := fn(txCtx, uc.tontinePaymentRepo)
			return err
		})
	}

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return fmt.Errorf("failed to start transaction: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			logger.Error().Err(rbErr).Msg("unexpected error during transaction rollback")
		}
	}()

	shouldCommit, err := fn(ctx, uc.tontinePaymentRepo.WithTX(tx))
	if err != nil {
		return err
	}
	if !shouldCommit {
		_ = tx.Rollback()
		return nil
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

func (uc *ProcessTontineWebhookUsecase) notifyGroupMembers(
	ctx context.Context,
	group *entity.TontineGroup,
	cycleNumber int,
	payerCustomerID string,
	logger *zerolog.Logger,
) {
	if uc.notificationSvc == nil || uc.customerRepo == nil {
		return
	}

	payerName := "Un membre"
	payerCustomer, err := uc.customerRepo.FindByCustomerID(ctx, payerCustomerID)
	if err == nil && payerCustomer != nil && payerCustomer.FirstName != "" {
		payerName = payerCustomer.FirstName
	}

	amountStr := fmt.Sprintf("%d", group.AmountPerCycleCents/100)
	groupName := fmt.Sprintf("Groupe Tontine (Cycle %d/%d)", cycleNumber, group.TotalCycles)

	participants, err := uc.tontineParticipantRepo.FindByGroupID(ctx, group.ID)
	if err != nil {
		logger.Warn().Err(err).Msg("Failed to fetch group participants for notification")
		return
	}

	for _, p := range participants {
		customer, err := uc.customerRepo.FindByCustomerID(ctx, p.CustomerID)
		if err != nil || customer == nil || customer.UserID == "" {
			continue
		}
		if err := uc.notificationSvc.NotifyTontineCyclePaid(ctx, customer.UserID, payerName, groupName, amountStr); err != nil {
			logger.Warn().Err(err).Str("user_id", customer.UserID).Msg("Failed to send tontine notification")
		}
	}

	logger.Info().Int("notified_count", len(participants)).Str("payer", payerName).Msg("Tontine cycle paid notifications dispatched")
}

// ensureCycleSettled est idempotent et récupérable
func (uc *ProcessTontineWebhookUsecase) ensureCycleSettled(
	ctx context.Context,
	group *entity.TontineGroup,
	cycleNumber int,
	shop *entity.Shop,
) error {
	logger := zerolog.Ctx(ctx)
	groupID := group.ID

	freshGroup, err := uc.tontineGroupRepo.FindByID(ctx, groupID)
	if err != nil {
		return fmt.Errorf("group not found: %w", err)
	}
	group = freshGroup

	if !group.IsActive() {
		logger.Warn().Str("group_id", groupID).Str("status", group.Status).Msg("Group is not active, skipping cycle completion")
		return nil
	}

	doneCount, err := uc.tontinePaymentRepo.CountDoneByGroupAndCycle(ctx, groupID, cycleNumber)
	if err != nil {
		return fmt.Errorf("count done payments: %w", err)
	}

	if doneCount < group.TotalCycles {
		logger.Info().Int("remaining", group.TotalCycles-doneCount).Msg("Waiting for remaining participants to pay")
		return nil
	}

	// Vérification des vouchers existants
	existingVouchers, err := uc.tontineVoucherRepo.FindByGroupAndCycle(ctx, groupID, cycleNumber)
	if err != nil {
		return fmt.Errorf("failed to check existing vouchers for cycle %d: %w", cycleNumber, err)
	}

	if len(existingVouchers) > 0 {
		logger.Info().
			Str("group_id", groupID).
			Int("cycle", cycleNumber).
			Msg("Cycle voucher already exists — ensuring wallet credit then group advancement")

		grossCents := group.AmountPerCycleCents * int64(group.TotalCycles)

		rateBps, err := uc.resolveTontineRateBps(ctx, group.ShopID, group.CircleType, logger)
		if err != nil {
			return fmt.Errorf("failed to resolve tontine rate on recovery: %w", err)
		}

		commissionCents := entity.CalculateCommission(grossCents, rateBps)
		netCents := grossCents - commissionCents
		if netCents < 0 {
			netCents = 0
		}

		if uc.walletCreditor != nil && netCents > 0 {
			if _, err := uc.walletCreditor.CreditFromTontine(ctx, group.ShopID, netCents, groupID, cycleNumber); err != nil {
				logger.Error().Err(err).
					Str("shop_id", group.ShopID).
					Int64("net_cents", netCents).
					Msg("Failed to credit merchant wallet on recovery path — will retry on next webhook")
				return fmt.Errorf("failed to credit merchant wallet (recovery): %w", err)
			}
			logger.Info().
				Str("shop_id", group.ShopID).
				Int64("net_cents", netCents).
				Msg("💰 Merchant wallet credit ensured (idempotent recovery)")
		}

		if err := uc.markCycleCommissionsCollected(ctx, groupID, cycleNumber); err != nil {
			logger.Error().Err(err).Msg("Failed to mark cycle commissions collected on recovery path")
			return fmt.Errorf("failed to mark cycle commissions collected (recovery): %w", err)
		}

		return uc.advanceGroupCycle(ctx, group, cycleNumber)
	}

	logger.Info().Str("group_id", groupID).Int("cycle", cycleNumber).Msg("All participants paid, generating voucher and settling")

	beneficiary, err := uc.tontineParticipantRepo.FindByPosition(ctx, groupID, cycleNumber)
	if err != nil {
		return fmt.Errorf("beneficiary not found for cycle %d: %w", cycleNumber, err)
	}

	grossCents := group.AmountPerCycleCents * int64(group.TotalCycles)

	rateBps, err := uc.resolveTontineRateBps(ctx, group.ShopID, group.CircleType, logger)
	if err != nil {
		return fmt.Errorf("failed to resolve tontine rate: %w", err)
	}

	commissionCents := entity.CalculateCommission(grossCents, rateBps)
	netCents := grossCents - commissionCents
	if netCents < 0 {
		netCents = 0
	}

	voucherCode, err := generateVoucherCode(12)
	if err != nil {
		return fmt.Errorf("generate voucher code: %w", err)
	}

	voucher, err := entity.NewTontineVoucher(
		groupID,
		beneficiary.ID,
		beneficiary.CustomerID,
		group.ProductID,
		group.ShopID,
		voucherCode,
		cycleNumber,
	)
	if err != nil {
		return fmt.Errorf("create voucher entity: %w", err)
	}

	voucher.HeldAmountCents = netCents

	if err := uc.tontineVoucherRepo.Create(ctx, voucher); err != nil {
		// ✅ CORRECTION PR4 : Ne traiter comme course concurrente que si c'est une violation d'unicité
		if isUniqueViolation(err) {
			existingList, findErr := uc.tontineVoucherRepo.FindByGroupAndCycle(ctx, groupID, cycleNumber)
			if findErr != nil {
				return fmt.Errorf("failed to check existing vouchers after unique violation: %w", findErr)
			}
			if len(existingList) == 0 {
				return fmt.Errorf("unique violation but no existing voucher found: %w", err)
			}

			existingVoucher := existingList[0]
			// Vérification stricte du voucher existant
			if existingVoucher.GroupID != groupID || existingVoucher.CycleNumber != cycleNumber {
				return fmt.Errorf("voucher collision mismatch: group or cycle mismatch")
			}

			logger.Warn().
				Str("group_id", groupID).
				Int("cycle", cycleNumber).
				Msg("Voucher create race — using existing voucher")

			if uc.walletCreditor != nil && netCents > 0 {
				if _, cErr := uc.walletCreditor.CreditFromTontine(ctx, group.ShopID, netCents, groupID, cycleNumber); cErr != nil {
					return fmt.Errorf("failed to credit merchant wallet after voucher race: %w", cErr)
				}
			}

			if err := uc.markCycleCommissionsCollected(ctx, groupID, cycleNumber); err != nil {
				return fmt.Errorf("failed to mark cycle commissions collected after voucher race: %w", err)
			}
			return uc.advanceGroupCycle(ctx, group, cycleNumber)
		}
		return fmt.Errorf("save voucher: %w", err)
	}

	logger.Info().
		Str("voucher_code", voucherCode).
		Str("beneficiary_customer_id", beneficiary.CustomerID).
		Int("cycle", cycleNumber).
		Int64("held_amount_cents", voucher.HeldAmountCents).
		Msg("✅ Voucher generated for beneficiary")

	if uc.walletCreditor != nil && netCents > 0 {
		if _, err := uc.walletCreditor.CreditFromTontine(ctx, group.ShopID, netCents, groupID, cycleNumber); err != nil {
			logger.Error().Err(err).
				Str("shop_id", group.ShopID).
				Int64("net_cents", netCents).
				Msg("Failed to credit merchant wallet from tontine cycle (net) - will retry on next webhook")
			return fmt.Errorf("failed to credit merchant wallet: %w", err)
		}
		logger.Info().
			Str("shop_id", group.ShopID).
			Int64("gross_cents", grossCents).
			Int64("commission_cents", commissionCents).
			Int64("net_cents", netCents).
			Msg("💰 Merchant wallet credited NET from tontine cycle (held until redeem)")
	}

	if err := uc.markCycleCommissionsCollected(ctx, groupID, cycleNumber); err != nil {
		logger.Error().Err(err).Msg("Failed to mark cycle commissions collected on nominal path")
		return fmt.Errorf("failed to mark cycle commissions collected: %w", err)
	}

	uc.notifyBeneficiaryAndMerchant(ctx, group, beneficiary, voucherCode, netCents, cycleNumber, shop, logger)

	return uc.advanceGroupCycle(ctx, group, cycleNumber)
}

// advanceGroupCycle utilise les méthodes conditionnelles pour garantir l'idempotence.
func (uc *ProcessTontineWebhookUsecase) advanceGroupCycle(ctx context.Context, group *entity.TontineGroup, cycleNumber int) error {
	logger := zerolog.Ctx(ctx)

	if group.IsLastCycle() {
		advanced, err := uc.tontineGroupRepo.CompleteIfCurrentCycle(ctx, group.ID, cycleNumber)
		if err != nil {
			return fmt.Errorf("complete group: %w", err)
		}
		if !advanced {
			logger.Warn().Str("group_id", group.ID).Int("cycle", cycleNumber).Msg("Group was already completed or state is inconsistent")
		} else {
			logger.Info().Str("group_id", group.ID).Msg("🎉 Tontine group completed!")
		}
		return nil
	}

	advanced, err := uc.tontineGroupRepo.AdvanceCycleIfCurrent(ctx, group.ID, cycleNumber)
	if err != nil {
		return fmt.Errorf("increment cycle: %w", err)
	}

	if !advanced {
		logger.Warn().Str("group_id", group.ID).Int("cycle", cycleNumber).Msg("Group cycle was already advanced or state is inconsistent")
	} else {
		logger.Info().Str("group_id", group.ID).Int("new_cycle", cycleNumber+1).Msg("Moved to next cycle")
	}

	return nil
}

// 🛡️ A02 FIX : markCycleCommissionsCollected retourne désormais une erreur.
func (uc *ProcessTontineWebhookUsecase) markCycleCommissionsCollected(
	ctx context.Context,
	groupID string,
	cycleNumber int,
) error {
	payments, err := uc.tontinePaymentRepo.FindByGroupAndCycle(ctx, groupID, cycleNumber)
	if err != nil {
		return fmt.Errorf("failed to list cycle payments for commission mark: %w", err)
	}

	for _, p := range payments {
		if p == nil || !p.IsDone() {
			continue
		}
		if err := uc.tontinePaymentRepo.UpdateTontineCommissionStatus(
			ctx, p.ID, entity.CommissionStatusCollected, nil,
		); err != nil {
			return fmt.Errorf("failed to mark payment %s commission collected: %w", p.ID, err)
		}
	}
	return nil
}

func (uc *ProcessTontineWebhookUsecase) notifyBeneficiaryAndMerchant(
	ctx context.Context,
	group *entity.TontineGroup,
	beneficiary *entity.TontineParticipant,
	voucherCode string,
	amountCents int64,
	cycleNumber int,
	shop *entity.Shop,
	logger *zerolog.Logger,
) {
	if uc.notificationSvc == nil {
		return
	}

	amountStr := fmt.Sprintf("%d", amountCents/100)
	groupName := fmt.Sprintf("Groupe Tontine (Cycle %d/%d)", cycleNumber, group.TotalCycles)

	if uc.customerRepo != nil {
		beneficiaryCustomer, err := uc.customerRepo.FindByCustomerID(ctx, beneficiary.CustomerID)
		if err != nil || beneficiaryCustomer == nil || beneficiaryCustomer.UserID == "" {
			logger.Warn().Err(err).Str("customer_id", beneficiary.CustomerID).Msg("Failed to resolve beneficiary for voucher notification")
		} else {
			if err := uc.notificationSvc.NotifyTontineVoucherReady(ctx, beneficiaryCustomer.UserID, groupName, voucherCode, amountStr); err != nil {
				logger.Warn().Err(err).Str("user_id", beneficiaryCustomer.UserID).Msg("Failed to send voucher-ready notification to beneficiary")
			} else {
				logger.Info().Str("user_id", beneficiaryCustomer.UserID).Str("voucher", voucherCode).Msg("Beneficiary notified (voucher issued)")
			}
		}
	}

	if shop != nil && shop.OwnerID != "" {
		if err := uc.notificationSvc.NotifyTontineMerchantCycleCompleted(ctx, shop.OwnerID, groupName, amountStr, voucherCode); err != nil {
			logger.Warn().Err(err).Str("owner_id", shop.OwnerID).Msg("Failed to send cycle-completed notification to merchant")
		} else {
			logger.Info().Str("owner_id", shop.OwnerID).Msg("Merchant notified (cycle completed + net wallet credit)")
		}
	}
}

func generateVoucherCode(length int) (string, error) {
	bytes := make([]byte, length)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return strings.ToUpper(hex.EncodeToString(bytes))[:length], nil
}

// isUniqueViolation détecte une violation de contrainte unique PostgreSQL (23505)
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "23505")
}
