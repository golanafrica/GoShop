package tontineusecase

import (
	"context"
	"fmt"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/rs/zerolog"
)

type RedeemTontineVoucherRequest struct {
	VoucherCode string `json:"voucher_code"`
	RedeemedBy  string `json:"redeemed_by"` // user_id ou customer_id
}

func (r *RedeemTontineVoucherRequest) Validate() error {
	if r.VoucherCode == "" {
		return fmt.Errorf("voucher_code is required")
	}
	if r.RedeemedBy == "" {
		return fmt.Errorf("redeemed_by is required")
	}
	return nil
}

type RedeemTontineVoucherResponse struct {
	VoucherCode    string `json:"voucher_code"`
	Status         string `json:"status"`
	ReleasedCents  int64  `json:"released_cents"`
	AvailableCents int64  `json:"available_cents"`
	HeldCents      int64  `json:"held_cents"`
}

type RedeemTontineVoucherUsecase struct {
	voucherRepo   repository.TontineVoucherRepository
	releaseHeldUC *walletusecase.ReleaseHeldWalletUsecase
	txManager     repository.TxManager // 🆕 PR-130
	uow           repository.UnitOfWork
}

// WithUnitOfWork configure le UnitOfWork pour exécuter la logique dans WithinTx.
func (uc *RedeemTontineVoucherUsecase) WithUnitOfWork(uow repository.UnitOfWork) *RedeemTontineVoucherUsecase {
	uc.uow = uow
	return uc
}

func NewRedeemTontineVoucherUsecase(
	voucherRepo repository.TontineVoucherRepository,
	releaseHeldUC *walletusecase.ReleaseHeldWalletUsecase,
	txManager repository.TxManager, // 🆕 PR-130
) *RedeemTontineVoucherUsecase {
	return &RedeemTontineVoucherUsecase{
		voucherRepo:   voucherRepo,
		releaseHeldUC: releaseHeldUC,
		txManager:     txManager,
	}
}

func (uc *RedeemTontineVoucherUsecase) Execute(ctx context.Context, req *RedeemTontineVoucherRequest) (*RedeemTontineVoucherResponse, error) {
	logger := zerolog.Ctx(ctx)

	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("validation error: %w", err)
	}

	shop, err := tenant.FromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("multi-tenant: %w", err)
	}

	voucher, err := uc.voucherRepo.FindByCode(ctx, req.VoucherCode)
	if err != nil {
		return nil, fmt.Errorf("voucher not found: %w", err)
	}

	if !voucher.IsRedeemableInShop(shop.ID.String()) {
		return nil, fmt.Errorf("voucher does not belong to this shop")
	}
	if !voucher.IsValid() {
		return nil, fmt.Errorf("voucher is not redeemable (status=%s)", voucher.Status)
	}

	if voucher.HeldAmountCents > 0 && uc.releaseHeldUC == nil {
		return nil, fmt.Errorf("releaseHeldUC is required to release held funds for voucher %s", voucher.VoucherCode)
	}

	released := int64(0)
	available := int64(0)
	held := int64(0)

	if uc.uow != nil {
		if err := uc.uow.WithinTx(ctx, func(txCtx context.Context) error {
			if err := uc.voucherRepo.Redeem(txCtx, req.VoucherCode, req.RedeemedBy); err != nil {
				logger.Error().Err(err).
					Str("voucher", voucher.VoucherCode).
					Msg("Failed to redeem voucher — rolling back")
				return fmt.Errorf("redeem voucher: %w", err)
			}

			if voucher.HeldAmountCents > 0 {
				refType := "tontine_voucher"
				refID := voucher.ID
				desc := fmt.Sprintf("Release held after redeem voucher %s", voucher.VoucherCode)

				resp, err := uc.releaseHeldUC.ExecuteInCurrentTx(txCtx, &walletusecase.ReleaseHeldWalletRequest{
					ShopID:        shop.ID.String(),
					AmountCents:   voucher.HeldAmountCents,
					ReferenceType: &refType,
					ReferenceID:   &refID,
					Description:   &desc,
				})
				if err != nil {
					logger.Error().Err(err).
						Str("voucher", voucher.VoucherCode).
						Int64("held_amount", voucher.HeldAmountCents).
						Msg("Failed to release held — rolling back")
					return fmt.Errorf("failed to release held funds: %w", err)
				}
				released = resp.ReleasedCents
				available = resp.AvailableCents
				held = resp.HeldCents
			}

			return nil
		}); err != nil {
			return nil, err
		}
	} else {
		// Fallback TxManager si uow == nil
		tx, err := uc.txManager.BeginTx(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to begin transaction: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		if err := uc.voucherRepo.WithTX(tx).Redeem(ctx, req.VoucherCode, req.RedeemedBy); err != nil {
			logger.Error().Err(err).
				Str("voucher", voucher.VoucherCode).
				Msg("Failed to redeem voucher — rolling back")
			return nil, fmt.Errorf("redeem voucher: %w", err)
		}

		if voucher.HeldAmountCents > 0 {
			refType := "tontine_voucher"
			refID := voucher.ID
			desc := fmt.Sprintf("Release held after redeem voucher %s", voucher.VoucherCode)

			resp, err := uc.releaseHeldUC.ExecuteWithTx(ctx, tx, &walletusecase.ReleaseHeldWalletRequest{
				ShopID:        shop.ID.String(),
				AmountCents:   voucher.HeldAmountCents,
				ReferenceType: &refType,
				ReferenceID:   &refID,
				Description:   &desc,
			})
			if err != nil {
				logger.Error().Err(err).
					Str("voucher", voucher.VoucherCode).
					Int64("held_amount", voucher.HeldAmountCents).
					Msg("Failed to release held — rolling back")
				return nil, fmt.Errorf("failed to release held funds: %w", err)
			}
			released = resp.ReleasedCents
			available = resp.AvailableCents
			held = resp.HeldCents
		}

		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("failed to commit redemption: %w", err)
		}
	}

	logger.Info().
		Str("voucher", voucher.VoucherCode).
		Int64("released", released).
		Msg("✅ Tontine voucher redeemed + held released (atomic)")

	return &RedeemTontineVoucherResponse{
		VoucherCode:    voucher.VoucherCode,
		Status:         "redeemed",
		ReleasedCents:  released,
		AvailableCents: available,
		HeldCents:      held,
	}, nil
}
