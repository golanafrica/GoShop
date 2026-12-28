package scheduler

import (
	"context"
	"errors"
	"testing"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

type onlineCommTxKey struct{}

type fakeOnlineCommUoW struct {
	calls       int
	nestedCalls int
}

func (u *fakeOnlineCommUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if ctx.Value(onlineCommTxKey{}) == true {
		u.nestedCalls++
		return fn(ctx)
	}
	u.calls++
	txCtx := context.WithValue(ctx, onlineCommTxKey{}, true)
	return fn(txCtx)
}

type stubOnlineCommPaymentRepo struct {
	repository.PaymentRepository
	sawTxCtx    bool
	lastStatus  entity.CommissionStatus
	lastCents   int64
	updateCalls int
	updateErr   error
}

func (s *stubOnlineCommPaymentRepo) UpdateCommissionStatus(ctx context.Context, paymentID string, status entity.CommissionStatus, amountCents int64) error {
	s.updateCalls++
	if ctx.Value(onlineCommTxKey{}) == true {
		s.sawTxCtx = true
	}
	s.lastStatus = status
	s.lastCents = amountCents
	return s.updateErr
}

type stubOnlineCommBatchRepo struct {
	repository.CommissionBatchRepository
}

func (s *stubOnlineCommBatchRepo) CreateBatchItem(ctx context.Context, item *repository.CommissionBatchItem) error {
	return nil
}

type stubOnlineCommRateRepo struct {
	repository.CommissionRateRepository
	rate *entity.CommissionRate
}

func (s *stubOnlineCommRateRepo) GetDefaultRate(ctx context.Context, shopID string, txType entity.TransactionType) (*entity.CommissionRate, error) {
	return s.rate, nil
}

type stubOnlineCommWalletRepo struct {
	repository.MerchantWalletRepository
	wallet      *entity.MerchantWallet
	sawTxCtx    bool
	updateCalls int
}

func (s *stubOnlineCommWalletRepo) FindByShopIDForUpdate(ctx context.Context, shopID uuid.UUID) (*entity.MerchantWallet, error) {
	if ctx.Value(onlineCommTxKey{}) == true {
		s.sawTxCtx = true
	}
	return s.wallet, nil
}

func (s *stubOnlineCommWalletRepo) Update(ctx context.Context, wallet *entity.MerchantWallet) error {
	s.updateCalls++
	if ctx.Value(onlineCommTxKey{}) == true {
		s.sawTxCtx = true
	}
	s.wallet = wallet
	return nil
}

type stubOnlineCommWalletTxnRepo struct {
	repository.WalletTransactionRepository
	sawTxCtx    bool
	createCalls int
}

func (s *stubOnlineCommWalletTxnRepo) Create(ctx context.Context, txn *entity.WalletTransaction) error {
	s.createCalls++
	if ctx.Value(onlineCommTxKey{}) == true {
		s.sawTxCtx = true
	}
	return nil
}

func TestOnlinePaymentScheduler_C01_WithinTx_AtomicClaimAndDebit(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New()
	paymentID := uuid.New()

	uow := &fakeOnlineCommUoW{}
	paymentRepo := &stubOnlineCommPaymentRepo{}
	batchRepo := &stubOnlineCommBatchRepo{}
	rateRepo := &stubOnlineCommRateRepo{rate: &entity.CommissionRate{RateBps: 500, IsActive: true}}
	wallet := entity.NewMerchantWallet(shopID)
	wallet.BalanceCents = 10000
	walletRepo := &stubOnlineCommWalletRepo{wallet: wallet}
	walletTxnRepo := &stubOnlineCommWalletTxnRepo{}
	debitUC := walletusecase.NewDebitWalletUsecase(walletRepo, walletTxnRepo, nil).WithUnitOfWork(uow)

	sched := NewOnlinePaymentScheduler(
		paymentRepo,
		batchRepo,
		rateRepo,
		walletRepo,
		walletTxnRepo,
		debitUC,
		nil,
		zerolog.Nop(),
	).WithUnitOfWork(uow)

	batch := &repository.CommissionBatch{ID: uuid.New().String()}
	payment := &entity.Payment{
		ID:          paymentID,
		OrderID:     orderID,
		ShopID:      shopID,
		AmountCents: 10000,
	}

	sched.processPayment(context.Background(), batch, payment)

	if uow.calls != 1 {
		t.Fatalf("expected WithinTx to be called 1 time, got %d", uow.calls)
	}
	if !paymentRepo.sawTxCtx {
		t.Fatalf("expected UpdateCommissionStatus to receive txCtx")
	}
	if paymentRepo.lastStatus != entity.CommissionStatusCollected {
		t.Fatalf("expected CommissionStatusCollected, got %v", paymentRepo.lastStatus)
	}
	if !walletRepo.sawTxCtx || !walletTxnRepo.sawTxCtx {
		t.Fatalf("expected wallet debit repositories to receive the same txCtx")
	}
	if walletRepo.updateCalls != 1 || walletTxnRepo.createCalls != 1 {
		t.Fatalf("expected 1 wallet update and 1 wallet txn creation, got updates=%d txns=%d", walletRepo.updateCalls, walletTxnRepo.createCalls)
	}
	if batch.SuccessfulCollections != 1 {
		t.Fatalf("expected batch.SuccessfulCollections == 1, got %d", batch.SuccessfulCollections)
	}
}

func TestOnlinePaymentScheduler_C01_AlreadyProcessedSkipsWithoutDebit(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New()
	paymentID := uuid.New()

	uow := &fakeOnlineCommUoW{}
	paymentRepo := &stubOnlineCommPaymentRepo{
		updateErr: errors.New("commission already processed or payment not found: " + paymentID.String()),
	}
	batchRepo := &stubOnlineCommBatchRepo{}
	rateRepo := &stubOnlineCommRateRepo{rate: &entity.CommissionRate{RateBps: 500, IsActive: true}}
	wallet := entity.NewMerchantWallet(shopID)
	wallet.BalanceCents = 10000
	walletRepo := &stubOnlineCommWalletRepo{wallet: wallet}
	walletTxnRepo := &stubOnlineCommWalletTxnRepo{}
	debitUC := walletusecase.NewDebitWalletUsecase(walletRepo, walletTxnRepo, nil).WithUnitOfWork(uow)

	sched := NewOnlinePaymentScheduler(
		paymentRepo,
		batchRepo,
		rateRepo,
		walletRepo,
		walletTxnRepo,
		debitUC,
		nil,
		zerolog.Nop(),
	).WithUnitOfWork(uow)

	batch := &repository.CommissionBatch{ID: uuid.New().String()}
	payment := &entity.Payment{
		ID:          paymentID,
		OrderID:     orderID,
		ShopID:      shopID,
		AmountCents: 10000,
	}

	sched.processPayment(context.Background(), batch, payment)

	if batch.SkippedProofs != 1 || batch.SuccessfulCollections != 0 || batch.FailedCollections != 0 {
		t.Fatalf("expected skipped=1 success=0 failed=0, got skipped=%d success=%d failed=%d",
			batch.SkippedProofs, batch.SuccessfulCollections, batch.FailedCollections)
	}
	if walletRepo.updateCalls != 0 || walletTxnRepo.createCalls != 0 {
		t.Fatalf("expected no debit when commission already processed, got updates=%d txns=%d",
			walletRepo.updateCalls, walletTxnRepo.createCalls)
	}
}
