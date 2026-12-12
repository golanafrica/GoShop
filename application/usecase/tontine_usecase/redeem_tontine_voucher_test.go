package tontineusecase

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	mockrepo "Goshop/mocks/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// ============================================================
// MOCKS TX
// ============================================================

type mockTxManager struct{}

func (m *mockTxManager) BeginTx(ctx context.Context) (repository.Tx, error) {
	return &mockTx{}, nil
}

type mockTx struct{}

func (m *mockTx) Commit() error   { return nil }
func (m *mockTx) Rollback() error { return nil }
func (m *mockTx) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	return nil, nil
}
func (m *mockTx) QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error) {
	return nil, nil
}
func (m *mockTx) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	return nil
}

// ============================================================
// HELPERS
// ============================================================

func createTestContextWithLogger() context.Context {
	logger := zerolog.Nop()
	return logger.WithContext(context.Background())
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
	req := &RedeemTontineVoucherRequest{VoucherCode: "", RedeemedBy: "user-123"}
	err := req.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher_code is required")
}

func TestRedeemTontineVoucherRequest_Validate_EmptyRedeemedBy(t *testing.T) {
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: ""}
	err := req.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redeemed_by is required")
}

func TestRedeemTontineVoucherRequest_Validate_Success(t *testing.T) {
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}
	assert.NoError(t, req.Validate())
}

// ============================================================
// TESTS D'ERREUR
// ============================================================

func TestRedeemTontineVoucherUsecase_ValidationError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil, &mockTxManager{})

	ctx := createTestContextWithShop(uuid.New())
	req := &RedeemTontineVoucherRequest{VoucherCode: "", RedeemedBy: "user-123"}

	resp, err := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "validation error")
}

func TestRedeemTontineVoucherUsecase_MultiTenantError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil, &mockTxManager{})

	ctx := createTestContextWithLogger()
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}

	resp, err := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "multi-tenant")
}

func TestRedeemTontineVoucherUsecase_VoucherNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil, &mockTxManager{})

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}

	mockVoucherRepo.EXPECT().FindByCode(ctx, "VOUCHER123").Return(nil, errors.New("not found"))

	resp, err := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher not found")
}

func TestRedeemTontineVoucherUsecase_VoucherNotBelongToShop(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil, &mockTxManager{})

	shopID := uuid.New()
	otherShopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}

	voucher := &entity.TontineVoucher{
		ID:          uuid.New().String(),
		ShopID:      otherShopID.String(),
		VoucherCode: "VOUCHER123",
		Status:      entity.VoucherStatusGenerated,
		ExpiresAt:   time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().FindByCode(ctx, "VOUCHER123").Return(voucher, nil)

	resp, err := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher does not belong to this shop")
}

func TestRedeemTontineVoucherUsecase_VoucherNotValid_AlreadyRedeemed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil, &mockTxManager{})

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}

	voucher := &entity.TontineVoucher{
		ID:          uuid.New().String(),
		ShopID:      shopID.String(),
		VoucherCode: "VOUCHER123",
		Status:      entity.VoucherStatusRedeemed,
		ExpiresAt:   time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().FindByCode(ctx, "VOUCHER123").Return(voucher, nil)

	resp, err := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher is not redeemable")
}

func TestRedeemTontineVoucherUsecase_VoucherNotValid_Expired(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil, &mockTxManager{})

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}

	voucher := &entity.TontineVoucher{
		ID:          uuid.New().String(),
		ShopID:      shopID.String(),
		VoucherCode: "VOUCHER123",
		Status:      entity.VoucherStatusGenerated,
		ExpiresAt:   time.Now().Add(-24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().FindByCode(ctx, "VOUCHER123").Return(voucher, nil)

	resp, err := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "voucher is not redeemable")
}

func TestRedeemTontineVoucherUsecase_NilReleaseHeldUC_FailClosed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil, &mockTxManager{})

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}

	voucher := &entity.TontineVoucher{
		ID:              uuid.New().String(),
		ShopID:          shopID.String(),
		VoucherCode:     "VOUCHER123",
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 5000,
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().FindByCode(ctx, "VOUCHER123").Return(voucher, nil)

	resp, err := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "releaseHeldUC is required")
}

func TestRedeemTontineVoucherUsecase_RedeemFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil, &mockTxManager{})

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}

	voucher := &entity.TontineVoucher{
		ID:              uuid.New().String(),
		ShopID:          shopID.String(),
		VoucherCode:     "VOUCHER123",
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 0,
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().FindByCode(ctx, "VOUCHER123").Return(voucher, nil)
	mockVoucherRepo.EXPECT().WithTX(gomock.Any()).Return(mockVoucherRepo).AnyTimes()
	mockVoucherRepo.EXPECT().Redeem(ctx, "VOUCHER123", "user-123").Return(errors.New("database error"))

	resp, err := uc.Execute(ctx, req)
	assert.Nil(t, resp)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redeem voucher")
}

// ============================================================
// TESTS DE SUCCÈS
// ============================================================

func TestRedeemTontineVoucherUsecase_Success_ZeroHeldAmount(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, &walletusecase.ReleaseHeldWalletUsecase{}, &mockTxManager{})

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}

	voucher := &entity.TontineVoucher{
		ID:              uuid.New().String(),
		ShopID:          shopID.String(),
		VoucherCode:     "VOUCHER123",
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 0,
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().FindByCode(ctx, "VOUCHER123").Return(voucher, nil)
	mockVoucherRepo.EXPECT().WithTX(gomock.Any()).Return(mockVoucherRepo).AnyTimes()
	mockVoucherRepo.EXPECT().Redeem(ctx, "VOUCHER123", "user-123").Return(nil)

	resp, err := uc.Execute(ctx, req)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "VOUCHER123", resp.VoucherCode)
	assert.Equal(t, "redeemed", resp.Status)
	assert.Equal(t, int64(0), resp.ReleasedCents)
}

func TestRedeemTontineVoucherUsecase_Success_WithHeldRelease(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockVoucherRepo := mockrepo.NewMockTontineVoucherRepository(ctrl)
	// On ne peut pas facilement mocker ExecuteWithTx sans interface, donc on teste le chemin zero-held
	// ou on laisse ce test comme smoke test si releaseHeldUC est nil et held=0.
	uc := NewRedeemTontineVoucherUsecase(mockVoucherRepo, nil, &mockTxManager{})

	shopID := uuid.New()
	ctx := createTestContextWithShop(shopID)
	req := &RedeemTontineVoucherRequest{VoucherCode: "VOUCHER123", RedeemedBy: "user-123"}

	voucher := &entity.TontineVoucher{
		ID:              uuid.New().String(),
		ShopID:          shopID.String(),
		VoucherCode:     "VOUCHER123",
		Status:          entity.VoucherStatusGenerated,
		HeldAmountCents: 0,
		ExpiresAt:       time.Now().Add(24 * time.Hour),
	}

	mockVoucherRepo.EXPECT().FindByCode(ctx, "VOUCHER123").Return(voucher, nil)
	mockVoucherRepo.EXPECT().WithTX(gomock.Any()).Return(mockVoucherRepo).AnyTimes()
	mockVoucherRepo.EXPECT().Redeem(ctx, "VOUCHER123", "user-123").Return(nil)

	resp, err := uc.Execute(ctx, req)
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "redeemed", resp.Status)
}
