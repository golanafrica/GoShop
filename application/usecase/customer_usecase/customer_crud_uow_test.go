package customerusecase_test

import (
	"context"
	"database/sql"
	"testing"

	customerusecase "Goshop/application/usecase/customer_usecase"
	"Goshop/domain/entity"
	userentity "Goshop/domain/entity/user_entity"
	"Goshop/domain/repository"
	userrepository "Goshop/domain/repository/user_repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type customerCRUDTxCtxKey struct{}

type fakeCustomerCRUDUoW struct {
	withinTxCalls int
	fn            func(ctx context.Context) context.Context
}

func (f *fakeCustomerCRUDUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.withinTxCalls++
	txCtx := ctx
	if f.fn != nil {
		txCtx = f.fn(ctx)
	}
	return fn(txCtx)
}

type panicCustomerCRUDTxManager struct {
	repository.TxManager
	beginTxCalls int
}

func (p *panicCustomerCRUDTxManager) BeginTx(ctx context.Context) (repository.Tx, error) {
	p.beginTxCalls++
	panic("BeginTx should not be called when UnitOfWork is wired")
}

type stubCustomerCRUDUserRepo struct {
	userrepository.UserRepository
}

func (s *stubCustomerCRUDUserRepo) FindUserByEmail(email string) (*userentity.UserEntity, error) {
	return nil, sql.ErrNoRows
}

type stubCustomerCRUDRepo struct {
	repository.CustomerRepositoryInterface
	withTXCalls    int
	findByEmailSeq []bool
	createSeq      []bool
	findByIDSeq    []bool
	updateSeq      []bool
	deleteSeq      []bool
	findAllSeq     []bool
	customerToFind *entity.Customer
	customersList  []*entity.Customer
}

func (s *stubCustomerCRUDRepo) WithTX(tx repository.Tx) repository.CustomerRepositoryInterface {
	s.withTXCalls++
	return s
}

func (s *stubCustomerCRUDRepo) FindByEmail(ctx context.Context, email string) (*entity.Customer, error) {
	seen, _ := ctx.Value(customerCRUDTxCtxKey{}).(bool)
	s.findByEmailSeq = append(s.findByEmailSeq, seen)
	return nil, sql.ErrNoRows
}

func (s *stubCustomerCRUDRepo) Create(ctx context.Context, customer *entity.Customer) (*entity.Customer, error) {
	seen, _ := ctx.Value(customerCRUDTxCtxKey{}).(bool)
	s.createSeq = append(s.createSeq, seen)
	created := *customer
	created.ID = "cust-created-1"
	return &created, nil
}

func (s *stubCustomerCRUDRepo) FindByCustomerID(ctx context.Context, customerID string) (*entity.Customer, error) {
	seen, _ := ctx.Value(customerCRUDTxCtxKey{}).(bool)
	s.findByIDSeq = append(s.findByIDSeq, seen)
	return s.customerToFind, nil
}

func (s *stubCustomerCRUDRepo) UpdateCustomer(ctx context.Context, customer *entity.Customer) (*entity.Customer, error) {
	seen, _ := ctx.Value(customerCRUDTxCtxKey{}).(bool)
	s.updateSeq = append(s.updateSeq, seen)
	return customer, nil
}

func (s *stubCustomerCRUDRepo) DeleteCustomer(ctx context.Context, customerID string) error {
	seen, _ := ctx.Value(customerCRUDTxCtxKey{}).(bool)
	s.deleteSeq = append(s.deleteSeq, seen)
	return nil
}

func (s *stubCustomerCRUDRepo) FindAllCustomers(ctx context.Context) ([]*entity.Customer, error) {
	seen, _ := ctx.Value(customerCRUDTxCtxKey{}).(bool)
	s.findAllSeq = append(s.findAllSeq, seen)
	return s.customersList, nil
}

func newCustomerCRUDUoW() *fakeCustomerCRUDUoW {
	return &fakeCustomerCRUDUoW{
		fn: func(ctx context.Context) context.Context {
			return context.WithValue(ctx, customerCRUDTxCtxKey{}, true)
		},
	}
}

func TestCreateCustomerUsecase_WithinTx(t *testing.T) {
	repo := &stubCustomerCRUDRepo{}
	userRepo := &stubCustomerCRUDUserRepo{}
	txManager := &panicCustomerCRUDTxManager{}
	uow := newCustomerCRUDUoW()

	uc := customerusecase.NewCreateCustomerUsecase(repo, userRepo, txManager).WithUnitOfWork(uow)

	customer := &entity.Customer{
		FirstName: "John",
		LastName:  "Doe",
		Email:     "john@mail.com",
	}

	result, err := uc.Execute(context.Background(), customer)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "cust-created-1", result.ID)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, repo.withTXCalls)
	require.NotEmpty(t, repo.findByEmailSeq)
	for _, seen := range repo.findByEmailSeq {
		assert.True(t, seen, "expected txCtx to be propagated to FindByEmail")
	}
	require.NotEmpty(t, repo.createSeq)
	for _, seen := range repo.createSeq {
		assert.True(t, seen, "expected txCtx to be propagated to Create")
	}
}

func TestUpdateCustomerUsecase_WithinTx(t *testing.T) {
	existing := &entity.Customer{
		ID:        "id1",
		FirstName: "Old",
		LastName:  "X",
		Email:     "old@mail.com",
	}
	repo := &stubCustomerCRUDRepo{customerToFind: existing}
	txManager := &panicCustomerCRUDTxManager{}
	uow := newCustomerCRUDUoW()

	uc := customerusecase.NewUpdateCustomerUsecase(repo, txManager).WithUnitOfWork(uow)

	result, err := uc.Execute(context.Background(), &entity.Customer{ID: "id1", FirstName: "New"})

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "New", result.FirstName)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, repo.withTXCalls)
	require.NotEmpty(t, repo.findByIDSeq)
	for _, seen := range repo.findByIDSeq {
		assert.True(t, seen, "expected txCtx to be propagated to FindByCustomerID")
	}
	require.NotEmpty(t, repo.updateSeq)
	for _, seen := range repo.updateSeq {
		assert.True(t, seen, "expected txCtx to be propagated to UpdateCustomer")
	}
}

func TestDeleteCustomerUsecase_WithinTx(t *testing.T) {
	existing := &entity.Customer{
		ID:        "id1",
		FirstName: "John",
		LastName:  "Doe",
		Email:     "john@mail.com",
	}
	repo := &stubCustomerCRUDRepo{customerToFind: existing}
	txManager := &panicCustomerCRUDTxManager{}
	uow := newCustomerCRUDUoW()

	uc := customerusecase.NewDeleteCustomerUsecase(repo, txManager).WithUnitOfWork(uow)

	err := uc.Execute(context.Background(), "id1")

	require.NoError(t, err)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, repo.withTXCalls)
	require.NotEmpty(t, repo.findByIDSeq)
	for _, seen := range repo.findByIDSeq {
		assert.True(t, seen, "expected txCtx to be propagated to FindByCustomerID")
	}
	require.NotEmpty(t, repo.deleteSeq)
	for _, seen := range repo.deleteSeq {
		assert.True(t, seen, "expected txCtx to be propagated to DeleteCustomer")
	}
}

func TestGetCustomerByIdUsecase_WithinTx(t *testing.T) {
	existing := &entity.Customer{
		ID:        "cust-123",
		FirstName: "John",
		LastName:  "Doe",
		Email:     "john@example.com",
	}
	repo := &stubCustomerCRUDRepo{customerToFind: existing}
	txManager := &panicCustomerCRUDTxManager{}
	uow := newCustomerCRUDUoW()

	uc := customerusecase.NewGetCustomerByIdUsecase(repo, txManager).WithUnitOfWork(uow)

	result, err := uc.Execute(context.Background(), "cust-123")

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, existing, result)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, repo.withTXCalls)
	require.NotEmpty(t, repo.findByIDSeq)
	for _, seen := range repo.findByIDSeq {
		assert.True(t, seen, "expected txCtx to be propagated to FindByCustomerID")
	}
}

func TestGetAllCustomersUsecase_WithinTx(t *testing.T) {
	repo := &stubCustomerCRUDRepo{
		customersList: []*entity.Customer{
			{ID: "1"},
			{ID: "2"},
		},
	}
	txManager := &panicCustomerCRUDTxManager{}
	uow := newCustomerCRUDUoW()

	uc := customerusecase.NewGetAllCustomersUsecase(repo, txManager).WithUnitOfWork(uow)

	result, err := uc.Execute(context.Background())

	require.NoError(t, err)
	assert.Len(t, result, 2)
	assert.Equal(t, 1, uow.withinTxCalls)
	assert.Equal(t, 0, txManager.beginTxCalls)
	assert.Equal(t, 0, repo.withTXCalls)
	require.NotEmpty(t, repo.findAllSeq)
	for _, seen := range repo.findAllSeq {
		assert.True(t, seen, "expected txCtx to be propagated to FindAllCustomers")
	}
}
