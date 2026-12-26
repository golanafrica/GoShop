package tontineusecase_test

import (
	"errors"
	"testing"

	tontineusecase "Goshop/application/usecase/tontine_usecase"
	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestJoinTontineGroupUsecase_WithTxManager_CommitsWhenGroupStarts(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	txGroupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	txParticipantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	customerRepo := mockrepo.NewMockCustomerRepositoryInterface(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	tx := mockrepo.NewMockTx(ctrl)

	uc := tontineusecase.NewJoinTontineGroupUsecase(groupRepo, participantRepo, customerRepo).
		WithTxManager(txManager)

	ctx, shopID := createTestContextForTontine()
	req := validJoinGroupRequest()
	group := pendingTontineGroup(shopID.String())
	group.TotalCycles = 3
	customer := &entity.Customer{ID: req.CustomerID, KYCLevel: entity.KYCLevelVerified}

	groupRepo.EXPECT().FindByInviteCode(gomock.Any(), req.InviteCode).Return(group, nil)
	customerRepo.EXPECT().FindByCustomerID(gomock.Any(), req.CustomerID).Return(customer, nil)
	txManager.EXPECT().BeginTx(gomock.Any()).Return(tx, nil)
	groupRepo.EXPECT().WithTX(tx).Return(txGroupRepo)
	participantRepo.EXPECT().WithTX(tx).Return(txParticipantRepo)
	txParticipantRepo.EXPECT().FindByGroupAndCustomer(gomock.Any(), group.ID, req.CustomerID).Return(nil, nil)
	txParticipantRepo.EXPECT().CountByGroup(gomock.Any(), group.ID).Return(2, nil)
	txParticipantRepo.EXPECT().Add(gomock.Any(), gomock.Any()).Return(nil)
	txGroupRepo.EXPECT().Start(gomock.Any(), group.ID).Return(nil)
	tx.EXPECT().Commit().Return(nil)

	resp, err := uc.Execute(ctx, req)

	assert.NoError(t, err)
	assert.NotNil(t, resp)
	assert.True(t, resp.GroupReady)
	assert.Equal(t, entity.TontineStatusActive, resp.Group.Status)
}

func TestJoinTontineGroupUsecase_WithTxManager_RollsBackWhenStartFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	txGroupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	txParticipantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	customerRepo := mockrepo.NewMockCustomerRepositoryInterface(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	tx := mockrepo.NewMockTx(ctrl)

	uc := tontineusecase.NewJoinTontineGroupUsecase(groupRepo, participantRepo, customerRepo).
		WithTxManager(txManager)

	ctx, shopID := createTestContextForTontine()
	req := validJoinGroupRequest()
	group := pendingTontineGroup(shopID.String())
	group.TotalCycles = 3
	customer := &entity.Customer{ID: req.CustomerID, KYCLevel: entity.KYCLevelVerified}

	groupRepo.EXPECT().FindByInviteCode(gomock.Any(), req.InviteCode).Return(group, nil)
	customerRepo.EXPECT().FindByCustomerID(gomock.Any(), req.CustomerID).Return(customer, nil)
	txManager.EXPECT().BeginTx(gomock.Any()).Return(tx, nil)
	groupRepo.EXPECT().WithTX(tx).Return(txGroupRepo)
	participantRepo.EXPECT().WithTX(tx).Return(txParticipantRepo)
	txParticipantRepo.EXPECT().FindByGroupAndCustomer(gomock.Any(), group.ID, req.CustomerID).Return(nil, nil)
	txParticipantRepo.EXPECT().CountByGroup(gomock.Any(), group.ID).Return(2, nil)
	txParticipantRepo.EXPECT().Add(gomock.Any(), gomock.Any()).Return(nil)
	txGroupRepo.EXPECT().Start(gomock.Any(), group.ID).Return(errors.New("start failed"))
	tx.EXPECT().Rollback().Return(nil)

	resp, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "erreur démarrage groupe")
}

func TestJoinTontineGroupUsecase_WithTxManager_RollsBackWhenGroupFull(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	groupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	txGroupRepo := mockrepo.NewMockTontineGroupRepository(ctrl)
	participantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	txParticipantRepo := mockrepo.NewMockTontineParticipantRepository(ctrl)
	customerRepo := mockrepo.NewMockCustomerRepositoryInterface(ctrl)
	txManager := mockrepo.NewMockTxManager(ctrl)
	tx := mockrepo.NewMockTx(ctrl)

	uc := tontineusecase.NewJoinTontineGroupUsecase(groupRepo, participantRepo, customerRepo).
		WithTxManager(txManager)

	ctx, shopID := createTestContextForTontine()
	req := validJoinGroupRequest()
	group := pendingTontineGroup(shopID.String())
	group.TotalCycles = 3
	customer := &entity.Customer{ID: req.CustomerID, KYCLevel: entity.KYCLevelVerified}

	groupRepo.EXPECT().FindByInviteCode(gomock.Any(), req.InviteCode).Return(group, nil)
	customerRepo.EXPECT().FindByCustomerID(gomock.Any(), req.CustomerID).Return(customer, nil)
	txManager.EXPECT().BeginTx(gomock.Any()).Return(tx, nil)
	groupRepo.EXPECT().WithTX(tx).Return(txGroupRepo)
	participantRepo.EXPECT().WithTX(tx).Return(txParticipantRepo)
	txParticipantRepo.EXPECT().FindByGroupAndCustomer(gomock.Any(), group.ID, req.CustomerID).Return(nil, nil)
	txParticipantRepo.EXPECT().CountByGroup(gomock.Any(), group.ID).Return(3, nil)
	tx.EXPECT().Rollback().Return(nil)

	resp, err := uc.Execute(ctx, req)

	assert.Error(t, err)
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "complet")
}package tontineusecase_test
