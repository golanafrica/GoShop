package disputeusecase

import (
	"context"
	"testing"

	walletusecase "Goshop/application/usecase/wallet_usecase"
	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

type disputeUoWKey struct{}

type fakeDisputeUoW struct {
	calls int
}

func (u *fakeDisputeUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	u.calls++
	txCtx := context.WithValue(ctx, disputeUoWKey{}, true)
	return fn(txCtx)
}

type stubDisputeRepoUoW struct {
	repository.DisputeRepository
	dispute      *entity.Dispute
	exists       bool
	created      *entity.Dispute
	updated      *entity.Dispute
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubDisputeRepoUoW) WithTX(tx repository.Tx) repository.DisputeRepository {
	s.withTXCalled = true
	return s
}

func (s *stubDisputeRepoUoW) ExistsByOrderID(ctx context.Context, orderID uuid.UUID) (bool, error) {
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.exists, nil
}

func (s *stubDisputeRepoUoW) Create(ctx context.Context, d *entity.Dispute) error {
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.created = d
	return nil
}

func (s *stubDisputeRepoUoW) FindByID(ctx context.Context, id uuid.UUID) (*entity.Dispute, error) {
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.dispute, nil
}

func (s *stubDisputeRepoUoW) Update(ctx context.Context, d *entity.Dispute) error {
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.updated = d
	return nil
}

type stubOrderRepoUoW struct {
	repository.OrderRepository
	order        *entity.Order
	withTXCalled bool
}

func (s *stubOrderRepoUoW) WithTX(tx repository.Tx) repository.OrderRepository {
	s.withTXCalled = true
	return s
}

func (s *stubOrderRepoUoW) FindByID(ctx context.Context, id string) (*entity.Order, error) {
	return s.order, nil
}

func (s *stubOrderRepoUoW) FindByIDAdmin(ctx context.Context, id string) (*entity.Order, error) {
	return s.order, nil
}

type stubEscrowRepoUoW struct {
	repository.EscrowAccountRepository
	escrow       *entity.EscrowAccount
	updated      *entity.EscrowAccount
	claimed      bool
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubEscrowRepoUoW) WithTX(tx repository.Tx) repository.EscrowAccountRepository {
	s.withTXCalled = true
	return s
}

func (s *stubEscrowRepoUoW) FindByOrderID(ctx context.Context, orderID string) (*entity.EscrowAccount, error) {
	return s.escrow, nil
}

func (s *stubEscrowRepoUoW) FindByIDForUpdate(ctx context.Context, id string) (*entity.EscrowAccount, error) {
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.escrow, nil
}

func (s *stubEscrowRepoUoW) Update(ctx context.Context, e *entity.EscrowAccount) error {
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	s.updated = e
	return nil
}

func (s *stubEscrowRepoUoW) ClaimRelease(ctx context.Context, id string, expectedStatus entity.EscrowAccountStatus, amount int64) (bool, error) {
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.claimed, nil
}

type stubPaymentAdjudicationRepoUoW struct {
	repository.PaymentRepository
	repository.RefundDisputeAdjudicationRepository
	hasActive    bool
	adjudication *repository.RefundDisputeAdjudication
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubPaymentAdjudicationRepoUoW) WithTX(tx repository.Tx) repository.PaymentRepository {
	s.withTXCalled = true
	return s
}

func (s *stubPaymentAdjudicationRepoUoW) HasActiveRefundDisputeAdjudication(ctx context.Context, disputeID uuid.UUID) (bool, error) {
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.hasActive, nil
}

func (s *stubPaymentAdjudicationRepoUoW) AdjudicateRefundDispute(ctx context.Context, in repository.RefundDisputeAdjudicationInput) (*repository.RefundDisputeAdjudication, error) {
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return s.adjudication, nil
}

type stubDisputeWalletCreditorUoW struct {
	executeCalled bool
	sawTxCtx      bool
	processCalled bool
}

func (s *stubDisputeWalletCreditorUoW) ProcessCreditWithinTx(ctx context.Context, tx repository.Tx, req *walletusecase.CreditWalletRequest) (*walletusecase.CreditWalletResponse, error) {
	s.processCalled = true
	return &walletusecase.CreditWalletResponse{}, nil
}

func (s *stubDisputeWalletCreditorUoW) Execute(ctx context.Context, req *walletusecase.CreditWalletRequest) (*walletusecase.CreditWalletResponse, error) {
	s.executeCalled = true
	if ctx.Value(disputeUoWKey{}) == true {
		s.sawTxCtx = true
	}
	return &walletusecase.CreditWalletResponse{}, nil
}

func TestOpenDisputeUsecase_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New()
	escrowID := uuid.New()

	uow := &fakeDisputeUoW{}
	disputeRepo := &stubDisputeRepoUoW{}
	orderRepo := &stubOrderRepoUoW{
		order: &entity.Order{
			ID:     orderID.String(),
			ShopID: shopID.String(),
			Status: string(entity.OrderStatusDelivered),
		},
	}
	escrowRepo := &stubEscrowRepoUoW{
		escrow: &entity.EscrowAccount{
			ID:               escrowID,
			OrderID:          &orderID,
			ShopID:           shopID,
			Status:           entity.EscrowAccountFundsHeld,
			TotalAmountCents: 10000,
			CommissionCents:  500,
		},
	}

	uc := NewOpenDisputeUsecase(disputeRepo, orderRepo, escrowRepo, nil).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID})

	got, err := uc.Execute(ctx, &OpenDisputeRequest{
		OrderID:       orderID.String(),
		ShopID:        shopID,
		InitiatorID:   uuid.New(),
		InitiatorRole: entity.InitiatorRole("customer"),
		Reason:        "item damaged",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || disputeRepo.created == nil {
		t.Fatalf("expected dispute to be created")
	}
	if uow.calls != 1 {
		t.Fatalf("expected 1 WithinTx call, got %d", uow.calls)
	}
	if !disputeRepo.sawTxCtx || !escrowRepo.sawTxCtx {
		t.Fatalf("expected repositories to receive txCtx")
	}
	if disputeRepo.withTXCalled || escrowRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
	if escrowRepo.updated == nil || escrowRepo.updated.Status != entity.EscrowAccountDisputed {
		t.Fatalf("expected escrow to be updated to disputed")
	}
}

func TestResolveDisputeUsecase_WithUnitOfWork(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New()
	disputeID := uuid.New()
	escrowID := uuid.New()

	uow := &fakeDisputeUoW{}
	disputeRepo := &stubDisputeRepoUoW{
		dispute: &entity.Dispute{
			ID:      disputeID,
			OrderID: orderID,
			ShopID:  shopID,
			Status:  entity.DisputeStatusPending,
		},
	}
	orderRepo := &stubOrderRepoUoW{
		order: &entity.Order{
			ID:         orderID.String(),
			ShopID:     shopID.String(),
			CustomerID: uuid.New().String(),
		},
	}
	escrowRepo := &stubEscrowRepoUoW{
		escrow: &entity.EscrowAccount{
			ID:                  escrowID,
			OrderID:             &orderID,
			ShopID:              shopID,
			Status:              entity.EscrowAccountDisputed,
			TotalAmountCents:    10000,
			CommissionCents:     500,
			ReleasedAmountCents: 0,
		},
		claimed: true,
	}
	paymentRepo := &stubPaymentAdjudicationRepoUoW{hasActive: false}
	creditor := &stubDisputeWalletCreditorUoW{}

	uc := NewResolveDisputeUsecase(disputeRepo, escrowRepo, creditor, nil, orderRepo, nil, paymentRepo).WithUnitOfWork(uow)

	got, err := uc.Execute(context.Background(), &ResolveDisputeRequest{
		DisputeID:  disputeID,
		Resolution: "merchant_wins",
		Notes:      "proof verified",
		ResolverID: uuid.New(),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || got.Status != entity.DisputeStatusResolvedMerchant {
		t.Fatalf("expected dispute resolved_merchant, got %+v", got)
	}
	if uow.calls != 1 {
		t.Fatalf("expected 1 WithinTx call, got %d", uow.calls)
	}
	if !creditor.executeCalled || !creditor.sawTxCtx || creditor.processCalled {
		t.Fatalf("expected creditor.Execute to run with txCtx (execute=%v sawTx=%v process=%v)", creditor.executeCalled, creditor.sawTxCtx, creditor.processCalled)
	}
	if disputeRepo.withTXCalled || escrowRepo.withTXCalled || orderRepo.withTXCalled || paymentRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}

func TestAdjudicateMerchantFaultRefund_WithUnitOfWork(t *testing.T) {
	uow := &fakeDisputeUoW{}
	expected := &repository.RefundDisputeAdjudication{}
	paymentRepo := &stubPaymentAdjudicationRepoUoW{adjudication: expected}

	uc := NewResolveDisputeUsecase(nil, nil, nil, nil, nil, nil, paymentRepo).WithUnitOfWork(uow)

	got, err := uc.AdjudicateMerchantFaultRefund(context.Background(), repository.RefundDisputeAdjudicationInput{
		DisputeID:      uuid.New(),
		ActorID:        uuid.New(),
		AmountCents:    5000,
		OutgoingFeeCap: 500,
		Reason:         "merchant failed to deliver",
		FeeBasis:       "standard_mobile_money_fee",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != expected {
		t.Fatalf("expected adjudication result to match")
	}
	if uow.calls != 1 || !paymentRepo.sawTxCtx || paymentRepo.withTXCalled {
		t.Fatalf("expected WithinTx path without WithTX (calls=%d sawTx=%v withTX=%v)", uow.calls, paymentRepo.sawTxCtx, paymentRepo.withTXCalled)
	}
}
