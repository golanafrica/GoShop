package disputeusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/service"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

var (
	ErrDisputeAlreadyResolved = errors.New("dispute is already resolved or cancelled")
	ErrEscrowClaimConflict    = errors.New("escrow already claimed/released by concurrent resolve")
	ErrEscrowNotDisputed      = errors.New("cannot resolve dispute: escrow is not in disputed status")
	// No automatic provider cash-out is safe before a shared durable refund
	// reservation and refund-specific confirmation/clawback workflow exists.
	ErrDisputeRefundRequiresVerification = errors.New("customer-wins refund requires the verified refund workflow; dispute remains open")
)

// DisputeWalletCreditor shares the canonical net/gross ledger and debt sweep
// logic with other credits, inside the same transaction as release.
type DisputeWalletCreditor interface {
	ProcessCreditWithinTx(context.Context, repository.Tx, *walletusecase.CreditWalletRequest) (*walletusecase.CreditWalletResponse, error)
}

type disputeWalletContextCreditor interface {
	Execute(context.Context, *walletusecase.CreditWalletRequest) (*walletusecase.CreditWalletResponse, error)
}
// InstallmentEscrowReleaser libère les fonds séquestrés d'une commande échelonnée après résolution merchant_wins.
type InstallmentEscrowReleaser interface {
	ReleaseInstallmentEscrow(ctx context.Context, orderID string) error
}


type ResolveDisputeUsecase struct {
	disputeRepo     repository.DisputeRepository
	escrowRepo      repository.EscrowAccountRepository
	creditWallet    DisputeWalletCreditor
	txManager       repository.TxManager
	orderRepo       repository.OrderRepository
	notificationSvc service.NotificationService
	paymentRepo     repository.PaymentRepository
	uow             repository.UnitOfWork
installmentEscrowReader   repository.InstallmentEscrowReservationReader
installmentEscrowReleaser InstallmentEscrowReleaser
}

func NewResolveDisputeUsecase(
	disputeRepo repository.DisputeRepository,
	escrowRepo repository.EscrowAccountRepository,
	creditWallet DisputeWalletCreditor,
	txManager repository.TxManager,
	orderRepo repository.OrderRepository,
	notificationSvc service.NotificationService,
	paymentRepo repository.PaymentRepository,
) *ResolveDisputeUsecase {
	return &ResolveDisputeUsecase{
		disputeRepo:     disputeRepo,
		escrowRepo:      escrowRepo,
		creditWallet:    creditWallet,
		txManager:       txManager,
		orderRepo:       orderRepo,
		notificationSvc: notificationSvc,
		paymentRepo:     paymentRepo,
	}
}

func (uc *ResolveDisputeUsecase) WithUnitOfWork(uow repository.UnitOfWork) *ResolveDisputeUsecase {
	uc.uow = uow
	return uc
}

func (uc *ResolveDisputeUsecase) WithInstallmentEscrow(
	reader repository.InstallmentEscrowReservationReader,
	releaser InstallmentEscrowReleaser,
) *ResolveDisputeUsecase {
	uc.installmentEscrowReader = reader
	uc.installmentEscrowReleaser = releaser
	return uc
}

type ResolveDisputeRequest struct {
	DisputeID  uuid.UUID
	Resolution string
	Notes      string
	ResolverID uuid.UUID
}

func isActiveDispute(dispute *entity.Dispute) bool {
	return dispute != nil && (dispute.Status == entity.DisputeStatusPending || dispute.Status == entity.DisputeStatusUnderReview)
}

func (uc *ResolveDisputeUsecase) Execute(ctx context.Context, req *ResolveDisputeRequest) (_ *entity.Dispute, err error) {
	logger := zerolog.Ctx(ctx)
	if req == nil {
		return nil, errors.New("resolution request required")
	}
	switch req.Resolution {
	case "customer_wins":
		// Fail before any provider or database mutation. The older direct
		// provider call had no durable reservation and could resend cash-out.
		return nil, errors.Join(ErrDisputeRefundRequiresVerification, repository.ErrRefundResponsibilityReview)
	case "merchant_wins":
	default:
		return nil, errors.New("invalid resolution: must be 'merchant_wins' or 'customer_wins'")
	}

	dispute, err := uc.disputeRepo.FindByID(ctx, req.DisputeID)
	if err != nil {
		return nil, fmt.Errorf("dispute lookup: %w", err)
	}
	if !isActiveDispute(dispute) {
		return nil, ErrDisputeAlreadyResolved
	}
	// Preserve PR176's protection before entering the merchant-wins route.
	// Fail closed if the adjudication capability or evidence cannot be read.
	adjudications, ok := uc.paymentRepo.(repository.RefundDisputeAdjudicationRepository)
	if !ok {
		return nil, errors.New("refund adjudication repository unavailable")
	}
	active, err := adjudications.HasActiveRefundDisputeAdjudication(ctx, dispute.ID)
	if err != nil {
		return nil, fmt.Errorf("check refund adjudication: %w", err)
	}
	if active {
		return nil, repository.ErrRefundResponsibilityReview
	}

	orderID := dispute.OrderID.String()
	escrow, err := uc.escrowRepo.FindByOrderID(ctx, orderID)
if err != nil && uc.installmentEscrowReader != nil && (errors.Is(err, repository.ErrEscrowNotFound) || errors.Is(err, sql.ErrNoRows)) {
	escrow = nil
	err = nil
}
	if err != nil {
		return nil, fmt.Errorf("escrow lookup: %w", err)
	}
	if escrow == nil {
if uc.installmentEscrowReader != nil {
	hasReservation, resErr := uc.installmentEscrowReader.HasReservationForOrder(ctx, dispute.OrderID)
	if resErr != nil {
		return nil, fmt.Errorf("installment escrow reservation lookup: %w", resErr)
	}
	if hasReservation {
		return uc.resolveInstallmentMerchantWins(ctx, req, dispute, adjudications)
	}
}
		return nil, ErrEscrowNotDisputed
	}
	if uc.uow != nil {
		if ctxCreditor, ok := uc.creditWallet.(disputeWalletContextCreditor); ok {
			var (
				current *entity.Dispute
				order   *entity.Order
			)
			if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
				lockedEscrow, err := uc.escrowRepo.FindByIDForUpdate(txCtx, escrow.ID.String())
				if err != nil {
					return fmt.Errorf("lock escrow: %w", err)
				}
				if lockedEscrow == nil || lockedEscrow.OrderID == nil || *lockedEscrow.OrderID != dispute.OrderID ||
					lockedEscrow.Status != entity.EscrowAccountDisputed || lockedEscrow.ReleasedAmountCents != 0 {
					return ErrEscrowNotDisputed
				}

				reloaded, err := uc.disputeRepo.FindByID(txCtx, req.DisputeID)
				if err != nil {
					return fmt.Errorf("re-read locked dispute: %w", err)
				}
				if !isActiveDispute(reloaded) || reloaded.OrderID != dispute.OrderID || reloaded.ShopID != dispute.ShopID {
					return ErrDisputeAlreadyResolved
				}
				verifiedOrder, err := uc.orderRepo.FindByIDAdmin(txCtx, orderID)
				if err != nil {
					return fmt.Errorf("verify dispute order: %w", err)
				}
				if verifiedOrder == nil || verifiedOrder.ShopID != reloaded.ShopID.String() {
					return errors.New("dispute order/shop mismatch")
				}

				active, err := adjudications.HasActiveRefundDisputeAdjudication(txCtx, reloaded.ID)
				if err != nil {
					return fmt.Errorf("recheck refund adjudication: %w", err)
				}
				if active {
					return repository.ErrRefundResponsibilityReview
				}

				merchantAmount := lockedEscrow.GetMerchantAmount()
				if merchantAmount <= 0 || lockedEscrow.CommissionCents < 0 || merchantAmount > lockedEscrow.TotalAmountCents {
					return errors.New("invalid dispute escrow amount")
				}
				claimed, err := uc.escrowRepo.ClaimRelease(txCtx, lockedEscrow.ID.String(), entity.EscrowAccountDisputed, merchantAmount)
				if err != nil {
					return fmt.Errorf("claim release: %w", err)
				}
				if !claimed {
					return ErrEscrowClaimConflict
				}

				shopCtx := tenant.WithTenant(txCtx, &entity.Shop{ID: reloaded.ShopID})
				refType := "dispute_resolution"
				refID := reloaded.ID.String()
				description := fmt.Sprintf("Merchant-wins dispute resolution (order %s)", orderID)
				if _, err := ctxCreditor.Execute(shopCtx, &walletusecase.CreditWalletRequest{
					ShopID:          reloaded.ShopID.String(),
					AmountCents:     merchantAmount,
					TransactionType: entity.WalletTxSaleCredit,
					ReferenceType:   &refType,
					ReferenceID:     &refID,
					Description:     &description,
				}); err != nil {
					return fmt.Errorf("credit dispute merchant wallet: %w", err)
				}

				reloaded.Status = entity.DisputeStatusResolvedMerchant
				reloaded.ResolutionNotes = &req.Notes
				reloaded.UpdatedAt = time.Now().UTC()
				if err := uc.disputeRepo.Update(txCtx, reloaded); err != nil {
					return fmt.Errorf("update dispute: %w", err)
				}
				current = reloaded
				order = verifiedOrder
				return nil
			}); err != nil {
				return nil, err
			}

			if uc.notificationSvc != nil {
				notifyCtx := tenant.WithTenant(context.Background(), &entity.Shop{ID: current.ShopID})
				if notifyErr := uc.notificationSvc.NotifyClientDisputeResolved(notifyCtx, order.CustomerID, orderID, req.Resolution, 0); notifyErr != nil {
					logger.Warn().Err(notifyErr).Msg("Failed to send client dispute notification")
				}
				if notifyErr := uc.notificationSvc.NotifyMerchantDisputeResolved(notifyCtx, current.ShopID.String(), orderID, req.Resolution); notifyErr != nil {
					logger.Warn().Err(notifyErr).Msg("Failed to send merchant dispute notification")
				}
			}
			logger.Info().Str("dispute_id", current.ID.String()).Msg("Dispute resolved in favor of merchant")
			return current, nil
		}
	}

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin resolve transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
				err = errors.Join(err, fmt.Errorf("rollback resolve transaction: %w", rollbackErr))
			}
		}
	}()

	disputeRepoTx := uc.disputeRepo.WithTX(tx)
	escrowRepoTx := uc.escrowRepo.WithTX(tx)

	// Serialize with dispute opening and escrow-release claims. The
	// pre-transaction snapshot is only used to locate the row, never to write.
	escrow, err = escrowRepoTx.FindByIDForUpdate(ctx, escrow.ID.String())
	if err != nil {
		return nil, fmt.Errorf("lock escrow: %w", err)
	}
	if escrow == nil || escrow.OrderID == nil || *escrow.OrderID != dispute.OrderID ||
		escrow.Status != entity.EscrowAccountDisputed || escrow.ReleasedAmountCents != 0 {
		return nil, ErrEscrowNotDisputed
	}

	current, err := disputeRepoTx.FindByID(ctx, req.DisputeID)
	if err != nil {
		return nil, fmt.Errorf("re-read locked dispute: %w", err)
	}
	if !isActiveDispute(current) || current.OrderID != dispute.OrderID || current.ShopID != dispute.ShopID {
		return nil, ErrDisputeAlreadyResolved
	}
	order, err := uc.orderRepo.WithTX(tx).FindByIDAdmin(ctx, orderID)
	if err != nil {
		return nil, fmt.Errorf("verify dispute order: %w", err)
	}
	if order == nil || order.ShopID != current.ShopID.String() {
		return nil, errors.New("dispute order/shop mismatch")
	}

	// Recheck after locking the escrow; 079/085 also fence concurrent order
	// holds and contradictory dispute updates at the database level.
	adjudicationsTx, ok := uc.paymentRepo.WithTX(tx).(repository.RefundDisputeAdjudicationRepository)
	if !ok {
		return nil, errors.New("transactional refund adjudication repository unavailable")
	}
	active, err = adjudicationsTx.HasActiveRefundDisputeAdjudication(ctx, current.ID)
	if err != nil {
		return nil, fmt.Errorf("recheck refund adjudication: %w", err)
	}
	if active {
		return nil, repository.ErrRefundResponsibilityReview
	}

	if uc.creditWallet == nil {
		return nil, errors.New("dispute wallet creditor unavailable")
	}
	merchantAmount := escrow.GetMerchantAmount()
	if merchantAmount <= 0 || escrow.CommissionCents < 0 || merchantAmount > escrow.TotalAmountCents {
		return nil, errors.New("invalid dispute escrow amount")
	}
	claimed, err := escrowRepoTx.ClaimRelease(ctx, escrow.ID.String(), entity.EscrowAccountDisputed, merchantAmount)
	if err != nil {
		return nil, fmt.Errorf("claim release: %w", err)
	}
	if !claimed {
		return nil, ErrEscrowClaimConflict
	}

	shopCtx := tenant.WithTenant(ctx, &entity.Shop{ID: current.ShopID})
	refType := "dispute_resolution"
	refID := current.ID.String()
	description := fmt.Sprintf("Merchant-wins dispute resolution (order %s)", orderID)
	if _, err := uc.creditWallet.ProcessCreditWithinTx(shopCtx, tx, &walletusecase.CreditWalletRequest{
		ShopID:          current.ShopID.String(),
		AmountCents:     merchantAmount,
		TransactionType: entity.WalletTxSaleCredit,
		ReferenceType:   &refType,
		ReferenceID:     &refID,
		Description:     &description,
	}); err != nil {
		return nil, fmt.Errorf("credit dispute merchant wallet: %w", err)
	}

	current.Status = entity.DisputeStatusResolvedMerchant
	current.ResolutionNotes = &req.Notes
	current.UpdatedAt = time.Now().UTC()
	if err := disputeRepoTx.Update(ctx, current); err != nil {
		return nil, fmt.Errorf("update dispute: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit dispute resolution: %w", err)
	}
	committed = true

	if uc.notificationSvc != nil {
		notifyCtx := tenant.WithTenant(context.Background(), &entity.Shop{ID: current.ShopID})
		if notifyErr := uc.notificationSvc.NotifyClientDisputeResolved(notifyCtx, order.CustomerID, orderID, req.Resolution, 0); notifyErr != nil {
			logger.Warn().Err(notifyErr).Msg("Failed to send client dispute notification")
		}
		if notifyErr := uc.notificationSvc.NotifyMerchantDisputeResolved(notifyCtx, current.ShopID.String(), orderID, req.Resolution); notifyErr != nil {
			logger.Warn().Err(notifyErr).Msg("Failed to send merchant dispute notification")
		}
	}
	logger.Info().Str("dispute_id", current.ID.String()).Msg("Dispute resolved in favor of merchant")
	return current, nil
}
func (uc *ResolveDisputeUsecase) resolveInstallmentMerchantWins(ctx context.Context, req *ResolveDisputeRequest, dispute *entity.Dispute, adjudications repository.RefundDisputeAdjudicationRepository) (_ *entity.Dispute, err error) {
logger := zerolog.Ctx(ctx)
orderID := dispute.OrderID.String()
var (
current *entity.Dispute
order   *entity.Order
)
if uc.uow != nil {
if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
reloaded, err := uc.disputeRepo.FindByID(txCtx, req.DisputeID)
if err != nil {
return fmt.Errorf("re-read locked dispute: %w", err)
}
if !isActiveDispute(reloaded) || reloaded.OrderID != dispute.OrderID || reloaded.ShopID != dispute.ShopID {
return ErrDisputeAlreadyResolved
}
verifiedOrder, err := uc.orderRepo.FindByIDAdmin(txCtx, orderID)
if err != nil {
return fmt.Errorf("verify dispute order: %w", err)
}
if verifiedOrder == nil || verifiedOrder.ShopID != reloaded.ShopID.String() {
return errors.New("dispute order/shop mismatch")
}
active, err := adjudications.HasActiveRefundDisputeAdjudication(txCtx, reloaded.ID)
if err != nil {
return fmt.Errorf("recheck refund adjudication: %w", err)
}
if active {
return repository.ErrRefundResponsibilityReview
}
hasReservation, err := uc.installmentEscrowReader.HasReservationForOrder(txCtx, reloaded.OrderID)
if err != nil {
return fmt.Errorf("recheck installment escrow reservation: %w", err)
}
if !hasReservation {
return ErrEscrowNotDisputed
}
if entity.OrderStatus(verifiedOrder.Status) == entity.OrderStatusDelivered && uc.installmentEscrowReleaser == nil {
return errors.New("installment escrow releaser unavailable")
}
reloaded.Status = entity.DisputeStatusResolvedMerchant
reloaded.ResolutionNotes = &req.Notes
reloaded.UpdatedAt = time.Now().UTC()
if err := uc.disputeRepo.Update(txCtx, reloaded); err != nil {
return fmt.Errorf("update dispute: %w", err)
}
current = reloaded
order = verifiedOrder
return nil
}); err != nil {
return nil, err
}
} else {
tx, err := uc.txManager.BeginTx(ctx)
if err != nil {
return nil, fmt.Errorf("begin resolve transaction: %w", err)
}
committed := false
defer func() {
if !committed {
if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
err = errors.Join(err, fmt.Errorf("rollback resolve transaction: %w", rollbackErr))
}
}
}()
disputeRepoTx := uc.disputeRepo.WithTX(tx)
orderRepoTx := uc.orderRepo.WithTX(tx)
adjudicationsTx, ok := uc.paymentRepo.WithTX(tx).(repository.RefundDisputeAdjudicationRepository)
if !ok {
return nil, errors.New("transactional refund adjudication repository unavailable")
}
reloaded, err := disputeRepoTx.FindByID(ctx, req.DisputeID)
if err != nil {
return nil, fmt.Errorf("re-read locked dispute: %w", err)
}
if !isActiveDispute(reloaded) || reloaded.OrderID != dispute.OrderID || reloaded.ShopID != dispute.ShopID {
return nil, ErrDisputeAlreadyResolved
}
verifiedOrder, err := orderRepoTx.FindByIDAdmin(ctx, orderID)
if err != nil {
return nil, fmt.Errorf("verify dispute order: %w", err)
}
if verifiedOrder == nil || verifiedOrder.ShopID != reloaded.ShopID.String() {
return nil, errors.New("dispute order/shop mismatch")
}
active, err := adjudicationsTx.HasActiveRefundDisputeAdjudication(ctx, reloaded.ID)
if err != nil {
return nil, fmt.Errorf("recheck refund adjudication: %w", err)
}
if active {
return nil, repository.ErrRefundResponsibilityReview
}
hasReservation, err := uc.installmentEscrowReader.HasReservationForOrder(ctx, reloaded.OrderID)
if err != nil {
return nil, fmt.Errorf("recheck installment escrow reservation: %w", err)
}
if !hasReservation {
return nil, ErrEscrowNotDisputed
}
if entity.OrderStatus(verifiedOrder.Status) == entity.OrderStatusDelivered && uc.installmentEscrowReleaser == nil {
return nil, errors.New("installment escrow releaser unavailable")
}
reloaded.Status = entity.DisputeStatusResolvedMerchant
reloaded.ResolutionNotes = &req.Notes
reloaded.UpdatedAt = time.Now().UTC()
if err := disputeRepoTx.Update(ctx, reloaded); err != nil {
return nil, fmt.Errorf("update dispute: %w", err)
}
if err := tx.Commit(); err != nil {
return nil, fmt.Errorf("commit dispute resolution: %w", err)
}
committed = true
current = reloaded
order = verifiedOrder
}
if entity.OrderStatus(order.Status) == entity.OrderStatusDelivered && uc.installmentEscrowReleaser != nil {
shopCtx := tenant.WithTenant(ctx, &entity.Shop{ID: current.ShopID})
if err := uc.installmentEscrowReleaser.ReleaseInstallmentEscrow(shopCtx, orderID); err != nil {
return nil, fmt.Errorf("release installment escrow after merchant_wins: %w", err)
}
}
if uc.notificationSvc != nil {
notifyCtx := tenant.WithTenant(context.Background(), &entity.Shop{ID: current.ShopID})
if notifyErr := uc.notificationSvc.NotifyClientDisputeResolved(notifyCtx, order.CustomerID, orderID, req.Resolution, 0); notifyErr != nil {
logger.Warn().Err(notifyErr).Msg("Failed to send client dispute notification")
}
if notifyErr := uc.notificationSvc.NotifyMerchantDisputeResolved(notifyCtx, current.ShopID.String(), orderID, req.Resolution); notifyErr != nil {
logger.Warn().Err(notifyErr).Msg("Failed to send merchant dispute notification")
}
}
logger.Info().Str("dispute_id", current.ID.String()).Msg("Dispute resolved in favor of merchant")
return current, nil
}
