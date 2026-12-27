package orderusecase_test

import (
	"context"
	"errors"
	"testing"

	orderusecase "Goshop/application/usecase/order_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type createOrderTxCtxKey struct{}

type fakeCreateOrderUoW struct {
	called int
	marker string
}

func (f *fakeCreateOrderUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.called++
	txCtx := context.WithValue(ctx, createOrderTxCtxKey{}, f.marker)
	return fn(txCtx)
}

type fakeCreateOrderTxManager struct {
	repository.TxManager
	beginTxCalled int
}

func (f *fakeCreateOrderTxManager) BeginTx(context.Context) (repository.Tx, error) {
	f.beginTxCalled++
	return nil, errors.New("BeginTx should not be called when UnitOfWork is configured")
}

type fakeCreateOrderCustomerRepo struct {
	repository.CustomerRepositoryInterface
	withTXCalled int
	gotCtx       context.Context
	customer     *entity.Customer
}

func (f *fakeCreateOrderCustomerRepo) WithTX(repository.Tx) repository.CustomerRepositoryInterface {
	f.withTXCalled++
	return f
}

func (f *fakeCreateOrderCustomerRepo) FindByCustomerID(ctx context.Context, _ string) (*entity.Customer, error) {
	f.gotCtx = ctx
	return f.customer, nil
}

type fakeCreateOrderProductRepo struct {
	repository.ProductRepository
	withTXCalled  int
	findByIDCtx   context.Context
	updateCtx     context.Context
	product       *entity.Product
}

func (f *fakeCreateOrderProductRepo) WithTX(repository.Tx) repository.ProductRepository {
	f.withTXCalled++
	return f
}

func (f *fakeCreateOrderProductRepo) FindByID(ctx context.Context, _ string) (*entity.Product, error) {
	f.findByIDCtx = ctx
	return f.product, nil
}

func (f *fakeCreateOrderProductRepo) Update(ctx context.Context, product *entity.Product) (*entity.Product, error) {
	f.updateCtx = ctx
	return product, nil
}

type fakeCreateOrderRepo struct {
	repository.OrderRepository
	withTXCalled int
	gotCtx       context.Context
}

func (f *fakeCreateOrderRepo) WithTX(repository.Tx) repository.OrderRepository {
	f.withTXCalled++
	return f
}

func (f *fakeCreateOrderRepo) Create(ctx context.Context, order *entity.Order) (*entity.Order, error) {
	f.gotCtx = ctx
	created := *order
	created.ID = "order-uow-1"
	return &created, nil
}

type fakeCreateOrderItemRepo struct {
	repository.OrderItemRepository
	withTXCalled int
	gotCtx       context.Context
}

func (f *fakeCreateOrderItemRepo) WithTX(repository.Tx) repository.OrderItemRepository {
	f.withTXCalled++
	return f
}

func (f *fakeCreateOrderItemRepo) Create(ctx context.Context, item *entity.OrderItem) (*entity.OrderItem, error) {
	f.gotCtx = ctx
	return item, nil
}

type fakeCreateOrderCODProofRepo struct {
	repository.CODProofRepository
	withTXCalled int
	createCalled int
	gotCtx       context.Context
}

func (f *fakeCreateOrderCODProofRepo) WithTX(repository.Tx) repository.CODProofRepository {
	f.withTXCalled++
	return f
}

func (f *fakeCreateOrderCODProofRepo) Create(ctx context.Context, _ *entity.CODProof) error {
	f.createCalled++
	f.gotCtx = ctx
	return nil
}

func assertCreateOrderTxCtx(t *testing.T, ctx context.Context, expected string, repoCall string) {
	t.Helper()
	require.NotNil(t, ctx, "expected non-nil context for %s", repoCall)
	got, _ := ctx.Value(createOrderTxCtxKey{}).(string)
	assert.Equal(t, expected, got, "expected %s to receive txCtx from UnitOfWork.WithinTx", repoCall)
}

func TestCreateOrderUsecase_WithinTx(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New()}
	ctx := tenant.WithTenant(context.Background(), shop)

	txMgr := &fakeCreateOrderTxManager{}
	uow := &fakeCreateOrderUoW{marker: "create-order-tx"}
	customerRepo := &fakeCreateOrderCustomerRepo{
		customer: &entity.Customer{ID: "cust-1", FirstName: "Alice", LastName: "Smith"},
	}
	productRepo := &fakeCreateOrderProductRepo{
		product: &entity.Product{ID: "prod-1", Name: "Phone", PriceCents: 25000, Stock: 5},
	}
	orderRepo := &fakeCreateOrderRepo{}
	orderItemRepo := &fakeCreateOrderItemRepo{}

	uc := orderusecase.NewCreateOrderUsecase(
		txMgr,
		productRepo,
		customerRepo,
		orderItemRepo,
		orderRepo,
		nil,
	).WithUnitOfWork(uow)

	order := &entity.Order{
		CustomerID:    "cust-1",
		PaymentMethod: string(entity.PaymentMethodMobileMoney),
		Items: []*entity.OrderItem{
			{ProductID: "prod-1", Quantity: 2},
		},
	}

	created, err := uc.Execute(ctx, order)
	require.NoError(t, err)
	require.NotNil(t, created)

	assert.Equal(t, 1, uow.called)
	assert.Equal(t, 0, txMgr.beginTxCalled)
	assert.Equal(t, 0, customerRepo.withTXCalled)
	assert.Equal(t, 0, productRepo.withTXCalled)
	assert.Equal(t, 0, orderRepo.withTXCalled)
	assert.Equal(t, 0, orderItemRepo.withTXCalled)

	assertCreateOrderTxCtx(t, customerRepo.gotCtx, "create-order-tx", "customerRepo.FindByCustomerID")
	assertCreateOrderTxCtx(t, productRepo.findByIDCtx, "create-order-tx", "productRepo.FindByID")
	assertCreateOrderTxCtx(t, productRepo.updateCtx, "create-order-tx", "productRepo.Update")
	assertCreateOrderTxCtx(t, orderRepo.gotCtx, "create-order-tx", "orderRepo.Create")
	assertCreateOrderTxCtx(t, orderItemRepo.gotCtx, "create-order-tx", "orderItemRepo.Create")
}

func TestCreateOrderUsecase_WithinTx_COD(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New()}
	ctx := tenant.WithTenant(context.Background(), shop)

	txMgr := &fakeCreateOrderTxManager{}
	uow := &fakeCreateOrderUoW{marker: "create-order-cod-tx"}
	customerRepo := &fakeCreateOrderCustomerRepo{
		customer: &entity.Customer{ID: "cust-2", FirstName: "Bob", LastName: "Jones"},
	}
	productRepo := &fakeCreateOrderProductRepo{
		product: &entity.Product{ID: "prod-2", Name: "Tablet", PriceCents: 40000, Stock: 3},
	}
	orderRepo := &fakeCreateOrderRepo{}
	orderItemRepo := &fakeCreateOrderItemRepo{}
	codProofRepo := &fakeCreateOrderCODProofRepo{}

	uc := orderusecase.NewCreateOrderUsecase(
		txMgr,
		productRepo,
		customerRepo,
		orderItemRepo,
		orderRepo,
		codProofRepo,
	).WithUnitOfWork(uow)

	order := &entity.Order{
		CustomerID:    "cust-2",
		PaymentMethod: string(entity.PaymentMethodCashOnDelivery),
		Items: []*entity.OrderItem{
			{ProductID: "prod-2", Quantity: 1},
		},
	}

	created, err := uc.Execute(ctx, order)
	require.NoError(t, err)
	require.NotNil(t, created)

	assert.Equal(t, 1, uow.called)
	assert.Equal(t, 0, txMgr.beginTxCalled)
	assert.Equal(t, 0, customerRepo.withTXCalled)
	assert.Equal(t, 0, productRepo.withTXCalled)
	assert.Equal(t, 0, orderRepo.withTXCalled)
	assert.Equal(t, 0, orderItemRepo.withTXCalled)
	assert.Equal(t, 0, codProofRepo.withTXCalled)
	assert.Equal(t, 1, codProofRepo.createCalled)

	assertCreateOrderTxCtx(t, customerRepo.gotCtx, "create-order-cod-tx", "customerRepo.FindByCustomerID")
	assertCreateOrderTxCtx(t, productRepo.findByIDCtx, "create-order-cod-tx", "productRepo.FindByID")
	assertCreateOrderTxCtx(t, productRepo.updateCtx, "create-order-cod-tx", "productRepo.Update")
	assertCreateOrderTxCtx(t, orderRepo.gotCtx, "create-order-cod-tx", "orderRepo.Create")
	assertCreateOrderTxCtx(t, orderItemRepo.gotCtx, "create-order-cod-tx", "orderItemRepo.Create")
	assertCreateOrderTxCtx(t, codProofRepo.gotCtx, "create-order-cod-tx", "codProofRepo.Create")
}
