package orderusecase_test

import (
	"context"
	"testing"

	orderusecase "Goshop/application/usecase/order_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type orderReadTxCtxKey struct{}

type fakeOrderReadUoW struct {
	called int
	marker string
}

func (f *fakeOrderReadUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.called++
	txCtx := context.WithValue(ctx, orderReadTxCtxKey{}, f.marker)
	return fn(txCtx)
}

type panicOrderReadTxManager struct {
	repository.TxManager
	beginTxCalled int
}

func (p *panicOrderReadTxManager) BeginTx(context.Context) (repository.Tx, error) {
	p.beginTxCalled++
	panic("BeginTx should not be called when UnitOfWork is configured")
}

type stubOrderReadRepo struct {
	repository.OrderRepository
	withTXCalled int
	findByIDCtx  context.Context
	findByIDArg  string
	findAllCtx   context.Context
	order        *entity.Order
	orders       []*entity.Order
}

func (s *stubOrderReadRepo) WithTX(repository.Tx) repository.OrderRepository {
	s.withTXCalled++
	return s
}

func (s *stubOrderReadRepo) FindByID(ctx context.Context, id string) (*entity.Order, error) {
	s.findByIDCtx = ctx
	s.findByIDArg = id
	return s.order, nil
}

func (s *stubOrderReadRepo) FindAll(ctx context.Context) ([]*entity.Order, error) {
	s.findAllCtx = ctx
	return s.orders, nil
}

func TestGetOrderByIdUsecase_WithinTx(t *testing.T) {
	uow := &fakeOrderReadUoW{marker: "get-order-by-id-tx"}
	txMgr := &panicOrderReadTxManager{}
	repo := &stubOrderReadRepo{
		order: &entity.Order{
			ID:         "order-1",
			Status:     "PENDING",
			CustomerID: "cust-1",
			TotalCents: 10000,
		},
	}

	got, err := orderusecase.NewGetOrderByIdUsecase(repo, txMgr).
		WithUnitOfWork(uow).
		Execute(context.Background(), "order-1")

	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "order-1", got.ID)

	assert.Equal(t, 1, uow.called)
	assert.Equal(t, 0, txMgr.beginTxCalled)
	assert.Equal(t, 0, repo.withTXCalled)
	assert.Equal(t, "order-1", repo.findByIDArg)

	require.NotNil(t, repo.findByIDCtx)
	marker, _ := repo.findByIDCtx.Value(orderReadTxCtxKey{}).(string)
	assert.Equal(t, "get-order-by-id-tx", marker)
}

func TestGetAllOrderUsecase_WithinTx(t *testing.T) {
	expected := []*entity.Order{
		{ID: "order-1", Status: "PENDING", CustomerID: "cust-1", TotalCents: 10000},
		{ID: "order-2", Status: "DELIVERED", CustomerID: "cust-2", TotalCents: 20000},
	}

	uow := &fakeOrderReadUoW{marker: "get-all-orders-tx"}
	txMgr := &panicOrderReadTxManager{}
	repo := &stubOrderReadRepo{
		orders: expected,
	}

	got, err := orderusecase.NewGetAllOrderUsecase(repo, txMgr).
		WithUnitOfWork(uow).
		Execute(context.Background())

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, expected, got)

	assert.Equal(t, 1, uow.called)
	assert.Equal(t, 0, txMgr.beginTxCalled)
	assert.Equal(t, 0, repo.withTXCalled)

	require.NotNil(t, repo.findAllCtx)
	marker, _ := repo.findAllCtx.Value(orderReadTxCtxKey{}).(string)
	assert.Equal(t, "get-all-orders-tx", marker)
}
