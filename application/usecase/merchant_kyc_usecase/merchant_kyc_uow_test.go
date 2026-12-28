package merchantkycusecase_test

import (
	"context"
	"testing"
	"time"

	merchantkycusecase "Goshop/application/usecase/merchant_kyc_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type merchantKYCTxCtxKey struct{}

type fakeMerchantKYCUoW struct {
	withinTxCalls int
	fn            func(ctx context.Context) context.Context
}

func (f *fakeMerchantKYCUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.withinTxCalls++
	txCtx := ctx
	if f.fn != nil {
		txCtx = f.fn(ctx)
	}
	return fn(txCtx)
}

type failBeginTxManager struct {
	repository.TxManager
	beginTxCalls int
}

func (f *failBeginTxManager) BeginTx(ctx context.Context) (repository.Tx, error) {
	f.beginTxCalls++
	return nil, assert.AnError
}

type stubMerchantShopRepo struct {
	repository.ShopRepository
	withTXCalls         int
	updateKYCStatusSeen []bool
	findByIDSeen        []bool
	updatedShop         *entity.Shop
}

func (s *stubMerchantShopRepo) WithTX(tx repository.Tx) repository.ShopRepository {
	s.withTXCalls++
	return s
}

func (s *stubMerchantShopRepo) UpdateKYCStatus(ctx context.Context, shopID uuid.UUID, status entity.ShopKYCStatus, reason string, reviewedBy *string) error {
	seen, _ := ctx.Value(merchantKYCTxCtxKey{}).(bool)
	s.updateKYCStatusSeen = append(s.updateKYCStatusSeen, seen)
	return nil
}

func (s *stubMerchantShopRepo) FindByID(ctx context.Context, id uuid.UUID) (*entity.Shop, error) {
	seen, _ := ctx.Value(merchantKYCTxCtxKey{}).(bool)
	s.findByIDSeen = append(s.findByIDSeen, seen)
	return s.updatedShop, nil
}

type stubMerchantKYCDocRepo struct {
	repository.ShopKYCDocumentRepository
	withTXCalls      int
	createSeen       []bool
	countByShopSeen  []bool
	deleteByShopSeen []bool
}

func (s *stubMerchantKYCDocRepo) WithTX(tx repository.Tx) repository.ShopKYCDocumentRepository {
	s.withTXCalls++
	return s
}

func (s *stubMerchantKYCDocRepo) Create(ctx context.Context, doc *entity.ShopKYCDocument) error {
	seen, _ := ctx.Value(merchantKYCTxCtxKey{}).(bool)
	s.createSeen = append(s.createSeen, seen)
	return nil
}

func (s *stubMerchantKYCDocRepo) DeleteByShopID(ctx context.Context, shopID uuid.UUID) error {
	seen, _ := ctx.Value(merchantKYCTxCtxKey{}).(bool)
	s.deleteByShopSeen = append(s.deleteByShopSeen, seen)
	return nil
}

func (s *stubMerchantKYCDocRepo) CountByShopID(ctx context.Context, shopID uuid.UUID) (int, error) {
	seen, _ := ctx.Value(merchantKYCTxCtxKey{}).(bool)
	s.countByShopSeen = append(s.countByShopSeen, seen)
	return 2, nil
}

func TestSubmitMerchantKYCUsecase_WithinTx(t *testing.T) {
	setupTempUploads(t)

	shop := createActiveShopForSubmit()
	shop.KYCSubmissionsCount = 0
	now := time.Now()
	updatedShop := createActiveShopForSubmit()
	updatedShop.ID = shop.ID
	updatedShop.KYCStatus = entity.ShopKYCStatusPending
	updatedShop.KYCSubmittedAt = &now
	updatedShop.KYCSubmissionsCount = 1

	shopRepo := &stubMerchantShopRepo{updatedShop: updatedShop}
	kycRepo := &stubMerchantKYCDocRepo{}
	txManager := &failBeginTxManager{}
	uow := &fakeMerchantKYCUoW{
		fn: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, merchantKYCTxCtxKey{}, true)
		},
	}

	uc := merchantkycusecase.NewSubmitMerchantKYCUsecase(
		shopRepo,
		kycRepo,
		txManager,
	).WithUnitOfWork(uow)

	ctx := tenant.WithTenant(context.Background(), shop)
	req := &merchantkycusecase.SubmitMerchantKYCRequest{
		Documents: createValidDocuments(t, shop.ID.String()),
	}

	resp, err := uc.Execute(ctx, req)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, shopRepo.withTXCalls)
	assert.Equal(t, 0, kycRepo.withTXCalls)

	require.Len(t, kycRepo.createSeen, 2)
	for _, seen := range kycRepo.createSeen {
		assert.True(t, seen, "expected txCtx to be propagated to kycRepo.Create")
	}
	require.Len(t, shopRepo.updateKYCStatusSeen, 1)
	assert.True(t, shopRepo.updateKYCStatusSeen[0], "expected txCtx to be propagated to shopRepo.UpdateKYCStatus")
	assert.Equal(t, shop.ID.String(), resp.ShopID)
	assert.Equal(t, "pending", resp.KYCStatus)
	assert.Equal(t, 2, resp.DocumentsCount)
}
