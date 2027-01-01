package disputeusecase

import (
	"context"
	"errors"
	"testing"

	"Goshop/domain/entity"
	"Goshop/domain/repository"
	"Goshop/domain/tenant"

	"github.com/google/uuid"
)

type v626ResolveDisputeRepoMock struct {
	repository.DisputeRepository
	dispute *entity.Dispute
	updated int
}

func (m *v626ResolveDisputeRepoMock) FindByID(ctx context.Context, id uuid.UUID) (*entity.Dispute, error) {
	if m.dispute == nil || m.dispute.ID != id {
		return nil, errors.New("dispute not found")
	}
	cp := *m.dispute
	return &cp, nil
}

func (m *v626ResolveDisputeRepoMock) Update(ctx context.Context, dispute *entity.Dispute) error {
	cp := *dispute
	m.dispute = &cp
	m.updated++
	return nil
}

type v626ResolveEscrowRepoMock struct {
	repository.EscrowAccountRepository
	err error
}

func (m *v626ResolveEscrowRepoMock) FindByOrderID(ctx context.Context, orderID string) (*entity.EscrowAccount, error) {
	return nil, m.err
}

type v626ResolveOrderRepoMock struct {
	repository.OrderRepository
	order *entity.Order
}

func (m *v626ResolveOrderRepoMock) FindByIDAdmin(ctx context.Context, id string) (*entity.Order, error) {
	return m.order, nil
}

type v626ResolvePaymentRepoMock struct {
	repository.PaymentRepository
	repository.RefundDisputeAdjudicationRepository
	activeAdjudication bool
	err                error
}

func (m *v626ResolvePaymentRepoMock) HasActiveRefundDisputeAdjudication(ctx context.Context, disputeID uuid.UUID) (bool, error) {
	return m.activeAdjudication, m.err
}

type v626ResolveUoWMock struct{}

func (v626ResolveUoWMock) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

type v626ResolveInstallmentReaderMock struct {
	hasReservation bool
	err            error
}

func (m *v626ResolveInstallmentReaderMock) HasReservationForOrder(ctx context.Context, orderID uuid.UUID) (bool, error) {
	return m.hasReservation, m.err
}

type v626ResolveInstallmentReleaserMock struct {
	calls       int
	lastOrderID string
	lastShopID  uuid.UUID
	hasTenant   bool
	err         error
}

func (m *v626ResolveInstallmentReleaserMock) ReleaseInstallmentEscrow(ctx context.Context, orderID string) error {
	m.calls++
	m.lastOrderID = orderID
	if shop, err := tenant.FromContext(ctx); err == nil && shop != nil {
		m.lastShopID = shop.ID
		m.hasTenant = true
	}
	return m.err
}

func newV626ResolveFixture(status entity.OrderStatus) (*entity.Dispute, *v626ResolveDisputeRepoMock, *v626ResolveEscrowRepoMock, *v626ResolveOrderRepoMock, *v626ResolvePaymentRepoMock) {
	disputeID := uuid.New()
	orderID := uuid.New()
	shopID := uuid.New()

	dispute := &entity.Dispute{
		ID:      disputeID,
		OrderID: orderID,
		ShopID:  shopID,
		Status:  entity.DisputeStatusPending,
	}
	order := &entity.Order{
		ID:         orderID.String(),
		ShopID:     shopID.String(),
		CustomerID: uuid.NewString(),
		Status:     string(status),
	}
	return dispute,
		&v626ResolveDisputeRepoMock{dispute: dispute},
		&v626ResolveEscrowRepoMock{err: repository.ErrEscrowNotFound},
		&v626ResolveOrderRepoMock{order: order},
		&v626ResolvePaymentRepoMock{}
}

func TestV626_ResolveDisputeMerchantWinsInstallmentDelivered(t *testing.T) {
	dispute, disputeRepo, escrowRepo, orderRepo, paymentRepo := newV626ResolveFixture(entity.OrderStatusDelivered)
	reader := &v626ResolveInstallmentReaderMock{hasReservation: true}
	releaser := &v626ResolveInstallmentReleaserMock{}

	uc := NewResolveDisputeUsecase(disputeRepo, escrowRepo, nil, nil, orderRepo, nil, paymentRepo).
		WithUnitOfWork(v626ResolveUoWMock{}).
		WithInstallmentEscrow(reader, releaser)

	res, err := uc.Execute(context.Background(), &ResolveDisputeRequest{
		DisputeID:  dispute.ID,
		Resolution: "merchant_wins",
		Notes:      "livraison confirmée",
		ResolverID: uuid.New(),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Status != entity.DisputeStatusResolvedMerchant {
		t.Fatalf("expected status %s, got %s", entity.DisputeStatusResolvedMerchant, res.Status)
	}
	if releaser.calls != 1 {
		t.Fatalf("expected ReleaseInstallmentEscrow to be called 1 time, got %d", releaser.calls)
	}
	if releaser.lastOrderID != dispute.OrderID.String() {
		t.Fatalf("expected orderID %s, got %s", dispute.OrderID.String(), releaser.lastOrderID)
	}
	if !releaser.hasTenant || releaser.lastShopID != dispute.ShopID {
		t.Fatalf("expected tenant shopID %s, got %s (hasTenant=%v)", dispute.ShopID, releaser.lastShopID, releaser.hasTenant)
	}

	_, err = uc.Execute(context.Background(), &ResolveDisputeRequest{
		DisputeID:  dispute.ID,
		Resolution: "merchant_wins",
		Notes:      "second call",
		ResolverID: uuid.New(),
	})
	if !errors.Is(err, ErrDisputeAlreadyResolved) {
		t.Fatalf("expected ErrDisputeAlreadyResolved, got %v", err)
	}
	if releaser.calls != 1 {
		t.Fatalf("expected ReleaseInstallmentEscrow not to be called again, got %d", releaser.calls)
	}
}

func TestV626_ResolveDisputeMerchantWinsInstallmentPendingNoPrematureRelease(t *testing.T) {
	dispute, disputeRepo, escrowRepo, orderRepo, paymentRepo := newV626ResolveFixture(entity.OrderStatusPending)
	reader := &v626ResolveInstallmentReaderMock{hasReservation: true}
	releaser := &v626ResolveInstallmentReleaserMock{}

	uc := NewResolveDisputeUsecase(disputeRepo, escrowRepo, nil, nil, orderRepo, nil, paymentRepo).
		WithUnitOfWork(v626ResolveUoWMock{}).
		WithInstallmentEscrow(reader, releaser)

	res, err := uc.Execute(context.Background(), &ResolveDisputeRequest{
		DisputeID:  dispute.ID,
		Resolution: "merchant_wins",
		Notes:      "commande encore en attente",
		ResolverID: uuid.New(),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Status != entity.DisputeStatusResolvedMerchant {
		t.Fatalf("expected status %s, got %s", entity.DisputeStatusResolvedMerchant, res.Status)
	}
	if releaser.calls != 0 {
		t.Fatalf("expected ReleaseInstallmentEscrow to be called 0 times, got %d", releaser.calls)
	}
}

func TestV626_ResolveDisputeMerchantWinsInstallmentDeliveredWithoutReleaserFailsClosed(t *testing.T) {
	dispute, disputeRepo, escrowRepo, orderRepo, paymentRepo := newV626ResolveFixture(entity.OrderStatusDelivered)
	reader := &v626ResolveInstallmentReaderMock{hasReservation: true}

	uc := NewResolveDisputeUsecase(disputeRepo, escrowRepo, nil, nil, orderRepo, nil, paymentRepo).
		WithUnitOfWork(v626ResolveUoWMock{}).
		WithInstallmentEscrow(reader, nil)

	_, err := uc.Execute(context.Background(), &ResolveDisputeRequest{
		DisputeID:  dispute.ID,
		Resolution: "merchant_wins",
		Notes:      "releaser absent",
		ResolverID: uuid.New(),
	})
	if err == nil {
		t.Fatalf("expected error when releaser is nil on delivered order")
	}
	if disputeRepo.dispute.Status != entity.DisputeStatusPending {
		t.Fatalf("expected dispute to remain %s, got %s", entity.DisputeStatusPending, disputeRepo.dispute.Status)
	}
}

func TestV626_ResolveDisputeMerchantWinsWithoutEscrowOrReservationFails(t *testing.T) {
	dispute, disputeRepo, escrowRepo, orderRepo, paymentRepo := newV626ResolveFixture(entity.OrderStatusDelivered)
	reader := &v626ResolveInstallmentReaderMock{hasReservation: false}
	releaser := &v626ResolveInstallmentReleaserMock{}

	uc := NewResolveDisputeUsecase(disputeRepo, escrowRepo, nil, nil, orderRepo, nil, paymentRepo).
		WithUnitOfWork(v626ResolveUoWMock{}).
		WithInstallmentEscrow(reader, releaser)

	_, err := uc.Execute(context.Background(), &ResolveDisputeRequest{
		DisputeID:  dispute.ID,
		Resolution: "merchant_wins",
		Notes:      "ni escrow ni reservation",
		ResolverID: uuid.New(),
	})
	if !errors.Is(err, ErrEscrowNotDisputed) {
		t.Fatalf("expected ErrEscrowNotDisputed, got %v", err)
	}
}
