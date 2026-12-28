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

type h03TxCtxKey struct{}

type h03FakeUoW struct {
	called int
	marker string
}

func (f *h03FakeUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.called++
	txCtx := context.WithValue(ctx, h03TxCtxKey{}, f.marker)
	return fn(txCtx)
}

type h03PanicTxManager struct {
	repository.TxManager
}

func (f *h03PanicTxManager) BeginTx(context.Context) (repository.Tx, error) {
	panic("BeginTx should not be called when UnitOfWork is configured")
}

type h03AtomicProductRepo struct {
	repository.ProductRepository
	products     map[string]*entity.Product
	decrementErr map[string]error
	decremented  []string
	decrementCtx []context.Context
	updateCalled bool
}

func (f *h03AtomicProductRepo) WithTX(repository.Tx) repository.ProductRepository {
	return f
}

func (f *h03AtomicProductRepo) FindByID(_ context.Context, id string) (*entity.Product, error) {
	p, ok := f.products[id]
	if !ok {
		return nil, errors.New("product not found")
	}
	copied := *p
	return &copied, nil
}

func (f *h03AtomicProductRepo) Update(_ context.Context, product *entity.Product) (*entity.Product, error) {
	f.updateCalled = true
	return product, nil
}

func (f *h03AtomicProductRepo) DecrementStockAtomic(ctx context.Context, productID string, quantity int) (int, error) {
	f.decremented = append(f.decremented, productID)
	f.decrementCtx = append(f.decrementCtx, ctx)
	if err, ok := f.decrementErr[productID]; ok && err != nil {
		return 0, err
	}
	p := f.products[productID]
	p.Stock -= quantity
	return p.Stock, nil
}

type h03StubCustomerRepo struct {
	repository.CustomerRepositoryInterface
	customer *entity.Customer
}

func (f *h03StubCustomerRepo) WithTX(repository.Tx) repository.CustomerRepositoryInterface {
	return f
}

func (f *h03StubCustomerRepo) FindByCustomerID(_ context.Context, _ string) (*entity.Customer, error) {
	return f.customer, nil
}

type h03StubOrderRepo struct {
	repository.OrderRepository
	createCalled bool
}

func (f *h03StubOrderRepo) WithTX(repository.Tx) repository.OrderRepository {
	return f
}

func (f *h03StubOrderRepo) Create(_ context.Context, order *entity.Order) (*entity.Order, error) {
	f.createCalled = true
	created := *order
	created.ID = "order-h03-1"
	return &created, nil
}

type h03StubOrderItemRepo struct {
	repository.OrderItemRepository
}

func (f *h03StubOrderItemRepo) WithTX(repository.Tx) repository.OrderItemRepository {
	return f
}

func (f *h03StubOrderItemRepo) Create(_ context.Context, item *entity.OrderItem) (*entity.OrderItem, error) {
	return item, nil
}

func TestCreateOrderUsecase_H03_AtomicStockDecrementDeterministicOrder(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New()}
	ctx := tenant.WithTenant(context.Background(), shop)

	uow := &h03FakeUoW{marker: "h03-tx"}
	productRepo := &h03AtomicProductRepo{
		products: map[string]*entity.Product{
			"prod-a": {ID: "prod-a", Name: "Product A", PriceCents: 1000, Stock: 10},
			"prod-b": {ID: "prod-b", Name: "Product B", PriceCents: 2000, Stock: 8},
		},
	}
	customerRepo := &h03StubCustomerRepo{
		customer: &entity.Customer{ID: "cust-1", FirstName: "Alice", LastName: "Smith"},
	}
	orderRepo := &h03StubOrderRepo{}
	orderItemRepo := &h03StubOrderItemRepo{}

	uc := orderusecase.NewCreateOrderUsecase(
		&h03PanicTxManager{},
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
			{ProductID: "prod-b", Quantity: 2},
			{ProductID: "prod-a", Quantity: 3},
		},
	}

	created, err := uc.Execute(ctx, order)
	require.NoError(t, err)
	require.NotNil(t, created)

	assert.Equal(t, []string{"prod-a", "prod-b"}, productRepo.decremented)
	require.Len(t, productRepo.decrementCtx, 2)
	for _, dCtx := range productRepo.decrementCtx {
		got, _ := dCtx.Value(h03TxCtxKey{}).(string)
		assert.Equal(t, "h03-tx", got)
	}
	assert.False(t, productRepo.updateCalled)
	assert.True(t, orderRepo.createCalled)
}

func TestCreateOrderUsecase_H03_InsufficientStockAbortsOrder(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New()}
	ctx := tenant.WithTenant(context.Background(), shop)

	uow := &h03FakeUoW{marker: "h03-tx-err"}
	productRepo := &h03AtomicProductRepo{
		products: map[string]*entity.Product{
			"prod-a": {ID: "prod-a", Name: "Product A", PriceCents: 1000, Stock: 5},
		},
		decrementErr: map[string]error{
			"prod-a": errors.New("insufficient stock or product not found: prod-a"),
		},
	}
	customerRepo := &h03StubCustomerRepo{
		customer: &entity.Customer{ID: "cust-1", FirstName: "Alice", LastName: "Smith"},
	}
	orderRepo := &h03StubOrderRepo{}
	orderItemRepo := &h03StubOrderItemRepo{}

	uc := orderusecase.NewCreateOrderUsecase(
		&h03PanicTxManager{},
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
			{ProductID: "prod-a", Quantity: 2},
		},
	}

	created, err := uc.Execute(ctx, order)
	require.Error(t, err)
	assert.Nil(t, created)
	assert.False(t, orderRepo.createCalled)
}
