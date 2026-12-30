package paymentusecase

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

var (
	ErrWebhookValidation       = errors.New("webhook validation failed")
	ErrWebhookProcessing       = errors.New("webhook processing failed")
	ErrWebhookAlreadyProcessed = errors.New("webhook already processed")
	ErrWebhookClaimLost        = errors.New("webhook claim lost to another worker")
	ErrWebhookProviderMismatch = errors.New("webhook provider does not match payment provider")
)

const webhookClaimLease = 5 * time.Minute

type CreditUpdater interface {
	MarkInstallmentPaid(ctx context.Context, installmentID string, paymentID string) error
	MarkContractDownPaymentPaid(ctx context.Context, contractID string, paymentID string) error
	CreditMerchantWallet(ctx context.Context, shopID string, amountCents int64, contractID string) error
}

type ProcessWebhookUsecase struct {
	paymentRepo        repository.PaymentRepository
	registry           PaymentRegistry
	txManager          repository.TxManager
	db                 repository.DBExecutor
	shopRepo           repository.ShopRepository
	shopSettingsRepo   ShopPaymentSettingsRepository
	tontineWebhookUC   *ProcessTontineWebhookUsecase
	creditUpdater      CreditUpdater
	escrowRepo         repository.EscrowAccountRepository
	orderRepo          repository.OrderRepository
	commissionRateRepo repository.CommissionRateRepository
	uow                repository.UnitOfWork
}

func NewProcessWebhookUsecase(
	paymentRepo repository.PaymentRepository,
	registry PaymentRegistry,
	txManager repository.TxManager,
	db repository.DBExecutor,
	shopRepo repository.ShopRepository,
	shopSettingsRepo ShopPaymentSettingsRepository,
	tontineWebhookUC *ProcessTontineWebhookUsecase,
	creditUpdater CreditUpdater,
	escrowRepo repository.EscrowAccountRepository,
	orderRepo repository.OrderRepository,
) *ProcessWebhookUsecase {
	return &ProcessWebhookUsecase{
		paymentRepo:      paymentRepo,
		registry:         registry,
		txManager:        txManager,
		db:               db,
		shopRepo:         shopRepo,
		shopSettingsRepo: shopSettingsRepo,
		tontineWebhookUC: tontineWebhookUC,
		creditUpdater:    creditUpdater,
		escrowRepo:       escrowRepo,
		orderRepo:        orderRepo,
	}
}

func (uc *ProcessWebhookUsecase) WithCommissionRateRepo(r repository.CommissionRateRepository) *ProcessWebhookUsecase {
	uc.commissionRateRepo = r
	return uc
}

func (uc *ProcessWebhookUsecase) WithUnitOfWork(uow repository.UnitOfWork) *ProcessWebhookUsecase {
	uc.uow = uow
	return uc
}

// Execute traite les webhooks de paiement.
func (uc *ProcessWebhookUsecase) Execute(ctx context.Context, providerCode entity.PaymentProvider, payload []byte, signature string) (err error) {
	logger := zerolog.Ctx(ctx)

	logger.Info().
		Str("provider", string(providerCode)).
		Int("payload_size", len(payload)).
		Msg("Processing webhook")

	provider, getErr := uc.registry.Get(providerCode)
	if getErr != nil {
		return fmt.Errorf("provider not found: %w", getErr)
	}

	var event *payment.WebhookEvent
	var claimID string

	defer func() {
		if err != nil {
			if event != nil && claimID != "" {
				if markErr := uc.markWebhookFailed(ctx, providerCode, event, err.Error(), claimID); markErr != nil {
					logger.Error().Err(markErr).Str("external_id", event.ExternalID).
						Msg("CRITICAL: webhook business failed AND markWebhookFailed failed")
				}
			}
			return
		}

		if event != nil && claimID != "" {
			if markErr := uc.markWebhookProcessed(ctx, providerCode, event, claimID); markErr != nil {
				logger.Error().Err(markErr).Str("external_id", event.ExternalID).
					Msg("CRITICAL: webhook business OK but markWebhookProcessed failed — returning error to trigger provider retry")
				err = fmt.Errorf("webhook business OK but markWebhookProcessed failed: %w", markErr)
			}
		}
	}()

	event, validateErr := provider.ValidateWebhook(ctx, payload, signature)
	if validateErr != nil {
		logger.Warn().Err(validateErr).Msg("Invalid webhook")
		_, _ = uc.recordWebhook(ctx, providerCode, nil, payload, signature, false, validateErr.Error())
		return fmt.Errorf("%w: %v", ErrWebhookValidation, validateErr)
	}

	if event == nil || strings.TrimSpace(event.ExternalID) == "" {
		return fmt.Errorf("%w: missing webhook external ID", ErrWebhookValidation)
	}

	claimID, claimErr := uc.recordWebhook(ctx, providerCode, event, payload, signature, true, "")
	if claimErr != nil {
		if errors.Is(claimErr, ErrWebhookAlreadyProcessed) {
			logger.Info().Msg("Webhook already processed or claimed by another instance (idempotent)")
			return ErrWebhookAlreadyProcessed
		}
		logger.Error().Err(claimErr).Msg("Failed to record/claim webhook audit, aborting processing to allow provider retry")
		return fmt.Errorf("%w: failed to persist webhook inbox", ErrWebhookProcessing)
	}

	if reference, ok := event.Metadata["reference"].(string); ok && IsTontineReference(reference) {
		logger.Info().
			Str("reference", reference).
			Str("transaction_id", event.ExternalID).
			Str("status", string(event.Status)).
			Msg("Tontine webhook detected, delegating to ProcessTontineWebhookUsecase")

		if uc.tontineWebhookUC == nil {
			return fmt.Errorf("%w: tontine webhook handler not configured", ErrWebhookProcessing)
		}

		if tontineErr := uc.tontineWebhookUC.ExecuteWithAmount(ctx, reference, event.ExternalID, event.Status, event.AmountCents, metaString(event.Metadata, "currency")); tontineErr != nil {
			logger.Error().Err(tontineErr).Msg("Tontine webhook processing failed")
			if errors.Is(tontineErr, ErrWebhookValidation) {
				return tontineErr
			}
			return fmt.Errorf("%w: tontine webhook: %v", ErrWebhookProcessing, tontineErr)
		}

		logger.Info().Str("reference", reference).Msg("Tontine webhook processed successfully")
		return nil
	}

	paymentEntity, matchedBy, findErr := uc.resolvePaymentFromWebhookEvent(ctx, providerCode, event)
	if findErr != nil || paymentEntity == nil {
		logger.Warn().
			Err(findErr).
			Str("provider_ref", event.ProviderRef).
			Interface("metadata_debug", event.Metadata).
			Msg("Payment definitively not found for webhook")
		return fmt.Errorf("%w: payment not found for provider_ref %s", ErrWebhookProcessing, event.ProviderRef)
	}

	if paymentEntity.Provider != providerCode {
		logger.Error().
			Str("payment_id", paymentEntity.ID.String()).
			Str("payment_provider", string(paymentEntity.Provider)).
			Str("webhook_provider", string(providerCode)).
			Str("matched_by", matchedBy).
			Msg("BLOCKED: webhook provider does not match payment provider")
		return fmt.Errorf("%w: payment %s belongs to %s, webhook from %s",
			ErrWebhookProviderMismatch, paymentEntity.ID, paymentEntity.Provider, providerCode)
	}

	logger.Info().
		Str("payment_id", paymentEntity.ID.String()).
		Str("matched_by", matchedBy).
		Msg("Payment resolved for webhook")

	shop, shopErr := uc.shopRepo.FindByID(ctx, paymentEntity.ShopID)
	if shopErr != nil {
		return fmt.Errorf("%w: shop not found for payment: %v", ErrWebhookProcessing, shopErr)
	}
	ctx = tenant.WithTenant(ctx, shop)

	logger.Debug().Str("shop_id", shop.ID.String()).Str("shop_slug", shop.Slug).Msg("Tenant context injected for webhook processing")

	persistYengaIDs(paymentEntity, event)

	// 🆕 PR-126 FIX (Option B) : Retour anticipé AVANT BeginTx pour éviter les transactions inutiles
	if paymentEntity.IsTerminal() {
		escrowAlreadyCreated := false
		if paymentEntity.Metadata != nil {
			if created, ok := paymentEntity.Metadata["escrow_created"].(bool); ok && created {
				escrowAlreadyCreated = true
			}
		}

		// Si l'escrow est déjà créé, ou si le statut est identique et qu'il n'y a pas de commande liée
		if escrowAlreadyCreated || (event.Status == paymentEntity.Status && paymentEntity.OrderID == uuid.Nil) {
			logger.Info().Str("payment_id", paymentEntity.ID.String()).Msg("Payment already terminal, ignoring webhook")
			return nil
		}
	}

	// Verrouiller uniquement si on a réellement besoin de modifier quelque chose
	var postCommitConfirm bool
	var postCommitPayment *entity.Payment
	err = uc.runWebhookTx(ctx, logger, func(txCtx context.Context, paymentRepoTx repository.PaymentRepository, escrowRepoTx repository.EscrowAccountRepository) error {
	lockRef := event.ProviderRef
	if paymentEntity.ProviderRef != nil && strings.TrimSpace(*paymentEntity.ProviderRef) != "" {
		lockRef = *paymentEntity.ProviderRef
	}
	paymentEntity, err = paymentRepoTx.FindByProviderRefForUpdate(txCtx, providerCode, lockRef)
	if err != nil {
		return fmt.Errorf("failed to lock payment: %w", err)
	}

	// Re-vérifier sous verrou
	if paymentEntity.IsTerminal() && event.Status != paymentEntity.Status {
		logger.Error().
			Str("payment_id", paymentEntity.ID.String()).
			Str("current_status", string(paymentEntity.Status)).
			Str("webhook_status", string(event.Status)).
			Msg("CONFLICT: payment already terminal under lock, ignoring conflicting webhook (review required)")
		return nil
	}

	needsEscrowCreation := false

	if paymentEntity.IsTerminal() {
		escrowAlreadyCreated := false
		if paymentEntity.Metadata != nil {
			if created, ok := paymentEntity.Metadata["escrow_created"].(bool); ok && created {
				escrowAlreadyCreated = true
			}
		}

		if escrowAlreadyCreated {
			channelChanged := ApplyPayInChannelFromMeta(paymentEntity, event.Metadata, logger)
			if channelChanged {
				if updateErr := paymentRepoTx.UpdatePaymentMetadata(txCtx, paymentEntity.ID, paymentEntity.Metadata); updateErr != nil {
					logger.Error().Err(updateErr).Msg("Failed to persist pay-in channel on already-processed payment")
				}
			}
			logger.Info().Str("payment_id", paymentEntity.ID.String()).Msg("Payment already terminal and escrow already created, ignoring webhook")

			postCommitConfirm = true
			postCommitPayment = paymentEntity
			return nil
		}

		logger.Info().Str("payment_id", paymentEntity.ID.String()).Msg("Payment is terminal but escrow not created yet, proceeding with escrow creation")
		if event.Status == entity.PaymentStatusSuccess {
			if paymentEntity.AmountCents > 0 && (event.AmountCents <= 0 || event.AmountCents != paymentEntity.AmountCents) {
				logger.Error().
					Str("payment_id", paymentEntity.ID.String()).
					Int64("expected_cents", paymentEntity.AmountCents).
					Int64("received_cents", event.AmountCents).
					Msg("BLOCKED: webhook amount mismatch")
				return fmt.Errorf("%w: amount mismatch (expected %d, got %d)", ErrWebhookValidation, paymentEntity.AmountCents, event.AmountCents)
			}
			if curr := strings.TrimSpace(metaString(event.Metadata, "currency")); curr != "" && !strings.EqualFold(curr, string(paymentEntity.Currency)) {
				logger.Error().
					Str("payment_id", paymentEntity.ID.String()).
					Str("expected_currency", string(paymentEntity.Currency)).
					Str("received_currency", curr).
					Msg("BLOCKED: webhook currency mismatch")
				return fmt.Errorf("%w: currency mismatch (expected %s, got %s)", ErrWebhookValidation, paymentEntity.Currency, curr)
			}
		}
		needsEscrowCreation = true
	} else {
		switch event.Status {
		case entity.PaymentStatusSuccess:
			if paymentEntity.AmountCents > 0 && (event.AmountCents <= 0 || event.AmountCents != paymentEntity.AmountCents) {
				logger.Error().
					Str("payment_id", paymentEntity.ID.String()).
					Int64("expected_cents", paymentEntity.AmountCents).
					Int64("received_cents", event.AmountCents).
					Msg("BLOCKED: webhook amount mismatch")
				return fmt.Errorf("%w: amount mismatch (expected %d, got %d)",
					ErrWebhookValidation, paymentEntity.AmountCents, event.AmountCents)
			}
			if curr := strings.TrimSpace(metaString(event.Metadata, "currency")); curr != "" && !strings.EqualFold(curr, string(paymentEntity.Currency)) {
				logger.Error().
					Str("payment_id", paymentEntity.ID.String()).
					Str("expected_currency", string(paymentEntity.Currency)).
					Str("received_currency", curr).
					Msg("BLOCKED: webhook currency mismatch")
				return fmt.Errorf("%w: currency mismatch (expected %s, got %s)",
					ErrWebhookValidation, paymentEntity.Currency, curr)
			}
			successRef := markSuccessProviderRef(paymentEntity, event)
			if markErr := paymentEntity.MarkSuccess(successRef); markErr != nil {
				return fmt.Errorf("%w: mark success: %v", ErrWebhookProcessing, markErr)
			}
			ApplyPayInChannelFromMeta(paymentEntity, event.Metadata, logger)
			logger.Info().Str("payment_id", paymentEntity.ID.String()).Msg("Payment marked as SUCCESS")
			if event.Status == entity.PaymentStatusSuccess {
			if paymentEntity.AmountCents > 0 && (event.AmountCents <= 0 || event.AmountCents != paymentEntity.AmountCents) {
				logger.Error().
					Str("payment_id", paymentEntity.ID.String()).
					Int64("expected_cents", paymentEntity.AmountCents).
					Int64("received_cents", event.AmountCents).
					Msg("BLOCKED: webhook amount mismatch")
				return fmt.Errorf("%w: amount mismatch (expected %d, got %d)", ErrWebhookValidation, paymentEntity.AmountCents, event.AmountCents)
			}
			if curr := strings.TrimSpace(metaString(event.Metadata, "currency")); curr != "" && !strings.EqualFold(curr, string(paymentEntity.Currency)) {
				logger.Error().
					Str("payment_id", paymentEntity.ID.String()).
					Str("expected_currency", string(paymentEntity.Currency)).
					Str("received_currency", curr).
					Msg("BLOCKED: webhook currency mismatch")
				return fmt.Errorf("%w: currency mismatch (expected %s, got %s)", ErrWebhookValidation, paymentEntity.Currency, curr)
			}
		}
		needsEscrowCreation = true

		case entity.PaymentStatusFailed:
			reason := "unknown"
			if r, ok := event.Metadata["failure_reason"]; ok {
				if s, ok := r.(string); ok {
					reason = s
				}
			}
			if markErr := paymentEntity.MarkFailed(reason); markErr != nil {
				return fmt.Errorf("%w: mark failed: %v", ErrWebhookProcessing, markErr)
			}
			logger.Info().Str("payment_id", paymentEntity.ID.String()).Str("reason", reason).Msg("Payment marked as FAILED")

		case entity.PaymentStatusCancelled:
			if markErr := paymentEntity.MarkCancelled(); markErr != nil {
				return fmt.Errorf("%w: mark cancelled: %v", ErrWebhookProcessing, markErr)
			}
			logger.Info().Str("payment_id", paymentEntity.ID.String()).Msg("Payment marked as CANCELLED")

		case entity.PaymentStatusRefunded:
			if markErr := paymentEntity.MarkRefunded(); markErr != nil {
				return fmt.Errorf("%w: mark refunded: %v", ErrWebhookProcessing, markErr)
			}
			logger.Info().Str("payment_id", paymentEntity.ID.String()).Msg("Payment marked as REFUNDED")

		default:
			logger.Warn().Str("status", string(event.Status)).Msg("Unknown webhook status, ignoring")
			return nil
		}
	}

	shouldCreateEscrow := needsEscrowCreation &&
		event.Status == entity.PaymentStatusSuccess &&
		paymentEntity.Status == entity.PaymentStatusSuccess &&
		paymentEntity.Status != entity.PaymentStatusRefunded &&
		paymentEntity.Status != entity.PaymentStatusExpired &&
		paymentEntity.Status != entity.PaymentStatusFailed &&
		paymentEntity.Status != entity.PaymentStatusCancelled

	if shouldCreateEscrow {
		ApplyPayInChannelFromMeta(paymentEntity, event.Metadata, logger)

		isCredit := paymentEntity.ReferenceType != nil && (*paymentEntity.ReferenceType == "credit_installment" || *paymentEntity.ReferenceType == "credit_down_payment")

		if !isCredit && paymentEntity.OrderID != uuid.Nil {
			shopIDStr := paymentEntity.ShopID.String()
			rateBps := ResolveOnlineCommissionBps(txCtx, uc.commissionRateRepo, shopIDStr, logger)

			providerFeesCents := int64(0)
			if fees, ok := event.Metadata["payment_fees"].(float64); ok && fees > 0 && !math.IsNaN(fees) && !math.IsInf(fees, 0) {
				providerFeesCents = int64(math.Round(fees * 100))
				if providerFeesCents > paymentEntity.AmountCents {
					providerFeesCents = paymentEntity.AmountCents
				}
			}

			settlement := ComputeOrderSettlement(
				paymentEntity.AmountCents,
				providerFeesCents,
				rateBps,
			)

			paymentEntity.ProviderFeesCents = settlement.ProviderFeesCents
			paymentEntity.CommissionRateBps = settlement.CommissionRateBps
			paymentEntity.CommissionCents = settlement.CommissionCents

			if settlement.MerchantNetCents > 0 && escrowRepoTx != nil {
				orderID := paymentEntity.OrderID
				now := time.Now().UTC()

				escrow := &entity.EscrowAccount{
					ShopID:              paymentEntity.ShopID,
					OrderID:             &orderID,
					SourceType:          entity.EscrowSourceOrder,
					TotalAmountCents:    settlement.EscrowTotalCents,
					ReleasedAmountCents: 0,
					CommissionCents:     settlement.CommissionCents,
					Status:              entity.EscrowAccountFundsHeld,
					FundsHeldAt:         now,
					CreatedAt:           now,
					UpdatedAt:           now,
				}

				if createErr := escrowRepoTx.Create(txCtx, escrow); createErr != nil {
					return fmt.Errorf("failed to create escrow: %w", createErr)
				}

				if paymentEntity.Metadata == nil {
					paymentEntity.Metadata = make(map[string]interface{})
				}
				paymentEntity.Metadata["escrow_created"] = true
				paymentEntity.CommissionStatus = entity.CommissionStatusEscrowRetained
				delete(paymentEntity.Metadata, "escrow_pending")
				if updateErr := paymentRepoTx.Update(txCtx, paymentEntity); updateErr != nil {
					return fmt.Errorf("failed to update payment with escrow flag: %w", updateErr)
				}

				// tx commit géré par runWebhookTx
				logger.Info().
					Int64("gross_cents", settlement.GrossCents).
					Int64("provider_fees_cents", settlement.ProviderFeesCents).
					Int("commission_rate_bps", settlement.CommissionRateBps).
					Int64("commission_cents", settlement.CommissionCents).
					Int64("escrow_total_cents", settlement.EscrowTotalCents).
					Int64("merchant_net_cents", settlement.MerchantNetCents).
					Str("escrow_id", escrow.ID.String()).
					Msg("Funds locked in Escrow atomically (Phase 2 settlement)")

				postCommitConfirm = true
				postCommitPayment = paymentEntity

				return nil
			}
		}
	}

	if updateErr := paymentRepoTx.Update(txCtx, paymentEntity); updateErr != nil {
		return fmt.Errorf("%w: update payment: %v", ErrWebhookProcessing, updateErr)
	}

	logger.Info().Str("payment_id", paymentEntity.ID.String()).Str("status", string(paymentEntity.Status)).Msg("Webhook processed successfully")
		return nil
	})
	if err != nil {
		return err
	}

	if postCommitConfirm && postCommitPayment != nil {
		if ensureErr := uc.ensureOrderConfirmed(ctx, postCommitPayment, logger); ensureErr != nil {
			return fmt.Errorf("failed to ensure order confirmed: %w", ensureErr)
		}
	}

	return nil
}

func (uc *ProcessWebhookUsecase) runWebhookTx(
	ctx context.Context,
	logger *zerolog.Logger,
	fn func(
		txCtx context.Context,
		paymentRepoTx repository.PaymentRepository,
		escrowRepoTx repository.EscrowAccountRepository,
	) error,
) error {
	if uc.uow != nil {
		return uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			return fn(txCtx, uc.paymentRepo, uc.escrowRepo)
		})
	}
	if uc.txManager == nil {
		return fmt.Errorf("txManager is required for webhook processing")
	}
	tx, txErr := uc.txManager.BeginTx(ctx)
	if txErr != nil {
		return fmt.Errorf("failed to begin tx: %w", txErr)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			logger.Error().Err(rbErr).Msg("unexpected error during transaction rollback")
		}
	}()
	var escrowRepoTx repository.EscrowAccountRepository
	if uc.escrowRepo != nil {
		escrowRepoTx = uc.escrowRepo.WithTX(tx)
	}
	if err := fn(ctx, uc.paymentRepo.WithTX(tx), escrowRepoTx); err != nil {
		return err
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return fmt.Errorf("failed to commit: %w", commitErr)
	}
	return nil
}

// ============================================================
// ✅ PR-B FIX : MATCHING FAIL-CLOSED AVEC ERREURS TYPÉES
// ============================================================
func (uc *ProcessWebhookUsecase) resolvePaymentFromWebhookEvent(
	ctx context.Context,
	providerCode entity.PaymentProvider,
	event *payment.WebhookEvent,
) (*entity.Payment, string, error) {

	tryRef := func(ref, label string) (*entity.Payment, string, error) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return nil, "", nil
		}
		p, err := uc.paymentRepo.FindByProviderRef(ctx, providerCode, ref)
		if err != nil {
			if !errors.Is(err, repository.ErrPaymentNotFound) {
				return nil, "", fmt.Errorf("DB error looking up %s: %w", label, err)
			}
			return nil, "", nil
		}
		if p != nil {
			return p, label, nil
		}
		return nil, "", nil
	}

	if p, label, err := tryRef(event.ProviderRef, "provider_ref"); err != nil {
		return nil, "", err
	} else if p != nil {
		return p, label, nil
	}

	intentKeys := []string{
		"payment_intent_id", "paymentIntentId", "paymentIntentID",
		"payment_intent", "intent_id", "intentId",
		"transId", "transaction_id", "transactionId",
		"id",
	}

	for _, k := range intentKeys {
		v := metaString(event.Metadata, k)
		if v == "" {
			continue
		}
		if p, label, err := tryRef(v, "metadata."+k); err != nil {
			return nil, "", err
		} else if p != nil {
			return p, label, nil
		}
	}

	if ref := metaString(event.Metadata, "reference"); ref != "" {
		if pid, parseErr := uuid.Parse(ref); parseErr == nil {
			if _, tenantErr := tenant.FromContext(ctx); tenantErr == nil {
				p, err := uc.paymentRepo.FindByID(ctx, pid)
				if err != nil {
					if !errors.Is(err, repository.ErrPaymentNotFound) {
						return nil, "", fmt.Errorf("DB error looking up payment by ID: %w", err)
					}
				} else if p != nil && p.Provider == providerCode {
					return p, "reference_as_payment_id", nil
				}
			}
		}
	}

	orderIDStr := metaString(event.Metadata, "order_id")
	if orderIDStr == "" {
		if ref := metaString(event.Metadata, "reference"); strings.HasPrefix(ref, "ORDER-") {
			orderIDStr = strings.TrimPrefix(ref, "ORDER-")
		}
	}
	if orderIDStr != "" {
		if orderUUID, parseErr := uuid.Parse(orderIDStr); parseErr == nil {
			payments, searchErr := uc.paymentRepo.FindByOrderIDUnscoped(ctx, orderUUID)
			if searchErr != nil {
				if !errors.Is(searchErr, repository.ErrPaymentNotFound) {
					return nil, "", fmt.Errorf("DB error looking up payments by order ID: %w", searchErr)
				}
			} else if len(payments) > 0 {
				sameProvider := filterPaymentsByProvider(payments, providerCode)
				if len(sameProvider) == 0 {
					return nil, "", fmt.Errorf(
						"no %s payment for order %s (%d payment(s) exist for other providers)",
						providerCode, orderUUID, len(payments),
					)
				}
				chosen, err := pickBestPaymentForOrder(sameProvider)
				if err != nil {
					return nil, "", err
				}
				return chosen, "order_id_fallback", nil
			}
		}
	}

	return nil, "", fmt.Errorf("no payment matched webhook identifiers")
}

func filterPaymentsByProvider(payments []*entity.Payment, provider entity.PaymentProvider) []*entity.Payment {
	out := make([]*entity.Payment, 0, len(payments))
	for _, p := range payments {
		if p != nil && p.Provider == provider {
			out = append(out, p)
		}
	}
	return out
}

func pickBestPaymentForOrder(payments []*entity.Payment) (*entity.Payment, error) {
	if len(payments) == 0 {
		return nil, fmt.Errorf("no payments found for order")
	}
	if len(payments) == 1 {
		return payments[0], nil
	}
	return nil, fmt.Errorf("ambiguous payment state: %d payments exist for this order, and webhook lacks specific payment identifier. Manual reconciliation required", len(payments))
}

func persistYengaIDs(p *entity.Payment, event *payment.WebhookEvent) {
	if p.Metadata == nil {
		p.Metadata = make(map[string]interface{})
	}
	if p.ProviderRef != nil && *p.ProviderRef != "" {
		if _, ok := p.Metadata["payment_intent_id"]; !ok {
			p.Metadata["payment_intent_id"] = *p.ProviderRef
		}
	}
	ref := strings.TrimSpace(event.ProviderRef)
	if ref != "" && strings.HasPrefix(strings.ToUpper(ref), "YP") {
		p.Metadata["yenga_trans_id"] = ref
	}
	if intent := metaString(event.Metadata, "payment_intent_id", "paymentIntentId"); intent != "" {
		p.Metadata["payment_intent_id"] = intent
	}
}

func markSuccessProviderRef(p *entity.Payment, event *payment.WebhookEvent) string {
	if p.ProviderRef != nil && strings.TrimSpace(*p.ProviderRef) != "" {
		return *p.ProviderRef
	}
	if intent := metaString(event.Metadata, "payment_intent_id", "paymentIntentId"); intent != "" {
		return intent
	}
	return event.ProviderRef
}

func (uc *ProcessWebhookUsecase) ensureOrderConfirmed(ctx context.Context, paymentEntity *entity.Payment, logger *zerolog.Logger) error {
	if uc.orderRepo == nil || paymentEntity.OrderID == uuid.Nil {
		return nil
	}

	orderIDStr := paymentEntity.OrderID.String()
	order, err := uc.orderRepo.FindByID(ctx, orderIDStr)
	if err != nil || order == nil {
		if logger != nil {
			logger.Warn().Err(err).Str("order_id", orderIDStr).Msg("ensureOrderConfirmed: order not found")
		}
		return fmt.Errorf("order not found for payment: %w", err)
	}

	if order.Status != string(entity.OrderStatusPending) {
		return nil
	}

	if markErr := order.MarkAccepted(); markErr != nil {
		if logger != nil {
			logger.Error().Err(markErr).Str("order_id", orderIDStr).Msg("ensureOrderConfirmed: failed to mark order as accepted")
		}
		return fmt.Errorf("failed to mark order accepted: %w", markErr)
	}

	if updateErr := uc.orderRepo.UpdateOrder(ctx, order); updateErr != nil {
		if logger != nil {
			logger.Error().Err(updateErr).Str("order_id", orderIDStr).Msg("ensureOrderConfirmed: failed to update order")
		}
		return fmt.Errorf("failed to update order status: %w", updateErr)
	}

	if logger != nil {
		logger.Info().Str("order_id", orderIDStr).Msg("Order confirmed after payment SUCCESS (webhook)")
	}
	return nil
}

func (uc *ProcessWebhookUsecase) recordWebhook(
	ctx context.Context,
	provider entity.PaymentProvider,
	event *payment.WebhookEvent,
	payload []byte,
	signature string,
	signatureValid bool,
	_ string,
) (string, error) {
	if uc.db == nil {
		return "", fmt.Errorf("webhook inbox DB required")
	}

	var eventType, externalID string
	if event != nil {
		eventType = event.EventType
		externalID = event.ExternalID
	}

	payloadJSON, _ := json.Marshal(map[string]interface{}{
		"raw": string(payload),
	})

	claimID := uuid.New().String()

	query := `
		INSERT INTO payment_webhooks (
			provider, event_type, external_id, payload, signature,
			signature_validated, processing_error, processed, claim_id, claimed_at
		) VALUES ($1, $2, $3, $4, $5, $6, 'PROCESSING', false, $7, NOW())
		ON CONFLICT (provider, external_id) DO UPDATE SET
			processing_error = 'PROCESSING',
			processed = false,
			claim_id = $7,
			claimed_at = NOW(),
			payload = EXCLUDED.payload,
			signature = EXCLUDED.signature,
			signature_validated = EXCLUDED.signature_validated
		WHERE payment_webhooks.processed = false
		  AND payment_webhooks.dead_lettered = false
		  AND (
		        payment_webhooks.processing_error IS NULL
		     OR payment_webhooks.processing_error <> 'PROCESSING'
		     OR payment_webhooks.claim_id IS NULL
		     OR COALESCE(payment_webhooks.claimed_at, payment_webhooks.received_at) < NOW() - ($8::text || ' seconds')::interval
		  )
	`

	res, err := uc.db.ExecContext(ctx, query,
		provider, eventType, externalID, payloadJSON, signature, signatureValid, claimID, int(webhookClaimLease.Seconds()),
	)
	if err != nil {
		return "", err
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return "", fmt.Errorf("webhook claim rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return "", ErrWebhookAlreadyProcessed
	}

	return claimID, nil
}

func (uc *ProcessWebhookUsecase) markWebhookProcessed(ctx context.Context, provider entity.PaymentProvider, event *payment.WebhookEvent, claimID string) error {
	if uc.db == nil || event == nil || strings.TrimSpace(event.ExternalID) == "" {
		return nil
	}
	res, err := uc.db.ExecContext(ctx, `
		UPDATE payment_webhooks
		SET processed = true,
		    processing_error = NULL,
		    claim_id = NULL
		WHERE provider = $1 AND external_id = $2 AND claim_id = $3
		  AND processed = false AND dead_lettered = false
	`, provider, event.ExternalID, claimID)
	if err != nil {
		zerolog.Ctx(ctx).Error().Err(err).
			Str("external_id", event.ExternalID).
			Msg("Failed to mark webhook processed")
		return err
	}

	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("webhook finalization rows affected: %w", err)
	}
	if rows != 1 {
		return ErrWebhookClaimLost
	}
	return nil
}

func (uc *ProcessWebhookUsecase) markWebhookFailed(ctx context.Context, provider entity.PaymentProvider, event *payment.WebhookEvent, errMsg string, claimID string) error {
	if uc.db == nil || event == nil || strings.TrimSpace(event.ExternalID) == "" {
		return nil
	}
	res, err := uc.db.ExecContext(ctx, `
		UPDATE payment_webhooks
		SET processed = false,
		    processing_error = $3,
		    claim_id = NULL
		WHERE provider = $1 AND external_id = $2 AND claim_id = $4
		  AND processed = false AND dead_lettered = false
	`, provider, event.ExternalID, truncateErr(errMsg, 500), claimID)
	if err != nil {
		zerolog.Ctx(ctx).Error().Err(err).
			Str("external_id", event.ExternalID).
			Msg("Failed to mark webhook processing_error")
		return err
	}

	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("webhook finalization rows affected: %w", err)
	}
	if rows != 1 {
		return ErrWebhookClaimLost
	}
	return nil
}

func nullIfEmpty(s string) interface{} {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func truncateErr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
