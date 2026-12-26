package walletusecase

import (
	"context"
	"fmt"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

// ReleaseHeldWalletRequest libère un montant held (ex: redeem voucher tontine)
type ReleaseHeldWalletRequest struct {
	ShopID        string  `json:"shop_id"`
	AmountCents   int64   `json:"amount_cents"`
	ReferenceType *string `json:"reference_type,omitempty"`
	ReferenceID   *string `json:"reference_id,omitempty"`
	Description   *string `json:"description,omitempty"`
}

func (r *ReleaseHeldWalletRequest) Validate() error {
	if r.ShopID == "" {
		return fmt.Errorf("shop_id is required")
	}
	if r.AmountCents <= 0 {
		return fmt.Errorf("amount_cents must be positive")
	}
	return nil
}

type ReleaseHeldWalletResponse struct {
	ShopID              string `json:"shop_id"`
	BalanceCents        int64  `json:"balance_cents"`
	HeldCents           int64  `json:"held_cents"`
	RefundReservedCents int64  `json:"refund_reserved_cents"`
	AvailableCents      int64  `json:"available_cents"`
	ReleasedCents       int64  `json:"released_cents"`
	SweptCents          int64  `json:"swept_cents,omitempty"`
	DebtCents           int64  `json:"debt_cents,omitempty"`
}

type ReleaseHeldWalletUsecase struct {
	walletRepo repository.MerchantWalletRepository
	txnRepo    repository.WalletTransactionRepository
	txManager  repository.TxManager
	uow        repository.UnitOfWork
}

func NewReleaseHeldWalletUsecase(
	walletRepo repository.MerchantWalletRepository,
	txnRepo repository.WalletTransactionRepository,
	txManager repository.TxManager,
) *ReleaseHeldWalletUsecase {
	return &ReleaseHeldWalletUsecase{
		walletRepo: walletRepo,
		txnRepo:    txnRepo,
		txManager:  txManager,
	}
}

func (uc *ReleaseHeldWalletUsecase) WithUnitOfWork(uow repository.UnitOfWork) *ReleaseHeldWalletUsecase {
	uc.uow = uow
	return uc
}

// Execute libère du held (disponible ↑), puis sweepe la dette résiduelle
func (uc *ReleaseHeldWalletUsecase) Execute(ctx context.Context, req *ReleaseHeldWalletRequest) (*ReleaseHeldWalletResponse, error) {
	logger := zerolog.Ctx(ctx)

	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("validation error: %w", err)
	}

	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if shop.ID.String() != req.ShopID {
		return nil, fmt.Errorf("access denied: shop_id does not match tenant")
	}

	if uc.uow != nil {
		var resp *ReleaseHeldWalletResponse
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			var txErr error
			resp, txErr = uc.ExecuteInCurrentTx(txCtx, req)
			return txErr
		}); err != nil {
			return nil, err
		}
		return resp, nil
	}

	tx, err := uc.txManager.BeginTx(ctx)
	if err != nil {
		logger.Error().Err(err).Msg("failed to begin transaction") // ✅ FIX: logger utilisé
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	resp, err := uc.ExecuteWithTx(ctx, tx, req)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		logger.Error().Err(err).Msg("failed to commit transaction") // ✅ FIX: logger utilisé
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return resp, nil
}

// ExecuteWithTx libère le held + debt sweep dans une transaction existante.
// 🆕 PR-130 : Utilisé par la redemption tontine pour garantir l'atomicité parfaite.
func (uc *ReleaseHeldWalletUsecase) ExecuteWithTx(
	ctx context.Context,
	tx repository.Tx,
	req *ReleaseHeldWalletRequest,
) (*ReleaseHeldWalletResponse, error) {
	logger := zerolog.Ctx(ctx)

	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("validation error: %w", err)
	}

	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if shop.ID.String() != req.ShopID {
		return nil, fmt.Errorf("access denied: shop_id does not match tenant")
	}

	wallet, err := uc.walletRepo.WithTX(tx).FindByShopIDForUpdate(ctx, shop.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to find wallet: %w", err)
	}

	// 🆕 FIX : Utiliser le repository pour une mise à jour atomique en base de données
	if err := uc.walletRepo.WithTX(tx).ReleaseHeld(ctx, shop.ID, req.AmountCents); err != nil {
		logger.Warn().Err(err).
			Int64("requested", req.AmountCents).
			Msg("ReleaseHeld refused")
		return nil, fmt.Errorf("release held: %w", err)
	}

	// ⚠️ CORRECTION P0 : On ne touche PAS à BalanceCents ici.
	// En diminuant HeldCents, le AvailableCents() augmentera automatiquement.
	// Ajouter BalanceCents créerait de l'argent artificiellement.
	wallet.HeldCents -= req.AmountCents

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

	if err := uc.walletRepo.WithTX(tx).Update(ctx, wallet); err != nil {
		return nil, fmt.Errorf("failed to update wallet: %w", err)
	}

	if swept > 0 && uc.txnRepo != nil {
		sweepRefType := "debt_sweep"
		var sweepRefID *string
		if req.ReferenceID != nil {
			sweepRefID = req.ReferenceID
		} else {
			id := uuid.New().String()
			sweepRefID = &id
		}
		sweepDesc := fmt.Sprintf(
			"Debt sweep on release_held shop=%s released=%d swept=%d",
			req.ShopID, req.AmountCents, swept,
		)
		if req.Description != nil && *req.Description != "" {
			sweepDesc = *req.Description + " | " + sweepDesc
		}
		sweepAmt := -swept
		sweepTxn := &entity.WalletTransaction{
			ID:                uuid.New().String(),
			ShopID:            shop.ID,
			TransactionType:   entity.WalletTxDebtSweep,
			AmountCents:       sweepAmt,
			BalanceAfterCents: wallet.BalanceCents,
			ReferenceType:     &sweepRefType,
			ReferenceID:       sweepRefID,
			Description:       &sweepDesc,
			Status:            entity.WalletTxCompleted,
		}
		if err := uc.txnRepo.WithTX(tx).Create(ctx, sweepTxn); err != nil {
			return nil, fmt.Errorf("failed to create debt_sweep transaction: %w", err)
		}
	}

	return &ReleaseHeldWalletResponse{
		ShopID:              wallet.ShopID.String(),
		BalanceCents:        wallet.BalanceCents,
		HeldCents:           wallet.HeldCents,
		RefundReservedCents: wallet.RefundReservedCents,
		AvailableCents:      wallet.AvailableCents(),
		ReleasedCents:       req.AmountCents,
		SweptCents:          swept,
		DebtCents:           wallet.DebtCents,
	}, nil
}
// ExecuteInCurrentTx libère le held + debt sweep dans la transaction portée par ctx (sans BeginTx ni WithTX).
func (uc *ReleaseHeldWalletUsecase) ExecuteInCurrentTx(
	ctx context.Context,
	req *ReleaseHeldWalletRequest,
) (*ReleaseHeldWalletResponse, error) {
	logger := zerolog.Ctx(ctx)

	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("validation error: %w", err)
	}

	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}
	if shop.ID.String() != req.ShopID {
		return nil, fmt.Errorf("access denied: shop_id does not match tenant")
	}

	wallet, err := uc.walletRepo.FindByShopIDForUpdate(ctx, shop.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to find wallet: %w", err)
	}

	if err := uc.walletRepo.ReleaseHeld(ctx, shop.ID, req.AmountCents); err != nil {
		logger.Warn().Err(err).
			Int64("requested", req.AmountCents).
			Msg("ReleaseHeld refused")
		return nil, fmt.Errorf("release held: %w", err)
	}

	wallet.HeldCents -= req.AmountCents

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

	if err := uc.walletRepo.Update(ctx, wallet); err != nil {
		return nil, fmt.Errorf("failed to update wallet: %w", err)
	}

	if swept > 0 && uc.txnRepo != nil {
		sweepRefType := "debt_sweep"
		var sweepRefID *string
		if req.ReferenceID != nil {
			sweepRefID = req.ReferenceID
		} else {
			id := uuid.New().String()
			sweepRefID = &id
		}
		sweepDesc := fmt.Sprintf(
			"Debt sweep on release_held shop=%s released=%d swept=%d",
			req.ShopID, req.AmountCents, swept,
		)
		if req.Description != nil && *req.Description != "" {
			sweepDesc = *req.Description + " | " + sweepDesc
		}
		sweepAmt := -swept
		sweepTxn := &entity.WalletTransaction{
			ID:                uuid.New().String(),
			ShopID:            shop.ID,
			TransactionType:   entity.WalletTxDebtSweep,
			AmountCents:       sweepAmt,
			BalanceAfterCents: wallet.BalanceCents,
			ReferenceType:     &sweepRefType,
			ReferenceID:       sweepRefID,
			Description:       &sweepDesc,
			Status:            entity.WalletTxCompleted,
		}
		if err := uc.txnRepo.Create(ctx, sweepTxn); err != nil {
			return nil, fmt.Errorf("failed to create debt_sweep transaction: %w", err)
		}
	}

	return &ReleaseHeldWalletResponse{
		ShopID:              wallet.ShopID.String(),
		BalanceCents:        wallet.BalanceCents,
		HeldCents:           wallet.HeldCents,
		RefundReservedCents: wallet.RefundReservedCents,
		AvailableCents:      wallet.AvailableCents(),
		ReleasedCents:       req.AmountCents,
		SweptCents:          swept,
		DebtCents:           wallet.DebtCents,
	}, nil
}
