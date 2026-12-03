package scheduler

import (
	"context"
	"testing"
	"time"

	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"
	mockservice "Goshop/mocks/service"

	"github.com/DATA-DOG/go-sqlmock" // Assure-toi d'avoir ce package, ou utilise ton propre mock DB
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestProcessExpiredWallet_AutoSuspend(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockFreezeRepo := mockrepo.NewMockAccountFreezeRepository(ctrl)
	mockNotif := mockservice.NewMockNotificationService(ctrl)

	// Mock DB pour éviter le panic sur insertJobAction
	db, mock, err := sqlmock.New()
	assert.NoError(t, err)
	defer db.Close()

	// On mocke l'insertion idempotente (elle peut retourner 0 ou 1 row affected)
	mock.ExpectExec(`INSERT INTO wallet_freeze_job_actions`).
		WillReturnResult(sqlmock.NewResult(1, 1))

	sched := &WalletGraceExpiryScheduler{
		db:           db,
		freezeRepo:   mockFreezeRepo,
		notifService: mockNotif,
		logger:       zerolog.Nop(),
	}

	ctx := context.Background()
	shopID := "shop-123"
	now := time.Now().UTC()
	expiredAt := now.Add(-24 * time.Hour) // Expiré depuis 1 jour

	wallet := &entity.MerchantWallet{
		ShopID:      shopID,
		DebtCents:   50000,
		FrozenUntil: &expiredAt,
	}

	freezeRecord := &entity.AccountFreeze{
		ShopID:            shopID,
		FrozenAt:          now.Add(-8 * 24 * time.Hour), // Gelé il y a 8 jours
		GracePeriodEndsAt: expiredAt,
	}

	// 1. Le scheduler doit chercher le gel actif
	mockFreezeRepo.EXPECT().FindActiveByShopID(ctx, shopID).Return(freezeRecord, nil)

	// 2. Il doit appeler Update après la résolution
	mockFreezeRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil)

	// 3. La notification doit être envoyée
	mockNotif.EXPECT().SendNotification(ctx, gomock.Any()).Return(nil)

	err = sched.processExpiredWallet(ctx, "run-1", wallet, "auto_suspend")

	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestProcessExpiredWallet_AutoSuspend_FailClosed(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockNotif := mockservice.NewMockNotificationService(ctrl)

	sched := &WalletGraceExpiryScheduler{
		freezeRepo:   nil,
		notifService: mockNotif,
		logger:       zerolog.Nop(),
	}

	ctx := context.Background()
	now := time.Now().UTC()
	expiredAt := now.Add(-24 * time.Hour)
	wallet := &entity.MerchantWallet{
		ShopID:      "shop-123",
		DebtCents:   50000,
		FrozenUntil: &expiredAt,
	}

	err := sched.processExpiredWallet(ctx, "run-1", wallet, "auto_suspend")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "freezeRepo is not configured")
}
