package orderusecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type v622TxCtxKey struct{}

type v622FakeUoW struct {
	marker string
}

func (f *v622FakeUoW) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(context.WithValue(ctx, v622TxCtxKey{}, f.marker))
}

type v622PanicTxManager struct{}

func (v622PanicTxManager) BeginTx(context.Context) (repository.Tx, error) {
	panic("unexpected BeginTx call when UnitOfWork is configured")
}

type v622AtomicProductRepo struct {
	repository.ProductRepository
	products        map[string]*entity.Product
	incrementCalled bool
	incremented     []string
	findByIDCall    int
	updateCalled    bool
}

func (f *v622AtomicProductRepo) WithTX(repository.Tx) repository.ProductRepository {
	return f
}

func (f *v622AtomicProductRepo) FindByID(_ context.Context, id string) (*entity.Product, error) {
	f.findByIDCall++
	p, ok := f.products[id]
	if !ok {
		return nil, errors.New("product not found")
	}
	copied := *p
	return &copied, nil
}

func (f *v622AtomicProductRepo) Update(_ context.Context, product *entity.Product) (*entity.Product, error) {
	f.updateCalled = true
	return product, nil
}

func (f *v622AtomicProductRepo) IncrementStockAtomic(_ context.Context, productID string, quantity int) (int, error) {
	f.incrementCalled = true
	f.incremented = append(f.incremented, productID)
	p := f.products[productID]
	p.Stock += quantity
	return p.Stock, nil
}

type v622ConflictOrderRepo struct {
	repository.OrderRepository
	order              *entity.Order
	updateOrderCalled  bool
	updateIfStatusCall int
	expectedStatuses   []entity.OrderStatus
}

func (f *v622ConflictOrderRepo) WithTX(repository.Tx) repository.OrderRepository {
	return f
}

func (f *v622ConflictOrderRepo) FindByID(_ context.Context, _ string) (*entity.Order, error) {
	if f.order == nil {
		return nil, errors.New("order not found")
	}
	return f.order, nil
}

func (f *v622ConflictOrderRepo) UpdateOrder(_ context.Context, _ *entity.Order) error {
	f.updateOrderCalled = true
	return nil
}

func (f *v622ConflictOrderRepo) UpdateOrderIfStatus(_ context.Context, _ *entity.Order, expectedStatuses ...entity.OrderStatus) error {
	f.updateIfStatusCall++
	f.expectedStatuses = append([]entity.OrderStatus(nil), expectedStatuses...)
	return repository.ErrOrderStatusConflict
}

func (f *v622ConflictOrderRepo) UpdateStatusIfCurrent(_ context.Context, _ uuid.UUID, _ string, _ ...string) error {
	return repository.ErrOrderStatusConflict
}

var _ repository.ConditionalOrderStatusUpdater = (*v622ConflictOrderRepo)(nil)

func TestCancelOrderUsecase_V622_ConflictSkipsStockRestore(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New()}
	ctx := tenant.WithTenant(context.Background(), shop)

	uow := &v622FakeUoW{marker: "v622-cancel-tx"}
	productRepo := &v622AtomicProductRepo{
		products: map[string]*entity.Product{
			"prod-a": {ID: "prod-a", Name: "Product A", PriceCents: 1000, Stock: 5},
			"prod-b": {ID: "prod-b", Name: "Product B", PriceCents: 2000, Stock: 3},
		},
	}
	order := &entity.Order{
		ID:            "order-cancel-v622",
		Status:        string(entity.OrderStatusPendingConfirmation),
		PaymentMethod: string(entity.PaymentMethodCashOnDelivery),
		Items: []*entity.OrderItem{
			{ProductID: "prod-b", Quantity: 2},
			{ProductID: "prod-a", Quantity: 4},
		},
	}
	orderRepo := &v622ConflictOrderRepo{order: order}

	uc := NewCancelOrderUsecase(
		orderRepo,
		productRepo,
		nil,
		v622PanicTxManager{},
	).WithUnitOfWork(uow)

	cancelled, err := uc.Execute(ctx, order.ID)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repository.ErrOrderStatusConflict))
	assert.Nil(t, cancelled)

	assert.Equal(t, 1, orderRepo.updateIfStatusCall)
	assert.False(t, orderRepo.updateOrderCalled)
	assert.False(t, productRepo.incrementCalled)
	assert.Empty(t, productRepo.incremented)
	assert.Equal(t, 0, productRepo.findByIDCall)
	assert.False(t, productRepo.updateCalled)
	assert.Equal(t, 5, productRepo.products["prod-a"].Stock)
	assert.Equal(t, 3, productRepo.products["prod-b"].Stock)
}

func TestAcceptOrderUsecase_V622_ExpiredConflictSkipsStockRestore(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New()}
	ctx := tenant.WithTenant(context.Background(), shop)

	past := time.Now().Add(-1 * time.Hour)
	uow := &v622FakeUoW{marker: "v622-accept-tx"}
	productRepo := &v622AtomicProductRepo{
		products: map[string]*entity.Product{
			"prod-a": {ID: "prod-a", Name: "Product A", PriceCents: 1000, Stock: 5},
		},
	}
	order := &entity.Order{
		ID:            "order-accept-expired-v622",
		Status:        string(entity.OrderStatusPendingConfirmation),
		PaymentMethod: string(entity.PaymentMethodCashOnDelivery),
		ReservedUntil: &past,
		Items: []*entity.OrderItem{
			{ProductID: "prod-a", Quantity: 2},
		},
	}
	orderRepo := &v622ConflictOrderRepo{order: order}

	uc := NewAcceptOrderUsecase(
		orderRepo,
		productRepo,
		nil,
		v622PanicTxManager{},
	).WithUnitOfWork(uow)

	accepted, err := uc.Execute(ctx, order.ID)
	require.Error(t, err)
	assert.True(t, errors.Is(err, repository.ErrOrderStatusConflict))
	assert.Nil(t, accepted)

	assert.Equal(t, 1, orderRepo.updateIfStatusCall)
	assert.False(t, orderRepo.updateOrderCalled)
	assert.False(t, productRepo.incrementCalled)
	assert.Empty(t, productRepo.incremented)
	assert.Equal(t, 0, productRepo.findByIDCall)
	assert.False(t, productRepo.updateCalled)
	assert.Equal(t, 5, productRepo.products["prod-a"].Stock)
}
