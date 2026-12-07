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
}

func NewRedeemTontineVoucherUsecase(
	voucherRepo repository.TontineVoucherRepository,
	releaseHeldUC *walletusecase.ReleaseHeldWalletUsecase,
) *RedeemTontineVoucherUsecase {
	return &RedeemTontineVoucherUsecase{
		voucherRepo:   voucherRepo,
		releaseHeldUC: releaseHeldUC,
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

	released := int64(0)
	available := int64(0)
	held := int64(0)

	// 🆕 PR-116 : Fail-closed si des fonds sont held mais que le usecase de release est absent
	if voucher.HeldAmountCents > 0 && uc.releaseHeldUC == nil {
		return nil, fmt.Errorf("releaseHeldUC is required to release held funds for voucher %s", voucher.VoucherCode)
	}

	// 1. Libérer le held EN PREMIER (si applicable)
	// Cela garantit que si la libération échoue, le voucher reste "valid" et peut être réessayé.
	if voucher.HeldAmountCents > 0 {
		refType := "tontine_voucher"
		refID := voucher.ID
		desc := fmt.Sprintf("Release held after redeem voucher %s", voucher.VoucherCode)

		resp, err := uc.releaseHeldUC.Execute(ctx, &walletusecase.ReleaseHeldWalletRequest{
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
				Msg("Failed to release held — voucher remains redeemable for retry")
			return nil, fmt.Errorf("failed to release held funds: %w", err)
		}
		released = resp.ReleasedCents
		available = resp.AvailableCents
		held = resp.HeldCents
	}

	// 2. Marquer redeemed UNIQUEMENT si la libération a réussi (ou s'il n'y avait rien à libérer)
	if err := uc.voucherRepo.Redeem(ctx, req.VoucherCode, req.RedeemedBy); err != nil {
		// Cas rare mais critique : fonds libérés mais mise à jour DB échouée.
		// Nécessite une intervention manuelle pour marquer le voucher comme redeemed.
		if voucher.HeldAmountCents > 0 {
			logger.Error().Err(err).
				Str("voucher", voucher.VoucherCode).
				Msg("CRITICAL: held released but voucher redeem failed — manual reconciliation needed")
		}
		return nil, fmt.Errorf("redeem voucher: %w", err)
	}

	logger.Info().
		Str("voucher", voucher.VoucherCode).
		Int64("released", released).
		Msg("✅ Tontine voucher redeemed + held released")

	return &RedeemTontineVoucherResponse{
		VoucherCode:    voucher.VoucherCode,
		Status:         "redeemed",
		ReleasedCents:  released,
		AvailableCents: available,
		HeldCents:      held,
	}, nil
}
