package deliveryproofusecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

type txCtxKey struct{}

type fakeDeliveryProofUoW struct {
	calls int
}

func (u *fakeDeliveryProofUoW) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	u.calls++
	txCtx := context.WithValue(ctx, txCtxKey{}, true)
	return fn(txCtx)
}

type fakeDeliveryProofTxManager struct {
	beginCalls int
}

func (m *fakeDeliveryProofTxManager) BeginTx(ctx context.Context) (repository.Tx, error) {
	m.beginCalls++
	return nil, errors.New("unexpected BeginTx call when UnitOfWork is configured")
}

type stubDeliveryProofRepo struct {
	repository.DeliveryProofRepository
	proof        *entity.DeliveryProof
	created      *entity.DeliveryProof
	updated      *entity.DeliveryProof
	findErr      error
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubDeliveryProofRepo) WithTX(tx repository.Tx) repository.DeliveryProofRepository {
	s.withTXCalled = true
	return s
}

func (s *stubDeliveryProofRepo) FindByOrderID(ctx context.Context, orderID string) (*entity.DeliveryProof, error) {
	if ctx.Value(txCtxKey{}) == true {
		s.sawTxCtx = true
	}
	if s.findErr != nil {
		return nil, s.findErr
	}
	return s.proof, nil
}

func (s *stubDeliveryProofRepo) FindByTontineVoucherID(ctx context.Context, voucherID string) (*entity.DeliveryProof, error) {
	if ctx.Value(txCtxKey{}) == true {
		s.sawTxCtx = true
	}
	if s.findErr != nil {
		return nil, s.findErr
	}
	return s.proof, nil
}

func (s *stubDeliveryProofRepo) Create(ctx context.Context, proof *entity.DeliveryProof) error {
	if ctx.Value(txCtxKey{}) == true {
		s.sawTxCtx = true
	}
	s.created = proof
	s.proof = proof
	return nil
}

func (s *stubDeliveryProofRepo) Update(ctx context.Context, proof *entity.DeliveryProof) error {
	if ctx.Value(txCtxKey{}) == true {
		s.sawTxCtx = true
	}
	s.updated = proof
	return nil
}

type stubDeliveryProofOrderRepo struct {
	repository.OrderRepository
	order        *entity.Order
	updated      *entity.Order
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubDeliveryProofOrderRepo) WithTX(tx repository.Tx) repository.OrderRepository {
	s.withTXCalled = true
	return s
}

func (s *stubDeliveryProofOrderRepo) FindByID(ctx context.Context, id string) (*entity.Order, error) {
	if ctx.Value(txCtxKey{}) == true {
		s.sawTxCtx = true
	}
	return s.order, nil
}

func (s *stubDeliveryProofOrderRepo) UpdateOrder(ctx context.Context, order *entity.Order) error {
	if ctx.Value(txCtxKey{}) == true {
		s.sawTxCtx = true
	}
	s.updated = order
	return nil
}

type stubDeliveryProofEscrowRepo struct {
	repository.EscrowAccountRepository
	escrow       *entity.EscrowAccount
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubDeliveryProofEscrowRepo) WithTX(tx repository.Tx) repository.EscrowAccountRepository {
	s.withTXCalled = true
	return s
}

func (s *stubDeliveryProofEscrowRepo) FindByOrderID(ctx context.Context, orderID string) (*entity.EscrowAccount, error) {
	if ctx.Value(txCtxKey{}) == true {
		s.sawTxCtx = true
	}
	return s.escrow, nil
}

func (s *stubDeliveryProofEscrowRepo) FindByTontineGroupID(ctx context.Context, groupID string) (*entity.EscrowAccount, error) {
	if ctx.Value(txCtxKey{}) == true {
		s.sawTxCtx = true
	}
	return s.escrow, nil
}

type stubDeliveryProofCustomerRepo struct {
	repository.CustomerRepositoryInterface
}

type stubDeliveryProofVoucherRepo struct {
	repository.TontineVoucherRepository
	voucher      *entity.TontineVoucher
	sawTxCtx     bool
	withTXCalled bool
}

func (s *stubDeliveryProofVoucherRepo) WithTX(tx repository.Tx) repository.TontineVoucherRepository {
	s.withTXCalled = true
	return s
}

func (s *stubDeliveryProofVoucherRepo) FindByID(ctx context.Context, id string) (*entity.TontineVoucher, error) {
	if ctx.Value(txCtxKey{}) == true {
		s.sawTxCtx = true
	}
	return s.voucher, nil
}

func TestSubmitShippingProofUsecase_WithinTx(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New().String()

	uow := &fakeDeliveryProofUoW{}
	txMgr := &fakeDeliveryProofTxManager{}
	proofRepo := &stubDeliveryProofRepo{
		findErr: errors.New("not found"),
	}
	orderRepo := &stubDeliveryProofOrderRepo{
		order: &entity.Order{
			ID:     orderID,
			ShopID: shopID.String(),
			Status: string(entity.OrderStatusConfirmed),
		},
	}
	escrowRepo := &stubDeliveryProofEscrowRepo{
		escrow: &entity.EscrowAccount{},
	}

	uc := NewSubmitShippingProofUsecase(proofRepo, orderRepo, escrowRepo, txMgr).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID, Name: "Test Shop"})

	resp, err := uc.Execute(ctx, &SubmitShippingProofRequest{
		OrderID:        orderID,
		ProofURL:       "proof-shipping.jpg",
		TrackingNumber: "TRK-001",
		Carrier:        "Express",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil || proofRepo.created == nil || proofRepo.updated == nil || orderRepo.updated == nil {
		t.Fatalf("expected response, created/updated proof, and updated order")
	}
	if uow.calls != 1 {
		t.Fatalf("expected 1 WithinTx call, got %d", uow.calls)
	}
	if txMgr.beginCalls != 0 {
		t.Fatalf("expected BeginTx not to be called, got %d", txMgr.beginCalls)
	}
	if !proofRepo.sawTxCtx || !orderRepo.sawTxCtx || !escrowRepo.sawTxCtx {
		t.Fatalf("expected all repositories to receive txCtx")
	}
	if proofRepo.withTXCalled || orderRepo.withTXCalled || escrowRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}

func TestSubmitDeliveryProofUsecase_WithinTx(t *testing.T) {
	shopID := uuid.New()
	orderID := uuid.New().String()

	proof := entity.NewDeliveryProofForOrder(orderID)
	if err := proof.SubmitShippingProof("proof-shipping.jpg", "TRK-002", "Express", ""); err != nil {
		t.Fatalf("failed to seed shipping proof: %v", err)
	}

	uow := &fakeDeliveryProofUoW{}
	txMgr := &fakeDeliveryProofTxManager{}
	proofRepo := &stubDeliveryProofRepo{proof: proof}
	orderRepo := &stubDeliveryProofOrderRepo{
		order: &entity.Order{
			ID:     orderID,
			ShopID: shopID.String(),
			Status: string(entity.OrderStatusOutForDelivery),
		},
	}
	customerRepo := &stubDeliveryProofCustomerRepo{}
	escrowRepo := &stubDeliveryProofEscrowRepo{
		escrow: &entity.EscrowAccount{},
	}

	uc := NewSubmitDeliveryProofUsecase(proofRepo, orderRepo, customerRepo, escrowRepo, txMgr).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID, Name: "Test Shop"})

	resp, err := uc.Execute(ctx, &SubmitDeliveryProofRequest{
		OrderID:  orderID,
		ProofURL: "proof-delivery.jpg",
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
	if txMgr.beginCalls != 0 {
		t.Fatalf("expected BeginTx not to be called, got %d", txMgr.beginCalls)
	}
	if !proofRepo.sawTxCtx || !orderRepo.sawTxCtx || !escrowRepo.sawTxCtx {
		t.Fatalf("expected all repositories to receive txCtx")
	}
	if proofRepo.withTXCalled || orderRepo.withTXCalled || escrowRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}

func TestSubmitTontineShippingProofUsecase_WithinTx(t *testing.T) {
	shopID := uuid.New()
	voucherID := uuid.New().String()
	groupID := uuid.New().String()

	uow := &fakeDeliveryProofUoW{}
	txMgr := &fakeDeliveryProofTxManager{}
	proofRepo := &stubDeliveryProofRepo{
		findErr: errors.New("not found"),
	}
	voucherRepo := &stubDeliveryProofVoucherRepo{
		voucher: &entity.TontineVoucher{
			ID:        voucherID,
			ShopID:    shopID.String(),
			GroupID:   groupID,
			Status:    entity.VoucherStatusGenerated,
			ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
		},
	}
	escrowRepo := &stubDeliveryProofEscrowRepo{
		escrow: &entity.EscrowAccount{},
	}

	uc := NewSubmitTontineShippingProofUsecase(proofRepo, voucherRepo, escrowRepo, txMgr).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID, Name: "Test Shop"})

	resp, err := uc.Execute(ctx, &SubmitTontineShippingProofRequest{
		VoucherID:      voucherID,
		ProofURL:       "proof-shipping.jpg",
		TrackingNumber: "TRK-TON-001",
		Carrier:        "Express",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp == nil || proofRepo.created == nil || proofRepo.updated == nil {
		t.Fatalf("expected response and created/updated proof")
	}
	if uow.calls != 1 {
		t.Fatalf("expected 1 WithinTx call, got %d", uow.calls)
	}
	if txMgr.beginCalls != 0 {
		t.Fatalf("expected BeginTx not to be called, got %d", txMgr.beginCalls)
	}
	if !proofRepo.sawTxCtx || !voucherRepo.sawTxCtx || !escrowRepo.sawTxCtx {
		t.Fatalf("expected all repositories to receive txCtx")
	}
	if proofRepo.withTXCalled || voucherRepo.withTXCalled || escrowRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}

func TestSubmitTontineDeliveryProofUsecase_WithinTx(t *testing.T) {
	shopID := uuid.New()
	voucherID := uuid.New().String()
	groupID := uuid.New().String()

	proof := entity.NewDeliveryProofForTontineVoucher(voucherID)
	if err := proof.SubmitShippingProof("proof-shipping.jpg", "TRK-TON-002", "Express", ""); err != nil {
		t.Fatalf("failed to seed shipping proof: %v", err)
	}

	uow := &fakeDeliveryProofUoW{}
	txMgr := &fakeDeliveryProofTxManager{}
	proofRepo := &stubDeliveryProofRepo{proof: proof}
	voucherRepo := &stubDeliveryProofVoucherRepo{
		voucher: &entity.TontineVoucher{
			ID:        voucherID,
			ShopID:    shopID.String(),
			GroupID:   groupID,
			Status:    entity.VoucherStatusGenerated,
			ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
		},
	}
	customerRepo := &stubDeliveryProofCustomerRepo{}
	escrowRepo := &stubDeliveryProofEscrowRepo{
		escrow: &entity.EscrowAccount{},
	}

	uc := NewSubmitTontineDeliveryProofUsecase(proofRepo, voucherRepo, customerRepo, escrowRepo, txMgr).WithUnitOfWork(uow)
	ctx := tenant.WithTenant(context.Background(), &entity.Shop{ID: shopID, Name: "Test Shop"})

	resp, err := uc.Execute(ctx, &SubmitTontineDeliveryProofRequest{
		VoucherID: voucherID,
		ProofURL:  "proof-delivery.jpg",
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
	if txMgr.beginCalls != 0 {
		t.Fatalf("expected BeginTx not to be called, got %d", txMgr.beginCalls)
	}
	if !proofRepo.sawTxCtx || !voucherRepo.sawTxCtx || !escrowRepo.sawTxCtx {
		t.Fatalf("expected all repositories to receive txCtx")
	}
	if proofRepo.withTXCalled || voucherRepo.withTXCalled || escrowRepo.withTXCalled {
		t.Fatalf("expected WithTX not to be called when UnitOfWork is configured")
	}
}
