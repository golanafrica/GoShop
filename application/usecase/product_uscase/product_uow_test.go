package productuscase_test

import (
	"context"
	"testing"
	"time"

	dto "Goshop/application/dto/product_dto"
	productuscase "Goshop/application/usecase/product_uscase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type productTxCtxKey struct{}

type fakeProductUoW struct {
	withinTxCalls int
	fn            func(ctx context.Context) context.Context
}

func (f *fakeProductUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.withinTxCalls++
	txCtx := ctx
	if f.fn != nil {
		txCtx = f.fn(ctx)
	}
	return fn(txCtx)
}

type panicProductTxManager struct {
	repository.TxManager
	beginTxCalls int
}

func (p *panicProductTxManager) BeginTx(ctx context.Context) (repository.Tx, error) {
	p.beginTxCalls++
	panic("BeginTx should not be called when UnitOfWork is wired")
}

type stubProductUoWRepo struct {
	repository.ProductRepository
	withTXCalls   int
	createSeq     []bool
	findByIDSeq   []bool
	updateSeq     []bool
	deleteSeq     []bool
	productToFind *entity.Product
}

func (s *stubProductUoWRepo) WithTX(tx repository.Tx) repository.ProductRepository {
	s.withTXCalls++
	return s
}

func (s *stubProductUoWRepo) Create(ctx context.Context, p *entity.Product) error {
	seen, _ := ctx.Value(productTxCtxKey{}).(bool)
	s.createSeq = append(s.createSeq, seen)
	p.ID = "test-product-123"
	p.CreatedAt = time.Now()
	p.UpdatedAt = time.Now()
	return nil
}

func (s *stubProductUoWRepo) FindByID(ctx context.Context, id string) (*entity.Product, error) {
	seen, _ := ctx.Value(productTxCtxKey{}).(bool)
	s.findByIDSeq = append(s.findByIDSeq, seen)
	return s.productToFind, nil
}

func (s *stubProductUoWRepo) Update(ctx context.Context, p *entity.Product) (*entity.Product, error) {
	seen, _ := ctx.Value(productTxCtxKey{}).(bool)
	s.updateSeq = append(s.updateSeq, seen)
	return p, nil
}

func (s *stubProductUoWRepo) Delete(ctx context.Context, id string) error {
	seen, _ := ctx.Value(productTxCtxKey{}).(bool)
	s.deleteSeq = append(s.deleteSeq, seen)
	return nil
}

func newProductUoW() *fakeProductUoW {
	return &fakeProductUoW{
		fn: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, productTxCtxKey{}, true)
		},
	}
}

func TestCreateProductUsecase_WithinTx(t *testing.T) {
	repo := &stubProductUoWRepo{}
	txManager := &panicProductTxManager{}
	uow := newProductUoW()

	uc := productuscase.NewCreateProductUsecase(repo, txManager).WithUnitOfWork(uow)

	input := dto.CreateProductRequest{
		Name:        "Laptop Dell",
		Description: "XPS 15",
		PriceCents:  150000,
		Stock:       10,
	}

	response, err := uc.Execute(context.Background(), input)

	require.NoError(t, err)
	require.NotNil(t, response)
	assert.Equal(t, "test-product-123", response.ID)
	assert.Equal(t, "Laptop Dell", response.Name)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, repo.withTXCalls)
	require.NotEmpty(t, repo.createSeq)
	for _, seen := range repo.createSeq {
		assert.True(t, seen, "expected txCtx to be propagated to Create")
	}
}

func TestUpdateProductUsecase_WithinTx(t *testing.T) {
	existing := &entity.Product{
		ID:          "product-123",
		Name:        "Old Name",
		Description: "Old Desc",
		PriceCents:  10000,
		Stock:       5,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	repo := &stubProductUoWRepo{productToFind: existing}
	txManager := &panicProductTxManager{}
	uow := newProductUoW()

	uc := productuscase.NewUpdateProductUsecase(repo, txManager).WithUnitOfWork(uow)

	input := &entity.Product{
		ID:          "product-123",
		Name:        "New Product",
		Description: "New Desc",
		PriceCents:  20000,
		Stock:       10,
	}

	result, err := uc.Execute(context.Background(), input)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "New Product", result.Name)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, repo.withTXCalls)
	require.NotEmpty(t, repo.findByIDSeq)
	for _, seen := range repo.findByIDSeq {
		assert.True(t, seen, "expected txCtx to be propagated to FindByID")
	}
	require.NotEmpty(t, repo.updateSeq)
	for _, seen := range repo.updateSeq {
		assert.True(t, seen, "expected txCtx to be propagated to Update")
	}
}

func TestDeleteProductUsecase_WithinTx(t *testing.T) {
	existing := &entity.Product{
		ID:   "ID123",
		Name: "Test Product",
	}
	repo := &stubProductUoWRepo{productToFind: existing}
	txManager := &panicProductTxManager{}
	uow := newProductUoW()

	uc := productuscase.NewDeleteProductUsecase(repo, txManager).WithUnitOfWork(uow)

	err := uc.Execute(context.Background(), "ID123")

	require.NoError(t, err)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, repo.withTXCalls)
	require.NotEmpty(t, repo.findByIDSeq)
	for _, seen := range repo.findByIDSeq {
		assert.True(t, seen, "expected txCtx to be propagated to FindByID")
	}
	require.NotEmpty(t, repo.deleteSeq)
	for _, seen := range repo.deleteSeq {
		assert.True(t, seen, "expected txCtx to be propagated to Delete")
	}
}
