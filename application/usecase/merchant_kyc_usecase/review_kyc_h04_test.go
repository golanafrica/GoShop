package merchantkycusecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	merchantkycusecase "Goshop/application/usecase/merchant_kyc_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type h04KYCTxCtxKey struct{}

type h04KYCFakeUoW struct {
	withinTxCalls int
	lastErr       error
	fn            func(ctx context.Context) context.Context
}

func (f *h04KYCFakeUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.withinTxCalls++
	txCtx := ctx
	if f.fn != nil {
		txCtx = f.fn(ctx)
	}
	err := fn(txCtx)
	f.lastErr = err
	return err
}

type h04KYCShopRepo struct {
	repository.ShopRepository
	pendingShop         *entity.Shop
	updatedShop         *entity.Shop
	findByIDCalls       int
	updateKYCStatusSeen []bool
	updateKYCStatusErr  error
}

func (s *h04KYCShopRepo) FindByID(ctx context.Context, id uuid.UUID) (*entity.Shop, error) {
	s.findByIDCalls++
	if s.findByIDCalls == 1 {
		return s.pendingShop, nil
	}
	return s.updatedShop, nil
}

func (s *h04KYCShopRepo) UpdateKYCStatus(ctx context.Context, shopID uuid.UUID, status entity.ShopKYCStatus, reviewedBy string, reason *string) error {
	seen, _ := ctx.Value(h04KYCTxCtxKey{}).(bool)
	s.updateKYCStatusSeen = append(s.updateKYCStatusSeen, seen)
	return s.updateKYCStatusErr
}

type h04KYCDocRepo struct {
	repository.ShopKYCDocumentRepository
	doc            *entity.ShopKYCDocument
	updateErr      error
	findByIDSeen   []bool
	updateSeen     []bool
	updateCalls    int
	documentsCount int
}

func (d *h04KYCDocRepo) FindByID(ctx context.Context, id uuid.UUID) (*entity.ShopKYCDocument, error) {
	seen, _ := ctx.Value(h04KYCTxCtxKey{}).(bool)
	d.findByIDSeen = append(d.findByIDSeen, seen)
	return d.doc, nil
}

func (d *h04KYCDocRepo) Update(ctx context.Context, doc *entity.ShopKYCDocument) error {
	seen, _ := ctx.Value(h04KYCTxCtxKey{}).(bool)
	d.updateSeen = append(d.updateSeen, seen)
	d.updateCalls++
	return d.updateErr
}

func (d *h04KYCDocRepo) CountByShopID(ctx context.Context, shopID uuid.UUID) (int, error) {
	return d.documentsCount, nil
}

func TestReviewMerchantKYCUsecase_H04_WithinTx_AtomicSuccess(t *testing.T) {
	shopID := uuid.New()
	docID := uuid.New()
	now := time.Now()
	adminID := "admin-h04"

	pendingShop := createTestPendingShop()
	pendingShop.ID = shopID

	updatedShop := createTestPendingShop()
	updatedShop.ID = shopID
	updatedShop.KYCStatus = entity.ShopKYCStatusVerified
	updatedShop.KYCVerifiedAt = &now
	updatedShop.KYCVerifiedBy = &adminID

	shopRepo := &h04KYCShopRepo{
		pendingShop: pendingShop,
		updatedShop: updatedShop,
	}
	kycRepo := &h04KYCDocRepo{
		doc: &entity.ShopKYCDocument{
			ID:           docID,
			ShopID:       shopID,
			DocumentType: entity.ShopKYCDocIdentityCard,
			Status:       "pending",
		},
		documentsCount: 1,
	}
	uow := &h04KYCFakeUoW{
		fn: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, h04KYCTxCtxKey{}, true)
		},
	}

	uc := merchantkycusecase.NewReviewMerchantKYCUsecase(shopRepo, kycRepo).WithUnitOfWork(uow)

	resp, err := uc.Execute(context.Background(), &merchantkycusecase.ReviewMerchantKYCRequest{
		ShopID:  shopID.String(),
		Action:  "approve",
		AdminID: adminID,
		DocumentReviews: []merchantkycusecase.DocumentReview{
			{
				DocumentID: docID.String(),
				Action:     "approve",
			},
		},
	})

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.NoError(t, uow.lastErr)
	require.Len(t, shopRepo.updateKYCStatusSeen, 1)
	assert.True(t, shopRepo.updateKYCStatusSeen[0], "expected txCtx to be propagated to shopRepo.UpdateKYCStatus")
	require.Len(t, kycRepo.findByIDSeen, 1)
	assert.True(t, kycRepo.findByIDSeen[0], "expected txCtx to be propagated to kycRepo.FindByID")
	require.Len(t, kycRepo.updateSeen, 1)
	assert.True(t, kycRepo.updateSeen[0], "expected txCtx to be propagated to kycRepo.Update")
	assert.Equal(t, shopID.String(), resp.ShopID)
	assert.Equal(t, "verified", resp.KYCStatus)
	assert.Equal(t, 1, resp.DocumentsCount)
}

func TestReviewMerchantKYCUsecase_H04_CrossShopDocumentRejectedAndRollsBack(t *testing.T) {
	shopID := uuid.New()
	otherShopID := uuid.New()
	docID := uuid.New()

	pendingShop := createTestPendingShop()
	pendingShop.ID = shopID

	shopRepo := &h04KYCShopRepo{
		pendingShop: pendingShop,
	}
	kycRepo := &h04KYCDocRepo{
		doc: &entity.ShopKYCDocument{
			ID:           docID,
			ShopID:       otherShopID,
			DocumentType: entity.ShopKYCDocIdentityCard,
			Status:       "pending",
		},
	}
	uow := &h04KYCFakeUoW{
		fn: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, h04KYCTxCtxKey{}, true)
		},
	}

	uc := merchantkycusecase.NewReviewMerchantKYCUsecase(shopRepo, kycRepo).WithUnitOfWork(uow)

	resp, err := uc.Execute(context.Background(), &merchantkycusecase.ReviewMerchantKYCRequest{
		ShopID:  shopID.String(),
		Action:  "approve",
		AdminID: "admin-h04",
		DocumentReviews: []merchantkycusecase.DocumentReview{
			{
				DocumentID: docID.String(),
				Action:     "approve",
			},
		},
	})

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "does not belong to shop")
	assert.Equal(t, 0, kycRepo.updateCalls)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Error(t, uow.lastErr)
}

func TestReviewMerchantKYCUsecase_H04_DocumentUpdateErrorRollsBack(t *testing.T) {
	shopID := uuid.New()
	docID := uuid.New()
	dbErr := errors.New("database write failed")

	pendingShop := createTestPendingShop()
	pendingShop.ID = shopID

	shopRepo := &h04KYCShopRepo{
		pendingShop: pendingShop,
	}
	kycRepo := &h04KYCDocRepo{
		doc: &entity.ShopKYCDocument{
			ID:           docID,
			ShopID:       shopID,
			DocumentType: entity.ShopKYCDocIdentityCard,
			Status:       "pending",
		},
		updateErr: dbErr,
	}
	uow := &h04KYCFakeUoW{
		fn: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, h04KYCTxCtxKey{}, true)
		},
	}

	uc := merchantkycusecase.NewReviewMerchantKYCUsecase(shopRepo, kycRepo).WithUnitOfWork(uow)

	resp, err := uc.Execute(context.Background(), &merchantkycusecase.ReviewMerchantKYCRequest{
		ShopID:  shopID.String(),
		Action:  "approve",
		AdminID: "admin-h04",
		DocumentReviews: []merchantkycusecase.DocumentReview{
			{
				DocumentID: docID.String(),
				Action:     "approve",
			},
		},
	})

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, dbErr)
	assert.Equal(t, 1, kycRepo.updateCalls)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Error(t, uow.lastErr)
}

func TestReviewMerchantKYC_ConcurrentConflictStopsDocumentUpdates(t *testing.T) {
	shopID := uuid.New()
	docID := uuid.New()

	pendingShop := createTestPendingShop()
	pendingShop.ID = shopID

	shopRepo := &h04KYCShopRepo{
		pendingShop:        pendingShop,
		updateKYCStatusErr: repository.ErrShopKYCNotPending,
	}
	kycRepo := &h04KYCDocRepo{
		doc: &entity.ShopKYCDocument{
			ID:           docID,
			ShopID:       shopID,
			DocumentType: entity.ShopKYCDocIdentityCard,
			Status:       "pending",
		},
	}
	uow := &h04KYCFakeUoW{
		fn: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, h04KYCTxCtxKey{}, true)
		},
	}

	uc := merchantkycusecase.NewReviewMerchantKYCUsecase(shopRepo, kycRepo).WithUnitOfWork(uow)

	resp, err := uc.Execute(context.Background(), &merchantkycusecase.ReviewMerchantKYCRequest{
		ShopID:  shopID.String(),
		Action:  "approve",
		AdminID: "admin-h04",
		DocumentReviews: []merchantkycusecase.DocumentReview{
			{
				DocumentID: docID.String(),
				Action:     "approve",
			},
		},
	})

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.True(t, errors.Is(err, repository.ErrShopKYCNotPending))
	assert.Equal(t, 0, kycRepo.updateCalls)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.ErrorIs(t, uow.lastErr, repository.ErrShopKYCNotPending)
}
