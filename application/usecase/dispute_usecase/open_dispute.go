package disputeusecase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/rs/zerolog"
)

// ============================================================
// OPEN DISPUTE USECASE
// ============================================================
// Ouverture de litige atomique.
//
// Chemins :
//  1. escrow funds_held       → Create(dispute) + escrow.Dispute() (bloque auto-release)
//  2. escrow released         → Create(dispute) SEULEMENT (fonds déjà chez le marchand ;
//                               remboursement post-release soumis au flux vérifié)
//  3. installment reservation → Create(dispute) SEULEMENT (pas de ligne escrow_accounts)
//  Autres statuts (refunded, disputed, partial…) → refus
// ============================================================

var ErrActiveDispute = errors.New("an active dispute already exists for this order")

type OpenDisputeUsecase struct {
	disputeRepo             repository.DisputeRepository
	orderRepo               repository.OrderRepository
	escrowRepo              repository.EscrowAccountRepository
	installmentEscrowReader repository.InstallmentEscrowReservationReader
	txManager               repository.TxManager
	uow                     repository.UnitOfWork
}

func NewOpenDisputeUsecase(
	disputeRepo repository.DisputeRepository,
	orderRepo repository.OrderRepository,
	escrowRepo repository.EscrowAccountRepository,
	txManager repository.TxManager,
) *OpenDisputeUsecase {
	return &OpenDisputeUsecase{
		disputeRepo: disputeRepo,
		orderRepo:   orderRepo,
		escrowRepo:  escrowRepo,
		txManager:   txManager,
	}
}

func (uc *OpenDisputeUsecase) WithUnitOfWork(uow repository.UnitOfWork) *OpenDisputeUsecase {
	uc.uow = uow
	return uc
}

func (uc *OpenDisputeUsecase) WithInstallmentEscrowReader(r repository.InstallmentEscrowReservationReader) *OpenDisputeUsecase {
	uc.installmentEscrowReader = r
	return uc
}

type OpenDisputeRequest struct {
	OrderID       string
	ShopID        uuid.UUID
	InitiatorID   uuid.UUID
	InitiatorRole entity.InitiatorRole
	Reason        string
}

func (uc *OpenDisputeUsecase) Execute(ctx context.Context, req *OpenDisputeRequest) (_ *entity.Dispute, err error) {
	logger := zerolog.Ctx(ctx)
	if req == nil {
		return nil, errors.New("open dispute request required")
	}
	shop, err := tenant.FromContext(ctx)
	if err != nil || shop.ID != req.ShopID {
		return nil, errors.New("dispute shop does not match tenant")
	}
	orderUUID, err := uuid.Parse(req.OrderID)
	if err != nil {
		return nil, fmt.Errorf("invalid order_id: %w", err)
	}

	order, err := uc.orderRepo.FindByID(ctx, req.OrderID)
	if err != nil {
		return nil, fmt.Errorf("order lookup: %w", err)
	}
	if order == nil || order.ShopID != req.ShopID.String() {
		return nil, errors.New("dispute order does not belong to shop")
	}

	// Locate escrow, then lock and re-read within the transaction. Never use
	// the old status to overwrite a release performed by another worker.
	escrow, err := uc.escrowRepo.FindByOrderID(ctx, req.OrderID)
	if err != nil {
		if uc.installmentEscrowReader != nil && (errors.Is(err, sql.ErrNoRows) || strings.Contains(strings.ToLower(err.Error()), "not found")) {
			escrow = nil
			err = nil
		} else {
		return nil, fmt.Errorf("escrow lookup: %w", err)
		}
	}
	isInstallmentEscrow := false
	if escrow == nil {
		if uc.installmentEscrowReader != nil {
			hasReservation, err := uc.installmentEscrowReader.HasReservationForOrder(ctx, orderUUID)
			if err != nil {
				return nil, fmt.Errorf("installment escrow reservation lookup: %w", err)
			}
			if hasReservation {
				isInstallmentEscrow = true
			}
		}
		if !isInstallmentEscrow {
			return nil, errors.New("escrow not found for this order")
		}
	}

	switch entity.OrderStatus(order.Status) {
	case entity.OrderStatusConfirmed, entity.OrderStatusOutForDelivery, entity.OrderStatusDelivered:
	case entity.OrderStatusPending:
		if !isInstallmentEscrow {
			return nil, fmt.Errorf("cannot open dispute for order status: %s", order.Status)
		}
	default:
		return nil, fmt.Errorf("cannot open dispute for order status: %s", order.Status)
	}

	if uc.uow != nil {
		var (
			newDispute  *entity.Dispute
			postRelease bool
		)
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			if locker, ok := uc.orderRepo.(repository.OrderLockingReader); ok {
				if _, err := locker.FindByIDForUpdate(txCtx, req.OrderID); err != nil {
					return fmt.Errorf("échec du verrouillage de la commande: %w", err)
				}
			}

			if isInstallmentEscrow {
				hasReservation, err := uc.installmentEscrowReader.HasReservationForOrder(txCtx, orderUUID)
				if err != nil {
					return fmt.Errorf("installment escrow reservation lookup: %w", err)
				}
				if !hasReservation {
					return errors.New("escrow not found for this order")
				}
				active, err := uc.disputeRepo.ExistsByOrderID(txCtx, orderUUID)
				if err != nil {
					return fmt.Errorf("check active dispute: %w", err)
				}
				if active {
					return ErrActiveDispute
				}

				now := time.Now().UTC()
				created := &entity.Dispute{
					ID:            uuid.New(),
					OrderID:       orderUUID,
					ShopID:        req.ShopID,
					InitiatorID:   req.InitiatorID,
					InitiatorRole: req.InitiatorRole,
					Reason:        req.Reason,
					Status:        entity.DisputeStatusPending,
					CreatedAt:     now,
					UpdatedAt:     now,
				}
				if err := uc.disputeRepo.Create(txCtx, created); err != nil {
					var pgErr *pq.Error
					if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.Constraint == "uq_disputes_one_active_order" {
						return ErrActiveDispute
					}
					return fmt.Errorf("create dispute: %w", err)
				}
				newDispute = created
				return nil
			}

			lockedEscrow, err := uc.escrowRepo.FindByIDForUpdate(txCtx, escrow.ID.String())
			if err != nil {
				return fmt.Errorf("lock escrow: %w", err)
			}
			if lockedEscrow == nil || lockedEscrow.OrderID == nil || *lockedEscrow.OrderID != orderUUID {
				return errors.New("escrow order mismatch")
			}
			active, err := uc.disputeRepo.ExistsByOrderID(txCtx, orderUUID)
			if err != nil {
				return fmt.Errorf("check active dispute: %w", err)
			}
			if active {
				return ErrActiveDispute
			}

			switch lockedEscrow.Status {
			case entity.EscrowAccountFundsHeld, entity.EscrowAccountFullyReleased:
			default:
				return fmt.Errorf("cannot open dispute: escrow is already %s", lockedEscrow.Status)
			}
			postRelease = lockedEscrow.Status == entity.EscrowAccountFullyReleased

			now := time.Now().UTC()
			created := &entity.Dispute{
				ID:            uuid.New(),
				OrderID:       orderUUID,
				ShopID:        req.ShopID,
				InitiatorID:   req.InitiatorID,
				InitiatorRole: req.InitiatorRole,
				Reason:        req.Reason,
				Status:        entity.DisputeStatusPending,
				CreatedAt:     now,
				UpdatedAt:     now,
			}

			if err := uc.disputeRepo.Create(txCtx, created); err != nil {
				var pgErr *pq.Error
				if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.Constraint == "uq_disputes_one_active_order" {
					return ErrActiveDispute
				}
				return fmt.Errorf("create dispute: %w", err)
			}
			if !postRelease {
				if err := lockedEscrow.Dispute(); err != nil {
					return fmt.Errorf("mark escrow disputed: %w", err)
				}
				lockedEscrow.ShopID = req.ShopID
				if err := uc.escrowRepo.Update(txCtx, lockedEscrow); err != nil {
					return fmt.Errorf("update escrow status: %w", err)
				}
			}
			escrow = lockedEscrow
			newDispute = created
			return nil
		}); err != nil {
			return nil, err
		}

		escrowStatus := "installment_reservation"
		if !isInstallmentEscrow && escrow != nil {
			escrowStatus = string(escrow.Status)
		}
		logger.Info().
			Str("dispute_id", newDispute.ID.String()).
			Str("order_id", req.OrderID).
			Str("escrow_status", escrowStatus).
			Bool("post_release", postRelease).
			Msg("Dispute opened atomically")
		return newDispute, nil
	}

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin open dispute transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
				err = errors.Join(err, fmt.Errorf("rollback open dispute transaction: %w", rollbackErr))
			}
		}
	}()

	disputeRepoTx := uc.disputeRepo.WithTX(tx)
	escrowRepoTx := uc.escrowRepo.WithTX(tx)
	orderRepoTx := uc.orderRepo.WithTX(tx)
	if locker, ok := orderRepoTx.(repository.OrderLockingReader); ok {
		if _, err := locker.FindByIDForUpdate(ctx, req.OrderID); err != nil {
			return nil, fmt.Errorf("échec du verrouillage de la commande: %w", err)
		}
	}

	var postRelease bool
	if isInstallmentEscrow {
		readerTx := uc.installmentEscrowReader
			if txRes, ok := uc.installmentEscrowReader.(interface{ WithTX(repository.Tx) repository.InstallmentEscrowReservationRepository }); ok { if r, ok := txRes.WithTX(tx).(repository.InstallmentEscrowReservationReader); ok { readerTx = r } }
		hasReservation, err := readerTx.HasReservationForOrder(ctx, orderUUID)
		if err != nil {
			return nil, fmt.Errorf("installment escrow reservation lookup: %w", err)
		}
		if !hasReservation {
			return nil, errors.New("escrow not found for this order")
		}
	} else {
		escrow, err = escrowRepoTx.FindByIDForUpdate(ctx, escrow.ID.String())
		if err != nil {
			return nil, fmt.Errorf("lock escrow: %w", err)
		}
		if escrow == nil || escrow.OrderID == nil || *escrow.OrderID != orderUUID {
			return nil, errors.New("escrow order mismatch")
		}
	}

	active, err := disputeRepoTx.ExistsByOrderID(ctx, orderUUID)
	if err != nil {
		return nil, fmt.Errorf("check active dispute: %w", err)
	}
	if active {
		return nil, ErrActiveDispute
	}

	if !isInstallmentEscrow {
		switch escrow.Status {
		case entity.EscrowAccountFundsHeld, entity.EscrowAccountFullyReleased:
		default:
			return nil, fmt.Errorf("cannot open dispute: escrow is already %s", escrow.Status)
		}
		postRelease = escrow.Status == entity.EscrowAccountFullyReleased
	}

	now := time.Now().UTC()
	newDispute := &entity.Dispute{
		ID:            uuid.New(),
		OrderID:       orderUUID,
		ShopID:        req.ShopID,
		InitiatorID:   req.InitiatorID,
		InitiatorRole: req.InitiatorRole,
		Reason:        req.Reason,
		Status:        entity.DisputeStatusPending,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	if err := disputeRepoTx.Create(ctx, newDispute); err != nil {
		var pgErr *pq.Error
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.Constraint == "uq_disputes_one_active_order" {
			return nil, ErrActiveDispute
		}
		return nil, fmt.Errorf("create dispute: %w", err)
	}
	if !isInstallmentEscrow && !postRelease {
		if err := escrow.Dispute(); err != nil {
			return nil, fmt.Errorf("mark escrow disputed: %w", err)
		}
		escrow.ShopID = req.ShopID
		if err := escrowRepoTx.Update(ctx, escrow); err != nil {
			return nil, fmt.Errorf("update escrow status: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit open dispute: %w", err)
	}
	committed = true

	escrowStatus := "installment_reservation"
	if !isInstallmentEscrow && escrow != nil {
		escrowStatus = string(escrow.Status)
	}
	logger.Info().
		Str("dispute_id", newDispute.ID.String()).
		Str("order_id", req.OrderID).
		Str("escrow_status", escrowStatus).
		Bool("post_release", postRelease).
		Msg("Dispute opened atomically")
	return newDispute, nil
}
