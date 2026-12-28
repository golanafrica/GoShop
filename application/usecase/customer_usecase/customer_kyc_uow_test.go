package customerusecase_test

import (
	"context"
	"testing"

	customerusecase "Goshop/application/usecase/customer_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"
	"Goshop/interfaces/utils"
	mockservice "Goshop/mocks/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type customerKYCTxCtxKey struct{}

type fakeCustomerKYCUoW struct {
	withinTxCalls int
	fn            func(ctx context.Context) context.Context
}

func (f *fakeCustomerKYCUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.withinTxCalls++
	txCtx := ctx
	if f.fn != nil {
		txCtx = f.fn(ctx)
	}
	return fn(txCtx)
}

type failCustomerBeginTxManager struct {
	repository.TxManager
	beginTxCalls int
}

func (f *failCustomerBeginTxManager) BeginTx(ctx context.Context) (repository.Tx, error) {
	f.beginTxCalls++
	return nil, assert.AnError
}

type stubCustomerKYCRepo struct {
	repository.CustomerRepositoryInterface
	withTXCalls    int
	findByIDSeen   []bool
	updateSeen     []bool
	customerToFind *entity.Customer
}

func (s *stubCustomerKYCRepo) WithTX(tx repository.Tx) repository.CustomerRepositoryInterface {
	s.withTXCalls++
	return s
}

func (s *stubCustomerKYCRepo) FindByCustomerID(ctx context.Context, customerID string) (*entity.Customer, error) {
	seen, _ := ctx.Value(customerKYCTxCtxKey{}).(bool)
	s.findByIDSeen = append(s.findByIDSeen, seen)
	return s.customerToFind, nil
}

func (s *stubCustomerKYCRepo) UpdateCustomer(ctx context.Context, customer *entity.Customer) (*entity.Customer, error) {
	seen, _ := ctx.Value(customerKYCTxCtxKey{}).(bool)
	s.updateSeen = append(s.updateSeen, seen)
	return customer, nil
}

type stubCustomerKYCDocRepo struct {
	repository.CustomerKYCRepository
	withTXCalls         int
	countSeen           []bool
	findPendingSeen     []bool
	createSeen          []bool
	updateSeen          []bool
	findByCustomerSeen  []bool
	countResult         int
	pendingDocs         []*entity.CustomerKYCDocument
	customerDocs        []*entity.CustomerKYCDocument
}

func (s *stubCustomerKYCDocRepo) WithTX(tx repository.Tx) repository.CustomerKYCRepository {
	s.withTXCalls++
	return s
}

func (s *stubCustomerKYCDocRepo) CountByCustomer(ctx context.Context, customerID string) (int, error) {
	seen, _ := ctx.Value(customerKYCTxCtxKey{}).(bool)
	s.countSeen = append(s.countSeen, seen)
	return s.countResult, nil
}

func (s *stubCustomerKYCDocRepo) FindPendingByCustomer(ctx context.Context, customerID string) ([]*entity.CustomerKYCDocument, error) {
	seen, _ := ctx.Value(customerKYCTxCtxKey{}).(bool)
	s.findPendingSeen = append(s.findPendingSeen, seen)
	return s.pendingDocs, nil
}

func (s *stubCustomerKYCDocRepo) Create(ctx context.Context, doc *entity.CustomerKYCDocument) error {
	seen, _ := ctx.Value(customerKYCTxCtxKey{}).(bool)
	s.createSeen = append(s.createSeen, seen)
	return nil
}

func (s *stubCustomerKYCDocRepo) Update(ctx context.Context, doc *entity.CustomerKYCDocument) error {
	seen, _ := ctx.Value(customerKYCTxCtxKey{}).(bool)
	s.updateSeen = append(s.updateSeen, seen)
	return nil
}

func (s *stubCustomerKYCDocRepo) FindByCustomerID(ctx context.Context, customerID string) ([]*entity.CustomerKYCDocument, error) {
	seen, _ := ctx.Value(customerKYCTxCtxKey{}).(bool)
	s.findByCustomerSeen = append(s.findByCustomerSeen, seen)
	return s.customerDocs, nil
}

type stubUploadTokenRepo struct {
	repository.UploadTokenRepository
	token *entity.UploadToken
}

func (s *stubUploadTokenRepo) FindByID(ctx context.Context, tokenID string) (*entity.UploadToken, error) {
	return s.token, nil
}

func (s *stubUploadTokenRepo) MarkUsed(ctx context.Context, tokenID string) error {
	return nil
}

func TestUploadKYCDocumentUsecase_WithinTx(t *testing.T) {
	setupTempUploads(t)
	testFilePath := createTestFile(t, "test.jpg")

	shop := createTestShopForKYC()
	authUserID := "auth-user-1"
	ctx := tenant.WithTenant(context.Background(), shop)
	ctx = utils.WithUserID(ctx, authUserID)

	customer := createTestCustomerKYC("cust-1")
	customerRepo := &stubCustomerKYCRepo{customerToFind: customer}
	kycDocRepo := &stubCustomerKYCDocRepo{
		countResult: 0,
		pendingDocs: []*entity.CustomerKYCDocument{},
	}
	tokenRepo := &stubUploadTokenRepo{
		token: createValidUploadToken(authUserID, testFilePath),
	}
	txManager := &failCustomerBeginTxManager{}
	uow := &fakeCustomerKYCUoW{
		fn: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, customerKYCTxCtxKey{}, true)
		},
	}

	uc := customerusecase.NewUploadKYCDocumentUsecase(
		kycDocRepo,
		customerRepo,
		txManager,
		tokenRepo,
	).WithUnitOfWork(uow)

	req := &customerusecase.UploadKYCRequest{
		CustomerID:    "cust-1",
		DocumentType:  entity.KYCDocumentCNI,
		FilePath:      testFilePath,
		FileSizeBytes: 1024,
		MimeType:      "image/jpeg",
		Token:         "test-token-123",
	}

	result, err := uc.Execute(ctx, req)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, customerRepo.withTXCalls)
	assert.Equal(t, 0, kycDocRepo.withTXCalls)

	require.NotEmpty(t, customerRepo.findByIDSeen)
	for _, seen := range customerRepo.findByIDSeen {
		assert.True(t, seen, "expected txCtx to be propagated to customerRepo.FindByCustomerID")
	}
	require.NotEmpty(t, customerRepo.updateSeen)
	for _, seen := range customerRepo.updateSeen {
		assert.True(t, seen, "expected txCtx to be propagated to customerRepo.UpdateCustomer")
	}
	require.NotEmpty(t, kycDocRepo.countSeen)
	for _, seen := range kycDocRepo.countSeen {
		assert.True(t, seen, "expected txCtx to be propagated to kycDocRepo.CountByCustomer")
	}
	require.NotEmpty(t, kycDocRepo.findPendingSeen)
	for _, seen := range kycDocRepo.findPendingSeen {
		assert.True(t, seen, "expected txCtx to be propagated to kycDocRepo.FindPendingByCustomer")
	}
	require.NotEmpty(t, kycDocRepo.createSeen)
	for _, seen := range kycDocRepo.createSeen {
		assert.True(t, seen, "expected txCtx to be propagated to kycDocRepo.Create")
	}
}

func TestReviewKYCUsecase_WithinTx(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	shop := createTestShopForKYC()
	ctx := tenant.WithTenant(context.Background(), shop)

	customer := createTestCustomerKYC("cust-1")
	pendingDoc := createTestKYCDocument("doc-1", "cust-1", entity.KYCDocumentStatusPending)

	customerRepo := &stubCustomerKYCRepo{customerToFind: customer}
	kycDocRepo := &stubCustomerKYCDocRepo{
		pendingDocs:  []*entity.CustomerKYCDocument{pendingDoc},
		customerDocs: []*entity.CustomerKYCDocument{pendingDoc},
	}
	notifService := mockservice.NewMockNotificationService(ctrl)
	txManager := &failCustomerBeginTxManager{}
	uow := &fakeCustomerKYCUoW{
		fn: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, customerKYCTxCtxKey{}, true)
		},
	}

	uc := customerusecase.NewReviewKYCUsecase(
		customerRepo,
		kycDocRepo,
		notifService,
		txManager,
	).WithUnitOfWork(uow)

	req := &customerusecase.ReviewKYCRequest{
		CustomerID: "cust-1",
		Action:     customerusecase.ReviewKYCApprove,
	}

	result, err := uc.Execute(ctx, req)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, customerRepo.withTXCalls)
	assert.Equal(t, 0, kycDocRepo.withTXCalls)
	assert.Len(t, result.Documents, 1)

	require.NotEmpty(t, customerRepo.findByIDSeen)
	for _, seen := range customerRepo.findByIDSeen {
		assert.True(t, seen, "expected txCtx to be propagated to customerRepo.FindByCustomerID")
	}
	require.NotEmpty(t, customerRepo.updateSeen)
	for _, seen := range customerRepo.updateSeen {
		assert.True(t, seen, "expected txCtx to be propagated to customerRepo.UpdateCustomer")
	}
	require.NotEmpty(t, kycDocRepo.findPendingSeen)
	for _, seen := range kycDocRepo.findPendingSeen {
		assert.True(t, seen, "expected txCtx to be propagated to kycDocRepo.FindPendingByCustomer")
	}
	require.NotEmpty(t, kycDocRepo.updateSeen)
	for _, seen := range kycDocRepo.updateSeen {
		assert.True(t, seen, "expected txCtx to be propagated to kycDocRepo.Update")
	}
	require.NotEmpty(t, kycDocRepo.findByCustomerSeen)
	for _, seen := range kycDocRepo.findByCustomerSeen {
		assert.False(t, seen, "expected kycDocRepo.FindByCustomerID to run post-commit outside WithinTx")
	}
}
