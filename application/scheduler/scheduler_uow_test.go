package scheduler

import (
	"context"
	"testing"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

type schedulerUoWKey struct{}

type fakeSchedulerUoW struct {
	calls       int
	nestedCalls int
}

func (u *fakeSchedulerUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if ctx.Value(schedulerUoWKey{}) == true {
		u.nestedCalls++
		return fn(ctx)
	}
	u.calls++
	txCtx := context.WithValue(ctx, schedulerUoWKey{}, true)
	return fn(txCtx)
}

type stubSchedEscrowRepo struct {
	repository.EscrowAccountRepository
	claimed      bool
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubSchedEscrowRepo) WithTX(tx repository.Tx) repository.EscrowAccountRepository {
	s.withTXCalled = true
	return s
}

func (s *stubSchedEscrowRepo) ClaimRelease(ctx context.Context, id string, expectedStatus entity.EscrowAccountStatus, amount int64) (bool, error) {
	if ctx.Value(schedulerUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.claimed, nil
}

type stubSchedShopRepo struct {
	repository.ShopRepository
	shop *entity.Shop
}

func (s *stubSchedShopRepo) FindByID(ctx context.Context, id uuid.UUID) (*entity.Shop, error) {
	return s.shop, nil
}

type stubSchedPlatformRevRepo struct {
	repository.PlatformRevenueRepository
	credited int64
	sawTxCtx bool
}

func (s *stubSchedPlatformRevRepo) CreditRevenue(ctx context.Context, amountCents int64, referenceType, referenceID string) error {
	if ctx.Value(schedulerUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.credited += amountCents
	return nil
}

type stubSchedWalletRepo struct {
	repository.MerchantWalletRepository
	wallet       *entity.MerchantWallet
	updated      *entity.MerchantWallet
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubSchedWalletRepo) WithTX(tx repository.Tx) repository.MerchantWalletRepository {
	s.withTXCalled = true
	return s
}

func (s *stubSchedWalletRepo) FindByShopIDForUpdate(ctx context.Context, shopID uuid.UUID) (*entity.MerchantWallet, error) {
	if ctx.Value(schedulerUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.wallet, nil
}

func (s *stubSchedWalletRepo) Update(ctx context.Context, wallet *entity.MerchantWallet) error {
	if ctx.Value(schedulerUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.updated = wallet
	return nil
}

type stubSchedWalletTxnRepo struct {
	repository.WalletTransactionRepository
	created      *entity.WalletTransaction
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubSchedWalletTxnRepo) WithTX(tx repository.Tx) repository.WalletTransactionRepository {
	s.withTXCalled = true
	return s
}

func (s *stubSchedWalletTxnRepo) FindByReferenceIDAdmin(ctx context.Context, refType, refID string) (*entity.WalletTransaction, error) {
	return nil, repository.ErrWalletTransactionNotFound
}

func (s *stubSchedWalletTxnRepo) FindByReferenceID(ctx context.Context, refType, refID string) (*entity.WalletTransaction, error) {
	return nil, repository.ErrWalletTransactionNotFound
}

func (s *stubSchedWalletTxnRepo) Create(ctx context.Context, txn *entity.WalletTransaction) error {
	if ctx.Value(schedulerUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.created = txn
	return nil
}

type stubSchedWithdrawalRepo struct {
	repository.WithdrawalRepository
	withdrawal   *entity.Withdrawal
	updated      *entity.Withdrawal
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubSchedWithdrawalRepo) WithTX(tx repository.Tx) repository.WithdrawalRepository {
	s.withTXCalled = true
	return s
}

func (s *stubSchedWithdrawalRepo) FindByIDForUpdate(ctx context.Context, id uuid.UUID) (*entity.Withdrawal, error) {
	if ctx.Value(schedulerUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.withdrawal, nil
}

func (s *stubSchedWithdrawalRepo) Update(ctx context.Context, w *entity.Withdrawal) error {
	if ctx.Value(schedulerUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.updated = w
	return nil
}

func TestEscrowAutoReleaseScheduler_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	proofID := uuid.New()
	escrowID := uuid.New()

	uow := &fakeSchedulerUoW{}
	escrowRepo := &stubSchedEscrowRepo{claimed: true}
	shopRepo := &stubSchedShopRepo{shop: &entity.Shop{ID: shopID, Name: "Test Shop"}}
	platformRevRepo := &stubSchedPlatformRevRepo{}
	walletRepo := &stubSchedWalletRepo{wallet: entity.NewMerchantWallet(shopID)}
	walletTxnRepo := &stubSchedWalletTxnRepo{}

	sched := NewEscrowAutoReleaseScheduler(
		nil,
		escrowRepo,
		nil,
		nil,
		nil,
		shopRepo,
		walletRepo,
		walletTxnRepo,
		platformRevRepo,
		nil,
		nil,
		zerolog.Nop(),
	).WithUnitOfWork(uow)

	if err := sched.creditMerchantWallet(
		context.Background(),
		shopID.String(),
		9500,
		500,
		proofID.String(),
		escrowID.String(),
		entity.EscrowAccountFundsHeld,
	); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if uow.calls != 1 {
		t.Fatalf("expected 1 WithinTx call, got %d", uow.calls)
	}
	if !escrowRepo.sawTxCtx || !platformRevRepo.sawTxCtx || !walletRepo.sawTxCtx || !walletTxnRepo.sawTxCtx {
		t.Fatalf("expected all repositories to receive txCtx")
	}
	if platformRevRepo.credited != 500 {
		t.Fatalf("expected platform commission 500, got %d", platformRevRepo.credited)
	}
	if walletRepo.updated == nil || walletRepo.updated.BalanceCents != 9500 {
		t.Fatalf("expected wallet balance 9500, got %+v", walletRepo.updated)
	}
	if escrowRepo.withTXCalled || walletRepo.withTXCalled || walletTxnRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}

func TestCompensationPendingScheduler_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	withdrawalID := uuid.New()

	uow := &fakeSchedulerUoW{}
	withdrawal := &entity.Withdrawal{
		ID:          withdrawalID,
		ShopID:      shopID,
		AmountCents: 15000,
		Status:      entity.WithdrawalStatusCompensationPending,
	}
	withdrawalRepo := &stubSchedWithdrawalRepo{withdrawal: withdrawal}
	walletRepo := &stubSchedWalletRepo{wallet: entity.NewMerchantWallet(shopID)}
	walletTxnRepo := &stubSchedWalletTxnRepo{}
	creditWalletUC := walletusecase.NewCreditWalletUsecase(walletRepo, walletTxnRepo, nil, nil).WithUnitOfWork(uow)

	sched := NewCompensationPendingScheduler(
		nil,
		withdrawalRepo,
		creditWalletUC,
		nil,
		nil,
		zerolog.Nop(),
	).WithUnitOfWork(uow)

	if err := sched.processOne(context.Background(), withdrawal); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if uow.calls != 1 || uow.nestedCalls != 1 {
		t.Fatalf("expected 1 outer and 1 nested WithinTx call, got outer=%d nested=%d", uow.calls, uow.nestedCalls)
	}
	if !withdrawalRepo.sawTxCtx || !walletRepo.sawTxCtx || !walletTxnRepo.sawTxCtx {
		t.Fatalf("expected txCtx to propagate through withdrawal and nested creditWalletUC")
	}
	if withdrawalRepo.updated == nil || withdrawalRepo.updated.Status != entity.WithdrawalStatusFailed {
		t.Fatalf("expected withdrawal to be marked failed, got %+v", withdrawalRepo.updated)
	}
	if withdrawalRepo.withTXCalled || walletRepo.withTXCalled || walletTxnRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}
