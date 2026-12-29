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

type h03RestoreAtomicProductRepo struct {
	repository.ProductRepository
	products     map[string]*entity.Product
	incrementErr map[string]error
	incremented  []string
	incrementCtx []context.Context
	findByIDCall int
	updateCalled bool
}

func (f *h03RestoreAtomicProductRepo) WithTX(repository.Tx) repository.ProductRepository {
	return f
}

func (f *h03RestoreAtomicProductRepo) FindByID(_ context.Context, id string) (*entity.Product, error) {
	f.findByIDCall++
	p, ok := f.products[id]
	if !ok {
		return nil, errors.New("product not found")
	}
	copied := *p
	return &copied, nil
}

func (f *h03RestoreAtomicProductRepo) Update(_ context.Context, product *entity.Product) (*entity.Product, error) {
	f.updateCalled = true
	return product, nil
}

func (f *h03RestoreAtomicProductRepo) IncrementStockAtomic(ctx context.Context, productID string, quantity int) (int, error) {
	f.incremented = append(f.incremented, productID)
	f.incrementCtx = append(f.incrementCtx, ctx)
	if err, ok := f.incrementErr[productID]; ok && err != nil {
		return 0, err
	}
	p := f.products[productID]
	p.Stock += quantity
	return p.Stock, nil
}

type h03RestoreStubOrderRepo struct {
	repository.OrderRepository
	order         *entity.Order
	updatedOrders []*entity.Order
}

func (f *h03RestoreStubOrderRepo) WithTX(repository.Tx) repository.OrderRepository {
	return f
}

func (f *h03RestoreStubOrderRepo) FindByID(_ context.Context, _ string) (*entity.Order, error) {
	if f.order == nil {
		return nil, errors.New("order not found")
	}
	return f.order, nil
}

func (f *h03RestoreStubOrderRepo) UpdateOrder(_ context.Context, order *entity.Order) error {
	f.updatedOrders = append(f.updatedOrders, order)
	return nil
}

func TestCancelOrderUsecase_H03_AtomicStockRestoreDeterministicOrder(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New()}
	ctx := tenant.WithTenant(context.Background(), shop)

	uow := &h03FakeUoW{marker: "h03-cancel-tx"}
	productRepo := &h03RestoreAtomicProductRepo{
		products: map[string]*entity.Product{
			"prod-a": {ID: "prod-a", Name: "Product A", PriceCents: 1000, Stock: 5},
			"prod-b": {ID: "prod-b", Name: "Product B", PriceCents: 2000, Stock: 3},
		},
	}
	order := &entity.Order{
		ID:            "order-cancel-1",
		Status:        string(entity.OrderStatusPendingConfirmation),
		PaymentMethod: string(entity.PaymentMethodCashOnDelivery),
		Items: []*entity.OrderItem{
			{ProductID: "prod-b", Quantity: 2},
			{ProductID: "prod-a", Quantity: 4},
		},
	}
	orderRepo := &h03RestoreStubOrderRepo{order: order}

	uc := orderusecase.NewCancelOrderUsecase(
		orderRepo,
		productRepo,
		nil,
		&h03PanicTxManager{},
	).WithUnitOfWork(uow)

	cancelled, err := uc.Execute(ctx, order.ID)
	require.NoError(t, err)
	require.NotNil(t, cancelled)
	assert.Equal(t, string(entity.OrderStatusCancelled), cancelled.Status)

	assert.Equal(t, []string{"prod-a", "prod-b"}, productRepo.incremented)
	require.Len(t, productRepo.incrementCtx, 2)
	for _, rCtx := range productRepo.incrementCtx {
		got, _ := rCtx.Value(h03TxCtxKey{}).(string)
		assert.Equal(t, "h03-cancel-tx", got)
	}
	assert.Equal(t, 0, productRepo.findByIDCall)
	assert.False(t, productRepo.updateCalled)
	assert.Equal(t, 9, productRepo.products["prod-a"].Stock)
	assert.Equal(t, 5, productRepo.products["prod-b"].Stock)
}

func TestCancelOrderUsecase_H03_IncrementStockAtomicErrorPropagated(t *testing.T) {
	shop := &entity.Shop{ID: uuid.New()}
	ctx := tenant.WithTenant(context.Background(), shop)

	expectedErr := errors.New("atomic restore failed")
	uow := &h03FakeUoW{marker: "h03-cancel-tx-err"}
	productRepo := &h03RestoreAtomicProductRepo{
		products: map[string]*entity.Product{
			"prod-a": {ID: "prod-a", Name: "Product A", PriceCents: 1000, Stock: 5},
		},
		incrementErr: map[string]error{
			"prod-a": expectedErr,
		},
	}
	order := &entity.Order{
		ID:            "order-cancel-2",
		Status:        string(entity.OrderStatusPendingConfirmation),
		PaymentMethod: string(entity.PaymentMethodCashOnDelivery),
		Items: []*entity.OrderItem{
			{ProductID: "prod-a", Quantity: 2},
		},
	}
	orderRepo := &h03RestoreStubOrderRepo{order: order}

	uc := orderusecase.NewCancelOrderUsecase(
		orderRepo,
		productRepo,
		nil,
		&h03PanicTxManager{},
	).WithUnitOfWork(uow)

	cancelled, err := uc.Execute(ctx, order.ID)
	require.Error(t, err)
	assert.ErrorIs(t, err, expectedErr)
	assert.Nil(t, cancelled)
	assert.Equal(t, 0, productRepo.findByIDCall)
	assert.False(t, productRepo.updateCalled)
}
