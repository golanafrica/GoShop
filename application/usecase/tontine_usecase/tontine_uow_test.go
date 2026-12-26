package tontineusecase_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	tontineusecase "Goshop/application/usecase/tontine_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/tenant"
	"Goshop/infrastructure/payment"
	mockrepo "Goshop/mocks/repository"
	mockusecase "Goshop/mocks/usecase"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type tontineUowCtxKey struct{}

type fakeTontineUnitOfWork struct {
	calls      int
	committed  int
	rolledBack int
}

func (f *fakeTontineUnitOfWork) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	f.calls++
	txCtx := context.WithValue(ctx, tontineUowCtxKey{}, f.calls)
	if err := fn(txCtx); err != nil {
		f.rolledBack++
		return err
	}
	f.committed++
	return nil
}

func assertHasTontineTxCtx(t *testing.T, ctx context.Context) {
	t.Helper()
	assert.NotNil(t, ctx.Value(tontineUowCtxKey{}), "expected repository call to receive txCtx from UnitOfWork.WithinTx")
}

func assertNoTontineTxCtx(t *testing.T, ctx context.Context) {
	t.Helper()
	assert.Nil(t, ctx.Value(tontineUowCtxKey{}), "expected external call to run outside UnitOfWork.WithinTx")
}

func TestCreateTontineGroupUsecase_WithUnitOfWork_Success(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	settingsRepo := mockrepo.NewMockProductTontineSettingsRepository(ctrl)
	productRepo := mockrepo.NewMockProductRepository(ctrl)
	customerRepo := mockrepo.NewMockCustomerRepositoryInterface(ctrl)
	scoreRepo := mockrepo.NewMockCustomerReliabilityScoreRepository(ctrl)
	uow := &fakeTontineUnitOfWork{}

	uc := tontineusecase.NewCreateTontineGroupUsecase(
		groupRepo,
		participantRepo,
		settingsRepo,
		productRepo,
		customerRepo,
		scoreRepo,
		nil,
	).WithUnitOfWork(uow)

	ctx, shopID := createTestContextForTontine()
	productID := uuid.New().String()
	customerID := "cust-creator-1"
	req := &tontineusecase.CreateGroupRequest{
		Name:              "Tontine Famille Test",
		ProductID:         productID,
		CreatorCustomerID: customerID,
		CircleType:        entity.TontineCircleFamily,
		TotalCycles:       3,
	}

	product := &entity.Product{ID: productID, PriceCents: 30000}
	settings := &entity.ProductTontineSettings{
		ProductID:        productID,
		ShopID:           shopID.String(),
		IsTontineEnabled: true,
		MinParticipants:  2,
		MaxParticipants:  10,
		AllowFamilyCircle: true,
	}
	customer := &entity.Customer{ID: customerID, KYCLevel: entity.KYCLevelVerified}
	score := entity.NewCustomerReliabilityScore(customerID)

	productRepo.EXPECT().FindByID(gomock.Any(), productID).Return(product, nil)
	settingsRepo.EXPECT().FindByProductID(gomock.Any(), productID).Return(settings, nil)
	customerRepo.EXPECT().FindByCustomerID(gomock.Any(), customerID).Return(customer, nil)
	scoreRepo.EXPECT().FindByCustomerID(gomock.Any(), customerID).Return(score, nil)
	groupRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, g *entity.TontineGroup) error {
		assertHasTontineTxCtx(t, txCtx)
		if g.ID == "" {
			g.ID = uuid.New().String()
		}
		return nil
	})
	participantRepo.EXPECT().Add(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.TontineParticipant) error {
		assertHasTontineTxCtx(t, txCtx)
		return nil
	})

	group, err := uc.Execute(ctx, req)

	require.NoError(t, err)
	require.NotNil(t, group)
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 1, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
}

func TestCreateTontineGroupUsecase_WithUnitOfWork_RollsBackOnAddError(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	settingsRepo := mockrepo.NewMockProductTontineSettingsRepository(ctrl)
	productRepo := mockrepo.NewMockProductRepository(ctrl)
	customerRepo := mockrepo.NewMockCustomerRepositoryInterface(ctrl)
	scoreRepo := mockrepo.NewMockCustomerReliabilityScoreRepository(ctrl)
	uow := &fakeTontineUnitOfWork{}

	uc := tontineusecase.NewCreateTontineGroupUsecase(
		groupRepo,
		participantRepo,
		settingsRepo,
		productRepo,
		customerRepo,
		scoreRepo,
		nil,
	).WithUnitOfWork(uow)

	ctx, shopID := createTestContextForTontine()
	productID := uuid.New().String()
	customerID := "cust-creator-2"
	req := &tontineusecase.CreateGroupRequest{
		Name:              "Tontine Rollback Test",
		ProductID:         productID,
		CreatorCustomerID: customerID,
		CircleType:        entity.TontineCircleFamily,
		TotalCycles:       3,
	}

	product := &entity.Product{ID: productID, PriceCents: 30000}
	settings := &entity.ProductTontineSettings{
		ProductID:        productID,
		ShopID:           shopID.String(),
		IsTontineEnabled: true,
		MinParticipants:  2,
		MaxParticipants:  10,
		AllowFamilyCircle: true,
	}
	customer := &entity.Customer{ID: customerID, KYCLevel: entity.KYCLevelVerified}
	score := entity.NewCustomerReliabilityScore(customerID)

	productRepo.EXPECT().FindByID(gomock.Any(), productID).Return(product, nil)
	settingsRepo.EXPECT().FindByProductID(gomock.Any(), productID).Return(settings, nil)
	customerRepo.EXPECT().FindByCustomerID(gomock.Any(), customerID).Return(customer, nil)
	scoreRepo.EXPECT().FindByCustomerID(gomock.Any(), customerID).Return(score, nil)
	groupRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, g *entity.TontineGroup) error {
		assertHasTontineTxCtx(t, txCtx)
		if g.ID == "" {
			g.ID = uuid.New().String()
		}
		return nil
	})
	participantRepo.EXPECT().Add(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.TontineParticipant) error {
		assertHasTontineTxCtx(t, txCtx)
		return errors.New("add participant failed")
	})

	group, err := uc.Execute(ctx, req)

	require.Error(t, err)
	assert.Nil(t, group)
	assert.Contains(t, err.Error(), "failed to add creator as participant")
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 0, uow.committed)
	assert.Equal(t, 1, uow.rolledBack)
}

func TestJoinTontineGroupUsecase_WithUnitOfWork_CommitsWhenGroupStarts(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	customerRepo := mockrepo.NewMockCustomerRepositoryInterface(ctrl)
	uow := &fakeTontineUnitOfWork{}

	uc := tontineusecase.NewJoinTontineGroupUsecase(groupRepo, participantRepo, customerRepo).
		WithUnitOfWork(uow)

	ctx, shopID := createTestContextForTontine()
	req := validJoinGroupRequest()
	group := pendingTontineGroup(shopID.String())
	group.TotalCycles = 3
	customer := &entity.Customer{ID: req.CustomerID, KYCLevel: entity.KYCLevelVerified}

	groupRepo.EXPECT().FindByInviteCode(gomock.Any(), req.InviteCode).Return(group, nil)
	customerRepo.EXPECT().FindByCustomerID(gomock.Any(), req.CustomerID).Return(customer, nil)
	participantRepo.EXPECT().FindByGroupAndCustomer(gomock.Any(), group.ID, req.CustomerID).DoAndReturn(func(txCtx context.Context, _, _ string) (*entity.TontineParticipant, error) {
		assertHasTontineTxCtx(t, txCtx)
		return nil, nil
	})
	participantRepo.EXPECT().CountByGroup(gomock.Any(), group.ID).DoAndReturn(func(txCtx context.Context, _ string) (int, error) {
		assertHasTontineTxCtx(t, txCtx)
		return 2, nil
	})
	participantRepo.EXPECT().Add(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.TontineParticipant) error {
		assertHasTontineTxCtx(t, txCtx)
		return nil
	})
	groupRepo.EXPECT().Start(gomock.Any(), group.ID).DoAndReturn(func(txCtx context.Context, _ string) error {
		assertHasTontineTxCtx(t, txCtx)
		return nil
	})

	resp, err := uc.Execute(ctx, req)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.GroupReady)
	assert.Equal(t, entity.TontineStatusActive, resp.Group.Status)
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 1, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
}

func TestJoinTontineGroupUsecase_WithUnitOfWork_RollsBackWhenStartFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	customerRepo := mockrepo.NewMockCustomerRepositoryInterface(ctrl)
	uow := &fakeTontineUnitOfWork{}

	uc := tontineusecase.NewJoinTontineGroupUsecase(groupRepo, participantRepo, customerRepo).
		WithUnitOfWork(uow)

	ctx, shopID := createTestContextForTontine()
	req := validJoinGroupRequest()
	group := pendingTontineGroup(shopID.String())
	group.TotalCycles = 3
	customer := &entity.Customer{ID: req.CustomerID, KYCLevel: entity.KYCLevelVerified}

	groupRepo.EXPECT().FindByInviteCode(gomock.Any(), req.InviteCode).Return(group, nil)
	customerRepo.EXPECT().FindByCustomerID(gomock.Any(), req.CustomerID).Return(customer, nil)
	participantRepo.EXPECT().FindByGroupAndCustomer(gomock.Any(), group.ID, req.CustomerID).DoAndReturn(func(txCtx context.Context, _, _ string) (*entity.TontineParticipant, error) {
		assertHasTontineTxCtx(t, txCtx)
		return nil, nil
	})
	participantRepo.EXPECT().CountByGroup(gomock.Any(), group.ID).DoAndReturn(func(txCtx context.Context, _ string) (int, error) {
		assertHasTontineTxCtx(t, txCtx)
		return 2, nil
	})
	participantRepo.EXPECT().Add(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.TontineParticipant) error {
		assertHasTontineTxCtx(t, txCtx)
		return nil
	})
	groupRepo.EXPECT().Start(gomock.Any(), group.ID).DoAndReturn(func(txCtx context.Context, _ string) error {
		assertHasTontineTxCtx(t, txCtx)
		return errors.New("start failed")
	})

	resp, err := uc.Execute(ctx, req)

	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "erreur démarrage groupe")
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 0, uow.committed)
	assert.Equal(t, 1, uow.rolledBack)
}

func TestPayCycleUsecase_WithUnitOfWork_ProviderOutsideTx(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	paymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	rateRepo := mockrepo.NewMockCommissionRateRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)
	uow := &fakeTontineUnitOfWork{}

	uc := tontineusecase.NewPayCycleUsecase(
		groupRepo,
		participantRepo,
		paymentRepo,
		rateRepo,
		nil,
		registry,
	).WithUnitOfWork(uow)

	ctx, shopID := createTestContextForTontine()
	groupID := uuid.New().String()
	participantID := uuid.New().String()
	customerID := "cust-pay-1"

	group := &entity.TontineGroup{
		ID:                  groupID,
		ShopID:              shopID.String(),
		Status:              entity.TontineStatusActive,
		CircleType:          entity.TontineCircleFamily,
		CurrentCycle:        1,
		TotalCycles:         3,
		AmountPerCycleCents: 10000,
	}
	participant := &entity.TontineParticipant{
		ID:         participantID,
		GroupID:    groupID,
		CustomerID: customerID,
		Status:     entity.ParticipantStatusActive,
	}
	rate := &entity.CommissionRate{RateBps: 250}

	req := &tontineusecase.PayCycleRequest{
		GroupID:     groupID,
		CustomerID:  customerID,
		Operator:    "orange_money",
		PhoneNumber: "+22670000000",
		Flow:        "indirect",
	}

	groupRepo.EXPECT().FindByID(gomock.Any(), groupID).Return(group, nil)
	participantRepo.EXPECT().FindByGroupAndCustomer(gomock.Any(), groupID, customerID).Return(participant, nil)
	paymentRepo.EXPECT().FindByParticipantAndCycleForUpdate(gomock.Any(), participantID, 1).DoAndReturn(func(txCtx context.Context, _ string, _ int) (*entity.TontinePayment, error) {
		assertHasTontineTxCtx(t, txCtx)
		return nil, sql.ErrNoRows
	})
	rateRepo.EXPECT().GetDefaultRate(gomock.Any(), shopID.String(), "tontine_family").DoAndReturn(func(txCtx context.Context, _, _ string) (*entity.CommissionRate, error) {
		assertHasTontineTxCtx(t, txCtx)
		return rate, nil
	})
	paymentRepo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(txCtx context.Context, _ *entity.TontinePayment) error {
		assertHasTontineTxCtx(t, txCtx)
		return nil
	})
	registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderYengaPay).DoAndReturn(func(extCtx context.Context, _ entity.PaymentProvider) (payment.Provider, error) {
		assertNoTontineTxCtx(t, extCtx)
		return provider, nil
	})
	provider.EXPECT().InitiatePayment(gomock.Any(), gomock.Any()).DoAndReturn(func(extCtx context.Context, _ *payment.PaymentRequest) (*payment.PaymentResponse, error) {
		assertNoTontineTxCtx(t, extCtx)
		return &payment.PaymentResponse{ProviderRef: "yenga-intent-1", RedirectURL: "https://pay.example/1"}, nil
	})
	paymentRepo.EXPECT().SetProviderIntentID(gomock.Any(), gomock.Any(), "yenga-intent-1").Return(nil)

	resp, err := uc.Execute(ctx, req)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "yenga-intent-1", resp.YengaIntentID)
	assert.Equal(t, 1, uow.calls)
	assert.Equal(t, 1, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
}

func TestSyncTontinePaymentUsecase_WithUnitOfWork_MarksFailedOutsideProviderTx(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	paymentRepo := mockrepo.NewMockTontinePaymentRepository(ctrl)
	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	registry := mockusecase.NewMockPaymentRegistry(ctrl)
	provider := mockusecase.NewMockProvider(ctrl)
	uow := &fakeTontineUnitOfWork{}

	uc := tontineusecase.NewSyncTontinePaymentUsecase(
		paymentRepo,
		groupRepo,
		registry,
		nil,
		nil,
	).WithUnitOfWork(uow)

	existing := &entity.TontinePayment{
		ID:               "tp-uow-1",
		CustomerID:       "cust-1",
		Status:           entity.TontinePaymentProcessing,
		ProviderIntentID: "intent-uow-1",
	}

	gomock.InOrder(
		paymentRepo.EXPECT().FindByIDUnscopedForUpdate(gomock.Any(), "tp-uow-1").DoAndReturn(func(txCtx context.Context, _ string) (*entity.TontinePayment, error) {
			assertHasTontineTxCtx(t, txCtx)
			return existing, nil
		}),
		registry.EXPECT().GetAvailable(gomock.Any(), entity.ProviderYengaPay).DoAndReturn(func(extCtx context.Context, _ entity.PaymentProvider) (payment.Provider, error) {
			assertNoTontineTxCtx(t, extCtx)
			return provider, nil
		}),
		provider.EXPECT().CheckStatus(gomock.Any(), "intent-uow-1").DoAndReturn(func(extCtx context.Context, _ string) (*payment.PaymentStatus, error) {
			assertNoTontineTxCtx(t, extCtx)
			return &payment.PaymentStatus{
				ProviderRef: "ext-fail-1",
				Status:      entity.PaymentStatusFailed,
			}, nil
		}),
		paymentRepo.EXPECT().FindByIDUnscopedForUpdate(gomock.Any(), "tp-uow-1").DoAndReturn(func(txCtx context.Context, _ string) (*entity.TontinePayment, error) {
			assertHasTontineTxCtx(t, txCtx)
			return existing, nil
		}),
		paymentRepo.EXPECT().UpdateStatus(gomock.Any(), "tp-uow-1", string(entity.TontinePaymentFailed)).DoAndReturn(func(txCtx context.Context, _, _ string) error {
			assertHasTontineTxCtx(t, txCtx)
			return nil
		}),
	)

	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: uuid.New()})
	resp, err := uc.Execute(ctx, &tontineusecase.SyncPaymentRequest{
		PaymentID:  "tp-uow-1",
		CustomerID: "cust-1",
	})

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Synced)
	assert.Equal(t, string(entity.TontinePaymentFailed), resp.CurrentStatus)
	assert.Equal(t, 2, uow.calls)
	assert.Equal(t, 2, uow.committed)
	assert.Equal(t, 0, uow.rolledBack)
}
