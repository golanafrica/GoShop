package tontineusecase

import (
	"context"
	"errors"
	"testing"
	"time"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// ============================================================
// HELPERS DE TEST
// ============================================================

func createTestContextWithLogger() context.Context {
	logger := zerolog.Nop()
	ctx := context.Background()
	ctx = logger.WithContext(ctx)
	return ctx
}

func createTestContextWithShop(shopID uuid.UUID) context.Context {
	ctx := createTestContextWithLogger()
	shop := &entity.Shop{ID: shopID}
	return tenant.WithTenant(ctx, shop)
}

// ============================================================
// TESTS DE VALIDATION
// ============================================================

func TestRedeemTontineVoucherRequest_Validate_EmptyVoucherCode(t *testing.T) {
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "",
		RedeemedBy:  "user-123",
	}

	err := req.Validate()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher_code is required")
}

func TestRedeemTontineVoucherRequest_Validate_EmptyRedeemedBy(t *testing.T) {
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "",
	}

	err := req.Validate()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "redeemed_by is required")
}

func TestRedeemTontineVoucherRequest_Validate_Success(t *testing.T) {
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	err := req.Validate()

	assert.NoError(t, err)
}

// ============================================================
// TESTS DU USECASE - CAS D'ERREUR
// ============================================================

func TestRedeemTontineVoucherUsecase_ValidationError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockReleaseUC := &walletusecase.ReleaseHeldWalletUsecase{}

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, mockReleaseUC)

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "",
		RedeemedBy:  "user-123",
	}

	resp, err := uc.Execute(ctx, req)

	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "validation error")
}

func TestRedeemTontineVoucherUsecase_MultiTenantError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockReleaseUC := &walletusecase.ReleaseHeldWalletUsecase{}

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, mockReleaseUC)

	// Contexte sans shop
	ctx := createTestContextWithLogger()
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	resp, err := uc.Execute(ctx, req)

	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "multi-tenant")
}

func TestRedeemTontineVoucherUsecase_VoucherNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockReleaseUC := &walletusecase.ReleaseHeldWalletUsecase{}

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, mockReleaseUC)

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	mockVoucherRepo.EXPECT().
		FindByCode(ctx, "VOUCHER123").
		Return(nil, errors.New("not found")).
		Times(1)

	resp, err := uc.Execute(ctx, req)

	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher not found")
}

func TestRedeemTontineVoucherUsecase_VoucherNotBelongToShop(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockReleaseUC := &walletusecase.ReleaseHeldWalletUsecase{}

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, mockReleaseUC)

	shopID := uuid.New()
	otherShopID := uuid.New()

	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	voucher := &entity.TontineVoucher{
		ID:          uuid.New().String(),
		GroupID:     uuid.New().String(),
		ShopID:      otherShopID.String(), // Différent du shop dans le contexte
		VoucherCode: "VOUCHER123",
		Status:      entity.VoucherStatusGenerated,
		ExpiresAt:   time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().
		FindByCode(ctx, "VOUCHER123").
		Return(voucher, nil).
		Times(1)

	resp, err := uc.Execute(ctx, req)

	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher does not belong to this shop")
}

func TestRedeemTontineVoucherUsecase_VoucherNotValid_AlreadyRedeemed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockReleaseUC := &walletusecase.ReleaseHeldWalletUsecase{}

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, mockReleaseUC)

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	voucher := &entity.TontineVoucher{
		ID:          uuid.New().String(),
		GroupID:     uuid.New().String(),
		ShopID:      shopID.String(), // Même shop
		VoucherCode: "VOUCHER123",
		Status:      entity.VoucherStatusRedeemed, // Déjà redeemé
		ExpiresAt:   time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().
		FindByCode(ctx, "VOUCHER123").
		Return(voucher, nil).
		Times(1)

	resp, err := uc.Execute(ctx, req)

	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher is not redeemable")
	assert.Contains(t, err.Error(), "status=redeemed")
}

func TestRedeemTontineVoucherUsecase_VoucherNotValid_Expired(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockReleaseUC := &walletusecase.ReleaseHeldWalletUsecase{}

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, mockReleaseUC)

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	voucher := &entity.TontineVoucher{
		ID:          uuid.New().String(),
		GroupID:     uuid.New().String(),
		ShopID:      shopID.String(), // Même shop
		VoucherCode: "VOUCHER123",
		Status:      entity.VoucherStatusGenerated,
		ExpiresAt:   time.Now().Add(-24 * time.Hour), // Expiré (hier)
	}

	mockVoucherRepo.EXPECT().
		FindByCode(ctx, "VOUCHER123").
		Return(voucher, nil).
		Times(1)

	resp, err := uc.Execute(ctx, req)

	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher is not redeemable")
}

func TestRedeemTontineVoucherUsecase_RedeemFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockReleaseUC := &walletusecase.ReleaseHeldWalletUsecase{}

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, mockReleaseUC)

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	// HeldAmountCents à 0 pour éviter d'appeler releaseHeldUC (qui n'est pas mocké)
	// Cela permet de tester purement l'échec de la méthode Redeem.
	voucher := &entity.TontineVoucher{
		ID:              uuid.New().String(),
		GroupID:         uuid.New().String(),
		ShopID:          shopID.String(),
		VoucherCode:     "VOUCHER123",
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 0,
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().
		FindByCode(ctx, "VOUCHER123").
		Return(voucher, nil).
		Times(1)

	mockVoucherRepo.EXPECT().
		Redeem(ctx, "VOUCHER123", "user-123").
		Return(errors.New("database error")).
		Times(1)

	resp, err := uc.Execute(ctx, req)

	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redeem voucher")
}

// ============================================================
// TESTS DU USECASE - CAS DE SUCCÈS
// ============================================================

func TestRedeemTontineVoucherUsecase_Success_WithHeldRelease(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil) // nil pour releaseHeldUC

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	voucher := &entity.TontineVoucher{
		ID:              uuid.New().String(),
		GroupID:         uuid.New().String(),
		ShopID:          shopID.String(),
		VoucherCode:     "VOUCHER123",
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 0, // Pas de held pour éviter d'appeler releaseHeldUC
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().
		FindByCode(ctx, "VOUCHER123").
		Return(voucher, nil).
		Times(1)

	mockVoucherRepo.EXPECT().
		Redeem(ctx, "VOUCHER123", "user-123").
		Return(nil).
		Times(1)

	resp, err := uc.Execute(ctx, req)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "VOUCHER123", resp.VoucherCode)
	assert.Equal(t, "redeemed", resp.Status)
	assert.Equal(t, int64(0), resp.ReleasedCents)
	assert.Equal(t, int64(0), resp.AvailableCents)
	assert.Equal(t, int64(0), resp.HeldCents)
}

func TestRedeemTontineVoucherUsecase_Success_ZeroHeldAmount(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockReleaseUC := &walletusecase.ReleaseHeldWalletUsecase{} // Non nil mais ne sera pas appelé

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, mockReleaseUC)

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	voucher := &entity.TontineVoucher{
		ID:              uuid.New().String(),
		GroupID:         uuid.New().String(),
		ShopID:          shopID.String(),
		VoucherCode:     "VOUCHER123",
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 0, // Zéro, donc pas de release
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().
		FindByCode(ctx, "VOUCHER123").
		Return(voucher, nil).
		Times(1)

	mockVoucherRepo.EXPECT().
		Redeem(ctx, "VOUCHER123", "user-123").
		Return(nil).
		Times(1)

	resp, err := uc.Execute(ctx, req)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "VOUCHER123", resp.VoucherCode)
	assert.Equal(t, "redeemed", resp.Status)
	assert.Equal(t, int64(0), resp.ReleasedCents)
}

// ============================================================
// 🆕 TESTS EDGE CASES (Mis à jour pour PR-116)
// ============================================================

func TestRedeemTontineVoucherUsecase_NilReleaseHeldUC_FailClosed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)

	// releaseHeldUC = nil
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil)

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{
		VoucherCode: "VOUCHER123",
		RedeemedBy:  "user-123",
	}

	voucher := &entity.TontineVoucher{
		ID:              uuid.New().String(),
		GroupID:         uuid.New().String(),
		ShopID:          shopID.String(),
		VoucherCode:     "VOUCHER123",
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 5000, // 🆕 PR-116 : > 0, donc ça DOIT échouer car releaseHeldUC est nil
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().
		FindByCode(ctx, "VOUCHER123").
		Return(voucher, nil).
		Times(1)

	// 🆕 PR-116 FIX : On ne doit PAS appeler Redeem() car le usecase doit fail-closed avant.

	resp, err := uc.Execute(ctx, req)

	// Assertions : L'erreur doit être propagée, pas avalée
	require.Error(t, err)
	assert.Contains(t, err.Error(), "releaseHeldUC is required to release held funds")
	assert.Nil(t, resp)
}

// ============================================================
// TESTS DE CONSTRUCTEUR
// ============================================================

func TestNewRedeemTontineVoucherUsecase_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	mockReleaseUC := &walletusecase.ReleaseHeldWalletUsecase{}

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, mockReleaseUC)

	require.NotNil(t, uc)
	assert.Equal(t, mockVoucherRepo, uc.voucherRepo)
	assert.Equal(t, mockReleaseUC, uc.releaseHeldUC)
}

func TestNewRedeemTontineVoucherUsecase_NilReleaseUC(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)

	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil)

	require.NotNil(t, uc)
	assert.Equal(t, mockVoucherRepo, uc.voucherRepo)
	assert.Nil(t, uc.releaseHeldUC)
}
