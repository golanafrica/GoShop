package codusecase

import (
	"context"
	"testing"
	"time"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

type codUoWKey struct{}

type fakeCODUoW struct {
	calls int
}

func (u *fakeCODUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	u.calls++
	txCtx := context.WithValue(ctx, codUoWKey{}, true)
	return fn(txCtx)
}

type stubCODProofRepoUoW struct {
	repository.CODProofRepository
	proof        *entity.CODProof
	updated      *entity.CODProof
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubCODProofRepoUoW) WithTX(tx repository.Tx) repository.CODProofRepository {
	s.withTXCalled = true
	return s
}

func (s *stubCODProofRepoUoW) FindByOrderID(ctx context.Context, orderID string) (*entity.CODProof, error) {
	if ctx.Value(codUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.proof, nil
}

func (s *stubCODProofRepoUoW) Update(ctx context.Context, proof *entity.CODProof) error {
	if ctx.Value(codUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.updated = proof
	return nil
}

type stubCODOrderRepoUoW struct {
	repository.OrderRepository
	order        *entity.Order
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubCODOrderRepoUoW) WithTX(tx repository.Tx) repository.OrderRepository {
	s.withTXCalled = true
	return s
}

func (s *stubCODOrderRepoUoW) FindByID(ctx context.Context, id string) (*entity.Order, error) {
	if ctx.Value(codUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.order, nil
}

type stubCODWalletDebiterUoW struct {
	wallet            *entity.MerchantWallet
	debitResp         *walletusecase.DebitWalletResponse
	getWalletSawTxCtx bool
	executeSawTxCtx   bool
}

func (s *stubCODWalletDebiterUoW) GetWallet(ctx context.Context, shopID string) (*entity.MerchantWallet, error) {
	if ctx.Value(codUoWKey{}) == true {
		s.getWalletSawTxCtx = true
	}
	return s.wallet, nil
}

func (s *stubCODWalletDebiterUoW) Execute(ctx context.Context, req *walletusecase.DebitWalletRequest) (*walletusecase.DebitWalletResponse, error) {
	if ctx.Value(codUoWKey{}) == true {
		s.executeSawTxCtx = true
	}
	return s.debitResp, nil
}

type stubCODAccountFreezerUoW struct {
	sawTxCtx bool
}

func (s *stubCODAccountFreezerUoW) FreezeForNegativeBalance(ctx context.Context, shopID string, amountDueCents int64) (*walletusecase.FreezeAccountResponse, error) {
	if ctx.Value(codUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return &walletusecase.FreezeAccountResponse{FreezeID: "freeze-1", AmountDueCents: amountDueCents}, nil
}

func TestSubmitClientProofUsecase_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	proof, err := entity.NewCODProof("order-1", shopID.String(), "customer-1", 50000)
	if err != nil {
		t.Fatalf("failed to create COD proof fixture: %v", err)
	}

	uow := &fakeCODUoW{}
	proofRepo := &stubCODProofRepoUoW{proof: proof}
	orderRepo := &stubCODOrderRepoUoW{
		order: &entity.Order{
			ID:            "order-1",
			TotalCents:    50000,
			PaymentMethod: "cash_on_delivery",
			Status:        "pending",
		},
	}

	uc := NewSubmitClientProofUsecase(proofRepo, orderRepo, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID, Name: "Test Shop"})

	resp, err := uc.Execute(ctx, &SubmitClientProofRequest{
		OrderID:     "order-1",
		CustomerID:  "customer-1",
		ProofURL:    "https://example.com/proof.jpg",
		AmountCents: 50000,
		PaymentDate: time.Now().UTC().Add(-1 * time.Hour),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil || proofRepo.updated == nil {
		t.Fatalf("expected response and updated proof")
	}
	if uow.calls != 1 {
		t.Fatalf("expected 1 WithinTx call, got %d", uow.calls)
	}
	if !proofRepo.sawTxCtx || !orderRepo.sawTxCtx {
		t.Fatalf("expected repositories to receive txCtx")
	}
	if proofRepo.withTXCalled || orderRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}

func TestSubmitMerchantProofUsecase_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	proof, err := entity.NewCODProof("order-2", shopID.String(), "customer-2", 50000)
	if err != nil {
		t.Fatalf("failed to create COD proof fixture: %v", err)
	}

	uow := &fakeCODUoW{}
	proofRepo := &stubCODProofRepoUoW{proof: proof}
	orderRepo := &stubCODOrderRepoUoW{
		order: &entity.Order{
			ID:            "order-2",
			TotalCents:    50000,
			PaymentMethod: "cash_on_delivery",
			Status:        "pending",
		},
	}

	uc := NewSubmitMerchantProofUsecase(proofRepo, orderRepo, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID, Name: "Test Shop"})

	resp, err := uc.Execute(ctx, &SubmitMerchantProofRequest{
		OrderID:     "order-2",
		ProofURL:    "https://example.com/merchant.jpg",
		AmountCents: 50000,
		ReceiptDate: time.Now().UTC().Add(-1 * time.Hour),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil || proofRepo.updated == nil {
		t.Fatalf("expected response and updated proof")
	}
	if uow.calls != 1 {
		t.Fatalf("expected 1 WithinTx call, got %d", uow.calls)
	}
	if !proofRepo.sawTxCtx || !orderRepo.sawTxCtx {
		t.Fatalf("expected repositories to receive txCtx")
	}
	if proofRepo.withTXCalled || orderRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}

func TestCollectCommissionUsecase_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	proof, err := entity.NewCODProof("order-3", shopID.String(), "customer-3", 50000)
	if err != nil {
		t.Fatalf("failed to create COD proof fixture: %v", err)
	}
	paymentDate := time.Now().UTC().Add(-1 * time.Hour)
	if err := proof.SubmitClientProof("https://example.com/proof.jpg", 50000, paymentDate, "", ""); err != nil {
		t.Fatalf("failed to submit client proof: %v", err)
	}
	if err := proof.SubmitMerchantProof("https://example.com/merchant.jpg", 50000, paymentDate, ""); err != nil {
		t.Fatalf("failed to submit merchant proof: %v", err)
	}

	uow := &fakeCODUoW{}
	proofRepo := &stubCODProofRepoUoW{proof: proof}
	orderRepo := &stubCODOrderRepoUoW{}
	walletUC := &stubCODWalletDebiterUoW{
		wallet: &entity.MerchantWallet{BalanceCents: 20000},
		debitResp: &walletusecase.DebitWalletResponse{
			TransactionID:     "tx-cod-1",
			BalanceAfterCents: 17500,
			ShouldFreeze:      false,
		},
	}
	freezerUC := &stubCODAccountFreezerUoW{}

	uc := NewCollectCommissionUsecase(proofRepo, orderRepo, walletUC, freezerUC, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID, Name: "Test Shop"})

	resp, err := uc.Execute(ctx, &CollectCommissionRequest{
		OrderID:     "order-3",
		CollectedBy: "admin-1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil || resp.CommissionStatus != entity.CODCommissionCollected {
		t.Fatalf("expected commission collected, got %+v", resp)
	}
	if uow.calls != 1 {
		t.Fatalf("expected 1 WithinTx call, got %d", uow.calls)
	}
	if !proofRepo.sawTxCtx || !walletUC.getWalletSawTxCtx || !walletUC.executeSawTxCtx {
		t.Fatalf("expected txCtx to propagate to proofRepo and walletUC")
	}
	if proofRepo.withTXCalled || orderRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}
