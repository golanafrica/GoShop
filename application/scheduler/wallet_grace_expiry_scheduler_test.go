package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"Goshop/domain/entity"
	mockrepo "Goshop/mocks/repository"
	mockservice "Goshop/mocks/service"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestProcessExpiredWallet_AutoSuspend(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockFreezeRepo := mockrepo.NewMockAccountFreezeRepository(ctrl)
	mockNotif := mockservice.NewMockNotificationService(ctrl)

	db, mock, err := sqlmock.New()
	assert.NoError(t, err)
	defer db.Close()

	mock.ExpectExec(`INSERT INTO wallet_freeze_job_actions`).
		WillReturnResult(sqlmock.NewResult(1, 1))

	sched := &WalletGraceExpiryScheduler{
		db:           db,
		freezeRepo:   mockFreezeRepo,
		notifService: mockNotif,
		logger:       zerolog.Nop(),
	}

	ctx := context.Background()
	shopID := uuid.MustParse("00000000-0000-0000-0000-000000000123")
	now := time.Now().UTC()
	expiredAt := now.Add(-24 * time.Hour)

	wallet := &entity.MerchantWallet{
		ShopID:      shopID,
		DebtCents:   50000,
		FrozenUntil: &expiredAt,
	}

	// ✅ entity.AccountFreeze.ShopID est un string, donc on utilise .String()
	freezeRecord := &entity.AccountFreeze{
		ShopID:            shopID.String(),
		FrozenAt:          now.Add(-8 * 24 * time.Hour),
		GracePeriodEndsAt: expiredAt,
	}

	// ✅ AccountFreezeRepository.FindActiveByShopID attend toujours un string
	mockFreezeRepo.EXPECT().FindActiveByShopID(ctx, shopID.String()).Return(freezeRecord, nil)
	mockFreezeRepo.EXPECT().Update(ctx, gomock.Any()).Return(nil)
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
		ShopID:      uuid.MustParse("00000000-0000-0000-0000-000000000123"),
		DebtCents:   50000,
		FrozenUntil: &expiredAt,
	}

	err := sched.processExpiredWallet(ctx, "run-1", wallet, "auto_suspend")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "freezeRepo is not configured")
}
